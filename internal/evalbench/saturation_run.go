package evalbench

import (
	"context"
	"fmt"
	"math"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/capacity"
)

// defaultSaturateSeconds is how long each level of the drive runs.
const defaultSaturateSeconds = 120

// runSaturation drives each candidate's queues at each fleet size of
// cfg.CapacitySteps: a level per pace of cfg.SaturatePaces, ascending, each a
// fresh copy of the fleet on the wall clock with ingest on the server's
// landing slots, until the pipeline's and ingest's backlogs have both grown
// (driving harder says no more). Each size records every level and each
// queue's measured maximum. A size that cannot be run ends the run, and the
// sizes that finished stay in the report.
func runSaturation(ctx context.Context, cfg Config, rep Report, db *database, admin *pgx.Conn, names []string) (Report, error) {
	if err := validSteps(cfg.CapacitySteps); err != nil {
		return Report{}, err
	}
	if cfg.CapacitySteps[0] < 1 {
		return Report{}, fmt.Errorf("saturation: steps %v: a saturation run needs fleets of at least 1 system", cfg.CapacitySteps)
	}
	paces := slices.Clone(cfg.SaturatePaces)
	for i, p := range paces {
		if p <= 0 || (i > 0 && p <= paces[i-1]) {
			return Report{}, fmt.Errorf("saturation: paces %v: want ascending paces above 0", paces)
		}
	}
	if cfg.SaturateSeconds <= 0 {
		cfg.SaturateSeconds = defaultSaturateSeconds
	}
	rep.Settings.CapacitySteps, rep.Settings.SaturatePaces, rep.Settings.SaturateSeconds = cfg.CapacitySteps, paces, cfg.SaturateSeconds
	results := make([]SaturationResult, len(names))
	for i, n := range names {
		results[i] = SaturationResult{Candidate: n, Replicas: cfg.Replicas}
	}
	finish := func(err error) (Report, error) {
		rep.Saturation = append(rep.Saturation, results...)
		return rep, err
	}
	prev := ""
	for _, size := range cfg.CapacitySteps {
		fleet, fleetDB, err := growFleet(ctx, cfg, &rep, db, admin, size, prev)
		if err != nil {
			for i := range results {
				results[i].Fleets = append(results[i].Fleets, SaturationFleet{Systems: size, Failed: err.Error()})
			}
			return finish(err)
		}
		prev = fleetDB
		rep.Fleet.Units, rep.Fleet.Series = len(fleet.Units), len(fleet.Series)
		for i, name := range names {
			sf := SaturationFleet{Systems: size}
			for _, pace := range paces {
				lv, err := saturationLevel(ctx, cfg, db, admin, fleet, fleetDB, name, size, pace)
				if err != nil {
					sf.Failed = err.Error()
					results[i].Fleets = append(results[i].Fleets, sf)
					return finish(err)
				}
				cfg.logf("saturation: %s at %d systems, pace %.2f: %s", name, size, pace, levelLine(lv))
				sf.Levels = append(sf.Levels, lv)
				if everyQueueGaveOut(sf.Levels) {
					break
				}
			}
			for _, q := range saturationQueues {
				m, reached := maximumOf(q, sf.Levels)
				sf.Max = append(sf.Max, QueueMax{Queue: q, Unit: queueUnits[q], PerS: round4(m), Reached: reached})
			}
			results[i].Fleets = append(results[i].Fleets, sf)
		}
	}
	return finish(nil)
}

// saturationLevel is one level: the candidate on a fresh copy of the fleet,
// the stream at pace of its seconds a wall second, ingest on the server's
// landing slots, every queue read each second. The fault hold is stretched
// by the pace, so a fault still outlasts its rule's sustain on the wall.
func saturationLevel(ctx context.Context, cfg Config, db *database, admin *pgx.Conn, fleet *Fleet, fleetDB, name string, size int, pace float64) (SaturationLevel, error) {
	runDB := "evalbench_run"
	if err := ensureDatabase(ctx, admin, runDB, fleetDB); err != nil {
		return SaturationLevel{}, err
	}
	runDSN, err := withDatabase(db.dsn, runDB)
	if err != nil {
		return SaturationLevel{}, err
	}
	c := cfg
	c.Systems, c.SimSeconds, c.WarmupSeconds, c.DrainLimit, c.AbortLate = size, cfg.SaturateSeconds, 0, 0, 0
	c.pace, c.probe, c.ingestWorkers = pace, true, capacity.DefaultDeployment().IngestSlots
	c.Stream.BurstUnits, c.Stream.BurstShare, c.Stream.BurstAt = 0, 0, 0
	c.Stream.FaultHold = faultHold(fleet.LongestSustain, cfg.CalcEvery, cfg.SweepEvery, cfg.Stream.Cadence) * int(math.Ceil(pace))
	l, _, err := runCandidate(ctx, c, fleet, runDSN, name)
	if err != nil {
		return SaturationLevel{}, fmt.Errorf("saturation: %s at %d systems, pace %.2f: %w", name, size, pace, err)
	}
	lv := SaturationLevel{Pace: pace, Seconds: float64(c.SimSeconds), Aborted: l.Aborted}
	warmup := defaultSaturationWarmup
	if cfg.saturateWarmup > 0 {
		warmup = cfg.saturateWarmup
	}
	for _, q := range saturationQueues {
		lv.Queues = append(lv.Queues, levelQueue(q, l.probes, warmup))
	}
	return lv, nil
}

func levelLine(lv SaturationLevel) string {
	s := ""
	for _, q := range lv.Queues {
		held := "held"
		if !q.Bounded {
			held = "grew"
		}
		s += fmt.Sprintf("%s %.1f/s (backlog %s at %.1f/s); ", q.Queue, q.CompletedPerS, held, q.BacklogPerS)
	}
	return s
}
