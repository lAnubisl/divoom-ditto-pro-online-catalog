// Package source supplies catalog pages and cached animations.
package source

import (
	"context"
	"divoom-gallery-client/internal/animation"
	"divoom-gallery-client/internal/gallery"
	"divoom-gallery-client/internal/httpx"
	"divoom-gallery-client/internal/media"
	"divoom-gallery-client/internal/settings"
	"errors"
	"fmt"
	"sync"
)

type API interface {
	ListCategories() []gallery.Category
	ListAlbums(context.Context) ([]gallery.Album, error)
	FetchCategoryPage(context.Context, int, int) (gallery.Page, error)
	FetchAlbumPage(context.Context, int64, int) (gallery.Page, error)
	FetchItem(context.Context, gallery.Item) ([]byte, error)
}

var ErrEmptyGallery = errors.New("gallery has no selectable items")

type Adapter struct {
	defaultCategory           int
	settings                  *settings.Store
	candidates                chan struct{}
	api                       API
	media                     *media.Store
	gate                      chan struct{}
	lastPage                  *cachedPage // autoplay only; guarded by candidates
	catalog                   catalogStore
	offlineMu                 sync.Mutex
	offlineKey                catalogKey
	offlinePage, offlineIndex int
}

type cachedPage struct {
	kind     string
	sourceID int64
	page     int
	result   gallery.Page
}

// New creates a gallery adapter with a persistent catalog for offline playback.
func New(api API, mediaStore *media.Store, prefs *settings.Store, defaultCategory int, catalogDir string) *Adapter {
	a := &Adapter{
		api:             api,
		media:           mediaStore,
		settings:        prefs,
		defaultCategory: defaultCategory,
		catalog:         catalogStore{dir: catalogDir},
		candidates:      make(chan struct{}, 1),
		gate:            make(chan struct{}, 1),
	}
	if v, err := prefs.Read(); err == nil && v.SourceName != "" {
		a.catalog.names.Store(catalogKey{v.Source, v.SourceID}, v.SourceName)
	}
	for _, c := range api.ListCategories() {
		a.catalog.names.Store(catalogKey{"category", int64(c.ID)}, c.Name)
	}
	return a
}

func (a *Adapter) acquire(ctx context.Context) error {
	select {
	case a.gate <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// NextAnimation tries online playback unless gallery requests are paused.
// During outages, offline playback advances a separate in-memory cursor.
func (a *Adapter) NextAnimation(ctx context.Context) ([]byte, error) {
	prefs, err := a.settings.Read()
	if err != nil {
		return nil, err
	}
	k := catalogKey{prefs.Source, prefs.SourceID}
	if !a.catalog.paused() {
		data, err := a.nextOnline(ctx)
		if !errors.Is(err, httpx.ErrUnavailable) {
			return data, err
		}
		a.catalog.observe(err)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	current, err := a.settings.Read()
	if err != nil {
		return nil, err
	}
	if prefs.Source != current.Source || prefs.SourceID != current.SourceID {
		return nil, errors.New("autoplay source changed during selection")
	}
	return a.nextOffline(ctx, k)
}

// nextOnline persists the cursor before loading the artwork.
func (a *Adapter) nextOnline(ctx context.Context) ([]byte, error) {
	item, err := a.nextCandidate(ctx)
	if err != nil {
		return nil, fmt.Errorf("select animation: %w", err)
	}
	data, err := a.Animation(ctx, item)
	if err != nil {
		return nil, fmt.Errorf("load animation %d: %w", item.ID, err)
	}
	return data, nil
}

// nextCandidate advances the persisted source cursor before returning an item.
// Reaching the remote end resets the cursor and continues from page 1 in the
// same call. ErrEmptyGallery means a complete scan from page 1 found no
// selectable items, rather than simply reaching the end of a nonempty source.
func (a *Adapter) nextCandidate(ctx context.Context) (gallery.Item, error) {
	select {
	case a.candidates <- struct{}{}:
		defer func() { <-a.candidates }()
	case <-ctx.Done():
		return gallery.Item{}, ctx.Err()
	}
	prefs, err := a.settings.Read()
	if err != nil {
		return gallery.Item{}, err
	}
	return a.findCandidate(ctx, prefs, max(1, prefs.SourcePage), prefs.PreviousItemID)
}

func (a *Adapter) findCandidate(ctx context.Context, prefs settings.Values, page int, previous int64) (gallery.Item, error) {
	wrapped := false
	for page <= 10000 {
		if err := ctx.Err(); err != nil {
			return gallery.Item{}, err
		}
		item, found, hasMore, err := a.candidateOnPage(ctx, prefs, page, previous)
		if err != nil {
			return gallery.Item{}, err
		}
		if found {
			return item, nil
		}
		if !hasMore {
			if err := a.saveCursor(ctx, prefs, 0, 0); err != nil {
				return gallery.Item{}, err
			}
			if wrapped {
				return gallery.Item{}, ErrEmptyGallery
			}
			page, previous, wrapped = 1, 0, true
			continue
		}
		page++
		previous = 0
	}
	return gallery.Item{}, errors.New("gallery exceeds page limit")
}

func (a *Adapter) candidateOnPage(ctx context.Context, prefs settings.Values, page int, previous int64) (gallery.Item, bool, bool, error) {
	result, err := a.fetchPage(ctx, prefs.Source, prefs.SourceID, page)
	if err != nil {
		return gallery.Item{}, false, false, fmt.Errorf("gallery page %d: %w", page, err)
	}
	start := indexAfter(result.Items, previous)
	for _, item := range result.Items[start:] {
		if !item.Selectable(prefs.Source == "album") {
			continue
		}
		if err := a.saveCursor(ctx, prefs, page, item.ID); err != nil {
			return gallery.Item{}, false, false, err
		}
		return item, true, result.HasMore(), nil
	}
	return gallery.Item{}, false, result.HasMore(), nil
}

func indexAfter(items []gallery.Item, id int64) int {
	if id == 0 {
		return 0
	}
	for i, item := range items {
		if item.ID == id {
			return i + 1
		}
	}
	return 0
}

func (a *Adapter) saveCursor(ctx context.Context, prefs settings.Values, page int, previous int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	matched := false
	err := a.settings.Update(func(current *settings.Values) {
		if current.Source == prefs.Source && current.SourceID == prefs.SourceID {
			current.SourcePage, current.PreviousItemID = page, previous
			matched = true
		}
	})
	if err != nil {
		return fmt.Errorf("save source cursor: %w", err)
	}
	if !matched {
		return errors.New("autoplay source changed during selection")
	}
	return nil
}

func (a *Adapter) fetchPage(ctx context.Context, kind string, sourceID int64, page int) (gallery.Page, error) {
	if err := ctx.Err(); err != nil {
		return gallery.Page{}, err
	}
	if cached := a.lastPage; cached != nil && cached.kind == kind && cached.sourceID == sourceID && cached.page == page {
		return cached.result, nil
	}
	result, err := a.fetchAndCachePage(ctx, catalogKey{kind, sourceID}, page)
	if err == nil {
		a.lastPage = &cachedPage{kind: kind, sourceID: sourceID, page: page, result: result}
	}
	return result, err
}

func (a *Adapter) fetchRemotePage(ctx context.Context, kind string, sourceID int64, page int) (gallery.Page, error) {
	if kind == "album" {
		return a.api.FetchAlbumPage(ctx, sourceID, page)
	}
	return a.api.FetchCategoryPage(ctx, int(sourceID), page)
}

func (a *Adapter) Animation(ctx context.Context, item gallery.Item) ([]byte, error) {
	if item.ID <= 0 {
		return nil, errors.New("invalid animation ID")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := a.acquire(ctx); err != nil {
		return nil, err
	}
	defer func() { <-a.gate }()
	if data, ok := a.media.Load(ctx, item.ID); ok {
		return data, nil
	}
	raw, err := a.api.FetchItem(ctx, item)
	if err != nil {
		return nil, fmt.Errorf("download artwork: %w", err)
	}
	data, err := animation.Decode(raw)
	if err != nil {
		format := -1
		if len(raw) > 0 {
			format = int(raw[0])
		}
		return nil, fmt.Errorf("decode artwork (format=%d bytes=%d): %w", format, len(raw), err)
	}
	if err := a.media.Save(ctx, item.ID, data); err != nil {
		return nil, fmt.Errorf("save animation: %w", err)
	}
	return data, nil
}
