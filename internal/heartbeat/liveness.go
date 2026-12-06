package heartbeat

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Probe is one check the liveness gate runs: a name for the log, and a check
// that returns nil when what it reads is healthy.
type Probe struct {
	Name  string
	Check func(ctx context.Context) error
}

// Liveness is the gate of WithLiveness over probes: it runs every one (so the
// log names each failure, not the first) and fails when any does.
func Liveness(probes ...Probe) func(ctx context.Context) error {
	return func(ctx context.Context) error {
		var errs []error
		for _, p := range probes {
			if err := p.Check(ctx); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", p.Name, err))
			}
		}
		return errors.Join(errs...)
	}
}

// TickProbe reads a shared tick's progress: it passes while the tick's last
// finished pass (last, zero when none) is within maxAge of now. A tick that
// has not passed yet is given maxAge from started, the process's start, to
// make its first pass. now is the clock; a test passes its own.
func TickProbe(name string, last func() time.Time, started time.Time, maxAge time.Duration, now func() time.Time) Probe {
	return Probe{Name: name, Check: func(context.Context) error {
		at := last()
		if at.IsZero() {
			at = started
		}
		if age := now().Sub(at); age > maxAge {
			return fmt.Errorf("last pass %s ago, more than %s", age.Round(time.Second), maxAge)
		}
		return nil
	}}
}
