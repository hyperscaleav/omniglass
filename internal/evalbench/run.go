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

	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/statebench"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The server's cadences (internal/bus/server.go), in seconds: the calc tick
// every calcTickEvery, the settlement and rule sweep every
// settlementSweepEvery.
const (
	serverCalcEvery  = 1
	serverSweepEvery = 5
)

// The clocks a run can read.
const (
	// ClockWall is the real clock at the real cadence: the database
	// untouched, every figure a measurement. The default.
	ClockWall = "wall"
	// ClockSim is a simulated clock the run's database reads in place of
	// its own (installClock), moved a second per loop step, for the
	// package's own tests and a quick look in development. It changes what
	// it measures (every now() is a table read), so its report is not a
	// measurement.
	ClockSim = "sim"
)

// Config is one run's knobs.
type Config struct {
	Systems int
	// Scenario is the shipped scenario the fleet is resolved from; empty is
	// Scenario (corporate). The university's standards are the reference set
	// (#3618).
	Scenario string
	// Standard, when set, makes every system of the fleet one of this
	// standard of the scenario (#3618), each device driven at its product's
	// rates: how many of it one server holds. It names the standard alone or
	// as a variant of its parent (classroom/large); Run sets it to the
	// standard it resolves to.
	Standard string
	// FaultRate and ChurnRate are the two dials of a standard run (#3618),
	// plain multipliers on the product-rate stream, 0 meaning 1. FaultRate
	// multiplies how often devices go into and out of a fault, which moves
	// the alarms; ChurnRate multiplies how often values change without a
	// fault, which moves the evaluations they set off and nothing else.
	FaultRate, ChurnRate float64
	// SourceRoot is the source tree the run's build record reads (ReadBuild);
	// empty finds the tree the process runs in.
	SourceRoot string
	// Clock is ClockWall or ClockSim.
	Clock string
	// WarmupSeconds is how long the stream runs before the measured window
	// (-warmup): the same stream, unmeasured, so a figure covers the steady
	// state and not the start (beginSteady). 0 measures from the start.
	WarmupSeconds int
	// SimSeconds is how long the measured stream runs, in seconds of the
	// run's clock.
	SimSeconds int
	// Speed is, on ClockSim, simulated seconds per wall second; 0 runs as
	// fast as the database allows. ClockWall runs at 1.
	Speed float64
	// CalcEvery and SweepEvery are the evaluators' tick cadences in
	// seconds, the server's by default.
	CalcEvery, SweepEvery int
	// EvalBatch is the production candidate's marks or owners a batch. Zero
	// takes storage's default.
	EvalBatch int
	// Replicas is how many evaluators run, holding disjoint evaluation keys by a
	// static hash (more than one needs the wall clock).
	Replicas int
	// DropWakes is the percent of wake-ups the production candidate loses on
	// purpose, to measure its fallback to the durable marks.
	DropWakes float64
	BatchRows int
	// Actions binds the action rules (an outbox write per alarm transition,
	// a webhook delivered to a receiver the bench starts, and a person's
	// inbox) and drives the outbox worker (#3354). Off, the fleet has no
	// action rule, for the run that shows the evaluators' figures without
	// them.
	Actions bool
	// Records is the share of the components with collected keys that a
	// platform service reports as its records instead of themselves (0 to
	// 1): the records fleet, which measures what a record's values cost to
	// land and evaluate (records.go). Zero is the fleet with no records.
	Records float64
	// Unlinked is the share of those records nothing is linked to: their
	// values land with no subject and no rule evaluates them, so the digest is
	// its own.
	Unlinked float64
	// Platform adds the platform fleet (platform.go): one service that fills a
	// slot on every system and goes down in the run. It needs the wall clock.
	Platform bool
	Stream   StreamConfig
	// CapacitySteps, when set, runs the capacity mode: the fleet sizes to step
	// through, ascending, each run on the wall clock until a size does not
	// hold one tick (Systems is then the first step's).
	CapacitySteps []int
	// SaturatePaces, when set, runs the saturation mode at each fleet size
	// of CapacitySteps (or at Systems): levels of the stream at these paces,
	// ascending, each SaturateSeconds on the wall clock, until the pipeline's
	// and ingest's backlogs have both grown.
	SaturatePaces   []float64
	SaturateSeconds int
	// LandingSlots is how many batches a capacity step lands at once on each
	// replica (#3560); 0 lands on the server's count.
	LandingSlots int
	// pace is the stream's seconds a wall second (0 or 1: the real cadence),
	// ingestWorkers the landing slots each replica lands on at once (0 or 1:
	// one; the capacity mode and the saturation mode land on the server's
	// count, #3560), and probe whether the run reads its queues every second:
	// the saturation mode's knobs.
	pace          float64
	ingestWorkers int
	probe         bool
	// probeBacklog reads the queues' backlogs every second as probe does,
	// without the saturation mode's unbounded hand-off to the landing
	// slots: a capacity step's verdict reads them (#3454).
	probeBacklog bool
	// AbortLate is how far behind its schedule ingest may start before a
	// capacity step's stream is cut short; zero takes defaultAbortLate in the
	// capacity mode and never aborts otherwise.
	AbortLate time.Duration
	// Candidates are storage.EvaluatorNames to run; empty runs them all.
	Candidates []string
	// PrimaryDSN names the server to run on (the VM run); empty starts a
	// throwaway Postgres 18 container. StandbyDSN, optional, is its standby.
	PrimaryDSN, StandbyDSN string
	// DrainLimit is the most seconds, on the run's clock, of ticks with no
	// new samples the run waits after the stream for the awaited outcomes.
	DrainLimit int
	Now        time.Time
	Log        io.Writer
	// sustainCap, when set, caps every event rule's sustains (and its
	// bindings') in the seeded fleet: the package's wall-clock test, which
	// cannot wait out the shipped 15 s.
	sustainCap time.Duration
	// platformWait, when set, is how much longer the platform outage waits for
	// its last system than its turn of the window. Only a test sets it, so a slow
	// host makes the test slow and never makes it fail.
	platformWait time.Duration
	// pastLag, when set, makes a capacity run take every step whether or not
	// the one before held: the package's test of how the fleet grows, which
	// must not depend on how fast the machine running it is.
	pastLag bool
	// slowSweep, when set, makes every candidate's sweep take at least that
	// long on the wall: the package's test that a slow evaluator on the
	// simulated clock loses nothing.
	slowSweep time.Duration
	// saturateWarmup, when set, is the seconds of a saturation level left
	// out of its figures in place of defaultSaturationWarmup: the package's
	// test, whose 20-system fleet fills its queues at once.
	saturateWarmup int
}

// DefaultConfig is make eval-bench's: the 3,000-system goal at the 30 s
// production cadence.
func DefaultConfig() Config {
	return Config{Systems: 3000, Clock: ClockWall, SimSeconds: 600, BatchRows: 500, DrainLimit: 300,
		CalcEvery: serverCalcEvery, SweepEvery: serverSweepEvery, EvalBatch: 200, Actions: true,
		Stream: StreamConfig{Seed: 3340, Cadence: 30, ChangeEvery: 600, BurstUnits: 200}}
}

func oneOrUnset(r float64) bool { return r == 0 || r == 1 }

// fleet is the fleet c names once Run has resolved it (fleetOf).
func (c Config) fleet() fleetOf { return fleetOf{Scenario: c.Scenario, Standard: c.Standard} }

func (c Config) logf(format string, a ...any) {
	if c.Log != nil {
		fmt.Fprintf(c.Log, format+"\n", a...)
	}
}

// Run seeds (or finds) the fleet, then runs each candidate on a fresh copy
// of it, and returns the report.
func Run(ctx context.Context, cfg Config) (Report, error) {
	if cfg.Systems < 1 || cfg.SimSeconds < 1 || cfg.WarmupSeconds < 0 || cfg.BatchRows < 1 || cfg.Stream.Cadence < 1 || cfg.Speed < 0 || cfg.CalcEvery < 1 || cfg.SweepEvery < 1 ||
		cfg.DropWakes < 0 || cfg.DropWakes > 100 {
		return Report{}, fmt.Errorf("evalbench: config %+v: need systems, seconds, batch rows, a cadence and tick cadences of at least 1, a speed of 0 or more, and wakes dropped between 0 and 100 percent", cfg)
	}
	cfg.Replicas = max(1, cfg.Replicas)
	if cfg.Replicas > 2 {
		return Report{}, fmt.Errorf("evalbench: %d replicas: the report holds one or two (the two_replicas section)", cfg.Replicas)
	}
	if cfg.Stream.BurstUnits > 0 && cfg.Stream.BurstAt == 0 {
		// The burst lands mid-stream, a recovery's hold before the end at
		// the latest, so the queue is seen to empty.
		cfg.Stream.BurstAt = cfg.WarmupSeconds + cfg.SimSeconds/2
	}
	if len(cfg.CapacitySteps) > 0 || len(cfg.SaturatePaces) > 0 {
		if cfg.Clock != ClockWall {
			return Report{}, errors.New("evalbench: the capacity and saturation modes need the wall clock")
		}
		if len(cfg.CapacitySteps) == 0 {
			cfg.CapacitySteps = []int{cfg.Systems}
		}
		if err := validSteps(cfg.CapacitySteps); err != nil {
			return Report{}, err
		}
		cfg.Systems = cfg.CapacitySteps[0]
	}
	if cfg.Platform && (cfg.Clock != ClockWall || len(cfg.CapacitySteps) > 0 || len(cfg.SaturatePaces) > 0) {
		return Report{}, errors.New("evalbench: -platform times an outage in one run on the wall clock: leave out -clock sim, -capacity-steps and -saturate-paces")
	}
	if cfg.Replicas > 1 && cfg.Clock != ClockWall {
		return Report{}, fmt.Errorf("evalbench: %d replicas need the wall clock", cfg.Replicas)
	}
	named, err := cfg.fleetOf()
	if err != nil {
		return Report{}, err
	}
	cfg.Scenario, cfg.Standard = named.Scenario, named.Standard
	if cfg.FaultRate < 0 || cfg.ChurnRate < 0 {
		return Report{}, errors.New("evalbench: -fault-rate and -churn-rate are multipliers, 0 or more")
	}
	if cfg.Standard == "" && (!oneOrUnset(cfg.FaultRate) || !oneOrUnset(cfg.ChurnRate)) {
		return Report{}, errors.New("evalbench: -fault-rate and -churn-rate scale a standard run's rates: name one with -standard")
	}
	cfg.Stream.FaultRate = cfg.FaultRate
	switch cfg.Clock {
	case ClockWall:
		cfg.Speed = 1
	case ClockSim:
	default:
		return Report{}, fmt.Errorf("evalbench: clock %q: want %s or %s", cfg.Clock, ClockWall, ClockSim)
	}
	names := cfg.Candidates
	if len(names) == 0 {
		names = storage.EvaluatorNames()
	}
	conn := "container"
	db := &database{dsn: cfg.PrimaryDSN}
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
		GeneratedBy:   "make eval-bench (internal/evalbench)",
		Date:          cfg.Now.UTC().Format("2006-01-02"),
		Host:          Host{Host: statebench.ReadHost()},
		Measurement:   cfg.Clock == ClockWall,
		DigestVersion: DigestVersion,
		Build:         ReadBuild(cfg.SourceRoot),
		Settings: Settings{Systems: cfg.Systems, Clock: cfg.Clock, SimSeconds: cfg.SimSeconds, WarmupSeconds: cfg.WarmupSeconds, Speed: cfg.Speed, BatchRows: cfg.BatchRows,
			CalcEvery: cfg.CalcEvery, SweepEvery: cfg.SweepEvery, Replicas: cfg.Replicas, EvalBatch: cfg.EvalBatch, DropWakes: cfg.DropWakes, Actions: cfg.Actions, Connection: conn, Candidates: names,
			DrainLimitS: cfg.DrainLimit, Scenario: cfg.Scenario, Standard: cfg.Standard, ChurnRate: cfg.ChurnRate},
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

	rep.Host.SpeedLoopNanos = capacity.SpeedLoopNanos()
	if len(cfg.SaturatePaces) > 0 {
		return runSaturation(ctx, cfg, rep, db, admin, names)
	}
	if len(cfg.CapacitySteps) > 0 {
		return runCapacity(ctx, cfg, rep, db, admin, names)
	}
	fleetDB := fleetDBFor(cfg.Systems, cfg.fleet())
	if cfg.Records > 0 {
		// The records fleet is the same fleet with a service and its
		// relationships added, kept apart so a reused fleet stays without.
		fleetDB += "_records"
	}
	if cfg.Platform {
		fleetDB += "_platform"
	}
	if err := ensureDatabase(ctx, admin, fleetDB, ""); err != nil {
		return Report{}, err
	}
	fleetDSN, err := withDatabase(db.dsn, fleetDB)
	if err != nil {
		return Report{}, err
	}
	cfg.logf("fleet: %d %s systems in %s (standard %s)", cfg.Systems, cfg.Scenario, fleetDB, orNone(cfg.Standard))
	if rep.Fleet.Seed, err = prepare(ctx, fleetDSN, cfg.Systems, cfg.fleet()); err != nil {
		return Report{}, err
	}
	cfg.logf("fleet: ready in %.1f s (reused %v)", rep.Fleet.Seed.Seconds, rep.Fleet.Seed.Reused)
	if cfg.sustainCap > 0 {
		if err := capSustains(ctx, fleetDSN, cfg.sustainCap); err != nil {
			return Report{}, err
		}
	}
	fleet, err := discoverFor(ctx, fleetDSN, cfg)
	if err != nil {
		return Report{}, err
	}
	if cfg.Records > 0 {
		if err := seedRecords(ctx, fleetDSN, fleet, cfg.Records, cfg.Unlinked); err != nil {
			return Report{}, err
		}
		rep.Fleet.Records = len(fleet.Records)
		cfg.logf("fleet: %d components reported as records by %s", len(fleet.Records), recordServiceName)
	}
	if cfg.Platform {
		p, err := seedPlatform(ctx, fleetDSN)
		if err != nil {
			return Report{}, err
		}
		rep.Fleet.Platform = &p
		cfg.logf("fleet: %s fills a slot on %d systems", platformName, p.Systems)
	}
	// The hold every fault and recovery needs, from the rules driven.
	cfg.Stream.FaultHold = faultHold(fleet.LongestSustain, cfg.CalcEvery, cfg.SweepEvery, cfg.Stream.Cadence)
	cfg.DrainLimit = max(cfg.DrainLimit, 2*cfg.Stream.FaultHold)
	rep.Settings.Stream, rep.Settings.DrainLimitS = cfg.Stream, cfg.DrainLimit
	rep.Settings.LongestSustainS = fleet.LongestSustain
	if !rep.Measurement {
		rep.NotMeasured = append([]Omission{{"Anything, on this report", "it ran on the simulated clock (-clock sim), which shadows the database's time functions and so changes what it measures; only a wall-clock report is a measurement, and the docs refuse to render this one"}}, rep.NotMeasured...)
	}
	rep.Fleet.Units, rep.Fleet.Series, rep.Fleet.Members = len(fleet.Units), len(fleet.Series), fleet.Members
	rep.Fleet.BoundOwners, rep.Fleet.Driven, rep.Fleet.Undriven = fleet.BoundOwners, fleet.Driven, fleet.Undriven
	rep.EntityRAM = storage.MeasureEntityRAM(entityCount(fleet))
	cfg.logf("fleet: %d units, %d series; bound owners %v; fault hold %d s (longest sustain %.0f s)",
		len(fleet.Units), len(fleet.Series), fleet.BoundOwners, cfg.Stream.FaultHold, fleet.LongestSustain)

	for i, name := range names {
		runDB := "evalbench_run"
		if err := ensureDatabase(ctx, admin, runDB, fleetDB); err != nil {
			return Report{}, err
		}
		runDSN, err := withDatabase(db.dsn, runDB)
		if err != nil {
			return Report{}, err
		}
		cfg.logf("candidate %s: running %d s on the %s clock", name, cfg.SimSeconds, cfg.Clock)
		c, rtt, err := runCandidate(ctx, cfg, fleet, runDSN, name)
		if err != nil {
			return Report{}, fmt.Errorf("evalbench: candidate %s: %w", name, err)
		}
		if i == 0 {
			rep.Host.CommitRoundTripMs = rtt
			c.DigestCheck = DigestCheck{Result: DigestBaseline}
		} else {
			c.DigestCheck = digestCheck(rep.Candidates[0], c, cfg.Clock, holdMargin(cfg.CalcEvery, cfg.SweepEvery))
		}
		cfg.logf("candidate %s: %.1f s wall, %d samples, digest %s", name, c.WallSeconds, c.Samples, c.Digest.SHA256[:12])
		rep.Candidates = append(rep.Candidates, c)
	}
	return rep, nil
}

// entityCount is how many entries each structure is built with for the
// entity-RAM figures: the fleet's own series, but never so few that a heap
// reading is noise.
func entityCount(f *Fleet) int {
	return min(max(len(f.Series), 100_000), 3_000_000)
}

// The results of a candidate's digest check against the reference's.
const (
	DigestBaseline = "baseline" // the reference, the digest the others are held to
	DigestMatch    = "match"
	DigestMismatch = "mismatch"
	DigestVoid     = "void"
)

// DigestCheck is a candidate's digest held to the reference's: match,
// mismatch, or void with the reason the comparison does not hold.
type DigestCheck struct {
	Result string `json:"result"`
	Reason string `json:"reason,omitempty"`
}

// holdMargin is the margin the fault hold keeps beyond the sustains and the
// ticks (faultHold): a run that fell further behind its schedule than this
// may land an outcome the stream's hold did not foresee.
func holdMargin(calcEvery, sweepEvery int) time.Duration {
	return time.Duration(2*max(calcEvery, sweepEvery)) * time.Second
}

// digestCheck holds c's digest to first's, both from one run on clock. On
// the wall clock the comparison is void (lagged), not a mismatch, when
// either run fell behind its schedule by more than the hold's margin: its
// outcomes then turn on timing the hold does not cover. On the simulated
// clock lag is no condition (a second waits for its work), so the
// comparison always holds: that is the correctness check every candidate
// runs.
func digestCheck(first, c Candidate, clock string, margin time.Duration) DigestCheck {
	return holdDigest(digestSide{first, first.Name, clock, margin}, digestSide{c, c.Name, clock, margin})
}

// digestSide is one candidate of a digest comparison, with the clock and
// hold margin of the run it came from, and the name a void reason gives it.
type digestSide struct {
	c      Candidate
	name   string
	clock  string
	margin time.Duration
}

// holdDigest holds c's digest to base's, each side held to its own run:
// a side from a wall-clock run that fell behind past its run's hold margin
// voids the comparison; a side from a simulated-clock run never does.
func holdDigest(base, c digestSide) DigestCheck {
	for _, r := range []digestSide{base, c} {
		if r.clock == ClockSim {
			continue
		}
		if lag := time.Duration(r.c.BehindMaxS * float64(time.Second)); lag > r.margin {
			return DigestCheck{Result: DigestVoid, Reason: fmt.Sprintf("lagged: %s fell %.2f s behind its schedule, past the hold's %s margin", r.name, r.c.BehindMaxS, r.margin)}
		}
	}
	if c.c.Digest.SHA256 == base.c.Digest.SHA256 {
		return DigestCheck{Result: DigestMatch}
	}
	return DigestCheck{Result: DigestMismatch}
}

// notMeasured is what this run does not measure yet, and why.
func notMeasured() []Omission {
	return []Omission{
		{"Placement", "two replicas (-replicas 2) split the evaluation keys by a static hash of each key; the placement leader that would hand keys out and move them (#3269) is not built, so no key moves during a run"},
		{"Evaluation keys at ingest", "a landing is handed to the replicas in turn, as a work queue would; today's evaluator evaluates a component's event rules in the landing's transaction whichever replica holds its key; production hands each landed series to the replica holding its evaluation key, whose tick alone evaluates it and its durable mark; the calc ticks and sweeps evaluate only the keys their replica holds"},
		{"The eval-key map on one replica", "a replica holding every key filters nothing, so production's statements on one replica do not change with the map; on two, its calc claim reads the oldest marks unlocked in a window of eight times the batch and keeps its own in Go, so another replica's marks ahead by more than the window delay this one's to a later pass, and its calc depth is the whole queue's; a variable write moves no evaluation key and is not heard by the map; a component made since the build costs one read, counted as a miss"},
		{"The wake-up's transport", "a bench wake goes to its replica's pipeline in process, standing in for a core NATS publish across replicas: no network hop and no encoding is in its figures; a lost wake is a seeded draw (-drop-wakes), not a real loss"},
		{"The owner skip's blind spots", "production passes over a sample whose value its series was last evaluated at when that evaluation settled every rule on it; it forgets on any rule or binding write, move or variable write, but not on an operator clearing a rule's alarm or a planned disruption starting on a settled series, which it evaluates again only at the series' next change; a passed-over sample still spends its due mark, one delete a tick"},
		{"Crash recovery", "a durable work record's behavior after a crash is named in the candidate's own figures (crash_recovery) from the code, not measured: no run crashes a replica"},
		{"What a wake carries", "a wake carries a component event rule's samples only: calc rule inputs and system event rule inputs are still read from Postgres on every candidate"},
		{"Set-based event writes beyond the streaks", "production batches each batch's event rule streak writes (one upsert and one delete per table) and reads each rule's calc bindings for the batch in one statement, but starts and ends firings, writes their events and raises and clears their alarms per mark: whether a firing starts decides whether its alarm is raised, and a raise or clear carries its audit row, the alarm's dedup, root correlation, notifications and the health recompute, each reading what the one before wrote under the series and health locks in the documented order, so a single statement per table would change what they read"},
		{"Outcomes the digest leaves out", "the digest covers the alarms, rule events, calc state, each calc output's newest sample and the firings held at the end, not when they came nor how many output samples a calc rule wrote (on the wall clock that count is timing: a first calc tick that beats the first landing writes the seeded value first); a metric calc output that holds steady is written again once its newest row is 12 hours old, which no run of this length reaches, so that rewrite is in no digest"},
		{"WAL per phase", "ingest, the calc tick and the sweep run at once, so a WAL position read around one phase counts the others' writes; the run's WAL is measured whole and put on each cost row by its share of the statements"},
		{"CPU and I/O per evaluation", "the evaluator's CPU is this process's whole run (it includes the bench's own stream, observers and accounting), the server's is its processes' user and system time when they share this host (absent for a container or another host) and the I/O is pg_stat_io's relation block reads and writes for every backend type, WAL excluded; each is the run's, put on the cost rows by their share of the run's statements as the WAL is, so a kind's figure is its statements' share of the run, not a measured per-evaluation CPU"},
		{"Cost by window class", "a statement carries its rule kind but not its rule, so a class's wall time is measured (a unit's time shared among its rules by evaluations) and its statements, database time, WAL, CPU and I/O are its kind's, split by the class's share of the kind's wall time"},
		{"Entity RAM", "each entry is built in this process (the evaluation key map, the owner fingerprints, the owner skip and the evaluated-series map) at ids shaped like the fleet's and read as the live heap after a collection, before and after, over the entries: the structures' own cost, not the process's resident size, which the Go runtime and its garbage collector's headroom add to"},
		{"Action rules beyond notify", "an action rule's only step is notify, so no command to a simulated target is bound; the bench binds a webhook (delivered over loopback to a receiver in this process, which answers at once, so a real receiver's latency and a retry's backoff are not in the figures) and a person's inbox (written sent in the alarm's own transaction), and drives the outbox worker as the server does, one row at a time on its two-second tick; email is not bound (no mail relay)"},
		{"Delivery latency's start", "an action row is stamped when its alarm transition's transaction began (the database's now), so the latency from the alarm to the receiver includes that transaction's own duration; the database's clock is read against this process's before the run, so a database on another host is corrected for its skew to about the round trip"},
		{"Outpost-probe and platform keys", "rules on keys the push lane cannot write (reachability, the platform's own) are bound but not driven; the undriven list names them"},
	}
}

// discoverFor discovers the fleet at dsn as cfg's run drives it: on a
// standard run, each component at its product's rates (#3618).
func discoverFor(ctx context.Context, dsn string, cfg Config) (*Fleet, error) {
	products, err := standardProducts(cfg)
	if err != nil {
		return nil, err
	}
	c, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return nil, err
	}
	defer func() { _ = c.Close(ctx) }()
	f, err := discover(ctx, c)
	if err != nil || products == nil {
		return f, err
	}
	return f, driveAtProductRates(ctx, c, f, products)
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

// capSustains caps every event rule's sustains, and its bindings', at cap:
// a test's fleet only (Config.sustainCap).
func capSustains(ctx context.Context, dsn string, cap time.Duration) error {
	c, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return err
	}
	defer func() { _ = c.Close(ctx) }()
	for _, t := range []string{"component_event_rule", "component_event_rule_binding", "system_event_rule", "system_event_rule_binding"} {
		if _, err := c.Exec(ctx, `update `+t+` set fire_sustain = case when fire_sustain > $1 then $1 else fire_sustain end,
			clear_sustain = case when clear_sustain > $1 then $1 else clear_sustain end`, cap); err != nil {
			return fmt.Errorf("evalbench: cap the sustains of %s: %w", t, err)
		}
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
