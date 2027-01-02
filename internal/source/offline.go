package source

import (
	"context"
	"errors"
	"log"

	"divoom-gallery-client/internal/gallery"
	"divoom-gallery-client/internal/httpx"
)

func (a *Adapter) ListAlbums(ctx context.Context) ([]gallery.Album, error) {
	var albums []gallery.Album
	err := httpx.ErrUnavailable
	if !a.retry.paused() {
		albums, err = a.api.ListAlbums(ctx)
		a.retry.observe(err)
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

func (a *Adapter) fetchRemotePage(ctx context.Context, kind string, sourceID int64, page int) (gallery.Page, error) {
	if kind == "album" {
		return a.api.FetchAlbumPage(ctx, sourceID, page)
	}
	return a.api.FetchCategoryPage(ctx, int(sourceID), page)
}

func (a *Adapter) fetchAndCachePage(ctx context.Context, k catalogKey, page int) (gallery.Page, error) {
	if a.retry.paused() {
		return gallery.Page{}, httpx.ErrUnavailable
	}
	result, err := a.fetchRemotePage(ctx, k.kind, k.id, page)
	a.retry.observe(err)
	if err == nil {
		if saveErr := a.catalog.save(k, page, result.Items); saveErr != nil {
			log.Printf("cache %v page %d: %v", k, page, saveErr)
		}
	}
	return result, err
}

// Browse never touches the scheduler's last page or either playback cursor.
func (a *Adapter) Browse(ctx context.Context, kind string, id int64, page int) (gallery.Page, bool, error) {
	if page < 1 || page > maxCatalogPage {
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
			if a.animations.media.Exists(id) {
				local.Items = append(local.Items, gallery.Item{ID: id})
			}
		}
	}
	return local, page < len(pages), nil
}
