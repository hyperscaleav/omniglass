package perfab

import (
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/evalbench"
)

// stepOf builds a tiny one-step bench report: the figures the comparison
// reads, and nothing else.
func stepOf(systems int, calcP99, busy, dbMs float64) evalbench.CapacityStep {
	return evalbench.CapacityStep{
		Systems:             systems,
		Held:                true,
		TickBusyShare:       busy,
		CalcTickLag:         evalbench.Latency{N: 10, P50Ms: calcP99 / 2, P99Ms: calcP99},
		EvaluatorMillicores: 500,
		PipelinePhases: []evalbench.PipelinePhase{
			{Phase: "housekeeping", Passes: 10, WallMs: dbMs * 1.5, Statements: 100, DBMs: dbMs, Commits: 10, CommitMs: dbMs / 10},
		},
		EvaluatorHeapPeakBytes: 3e8, EvaluatorHeapMeanBytes: 2e8,
		PostgresMemPeakBytes: fp(5e8), NetSentBytesPerS: fp(1e6), NetReceivedBytesPerS: fp(2e6),
		Pool:   &evalbench.PoolFigures{Acquires: 1000, Waited: 5, MeanWaitMs: 1.5},
		Queues: []evalbench.StepQueue{{Queue: "evaluation", DelayP99Ms: calcP99}},
	}
}

func fp(v float64) *float64 { return &v }

func reportOf(steps ...evalbench.CapacityStep) evalbench.Report {
	return evalbench.Report{Capacity: []evalbench.CapacityResult{{Candidate: "production", Replicas: 1, Steps: steps}}}
}

func find(t *testing.T, p Point, name string) Figure {
	t.Helper()
	for _, f := range p.Figures {
		if f.Name == name {
			return f
		}
	}
	t.Fatalf("figure %q not in the point", name)
	return Figure{}
}

func TestSameRefReportsNothingOutsideNoise(t *testing.T) {
	// The same ref run twice each side: the repeats differ a little, and
	// base and head are the same numbers.
	r1 := reportOf(stepOf(700, 100, 0.30, 450))
	r2 := reportOf(stepOf(700, 104, 0.31, 470))
	res, err := Compare(Run{Ref: "a", Repeats: []evalbench.Report{r1, r2}}, Run{Ref: "a", Repeats: []evalbench.Report{r2, r1}})
	if err != nil {
		t.Fatal(err)
	}
	if n := res.OutsideNoise(); n != 0 {
		t.Fatalf("same ref: %d figures outside noise, want 0", n)
	}
}

func TestClearlyFasterHeadIsReported(t *testing.T) {
	base := Run{Ref: "base", Repeats: []evalbench.Report{
		reportOf(stepOf(700, 100, 0.30, 450)), reportOf(stepOf(700, 104, 0.31, 460))}}
	head := Run{Ref: "head", Repeats: []evalbench.Report{
		reportOf(stepOf(700, 100, 0.30, 96)), reportOf(stepOf(700, 103, 0.31, 98))}}
	res, err := Compare(base, head)
	if err != nil {
		t.Fatal(err)
	}
	f := find(t, res.Points[0], "housekeeping db_ms")
	if !f.Outside || f.Diff >= 0 {
		t.Fatalf("db_ms: want a drop outside noise, got %+v", f)
	}
	if f.Base.Mean != 455 || f.Head.Mean != 97 {
		t.Fatalf("means: base %v head %v", f.Base.Mean, f.Head.Mean)
	}
	if g := find(t, res.Points[0], "calc tick lag p99 ms"); g.Outside {
		t.Fatalf("an unchanged figure read as a change: %+v", g)
	}
	if !strings.Contains(Markdown(res), "outside noise") {
		t.Fatal("markdown does not say what is outside noise")
	}
}

func TestOneRepeatHasNoNoiseBand(t *testing.T) {
	base := Run{Ref: "b", Repeats: []evalbench.Report{reportOf(stepOf(100, 100, 0.3, 450))}}
	head := Run{Ref: "h", Repeats: []evalbench.Report{reportOf(stepOf(100, 100, 0.3, 96))}}
	res, err := Compare(base, head)
	if err != nil {
		t.Fatal(err)
	}
	f := find(t, res.Points[0], "housekeeping db_ms")
	if f.NoiseKnown || f.Outside {
		t.Fatalf("one repeat cannot measure noise: %+v", f)
	}
}

func TestMissingPointIsANoteNotAPanic(t *testing.T) {
	base := Run{Ref: "b", Repeats: []evalbench.Report{reportOf(stepOf(100, 1, 0.1, 1), stepOf(700, 1, 0.1, 1))}}
	head := Run{Ref: "h", Repeats: []evalbench.Report{reportOf(stepOf(100, 1, 0.1, 1))}}
	res, err := Compare(base, head)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Points) != 2 || len(res.Points[1].Notes) == 0 {
		t.Fatalf("want a note on the point only one ref reached: %+v", res.Points)
	}
}

func TestMemoryAndNetworkAreCompared(t *testing.T) {
	r := reportOf(stepOf(100, 1, 0.1, 1))
	res, err := Compare(Run{Ref: "b", Repeats: []evalbench.Report{r}}, Run{Ref: "h", Repeats: []evalbench.Report{r}})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"bench process heap peak bytes", "bench process heap mean bytes", "postgres container memory peak bytes", "net sent bytes per s", "net received bytes per s"} {
		find(t, res.Points[0], n)
	}
	for _, f := range res.Points[0].Figures {
		if f.Name == "postgres container memory mean bytes" {
			t.Fatal("a figure the bench did not read was compared")
		}
	}
}

func TestReferenceMatchPerRef(t *testing.T) {
	corr := func(result string) evalbench.Report {
		return evalbench.Report{Candidates: []evalbench.Candidate{
			{Name: "per-mark-serial", DigestCheck: evalbench.DigestCheck{Result: "baseline"}},
			{Name: "production", DigestCheck: evalbench.DigestCheck{Result: result}}}}
	}
	r := reportOf(stepOf(100, 1, 0.1, 1))
	base := Run{Ref: "b", Repeats: []evalbench.Report{r}, Correctness: []evalbench.Report{corr("match")}}
	head := Run{Ref: "h", Repeats: []evalbench.Report{r}, Correctness: []evalbench.Report{corr("mismatch")}}
	res, err := Compare(base, head)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.ReferenceMatch) != 2 || res.ReferenceMatch[0].Result != "match" || res.ReferenceMatch[1].Result != "mismatch" {
		t.Fatalf("%+v", res.ReferenceMatch)
	}
	md := Markdown(res)
	if !strings.Contains(md, "mismatch") || strings.Contains(md, "carry no comparison") {
		t.Fatalf("markdown: %s", md)
	}
}

func TestNoReferenceCheckIsSaidNotInvented(t *testing.T) {
	r := reportOf(stepOf(100, 1, 0.1, 1))
	res, err := Compare(Run{Ref: "b", Repeats: []evalbench.Report{r}}, Run{Ref: "h", Repeats: []evalbench.Report{r}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(Markdown(res), "reference evaluator") {
		t.Fatal("report is silent about the reference evaluator check")
	}
}

func TestNoRepeatsIsAnError(t *testing.T) {
	if _, err := Compare(Run{Ref: "b"}, Run{Ref: "h"}); err == nil {
		t.Fatal("want an error with no results")
	}
}

func TestTQuantileMatchesTable(t *testing.T) {
	// Two-sided 99% critical values of Student's t (p = 0.995).
	for _, c := range []struct{ df, want float64 }{{1, 63.657}, {2, 9.925}, {4, 4.604}, {10, 3.169}, {30, 2.750}, {120, 2.617}, {1e6, 2.576}} {
		if got := tQuantile(0.995, c.df); got < c.want-0.002 || got > c.want+0.002 {
			t.Errorf("df %v: got %.4f want %.3f", c.df, got, c.want)
		}
	}
	// 95%, df 5: 2.571.
	if got := tQuantile(0.975, 5); got < 2.569 || got > 2.573 {
		t.Errorf("95%% df 5: %.4f", got)
	}
}

func TestWelchHalfWidth(t *testing.T) {
	a, b := statOf([]float64{100, 108, 95}), statOf([]float64{104, 97, 110})
	hw, ok := welchHalfWidth(a, b)
	if !ok || hw < 20 || hw > 30 {
		t.Fatalf("half-width %v ok %v", hw, ok)
	}
	if _, ok := welchHalfWidth(statOf([]float64{1}), b); ok {
		t.Fatal("one repeat gave an interval")
	}
}

func runOf(ref string, db ...float64) Run {
	r := Run{Ref: ref}
	for _, v := range db {
		r.Repeats = append(r.Repeats, reportOf(stepOf(700, v, 0.3, v*4)))
	}
	return r
}

func TestSameDistributionFlagsNothing(t *testing.T) {
	// Both refs drawn from the same values, with a realistic spread of
	// about 7 percent.
	res, err := Compare(runOf("a", 100, 108, 95), runOf("a", 104, 97, 110))
	if err != nil {
		t.Fatal(err)
	}
	if n := res.OutsideNoise(); n != 0 {
		t.Fatalf("%d figures flagged for the same distribution", n)
	}
	if res.Compared == 0 || res.ExpectedByChance != float64(res.Compared)*0.01 {
		t.Fatalf("compared %d expected %v", res.Compared, res.ExpectedByChance)
	}
}

func TestThirtyPercentShiftWithLowSpreadIsFlagged(t *testing.T) {
	res, err := Compare(runOf("a", 100, 101, 99), runOf("b", 70, 71, 69))
	if err != nil {
		t.Fatal(err)
	}
	f := find(t, res.Points[0], "calc tick lag p99 ms")
	if !f.Outside || f.Diff > -29 {
		t.Fatalf("%+v", f)
	}
}

func TestRoundingOnConstantFiguresIsNotAChange(t *testing.T) {
	// A constant 0.1 averaged over three repeats and over two differs by
	// float rounding alone.
	a, b := statOf([]float64{0.1, 0.1, 0.1}), statOf([]float64{0.1, 0.1})
	hw, ok := welchHalfWidth(a, b)
	if !ok {
		t.Fatalf("hw %v ok %v", hw, ok)
	}
	if outsideNoise(b.Mean-a.Mean, hw, a.Mean, b.Mean) {
		t.Fatal("float rounding was flagged")
	}
	if !outsideNoise(0.01, 0, 0.1, 0.11) {
		t.Fatal("a real difference between constant figures was not flagged")
	}
}

func TestNumKeepsSmallDifferencesVisible(t *testing.T) {
	for in, want := range map[float64]string{0.00001234: "1.23e-05", 0.0123: "0.0123", 5.5: "5.50", 1234: "1234"} {
		if got := num(in); got != want {
			t.Errorf("num(%v) = %q want %q", in, got, want)
		}
	}
}

func TestAbortedStepsAreLeftOutWithANote(t *testing.T) {
	cut := stepOf(700, 9999, 0.9, 9999)
	cut.Aborted = "ingest fell behind"
	cut.Held = false
	base := Run{Ref: "b", Repeats: []evalbench.Report{reportOf(stepOf(700, 100, 0.3, 450)), reportOf(cut), reportOf(stepOf(700, 102, 0.3, 452))}}
	head := Run{Ref: "h", Repeats: []evalbench.Report{reportOf(stepOf(700, 100, 0.3, 450)), reportOf(stepOf(700, 101, 0.3, 451))}}
	res, err := Compare(base, head)
	if err != nil {
		t.Fatal(err)
	}
	f := find(t, res.Points[0], "calc tick lag p99 ms")
	if f.Base.N != 2 || f.Base.Mean != 101 {
		t.Fatalf("aborted step was averaged in: %+v", f.Base)
	}
	if len(res.Points[0].Notes) == 0 {
		t.Fatal("no note about the aborted repeat")
	}
}

// Repeats that agree exactly say nothing about the next run: one pass fewer
// of 644 was flagged on two runs of the same build (#3589).
func TestATinyDifferenceBetweenSteadyRepeatsIsNotFlagged(t *testing.T) {
	for _, c := range []struct {
		base, head float64
		want       bool
	}{{644, 643, false}, {2845, 2831, false}, {644, 600, true}} {
		b, h := statOf([]float64{c.base, c.base}), statOf([]float64{c.head, c.head})
		half, known := welchHalfWidth(b, h)
		if got := known && outsideNoise(h.Mean-b.Mean, half, b.Mean, h.Mean); got != c.want {
			t.Errorf("%v to %v: flagged %v, want %v (half width %v)", c.base, c.head, got, c.want, half)
		}
	}
}

// An older base build records fewer figures than the head (no pool waits, no
// memory, no network). A figure only one build records is left out and a note
// says so: no false zero, no crash.
func TestAFigureOnlyOneBuildRecordsIsLeftOutWithANote(t *testing.T) {
	old := func() evalbench.CapacityStep {
		st := stepOf(700, 100, 0.30, 450)
		st.EvaluatorHeapPeakBytes, st.EvaluatorHeapMeanBytes = 0, 0
		st.PostgresMemPeakBytes, st.NetSentBytesPerS, st.NetReceivedBytesPerS = nil, nil, nil
		st.Pool = nil
		return st
	}
	oldRun := Run{Ref: "old", Repeats: []evalbench.Report{reportOf(old()), reportOf(old())}}
	newRun := Run{Ref: "new", Repeats: []evalbench.Report{reportOf(stepOf(700, 100, 0.30, 450)), reportOf(stepOf(700, 101, 0.30, 452))}}
	for _, c := range []struct {
		name       string
		base, head Run
	}{{"old base", oldRun, newRun}, {"old head", newRun, oldRun}} {
		res, err := Compare(c.base, c.head)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		p := res.Points[0]
		for _, name := range []string{"bench process heap peak bytes", "bench process heap mean bytes", "postgres container memory peak bytes", "net sent bytes per s", "pool mean wait ms"} {
			for _, f := range p.Figures {
				if f.Name == name {
					t.Fatalf("%s: %q compared against a build that does not record it: %+v", c.name, name, f)
				}
			}
		}
		notes := strings.Join(p.Notes, "\n")
		for _, want := range []string{"heap", "pool", "network"} {
			if !strings.Contains(notes, want) {
				t.Fatalf("%s: no note naming %q in %q", c.name, want, notes)
			}
		}
		if !strings.Contains(Markdown(res), "left out") {
			t.Fatalf("%s: markdown does not carry the note", c.name)
		}
	}
}
