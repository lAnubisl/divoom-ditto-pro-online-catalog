package source

import (
	"context"
	"errors"
	"log"
	"time"

	"divoom-gallery-client/internal/gallery"
	"divoom-gallery-client/internal/httpx"
)

// Never hold catalog locks across a network request.
func (s *catalogStore) paused() bool {
	s.retryMu.Lock()
	defer s.retryMu.Unlock()
	return time.Now().Before(s.retryAt)
}

func (s *catalogStore) observe(err error) {
	s.retryMu.Lock()
	defer s.retryMu.Unlock()
	if err == nil {
		s.retryAt = time.Time{}
		s.backoff = 0
		return
	}
	if !errors.Is(err, httpx.ErrUnavailable) || time.Now().Before(s.retryAt) {
		return
	}
	s.backoff = min(30*time.Minute, max(5*time.Minute, s.backoff*2))
	s.retryAt = time.Now().Add(s.backoff)
	log.Printf("Gallery unavailable, using local catalogs for %v", s.backoff)
}

func (a *Adapter) ListAlbums(ctx context.Context) ([]gallery.Album, error) {
	var albums []gallery.Album
	err := httpx.ErrUnavailable
	if !a.catalog.paused() {
		albums, err = a.api.ListAlbums(ctx)
		a.catalog.observe(err)
	}
	if errors.Is(err, httpx.ErrUnavailable) {
		if local := a.catalog.albums(); len(local) > 0 {
			return local, nil
		}
	}
	for _, album := range albums {
		a.catalog.names.Store(catalogKey{"album", album.ID}, album.Name)
	}
	return albums, err
}

func (a *Adapter) fetchAndCachePage(ctx context.Context, k catalogKey, page int) (gallery.Page, error) {
	if a.catalog.paused() {
		return gallery.Page{}, httpx.ErrUnavailable
	}
	result, err := a.fetchRemotePage(ctx, k.kind, k.id, page)
	a.catalog.observe(err)
	if err == nil {
		if saveErr := a.catalog.save(k, page, result.Items); saveErr != nil {
			log.Printf("cache %v page %d: %v", k, page, saveErr)
		}
	}
	return result, err
}

// Browse never touches the scheduler's last page or either playback cursor.
func (a *Adapter) Browse(ctx context.Context, kind string, id int64, page int) (gallery.Page, bool, error) {
	if page < 1 || page > 10000 {
		return gallery.Page{}, false, errors.New("invalid page")
	}
	k := catalogKey{kind, id}
	result, err := a.fetchAndCachePage(ctx, k, page)
	if !errors.Is(err, httpx.ErrUnavailable) || ctx.Err() != nil {
		return result, result.HasMore(), err
	}
	pages := a.catalog.entry(k).snapshot().Pages
	if len(pages) == 0 {
		return gallery.Page{}, false, err
	}
	var local gallery.Page
	if page >= 1 && page <= len(pages) {
		for _, id := range pages[page-1] {
			if a.media.Exists(id) {
				local.Items = append(local.Items, gallery.Item{ID: id})
			}
		}
	}
	return local, page < len(pages), nil
}

func (a *Adapter) nextOffline(ctx context.Context, k catalogKey) ([]byte, error) {
	a.offlineMu.Lock()
	defer a.offlineMu.Unlock()
	pages := a.catalog.entry(k).snapshot().Pages
	if a.offlineKey != k || a.offlinePage >= len(pages) {
		a.offlineKey = k
		a.offlinePage, a.offlineIndex = 0, 0
	}
	// Visit each slot at most once, including the prefix of the starting page.
	for offset := 0; len(pages) > 0 && offset <= len(pages); offset++ {
		page := (a.offlinePage + offset) % len(pages)
		ids := pages[page]
		start, end := 0, len(ids)
		if offset == 0 {
			start = min(a.offlineIndex, end)
		}
		if offset == len(pages) {
			end = min(a.offlineIndex, end)
		}
		for i := start; i < end; i++ {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if data, ok := a.media.Load(ctx, ids[i]); ok {
				a.offlinePage, a.offlineIndex = page, i+1
				return data, nil
			}
		}
	}
	return nil, errors.New("gallery unavailable and no playable cached GIF for this source")
}
