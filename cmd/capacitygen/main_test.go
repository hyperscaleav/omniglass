package main

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/capacity"
)

func fixture(t *testing.T) Inputs {
	t.Helper()
	read := func(p string) []byte {
		b, err := os.ReadFile(filepath.Join("testdata", p))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	return Inputs{
		EvalBench:  NamedBytes{Path: "docs/src/generated/eval-bench.json", Data: read("eval-bench.json")},
		DriverCost: NamedBytes{Path: "docs/src/generated/drivercost.json", Data: read("drivercost.json")},
		Baselines:  []NamedBytes{{Path: "internal/labfootprint/baseline/corporate-300.json", Data: read("baseline/corporate-300.json")}},
	}
}

func build(t *testing.T, in Inputs) capacity.UnitCostFile {
	t.Helper()
	b, err := Generate(in)
	if err != nil {
		t.Fatal(err)
	}
	f, err := capacity.ParseUnitCosts(b)
	if err != nil {
		t.Fatalf("output does not parse: %v", err)
	}
	return f
}

func class(t *testing.T, f capacity.UnitCostFile, cores, gib int) capacity.ClassCosts {
	t.Helper()
	for _, c := range f.Classes {
		if c.Host.Cores == cores && c.Host.RAMBytes == int64(gib)<<30 {
			return c
		}
	}
	t.Fatalf("no class %d cores %d GiB in %+v", cores, gib, f.Classes)
	return capacity.ClassCosts{}
}

func op(c capacity.ClassCosts, kind string) (capacity.OperationRow, bool) {
	for _, o := range c.Operations {
		if o.Kind == kind {
			return o, true
		}
	}
	return capacity.OperationRow{}, false
}

func TestGoldenIsByteIdentical(t *testing.T) {
	a, err := Generate(fixture(t))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := Generate(fixture(t))
	if string(a) != string(b) {
		t.Fatal("two runs over the same inputs differ")
	}
	golden := filepath.Join("testdata", "unitcosts.golden.json")
	if os.Getenv("UPDATE_GOLDEN") != "" {
		if err := os.WriteFile(golden, a, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if string(a) != string(want) {
		t.Errorf("output differs from %s; rerun with UPDATE_GOLDEN=1 if intended", golden)
	}
}

func TestEvaluationRowFoldsClaimOverheadAndNamesItsSource(t *testing.T) {
	c := class(t, build(t, fixture(t)), 8, 16)
	o, ok := op(c, "system_calc")
	if !ok {
		t.Fatal("no system_calc row")
	}
	if o.Statements.Value != 11 || o.WALBytes.Value != 1100 || o.Statements.State != capacity.Calibrated {
		t.Errorf("system_calc = %+v", o)
	}
	if o.Statements.Source != "docs/src/generated/eval-bench.json" || o.Statements.Run == "" {
		t.Errorf("figure does not name its source and run: %+v", o.Statements)
	}
}

func TestMissingBenchRowIsMissingNotZero(t *testing.T) {
	c := class(t, build(t, fixture(t)), 8, 16)
	// the bench has no evaluation row for system_event (its claim overhead
	// row has zero evaluations), none for component_calc, or for action rules.
	for _, kind := range []string{"system_event", "component_calc", "action_rule"} {
		o, ok := op(c, kind)
		if !ok {
			t.Fatalf("no %s row: a kind the bench lacks must still be listed", kind)
		}
		if o.Statements.State != capacity.Missing || o.Statements.Value != 0 || o.Statements.Note == "" {
			t.Errorf("%s statements = %+v", kind, o.Statements)
		}
	}
	for _, o := range c.UnitCosts().Operations {
		if o.Kind == "system_event" && o.WindowClass == "" && o.State != capacity.Missing {
			t.Errorf("a row with a missing figure must read Missing, got %+v", o)
		}
	}
}

// The CPU and I/O rows are the evaluator's and the server's CPU milliseconds an
// evaluation takes (millicores at one a second) and the database's block bytes,
// claim overhead folded in as for the other figures.
func TestCPUAndIOPerEvaluation(t *testing.T) {
	c := class(t, build(t, fixture(t)), 8, 16)
	o, _ := op(c, "system_calc")
	if o.Millicores.Value != 2 || o.Millicores.State != capacity.Calibrated || o.Millicores.Note != "" {
		t.Errorf("system_calc millicores = %+v, want (100 + 300) ms over 200 evaluations", o.Millicores)
	}
	if o.IOBytes.Value != 250 || o.IOBytes.State != capacity.Calibrated {
		t.Errorf("system_calc io = %+v, want 50000 bytes over 200 evaluations", o.IOBytes)
	}
	e, _ := op(c, "component_event")
	if e.Millicores.Value != 2 || e.IOBytes.Value != 1000 {
		t.Errorf("component_event = %+v", e)
	}
}

// A bench report from before the CPU and I/O were measured leaves them missing
// with the reason, never zero.
func TestNoCPUFiguresIsMissingNotZero(t *testing.T) {
	in := fixture(t)
	d := string(in.EvalBench.Data)
	for _, f := range []string{`,"cpu_ms":50,"pg_cpu_ms":150,"io_bytes":100000`, `,"cpu_ms":80,"pg_cpu_ms":240,"io_bytes":40000`, `,"cpu_ms":20,"pg_cpu_ms":60,"io_bytes":10000`} {
		d = strings.Replace(d, f, "", 1)
	}
	in.EvalBench.Data = []byte(d)
	c := class(t, build(t, in), 8, 16)
	for _, kind := range []string{"component_event", "system_calc"} {
		o, _ := op(c, kind)
		if o.Millicores.State != capacity.Missing || o.IOBytes.State != capacity.Missing || o.Millicores.Value != 0 {
			t.Errorf("%s = %+v / %+v, want CPU and I/O missing", kind, o.Millicores, o.IOBytes)
		}
		if o.Statements.State != capacity.Calibrated {
			t.Errorf("%s statements = %+v, still measured", kind, o.Statements)
		}
	}
}

// Each kind has a row per window class: a measured class is priced, the rest
// say what is absent; a figure the class lacks (the server's CPU) is named.
func TestWindowClassRows(t *testing.T) {
	c := class(t, build(t, fixture(t)), 8, 16)
	win := func(kind, wc string) capacity.OperationRow {
		for _, o := range c.Operations {
			if o.Kind == kind && o.WindowClass == wc {
				return o
			}
		}
		t.Fatalf("no %s row for window class %q", kind, wc)
		return capacity.OperationRow{}
	}
	if n := win("component_event", "none"); n.Millicores.Value != 2 || n.Statements.Value != 10 || n.Millicores.State != capacity.Calibrated {
		t.Errorf("component_event none = %+v", n)
	}
	l := win("component_event", "long")
	if l.Millicores.Value != 0.5 || l.Millicores.Note == "" || l.Millicores.State != capacity.Calibrated {
		t.Errorf("component_event long = %+v, want the evaluator's CPU alone, said so", l.Millicores)
	}
	if s := win("component_event", "short"); s.Statements.State != capacity.Missing || s.Statements.Note == "" {
		t.Errorf("component_event short = %+v, want missing with the reason", s.Statements)
	}
	if x := win("system_calc", "long"); x.Millicores.State != capacity.Missing {
		t.Errorf("system_calc long = %+v", x.Millicores)
	}
	// The kind's own row stays first and is the only one the model prices by.
	var first string
	for _, o := range c.Operations {
		if o.Kind == "component_event" {
			first = o.WindowClass
			break
		}
	}
	if first != "" {
		t.Errorf("the first component_event row is window class %q, want the whole-evaluation row", first)
	}
}

func TestEntitiesAndRetention(t *testing.T) {
	f := build(t, fixture(t))
	c := class(t, f, 8, 16)
	ent := map[string]capacity.Figure{}
	for _, e := range c.Entities {
		ent[e.Entity] = e.RAMBytes
	}
	// the measured entities win over a candidate's own figure.
	if ent["evaluation_key_map_entry"].Value != 210 || ent["evaluation_key_map_entry"].State != capacity.Calibrated {
		t.Errorf("evaluation key entry = %+v", ent["evaluation_key_map_entry"])
	}
	if ent["fingerprint"].Value != 180 || ent["binding"].Value != 240 || ent["binding"].State != capacity.Calibrated {
		t.Errorf("fingerprint = %+v, binding = %+v (owner skip 150 + series 90)", ent["fingerprint"], ent["binding"])
	}
	var growth capacity.Figure
	for _, r := range c.Retention {
		if r.Kind == "database_growth_per_system/corporate-300" {
			growth = r.BytesPerDay
		}
	}
	if growth.Value != 1000 || growth.State != capacity.Calibrated {
		t.Errorf("growth = %+v", growth)
	}
	d := class(t, f, 8, 8)
	var poll capacity.OperationRow
	for _, o := range d.Operations {
		if o.Kind == "driver_poll/http/30s" {
			poll = o
		}
	}
	if poll.Millicores.Value != 3.5 || poll.Statements.State != capacity.NotApplicable {
		t.Errorf("driver poll = %+v", poll)
	}
	if got := d.UnitCosts().Operations[0].State; got != capacity.Calibrated {
		t.Errorf("driver poll row state = %v", got)
	}
}

func TestEmptyKindIsMissing(t *testing.T) {
	d := class(t, build(t, fixture(t)), 8, 8)
	for _, o := range d.Operations {
		if o.Kind == "driver_poll/ssh" && o.Millicores.State != capacity.Missing {
			t.Errorf("ssh = %+v", o.Millicores)
		}
	}
}

func TestEmptyListsAreArraysNotNull(t *testing.T) {
	b, err := Generate(fixture(t))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "null") {
		t.Error("the file holds a null list; a docs table maps it")
	}
}

// Without a production candidate every evaluation row is missing with the
// reason; the old evaluator's rows are never a fallback.
func TestNoProductionCandidateIsMissingNotAFallback(t *testing.T) {
	in := fixture(t)
	in.EvalBench.Data = []byte(strings.Replace(string(in.EvalBench.Data), `"name":"production"`, `"name":"renamed"`, 1))
	c := class(t, build(t, in), 8, 16)
	for _, kind := range []string{"component_event", "system_event", "component_calc", "system_calc"} {
		o, _ := op(c, kind)
		if o.Statements.State != capacity.Missing || o.Statements.Note != "needs a bench run of the production pipeline" {
			t.Errorf("%s statements = %+v", kind, o.Statements)
		}
	}
}

func TestProductionRowsIgnoreTheOldEvaluator(t *testing.T) {
	c := class(t, build(t, fixture(t)), 8, 16)
	o, _ := op(c, "system_event")
	if o.Statements.State != capacity.Missing {
		t.Errorf("system_event came from another candidate: %+v", o.Statements)
	}
}

// A report with no measured entities falls back to the candidate's own key map
// figure and leaves the others missing.
func TestEntitiesFallBackToTheCandidateFigure(t *testing.T) {
	in := fixture(t)
	d := string(in.EvalBench.Data)
	i, j := strings.Index(d, `"entity_ram":[`), strings.Index(d, `"candidates":[`)
	in.EvalBench.Data = []byte(d[:i] + d[j:])
	c := class(t, build(t, in), 8, 16)
	ent := map[string]capacity.Figure{}
	for _, e := range c.Entities {
		ent[e.Entity] = e.RAMBytes
	}
	if ent["evaluation_key_map_entry"].Value != 195 || ent["binding"].State != capacity.Missing || ent["fingerprint"].State != capacity.Missing {
		t.Errorf("entities = %+v", ent)
	}
}

// work is the class's row for one kind of work.
func work(t *testing.T, c capacity.ClassCosts, kind string) capacity.WorkRow {
	t.Helper()
	for _, w := range c.Work {
		if w.Kind == kind {
			return w
		}
	}
	t.Fatalf("no work row %s in %+v", kind, c.Work)
	return capacity.WorkRow{}
}

// A report with no dial run yet still makes the table: every kind of work is
// there, missing, naming the dial run that would fill it.
func TestWorkIsMissingWithoutADialRun(t *testing.T) {
	t.Parallel()
	c := class(t, build(t, fixture(t)), 8, 16)
	if len(c.Work) != len(capacity.WorkKinds()) {
		t.Fatalf("%d work rows, want one per kind %v", len(c.Work), capacity.WorkKinds())
	}
	for _, k := range capacity.WorkKinds() {
		w := work(t, c, k)
		if w.Millicores.State != capacity.Missing || w.Millicores.Note == "" {
			t.Errorf("%s: %+v, want missing with a reason", k, w.Millicores)
		}
	}
	if n := work(t, c, capacity.WorkChange).Millicores.Note; !strings.Contains(n, "-capacity-dial change_every") {
		t.Errorf("the change row's note %q does not name the run that fills it", n)
	}
}

// A dial's steps that held give its kind's unit cost: the slope of the CPU
// (the evaluator's and the server's) and of the database time against the
// kind's rate. A step that did not hold, a second replica's run and a run on
// another candidate are left out.
func TestWorkCostIsTheSlopeOfADialsSteps(t *testing.T) {
	t.Parallel()
	in := fixture(t)
	var eb map[string]any
	if err := json.Unmarshal(in.EvalBench.Data, &eb); err != nil {
		t.Fatal(err)
	}
	step := func(held bool, lines, evalMC, pgMC, db float64) map[string]any {
		return map[string]any{"held": held, "event_lines_per_s": lines, "evaluator_millicores": evalMC,
			"postgres_millicores": pgMC, "db_ms_per_s": map[string]float64{"ingest": db}}
	}
	res := func(candidate string, replicas int, steps ...map[string]any) map[string]any {
		return map[string]any{"candidate": candidate, "replicas": replicas, "dial": "events", "steps": steps}
	}
	// 2 CPU ms and 0.5 database ms per line: 100 lines/s cost 200
	// millicores and 50 database ms a second more than none.
	eb["sections"] = append(eb["sections"].([]any), map[string]any{"id": "capacity", "measurement": true, "runs": []any{
		map[string]any{"date": "2026-12-09", "measurement": true, "capacity": []any{
			res("production", 1, step(true, 0, 300, 100, 20), step(true, 100, 450, 150, 70), step(true, 200, 600, 200, 120), step(false, 400, 5000, 900, 900)),
			res("production", 2, step(true, 0, 1, 1, 1), step(true, 100, 9000, 9000, 9000)),
			res("per-mark-serial", 1, step(true, 0, 1, 1, 1), step(true, 100, 9000, 9000, 9000)),
		}},
	}})
	b, err := json.Marshal(eb)
	if err != nil {
		t.Fatal(err)
	}
	in.EvalBench.Data = b
	c := class(t, build(t, in), 8, 16)
	w := work(t, c, capacity.WorkEventLine)
	if w.Dial != "events" || w.Millicores.State != capacity.Calibrated || math.Abs(w.Millicores.Value-2) > 1e-9 ||
		w.DBMs.State != capacity.Calibrated || math.Abs(w.DBMs.Value-0.5) > 1e-9 || !strings.Contains(w.Millicores.Run, "events") {
		t.Fatalf("event line row %+v, want 2 millicores and 0.5 database ms a line, from the events run", w)
	}
	if work(t, c, capacity.WorkChange).Millicores.State != capacity.Missing {
		t.Error("a kind with no dial run took a cost")
	}
}

func TestStandardLoadsMarkTheReferences(t *testing.T) {
	t.Parallel()
	shapes := []capacity.StandardShape{
		{Name: "a", Slots: []capacity.SlotFill{{Slot: "x", Product: capacity.ProductLoad{Keys: []capacity.KeyRate{{Key: "k", SamplesPerS: 1.0 / 30, ChangesPerS: 1.0 / 60}}}, Rules: []capacity.KeyRule{{Key: "k"}}}}},
		{Name: "b"},
	}
	variants := map[string]string{"a": "p/a", "b": "b"}
	b, err := GenerateStandardLoads("s", shapes, variants, []string{"p/a"})
	if err != nil {
		t.Fatal(err)
	}
	f, err := capacity.ParseStandardLoads(b)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Standards) != 2 || !f.Standards[0].Reference || f.Standards[1].Reference || f.Standards[0].Load.SamplesPerS != 0.033333 || f.Standards[0].Load.EventRuleEvalsPerS != 0.016667 {
		t.Fatalf("file %+v", f)
	}
	// A variant of a parent standard is listed under its name and named as
	// the variant it is; a standard of no parent is its name alone.
	if f.Standards[0].Name != "a" || f.Standards[0].Variant != "p/a" || f.Standards[1].Variant != "" {
		t.Errorf("variants %q and %q, want p/a and none", f.Standards[0].Variant, f.Standards[1].Variant)
	}
	if again, _ := GenerateStandardLoads("s", shapes, variants, []string{"p/a"}); string(again) != string(b) {
		t.Error("the same shapes gave other bytes")
	}
	if _, err := GenerateStandardLoads("s", shapes, variants, []string{"missing"}); err == nil {
		t.Error("a reference with no shape was taken")
	}
}
