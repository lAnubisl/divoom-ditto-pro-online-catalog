package source

import (
	"context"
	"errors"
	"sync"

	"divoom-gallery-client/internal/media"
)

type offlineCursor struct {
	mu          sync.Mutex
	key         catalogKey
	page, index int
}

func (c *offlineCursor) next(ctx context.Context, k catalogKey, entry *catalogEntry, store *media.Store) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	pages := entry.snapshot().Pages
	if c.key != k || c.page >= len(pages) {
		c.key = k
		c.page, c.index = 0, 0
	}
	// Visit each slot at most once, including the prefix of the starting page.
	for offset := 0; len(pages) > 0 && offset <= len(pages); offset++ {
		page := (c.page + offset) % len(pages)
		ids := pages[page]
		start, end := 0, len(ids)
		if offset == 0 {
			start = min(c.index, end)
		}
		if offset == len(pages) {
			end = min(c.index, end)
		}
		for i := start; i < end; i++ {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if data, ok := store.Load(ctx, ids[i]); ok {
				c.page, c.index = page, i+1
				return data, nil
			}
		}
	}
	return nil, errors.New("gallery unavailable and no playable cached GIF for this source")
}
