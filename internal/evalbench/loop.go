package evalbench

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/notifier"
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
	out   *outcomes
	name  string
	c     Candidate

	// reps are the replicas: one, or two holding disjoint evaluation keys. ev is
	// the first's, the one prime drives.
	reps []replica
	// mu guards what the replicas' goroutines share: the timings, counts
	// and lags below.
	mu sync.Mutex

	ingest, calcLag, sweepLag []time.Duration
	// sweeps are the sweeps with when each started, to split at a burst.
	sweeps              []timedPass
	phaseCalls          [nPhases]int
	phaseWall           [nPhases]time.Duration
	repCalls            [][nPhases]int
	repWall             [][nPhases]time.Duration
	behind              [nPhases]time.Duration
	batch               int
	calcOver, sweepOver int
	// primed is the replicas' own figures after the prime, which the
	// report's are counted from.
	primed       []storage.EvaluatorStats
	calcDepthMax int
	// ingestLate is how late each second's ingest started; aborted says why
	// the stream was cut short (Config.AbortLate).
	ingestLate []time.Duration
	aborted    string
	res        *meter
	// burstChanges are the samples that changed in the burst's second.
	burstChanges int
	// platformSamples and platformChanges are the samples, and those that
	// changed, of the platform's own keys: no system's work (#3454).
	platformSamples, platformChanges int64
	// act is the action rules' state (#3354); nil with actions off.
	act *actionRun
	// enqueued is the samples handed to the landing slots, and probes the
	// saturation mode's readings a second (Config.probe).
	enqueued atomic.Int64
	probes   []probePoint
	// start is the wall clock's start of the stream, the probes' zero.
	start time.Time
	// winFrom and winTo are the measured window: the stream's wall time. The
	// passes that ran on after winTo are the drain's (busyOf).
	winFrom, winTo time.Time
	// hostFrom and hostTo are the host as read at the window's start and end
	// (HostIsolation).
	hostFrom, hostTo hostSample
	// steady is whether the measured window has begun (beginSteady), base
	// the counts the warm-up left, and onSteady the readings the run
	// restarts when it begins.
	steadyMu sync.Mutex
	steady   bool
	base     *steadyBase
	onSteady func(context.Context) error
	// win reads the pools, the database's sessions and its WAL over the
	// window (dbwindow.go).
	win *windowMeter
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
	// The idle footprint, before the evaluator is built or a sample lands.
	idle, err := readIdle(ctx, obs, cfg.Systems)
	if err != nil {
		return Candidate{}, 0, err
	}
	act, closeAct, err := openActions(ctx, cfg, dsn, obs)
	if err != nil {
		return Candidate{}, 0, err
	}
	defer closeAct()
	reps, closeReps, err := openReplicas(ctx, cfg, dsn, name, fleet.RuleClasses, fleet.apart())
	if err != nil {
		return Candidate{}, 0, err
	}
	defer closeReps()
	if act != nil {
		act.startWorkers(reps)
	}
	// A candidate's startup work (the eval-key map's build) runs on each
	// replica in turn, before anything else, so the heap it measures is its own:
	// the garbage the setup left (the connections closed, their finalizers
	// run by a first collection and freed by a second) is gone before it.
	runtime.GC()
	runtime.GC()
	for _, r := range reps {
		if s, ok := r.ev.(storage.Starter); ok {
			if err := s.Start(ctx); err != nil {
				return Candidate{}, 0, fmt.Errorf("start: %w", err)
			}
		}
	}
	rtt, err := commitRoundTrip(ctx, obs)
	if err != nil {
		return Candidate{}, 0, err
	}
	stat := statStatementsOn(ctx, obs)
	l := &loop{cfg: cfg, fleet: fleet, ev: reps[0].ev, obs: obs, out: newOutcomes(), name: name, c: Candidate{Name: name, Replicas: len(reps)},
		reps: reps, repCalls: make([][nPhases]int, len(reps)), repWall: make([][nPhases]time.Duration, len(reps)), act: act}
	stream := NewStream(cfg.Stream, fleet.Units, len(fleet.Series))

	// The fleet reports once, and the rules settle on it, unmeasured.
	if err := l.prime(ctx, stream.Prime()); err != nil {
		return Candidate{}, 0, err
	}
	l.primed = statsOf(reps)
	if err := act.readBase(ctx, obs); err != nil {
		return Candidate{}, 0, err
	}
	if stat {
		_, _ = obs.Exec(ctx, `select pg_stat_statements_reset()`)
	}
	w0, err := walPosition(ctx, obs)
	if err != nil {
		return Candidate{}, 0, err
	}
	sizes0, metricID0, err := readLaneSizes(ctx, obs)
	if err != nil {
		return Candidate{}, 0, err
	}
	l.res = newMeter(ctx, obs, cfg.serverPID)
	defer l.res.stop()
	l.res.begin(ctx)
	l.win = newWindowMeter(dsn, reps)
	defer l.win.abandon()
	if cfg.WarmupSeconds == 0 {
		l.win.begin(ctx)
	}
	// With a warm-up, the readings above restart when the measured window
	// begins (beginSteady).
	l.onSteady = func(ctx context.Context) error {
		var err error
		if stat {
			_, _ = obs.Exec(ctx, `select pg_stat_statements_reset()`)
		}
		if w0, err = walPosition(ctx, obs); err != nil {
			return err
		}
		if sizes0, metricID0, err = readLaneSizes(ctx, obs); err != nil {
			return err
		}
		l.res.begin(ctx)
		l.win.begin(ctx)
		return nil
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
	l.c.Resources = l.res.end(ctx)
	if l.c.Resources != nil {
		cfg.logf("candidate %s: %s", name, l.c.Resources)
	}
	sizes1, _, err := readLaneSizes(ctx, obs)
	if err != nil {
		return Candidate{}, 0, err
	}
	trend, err := storage.MeasureMetricTrendFootprint(ctx, obs, metricID0)
	if err != nil {
		return Candidate{}, 0, err
	}
	if err := l.finish(ctx, wall, stat); err != nil {
		return Candidate{}, 0, err
	}
	l.c.Footprint = &Footprint{Idle: idle, Lanes: lanes(sizes0, sizes1, trend, l.c.Samples, float64(cfg.SimSeconds))}
	cfg.logf("candidate %s: %s", name, l.c.Footprint)
	l.c.probes = l.probes
	return l.c, rtt, nil
}

// runConcurrent is the wall-clock run: three goroutines, as a server runs
// them. It returns the stream's wall time and the drain's.
func (l *loop) runConcurrent(ctx context.Context, dsn string, stream *Stream) (time.Duration, time.Duration, error) {
	n := len(l.reps)
	conns := make([][nPhases]*pgx.Conn, n)
	for r := range n {
		for p := range nPhases {
			c, err := pgx.Connect(ctx, dsn)
			if err != nil {
				return 0, 0, err
			}
			defer func() { _ = c.Close(context.Background()) }()
			conns[r][p] = c
		}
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
	l.start = start
	warm := time.Duration(l.cfg.WarmupSeconds) * time.Second
	l.winFrom = start.Add(warm)
	if warm > 0 {
		// The measured window begins when the warm-up ends.
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case <-time.After(time.Until(l.winFrom)):
			case <-stop:
				return
			case <-ctx.Done():
				return
			}
			if err := l.beginSteady(ctx); err != nil {
				fail(err)
			}
		}()
	}
	// ticker runs pass on phase p's ticker, and kicked (when kicks is not
	// nil) on each kick between ticks, on one goroutine.
	ticker := func(p Phase, every int, pass func(context.Context, time.Time) error, kicks <-chan struct{}, kicked func(context.Context) error) {
		defer wg.Done()
		time.Sleep(time.Until(start))
		t := time.NewTicker(time.Duration(every) * time.Second)
		defer t.Stop()
		tick := func(ctx context.Context, at time.Time) error {
			l.late(p, time.Since(at))
			return pass(ctx, at)
		}
		if err := passLoop(ctx, stop, t.C, kicks, tick, kicked); err != nil {
			fail(err)
		}
	}
	// Each replica: its calc tick, its sweep, and its share of ingest (the
	// batches a work queue would hand it, every nth), each on its own
	// connections.
	type job struct {
		sec int
		now time.Time
		b   []Sample
		evs []storage.EventWrite
	}
	jobs := make([]chan job, n)
	var ingestWG sync.WaitGroup
	if l.act != nil {
		sc, err := pgx.Connect(ctx, dsn)
		if err != nil {
			return 0, 0, err
		}
		defer func() { _ = sc.Close(context.Background()) }()
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := l.act.sampler(ctx, sc, stop); err != nil {
				fail(err)
			}
		}()
	}
	for r := range n {
		if l.act != nil {
			wg.Add(1)
			go ticker(PhaseDrain, int(notifier.TickEvery.Seconds()), func(ctx context.Context, _ time.Time) error { return l.drainPass(ctx, r) }, nil, nil)
		}
		wg.Add(2)
		// The production candidate's landings kick its event pass, which the
		// server runs at once on its calc tick goroutine (bus.Server's
		// startCalcTick): so does the bench.
		var kicks <-chan struct{}
		if l.name == kickedCandidate {
			kicks = l.reps[r].gw.EventKicks()
		}
		go ticker(PhaseCalc, l.cfg.CalcEvery, func(ctx context.Context, tick time.Time) error {
			return l.calcPass(ctx, r, conns[r][PhaseCalc], tick)
		}, kicks, func(ctx context.Context) error { return l.kickedEventPass(ctx, r, conns[r][PhaseCalc]) })
		go ticker(PhaseSweep, l.cfg.SweepEvery, func(ctx context.Context, _ time.Time) error {
			return l.sweepPass(ctx, r, conns[r][PhaseSweep], time.Now().UTC()) // the server sweeps at its clock's now
		}, nil, nil)
		// The saturation mode hands every batch to the slots at once and
		// counts the ones not yet landed as ingest's backlog, so the
		// stream never waits on a slot; otherwise a slot that falls behind
		// holds the stream back, as the server's do.
		depth := 64
		if l.cfg.probe {
			depth = 1 << 16
		}
		jobs[r] = make(chan job, depth)
		for w := range max(1, l.cfg.ingestWorkers) {
			obs := conns[r][PhaseIngest]
			if w > 0 {
				c, err := pgx.Connect(ctx, dsn)
				if err != nil {
					return 0, 0, err
				}
				defer func() { _ = c.Close(context.Background()) }()
				obs = c
			}
			ingestWG.Add(1)
			go func() {
				defer ingestWG.Done()
				for j := range jobs[r] {
					if ctx.Err() != nil {
						continue
					}
					var err error
					if j.evs != nil {
						err = l.landEvents(ctx, r, j.evs)
					} else {
						err = l.landOne(ctx, r, obs, j.sec, j.now, j.b)
					}
					if err != nil {
						fail(err)
					}
				}
			}()
		}
	}
	if l.cfg.probe || l.cfg.probeBacklog {
		pc, err := pgx.Connect(ctx, dsn)
		if err != nil {
			return 0, 0, err
		}
		defer func() { _ = pc.Close(context.Background()) }()
		wg.Add(1)
		go func() {
			defer wg.Done()
			time.Sleep(time.Until(start))
			t := time.NewTicker(time.Second)
			defer t.Stop()
			for {
				select {
				case <-stop:
					return
				case <-ctx.Done():
					return
				case <-t.C:
					p, err := l.probe(ctx, pc, start)
					if err != nil {
						fail(err)
						return
					}
					l.mu.Lock()
					l.probes = append(l.probes, p)
					l.mu.Unlock()
				}
			}
		}()
	}
	go func() {
		defer func() {
			for _, ch := range jobs {
				close(ch)
			}
		}()
		next := 0
		for wsec := 0; wsec < l.streamSeconds(); wsec++ {
			due := start.Add(time.Duration(wsec) * time.Second)
			if d := time.Until(due); d > 0 {
				select {
				case <-time.After(d):
				case <-ctx.Done():
					return
				}
			}
			if wsec == 0 && l.cfg.WarmupSeconds == 0 {
				l.hostFrom = readHost()
			}
			late := time.Since(due)
			l.late(PhaseIngest, late)
			if cfg := l.cfg; cfg.AbortLate > 0 && late > cfg.AbortLate {
				l.mu.Lock()
				l.aborted = fmt.Sprintf("ingest started %.0f s behind its schedule at second %d, past the abort limit of %s", late.Seconds(), wsec, cfg.AbortLate)
				l.mu.Unlock()
				return
			}
			now := time.Now().UTC()
			// At a pace over 1 (the saturation mode) each wall second lands
			// more than one of the stream's seconds.
			span := streamSecondsAt(l.cfg.pace, wsec)
			for sec := span[0]; sec < span[1]; sec++ {
				if l.cfg.Stream.bursts() && sec == l.cfg.Stream.BurstAt {
					l.act.markBurst()
				}
				for _, b := range batches(stream.Step(sec), l.cfg.BatchRows) {
					l.enqueued.Add(int64(len(b)))
					jobs[next%n] <- job{sec, now, b, nil}
					next++
				}
				for _, evs := range l.eventBatches(sec, now) {
					jobs[next%n] <- job{sec, now, nil, evs}
					next++
				}
			}
		}
	}()
	ingestWG.Wait()
	// A stream cut short before its warm-up ended has no window: it begins
	// and ends now, and its figures are empty.
	if warm > 0 {
		if err := l.beginSteady(ctx); err != nil {
			fail(err)
		}
	}
	wall := max(0, time.Since(l.winFrom))
	l.winTo = l.winFrom.Add(wall)
	l.hostTo = readHost()
	l.c.Pool, l.c.DBWaits = l.win.end()
	// The ticks run on, with no new samples, until every awaited outcome
	// has come and the outbox is empty by a fresh count, or the drain's
	// limit is reached.
	drainStart := time.Now()
	limit := time.Duration(l.cfg.DrainLimit) * time.Second
	if l.aborted != "" {
		limit = 0
	}
	var dc *pgx.Conn
	if l.act != nil {
		var err error
		if dc, err = pgx.Connect(ctx, dsn); err != nil {
			fail(err)
			limit = 0
		} else {
			defer func() { _ = dc.Close(context.Background()) }()
		}
	}
	if err := drainWait(ctx, limit, 100*time.Millisecond, func() bool { return l.out.len() > 0 || l.act.pending() },
		func(ctx context.Context) (bool, error) { return l.act.settled(ctx, dc) }); err != nil && ctx.Err() == nil {
		fail(err)
	}
	close(stop)
	wg.Wait()
	if firstErr != nil {
		return 0, 0, firstErr
	}
	return wall, time.Since(drainStart), ctx.Err()
}

// streamSeconds is how long the stream runs: the warm-up and the measured
// window.
func (l *loop) streamSeconds() int { return l.cfg.WarmupSeconds + l.cfg.SimSeconds }

// kickedCandidate is the candidate whose landings kick its event pass (the
// pipeline, as the server drives it).
const kickedCandidate = "production"

// passLoop runs onTick on each of ticks and onKick on each of kicks (nil:
// none), one at a time, until stop closes or ctx ends; a kick waiting when
// the loop comes round runs before a tick. It returns the first error.
func passLoop(ctx context.Context, stop <-chan struct{}, ticks <-chan time.Time, kicks <-chan struct{},
	onTick func(context.Context, time.Time) error, onKick func(context.Context) error) error {
	for {
		select {
		case <-kicks:
			if err := onKick(ctx); err != nil {
				return err
			}
			continue
		default:
		}
		select {
		case <-stop:
			return nil
		case <-ctx.Done():
			return nil
		case <-kicks:
			if err := onKick(ctx); err != nil {
				return err
			}
		case at := <-ticks:
			if err := onTick(ctx, at); err != nil {
				return err
			}
		}
	}
}

// kickedEventPass is one event pass a landing's kick asked for, on replica
// r's calc loop between ticks, recorded as a pass outside any tick.
func (l *loop) kickedEventPass(ctx context.Context, r int, obs *pgx.Conn) error {
	_, end, err := l.phaseOn(ctx, r, PhaseCalc, func(ctx context.Context) error {
		defer l.reps[r].led.timePass(storage.PipelineEventPass, PhaseCalc, true)()
		return l.reps[r].gw.EventTick(ctx)
	})
	if err != nil {
		return err
	}
	return l.observeOn(ctx, r, PhaseCalc, -1, obs, end)
}

// drainWait waits, every poll and up to limit, while busy says awaited work
// remains. Once it says none does, settled takes a fresh reading (busy's may
// be stale) and the wait ends only when that finds nothing left too.
func drainWait(ctx context.Context, limit, poll time.Duration, busy func() bool, settled func(context.Context) (bool, error)) error {
	start := time.Now()
	for ctx.Err() == nil && time.Since(start) < limit {
		if !busy() {
			ok, err := settled(ctx)
			if err != nil {
				return err
			}
			if ok {
				return nil
			}
		}
		select {
		case <-time.After(poll):
		case <-ctx.Done():
		}
	}
	return nil
}

// runSerial is the simulated-clock run: each second's batches, then its
// calc tick and, on its cadence, its sweep, one after another, the
// database's clock moved between seconds and the loop paced to Speed.
func (l *loop) runSerial(ctx context.Context, stream *Stream) (time.Duration, time.Duration, error) {
	simStart := time.Now().UTC().Truncate(time.Second).Add(time.Second)
	wallStart := time.Now()
	l.hostFrom = readHost()
	sec := 0
	l.winFrom = wallStart
	step := func(paced bool, samples func() []Sample) error {
		if samples != nil && l.cfg.WarmupSeconds > 0 && sec == l.cfg.WarmupSeconds {
			l.winFrom = time.Now()
			if err := l.beginSteady(ctx); err != nil {
				return err
			}
		}
		now, err := l.simClock(ctx, simStart, sec, wallStart, paced)
		if err != nil {
			return err
		}
		if samples != nil {
			if l.cfg.Stream.bursts() && sec == l.cfg.Stream.BurstAt {
				l.act.markBurst()
			}
			if err := l.land(ctx, l.obs, sec, now, samples()); err != nil {
				return err
			}
			for _, evs := range l.eventBatches(sec, now) {
				if err := l.landEvents(ctx, 0, evs); err != nil {
					return err
				}
			}
		}
		if sec%l.cfg.CalcEvery == 0 {
			if err := l.calcPass(ctx, 0, l.obs, time.Now()); err != nil {
				return err
			}
		}
		if sec%l.cfg.SweepEvery == 0 {
			if err := l.sweepPass(ctx, 0, l.obs, now); err != nil {
				return err
			}
		}
		if l.act != nil {
			if sec%int(notifier.TickEvery.Seconds()) == 0 {
				if err := l.drainPass(ctx, 0); err != nil {
					return err
				}
			}
			if err := l.act.sample(ctx, l.obs); err != nil {
				return err
			}
		}
		sec++
		return nil
	}
	for sec < l.streamSeconds() {
		s := sec
		if err := step(true, func() []Sample { return stream.Step(s) }); err != nil {
			return 0, 0, err
		}
	}
	wall := time.Since(l.winFrom)
	l.winTo = l.winFrom.Add(wall)
	l.hostTo = readHost()
	l.c.Pool, l.c.DBWaits = l.win.end()
	drainStart := time.Now()
	for extra := 0; extra < l.cfg.DrainLimit && (l.out.len() > 0 || l.act.pending()); extra++ {
		if err := step(false, nil); err != nil {
			return 0, 0, err
		}
	}
	var end time.Time
	if err := l.obs.QueryRow(ctx, `select t from `+benchSchema+`.sim`).Scan(&end); err != nil {
		return 0, 0, err
	}
	l.c.SimulatedSeconds = round2(end.Sub(simStart).Seconds()) + 1
	return wall, time.Since(drainStart), nil
}

// simClock starts simulated second sec: it paces the loop to Speed from
// wallStart when paced, and moves the database's clock to simStart plus
// sec. It is called only once the second before has finished all its work,
// so a slow second holds the clock back rather than skipping simulated
// time: on this clock lag costs wall time, never an outcome.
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
	_, err := l.obs.Exec(ctx, `update `+benchSchema+`.sim set t = $1`, now)
	return now, err
}

// late records how far phase p started behind its own schedule.
func (l *loop) late(p Phase, d time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.behind[p] = max(l.behind[p], d)
	if p == PhaseIngest {
		l.ingestLate = append(l.ingestLate, max(d, 0))
	}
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
	for _, g := range primeGroups(samples, l.primeSpan()) {
		for _, b := range batches(g.samples, l.cfg.BatchRows) {
			l.batch++
			if _, err := l.ev.Land(ctx, l.ingestBatch(fmt.Sprintf("evalbench:prime:%d", l.batch), now.Add(-time.Duration(g.age)*time.Second), b)); err != nil {
				return fmt.Errorf("prime: %w", err)
			}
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

// primeSpan is the seconds the prime's samples are spread back over: a
// windowed rule's window (shareWindow) when the run seeds any (#3454), else
// none. A window comes due when its oldest sample leaves it, so a fleet
// primed in one second would have every windowed rule fall due in one
// second a window later, a burst no install sees.
func (l *loop) primeSpan() int {
	if l.cfg.Load.WindowShare > 0 {
		return int(shareWindow / time.Second)
	}
	return 0
}

// primeGroup is the prime's samples landed at one age, in seconds before
// the prime.
type primeGroup struct {
	age     int
	samples []Sample
}

// primeGroups spreads samples over span seconds by their series (primeAge),
// oldest first, each group in the samples' order; a span under 2 is one
// group at age 0.
func primeGroups(samples []Sample, span int) []primeGroup {
	if span < 2 {
		return []primeGroup{{0, samples}}
	}
	by := map[int][]Sample{}
	for _, s := range samples {
		a := primeAge(s.Series, span)
		by[a] = append(by[a], s)
	}
	out := make([]primeGroup, 0, len(by))
	for a, ss := range by {
		out = append(out, primeGroup{a, ss})
	}
	slices.SortFunc(out, func(x, y primeGroup) int { return y.age - x.age })
	return out
}

// primeAge is how many seconds before the prime series s's first sample
// lands: a stride through the span that is prime to it, so consecutive
// series fall far apart and every second of the span holds about as many.
func primeAge(series, span int) int {
	stride := 61
	for gcd(stride, span) != 1 {
		stride++
	}
	return series * stride % span
}

func gcd(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

// land lands one second's samples in batches on the first replica, each
// timed (landOne).
func (l *loop) land(ctx context.Context, obs *pgx.Conn, sec int, now time.Time, samples []Sample) error {
	for _, b := range batches(samples, l.cfg.BatchRows) {
		if err := l.landOne(ctx, 0, obs, sec, now, b); err != nil {
			return err
		}
	}
	return nil
}

// landOne lands one batch on replica r, timed, and awaits the outcomes its
// changes set, reading them on obs.
func (l *loop) landOne(ctx context.Context, r int, obs *pgx.Conn, sec int, now time.Time, b []Sample) error {
	l.mu.Lock()
	l.batch++
	id := fmt.Sprintf("evalbench:%s:%d:%d", l.name, sec, l.batch)
	l.mu.Unlock()
	batch := l.ingestBatch(id, now, b)
	var res storage.LandResult
	start, end, err := l.phaseOn(ctx, r, PhaseIngest, func(ctx context.Context) error {
		var err error
		res, err = l.reps[r].ev.Land(ctx, batch)
		return err
	})
	if err != nil {
		return err
	}
	l.mu.Lock()
	l.ingest = append(l.ingest, end.Sub(start))
	l.c.Batches++
	l.c.Samples += int64(len(b))
	l.c.Refused += len(res.Refused)
	l.mu.Unlock()
	changed := map[int]Sample{}
	for _, s := range b {
		if s.Changed {
			changed[s.Unit] = s
		}
	}
	burst := l.cfg.Stream.bursts() && sec == l.cfg.Stream.BurstAt
	l.mu.Lock()
	for _, s := range b {
		platform := l.fleet.Series[s.Series].Writer == WriterPlatform
		if platform {
			l.platformSamples++
		}
		if s.Changed {
			l.c.Changes++
			if platform {
				l.platformChanges++
			}
			if burst {
				l.burstChanges++
			}
		}
	}
	l.mu.Unlock()
	for u, s := range changed {
		for _, e := range expectationsOf(l.fleet, l.fleet.Units[u], s.Level, s.Churn, end) {
			e.burst, e.unit, e.level, e.sec = burst, u, s.Level, sec
			l.out.expect(e)
		}
	}
	return l.observeOn(ctx, r, PhaseIngest, -1, obs, end)
}

// eventKey is the event type the bench's event lines land under (#3391),
// seeded with a profile that lands any (seedEventType): no rule reads it, so a
// line costs its landing alone.
const eventKey = "evalbench-event-line"

// eventBatches are the event lines the fleet's devices land at second sec
// (EventLines), in batches of BatchRows; none on a profile without lines.
func (l *loop) eventBatches(sec int, now time.Time) [][]storage.EventWrite {
	per := l.cfg.Load.EventsPerMinute
	if per <= 0 {
		return nil
	}
	var all []storage.EventWrite
	for d, owner := range l.fleet.Devices {
		for range EventLines(d, sec, per) {
			all = append(all, storage.EventWrite{OwnerKind: "component", OwnerID: owner, Key: eventKey,
				Message: "eval bench event line", Source: evalbenchSource, TS: now})
		}
	}
	var out [][]storage.EventWrite
	for len(all) > 0 {
		n := min(len(all), l.cfg.BatchRows)
		out, all = append(out, all[:n]), all[n:]
	}
	return out
}

// landEvents lands one batch of event lines on replica r, timed as ingest.
func (l *loop) landEvents(ctx context.Context, r int, evs []storage.EventWrite) error {
	l.mu.Lock()
	l.batch++
	id := fmt.Sprintf("evalbench:%s:events:%d", l.name, l.batch)
	l.mu.Unlock()
	start, end, err := l.phaseOn(ctx, r, PhaseIngest, func(ctx context.Context) error {
		_, err := l.reps[r].ev.Land(ctx, storage.IngestBatch{BatchID: id, Writer: storage.PushWriter(), Events: evs})
		return err
	})
	if err != nil {
		return fmt.Errorf("land event lines: %w", err)
	}
	l.mu.Lock()
	l.ingest = append(l.ingest, end.Sub(start))
	l.c.Batches++
	l.c.EventLines += int64(len(evs))
	l.mu.Unlock()
	return nil
}

// calcPass is one calc tick, its ticker's tick at sched, timed against its
// cadence.
func (l *loop) calcPass(ctx context.Context, r int, obs *pgx.Conn, sched time.Time) error {
	var d storage.CalcDrain
	tl := l.reps[r].led.tl
	ti := tl.beginTick(sched, time.Now())
	fb0 := l.fallbacks(r)
	start, end, err := l.phaseOn(ctx, r, PhaseCalc, func(ctx context.Context) error {
		var err error
		d, err = l.reps[r].ev.CalcTick(ctx)
		return err
	})
	if err != nil {
		return err
	}
	took := end.Sub(start)
	l.mu.Lock()
	l.calcLag = append(l.calcLag, took)
	if took > l.budget(l.cfg.CalcEvery) {
		l.calcOver++
	}
	l.calcDepthMax = max(l.calcDepthMax, d.Depth)
	l.mu.Unlock()
	tl.endTick(ti, end, l.fallbacks(r)-fb0)
	return l.observeOn(ctx, r, PhaseCalc, ti, obs, end)
}

// fallbacks is how many marked series replica r's backstop has read so far.
func (l *loop) fallbacks(r int) int64 {
	if sr, ok := l.reps[r].ev.(storage.StatsReporter); ok {
		if w := sr.Stats().Wakes; w != nil {
			return w.Fallbacks
		}
	}
	return 0
}

// observeOn reads the awaited outcomes after a pass of loop phase p (tick ti
// of replica r's, -1 for none) ending at end, and times the read.
func (l *loop) observeOn(ctx context.Context, r int, p Phase, ti int, obs *pgx.Conn, end time.Time) error {
	t := time.Now()
	err := l.out.observe(ctx, obs, end)
	l.reps[r].led.tl.observed(p, ti, time.Since(t))
	return err
}

// sweepPass is one rule sweep at now, timed against its cadence.
func (l *loop) sweepPass(ctx context.Context, r int, obs *pgx.Conn, now time.Time) error {
	start, end, err := l.phaseOn(ctx, r, PhaseSweep, func(ctx context.Context) error {
		defer l.reps[r].led.timePhase(capacity.PhaseSweep, PhaseSweep)()
		return l.reps[r].ev.Sweep(ctx, now)
	})
	if err != nil {
		return err
	}
	took := end.Sub(start)
	l.mu.Lock()
	l.sweepLag = append(l.sweepLag, took)
	l.sweeps = append(l.sweeps, timedPass{start, took})
	if took > l.budget(l.cfg.SweepEvery) {
		l.sweepOver++
	}
	l.mu.Unlock()
	return l.observeOn(ctx, r, PhaseSweep, -1, obs, end)
}

// budget is a cadence of every seconds on the wall.
func (l *loop) budget(every int) time.Duration {
	b := time.Duration(every) * time.Second
	if l.cfg.Clock == ClockSim && l.cfg.Speed > 0 {
		b = time.Duration(float64(b) / l.cfg.Speed)
	}
	return b
}

// phaseOn runs fn on replica r under phase p's accounting and returns when
// it started and ended.
func (l *loop) phaseOn(ctx context.Context, r int, p Phase, fn func(context.Context) error) (time.Time, time.Time, error) {
	start := time.Now()
	if err := fn(l.reps[r].led.on(ctx, p)); err != nil {
		if errors.Is(err, context.Canceled) {
			return start, time.Now(), err
		}
		return start, time.Now(), fmt.Errorf("%s: %w", p, err)
	}
	end := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	l.phaseCalls[p]++
	l.phaseWall[p] += end.Sub(start)
	l.repCalls[r][p]++
	l.repWall[r][p] += end.Sub(start)
	return start, end, nil
}

// phaseKinds are the rule kinds whose marks or streaks a phase claims: what
// its own statements outside any evaluation are spent on.
var phaseKinds = [nPhases][]storage.EvalKind{
	PhaseIngest: {storage.EvalComponentEvent},
	PhaseCalc:   {storage.EvalComponentCalc, storage.EvalSystemCalc, storage.EvalSystemEvent},
	PhaseSweep:  {storage.EvalComponentEvent, storage.EvalSystemEvent},
}

// finish rolls the run's figures up into the candidate.
func (l *loop) finish(ctx context.Context, wall time.Duration, stat bool) error {
	l.settleBase()
	c := &l.c
	c.WallSeconds = round2(wall.Seconds())
	c.Ingest, c.CalcTickLag, c.SweepLag = Summarize(l.ingest), Summarize(l.calcLag), Summarize(l.sweepLag)
	c.OverBudget, c.SweepOverBudget, c.CalcDepthMax = l.calcOver, l.sweepOver, l.calcDepthMax
	c.SamplesPerS = rate(c.Samples, wall)
	c.ChangesPerS, c.EventLinesPerS = rate(c.Changes, wall), rate(c.EventLines, wall)
	if l.cfg.Stream.bursts() {
		c.Burst = &BurstFigures{AtS: l.cfg.Stream.BurstAt, Changes: l.burstChanges, Outcomes: l.out.burstN,
			DrainMs: round2(float64(l.out.burstDrain) / float64(time.Millisecond)), Unresolved: l.out.burstUnresolved()}
	}
	for p := range nPhases {
		if b := l.behind[p]; round2(b.Seconds()) > 0 {
			if c.BehindPhases == nil {
				c.BehindPhases = map[string]float64{}
			}
			c.BehindPhases[p.String()] = round2(b.Seconds())
			// The outbox worker is not an evaluator: its lateness does not
			// make an evaluation's outcome later than its hold foresaw.
			if p != PhaseDrain {
				c.BehindMaxS = max(c.BehindMaxS, round2(b.Seconds()))
			}
		}
	}
	unresolved := l.out.unresolved()
	for _, line := range awaitedLines(l.fleet, l.out.awaited()) {
		l.cfg.logf("candidate %s: never reached: %s", l.name, line)
	}
	for _, k := range storage.EvalKinds() {
		c.Outcome = append(c.Outcome, KindOutcome{Kind: k, Latency: Summarize(l.out.latency[k]), Unresolved: unresolved[k], Superseded: l.out.superseded[k]})
	}
	var all [nPhases][nKinds]bucket
	var stmts []int64
	var total int64
	for _, rp := range l.reps {
		var n int64
		for p := range nPhases {
			for k := range nKinds {
				all[p][k].add(&rp.led.b[p][k])
				n += rp.led.b[p][k].statements.Load()
			}
		}
		stmts, total = append(stmts, n), total+n
	}
	c.IngestStartLag = Summarize(l.ingestLate)
	c.Aborted = l.aborted
	var queued int64
	var err error
	if c.Actions, queued, err = l.act.finish(ctx, l.obs, l.cfg, l.cfg.Clock == ClockWall); err != nil {
		return err
	}
	if c.Actions != nil {
		c.Actions.Taken = all[PhaseDrain][kindAction].evaluations.Load()
		// A burst sized as a share reports the units it faulted.
		c.Actions.BurstUnits = l.cfg.Stream.burstUnits(l.fleet.Units)
		l.act.mu.Lock()
		burst := l.act.burstWall
		l.act.mu.Unlock()
		if !burst.IsZero() {
			steady, sb := splitBurst(l.sweeps, burst, c.Actions.Backlog)
			s := Summarize(steady)
			c.SteadySweepLag, c.SweepBurst = &s, sb
		}
	}
	runT := runTotals{WAL: c.WALBytes, Queued: queued}
	if r := c.Resources; r != nil {
		runT.CPUMs, runT.PGCPUMs, runT.IOBytes = r.EvaluatorCPUMs, r.PostgresCPUMs, r.IOBytes()
	}
	c.Costs = costsOf(&all, runT)
	var classes [nKinds][nClasses]classTotals
	var apart [nApart][nKinds][nClasses]int64
	for _, rp := range l.reps {
		rp.led.addClassTotals(&classes)
		rp.led.addApartTotals(&apart)
	}
	c.WindowCosts = windowCosts(c.Costs, classes)
	var windowed int64
	for _, w := range c.WindowCosts {
		if w.WindowClass != WindowNone {
			windowed += w.Evaluations
		}
	}
	c.WindowEvalsPerS = rate(windowed, wall)
	if len(l.reps) > 1 {
		for i, rp := range l.reps {
			// A replica's share of the run's WAL, CPU and I/O is its share of
			// the statements.
			share := func(v float64) float64 { return apportion(v, float64(stmts[i]), float64(total)) }
			rt := runTotals{WAL: int64(share(float64(c.WALBytes))), CPUMs: share(runT.CPUMs), Queued: int64(share(float64(queued)))}
			if runT.PGCPUMs != nil {
				v := share(*runT.PGCPUMs)
				rt.PGCPUMs = &v
			}
			if runT.IOBytes != nil {
				v := share(*runT.IOBytes)
				rt.IOBytes = &v
			}
			rf := ReplicaFigures{Replica: i, HeldKeys: rp.held, Costs: costsOf(&rp.led.b, rt)}
			for p := range nPhases {
				pc := PhaseCost{Phase: p.String(), Calls: l.repCalls[i][p], WallMs: millis(l.repWall[i][p])}
				for k := range nKinds {
					pc.Statements += rp.led.b[p][k].statements.Load()
					pc.DBMs += millis(time.Duration(rp.led.b[p][k].dbNanos.Load()))
				}
				pc.DBMs = round2(pc.DBMs)
				rf.Phases = append(rf.Phases, pc)
			}
			c.PerReplica = append(c.PerReplica, rf)
		}
	}
	var evals int64
	for _, k := range c.Costs {
		if k.Role == RoleEvaluation {
			evals += k.Evaluations
		}
	}
	for p := range nPhases {
		pc := PhaseCost{Phase: p.String(), Calls: l.phaseCalls[p], WallMs: millis(l.phaseWall[p])}
		for k := range nKinds {
			pc.Statements += all[p][k].statements.Load()
			pc.DBMs += millis(time.Duration(all[p][k].dbNanos.Load()))
		}
		pc.DBMs = round2(pc.DBMs)
		c.Phases = append(c.Phases, pc)
	}
	c.EvalsPerS = rate(evals, wall)
	leds := make([]*ledger, len(l.reps))
	for i, rp := range l.reps {
		leds[i] = rp.led
	}
	c.PipelinePhases = pipelinePhases(leds)
	c.StatementTexts = statementTexts(leds, c.PipelinePhases)
	var tickSpans, sweepSpans [][]span
	for _, led := range leds {
		tickSpans, sweepSpans = append(tickSpans, led.passSpans(false)), append(sweepSpans, led.passSpans(true))
	}
	b := busyOf(tickSpans, sweepSpans, l.winFrom, l.winTo)
	c.TickBusyShare, c.SweepBusyShare, c.TickBusyAfterS, c.SweepBusyAfterS = b.Tick, b.Sweep, b.TickAfterS, b.SweepAfterS
	c.HostIsolation = isolationOf(l.hostFrom, l.hostTo)
	l.out.mu.Lock()
	late := map[storage.EvalKind][]time.Duration{}
	for k, v := range l.out.late {
		late[k] = append([]time.Duration(nil), v...)
	}
	l.out.mu.Unlock()
	c.Lateness = latenessOf(late, unresolved, l.cfg.CalcEvery, l.cfg.SweepEvery)
	if l.cfg.probeBacklog {
		from, to := burstSpan(l.cfg.Stream, c.Burst, c.SweepBurst)
		c.Backlogs = stepBacklogs(l.probes, from, to)
	}
	if len(l.reps) == 1 && l.cfg.Clock == ClockWall {
		if c.Stages = l.stages(c); c.Stages != nil {
			l.cfg.logf("candidate %s: outcome stages:\n%s", l.name, c.Stages)
		}
	}
	c.PerSystem = perSystem(runCounts{c: c, classes: classes, apart: apart, platformSamples: l.platformSamples, platformChanges: l.platformChanges},
		l.cfg.SimSeconds, l.cfg.Systems)
	c.Own = ownFigures(statsOf(l.reps), l.primed, c.Batches)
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

// costs are the cost rows of a ledger with the run's WAL alone (a test's).
func costs(b *[nPhases][nKinds]bucket, wal int64) []KindCost {
	return costsOf(b, runTotals{WAL: wal})
}

// costsOf are the cost rows of a ledger: one per phase and kind evaluated,
// one claim-overhead row per kind a tick phase claims for, and the landing.
// The WAL, CPU and I/O are the run's, measured over the whole run (the phases
// overlap, so a per-phase reading would count another phase's work) and put
// on each row by its share of the run's statements (apportion).
func costsOf(b *[nPhases][nKinds]bucket, t runTotals) []KindCost {
	var all int64
	for p := range nPhases {
		for k := range nKinds {
			all += b[p][k].statements.Load()
		}
	}
	// book puts the run's totals on kc by its statements stmts.
	book := func(kc *KindCost, stmts float64) {
		kc.WALBytes = round2(apportion(float64(t.WAL), stmts, float64(all)))
		kc.CPUMs = round4(apportion(t.CPUMs, stmts, float64(all)))
		if t.PGCPUMs != nil {
			v := round4(apportion(*t.PGCPUMs, stmts, float64(all)))
			kc.PGCPUMs = &v
		}
		if t.IOBytes != nil {
			v := round2(apportion(*t.IOBytes, stmts, float64(all)))
			kc.IOBytes = &v
		}
	}
	var out []KindCost
	for p := range nPhases {
		if p == PhaseDrain {
			continue
		}
		evals := map[storage.EvalKind]int64{}
		var phaseEvals int64
		for k := 1; k < kindAction; k++ {
			bk := &b[p][k]
			if bk.statements.Load() == 0 && bk.calls.Load() == 0 {
				continue
			}
			kc := KindCost{Phase: p.String(), Kind: storage.EvalKinds()[k-1], Role: RoleEvaluation, Calls: bk.calls.Load(),
				Evaluations: bk.evaluations.Load(), Transitions: bk.transitions.Load(), Skips: bk.skips.Load(), Statements: bk.statements.Load(),
				DBMs: millis(time.Duration(bk.dbNanos.Load())), WallMs: millis(time.Duration(bk.evalNanos.Load()))}
			book(&kc, float64(kc.Statements))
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
			kc := KindCost{Phase: p.String(), Role: RoleLanding, Statements: stmts, DBMs: db}
			book(&kc, float64(stmts))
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
			book(&kc, float64(stmts)*share)
			kc.perEvaluation()
			out = append(out, kc)
		}
	}
	return append(out, actionCosts(b, t, book)...)
}

// actionCosts are the rows of the action rules (#3354): the outbox write
// the alarm transitions made, summed over the phases they ran in (Evaluations
// is the rows queued), the worker's deliveries (the rows it took) and the
// statements of its passes outside any delivery. The write's statements are
// booked here, not to the rule kind whose transaction held them.
func actionCosts(b *[nPhases][nKinds]bucket, t runTotals, book func(*KindCost, float64)) []KindCost {
	var out []KindCost
	var w bucket
	for p := range nPhases {
		if p != PhaseDrain {
			w.add(&b[p][kindAction])
		}
	}
	if w.statements.Load() > 0 || t.Queued > 0 {
		kc := KindCost{Phase: "outbox", Kind: ActionKind, Role: RoleOutboxWrite, Evaluations: t.Queued, Statements: w.statements.Load(),
			DBMs: millis(time.Duration(w.dbNanos.Load()))}
		book(&kc, float64(kc.Statements))
		kc.perEvaluation()
		out = append(out, kc)
	}
	if d := &b[PhaseDrain][kindAction]; d.statements.Load() > 0 || d.calls.Load() > 0 {
		kc := KindCost{Phase: PhaseDrain.String(), Kind: ActionKind, Role: RoleDelivery, Calls: d.calls.Load(), Evaluations: d.evaluations.Load(),
			Statements: d.statements.Load(), DBMs: millis(time.Duration(d.dbNanos.Load())), WallMs: millis(time.Duration(d.evalNanos.Load()))}
		book(&kc, float64(kc.Statements))
		kc.perEvaluation()
		out = append(out, kc)
	}
	if i := &b[PhaseDrain][0]; i.statements.Load() > 0 {
		kc := KindCost{Phase: PhaseDrain.String(), Kind: ActionKind, Role: RoleDrainIdle, Statements: i.statements.Load(),
			DBMs: millis(time.Duration(i.dbNanos.Load()))}
		book(&kc, float64(kc.Statements))
		out = append(out, kc)
	}
	return out
}

// perEvaluation fills the row's per-evaluation figures.
func (k *KindCost) perEvaluation() {
	k.WallMsPerEval = per(k.WallMs, k.Evaluations)
	k.DBMsPerEval = per(k.DBMs, k.Evaluations)
	k.StmtsPerEval = per(float64(k.Statements), k.Evaluations)
	k.WALPerEval = per(k.WALBytes, k.Evaluations)
	k.CPUMsPerEval = per4(k.CPUMs, k.Evaluations)
	k.PGCPUMsPerEval = perPtr4(k.PGCPUMs, k.Evaluations)
	k.IOPerEval = perPtr(k.IOBytes, k.Evaluations)
}

// replica is one evaluator of a run: its gateway (its own pool), its
// evaluator, its ledger, and how many evaluation keys it holds (0: every one).
type replica struct {
	gw   *storage.PG
	ev   storage.Evaluator
	led  *ledger
	held int
}

// openReplicas opens the run's replicas on the database at dsn: one holding
// every evaluation key, or cfg.Replicas holding disjoint keys by a static hash
// of each key (storage.HashEvalKey), each on a pool of its own. The placement
// leader that would hand keys out (#3269) is not built.
func openReplicas(ctx context.Context, cfg Config, dsn, name string, classes map[string]string, apart map[string]int) ([]replica, func(), error) {
	n := max(1, cfg.Replicas)
	var keys []storage.EvalKey
	if n > 1 {
		gw, err := storage.NewPG(ctx, dsn, secretOption())
		if err != nil {
			return nil, nil, err
		}
		keys, err = gw.EvalKeys(ctx)
		gw.Close()
		if err != nil {
			return nil, nil, err
		}
	}
	// One lossy waker's draw per run, shared by the replicas, as one NATS
	// subject would be; its drops are seeded by the stream's seed.
	lossy := newLossyWaker(cfg.DropWakes, cfg.Stream.Seed)
	var reps []replica
	closeAll := func() {
		for _, r := range reps {
			r.gw.Close()
		}
	}
	for i := range n {
		led := &ledger{classes: classes, apart: apart, tl: &timeline{}}
		opts := []storage.Option{secretOption(), storage.WithQueryTracer(led)}
		held := 0
		if n > 1 {
			o := storage.HashEvalKey(i, n, keys)
			hk, _ := o.Held()
			held = len(hk)
			opts = append(opts, storage.WithEvaluationHolder(o))
		}
		gw, err := storage.NewPG(ctx, dsn, opts...)
		if err != nil {
			closeAll()
			return nil, nil, err
		}
		if cfg.DropWakes > 0 {
			gw.SetWaker(lossy.waker(gw))
		}
		ev, err := gw.EvaluatorWith(name, storage.EvaluatorOptions{BatchSize: cfg.EvalBatch})
		if err != nil {
			gw.Close()
			closeAll()
			return nil, nil, err
		}
		if cfg.slowSweep > 0 {
			ev = slowSweep{ev, cfg.slowSweep}
		}
		reps = append(reps, replica{gw: gw, ev: ev, led: led, held: held})
	}
	return reps, closeAll, nil
}

// statsOf is each replica's own figures now (storage.StatsReporter), the
// zero figures for a replica reporting none.
func statsOf(reps []replica) []storage.EvaluatorStats {
	out := make([]storage.EvaluatorStats, len(reps))
	for i, r := range reps {
		if sr, ok := r.ev.(storage.StatsReporter); ok {
			out[i] = sr.Stats()
		}
	}
	return out
}

// ownFigures combines the replicas' own figures since base (the figures
// after the unmeasured prime), nil when the candidate reports none.
func ownFigures(now, base []storage.EvaluatorStats, landings int) *OwnFigures {
	var o OwnFigures
	has := false
	for i, s := range now {
		if m := s.EvalKeyMap; m != nil && i == 0 {
			mm := *m
			if b := base[i].EvalKeyMap; b != nil {
				mm.Misses, mm.Invalidations = mm.Misses-b.Misses, mm.Invalidations-b.Invalidations
			}
			o.EvalKeyMap, has = &mm, true
		}
		if i == 0 && s.Recovery != "" {
			o.Recovery, has = s.Recovery, true
		}
		if w := s.Wakes; w != nil {
			b := base[i].Wakes
			if b == nil {
				b = &storage.WakeStats{}
			}
			if o.Wakes == nil {
				o.Wakes = &storage.WakeStats{}
			}
			o.Wakes.Carried += w.Carried - b.Carried
			o.Wakes.Dropped += w.Dropped - b.Dropped
			o.Wakes.Fallbacks += w.Fallbacks - b.Fallbacks
			o.Wakes.DueMarkRows += w.DueMarkRows - b.DueMarkRows
			has = true
		}
	}
	if !has {
		return nil
	}
	if o.Wakes != nil && landings > 0 {
		o.DurableWritesPerLanding = round2(float64(o.Wakes.DueMarkRows) / float64(landings))
	}
	return &o
}

// slowSweep is an evaluator whose sweep takes at least d on the wall: a
// test's (Config.slowSweep). It hides the evaluator's optional interfaces,
// so it suits the reference, which has none.
type slowSweep struct {
	storage.Evaluator
	d time.Duration
}

func (s slowSweep) Sweep(ctx context.Context, now time.Time) error {
	t := time.Now()
	err := s.Evaluator.Sweep(ctx, now)
	time.Sleep(s.d - time.Since(t))
	return err
}

// lossyWaker loses a share of the wakes the gateways hand it, on a seeded
// draw: the bench's fault injector for a wake that never arrives, which the
// holder's backstop must recover from the due marks.
type lossyWaker struct {
	mu  sync.Mutex
	pct float64
	rng *rand.Rand
}

func newLossyWaker(pct float64, seed uint64) *lossyWaker {
	return &lossyWaker{pct: pct, rng: rand.New(rand.NewPCG(seed, seed^0x3340))}
}

func (l *lossyWaker) drops() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.pct > 0 && l.rng.Float64()*100 < l.pct
}

// waker is the Waker for gw: its landings' wakes, less the ones lost, filed
// in gw's own pipeline as the in-process waker files them.
func (l *lossyWaker) waker(gw *storage.PG) storage.Waker { return lossyWakerFor{l, gw} }

type lossyWakerFor struct {
	l  *lossyWaker
	gw *storage.PG
}

func (w lossyWakerFor) Wake(_ context.Context, wakes []storage.Wake) {
	kept := make([]storage.Wake, 0, len(wakes))
	for _, wk := range wakes {
		if !w.l.drops() {
			kept = append(kept, wk)
		}
	}
	w.gw.ReceiveWakes(kept)
}

// pipelineBacklogSQL counts the evaluation pipeline's backlog: the component
// event rules' due marks, the calc rules' pending marks of both tiers and the
// systems whose standard rules are due.
const pipelineBacklogSQL = `select (select count(*) from component_event_due) + (select count(*) from component_calc_rule_pending)
	+ (select count(*) from system_calc_rule_pending) + (select count(*) from system_event_rule_due),
	(select count(*) from pg_stat_activity where datname = current_database() and wait_event_type = 'Lock')`

// probe is one second's reading for the saturation mode: what each queue
// has completed so far (the evaluations the replicas ran, the samples
// landed, the database time every phase spent) and each backlog's depth.
func (l *loop) probe(ctx context.Context, conn *pgx.Conn, start time.Time) (probePoint, error) {
	var marks, waits float64
	if err := conn.QueryRow(ctx, pipelineBacklogSQL).Scan(&marks, &waits); err != nil {
		return probePoint{}, fmt.Errorf("saturation probe: %w", err)
	}
	var evals, dbNanos int64
	for _, rp := range l.reps {
		for p := range nPhases {
			for k := range nKinds {
				b := &rp.led.b[p][k]
				dbNanos += b.dbNanos.Load()
				if p != PhaseDrain && k > 0 && k < kindAction {
					evals += b.evaluations.Load()
				}
			}
		}
	}
	l.mu.Lock()
	landed := l.c.Samples
	l.mu.Unlock()
	return probePoint{at: time.Since(start).Seconds(),
		counts:   map[string]float64{QueueEvaluation: float64(evals), QueueIngest: float64(landed), QueueDatabase: float64(dbNanos) / 1e9},
		backlogs: map[string]float64{QueueEvaluation: marks, QueueIngest: float64(l.enqueued.Load() - landed), QueueDatabase: waits},
	}, nil
}
