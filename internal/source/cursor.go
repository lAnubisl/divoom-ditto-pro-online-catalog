package source

import (
	"context"
	"errors"
	"fmt"

	"divoom-gallery-client/internal/gallery"
	"divoom-gallery-client/internal/settings"
)

type onlineCursor struct {
	settings *settings.Store
	gate     chan struct{} // Serializes selection, including page cache access and cursor updates.
	cache    pageCache
}

// next advances the persisted source cursor before returning an item.
// Reaching the remote end resets the cursor and continues from page 1 in the
// same call. ErrEmptyGallery means a complete scan from page 1 found no
// selectable items, rather than simply reaching the end of a nonempty source.
func (c *onlineCursor) next(ctx context.Context, load pageLoader) (gallery.Item, error) {
	select {
	case c.gate <- struct{}{}:
		defer func() { <-c.gate }()
	case <-ctx.Done():
		return gallery.Item{}, ctx.Err()
	}
	prefs := c.settings.Read()
	key := catalogKey{prefs.Source, prefs.SourceID}
	page, previous := max(1, prefs.SourcePage), prefs.PreviousItemID
	wrapped := false
	for page <= maxCatalogPage {
		if err := ctx.Err(); err != nil {
			return gallery.Item{}, err
		}
		result, err := c.cache.get(ctx, load, key, page)
		if err != nil {
			return gallery.Item{}, fmt.Errorf("gallery page %d: %w", page, err)
		}
		if item, found := selectCandidate(result.Items, previous, key.kind == "album"); found {
			if err := c.saveCursor(ctx, prefs, page, item.ID); err != nil {
				return gallery.Item{}, err
			}
			return item, nil
		}
		if !result.HasMore() {
			// An empty first page must be retried on the next pass.
			c.cache = pageCache{}
			if err := c.saveCursor(ctx, prefs, 0, 0); err != nil {
				return gallery.Item{}, err
			}
			if wrapped || page == 1 {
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

func selectCandidate(items []gallery.Item, previous int64, album bool) (gallery.Item, bool) {
	for _, item := range items[indexAfter(items, previous):] {
		if item.Selectable(album) {
			return item, true
		}
	}
	return gallery.Item{}, false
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

func (c *onlineCursor) saveCursor(ctx context.Context, prefs settings.Values, page int, previous int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	matched := false
	err := c.settings.Update(func(current *settings.Values) {
		if current.Source == prefs.Source && current.SourceID == prefs.SourceID {
			current.SourcePage, current.PreviousItemID = page, previous
			matched = true
		}
	})
	if err != nil {
		return fmt.Errorf("save source cursor: %w", err)
	}
	if !matched {
		return errSourceChanged
	}
	return nil
}
