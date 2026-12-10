package evalbench

import (
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The lateness limits, at the server's cadences: the cadence of the pass
// that matures an outcome and two ticks, so 7 s for a component event
// streak (the 5 s sweep) and 3 s for the rest (the 1 s tick).
func TestLateLimits(t *testing.T) {
	t.Parallel()
	for k, want := range map[storage.EvalKind]time.Duration{
		storage.EvalComponentEvent: 7 * time.Second, storage.EvalSystemEvent: 3 * time.Second,
		storage.EvalComponentCalc: 3 * time.Second, storage.EvalSystemCalc: 3 * time.Second,
	} {
		if got := lateLimit(k, serverCalcEvery, serverSweepEvery); got != want {
			t.Errorf("%s: %s, want %s", k, got, want)
		}
	}
}

// backlogProbes is a second-by-second reading, each queue's backlog by depth(s)
// and completing 100 items a second.
func backlogProbes(secs int, depth func(s int) (eval, ingest float64)) []probePoint {
	var out []probePoint
	for s := range secs {
		e, i := depth(s)
		out = append(out, probePoint{at: float64(s), counts: map[string]float64{QueueEvaluation: float64(100 * s), QueueIngest: float64(100 * s)},
			backlogs: map[string]float64{QueueEvaluation: e, QueueIngest: i}})
	}
	return out
}

// A step's backlog holds while it grows by no more than the saturation
// mode allows (its floor, or a share of what the queue completed), and
// grows when past it; the burst's seconds are left out, so a burst that
// fills the queue and drains is not growth.
func TestStepBacklogs(t *testing.T) {
	t.Parallel()
	flat := stepBacklogs(backlogProbes(600, func(s int) (float64, float64) { return float64(s % 7), 3 }), 0, 0)
	if len(flat) != 2 || flat[0].Grew || flat[1].Grew || flat[0].Max != 6 || flat[0].CompletedPerS != 100 || flat[0].SpanS != 599 {
		t.Fatalf("a steady backlog: %+v, want both held", flat)
	}
	// Completing 100 a second for 599 s, a backlog may grow by 5 percent of
	// that, about 3,000: growing 1 a second (about 600) holds, 10 a second
	// (about 6,000) does not.
	slow := stepBacklogs(backlogProbes(600, func(s int) (float64, float64) { return float64(s), 0 }), 0, 0)
	fast := stepBacklogs(backlogProbes(600, func(s int) (float64, float64) { return float64(10 * s), 0 }), 0, 0)
	if slow[0].Grew || !fast[0].Grew || fast[0].Start != 0 || fast[0].End != 5990 || fast[0].SlopePerS != 10 {
		t.Fatalf("slow %+v, fast %+v; want the slow held and the fast grown", slow[0], fast[0])
	}
	burst := func(s int) (float64, float64) {
		if s >= 300 && s < 340 {
			return 5000, 0
		}
		return 0, 0
	}
	if b := stepBacklogs(backlogProbes(600, burst), 300, 341); b[0].Grew || b[0].Max != 0 {
		t.Fatalf("the burst left out: %+v, want held and no depth from it", b[0])
	}
	if stepBacklogs(nil, 0, 0) != nil {
		t.Error("no probes read a backlog")
	}
}

// The verdict: a stream cut short and a burst never drained first; else the
// queue or kind furthest past its limit; a slow tick is no reason at all.
// Outcomes past their limit fail a step only at a tick busier than the
// busiest step that held before it, or past one and a half times the limit;
// a backlog grown or an outcome never come fails it however idle.
func TestStepVerdict(t *testing.T) {
	t.Parallel()
	ok := []StepBacklog{{Queue: QueueEvaluation, Allowed: 200}, {Queue: QueueIngest, Allowed: 500}}
	lat := func(kind storage.EvalKind, p99 float64, unresolved int) []KindLateness {
		var out []KindLateness
		for _, k := range storage.EvalKinds() {
			l := KindLateness{Kind: k, LimitMs: 2000, Met: true}
			if k == kind {
				l.Lateness.P99Ms, l.Unresolved, l.Met = p99, unresolved, p99 <= 2000 && unresolved == 0
			}
			out = append(out, l)
		}
		return out
	}
	grew := []StepBacklog{{Queue: QueueEvaluation, SlopePerS: 2, SpanS: 600, Allowed: 400, Grew: true}, {Queue: QueueIngest, Allowed: 500}}
	for _, c := range []struct {
		name  string
		f     stepFacts
		held  bool
		phase string
		ratio float64
		says  string
	}{
		{"everything kept up", stepFacts{backlogs: ok, lateness: lat("", 0, 0)}, true, "", 0, ""},
		{"lateness at its limit holds", stepFacts{backlogs: ok, lateness: lat(storage.EvalSystemEvent, 2000, 0)}, true, "", 0, ""},
		// Past its limit at a tick busier than any step that held: late.
		{"late past its limit", stepFacts{backlogs: ok, lateness: lat(storage.EvalSystemEvent, 2800, 0), tickBusy: 0.6, heldBusy: 0.4}, false, "system_event", 1.4, "late"},
		// A hairline past its limit while no busier than a step that held:
		// a tail of a worker that keeps up, not a queue falling behind.
		{"a hairline miss at low busy holds", stepFacts{backlogs: ok, lateness: lat(storage.EvalSystemEvent, 2036, 0), tickBusy: 0.38, heldBusy: 0.4}, true, "", 0, ""},
		{"at the busiest held, still holds", stepFacts{backlogs: ok, lateness: lat(storage.EvalSystemEvent, 2400, 0), tickBusy: 0.4, heldBusy: 0.4}, true, "", 0, ""},
		// The first step has no step held before it: past its limit is late.
		{"past its limit with none held before", stepFacts{backlogs: ok, lateness: lat(storage.EvalSystemEvent, 2400, 0), tickBusy: 0.1}, false, "system_event", 1.2, "late"},
		// Past one and a half times its limit is late however idle.
		{"past 1.5 times its limit always fails", stepFacts{backlogs: ok, lateness: lat(storage.EvalSystemEvent, 3100, 0), tickBusy: 0.1, heldBusy: 0.9}, false, "system_event", 1.55, "late"},
		{"an outcome never came", stepFacts{backlogs: ok, lateness: lat(storage.EvalComponentCalc, 0, 3), tickBusy: 0.1, heldBusy: 0.9}, false, "component_calc", 0, "never came"},
		{"a backlog grew", stepFacts{backlogs: grew, lateness: lat("", 0, 0), heldBusy: 0.9}, false, QueueEvaluation, 3, "backlog grew"},
		{"the furthest past its limit", stepFacts{backlogs: grew, lateness: lat(storage.EvalSystemCalc, 8000, 0), heldBusy: 0.9}, false, "system_calc", 4, "late"},
		{"a stream cut short", stepFacts{backlogs: grew, aborted: "ingest 40 s behind"}, false, "ingest", 0, "40 s"},
		{"a burst never drained", stepFacts{backlogs: ok, burst: &SweepBurst{DrainS: 90}}, false, PhaseDrain.String(), 0, "drained"},
		{"a burst that drained holds", stepFacts{backlogs: ok, burst: &SweepBurst{DrainS: 9, Drained: true}}, true, "", 0, ""},
	} {
		held, why := stepVerdict(c.f)
		if held != c.held || why.phase != c.phase || why.ratio != c.ratio || !strings.Contains(why.reason, c.says) {
			t.Errorf("%s: held %v, %+v; want %v, %q at %v saying %q", c.name, held, why, c.held, c.phase, c.ratio, c.says)
		}
	}
}

// Each outcome's lateness is its latency less its rule's sustain, never
// below 0; a burst's outcomes are its drain's, not the steady lateness.
func TestOutcomeLatenessLessTheSustain(t *testing.T) {
	t.Parallel()
	o := newOutcomes()
	at := time.Unix(1000, 0)
	k := outcomeKey{storage.EvalComponentEvent, "r", "c"}
	o.expect(expectation{kind: k.kind, rule: "r", owner: "c", wantFiring: true, committed: at, sustain: 15 * time.Second})
	o.reached(map[outcomeKey]bool{k: true}, nil, at.Add(18*time.Second))
	o.expect(expectation{kind: k.kind, rule: "r", owner: "c", wantFiring: false, committed: at, sustain: 15 * time.Second})
	o.reached(map[outcomeKey]bool{k: false}, nil, at.Add(4*time.Second))
	o.expect(expectation{kind: k.kind, rule: "r", owner: "c", wantFiring: true, committed: at, burst: true})
	o.reached(map[outcomeKey]bool{k: true}, nil, at.Add(60*time.Second))
	if got := o.late[k.kind]; len(got) != 2 || got[0] != 3*time.Second || got[1] != 0 {
		t.Fatalf("lateness %v, want 3 s and 0, the burst's left out", got)
	}
	l := latenessOf(o.late, map[storage.EvalKind]int{storage.EvalSystemEvent: 1}, 1, 5)
	if len(l) != 4 || l[0].Kind != storage.EvalComponentEvent || l[0].LimitMs != 7000 || !l[0].Met || l[0].Lateness.MaxMs != 3000 || l[1].Met {
		t.Fatalf("lateness by kind %+v", l)
	}
	f := &Fleet{Sustains: map[string][2]float64{"r": {15, 30}}}
	u := Unit{Firing: []firingExpect{{Kind: storage.EvalComponentEvent, Rule: "r", Want: []int{0, 1}}}}
	if es := expectationsOf(f, u, 1, false, at); len(es) != 1 || es[0].sustain != 15*time.Second {
		t.Fatalf("a fire expectation %+v, want the fire sustain", es)
	}
	if es := expectationsOf(f, u, 0, false, at); len(es) != 1 || es[0].sustain != 30*time.Second {
		t.Fatalf("a clear expectation %+v, want the clear sustain", es)
	}
}

// The busy shares are the tick's phases' time, and the sweep's, over the
// stream's seconds; the burst's span is its second until its outcomes or its
// outbox drained, a second after.
func TestBusySharesAndTheBurstSpan(t *testing.T) {
	t.Parallel()
	ph := []PipelinePhase{{Phase: storage.PipelineEventPass, WallMs: 60000}, {Phase: storage.PipelineCalcDrain, WallMs: 30000},
		{Phase: storage.PipelineSystemPass, WallMs: 90000}, {Phase: capacity.PhaseSweep, WallMs: 12000}}
	if tick, sweep := busyShares(ph, 600); tick != 0.3 || sweep != 0.02 {
		t.Errorf("busy %v / %v, want 0.3 and 0.02", tick, sweep)
	}
	sc := StreamConfig{BurstUnits: 10, BurstAt: 300}
	if from, to := burstSpan(sc, &BurstFigures{AtS: 300, DrainMs: 4000}, &SweepBurst{DrainS: 9}); from != 300 || to != 310 {
		t.Errorf("burst span %v to %v, want 300 to 310", from, to)
	}
	if from, to := burstSpan(StreamConfig{}, nil, nil); from != 0 || to != 0 {
		t.Errorf("no burst: %v to %v", from, to)
	}
}
