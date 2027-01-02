// Package source supplies catalog pages and cached animations.
package source

import (
	"context"
	"errors"
	"fmt"

	"divoom-gallery-client/internal/gallery"
	"divoom-gallery-client/internal/httpx"
	"divoom-gallery-client/internal/media"
	"divoom-gallery-client/internal/settings"
)

var ErrEmptyGallery = errors.New("gallery has no selectable items")

var errSourceChanged = errors.New("autoplay source changed during selection")

type Adapter struct {
	defaultCategory int
	settings        *settings.Store
	api             API
	catalog         catalogStore
	retry           retryPolicy
	online          onlineCursor
	offline         offlineCursor
	animations      animationLoader
}

// New creates a gallery adapter with a persistent catalog for offline playback.
func New(api API, mediaStore *media.Store, prefs *settings.Store, defaultCategory int, catalogDir string) *Adapter {
	a := &Adapter{
		api:             api,
		settings:        prefs,
		defaultCategory: defaultCategory,
		catalog:         catalogStore{dir: catalogDir},
		online:          onlineCursor{settings: prefs, gate: make(chan struct{}, 1)},
		animations:      animationLoader{api: api, media: mediaStore, gate: make(chan struct{}, 1)},
	}
	if v := prefs.Read(); v.SourceName != "" {
		a.catalog.names.Store(catalogKey{v.Source, v.SourceID}, v.SourceName)
	}
	for _, c := range api.ListCategories() {
		a.catalog.names.Store(catalogKey{"category", int64(c.ID)}, c.Name)
	}
	return a
}

// NextAnimation tries online playback unless gallery requests are paused.
// During outages, offline playback advances a separate in-memory cursor.
func (a *Adapter) NextAnimation(ctx context.Context) ([]byte, error) {
	prefs := a.settings.Read()
	k := catalogKey{prefs.Source, prefs.SourceID}
	if !a.retry.paused() {
		data, err := a.nextOnline(ctx)
		if !errors.Is(err, httpx.ErrUnavailable) {
			return data, err
		}
		a.retry.observe(err)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	current := a.settings.Read()
	if prefs.Source != current.Source || prefs.SourceID != current.SourceID {
		return nil, errSourceChanged
	}
	return a.offline.next(ctx, k, a.catalog.entry(k), a.animations.media)
}

// nextOnline persists the cursor before loading the artwork.
func (a *Adapter) nextOnline(ctx context.Context) ([]byte, error) {
	item, err := a.online.next(ctx, a.fetchAndCachePage)
	if err != nil {
		return nil, fmt.Errorf("select animation: %w", err)
	}
	data, err := a.Animation(ctx, item)
	if err != nil {
		return nil, fmt.Errorf("load animation %d: %w", item.ID, err)
	}
	return data, nil
}

// Animation shares the same download and disk cache for manual and automatic playback.
func (a *Adapter) Animation(ctx context.Context, item gallery.Item) ([]byte, error) {
	return a.animations.load(ctx, item)
}
