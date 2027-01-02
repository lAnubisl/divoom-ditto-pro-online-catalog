package source

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"sync"
	"testing"
	"time"

	"divoom-gallery-client/internal/gallery"
	"divoom-gallery-client/internal/httpx"
	"divoom-gallery-client/internal/media"
)

func TestCatalogConcurrentPages(t *testing.T) {
	store := &catalogStore{dir: t.TempDir()}
	album := catalogKey{"album", 3}
	category := catalogKey{"category", 3}
	store.names.Store(album, "Example")
	var wg sync.WaitGroup
	for i := 1; i <= 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := store.save(album, i*2, cursorItems(int64(i))); err != nil {
				t.Error(err)
			}
		}()
	}
	if err := store.save(category, 1, []gallery.Item{{ID: 99}}); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	reload := &catalogStore{dir: store.dir}
	data := reload.entry(album).snapshot()
	if data.Name != "Example" || len(data.Pages) != 24 {
		t.Fatal(data)
	}
	for i := 1; i <= 12; i++ {
		if data.Pages[i*2-2] != nil || !reflect.DeepEqual(data.Pages[i*2-1], []int64{int64(i)}) {
			t.Fatal(data)
		}
	}
	e := reload.entry(category)
	if !reflect.DeepEqual(e.snapshot().Pages, [][]int64{{}}) {
		t.Fatal(e.snapshot())
	}
	before, err := os.Stat(e.path)
	if err != nil {
		t.Fatal(err)
	}
	if err := reload.save(category, 1, nil); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(e.path)
	if err != nil || !os.SameFile(before, after) {
		t.Fatal("unchanged page rewritten")
	}
}

func cacheGIF(t *testing.T, m *media.Store, id int64) []byte {
	t.Helper()
	var b bytes.Buffer
	img := image.NewPaletted(image.Rect(0, 0, 16, 16), color.Palette{color.Gray{Y: uint8(id)}, color.White})
	if err := gif.Encode(&b, img, nil); err != nil {
		t.Fatal(err)
	}
	if err := m.Save(context.Background(), id, b.Bytes()); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestIndependentBrowsersAndAutoplay(t *testing.T) {
	ctx := context.Background()
	prefs, _ := cursorStore(t, 1, 0)
	m, err := media.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	first, second := cacheGIF(t, m, 11), cacheGIF(t, m, 12)
	cacheGIF(t, m, 33)
	cacheGIF(t, m, 44)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/GetCategoryFileListV2" {
			fmt.Fprint(w, `{"FileList":[{"GalleryId":11,"FileId":"a","FileType":1},{"GalleryId":12,"FileId":"b","FileType":1}]}`)
			return
		}
		body := new(bytes.Buffer)
		body.ReadFrom(r.Body)
		id := 33
		if bytes.Contains(body.Bytes(), []byte(`"AlbumId":4`)) {
			id = 44
		}
		fmt.Fprintf(w, `{"FileList":[{"GalleryId":%d,"FileId":"c","FileType":1}]}`, id)
	}))
	defer srv.Close()
	api := gallery.New(gallery.Options{APIURL: srv.URL})
	dir := t.TempDir()
	a := New(api, m, prefs, 3, dir)
	var wg sync.WaitGroup
	for _, id := range []int64{3, 4} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			page, _, err := a.Browse(ctx, "album", id, 1)
			if err != nil || len(page.Items) != 1 || page.Items[0].ID != 11*id {
				t.Errorf("album %d: %v %v", id, page, err)
			}
		}()
	}
	got, err := a.NextAnimation(ctx)
	wg.Wait()
	if err != nil || !bytes.Equal(got, first) {
		t.Fatalf("online: %v", err)
	}
	before, _ := prefs.Read()
	if before.Source != "category" || before.SourceID != 3 || before.PreviousItemID != 11 {
		t.Fatal(before)
	}
	srv.Close()
	a = New(api, m, prefs, 3, dir)
	for _, want := range [][]byte{first, second, first} {
		got, err := a.NextAnimation(ctx)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("offline: %v", err)
		}
	}
	for _, id := range []int64{3, 4} {
		page, more, err := a.Browse(ctx, "album", id, 1)
		if err != nil || more || len(page.Items) != 1 || page.Items[0].ID != 11*id {
			t.Fatal(page, err)
		}
	}
	after, _ := prefs.Read()
	if !reflect.DeepEqual(before, after) {
		t.Fatal("offline playback moved online cursor")
	}
}

func TestOfflineSkipsMissingAndRestoresOnline(t *testing.T) {
	prefs, _ := cursorStore(t, 1, 0)
	m, err := media.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	want := cacheGIF(t, m, 22)
	api := &testAPI{pageError: httpx.ErrUnavailable}
	a := New(api, m, prefs, 3, t.TempDir())

	if err := a.catalog.save(catalogKey{"category", 3}, 3, cursorItems(99, 22)); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		got, err := a.NextAnimation(context.Background())
		if err != nil || !bytes.Equal(got, want) {
			t.Fatal(err)
		}
	}
	if len(api.requests) != 1 {
		t.Fatal(api.requests)
	}
	api.pageError = nil
	api.items = cursorItems(22)
	a.catalog.retryAt = time.Time{}
	if _, err := a.NextAnimation(context.Background()); err != nil {
		t.Fatal(err)
	}
	v, _ := prefs.Read()
	if v.PreviousItemID != 22 || a.catalog.paused() {
		t.Fatal(v)
	}
}
