package labfootprint

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/closedloop"
	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/obsstat"
)

const (
	pollRunHTTP = "poll_run_p95_ms/http"
	answerHTTP  = "simulator_answer_p95_ms/http"
)

// timedRuns is three clean runs whose endpoint figures come through the closed
// loop from what an outpost and its simulator counted: polls that each took
// poll, and simulated answers that each took answer.
func timedRuns(poll, answer time.Duration) []ScaleReport {
	return runsWith(3, func(_ int, r *ScaleReport) {
		tally := collection.NewRequestTally()
		before := tally.Snapshot(time.Now())
		hist := obsstat.LatencyHistogram{}
		for range 500 {
			tally.PollRan("http", poll)
			hist.Record(answer)
		}
		sim := func(h []uint64) collection.SimObservation {
			return collection.SimObservation{Outpost: "edge-hq", FleetGeneration: 1,
				Protocols: []collection.SimProtocolObservation{{Protocol: "http", Latency: h}}}
		}
		got := closedloop.SummarizeEndpoints([]closedloop.OutpostBracket{{Outpost: "edge-hq", Window: 5 * time.Minute,
			Start: collection.EndpointObservation{SimBefore: sim(nil), Outpost: before, SimAfter: sim(nil)},
			End:   collection.EndpointObservation{SimBefore: sim(hist.Counts()), Outpost: tally.Snapshot(time.Now()), SimAfter: sim(hist.Counts())}}})
		r.Endpoints.Protocols = got.Protocols
	})
}

// A slow poll of ours moves the gated figure, and leaves the simulator's.
func TestASlowPollMovesTheGatedFigure(t *testing.T) {
	base := baselineOf(t, timedRuns(10*time.Millisecond, time.Millisecond))
	v := ComparePerf(base, timedRuns(40*time.Millisecond, time.Millisecond), nil)
	if f := figureNamed(t, v, pollRunHTTP); f.Status != PerfFail {
		t.Errorf("%s reads %s (%v against %v), want fail", pollRunHTTP, f.Status, f.Observed, f.Baseline)
	}
	if f := figureNamed(t, v, answerHTTP); f.Delta != 0 {
		t.Errorf("%s moved by %v ms, want none", answerHTTP, f.Delta)
	}
}

// A slow simulated answer moves the simulator's figure, which is reported and
// never fails the gate, however far it moves.
func TestASlowSimulatedAnswerMovesOnlyTheSimulatorsFigure(t *testing.T) {
	base := baselineOf(t, timedRuns(10*time.Millisecond, time.Millisecond))
	v := ComparePerf(base, timedRuns(10*time.Millisecond, 8*time.Millisecond), nil)
	f := figureNamed(t, v, answerHTTP)
	if f.Status != PerfReported || f.Class != ClassReported || f.Delta < 6 {
		t.Errorf("%s reads %s, class %s, delta %v; want reported with the rise", answerHTTP, f.Status, f.Class, f.Delta)
	}
	if v.Status != PerfPass {
		t.Errorf("verdict %s, want pass: the simulator's time never gates", v.Status)
	}
	var out strings.Builder
	v.WriteTable(&out)
	for _, line := range strings.Split(out.String(), "\n") {
		if strings.Contains(line, answerHTTP) && slices.Contains(strings.Fields(line), "0%") {
			t.Errorf("a figure that never gates shows a tolerance: %s", line)
		}
	}
}

// The simulator's figure never refuses a baseline either: runs that spread on
// it still write one.
func TestASpreadSimulatorFigureStillMakesABaseline(t *testing.T) {
	runs := timedRuns(10*time.Millisecond, time.Millisecond)
	runs[2] = timedRuns(10*time.Millisecond, 9*time.Millisecond)[0]
	if _, err := GenerateBaseline(gateInputs(), runs, nil); err != nil {
		t.Fatalf("GenerateBaseline: %v", err)
	}
}

// A baseline from before the gate timed polls still reads: its old endpoint
// figure gates nothing, and the new one is reported as not in the baseline.
func TestAnOldBaselineReportsThePollFigure(t *testing.T) {
	old := baselineOf(t, runsWith(3, nil))
	old.Figures = slices.DeleteFunc(old.Figures, func(f BaselineFigure) bool { return f.Name == pollRunHTTP })
	old.Figures = append(old.Figures, BaselineFigure{Name: "endpoint_latency_p95_ms/http", Median: 0.1})
	var buf strings.Builder
	if err := old.Write(&buf); err != nil {
		t.Fatal(err)
	}
	read, err := ReadBaseline(strings.NewReader(buf.String()))
	if err != nil {
		t.Fatal(err)
	}
	v := ComparePerf(read, timedRuns(40*time.Millisecond, time.Millisecond), nil)
	if f := figureNamed(t, v, pollRunHTTP); f.Status != PerfReported || f.Note != "not in the baseline" {
		t.Errorf("%s reads %s (%q), want reported, not in the baseline", pollRunHTTP, f.Status, f.Note)
	}
	for _, f := range v.Figures {
		if f.Name == "endpoint_latency_p95_ms/http" {
			t.Errorf("the old figure is still read: %+v", f)
		}
	}
}

const pollRunWS = "poll_run_p95_ms/websocket"

// countedRuns is three clean runs, each holding a websocket poll figure over
// that many poll runs, and an http one over plenty.
func countedRuns(p95 float64, polls ...int) []ScaleReport {
	return runsWith(3, func(i int, r *ScaleReport) {
		r.Endpoints.Protocols = append(r.Endpoints.Protocols, closedloop.EndpointProtocol{
			Protocol: "websocket", PollRun: closedloop.Quantiles{P95: p95, N: polls[i%len(polls)]}})
	})
}

// A baseline leaves out a poll figure any of whose runs had too few polls,
// however far its runs spread, and says how many it had.
func TestTooFewPollRunsStayOutOfABaseline(t *testing.T) {
	runs := countedRuns(7, 900, 399, 900)
	runs[2].Endpoints.Protocols[1].PollRun.P95 = 20
	base, err := GenerateBaseline(gateInputs(), runs, nil)
	if err != nil {
		t.Fatalf("GenerateBaseline: %v", err)
	}
	for _, f := range base.Figures {
		if f.Name == pollRunWS {
			t.Errorf("the baseline holds %+v, from a run with 399 polls", f)
		}
	}
	notes := strings.Join(TooFewPollRuns(runs), "\n")
	if !strings.Contains(notes, pollRunWS) || !strings.Contains(notes, "399") || !strings.Contains(notes, "400") {
		t.Errorf("notes %q, want the figure, the 399 it had and the 400 it needs", notes)
	}
	if strings.Contains(notes, pollRunHTTP) {
		t.Errorf("notes name a figure with enough polls: %q", notes)
	}
}

// A check whose run has too few polls reports the figure, slower or not, and
// that holds for a protocol that ran no polls at all.
func TestTooFewPollRunsNeverGateACheck(t *testing.T) {
	base := baselineOf(t, countedRuns(7, 900))
	for name, c := range map[string]struct {
		runs  []ScaleReport
		polls int
	}{
		"one short run": {countedRuns(70, 900, 225, 900), 225},
		"no polls":      {runsWith(3, nil), 0},
	} {
		v := ComparePerf(base, c.runs, nil)
		f := figureNamed(t, v, pollRunWS)
		want := fmt.Sprintf("%d poll runs", c.polls)
		if f.Status != PerfReported || f.PollRuns == nil || *f.PollRuns != c.polls ||
			!strings.Contains(f.Note, want) || !strings.Contains(f.Note, "400") {
			t.Errorf("%s: %s (%q), polls %v; want reported, naming %d and 400", name, f.Status, f.Note, f.PollRuns, c.polls)
		}
		if v.Status != PerfPass {
			t.Errorf("%s: verdict %s, want pass", name, v.Status)
		}
	}
}

// At exactly 400 polls in every run the figure gates, and the table says how
// many it had.
func TestFourHundredPollRunsGate(t *testing.T) {
	base := baselineOf(t, countedRuns(7, 400))
	v := ComparePerf(base, countedRuns(70, 400), nil)
	if f := figureNamed(t, v, pollRunWS); f.Status != PerfFail {
		t.Fatalf("%s reads %s (%q), want fail", pollRunWS, f.Status, f.Note)
	}
	var out strings.Builder
	v.WriteTable(&out)
	if !strings.Contains(out.String(), "POLL RUNS") {
		t.Fatalf("no poll runs column:\n%s", out.String())
	}
	for _, line := range strings.Split(out.String(), "\n") {
		if strings.Contains(line, pollRunWS) && !slices.Contains(strings.Fields(line), "400") {
			t.Errorf("the row does not show its 400 polls: %s", line)
		}
	}
}

// A protocol with enough polls still fails on a slowdown beside one without.
func TestEnoughPollRunsStillFailBesideTooFew(t *testing.T) {
	base := baselineOf(t, countedRuns(7, 225))
	v := ComparePerf(base, runsWith(3, func(i int, r *ScaleReport) {
		*r = countedRuns(70, 225)[i]
		r.Endpoints.Protocols[0].PollRun.P95 = 40
	}), nil)
	if f := figureNamed(t, v, pollRunHTTP); f.Status != PerfFail {
		t.Errorf("%s reads %s, want fail", pollRunHTTP, f.Status)
	}
	if f := figureNamed(t, v, pollRunWS); f.Status != PerfReported {
		t.Errorf("%s reads %s, want reported", pollRunWS, f.Status)
	}
}
