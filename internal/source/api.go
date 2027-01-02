package source

import (
	"context"

	"divoom-gallery-client/internal/gallery"
)

// API provides remote gallery metadata and artwork.
type API interface {
	ListCategories() []gallery.Category
	ListAlbums(context.Context) ([]gallery.Album, error)
	FetchCategoryPage(context.Context, int, int) (gallery.Page, error)
	FetchAlbumPage(context.Context, int64, int) (gallery.Page, error)
	FetchItem(context.Context, gallery.Item) ([]byte, error)
}
