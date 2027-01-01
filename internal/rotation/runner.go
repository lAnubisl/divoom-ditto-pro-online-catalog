// Package rotation coordinates automatic playback and clock restoration.
package rotation

import (
	"context"
	"divoom-gallery-client/internal/settings"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"
)

// Source owns candidate selection and persists its navigation cursor.
type Source interface {
	NextAnimation(context.Context) ([]byte, error)
}

type Runner struct {
	settings      *settings.Store
	source        Source
	display       Display
	mu            sync.Mutex
	changed       chan struct{}
	next          time.Time
	rescheduled   bool
	running       bool
	lastError     string
	halted        bool
	cancel        context.CancelFunc
	takeover      bool
	restoreCancel context.CancelFunc
}

func New(prefs *settings.Store, source Source, display Display) *Runner {
	return &Runner{settings: prefs, source: source, display: display, changed: make(chan struct{}, 1), next: time.Now()}
}

func (r *Runner) State() State {
	r.mu.Lock()
	defer r.mu.Unlock()
	return State{Running: r.running, Error: r.lastError}
}

// Changed is called after a persisted settings change. Manual takeover cancels
// both the automatic upload and any pending clock restoration.
func (r *Runner) Changed(immediate, takeover bool) {
	r.mu.Lock()
	if immediate {
		r.next = time.Now()
		r.rescheduled = true
		r.lastError = ""
		r.halted = false
	}
	prefs, err := r.settings.Read()
	if err == nil && !prefs.Enabled && r.cancel != nil {
		r.takeover = r.takeover || takeover
		r.cancel()
		if takeover && r.restoreCancel != nil {
			r.restoreCancel()
		}
	}
	r.mu.Unlock()
	select {
	case r.changed <- struct{}{}:
	default:
	}
}

func wait(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (r *Runner) restoreClock() error {
	r.mu.Lock()
	if r.takeover {
		r.mu.Unlock()
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 210*time.Second)
	r.restoreCancel = cancel
	r.mu.Unlock()
	defer func() { cancel(); r.mu.Lock(); r.restoreCancel = nil; r.mu.Unlock() }()
	prefs, err := r.settings.Read()
	if err == nil {
		err = r.display.ShowClock(ctx, prefs.Clock())
	}
	r.mu.Lock()
	takeover := r.takeover
	r.mu.Unlock()
	if takeover {
		return nil
	}
	if err != nil {
		return &clockRestoreError{err}
	}
	return nil
}

func (r *Runner) cycle(ctx context.Context, duration time.Duration) (err error) {
	if err := r.display.Lock(ctx); err != nil {
		return err
	}
	defer r.display.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	data, err := r.source.NextAnimation(ctx)
	if err != nil {
		return fmt.Errorf("next animation: %w", err)
	}
	// Cancelled source work must not start a device request.
	if err := ctx.Err(); err != nil {
		return err
	}
	defer func() {
		if clockErr := r.restoreClock(); clockErr != nil {
			err = clockErr
		}
	}()
	if err := r.display.SendAnimation(ctx, data); err != nil {
		return fmt.Errorf("animation upload: %w", err)
	}
	log.Printf("Animation send completed; returning to clock in %s.", duration)
	return wait(ctx, duration)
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
	for {
		prefs, err := r.settings.Read()
		if err != nil {
			log.Printf("read rotation settings: %v", err)
			return
		}
		r.mu.Lock()
		halted := r.halted
		r.mu.Unlock()
		if !prefs.Enabled || halted {
			if !r.waitForChange(ctx) {
				return
			}
			continue
		}
		r.mu.Lock()
		next := r.next
		r.mu.Unlock()
		scheduled, stopped := r.waitForSchedule(ctx, next)
		if stopped {
			return
		}
		if !scheduled {
			continue
		}
		cycle, ok := r.startCycle(ctx)
		if !ok {
			continue
		}
		err = r.cycle(cycle.ctx, cycle.duration)
		cancelled := cycle.ctx.Err() != nil
		cycle.cancel()
		r.finishCycle(cycle, err, cancelled)
		if ctx.Err() != nil {
			return
		}
	}
}

type scheduledCycle struct {
	next     time.Time
	interval time.Duration
	duration time.Duration
	ctx      context.Context
	cancel   context.CancelFunc
}

func (r *Runner) waitForChange(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return false
	case <-r.changed:
		return true
	}
}

func (r *Runner) waitForSchedule(ctx context.Context, next time.Time) (scheduled, stopped bool) {
	timer := time.NewTimer(time.Until(next))
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false, true
	case <-r.changed:
		return false, false
	case <-timer.C:
		return true, false
	}
}

func (r *Runner) startCycle(ctx context.Context) (scheduledCycle, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	// Re-read under the notification lock so a manual pause cannot be missed
	// between choosing a cycle and publishing its cancellation function.
	prefs, err := r.settings.Read()
	if err != nil || !prefs.Enabled || ctx.Err() != nil || time.Now().Before(r.next) {
		return scheduledCycle{}, false
	}
	interval, duration := prefs.Timing()
	cycle := scheduledCycle{next: r.next, interval: interval, duration: duration}
	// Track immediate schedule changes made while this cycle is running.
	r.rescheduled = false
	cycle.ctx, cycle.cancel = context.WithCancel(ctx)
	r.cancel = cycle.cancel
	r.takeover = false
	r.running = true
	return cycle, true
}

func (r *Runner) finishCycle(cycle scheduledCycle, err error, cancelled bool) {
	r.mu.Lock()
	r.cancel = nil
	r.running = false
	var restoreErr *clockRestoreError
	if errors.As(err, &restoreErr) {
		r.halted = true
		if saveErr := r.settings.Update(func(v *settings.Values) { v.Enabled = false }); saveErr != nil {
			log.Printf("save stopped autoplay: %v", saveErr)
		}
		r.lastError = "Could not restore the clock. Autoplay has stopped; check the device."
	} else if err != nil && !cancelled {
		r.lastError = "Automatic playback failed. We will retry in the next cycle."
	} else if err == nil {
		r.lastError = ""
	}
	if !r.rescheduled {
		r.next = cycle.next.Add(cycle.interval)
		for !r.next.After(time.Now()) {
			r.next = r.next.Add(cycle.interval)
		}
	}
	r.mu.Unlock()
	if err != nil && !cancelled {
		log.Printf("Automatic cycle: %v", err)
	}
}
