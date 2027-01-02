package source

import (
	"errors"
	"log"
	"sync"
	"time"

	"divoom-gallery-client/internal/httpx"
)

// retryPolicy shares one backoff across gallery requests for an adapter.
type retryPolicy struct {
	mu      sync.Mutex
	retryAt time.Time
	backoff time.Duration
}

func (r *retryPolicy) paused() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return time.Now().Before(r.retryAt)
}

func (r *retryPolicy) observe(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err == nil {
		r.retryAt = time.Time{}
		r.backoff = 0
		return
	}
	if !errors.Is(err, httpx.ErrUnavailable) || time.Now().Before(r.retryAt) {
		return
	}
	r.backoff = min(30*time.Minute, max(5*time.Minute, r.backoff*2))
	r.retryAt = time.Now().Add(r.backoff)
	log.Printf("Gallery unavailable, using local catalogs for %v", r.backoff)
}
