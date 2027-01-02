package source

import (
	"context"

	"divoom-gallery-client/internal/gallery"
)

type pageLoader func(context.Context, catalogKey, int) (gallery.Page, error)

// pageCache belongs to the online cursor. Browsing bypasses it.
type pageCache struct {
	key    catalogKey
	page   int
	result gallery.Page
}

func (c *pageCache) get(ctx context.Context, load pageLoader, key catalogKey, page int) (gallery.Page, error) {
	if err := ctx.Err(); err != nil {
		return gallery.Page{}, err
	}
	if c.page == page && c.key == key {
		return c.result, nil
	}
	result, err := load(ctx, key, page)
	if err == nil {
		*c = pageCache{key: key, page: page, result: result}
	}
	return result, err
}
