package evalbench

import (
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A ledger's counts at the window's start are taken off its totals at the
// end, every one the report reads: the phase buckets, the class totals and
// the pipeline's phases.
func TestLedgerBaselineLeavesOnlyTheWindow(t *testing.T) {
	t.Parallel()
	l := &ledger{}
	k := kindIndex(storage.EvalComponentEvent)
	book := func(evals int64) {
		l.b[PhaseCalc][k].evaluations.Add(evals)
		l.b[PhaseCalc][k].statements.Add(2 * evals)
		l.cls[k][0].evaluations.Add(evals)
		l.pipe.mu.Lock()
		if l.pipe.by == nil {
			l.pipe.by = map[string]*pipeTally{}
		}
		if l.pipe.by[pipelineSweep] == nil {
			l.pipe.by[pipelineSweep] = &pipeTally{}
		}
		tl := l.pipe.by[pipelineSweep]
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
	if cls[k][0].evaluations != 3 {
		t.Errorf("class evaluations %d, want 3", cls[k][0].evaluations)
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
