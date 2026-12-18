package bus

import (
	"context"
	"log/slog"
	"time"

	"github.com/hyperscaleav/omniglass/internal/clock"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// heardAgeTimeout bounds one pass of the heard-age write.
const heardAgeTimeout = 10 * time.Second

// heardAgeJob is the clock's name for the heard-age write.
const heardAgeJob = "heard-age"

// startHeardAge puts the heard-age write (#3633) on the clock (ADR-0419), on
// whichever server holds the job's lease, so each service has one series
// however many servers run. The pass keeps when it last worked beside what it
// writes, so no server has to remember it. A pass run twice writes the same
// age a moment apart.
func (s *Server) startHeardAge() error {
	return s.clock.Register(clock.Job{Name: heardAgeJob, Every: storage.HeardAgeEvery, Run: func(ctx context.Context, _ clock.Fire) time.Duration {
		pass, done := context.WithTimeout(ctx, heardAgeTimeout)
		_, err := s.store.RecordHeardAges(pass)
		done()
		if err != nil && ctx.Err() == nil {
			slog.Warn("heard age write failed", "facility", "ingest", "error", err.Error())
		}
		return 0
	}})
}
