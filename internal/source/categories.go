package source

import (
	"divoom-gallery-client/internal/gallery"
	"slices"
	"strconv"
)

// ListCategories includes numeric sources without changing the browsing default.
func (a *Adapter) ListCategories() ([]gallery.Category, int) {
	categories := slices.Clone(a.api.ListCategories())
	include := func(id int) {
		if _, ok := findCategory(categories, id); !ok {
			categories = append(categories, gallery.Category{ID: id, Name: strconv.Itoa(id)})
		}
	}
	include(a.defaultCategory)
	if saved, err := a.settings.Read(); err == nil && saved.Source == "category" {
		include(int(saved.SourceID))
	}
	return categories, a.defaultCategory
}

func findCategory(categories []gallery.Category, id int) (gallery.Category, bool) {
	for _, c := range categories {
		if c.ID == id {
			return c, true
		}
	}
	return gallery.Category{}, false
}

func (a *Adapter) HasCategory(id int) bool {
	categories, _ := a.ListCategories()
	_, ok := findCategory(categories, id)
	return ok
}

func (a *Adapter) CategoryName(id int) string {
	categories, _ := a.ListCategories()
	c, _ := findCategory(categories, id)
	return c.Name
}
