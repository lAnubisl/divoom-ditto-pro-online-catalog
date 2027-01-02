package rotation

import (
	"context"
	"errors"
	"testing"
	"time"

	"divoom-gallery-client/internal/gallery"
	"divoom-gallery-client/internal/settings"
)

func TestNextSchedule(t *testing.T) {
	start := time.Unix(100, 0)
	for _, tc := range []struct{ elapsed, want time.Duration }{
		{0, time.Minute},
		{time.Minute, 2 * time.Minute},
		{10*time.Hour + time.Second, 10*time.Hour + time.Minute},
	} {
		if got := nextSchedule(start, time.Minute, start.Add(tc.elapsed)); !got.Equal(start.Add(tc.want)) {
			t.Errorf("elapsed %v: got %v, want %v", tc.elapsed, got.Sub(start), tc.want)
		}
	}
}

func TestRescheduleDuringCycle(t *testing.T) {
	r := New(newPreferences(t), nil, nil)
	c := r.startCycle(context.Background())
	if c == nil || !r.State().Running {
		t.Fatal("cycle did not start")
	}
	defer c.cancel()
	r.Changed(Reschedule)
	next := r.next
	if c.ctx.Err() != nil {
		t.Fatal("reschedule interrupted playback")
	}
	r.finishCycle(c, nil, false)
	if r.State().Running || !r.next.Equal(next) || next.After(time.Now()) {
		t.Fatal("cycle completion discarded immediate schedule")
	}
}

type restoringDisplay struct {
	testDisplay
	onRestore func(context.Context) error
}

func (d *restoringDisplay) ShowClock(ctx context.Context, _ settings.Clock) error {
	d.restored = true
	return d.onRestore(ctx)
}

func TestPauseThenManualTakeover(t *testing.T) {
	prefs := newPreferences(t)
	d := &restoringDisplay{}
	r := New(prefs, &testSource{items: []gallery.Item{{ID: 1}}}, d)
	d.onSend = func() {
		if err := prefs.Update(func(v *settings.Values) { v.Enabled = false }); err != nil {
			t.Fatal(err)
		}
		r.Changed(SettingsChanged)
	}
	d.onRestore = func(ctx context.Context) error {
		if ctx.Err() != nil || r.active.ctx.Err() == nil {
			t.Fatal("pause should cancel playback only")
		}
		r.Changed(ManualTakeover)
		if ctx.Err() == nil {
			t.Fatal("manual command did not cancel clock restoration")
		}
		return ctx.Err()
	}
	r.executeCycle(context.Background())
	if !d.restored || d.locked || r.State() != (State{}) {
		t.Fatalf("unexpected state after takeover: %+v", r.State())
	}
}

func TestRestoreFailureHaltsUntilResume(t *testing.T) {
	prefs := newPreferences(t)
	d := &testDisplay{failure: errors.New("upload"), restoreError: errors.New("clock")}
	r := New(prefs, &testSource{items: []gallery.Item{{ID: 1}}}, d)
	r.executeCycle(context.Background())
	v, err := prefs.Read()
	if err != nil || v.Enabled || r.State().Error == "" {
		t.Fatalf("failed to stop: %+v, %v", r.State(), err)
	}
	if err := prefs.Update(func(v *settings.Values) { v.Enabled = true }); err != nil {
		t.Fatal(err)
	}
	if next, err := r.nextRun(); err != nil || !next.IsZero() {
		t.Fatal("halted runner scheduled playback")
	}
	r.Changed(Reschedule)
	if next, err := r.nextRun(); err != nil || next.IsZero() || r.State().Error != "" {
		t.Fatal("resume did not clear halt")
	}
}
