package evalbench

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The run loop. On the wall clock it runs as a server does
// (internal/bus/server.go): ingest, the calc tick and the sweep each on a
// goroutine of its own, on the gateway's pool, at their own cadences, the
// ticks on tickers that drop a tick a slow pass overran. Ingest lands each
// second's samples at that second, in order, however late. Each goroutine
// reads outcomes on its own observer connection. On the simulated clock
// (a development look) the three run one after another a second at a time,
// the clock moved between seconds, so a run is the same whatever the pace.

// loop is one candidate's run state. Every field a goroutine writes is its
// own: the per-phase arrays by phase index, the ingest totals by the ingest
// goroutine, the calc figures by the calc goroutine; outcomes lock.
type loop struct {
	cfg   Config
	fleet *Fleet
	ev    storage.Evaluator
	obs   *pgx.Conn
	led   *ledger
	out   *outcomes
	name  string
	c     Candidate

	ingest, calcLag, sweepLag []time.Duration
	phaseCalls                [nPhases]int
	phaseWall                 [nPhases]time.Duration
	behind                    [nPhases]time.Duration
	batch                     int
	calcOver, sweepOver       int
	calcDepthMax              int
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
	ev, err := gw.EvaluatorWith(name, storage.EvaluatorOptions{Workers: cfg.Workers, BatchSize: cfg.EvalBatch})
	if err != nil {
		return Candidate{}, 0, err
	}
	rtt, err := commitRoundTrip(ctx, obs)
	if err != nil {
		return Candidate{}, 0, err
	}
	stat := statStatementsOn(ctx, obs)
	l := &loop{cfg: cfg, fleet: fleet, ev: ev, obs: obs, led: led, out: newOutcomes(), name: name, c: Candidate{Name: name, Replicas: 1}}
	stream := NewStream(cfg.Stream, fleet.Units, len(fleet.Series))

	// The fleet reports once, and the rules settle on it, unmeasured.
	if err := l.prime(ctx, stream.Prime()); err != nil {
		return Candidate{}, 0, err
	}
	if stat {
		_, _ = obs.Exec(ctx, `select pg_stat_statements_reset()`)
	}
	w0, err := walPosition(ctx, obs)
	if err != nil {
		return Candidate{}, 0, err
	}
	var wall, drain time.Duration
	if cfg.Clock == ClockWall {
		wall, drain, err = l.runConcurrent(ctx, dsn, stream)
	} else {
		wall, drain, err = l.runSerial(ctx, stream)
	}
	if err != nil {
		return Candidate{}, 0, err
	}
	w1, err := walPosition(ctx, obs)
	if err != nil {
		return Candidate{}, 0, err
	}
	l.c.WALBytes = w1 - w0
	l.c.DrainSeconds = round2(drain.Seconds())
	if err := l.finish(ctx, wall, stat); err != nil {
		return Candidate{}, 0, err
	}
	return l.c, rtt, nil
}

// runConcurrent is the wall-clock run: three goroutines, as a server runs
// them. It returns the stream's wall time and the drain's.
func (l *loop) runConcurrent(ctx context.Context, dsn string, stream *Stream) (time.Duration, time.Duration, error) {
	var conns [nPhases]*pgx.Conn
	for p := range nPhases {
		c, err := pgx.Connect(ctx, dsn)
		if err != nil {
			return 0, 0, err
		}
		defer func() { _ = c.Close(context.Background()) }()
		conns[p] = c
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		wg       sync.WaitGroup
		errOnce  sync.Once
		firstErr error
	)
	fail := func(err error) {
		errOnce.Do(func() { firstErr = err; cancel() })
	}
	stop := make(chan struct{})
	start := time.Now().Truncate(time.Second).Add(time.Second)
	ticker := func(p Phase, every int, pass func(context.Context, *pgx.Conn, time.Time) error) {
		defer wg.Done()
		time.Sleep(time.Until(start))
		t := time.NewTicker(time.Duration(every) * time.Second)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ctx.Done():
				return
			case tick := <-t.C:
				l.late(p, time.Since(tick))
				if err := pass(ctx, conns[p], tick); err != nil {
					fail(err)
					return
				}
			}
		}
	}
	wg.Add(2)
	go ticker(PhaseCalc, l.cfg.CalcEvery, func(ctx context.Context, c *pgx.Conn, _ time.Time) error { return l.calcPass(ctx, c) })
	go ticker(PhaseSweep, l.cfg.SweepEvery, func(ctx context.Context, c *pgx.Conn, _ time.Time) error {
		return l.sweepPass(ctx, c, time.Now().UTC()) // the server sweeps at its clock's now
	})

	ingestDone := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer close(ingestDone)
		for sec := 0; sec < l.cfg.SimSeconds; sec++ {
			due := start.Add(time.Duration(sec) * time.Second)
			if d := time.Until(due); d > 0 {
				select {
				case <-time.After(d):
				case <-ctx.Done():
					return
				}
			}
			l.late(PhaseIngest, time.Since(due))
			if err := l.land(ctx, conns[PhaseIngest], sec, time.Now().UTC(), stream.Step(sec)); err != nil {
				fail(err)
				return
			}
		}
	}()
	<-ingestDone
	wall := time.Since(start)
	// The ticks run on, with no new samples, until every awaited outcome
	// has come or the drain's limit is reached.
	drainStart := time.Now()
	limit := time.Duration(l.cfg.DrainLimit) * time.Second
	for ctx.Err() == nil && l.out.len() > 0 && time.Since(drainStart) < limit {
		time.Sleep(100 * time.Millisecond)
	}
	close(stop)
	wg.Wait()
	if firstErr != nil {
		return 0, 0, firstErr
	}
	return wall, time.Since(drainStart), ctx.Err()
}

// runSerial is the simulated-clock run: each second's batches, then its
// calc tick and, on its cadence, its sweep, one after another, the
// database's clock moved between seconds and the loop paced to Speed.
func (l *loop) runSerial(ctx context.Context, stream *Stream) (time.Duration, time.Duration, error) {
	simStart := time.Now().UTC().Truncate(time.Second).Add(time.Second)
	wallStart := time.Now()
	sec := 0
	step := func(paced bool, samples func() []Sample) error {
		now, err := l.simClock(ctx, simStart, sec, wallStart, paced)
		if err != nil {
			return err
		}
		if samples != nil {
			if err := l.land(ctx, l.obs, sec, now, samples()); err != nil {
				return err
			}
		}
		if sec%l.cfg.CalcEvery == 0 {
			if err := l.calcPass(ctx, l.obs); err != nil {
				return err
			}
		}
		if sec%l.cfg.SweepEvery == 0 {
			if err := l.sweepPass(ctx, l.obs, now); err != nil {
				return err
			}
		}
		sec++
		return nil
	}
	for sec < l.cfg.SimSeconds {
		s := sec
		if err := step(true, func() []Sample { return stream.Step(s) }); err != nil {
			return 0, 0, err
		}
	}
	wall := time.Since(wallStart)
	drainStart := time.Now()
	for extra := 0; extra < l.cfg.DrainLimit && l.out.len() > 0; extra++ {
		if err := step(false, nil); err != nil {
			return 0, 0, err
		}
	}
	return wall, time.Since(drainStart), nil
}

// simClock starts simulated second sec: it paces the loop to Speed from
// wallStart when paced, and moves the database's clock to simStart plus
// sec, never behind the wall.
func (l *loop) simClock(ctx context.Context, simStart time.Time, sec int, wallStart time.Time, paced bool) (time.Time, error) {
	if paced && l.cfg.Speed > 0 {
		due := wallStart.Add(time.Duration(float64(sec) / l.cfg.Speed * float64(time.Second)))
		if d := time.Until(due); d > 0 {
			time.Sleep(d)
		} else {
			l.late(PhaseIngest, -d)
		}
	}
	now := simStart.Add(time.Duration(sec) * time.Second)
	if wall := time.Now().UTC().Truncate(time.Millisecond); wall.After(now) {
		l.late(PhaseIngest, wall.Sub(now))
		now = wall
	}
	_, err := l.obs.Exec(ctx, `update `+benchSchema+`.sim set t = $1`, now)
	return now, err
}

// late records how far phase p started behind its own schedule.
func (l *loop) late(p Phase, d time.Duration) {
	l.behind[p] = max(l.behind[p], d)
}

// prime lands every series once and runs the ticks until the calc queue is
// empty, measuring nothing.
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
// outcomes their changes set, reading them on obs.
func (l *loop) land(ctx context.Context, obs *pgx.Conn, sec int, now time.Time, samples []Sample) error {
	for _, b := range batches(samples, l.cfg.BatchRows) {
		l.batch++
		batch := l.ingestBatch(fmt.Sprintf("evalbench:%s:%d:%d", l.name, sec, l.batch), now, b)
		var res storage.LandResult
		start, end, err := l.phase(ctx, PhaseIngest, func(ctx context.Context) error {
			var err error
			res, err = l.ev.Land(ctx, batch)
			return err
		})
		if err != nil {
			return err
		}
		l.ingest = append(l.ingest, end.Sub(start))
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
		if err := l.out.observe(ctx, obs, end); err != nil {
			return err
		}
	}
	return nil
}

// calcPass is one calc tick, timed against its cadence.
func (l *loop) calcPass(ctx context.Context, obs *pgx.Conn) error {
	var d storage.CalcDrain
	start, end, err := l.phase(ctx, PhaseCalc, func(ctx context.Context) error {
		var err error
		d, err = l.ev.CalcTick(ctx)
		return err
	})
	if err != nil {
		return err
	}
	took := end.Sub(start)
	l.calcLag = append(l.calcLag, took)
	if took > l.budget(l.cfg.CalcEvery) {
		l.calcOver++
	}
	l.calcDepthMax = max(l.calcDepthMax, d.Depth)
	return l.out.observe(ctx, obs, end)
}

// sweepPass is one rule sweep at now, timed against its cadence.
func (l *loop) sweepPass(ctx context.Context, obs *pgx.Conn, now time.Time) error {
	start, end, err := l.phase(ctx, PhaseSweep, func(ctx context.Context) error { return l.ev.Sweep(ctx, now) })
	if err != nil {
		return err
	}
	took := end.Sub(start)
	l.sweepLag = append(l.sweepLag, took)
	if took > l.budget(l.cfg.SweepEvery) {
		l.sweepOver++
	}
	return l.out.observe(ctx, obs, end)
}

// budget is a cadence of every seconds on the wall.
func (l *loop) budget(every int) time.Duration {
	b := time.Duration(every) * time.Second
	if l.cfg.Clock == ClockSim && l.cfg.Speed > 0 {
		b = time.Duration(float64(b) / l.cfg.Speed)
	}
	return b
}

// phase runs fn under phase p's accounting and returns when it started and
// ended.
func (l *loop) phase(ctx context.Context, p Phase, fn func(context.Context) error) (time.Time, time.Time, error) {
	start := time.Now()
	if err := fn(l.led.on(ctx, p)); err != nil {
		if errors.Is(err, context.Canceled) {
			return start, time.Now(), err
		}
		return start, time.Now(), fmt.Errorf("%s: %w", p, err)
	}
	end := time.Now()
	l.phaseCalls[p]++
	l.phaseWall[p] += end.Sub(start)
	return start, end, nil
}

// phaseKinds are the rule kinds whose marks or streaks a phase claims: what
// its own statements outside any evaluation are spent on.
var phaseKinds = [nPhases][]storage.EvalKind{
	PhaseIngest: {storage.EvalComponentEvent},
	PhaseCalc:   {storage.EvalComponentCalc, storage.EvalSystemCalc},
	PhaseSweep:  {storage.EvalComponentEvent, storage.EvalSystemEvent},
}

// finish rolls the run's figures up into the candidate.
func (l *loop) finish(ctx context.Context, wall time.Duration, stat bool) error {
	c := &l.c
	c.WallSeconds = round2(wall.Seconds())
	c.Ingest, c.CalcTickLag, c.SweepLag = Summarize(l.ingest), Summarize(l.calcLag), Summarize(l.sweepLag)
	c.OverBudget, c.SweepOverBudget, c.CalcDepthMax = l.calcOver, l.sweepOver, l.calcDepthMax
	c.SamplesPerS = rate(c.Samples, wall)
	for p := range nPhases {
		if b := l.behind[p]; round2(b.Seconds()) > 0 {
			if c.BehindPhases == nil {
				c.BehindPhases = map[string]float64{}
			}
			c.BehindPhases[p.String()] = round2(b.Seconds())
			c.BehindMaxS = max(c.BehindMaxS, round2(b.Seconds()))
		}
	}
	unresolved := l.out.unresolved()
	for _, k := range storage.EvalKinds() {
		c.Outcome = append(c.Outcome, KindOutcome{Kind: k, Latency: Summarize(l.out.latency[k]), Unresolved: unresolved[k], Superseded: l.out.superseded[k]})
	}
	c.Costs = costs(&l.led.b, c.WALBytes)
	var evals int64
	for _, k := range c.Costs {
		if k.Role == RoleEvaluation {
			evals += k.Evaluations
		}
	}
	for p := range nPhases {
		pc := PhaseCost{Phase: p.String(), Calls: l.phaseCalls[p], WallMs: millis(l.phaseWall[p])}
		for k := range nKinds {
			pc.Statements += l.led.b[p][k].statements.Load()
			pc.DBMs += millis(time.Duration(l.led.b[p][k].dbNanos.Load()))
		}
		pc.DBMs = round2(pc.DBMs)
		c.Phases = append(c.Phases, pc)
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

// The roles a cost row plays.
const (
	// RoleEvaluation is the evaluations of a rule kind: their own
	// statements and wall time.
	RoleEvaluation = "evaluation"
	// RoleClaimOverhead is a phase's statements outside any evaluation (a
	// drain's mark heads, window marks and depth; a sweep's streak and due
	// scans), split over the kinds the phase claims for by their
	// evaluations in it (evenly when none ran).
	RoleClaimOverhead = "claim_overhead"
	// RoleLanding is a batch's own writes, the samples landing, outside any
	// rule's evaluation.
	RoleLanding = "landing"
)

// costs are the cost rows of a ledger: one per phase and kind evaluated,
// one claim-overhead row per kind a tick phase claims for, and the landing.
// The WAL is the run's, measured over the whole run (the phases overlap, so
// a per-phase LSN delta would count another phase's writes) and put on each
// row by its share of the run's statements.
func costs(b *[nPhases][nKinds]bucket, wal int64) []KindCost {
	var all int64
	for p := range nPhases {
		for k := range nKinds {
			all += b[p][k].statements.Load()
		}
	}
	walOf := func(stmts float64) float64 {
		if all == 0 {
			return 0
		}
		return round2(float64(wal) * stmts / float64(all))
	}
	var out []KindCost
	for p := range nPhases {
		evals := map[storage.EvalKind]int64{}
		var phaseEvals int64
		for k := 1; k < nKinds; k++ {
			bk := &b[p][k]
			if bk.statements.Load() == 0 && bk.calls.Load() == 0 {
				continue
			}
			kc := KindCost{Phase: p.String(), Kind: storage.EvalKinds()[k-1], Role: RoleEvaluation, Calls: bk.calls.Load(),
				Evaluations: bk.evaluations.Load(), Transitions: bk.transitions.Load(), Skips: bk.skips.Load(), Statements: bk.statements.Load(),
				DBMs: millis(time.Duration(bk.dbNanos.Load())), WallMs: millis(time.Duration(bk.evalNanos.Load()))}
			kc.WALBytes = walOf(float64(kc.Statements))
			kc.perEvaluation()
			evals[kc.Kind] = kc.Evaluations
			phaseEvals += kc.Evaluations
			out = append(out, kc)
		}
		own := &b[p][0]
		stmts := own.statements.Load()
		if stmts == 0 {
			continue
		}
		db := millis(time.Duration(own.dbNanos.Load()))
		if p == PhaseIngest {
			kc := KindCost{Phase: p.String(), Role: RoleLanding, Statements: stmts, DBMs: db, WALBytes: walOf(float64(stmts))}
			out = append(out, kc)
			continue
		}
		kinds := phaseKinds[p]
		for _, k := range kinds {
			share := 1 / float64(len(kinds))
			if phaseEvals > 0 {
				share = float64(evals[k]) / float64(phaseEvals)
			}
			kc := KindCost{Phase: p.String(), Kind: k, Role: RoleClaimOverhead, Evaluations: evals[k],
				Statements: int64(float64(stmts)*share + 0.5), DBMs: round2(db * share)}
			kc.WALBytes = walOf(float64(stmts) * share)
			kc.perEvaluation()
			out = append(out, kc)
		}
	}
	return out
}

// perEvaluation fills the row's per-evaluation figures.
func (k *KindCost) perEvaluation() {
	k.WallMsPerEval = per(k.WallMs, k.Evaluations)
	k.DBMsPerEval = per(k.DBMs, k.Evaluations)
	k.StmtsPerEval = per(float64(k.Statements), k.Evaluations)
	k.WALPerEval = per(k.WALBytes, k.Evaluations)
}
