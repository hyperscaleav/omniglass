package bus

import (
	"context"
	"log/slog"
	"time"

	"github.com/hyperscaleav/omniglass/internal/clock"
	"github.com/hyperscaleav/omniglass/internal/collection"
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
// platform component. The age is the database's clock at the read minus the
// database's stamp, so it is right whatever the server's own clock says (#3738).
// A stamp ahead of the database's clock reads zero, never a negative age. Pure.
func checkinAges(outposts []storage.OutpostCheckin) []storage.PlatformMetric {
	out := make([]storage.PlatformMetric, 0, len(outposts))
	for _, n := range outposts {
		out = append(out, storage.PlatformMetric{ComponentID: n.ComponentID, Key: writerclass.CheckinAge,
			Value: max(n.Now.Sub(n.Since).Seconds(), 0), TS: n.Now})
	}
	return out
}

// releaseSkews is the release-skew of each outpost that has checked in and
// named a release (#3421): the server's account of whether it can work with
// the outpost. Outposts that have not, or that name no release, get no reading.
// Pure.
func releaseSkews(server string, outposts []storage.OutpostCheckin) []storage.PlatformMetric {
	var out []storage.PlatformMetric
	for _, n := range outposts {
		if !n.Heard || n.Release == "" {
			continue
		}
		out = append(out, storage.PlatformMetric{ComponentID: n.ComponentID, Key: writerclass.ReleaseSkew,
			Value: releaseSkew(server, n.Release), TS: n.Now})
	}
	return out
}

// releaseSkew is 0 when an outpost's release works with the server's and is the
// same, 1 when it works but is a patch apart, 2 when it does not work and the
// outpost needs an upgrade. It applies collection.Compatible and
// collection.ReleaseDiffers, the one rule both sides use. Pure.
func releaseSkew(server, outpost string) float64 {
	switch {
	case !collection.Compatible(server, outpost):
		return 2
	case collection.ReleaseDiffers(server, outpost):
		return 1
	}
	return 0
}

// recordCheckinAges writes every claimed outpost's check-in age at the
// database's time, the server's word for how long each outpost has been silent. The age grows while
// an outpost sends nothing, which is the series an outpost-silent rule reads.
// It writes each outpost's release skew in the same pass (#3421).
func (s *Server) recordCheckinAges(ctx context.Context) error {
	outposts, err := s.store.OutpostCheckins(ctx)
	if err != nil {
		return err
	}
	if len(outposts) == 0 {
		return nil
	}
	return s.store.RecordPlatformMetrics(ctx, append(checkinAges(outposts), releaseSkews(s.release, outposts)...))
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
		err := s.recordCheckinAges(pass)
		done()
		if err != nil && ctx.Err() == nil {
			slog.Warn("checkin age write failed", "facility", "outpost", "error", err.Error())
		}
		return 0
	}})
}
