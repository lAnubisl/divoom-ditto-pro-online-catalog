// Package rotation coordinates automatic playback and clock restoration.
package rotation

import (
	"context"
	"divoom-gallery-client/internal/settings"
	"log"
	"sync"
	"time"
)

// Source owns candidate selection and persists its navigation cursor.
type Source interface {
	NextAnimation(context.Context) ([]byte, error)
}

type Runner struct {
	settings *settings.Store
	source   Source
	display  Display
	mu       sync.Mutex
	changed  chan struct{}
	next     time.Time

	active    *cycle
	lastError string
	halted    bool
}

type Change uint8

const (
	SettingsChanged Change = iota
	Reschedule
	ManualTakeover
)

func New(prefs *settings.Store, source Source, display Display) *Runner {
	return &Runner{settings: prefs, source: source, display: display, changed: make(chan struct{}, 1), next: time.Now()}
}

func (r *Runner) State() State {
	r.mu.Lock()
	defer r.mu.Unlock()
	return State{Running: r.active != nil, Error: r.lastError}
}

// Changed is called after a persisted settings change. Manual takeover cancels
// both the automatic upload and any pending clock restoration.
func (r *Runner) Changed(change Change) {
	r.mu.Lock()
	if change == Reschedule {
		r.next = time.Now()
		r.lastError = ""
		r.halted = false
		if r.active != nil {
			r.active.rescheduled = true
		}
	}
	if r.active != nil {
		if prefs, err := r.settings.Read(); err == nil && !prefs.Enabled {
			r.active.stop(change)
		}
	}
	r.mu.Unlock()
	// A single pending wakeup is enough to re-read the latest settings.
	select {
	case r.changed <- struct{}{}:
	default:
	}
}

// Start launches the scheduler and returns a channel closed when it exits.
// The application must call Start once, during startup.
func (r *Runner) Start(ctx context.Context) (<-chan struct{}, error) {
	if _, err := r.settings.Read(); err != nil {
		return nil, err
	}
	done := make(chan struct{})
	go func() { defer close(done); r.run(ctx) }()
	return done, nil
}

func (r *Runner) run(ctx context.Context) {
	for ctx.Err() == nil {
		next, err := r.nextRun()
		if err != nil {
			log.Printf("read rotation settings: %v", err)
			return
		}
		switch r.wait(ctx, next) {
		case wakeStopped:
			return
		case wakeChanged:
			continue
		case wakeScheduled:
			r.executeCycle(ctx)
		}
	}
}
