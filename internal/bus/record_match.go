package bus

import (
	"context"
	"log/slog"
	"time"

	"github.com/hyperscaleav/omniglass/internal/clock"
)

// recordMatchTimeout bounds one matching pass.
const recordMatchTimeout = 30 * time.Second

// recordMatchEvery is how often the matching pass looks for something to do:
// about how long a person waits for a new record's match to show. An idle
// pass is one small read.
const recordMatchEvery = 5 * time.Second

// recordMatchJob is the clock's name for the matching pass.
const recordMatchJob = "record-match"

// startRecordMatch puts the matching pass (#3760) on the clock (ADR-0419), on
// whichever server holds the job's lease. What is due is kept in the
// database, so a pass that fails or stops early loses nothing: the next one
// reads the same marks.
func (s *Server) startRecordMatch() error {
	return s.clock.Register(clock.Job{Name: recordMatchJob, Every: recordMatchEvery, Run: func(ctx context.Context, _ clock.Fire) time.Duration {
		pass, done := context.WithTimeout(ctx, recordMatchTimeout)
		res, err := s.store.MatchRecords(pass)
		if serr := s.store.SettleRecordValues(pass); serr != nil && ctx.Err() == nil {
			slog.Warn("giving a record's stored values their subject stopped", "facility", "ingest", "error", serr.Error())
		}
		done()
		if err != nil && ctx.Err() == nil {
			slog.Warn("record matching pass failed", "facility", "ingest", "error", err.Error())
		}
		if res.Proposed > 0 {
			slog.Info("records matched by their driver wait for approval", "facility", "ingest", "waiting", res.Proposed, "looked_at", res.Looked)
		}
		return 0
	}})
}
