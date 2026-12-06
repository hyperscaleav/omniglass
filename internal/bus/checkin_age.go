package bus

import (
	"context"
	"log/slog"
	"time"

	"github.com/hyperscaleav/omniglass/internal/clock"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// checkinAgeEvery is how often the server writes each claimed outpost's
// check-in age (#1625): half the outpost's default heartbeat, so a silent outpost's
// series steps at least twice per missed heartbeat. checkinAgeTimeout bounds
// one pass.
const (
	checkinAgeEvery   = 15 * time.Second
	checkinAgeTimeout = 10 * time.Second
)

// checkinAges is the check-in age of each outpost at now: the seconds since it
// last spoke (its last heartbeat, else its claim), as a checkin-age row on its
// platform component. An outpost whose clock reads ahead of the database's reads
// zero, never a negative age. Pure.
func checkinAges(outposts []storage.OutpostCheckin, now time.Time) []storage.PlatformMetric {
	out := make([]storage.PlatformMetric, 0, len(outposts))
	for _, n := range outposts {
		out = append(out, storage.PlatformMetric{ComponentID: n.ComponentID, Key: writerclass.CheckinAge,
			Value: max(now.Sub(n.Since).Seconds(), 0), TS: now})
	}
	return out
}

// recordCheckinAges writes every claimed outpost's check-in age at now, the
// server's word for how long each outpost has been silent. The age grows while
// an outpost sends nothing, which is the series an outpost-silent rule reads.
func (s *Server) recordCheckinAges(ctx context.Context, now time.Time) error {
	outposts, err := s.store.OutpostCheckins(ctx)
	if err != nil {
		return err
	}
	if len(outposts) == 0 {
		return nil
	}
	return s.store.RecordPlatformMetrics(ctx, checkinAges(outposts, now))
}

// checkinAgeJob is the clock's name for the check-in age write.
const checkinAgeJob = "checkin-age"

// startCheckinAge puts the check-in age write on the clock (ADR-0419): every
// checkinAgeEvery, on whichever server holds the job's lease, so one series
// per outpost is written however many servers run. A failed pass is logged
// and the next one writes the age afresh; a pass run twice writes the same
// age twice a moment apart.
func (s *Server) startCheckinAge() error {
	return s.clock.Register(clock.Job{Name: checkinAgeJob, Every: checkinAgeEvery, Run: func(ctx context.Context, _ clock.Fire) time.Duration {
		pass, done := context.WithTimeout(ctx, checkinAgeTimeout)
		err := s.recordCheckinAges(pass, time.Now())
		done()
		if err != nil && ctx.Err() == nil {
			slog.Warn("checkin age write failed", "facility", "outpost", "error", err.Error())
		}
		return 0
	}})
}
