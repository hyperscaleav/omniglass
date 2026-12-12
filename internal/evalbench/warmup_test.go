package evalbench

import (
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A ledger's counts at the window's start are taken off its totals at the
// end, every one the report reads: the phase buckets, the class and apart
// totals and the pipeline's phases.
func TestLedgerBaselineLeavesOnlyTheWindow(t *testing.T) {
	t.Parallel()
	l := &ledger{}
	k := kindIndex(storage.EvalComponentEvent)
	book := func(evals int64) {
		l.b[PhaseCalc][k].evaluations.Add(evals)
		l.b[PhaseCalc][k].statements.Add(2 * evals)
		l.cls[k][0].evaluations.Add(evals)
		l.apartCls[apartBench][k][0].Add(evals)
		l.pipe.mu.Lock()
		if l.pipe.by == nil {
			l.pipe.by = map[string]*pipeTally{}
		}
		if l.pipe.by[capacity.PhaseSweep] == nil {
			l.pipe.by[capacity.PhaseSweep] = &pipeTally{}
		}
		tl := l.pipe.by[capacity.PhaseSweep]
		tl.passes++
		tl.nanos += int64(time.Second)
		tl.evals[k] += evals
		l.pipe.mu.Unlock()
	}
	book(10) // the warm-up
	base := l.baseline()
	book(3) // the window
	l.subtract(base)
	if got := l.b[PhaseCalc][k].evaluations.Load(); got != 3 {
		t.Errorf("evaluations %d, want the window's 3", got)
	}
	if got := l.b[PhaseCalc][k].statements.Load(); got != 6 {
		t.Errorf("statements %d, want 6", got)
	}
	var cls [nKinds][nClasses]classTotals
	l.addClassTotals(&cls)
	var apart [nApart][nKinds][nClasses]int64
	l.addApartTotals(&apart)
	if cls[k][0].evaluations != 3 || apart[apartBench][k][0] != 3 {
		t.Errorf("class %d and apart %d evaluations, want 3 each", cls[k][0].evaluations, apart[apartBench][k][0])
	}
	ph := pipelinePhases([]*ledger{l})
	if len(ph) != 1 || ph[0].Passes != 1 || ph[0].WallMs != 1000 || ph[0].Evaluations[string(storage.EvalComponentEvent)] != 3 {
		t.Errorf("pipeline phases %+v, want one pass of 1000 ms and 3 evaluations", ph)
	}
}

// What the outcomes saw during the warm-up is dropped, awaited and reached.
func TestOutcomesResetDropsTheWarmUp(t *testing.T) {
	t.Parallel()
	o := newOutcomes()
	o.expect(expectation{kind: storage.EvalComponentEvent, rule: "r", owner: "a"})
	o.latency[storage.EvalComponentEvent] = []time.Duration{time.Second}
	o.late[storage.EvalComponentEvent] = []time.Duration{time.Second}
	o.superseded[storage.EvalComponentEvent] = 2
	o.burstN, o.burstDrain = 1, time.Second
	o.reset()
	if o.len() != 0 || len(o.latency[storage.EvalComponentEvent]) != 0 || len(o.late[storage.EvalComponentEvent]) != 0 ||
		o.superseded[storage.EvalComponentEvent] != 0 || o.burstN != 0 || o.burstDrain != 0 {
		t.Errorf("outcomes after a reset: %+v", o)
	}
}

// The burst lands halfway through the measured window, after the warm-up.
func TestSettlePutsTheBurstAfterTheWarmUp(t *testing.T) {
	t.Parallel()
	_, s := settle(LoadProfile{Burst: 0.5}, StreamConfig{Seed: 1, Cadence: 30, ChangeEvery: 600}, 60, 300)
	if s.BurstAt != 210 {
		t.Errorf("burst at %d, want 60 + 300/2 = 210", s.BurstAt)
	}
}
