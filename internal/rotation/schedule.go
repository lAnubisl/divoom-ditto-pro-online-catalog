package rotation

import (
	"context"
	"time"
)

func (r *Runner) nextRun() time.Time {
	if !r.settings.Read().Enabled {
		return time.Time{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.halted {
		return time.Time{}
	}
	return r.next
}

type wakeReason uint8

const (
	wakeStopped wakeReason = iota
	wakeChanged
	wakeScheduled
)

func (r *Runner) wait(ctx context.Context, next time.Time) wakeReason {
	// A nil tick disables the timer while paused.
	var tick <-chan time.Time
	if !next.IsZero() {
		timer := time.NewTimer(time.Until(next))
		defer timer.Stop()
		tick = timer.C
	}
	select {
	case <-ctx.Done():
		return wakeStopped
	case <-r.changed:
		return wakeChanged
	case <-tick:
		return wakeScheduled
	}
}

// nextSchedule skips missed slots without shifting the original cadence.
// Settings validation guarantees a positive interval.
func nextSchedule(scheduled time.Time, interval time.Duration, now time.Time) time.Time {
	if now.Before(scheduled) {
		return scheduled.Add(interval)
	}
	return now.Add(interval - now.Sub(scheduled)%interval)
}
