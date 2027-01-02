package source

import (
	"slices"
	"testing"

	"divoom-gallery-client/internal/gallery"
	"divoom-gallery-client/internal/settings"
)

type categoryAPI struct {
	testAPI
	categories []gallery.Category
}

func (api *categoryAPI) ListCategories() []gallery.Category { return api.categories }

func TestCategoriesFollowSourceAndSettings(t *testing.T) {
	prefs, _ := cursorStore(t, 1, 0)
	api := &categoryAPI{categories: []gallery.Category{{ID: 7, Name: "Creative"}}}
	a := New(api, nil, prefs, 42, t.TempDir())
	check := func(want []gallery.Category) {
		t.Helper()
		got, selected := a.ListCategories()
		if selected != 42 || !slices.Equal(got, want) {
			t.Fatalf("categories %v, default %d, want %v and 42", got, selected, want)
		}
		got[0].Name = "modified by caller"
	}
	check([]gallery.Category{{ID: 7, Name: "Creative"}, {ID: 42, Name: "42"}, {ID: 3, Name: "3"}})
	if a.CategoryName(7) != "Creative" || !a.HasCategory(3) {
		t.Fatal("incorrect category lookup")
	}
	api.categories = []gallery.Category{{ID: 42, Name: "New tab"}}
	if err := prefs.Update(func(v *settings.Values) { v.SourceID = 42 }); err != nil {
		t.Fatal(err)
	}
	check(api.categories)
	if a.HasCategory(3) || a.HasCategory(7) || a.CategoryName(42) != "New tab" {
		t.Fatal("stale category lookup")
	}
}
