package evalbench

import (
	"sync"
	"time"

	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The pipeline's phases (#3391): each capacity step reports, for each phase
// of the production candidate's tick (the component event pass, the calc
// drain, the system event pass) and for the sweep, its passes, their wall
// time together, and its evaluations and transitions by rule kind, the
// figures the capacity model fits each phase's fixed time a pass and each
// kind's time an evaluation and a transition from. The tick tells the
// ledger when each phase starts and ends (storage.PipelineObserver); a
// phase's evaluations are its loop phase's account read before and after,
// counters only.

// PipelinePhase is one phase's passes over a run.
type PipelinePhase struct {
	Phase  string  `json:"phase"`
	Passes int64   `json:"passes"`
	WallMs float64 `json:"wall_ms"`
	// Evaluations and Transitions are by rule kind (storage.EvalKind); a
	// transition is an evaluation that opened or cleared a mark.
	Evaluations map[string]int64 `json:"evaluations"`
	Transitions map[string]int64 `json:"transitions"`
	// Units, Visited and Skips are by rule kind too (#3454): a unit is one
	// evaluation batch (or a serial evaluation, or a read that found no
	// work); visited is the owners the units read, whether evaluated or
	// passed over; a skip is a visit the fingerprint passed over.
	Units   map[string]int64 `json:"units,omitempty"`
	Visited map[string]int64 `json:"visited,omitempty"`
	Skips   map[string]int64 `json:"skips,omitempty"`
	// Statements and DBMs are the phase's database statements and their
	// time, every kind's and those of no kind (the due read, the clock).
	Statements int64   `json:"statements,omitempty"`
	DBMs       float64 `json:"db_ms,omitempty"`
}

// pipeTally is one phase's running totals.
type pipeTally struct {
	passes, nanos         int64
	evals, trans          [nKinds]int64
	units, visited, skips [nKinds]int64
	statements, dbNanos   int64
}

// pipePhases are the phases in the order a report lists them.
var pipePhases = []string{storage.PipelineEventPass, storage.PipelineCalcDrain, storage.PipelineSystemPass, capacity.PhaseSweep}

// pipeLedger is a replica's phase totals, under mu.
type pipeLedger struct {
	mu sync.Mutex
	by map[string]*pipeTally
}

// PipelinePhase times one phase of the tick, read against the calc phase's
// account (storage.PipelineObserver).
func (l *ledger) PipelinePhase(phase string) func() { return l.timePhase(phase, PhaseCalc) }

// timePhase starts phase name, its evaluations read on loop phase p's
// account, and returns what ends it.
func (l *ledger) timePhase(name string, p Phase) func() { return l.timePass(name, p, false) }

// timePass is timePhase for a pass kicked outside any tick when kicked.
func (l *ledger) timePass(name string, p Phase, kicked bool) func() {
	start := time.Now()
	var e0, t0, s0, d0, u0, v0, q0 [nKinds]int64
	for k := range nKinds {
		e0[k], t0[k] = l.b[p][k].evaluations.Load(), l.b[p][k].transitions.Load()
		s0[k], d0[k] = l.b[p][k].skips.Load(), l.b[p][k].dbNanos.Load()
		u0[k], v0[k], q0[k] = l.b[p][k].calls.Load(), l.b[p][k].visited.Load(), l.b[p][k].statements.Load()
	}
	return func() {
		end := time.Now()
		took := end.Sub(start)
		if pk, ok := passKindOf(name); ok && l.tl != nil {
			r := passRec{kind: pk, start: start, end: end, kicked: kicked}
			for k := range nKinds {
				r.evals += l.b[p][k].evaluations.Load() - e0[k]
				r.skips += l.b[p][k].skips.Load() - s0[k]
				r.dbNanos += l.b[p][k].dbNanos.Load() - d0[k]
			}
			l.tl.pass(r)
		}
		l.pipe.mu.Lock()
		defer l.pipe.mu.Unlock()
		if l.pipe.by == nil {
			l.pipe.by = map[string]*pipeTally{}
		}
		t := l.pipe.by[name]
		if t == nil {
			t = &pipeTally{}
			l.pipe.by[name] = t
		}
		t.passes++
		t.nanos += int64(took)
		for k := range nKinds {
			t.evals[k] += l.b[p][k].evaluations.Load() - e0[k]
			t.trans[k] += l.b[p][k].transitions.Load() - t0[k]
			t.units[k] += l.b[p][k].calls.Load() - u0[k]
			t.visited[k] += l.b[p][k].visited.Load() - v0[k]
			t.skips[k] += l.b[p][k].skips.Load() - s0[k]
			t.statements += l.b[p][k].statements.Load() - q0[k]
			t.dbNanos += l.b[p][k].dbNanos.Load() - d0[k]
		}
	}
}

// pipelinePhases are the replicas' phase totals together, each phase that
// ran at least one pass, in pipePhases' order.
func pipelinePhases(leds []*ledger) []PipelinePhase {
	var out []PipelinePhase
	for _, name := range pipePhases {
		var sum pipeTally
		for _, l := range leds {
			l.pipe.mu.Lock()
			if t := l.pipe.by[name]; t != nil {
				sum.passes += t.passes
				sum.nanos += t.nanos
				sum.statements += t.statements
				sum.dbNanos += t.dbNanos
				for k := range nKinds {
					sum.evals[k] += t.evals[k]
					sum.trans[k] += t.trans[k]
					sum.units[k] += t.units[k]
					sum.visited[k] += t.visited[k]
					sum.skips[k] += t.skips[k]
				}
			}
			l.pipe.mu.Unlock()
		}
		if sum.passes == 0 {
			continue
		}
		ph := PipelinePhase{Phase: name, Passes: sum.passes, WallMs: millis(time.Duration(sum.nanos)),
			Evaluations: map[string]int64{}, Transitions: map[string]int64{},
			Units: map[string]int64{}, Visited: map[string]int64{}, Skips: map[string]int64{},
			Statements: sum.statements, DBMs: millis(time.Duration(sum.dbNanos))}
		for _, kind := range storage.EvalKinds() {
			k := kindIndex(kind)
			ph.Evaluations[string(kind)], ph.Transitions[string(kind)] = sum.evals[k], sum.trans[k]
			ph.Units[string(kind)], ph.Visited[string(kind)], ph.Skips[string(kind)] = sum.units[k], sum.visited[k], sum.skips[k]
		}
		out = append(out, ph)
	}
	return out
}
