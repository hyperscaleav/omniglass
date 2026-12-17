package bus

import (
	"context"
	"log/slog"
	"time"

	"github.com/hyperscaleav/omniglass/internal/clock"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// recordPresenceTimeout bounds one pass of the record presence write.
const recordPresenceTimeout = 10 * time.Second

// recordPresenceJob is the clock's name for the record presence pass.
const recordPresenceJob = "record-presence"

// startRecordPresence puts the record presence pass (#3633) on the clock
// (ADR-0419), on whichever server holds the job's lease. The pass keeps when
// it last worked beside what it writes, so no server has to remember it.
func (s *Server) startRecordPresence() error {
	return s.clock.Register(clock.Job{Name: recordPresenceJob, Every: storage.HeardAgeEvery, Run: func(ctx context.Context, _ clock.Fire) time.Duration {
		pass, done := context.WithTimeout(ctx, recordPresenceTimeout)
		_, err := s.store.RecordPresencePass(pass)
		done()
		if err != nil && ctx.Err() == nil {
			slog.Warn("record presence pass failed", "facility", "ingest", "error", err.Error())
		}
		return 0
	}})
}
