package evalbench

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The bench's schema in the run's database: the probe row the commit
// round trip writes, and, on the simulated clock only, the clock.
//
// The simulated clock (ClockSim, for the package's own tests and a quick
// look in development): the storage layer reads one clock, the database's
// (now() in its statements, dbNow in Go), so on it the run's database reads
// a simulated one: the time functions are shadowed, in this schema put ahead
// of pg_catalog on the database's search path, by functions reading one row
// the loop moves a second at a time, so every judgment, streak and sustain
// runs on simulated time whatever the pace. The simulated clock never reads
// behind the wall clock: column defaults resolved when their table was made
// still read the real one, and a mark stamped by one must come due. It
// changes what it measures (every now() a table read, a now() that can move
// inside a transaction), which is why its report is not a measurement. The
// wall clock (ClockWall, the default) touches nothing.
const benchSchema = "og_evalbench"

var clockFuncs = []struct{ name, volatility string }{
	{"now", "stable"},
	{"transaction_timestamp", "stable"},
	{"statement_timestamp", "stable"},
	{"clock_timestamp", "volatile"},
}

// installBench makes the bench's schema and probe row in the run database,
// and on ClockSim shadows its time functions with the simulated clock, set
// to at. Connections opened afterwards read it.
func installBench(ctx context.Context, dsn, clock string, at time.Time) error {
	c, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return err
	}
	defer func() { _ = c.Close(ctx) }()
	stmts := []string{
		`create schema if not exists ` + benchSchema,
		`create table if not exists ` + benchSchema + `.probe (n bigint not null)`,
		`delete from ` + benchSchema + `.probe`,
		`insert into ` + benchSchema + `.probe values (0)`,
	}
	if clock == ClockSim {
		stmts = append(stmts, `create table if not exists `+benchSchema+`.sim (t timestamptz not null)`, `delete from `+benchSchema+`.sim`)
		for _, f := range clockFuncs {
			stmts = append(stmts, fmt.Sprintf(`create or replace function %[1]s.%[2]s() returns timestamptz
			language sql %[3]s parallel safe as $$ select t from %[1]s.sim $$`, benchSchema, f.name, f.volatility))
		}
		stmts = append(stmts, `alter database `+pgx.Identifier{c.Config().Database}.Sanitize()+
			` set search_path = `+benchSchema+`, pg_catalog, "$user", public`)
	}
	for _, s := range stmts {
		if _, err := c.Exec(ctx, s); err != nil {
			return fmt.Errorf("evalbench: install the bench schema: %w", err)
		}
	}
	if clock == ClockSim {
		_, err = c.Exec(ctx, `insert into `+benchSchema+`.sim values ($1)`, at)
	}
	return err
}

// loop is one candidate's run state.
type loop struct {
	cfg   Config
	fleet *Fleet
	ev    storage.Evaluator
	obs   *pgx.Conn
	led   *ledger
	out   *outcomes
	c     Candidate

	ingest, calcLag, sweepLag []time.Duration
	wal                       [nPhases]int64
	phaseCalls                [nPhases]int
	phaseWall                 [nPhases]time.Duration
	batch                     int
	// due is when the current second was scheduled to start on the wall,
	// zero when the loop is not paced.
	due time.Time
}

// runCandidate runs one evaluator over the stream on the database at dsn
// (a fresh copy of the fleet) and returns its figures and the commit round
// trip it read.
func runCandidate(ctx context.Context, cfg Config, fleet *Fleet, dsn, name string) (Candidate, float64, error) {
	start := time.Now().UTC().Truncate(time.Second).Add(time.Second)
	if err := installBench(ctx, dsn, cfg.Clock, start); err != nil {
		return Candidate{}, 0, err
	}
	obs, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return Candidate{}, 0, err
	}
	defer func() { _ = obs.Close(ctx) }()
	led := &ledger{}
	gw, err := storage.NewPG(ctx, dsn, secretOption(), storage.WithQueryTracer(led))
	if err != nil {
		return Candidate{}, 0, err
	}
	defer gw.Close()
	ev, err := gw.Evaluator(name)
	if err != nil {
		return Candidate{}, 0, err
	}
	rtt, err := commitRoundTrip(ctx, obs)
	if err != nil {
		return Candidate{}, 0, err
	}
	stat := statStatementsOn(ctx, obs)
	l := &loop{cfg: cfg, fleet: fleet, ev: ev, obs: obs, led: led, out: newOutcomes(), c: Candidate{Name: name, Replicas: 1}}
	stream := NewStream(cfg.Stream, fleet.Units, len(fleet.Series))

	// The fleet reports once, and the rules settle on it, unmeasured.
	if err := l.prime(ctx, stream.Prime()); err != nil {
		return Candidate{}, 0, err
	}
	if stat {
		_, _ = obs.Exec(ctx, `select pg_stat_statements_reset()`)
	}

	simStart := time.Now().UTC().Truncate(time.Second).Add(time.Second)
	wallStart := time.Now()
	if cfg.Clock == ClockWall {
		wallStart = simStart
	}
	sec := 0
	for ; sec < cfg.SimSeconds; sec++ {
		if err := ctx.Err(); err != nil {
			return Candidate{}, 0, err
		}
		now, err := l.tickClock(ctx, simStart, sec, wallStart)
		if err != nil {
			return Candidate{}, 0, err
		}
		if err := l.land(ctx, name, sec, now, stream.Step(sec)); err != nil {
			return Candidate{}, 0, err
		}
		if err := l.ticks(ctx, sec, now); err != nil {
			return Candidate{}, 0, err
		}
	}
	wall := time.Since(wallStart)
	// The ticks run on, with no new samples, until every awaited outcome
	// has come or the drain's limit is reached: at the real cadence on the
	// wall clock, unpaced on the simulated one.
	drainStart := time.Now()
	drainPace := time.Time{}
	if cfg.Clock == ClockWall {
		drainPace = wallStart
	}
	for extra := 0; extra < cfg.DrainLimit && len(l.out.pending) > 0; extra++ {
		now, err := l.tickClock(ctx, simStart, sec, drainPace)
		if err != nil {
			return Candidate{}, 0, err
		}
		if err := l.ticks(ctx, sec, now); err != nil {
			return Candidate{}, 0, err
		}
		sec++
	}
	l.c.DrainSeconds = round2(time.Since(drainStart).Seconds())
	if err := l.finish(ctx, wall, stat); err != nil {
		return Candidate{}, 0, err
	}
	return l.c, rtt, nil
}

// tickClock starts second sec. It paces the loop from wallStart (zero: no
// pacing): on the wall clock a second takes a second, on the simulated one
// 1/Speed of one. On the wall clock it returns the real time; on the
// simulated one it moves the database's clock to simStart plus sec, never
// behind the wall.
func (l *loop) tickClock(ctx context.Context, simStart time.Time, sec int, wallStart time.Time) (time.Time, error) {
	l.due = time.Time{}
	if l.cfg.Speed > 0 && !wallStart.IsZero() {
		due := wallStart.Add(time.Duration(float64(sec) / l.cfg.Speed * float64(time.Second)))
		if d := time.Until(due); d > 0 {
			time.Sleep(d)
		} else {
			l.c.BehindMaxS = max(l.c.BehindMaxS, round2(-d.Seconds()))
		}
		l.due = due
	}
	if l.cfg.Clock == ClockWall {
		return time.Now().UTC(), nil
	}
	now := simStart.Add(time.Duration(sec) * time.Second)
	if wall := time.Now().UTC().Truncate(time.Millisecond); wall.After(now) {
		l.c.BehindMaxS = max(l.c.BehindMaxS, round2(wall.Sub(now).Seconds()))
		now = wall
	}
	_, err := l.obs.Exec(ctx, `update `+benchSchema+`.sim set t = $1`, now)
	return now, err
}

// prime lands every series once at the clock's start and runs the ticks
// until the calc queue is empty, measuring nothing.
func (l *loop) prime(ctx context.Context, samples []Sample) error {
	now := time.Now().UTC()
	if l.cfg.Clock == ClockSim {
		if _, err := l.obs.Exec(ctx, `update `+benchSchema+`.sim set t = $1`, now); err != nil {
			return err
		}
	}
	for _, b := range batches(samples, l.cfg.BatchRows) {
		l.batch++
		if _, err := l.ev.Land(ctx, l.ingestBatch(fmt.Sprintf("evalbench:prime:%d", l.batch), now, b)); err != nil {
			return fmt.Errorf("prime: %w", err)
		}
	}
	for range 1000 {
		d, err := l.ev.CalcTick(ctx)
		if err != nil {
			return fmt.Errorf("prime: %w", err)
		}
		if d.Served == 0 {
			break
		}
	}
	return l.ev.Sweep(ctx, now)
}

// land lands one second's samples in batches, each timed, and awaits the
// outcomes their changes set.
func (l *loop) land(ctx context.Context, name string, sec int, now time.Time, samples []Sample) error {
	for _, b := range batches(samples, l.cfg.BatchRows) {
		l.batch++
		batch := l.ingestBatch(fmt.Sprintf("evalbench:%s:%d:%d", name, sec, l.batch), now, b)
		var res storage.LandResult
		end, err := l.phase(ctx, PhaseIngest, func(ctx context.Context) error {
			var err error
			res, err = l.ev.Land(ctx, batch)
			return err
		})
		if err != nil {
			return err
		}
		l.c.Batches++
		l.c.Samples += int64(len(b))
		l.c.Refused += len(res.Refused)
		changed := map[int]int{}
		for _, s := range b {
			if s.Changed {
				changed[s.Unit] = s.Level
			}
		}
		for u, lvl := range changed {
			for _, e := range expectationsOf(l.fleet, l.fleet.Units[u], lvl, end) {
				l.out.expect(e)
			}
		}
		if err := l.out.observe(ctx, l.obs, end); err != nil {
			return err
		}
	}
	return nil
}

// ticks runs second sec's calc tick and, on its cadence, the sweep.
func (l *loop) ticks(ctx context.Context, sec int, now time.Time) error {
	budget := time.Duration(l.cfg.CalcEvery) * time.Second
	if l.cfg.Speed > 0 {
		budget = time.Duration(float64(budget) / l.cfg.Speed)
	}
	if sec%l.cfg.CalcEvery == 0 {
		var d storage.CalcDrain
		start := time.Now()
		end, err := l.phase(ctx, PhaseCalc, func(ctx context.Context) error {
			var err error
			d, err = l.ev.CalcTick(ctx)
			return err
		})
		if err != nil {
			return err
		}
		took := end.Sub(start)
		l.calcLag = append(l.calcLag, took)
		if took > budget {
			l.c.OverBudget++
		}
		l.c.CalcDepthMax = max(l.c.CalcDepthMax, d.Depth)
		if err := l.out.observe(ctx, l.obs, end); err != nil {
			return err
		}
	}
	if sec%l.cfg.SweepEvery == 0 {
		start := time.Now()
		at := now
		if l.cfg.Clock == ClockWall {
			at = time.Now().UTC() // the server sweeps at its clock's now
		}
		end, err := l.phase(ctx, PhaseSweep, func(ctx context.Context) error { return l.ev.Sweep(ctx, at) })
		if err != nil {
			return err
		}
		l.sweepLag = append(l.sweepLag, end.Sub(start))
		if err := l.out.observe(ctx, l.obs, end); err != nil {
			return err
		}
	}
	return nil
}

// phase runs fn under phase p's accounting, with the WAL it wrote read
// around it, and returns when it ended.
func (l *loop) phase(ctx context.Context, p Phase, fn func(context.Context) error) (time.Time, error) {
	w0, err := walPosition(ctx, l.obs)
	if err != nil {
		return time.Time{}, err
	}
	start := time.Now()
	// A phase that starts after its second is over has fallen behind the
	// schedule.
	if !l.due.IsZero() {
		step := time.Duration(float64(time.Second) / l.cfg.Speed)
		if late := start.Sub(l.due.Add(step)); late > 0 {
			if l.c.BehindPhases == nil {
				l.c.BehindPhases = map[string]float64{}
			}
			l.c.BehindPhases[p.String()] = max(l.c.BehindPhases[p.String()], round2(late.Seconds()))
		}
	}
	if err := fn(l.led.on(ctx, p)); err != nil {
		return time.Time{}, fmt.Errorf("%s: %w", p, err)
	}
	end := time.Now()
	w1, err := walPosition(ctx, l.obs)
	if err != nil {
		return time.Time{}, err
	}
	l.wal[p] += w1 - w0
	l.phaseCalls[p]++
	l.phaseWall[p] += end.Sub(start)
	if p == PhaseIngest {
		l.ingest = append(l.ingest, end.Sub(start))
	}
	return end, nil
}

// batches splits samples into batches of about rows rows, never splitting a
// unit: a unit's change lands in one transaction.
func batches(samples []Sample, rows int) [][]Sample {
	var out [][]Sample
	start := 0
	for i := range samples {
		last := i == len(samples)-1 || samples[i+1].Unit != samples[i].Unit
		if last && i+1-start >= rows {
			out = append(out, samples[start:i+1])
			start = i + 1
		}
	}
	if start < len(samples) {
		out = append(out, samples[start:])
	}
	return out
}

// evalbenchSource is the source every sample lands under.
const evalbenchSource = "evalbench"

// ingestBatch is samples as the push lane lands them, at now.
func (l *loop) ingestBatch(id string, now time.Time, samples []Sample) storage.IngestBatch {
	b := storage.IngestBatch{BatchID: id, Writer: storage.PushWriter()}
	for _, s := range samples {
		ser := l.fleet.Series[s.Series]
		if ser.Lane == rules.LaneMetric {
			b.Metrics = append(b.Metrics, storage.MetricSampleWrite{OwnerKind: "component", OwnerID: ser.Owner, Key: ser.Key,
				Value: ser.Num[s.Level], Source: evalbenchSource, TS: now})
			continue
		}
		b.Properties = append(b.Properties, storage.PropertySampleWrite{OwnerKind: "component", OwnerID: ser.Owner, Key: ser.Key,
			Value: ser.Text[s.Level], Source: evalbenchSource, TS: now})
	}
	return b
}

// finish rolls the run's figures up into the candidate.
func (l *loop) finish(ctx context.Context, wall time.Duration, stat bool) error {
	c := &l.c
	c.WallSeconds = round2(wall.Seconds())
	c.Ingest, c.CalcTickLag, c.SweepLag = Summarize(l.ingest), Summarize(l.calcLag), Summarize(l.sweepLag)
	c.SamplesPerS = rate(c.Samples, wall)
	unresolved := map[storage.EvalKind]int{}
	for k := range l.out.pending {
		unresolved[k.kind]++
	}
	for _, k := range storage.EvalKinds() {
		c.Outcome = append(c.Outcome, KindOutcome{Kind: k, Latency: Summarize(l.out.latency[k]), Unresolved: unresolved[k], Superseded: l.out.superseded[k]})
	}
	var evals int64
	for p := range nPhases {
		pc := PhaseCost{Phase: p.String(), Calls: l.phaseCalls[p], WallMs: millis(l.phaseWall[p]), WALBytes: l.wal[p]}
		for k := range nKinds {
			b := &l.led.b[p][k]
			pc.Statements += b.statements.Load()
			pc.DBMs += millis(time.Duration(b.dbNanos.Load()))
		}
		pc.DBMs = round2(pc.DBMs)
		c.Phases = append(c.Phases, pc)
		for k := range nKinds {
			b := &l.led.b[p][k]
			if b.statements.Load() == 0 && b.calls.Load() == 0 {
				continue
			}
			kc := KindCost{Phase: p.String(), Calls: b.calls.Load(), Evaluations: b.evaluations.Load(), Transitions: b.transitions.Load(),
				Statements: b.statements.Load(), DBMs: millis(time.Duration(b.dbNanos.Load())), WallMs: millis(time.Duration(b.evalNanos.Load()))}
			if k > 0 {
				kc.Kind = storage.EvalKinds()[k-1]
			}
			if pc.Statements > 0 {
				kc.WALBytes = round2(float64(l.wal[p]) * float64(kc.Statements) / float64(pc.Statements))
			}
			kc.WallMsPerEval = per(kc.WallMs, kc.Evaluations)
			kc.DBMsPerEval = per(kc.DBMs, kc.Evaluations)
			kc.StmtsPerEval = per(float64(kc.Statements), kc.Evaluations)
			kc.WALPerEval = per(kc.WALBytes, kc.Evaluations)
			evals += kc.Evaluations
			c.Costs = append(c.Costs, kc)
		}
	}
	c.EvalsPerS = rate(evals, wall)
	var err error
	if c.Digest, err = readDigest(ctx, l.obs); err != nil {
		return err
	}
	if c.Replication, err = replication(ctx, l.obs); err != nil {
		return err
	}
	if stat {
		c.StatStmts = readStatStatements(ctx, l.obs)
	}
	return nil
}

// commitRoundTrip is the p50 of single-row autocommit writes: with a
// synchronous standby, the replication round trip is in it.
func commitRoundTrip(ctx context.Context, c *pgx.Conn) (float64, error) {
	var trips []time.Duration
	for range 50 {
		t := time.Now()
		if _, err := c.Exec(ctx, `update `+benchSchema+`.probe set n = n + 1`); err != nil {
			return 0, err
		}
		trips = append(trips, time.Since(t))
	}
	return Summarize(trips).P50Ms, nil
}

// statStatementsOn makes pg_stat_statements in the run's database when the
// server preloads it, and says whether it is there.
func statStatementsOn(ctx context.Context, c *pgx.Conn) bool {
	if _, err := c.Exec(ctx, `create extension if not exists pg_stat_statements`); err != nil {
		return false
	}
	var n int
	return c.QueryRow(ctx, `select count(*) from pg_stat_statements limit 1`).Scan(&n) == nil
}

// readStatStatements totals pg_stat_statements over the run's database.
func readStatStatements(ctx context.Context, c *pgx.Conn) *StatStatements {
	var s StatStatements
	if err := c.QueryRow(ctx, `select coalesce(sum(calls), 0)::bigint, coalesce(sum(total_exec_time), 0)::float8, coalesce(sum(wal_bytes), 0)::bigint
		from pg_stat_statements where dbid = (select oid from pg_database where datname = current_database())`).Scan(&s.Calls, &s.ExecMs, &s.WALBytes); err != nil {
		return nil
	}
	s.ExecMs = round2(s.ExecMs)
	return &s
}

// replication is the primary's view of its standbys.
func replication(ctx context.Context, c *pgx.Conn) ([]map[string]any, error) {
	rows, err := c.Query(ctx, `select application_name, state, sync_state,
		coalesce(extract(epoch from write_lag) * 1000, 0)::float8, coalesce(extract(epoch from flush_lag) * 1000, 0)::float8,
		coalesce(extract(epoch from replay_lag) * 1000, 0)::float8 from pg_stat_replication order by 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var name, state, sync string
		var w, f, r float64
		if err := rows.Scan(&name, &state, &sync, &w, &f, &r); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{"application_name": name, "state": state, "sync_state": sync,
			"write_lag_ms": round2(w), "flush_lag_ms": round2(f), "replay_lag_ms": round2(r)})
	}
	return out, rows.Err()
}
