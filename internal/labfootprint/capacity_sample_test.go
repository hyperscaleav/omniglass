package labfootprint

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"
)

const capacityBodyOK = `{"queues":[
 {"queue":"ingest","actual_utilization":0.10},
 {"queue":"evaluation","actual_utilization":0.30},
 {"queue":"evaluation:calc","actual_utilization":0.05},
 {"queue":"outbox"}],
 "evaluations_per_second":12.5,"evaluations_per_second_label":"measured on this install",
 "systems_priced_by_standard":8,"systems_priced_by_rate":2,
 "falling_behind":[],"bottleneck":"evaluation",
 "pipeline":{"complete":true,"missing":[],"utilization":0.25}}`

func TestParseCapacity(t *testing.T) {
	at := time.Unix(100, 0)
	s, err := ParseCapacity([]byte(capacityBodyOK), at)
	if err != nil {
		t.Fatal(err)
	}
	if s.Queues[EvaluationQueue] != 0.30 || s.Queues["ingest"] != 0.10 {
		t.Fatalf("queues %v", s.Queues)
	}
	if _, ok := s.Queues["outbox"]; ok {
		t.Fatal("a queue with no actual must be absent, not zero")
	}
	if s.SystemsCounted != 10 || s.EvaluationsPerSecond != 12.5 || s.PipelineUtilization == nil || *s.PipelineUtilization != 0.25 || !s.PipelineComplete {
		t.Fatalf("sample %+v", s)
	}
	if s.Bottleneck != "evaluation" || !s.At.Equal(at) {
		t.Fatalf("sample %+v", s)
	}
}

func TestParseCapacityIncompletePipelineHasNoPrediction(t *testing.T) {
	s, err := ParseCapacity([]byte(`{"queues":[{"queue":"evaluation","actual_utilization":0}],"pipeline":{"complete":false,"missing":["pipeline:workers"]}}`), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if s.PipelineUtilization != nil || len(s.PipelineMissing) != 1 {
		t.Fatalf("sample %+v", s)
	}
	if u, ok := s.Queues[EvaluationQueue]; !ok || u != 0 {
		t.Fatal("a reported zero stays a zero")
	}
}

func TestParseCapacityRefusesBadBodies(t *testing.T) {
	for _, body := range []string{``, `not json`, `{}`, `{"queues":[]}`} {
		if _, err := ParseCapacity([]byte(body), time.Now()); err == nil {
			t.Errorf("%q: want an error", body)
		}
	}
}

func TestMeanCapacityAveragesOverTheSamplesThatCarryAFigure(t *testing.T) {
	samples := []CapacitySample{
		{Queues: map[string]float64{"evaluation": 0.2, "ingest": 0.1}, EvaluationsPerSecond: 10, PipelineUtilization: f64(0.4), SystemsCounted: 5, LoadAvg1: f64(1)},
		{Queues: map[string]float64{"evaluation": 0.4}, EvaluationsPerSecond: 20, SystemsCounted: 6, LoadAvg1: f64(3)},
		{Queues: map[string]float64{"evaluation": 0.6, "ingest": 0.3}, EvaluationsPerSecond: 30, PipelineUtilization: f64(0.6), SystemsCounted: 6},
	}
	m := MeanCapacity(samples)
	near := func(got, want float64) {
		t.Helper()
		if math.Abs(got-want) > 1e-9 {
			t.Fatalf("got %v want %v", got, want)
		}
	}
	if m.Samples != 3 || m.QueueSamples["ingest"] != 2 || m.QueueSamples["evaluation"] != 3 {
		t.Fatalf("mean %+v", m)
	}
	near(*m.EvaluationActual, 0.4)
	near(m.Queues["ingest"], 0.2)
	near(m.EvaluationsPerSecond, 20)
	near(*m.PipelinePredicted, 0.5)
	if m.PipelinePredictedSamples != 2 || m.SystemsCounted != 6 {
		t.Fatalf("mean %+v", m)
	}
	near(*m.LoadAvg1, 2)
}

func TestMeanCapacityAveragesMemory(t *testing.T) {
	m := MeanCapacity([]CapacitySample{
		{WorkingSetMiB: map[string]float64{"server": 100, "db": 200}, MemoryTotalMiB: 300},
		{WorkingSetMiB: map[string]float64{"server": 140, "db": 200}, MemoryTotalMiB: 340},
		{}, // a read whose containers could not be read counts for neither
	})
	if m.MemoryTotalMiB != 320 || m.WorkingSetMiB["server"] != 120 || m.WorkingSetMiB["db"] != 200 {
		t.Fatalf("mean %+v", m)
	}
}

func TestMeanCapacityOfNothing(t *testing.T) {
	m := MeanCapacity(nil)
	if m.Samples != 0 || m.EvaluationActual != nil || m.PipelinePredicted != nil || m.LoadAvg1 != nil {
		t.Fatalf("mean %+v", m)
	}
}

func TestStealShare(t *testing.T) {
	a, err := ParseCPUStat(strings.NewReader("cpu  100 0 100 700 50 0 0 50 0 0\ncpu0 1 2 3 4 5 6 7 8 9 10\n"))
	if err != nil {
		t.Fatal(err)
	}
	if a.Total != 1000 || a.Steal != 50 {
		t.Fatalf("times %+v", a)
	}
	b, _ := ParseCPUStat(strings.NewReader("cpu  150 0 150 1000 100 0 0 100 0 0\n"))
	got, ok := StealShare(a, b)
	if !ok || math.Abs(got-0.1) > 1e-9 {
		t.Fatalf("steal %v %v", got, ok)
	}
	if _, ok := StealShare(b, b); ok {
		t.Fatal("no time passed reads as not measured")
	}
	if _, ok := StealShare(b, a); ok {
		t.Fatal("a counter that went backwards reads as not measured")
	}
}

func TestParseCPUStatRefusesBadInput(t *testing.T) {
	for _, in := range []string{"", "intr 1 2 3\n", "cpu 1 2\n", "cpu a b c d e\n"} {
		if _, err := ParseCPUStat(strings.NewReader(in)); err == nil {
			t.Errorf("%q: want an error", in)
		}
	}
}

func TestParseLoadAvg(t *testing.T) {
	l, err := ParseLoadAvg("0.52 0.40 0.30 1/200 12345\n")
	if err != nil || l != 0.52 {
		t.Fatalf("load %v %v", l, err)
	}
	if _, err := ParseLoadAvg("1"); err == nil {
		t.Fatal("want an error")
	}
}

func TestParseStandardCounts(t *testing.T) {
	rows, err := ParseStandardCounts("zeta|2\n|1\nalpha|7\n")
	if err != nil {
		t.Fatal(err)
	}
	want := []StandardCount{{"(none)", 1}, {"alpha", 7}, {"zeta", 2}}
	if len(rows) != 3 || rows[0] != want[0] || rows[1] != want[1] || rows[2] != want[2] {
		t.Fatalf("rows %v", rows)
	}
	if rows, err := ParseStandardCounts(""); err != nil || len(rows) != 0 {
		t.Fatalf("empty: %v %v", rows, err)
	}
	if _, err := ParseStandardCounts("nope"); err == nil {
		t.Fatal("want an error")
	}
}

func TestCapacityReportJSONShape(t *testing.T) {
	r := SummarizeCapacity(CapacityReport{Build: "b1", Scenario: "university", Systems: 0, WarmupS: 60, WindowS: 120, SampleEveryS: 30})
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"build", "scenario", "systems", "systems_by_standard", "warmup_seconds", "window_seconds", "sample_every_seconds", "mean", "host", "samples"} {
		if _, ok := m[k]; !ok {
			t.Errorf("missing %q in %s", k, b)
		}
	}
	if string(m["samples"]) != "[]" || string(m["systems_by_standard"]) != "[]" {
		t.Errorf("empty lists must be [], not null: %s", b)
	}
	var mean map[string]json.RawMessage
	_ = json.Unmarshal(m["mean"], &mean)
	for _, k := range []string{"evaluation_actual_utilization", "evaluations_per_second", "pipeline_predicted_utilization", "queue_actual_utilization", "systems_counted"} {
		if _, ok := mean[k]; !ok {
			t.Errorf("mean is missing %q", k)
		}
	}
}

func TestCapacityTableNamesTheEvaluationFigure(t *testing.T) {
	r := SummarizeCapacity(CapacityReport{Scenario: "university", Systems: 10, SystemsByStandard: []StandardCount{{"lecture-hall", 1}},
		Samples: []CapacitySample{{Queues: map[string]float64{"evaluation": 0.125}, EvaluationsPerSecond: 4}}})
	tab := r.Table()
	for _, want := range []string{"evaluation actual", "12.50%", "lecture-hall", "pipeline predicted", "not reported"} {
		if !strings.Contains(tab, want) {
			t.Errorf("table lacks %q:\n%s", want, tab)
		}
	}
}
