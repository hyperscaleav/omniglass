// Package evalbench is `make eval-bench` (#3340, under #3249): it seeds a
// synthetic corporate fleet, drives a deterministic sample stream at the
// production cadence through the real ingest path, runs each evaluation
// candidate (storage.Evaluator) the way the server drives today's evaluators
// (a calc tick every second, a rule sweep every five), and reports each
// candidate's commit-to-outcome latency, tick lag, throughput, ingest
// latency and cost per evaluation by rule kind, with a digest of what the
// rules left behind that every candidate must match. A diagnostic, never a
// gate (ADR-0094): nothing asserts a duration.
package evalbench

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/statebench"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The server's cadences (internal/bus/server.go): the calc tick every
// calcTickEvery, the settlement and rule sweep every settlementSweepEvery.
const (
	calcEvery  = 1
	sweepEvery = 5
)

// Config is one run's knobs.
type Config struct {
	Systems int
	// SimSeconds is how long the measured stream runs, in simulated seconds.
	SimSeconds int
	// Speed is simulated seconds per wall second; 0 runs as fast as the
	// database allows.
	Speed     float64
	BatchRows int
	Stream    StreamConfig
	// Candidates are storage.EvaluatorNames to run; empty runs them all.
	Candidates []string
	// PrimaryDSN names the server to run on (the VM run); empty starts a
	// throwaway Postgres 18 container. StandbyDSN, optional, is its standby.
	PrimaryDSN, StandbyDSN string
	// DrainLimit is the most simulated seconds of ticks, with no new
	// samples, the run waits after the stream for the awaited outcomes.
	DrainLimit int
	Now        time.Time
	Log        io.Writer
}

// DefaultConfig is make eval-bench's: the 3,000-system goal at the 30 s
// production cadence.
func DefaultConfig() Config {
	return Config{Systems: 3000, SimSeconds: 600, Speed: 0, BatchRows: 500, DrainLimit: 120,
		Stream: StreamConfig{Seed: 3340, Cadence: 30, ChangeEvery: 600, FaultHold: 120}}
}

func (c Config) logf(format string, a ...any) {
	if c.Log != nil {
		fmt.Fprintf(c.Log, format+"\n", a...)
	}
}

// Run seeds (or finds) the fleet, then runs each candidate on a fresh copy
// of it, and returns the report.
func Run(ctx context.Context, cfg Config) (Report, error) {
	if cfg.Systems < 1 || cfg.SimSeconds < 1 || cfg.BatchRows < 1 || cfg.Stream.Cadence < 1 || cfg.Speed < 0 {
		return Report{}, fmt.Errorf("evalbench: config %+v: need systems, seconds, batch rows and a cadence of at least 1, and a speed of 0 or more", cfg)
	}
	names := cfg.Candidates
	if len(names) == 0 {
		names = storage.EvaluatorNames()
	}
	conn := "container"
	db := &database{dsn: cfg.PrimaryDSN, standbyDSN: cfg.StandbyDSN}
	if cfg.PrimaryDSN == "" {
		cfg.logf("postgres: starting %s", PostgresImage)
		var err error
		if db, err = startContainer(ctx); err != nil {
			return Report{}, err
		}
		defer db.stop()
	} else {
		conn = "dsn"
		if cfg.StandbyDSN != "" {
			conn = "dsn with standby"
		}
	}
	rep := Report{
		GeneratedBy: "make eval-bench (internal/evalbench)",
		Date:        cfg.Now.UTC().Format("2006-01-02"),
		Host:        Host{Host: statebench.ReadHost()},
		Settings: Settings{Systems: cfg.Systems, SimSeconds: cfg.SimSeconds, Speed: cfg.Speed, BatchRows: cfg.BatchRows,
			CalcEvery: calcEvery, SweepEvery: sweepEvery, Stream: cfg.Stream, Replicas: 1, Connection: conn, Candidates: names,
			DrainLimitS: cfg.DrainLimit},
		Accounting:  measureOverhead(100000),
		NotMeasured: notMeasured(),
	}
	admin, err := pgx.Connect(ctx, db.dsn)
	if err != nil {
		return Report{}, fmt.Errorf("evalbench: connect: %w", err)
	}
	defer func() { _ = admin.Close(ctx) }()
	if rep.Host.Postgres, rep.Host.PostgresSettings, err = serverFacts(ctx, admin); err != nil {
		return Report{}, err
	}
	if cfg.StandbyDSN != "" {
		if rep.Host.Standby, err = readStandby(ctx, cfg.StandbyDSN); err != nil {
			return Report{}, err
		}
	}

	fleetDB := fmt.Sprintf("evalbench_fleet_%d", cfg.Systems)
	if err := ensureDatabase(ctx, admin, fleetDB, ""); err != nil {
		return Report{}, err
	}
	fleetDSN, err := withDatabase(db.dsn, fleetDB)
	if err != nil {
		return Report{}, err
	}
	cfg.logf("fleet: %d corporate systems in %s", cfg.Systems, fleetDB)
	if rep.Fleet.Seed, err = prepare(ctx, fleetDSN, cfg.Systems); err != nil {
		return Report{}, err
	}
	cfg.logf("fleet: ready in %.1f s (reused %v)", rep.Fleet.Seed.Seconds, rep.Fleet.Seed.Reused)
	fleet, err := discoverAt(ctx, fleetDSN)
	if err != nil {
		return Report{}, err
	}
	rep.Fleet.Units, rep.Fleet.Series = len(fleet.Units), len(fleet.Series)
	rep.Fleet.BoundOwners, rep.Fleet.Driven, rep.Fleet.Undriven = fleet.BoundOwners, fleet.Driven, fleet.Undriven
	cfg.logf("fleet: %d units, %d series; bound owners %v", len(fleet.Units), len(fleet.Series), fleet.BoundOwners)

	for i, name := range names {
		runDB := "evalbench_run"
		if err := ensureDatabase(ctx, admin, runDB, fleetDB); err != nil {
			return Report{}, err
		}
		runDSN, err := withDatabase(db.dsn, runDB)
		if err != nil {
			return Report{}, err
		}
		cfg.logf("candidate %s: running %d simulated seconds", name, cfg.SimSeconds)
		c, rtt, err := runCandidate(ctx, cfg, fleet, runDSN, name)
		if err != nil {
			return Report{}, fmt.Errorf("evalbench: candidate %s: %w", name, err)
		}
		if i == 0 {
			rep.Host.CommitRoundTripMs = rtt
		} else {
			same := c.Digest.SHA256 == rep.Candidates[0].Digest.SHA256
			c.MatchesFirst = &same
		}
		cfg.logf("candidate %s: %.1f s wall, %d samples, digest %s", name, c.WallSeconds, c.Samples, c.Digest.SHA256[:12])
		rep.Candidates = append(rep.Candidates, c)
	}
	return rep, nil
}

// notMeasured is what this run does not measure yet, and why.
func notMeasured() []Omission {
	return []Omission{
		{"Two replicas", "every candidate runs on one node holding every owner key; the run across two replicas holding disjoint keys lands with the candidates that need it"},
		{"Ticks running beside ingest", "the loop lands a second's batches, then runs that second's calc tick and sweep, one after another; a server runs them on goroutines of their own, at once"},
		{"Outpost-probe and platform keys", "rules on keys the push lane cannot write (reachability, the platform's own) are bound but not driven; the undriven list names them"},
	}
}

// discoverAt discovers the fleet in the database at dsn.
func discoverAt(ctx context.Context, dsn string) (*Fleet, error) {
	c, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return nil, err
	}
	defer func() { _ = c.Close(ctx) }()
	return discover(ctx, c)
}

// withDatabase is dsn naming database db.
func withDatabase(dsn, db string) (string, error) {
	u, err := url.Parse(dsn)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		return "", errors.New("evalbench: the DSN must be a postgres:// URL")
	}
	u.Path = "/" + db
	return u.String(), nil
}

// ensureDatabase makes db when it is missing; with a template, it is made
// afresh from the template every time (dropped first), the template's
// sessions ended so the copy can start.
func ensureDatabase(ctx context.Context, admin *pgx.Conn, db, template string) error {
	end := `select pg_terminate_backend(pid) from pg_stat_activity where datname = $1 and pid <> pg_backend_pid()`
	if template == "" {
		var have bool
		if err := admin.QueryRow(ctx, `select exists (select 1 from pg_database where datname = $1)`, db).Scan(&have); err != nil {
			return err
		}
		if have {
			return nil
		}
		_, err := admin.Exec(ctx, `create database `+pgx.Identifier{db}.Sanitize())
		return err
	}
	for _, d := range []string{db, template} {
		if _, err := admin.Exec(ctx, end, d); err != nil {
			return err
		}
	}
	if _, err := admin.Exec(ctx, `drop database if exists `+pgx.Identifier{db}.Sanitize()); err != nil {
		return err
	}
	if _, err := admin.Exec(ctx, `create database `+pgx.Identifier{db}.Sanitize()+` template `+pgx.Identifier{template}.Sanitize()); err != nil {
		return fmt.Errorf("evalbench: copy %s: %w", template, err)
	}
	return nil
}

// readStandby reads the standby's round trip and that it is one.
func readStandby(ctx context.Context, dsn string) (*Standby, error) {
	c, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return nil, fmt.Errorf("evalbench: connect to the standby: %w", err)
	}
	defer func() { _ = c.Close(ctx) }()
	var s Standby
	var trips []time.Duration
	for range 20 {
		t := time.Now()
		if err := c.QueryRow(ctx, `select pg_is_in_recovery()`).Scan(&s.InRecovery); err != nil {
			return nil, err
		}
		trips = append(trips, time.Since(t))
	}
	s.RoundTripMs = Summarize(trips).P50Ms
	return &s, nil
}
