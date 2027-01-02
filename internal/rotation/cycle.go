package rotation

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"divoom-gallery-client/internal/settings"
)

type cycle struct {
	next     time.Time
	interval time.Duration
	duration time.Duration
	ctx      context.Context
	cancel   context.CancelFunc

	// Mutable fields below are protected by Runner.mu.
	rescheduled   bool
	takeover      bool
	restoreCancel context.CancelFunc
}

// stop is called with Runner.mu held. A pause still restores the clock.
func (c *cycle) stop(change Change) {
	c.cancel()
	if change == ManualTakeover {
		c.takeover = true
		if c.restoreCancel != nil {
			c.restoreCancel()
		}
	}
}

func (r *Runner) executeCycle(ctx context.Context) {
	c := r.startCycle(ctx)
	if c == nil {
		return
	}
	err := r.play(c)
	cancelled := c.ctx.Err() != nil
	c.cancel()
	r.finishCycle(c, err, cancelled)
}

func (r *Runner) startCycle(ctx context.Context) *cycle {
	r.mu.Lock()
	defer r.mu.Unlock()
	// Re-read under the notification lock so a manual pause cannot be missed
	// between choosing a cycle and publishing its cancellation function.
	prefs, err := r.settings.Read()
	if err != nil || r.halted || !prefs.Enabled || ctx.Err() != nil || time.Now().Before(r.next) {
		return nil
	}
	interval, duration := prefs.Timing()
	cycleCtx, cancel := context.WithCancel(ctx)
	r.active = &cycle{ctx: cycleCtx, cancel: cancel, next: r.next, interval: interval, duration: duration}
	return r.active
}

func waitDuration(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (r *Runner) restoreClock(c *cycle) error {
	r.mu.Lock()
	if c.takeover {
		r.mu.Unlock()
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 210*time.Second)
	c.restoreCancel = cancel
	r.mu.Unlock()
	defer func() {
		cancel()
		r.mu.Lock()
		c.restoreCancel = nil
		r.mu.Unlock()
	}()
	prefs, err := r.settings.Read()
	if err == nil {
		err = r.display.ShowClock(ctx, prefs.Clock())
	}
	r.mu.Lock()
	takeover := c.takeover
	r.mu.Unlock()
	if takeover {
		return nil
	}
	if err != nil {
		return &clockRestoreError{err}
	}
	return nil
}

func (r *Runner) play(c *cycle) (err error) {
	ctx, duration := c.ctx, c.duration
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
		if clockErr := r.restoreClock(c); clockErr != nil {
			err = clockErr
		}
	}()
	if err := r.display.SendAnimation(ctx, data); err != nil {
		return fmt.Errorf("animation upload: %w", err)
	}
	log.Printf("Animation send completed; returning to clock in %s.", duration)
	return waitDuration(ctx, duration)
}

func (r *Runner) finishCycle(c *cycle, err error, cancelled bool) {
	r.mu.Lock()
	r.active = nil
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
	if !c.rescheduled {
		r.next = nextSchedule(c.next, c.interval, time.Now())
	}
	r.mu.Unlock()
	if err != nil && !cancelled {
		log.Printf("Automatic cycle: %v", err)
	}
}
