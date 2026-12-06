package bus

import (
	"context"
	"log/slog"
	"time"

	"github.com/hyperscaleav/omniglass/internal/clock"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// commandHealthEvery is how often the server reads the fleet's command queues
// and writes their health on each outpost's platform component (#1626), on the
// check-in age's cadence. commandHealthTimeout bounds one pass.
const (
	commandHealthEvery   = 15 * time.Second
	commandHealthTimeout = 10 * time.Second
)

// recordCommandQueueHealth reads every outpost's command queue over the window
// since the previous pass's read and writes it as platform metrics. It answers
// the read's time, the next pass's since; a failed read keeps since, so the
// next pass's window covers this one's. A failed write after a good read
// moves since on: the window's counts are lost rather than counted twice.
func (s *Server) recordCommandQueueHealth(ctx context.Context, since time.Time) (time.Time, error) {
	read, err := s.store.CommandQueueHealth(ctx, since)
	if err != nil {
		return since, err
	}
	rows := storage.CommandQueueMetrics(read, since)
	if len(rows) == 0 {
		return read.Now, nil
	}
	return read.Now, s.store.RecordPlatformMetrics(ctx, rows)
}

// commandHealthJob is the clock's name for the command queue health write.
const commandHealthJob = "command-health"

// startCommandHealth puts the command queue health write on the clock
// (ADR-0419): every commandHealthEvery, on whichever server holds the job's
// lease, holding the window between its passes. A server that takes the lease
// starts with no window, so its first pass writes the gauges alone: the counts
// of the interval the lease moved in are lost rather than counted twice. A
// failed pass is logged and the next one reads afresh.
func (s *Server) startCommandHealth() error {
	var since time.Time
	var heldUnder uint64
	return s.clock.Register(clock.Job{Name: commandHealthJob, Every: commandHealthEvery, Run: func(ctx context.Context, f clock.Fire) time.Duration {
		if f.Token != heldUnder {
			since, heldUnder = time.Time{}, f.Token
		}
		pass, done := context.WithTimeout(ctx, commandHealthTimeout)
		next, err := s.recordCommandQueueHealth(pass, since)
		done()
		since = next
		if err != nil && ctx.Err() == nil {
			slog.Warn("command queue health write failed", "facility", "command", "error", err.Error())
		}
		return 0
	}})
}
