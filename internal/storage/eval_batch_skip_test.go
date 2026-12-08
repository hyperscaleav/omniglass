package storage_test

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// The owner skip passes over a system whose rules' inputs are the ones it was
// last evaluated at. A batch that deadlocks falls back to evaluating the
// system on its own, and that evaluation moves the system on (here it clears
// the alarm), so what the batch remembered is no longer what the system was
// last evaluated at: the input coming back must be evaluated, not passed over.
func TestTheSkipForgetsASystemTheFallbackEvaluated(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	f.rule(t, "dark", `slot.projection["signal-state"] == "absent"`, `slot.projection["signal-state"] == "present"`)
	ev, err := f.gw.Evaluator("set-batch-skip")
	if err != nil {
		t.Fatal(err)
	}
	sweep := func() {
		t.Helper()
		if err := ev.Sweep(f.ctx, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	f.report(t, f.projectorN, "signal-state", "present")
	sweep()
	f.report(t, f.projectorN, "signal-state", "absent")
	sweep()
	if n := len(f.open(t)); n != 1 {
		t.Fatalf("open = %d after the signal went absent, want 1", n)
	}
	// The batch fails once (a deadlock); the system is evaluated on its own.
	var failed atomic.Bool
	f.gw.ExportSetEvaluationHook(func(string) error {
		if failed.CompareAndSwap(false, true) {
			return errors.New("injected deadlock")
		}
		return nil
	})
	f.report(t, f.projectorN, "signal-state", "present")
	sweep()
	if n := len(f.open(t)); n != 0 {
		t.Fatalf("open = %d after the signal came back, want 0", n)
	}
	f.report(t, f.projectorN, "signal-state", "absent")
	sweep()
	if n := len(f.open(t)); n != 1 {
		t.Fatalf("open = %d after the signal went absent again, want 1: the skip passed over a system whose last evaluation was at the other input", n)
	}
}
