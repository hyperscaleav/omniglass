package evalbench

import (
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// Recheck holds a report's steps again from what they recorded: a hairline
// miss at a tick no busier than a step that held now holds, a miss at a
// busier tick fails and becomes the bottleneck, the largest held follows, and
// a step that recorded no lateness keeps its verdict.
func TestRecheckHoldsRecordedStepsAgain(t *testing.T) {
	t.Parallel()
	lat := func(p99 float64) []KindLateness {
		return []KindLateness{{Kind: storage.EvalSystemEvent, Lateness: Latency{P99Ms: p99}, LimitMs: 3000, Met: p99 <= 3000}}
	}
	step := func(systems int, busy, p99 float64, held bool) CapacityStep {
		return CapacityStep{Systems: systems, TickBusyShare: busy, Lateness: lat(p99), Held: held, Verdict: "old",
			Backlogs: []StepBacklog{{Queue: QueueEvaluation, Allowed: 200}}, Queues: []StepQueue{{Queue: QueueEvaluation}}}
	}
	r := Report{Settings: Settings{Scenario: "university", Standard: "medium-classroom"}, Capacity: []CapacityResult{{Candidate: "production", Replicas: 1,
		LargestHeld: 300, Steps: []CapacityStep{step(300, 0.30, 1200, true), step(500, 0.38, 2900, true), step(700, 0.37, 3018, false),
			step(1000, 0.62, 3400, false), {Systems: 2000, Held: false, Verdict: "kept as it was"}}}}}
	rows := Recheck(&r)
	if len(rows) != 5 {
		t.Fatalf("%d rows", len(rows))
	}
	want := []bool{true, true, true, false, false}
	for i, row := range rows {
		if row.Held != want[i] || r.Capacity[0].Steps[i].Held != want[i] {
			t.Errorf("step %d (%d systems): held %v, want %v (%+v)", i, row.Systems, row.Held, want[i], row)
		}
	}
	if st := r.Capacity[0].Steps[2]; st.BusiestHeldTickShare != 0.38 || st.Verdict != "held" || !st.Queues[0].Met {
		t.Errorf("the hairline step %+v, want held against the 0.38 tick that held before it", st)
	}
	if rows[3].Worst != "system_event" || rows[3].WorstRatio != 1.13 || !strings.Contains(r.Capacity[0].Steps[3].Verdict, "late") {
		t.Errorf("the busier late step %+v", rows[3])
	}
	if rows[4].Recorded || r.Capacity[0].Steps[4].Verdict != "kept as it was" {
		t.Errorf("a step with no lateness %+v, want its verdict kept", rows[4])
	}
	if res := r.Capacity[0]; res.LargestHeld != 700 || res.Next == nil || res.Next.Systems != 1000 || res.Next.Phase != "system_event" {
		t.Errorf("result largest %d next %+v, want 700 held and system_event late at 1,000", res.LargestHeld, res.Next)
	}
	if tab := RecheckTable(rows); !strings.Contains(tab, "medium-classroom") || strings.Count(tab, "\n") != 6 {
		t.Errorf("table:\n%s", tab)
	}
}

// A capacity run learns the curve, not a gate (#3454): a step is marked late
// when any kind's p99 lateness passes its reference limit, and kept up while
// neither backlog grew, the stream ran to its end and a burst drained. The
// run goes on past a late step and stops only at one that did not keep up;
// the result names the first late step and the first that did not keep up.
func TestCurveMarksAndTheStop(t *testing.T) {
	t.Parallel()
	lat := func(p99 float64) []KindLateness {
		return []KindLateness{{Kind: storage.EvalSystemEvent, Lateness: Latency{P99Ms: p99}, LimitMs: 3000}}
	}
	ok := []StepBacklog{{Queue: QueueEvaluation, Allowed: 200}}
	grew := []StepBacklog{{Queue: QueueEvaluation, Allowed: 200, SlopePerS: 5, SpanS: 600, Grew: true}}
	steps := []CapacityStep{
		{Systems: 500, Lateness: lat(1000), Backlogs: ok},
		{Systems: 1000, Lateness: lat(3400), Backlogs: ok},
		{Systems: 2000, Lateness: lat(9000), Backlogs: ok},
		{Systems: 3000, Lateness: lat(20000), Backlogs: grew},
	}
	for i := range steps {
		markStep(&steps[i])
	}
	wantLate, wantKept := []bool{false, true, true, true}, []bool{true, true, true, false}
	for i, st := range steps {
		if st.Late != wantLate[i] || st.KeptUp != wantKept[i] || stopsAt(st) == wantKept[i] {
			t.Errorf("step %d: late %v kept up %v stops %v; want late %v kept up %v", st.Systems, st.Late, st.KeptUp, stopsAt(st), wantLate[i], wantKept[i])
		}
	}
	res := &CapacityResult{Steps: steps}
	finishCapacity(res)
	if res.FallsLateAt != 1000 || res.CannotKeepUpAt != 3000 {
		t.Errorf("falls late at %d, cannot keep up at %d; want 1,000 and 3,000", res.FallsLateAt, res.CannotKeepUpAt)
	}
	// An aborted stream and a burst that never drained did not keep up.
	for _, st := range []CapacityStep{{Systems: 1, Aborted: "ingest 40 s behind"}, {Systems: 1, Burst: &SweepBurst{DrainS: 90}}} {
		markStep(&st)
		if st.KeptUp || !stopsAt(st) {
			t.Errorf("%+v: want it not kept up, the run stopped", st)
		}
	}
}
