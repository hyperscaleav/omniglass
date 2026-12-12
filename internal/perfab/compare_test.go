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
		t.Fatalf("one repeat cannot judge noise: %+v", f)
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
	for _, n := range []string{"evaluator heap peak bytes", "evaluator heap mean bytes", "postgres memory peak bytes", "net sent bytes per s", "net received bytes per s"} {
		find(t, res.Points[0], n)
	}
	for _, f := range res.Points[0].Figures {
		if f.Name == "postgres memory mean bytes" {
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
