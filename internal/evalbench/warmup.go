package evalbench

import (
	"context"
	"time"
)

// The warm-up (#3454). A step may run WarmupSeconds of its stream before the
// measured window, so the figures cover the steady state and not the start:
// the first ticks, the first evaluations of a fleet just primed, a pool still
// opening connections. At the window's start (beginSteady) the run takes a
// baseline of every count it keeps and clears every list it keeps; at its end
// the counts are the totals less the baseline, so a pass running across the
// boundary is counted once, whole, in the window it ended in.

// bucketVals are a bucket's counts at one moment.
type bucketVals struct {
	statements, dbNanos, calls, evaluations, transitions, skips, visited, evalNanos int64
}

func (b *bucket) vals() bucketVals {
	return bucketVals{b.statements.Load(), b.dbNanos.Load(), b.calls.Load(), b.evaluations.Load(), b.transitions.Load(),
		b.skips.Load(), b.visited.Load(), b.evalNanos.Load()}
}

func (b *bucket) sub(v bucketVals) {
	b.statements.Add(-v.statements)
	b.dbNanos.Add(-v.dbNanos)
	b.calls.Add(-v.calls)
	b.evaluations.Add(-v.evaluations)
	b.transitions.Add(-v.transitions)
	b.skips.Add(-v.skips)
	b.visited.Add(-v.visited)
	b.evalNanos.Add(-v.evalNanos)
}

// ledgerBase is a ledger's counts at one moment.
type ledgerBase struct {
	b     [nPhases][nKinds]bucketVals
	cls   [nKinds][nClasses][2]int64
	apart [nApart][nKinds][nClasses]int64
	pipe  map[string]pipeTally
	// shapes are the statement shapes' counts (shapes.go).
	shapes map[*shapeInfo][nPipe]shapeVals
}

// baseline reads l's counts.
func (l *ledger) baseline() *ledgerBase {
	base := &ledgerBase{pipe: map[string]pipeTally{}, shapes: l.shapeBaseline()}
	for p := range nPhases {
		for k := range nKinds {
			base.b[p][k] = l.b[p][k].vals()
		}
	}
	for k := range nKinds {
		for c := range nClasses {
			base.cls[k][c] = [2]int64{l.cls[k][c].evaluations.Load(), l.cls[k][c].nanos.Load()}
		}
	}
	for a := range nApart {
		for k := range nKinds {
			for c := range nClasses {
				base.apart[a][k][c] = l.apartCls[a][k][c].Load()
			}
		}
	}
	l.pipe.mu.Lock()
	defer l.pipe.mu.Unlock()
	for name, t := range l.pipe.by {
		cp := *t
		cp.spans = nil
		base.pipe[name] = cp
	}
	return base
}

// subtract takes base off l's counts. It runs once the run's goroutines have
// stopped.
func (l *ledger) subtract(base *ledgerBase) {
	if base == nil {
		return
	}
	l.shapeSubtract(base.shapes)
	for p := range nPhases {
		for k := range nKinds {
			l.b[p][k].sub(base.b[p][k])
		}
	}
	for k := range nKinds {
		for c := range nClasses {
			l.cls[k][c].evaluations.Add(-base.cls[k][c][0])
			l.cls[k][c].nanos.Add(-base.cls[k][c][1])
		}
	}
	for a := range nApart {
		for k := range nKinds {
			for c := range nClasses {
				l.apartCls[a][k][c].Add(-base.apart[a][k][c])
			}
		}
	}
	l.pipe.mu.Lock()
	defer l.pipe.mu.Unlock()
	for name, b := range base.pipe {
		t := l.pipe.by[name]
		if t == nil {
			continue
		}
		t.passes -= b.passes
		t.nanos -= b.nanos
		t.statements -= b.statements
		t.dbNanos -= b.dbNanos
		t.commits -= b.commits
		t.commitNanos -= b.commitNanos
		for k := range nKinds {
			t.evals[k] -= b.evals[k]
			t.trans[k] -= b.trans[k]
			t.units[k] -= b.units[k]
			t.visited[k] -= b.visited[k]
			t.skips[k] -= b.skips[k]
		}
	}
}

// reset forgets every outcome awaited or reached: the ones a later read sees
// are the window's own.
func (o *outcomes) reset() {
	o.mu.Lock()
	defer o.mu.Unlock()
	clear(o.pending)
	clear(o.latency)
	clear(o.late)
	clear(o.superseded)
	o.burstN, o.burstDrain, o.log = 0, 0, nil
}

// steadyBase is what a run held when the measured window began.
type steadyBase struct {
	leds                             []*ledgerBase
	samples, changes, eventLines     int64
	batches, refused                 int
	platformSamples, platformChanges int64
}

// beginSteady starts the measured window now: it takes the baseline, clears
// what the warm-up recorded and restarts the readings the run takes whole
// (the WAL, the lanes, the CPU). It runs once, at the end of the warm-up, or
// at the end of the stream when that ended before the warm-up did (a step cut
// short has no window to measure).
func (l *loop) beginSteady(ctx context.Context) error {
	l.steadyMu.Lock()
	defer l.steadyMu.Unlock()
	if l.steady {
		return nil
	}
	l.steady = true
	now := time.Now()
	l.hostFrom = readHost()
	l.mu.Lock()
	if l.winFrom.IsZero() || now.Before(l.winFrom) {
		l.winFrom = now
	}
	l.base = &steadyBase{samples: l.c.Samples, changes: l.c.Changes, eventLines: l.c.EventLines, batches: l.c.Batches, refused: l.c.Refused,
		platformSamples: l.platformSamples, platformChanges: l.platformChanges}
	for _, r := range l.reps {
		l.base.leds = append(l.base.leds, r.led.baseline())
	}
	l.ingest, l.calcLag, l.sweepLag, l.sweeps, l.ingestLate = nil, nil, nil, nil, nil
	l.calcOver, l.sweepOver, l.calcDepthMax = 0, 0, 0
	l.phaseCalls, l.phaseWall, l.behind = [nPhases]int{}, [nPhases]time.Duration{}, [nPhases]time.Duration{}
	for i := range l.repCalls {
		l.repCalls[i], l.repWall[i] = [nPhases]int{}, [nPhases]time.Duration{}
	}
	l.primed = statsOf(l.reps)
	l.mu.Unlock()
	l.out.reset()
	if l.act != nil {
		if err := l.act.beginSteady(ctx, l.obs); err != nil {
			return err
		}
	}
	if l.onSteady != nil {
		return l.onSteady(ctx)
	}
	return nil
}

// settleBase takes the warm-up's counts off the run's, once its goroutines
// have stopped.
func (l *loop) settleBase() {
	b := l.base
	if b == nil {
		return
	}
	c := &l.c
	c.Samples, c.Changes, c.EventLines, c.Batches, c.Refused = c.Samples-b.samples, c.Changes-b.changes, c.EventLines-b.eventLines, c.Batches-b.batches, c.Refused-b.refused
	l.platformSamples -= b.platformSamples
	l.platformChanges -= b.platformChanges
	for i, r := range l.reps {
		r.led.subtract(b.leds[i])
	}
	var keep []probePoint
	for _, p := range l.probes {
		if p.at >= float64(l.cfg.WarmupSeconds) {
			keep = append(keep, p)
		}
	}
	l.probes = keep
}
