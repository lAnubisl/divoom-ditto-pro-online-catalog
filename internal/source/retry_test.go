package source

import (
	"context"
	"fmt"
	"testing"
	"time"

	"divoom-gallery-client/internal/httpx"
)

func TestRetryPolicyBackoff(t *testing.T) {
	var r retryPolicy
	r.observe(context.Canceled)
	if r.paused() {
		t.Fatal("cancellation paused gallery requests")
	}

	for _, minutes := range []time.Duration{5, 10, 20, 30, 30} {
		// Simulate expiration without waiting for the real delay.
		r.retryAt = time.Time{}
		r.observe(fmt.Errorf("gallery: %w", httpx.ErrUnavailable))
		if !r.paused() || r.backoff != minutes*time.Minute {
			t.Fatalf("got delay %v, want %v", r.backoff, minutes*time.Minute)
		}
		deadline := r.retryAt
		r.observe(httpx.ErrUnavailable)
		if !r.retryAt.Equal(deadline) {
			t.Fatal("repeated failure extended active pause")
		}
	}

	r.observe(nil)
	if r.paused() || r.backoff != 0 {
		t.Fatal("success did not reset backoff")
	}
	r.observe(httpx.ErrUnavailable)
	if r.backoff != 5*time.Minute {
		t.Fatalf("delay after recovery: %v", r.backoff)
	}
}
