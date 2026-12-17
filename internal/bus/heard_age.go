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

// heardAges runs the heard-age pass (#3633) and remembers one that failed.
type heardAges struct {
	// missedSince is when the last pass that worked finished, set while
	// passes fail and zero otherwise. A failed pass often means the database
	// is away, when no push can land either, so the next pass that works
	// takes all of that time as time nobody was listening.
	missedSince time.Time
}

// record writes every pushed service's heard age at now. previous is when
// the job last finished, on this server or another.
func (h *heardAges) record(ctx context.Context, store Store, now, previous time.Time) error {
	if !h.missedSince.IsZero() {
		previous = h.missedSince
	}
	if _, err := store.RecordHeardAges(ctx, now, previous); err != nil {
		h.missedSince = previous
		return err
	}
	h.missedSince = time.Time{}
	return nil
}

// startHeardAge puts the heard-age write on the clock (ADR-0419), on
// whichever server holds the job's lease, so each service has one series
// however many servers run. The clock keeps when the job last finished in the
// database, which is how a server that has just started knows how long nobody
// was listening. A pass run twice writes the same age a moment apart.
func (s *Server) startHeardAge() error {
	var h heardAges
	return s.clock.Register(clock.Job{Name: heardAgeJob, Every: storage.HeardAgeEvery, Run: func(ctx context.Context, f clock.Fire) time.Duration {
		pass, done := context.WithTimeout(ctx, heardAgeTimeout)
		err := h.record(pass, s.store, time.Now(), f.Previous)
		done()
		if err != nil && ctx.Err() == nil {
			slog.Warn("heard age write failed", "facility", "ingest", "error", err.Error())
		}
		return 0
	}})
}
