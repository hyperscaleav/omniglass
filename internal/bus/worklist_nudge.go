package bus

import (
	"context"
	"log/slog"
	"time"

	"github.com/hyperscaleav/omniglass/internal/clock"
	"github.com/hyperscaleav/omniglass/internal/collection"
)

// worklistNudgeJob is the clock's name for the worklist nudge forwarder.
const worklistNudgeJob = "worklist-nudge"

// nudgeRetryWait is how long the forwarder waits to listen again after its
// listener fails or ends without the lease being lost.
const nudgeRetryWait = 5 * time.Second

// startWorklistNudge puts the worklist nudge forwarder on the clock (ADR-0419,
// #3268), as a long-running job rather than a periodic one: its run opens the
// store's LISTEN feed and forwards each worklist change the store announces to
// the outpost it names, as an empty message on the outpost's worklist-changed
// subject (#1945), until its context ends (the lease is lost, or the clock
// stops). Only the server holding the lease listens, so an outpost is nudged
// once per change however many servers run, and a survivor takes over within
// the lease plus a step when the holder dies.
//
// A nudge is a hint, not a delivery: one lost to an outpost that is offline,
// to a dropped publish, or to the gap while the lease moves costs that outpost
// only the wait until its scheduled pull, which still runs. The outpost
// coalesces a burst, so the bus forwards every announcement as it comes.
func (s *Server) startWorklistNudge() error {
	return s.clock.Register(clock.Job{Name: worklistNudgeJob, Every: nudgeRetryWait, Run: func(ctx context.Context, _ clock.Fire) time.Duration {
		changes, err := s.store.WorklistChanges(ctx)
		if err != nil {
			if ctx.Err() == nil {
				slog.Warn("worklist changes not listened for; retrying", "facility", "collection", "error", err.Error())
			}
			return nudgeRetryWait
		}
		if changes == nil {
			// A store with nothing to listen to: nothing to forward, ever.
			return time.Hour
		}
		for {
			select {
			case <-ctx.Done():
				return 0
			case outpost, ok := <-changes:
				if !ok {
					return nudgeRetryWait
				}
				if err := s.nc.Publish(collection.WorklistChangedSubject(outpost), nil); err != nil {
					slog.Warn("worklist nudge not sent", "facility", "collection", "outpost", outpost, "error", err.Error())
				}
			}
		}
	}})
}
