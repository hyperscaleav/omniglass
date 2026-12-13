package bus

import (
	"context"
	"log/slog"
	"time"

	"github.com/hyperscaleav/omniglass/internal/clock"
)

// missingValuesEvery is how often the server judges every polled, starred
// value for missing data (#3564): the shortest poll worth judging is a few
// seconds, and a value reads missing after several intervals, so half a
// minute keeps a reading close without a write per second. missingValuesTimeout
// bounds one pass.
const (
	missingValuesEvery   = 30 * time.Second
	missingValuesTimeout = 20 * time.Second
	missingValuesJob     = "missing-values"
)

// missingRecorder is the store's one call for the pass. It is asked of the
// store at run time, so a store without it (a test's, a server of another
// kind) skips the pass instead of every store having to carry it.
type missingRecorder interface {
	RecordMissingValues(ctx context.Context, now time.Time) error
}

// startMissingValues puts the missing-data pass on the clock (ADR-0419): every
// missingValuesEvery, on whichever server holds the job's lease, it writes each
// starred polled value's value-missing reading. A failed pass is logged and the
// next one writes afresh.
func (s *Server) startMissingValues() error {
	rec, ok := s.store.(missingRecorder)
	if !ok {
		return nil
	}
	return s.clock.Register(clock.Job{Name: missingValuesJob, Every: missingValuesEvery, Run: func(ctx context.Context, _ clock.Fire) time.Duration {
		pass, done := context.WithTimeout(ctx, missingValuesTimeout)
		err := rec.RecordMissingValues(pass, time.Now())
		done()
		if err != nil && ctx.Err() == nil {
			slog.Warn("missing value pass failed", "facility", "freshness", "error", err.Error())
		}
		return 0
	}})
}
