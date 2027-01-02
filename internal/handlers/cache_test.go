package handlers

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/gif"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"divoom-gallery-client/internal/gallery"
	"divoom-gallery-client/internal/media"
	"divoom-gallery-client/internal/settings"
	"divoom-gallery-client/internal/source"
)

func TestOfflineCategoryAndSignedPreview(t *testing.T) {
	dir := t.TempDir()
	prefs, err := settings.New(filepath.Join(dir, "settings.json"), settings.Defaults(3, time.Minute, time.Second))
	if err != nil {
		t.Fatal(err)
	}
	m, err := media.New(filepath.Join(dir, "media"))
	if err != nil {
		t.Fatal(err)
	}
	var data bytes.Buffer
	img := image.NewPaletted(image.Rect(0, 0, 16, 16), color.Palette{color.Black, color.White})
	if err := gif.Encode(&data, img, nil); err != nil {
		t.Fatal(err)
	}
	api := gallery.New(gallery.Options{APIURL: "http://127.0.0.1:0"})
	a := source.New(api, m, prefs, 3, filepath.Join(dir, "catalog"))
	s := New(a, nil, prefs, nil, "")
	h := s.Handler()
	get := func(path string) string {
		req := httptest.NewRequest("GET", path, nil)
		req.AddCookie(&http.Cookie{Name: "divoom_session", Value: s.token})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != 200 {
			t.Fatalf("status %d: %s", w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	req := httptest.NewRequest("GET", "/categories/animations?category=-1", nil)
	req.AddCookie(&http.Cookie{Name: "divoom_session", Value: s.token})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("unexpected status for negative category: %d", w.Code)
	}

	catalog := filepath.Join(dir, "catalog", "categories")
	if err := os.MkdirAll(catalog, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(catalog, "3.json"), []byte(`{"pages":[[42]]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := m.Save(context.Background(), 42, data.Bytes()); err != nil {
		t.Fatal(err)
	}
	html := get("/categories/animations?category=3")
	path := regexp.MustCompile(`/animations/42[?]item=[^"]+`).FindString(html)
	if path == "" || get(path) != data.String() {
		t.Fatal("signed local preview failed")
	}
}
