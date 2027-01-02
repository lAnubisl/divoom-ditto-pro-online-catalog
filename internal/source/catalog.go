package source

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"divoom-gallery-client/internal/gallery"
)

type catalogKey struct {
	kind string
	id   int64
}

type catalogData struct {
	Name  string    `json:"name"`
	Pages [][]int64 `json:"pages"`
}

type catalogEntry struct {
	mu   sync.RWMutex
	path string
	data catalogData
}

type catalogStore struct {
	retryMu sync.Mutex
	retryAt time.Time
	backoff time.Duration
	dir     string
	entries sync.Map // catalogKey -> *catalogEntry, initialized on first use
	names   sync.Map // catalogKey -> string, learned from the selectors
}

func (s *catalogStore) entry(k catalogKey) *catalogEntry {
	if v, ok := s.entries.Load(k); ok {
		return v.(*catalogEntry)
	}
	dir := "categories"
	if k.kind == "album" {
		dir = "albums"
	}
	e := &catalogEntry{path: filepath.Join(s.dir, dir, fmt.Sprintf("%d.json", k.id))}
	b, err := os.ReadFile(e.path)
	if err == nil {
		var data catalogData
		if err = json.Unmarshal(b, &data); err == nil {
			e.data = data
		}
	}
	if err != nil && !os.IsNotExist(err) {
		log.Printf("read catalog %v: %v", k, err)
	}
	actual, _ := s.entries.LoadOrStore(k, e)
	return actual.(*catalogEntry)
}

// Pages are immutable once published. Readers can use snapshots after unlocking.
func (e *catalogEntry) snapshot() catalogData {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.data
}

func (s *catalogStore) save(k catalogKey, page int, items []gallery.Item) error {
	if page < 1 || page > 10000 {
		return fmt.Errorf("invalid catalog page %d", page)
	}
	ids := make([]int64, 0, len(items))
	for _, item := range items {
		if item.Selectable(k.kind == "album") {
			ids = append(ids, item.ID)
		}
	}
	e := s.entry(k)
	e.mu.Lock()
	defer e.mu.Unlock()
	next := e.data
	if v, ok := s.names.Load(k); ok {
		next.Name = v.(string)
	}
	if next.Name == "" {
		next.Name = strconv.FormatInt(k.id, 10)
	}
	if next.Name == e.data.Name && page <= len(next.Pages) && next.Pages[page-1] != nil && slices.Equal(next.Pages[page-1], ids) {
		return nil
	}
	next.Pages = make([][]int64, max(page, len(e.data.Pages)))
	copy(next.Pages, e.data.Pages)
	next.Pages[page-1] = ids
	if err := writeCatalog(e.path, next); err != nil {
		return err
	}
	e.data = next
	return nil
}

func writeCatalog(path string, data catalogData) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".catalog-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(data)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

func (s *catalogStore) albums() []gallery.Album {
	files, err := os.ReadDir(filepath.Join(s.dir, "albums"))
	if err != nil {
		return nil
	}
	var result []gallery.Album
	for _, f := range files {
		name, ok := strings.CutSuffix(f.Name(), ".json")
		id, err := strconv.ParseInt(name, 10, 64)
		if !ok || err != nil || id <= 0 {
			continue
		}
		data := s.entry(catalogKey{"album", id}).snapshot()
		if data.Name != "" {
			result = append(result, gallery.Album{ID: id, Name: data.Name})
		}
	}
	return result
}
