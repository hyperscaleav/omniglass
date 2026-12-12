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
	// row has zero evaluations) or for component_calc.
	for _, kind := range []string{"system_event", "component_calc"} {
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

// An action rule is priced per action row queued: the outbox write and the
// worker's delivery of the rows it took, the idle passes left out (they are
// time-based), the wall time the delivery's. With no action row in the report
// the kind reads missing with the reason, never zero.
func TestActionRuleRowIsPerActionQueued(t *testing.T) {
	c := class(t, build(t, fixture(t)), 8, 16)
	o, ok := op(c, "action_rule")
	if !ok {
		t.Fatal("no action_rule row")
	}
	// (2000 + 800) statements, (120000 + 40000) WAL bytes, (400 + 150) database
	// ms and (40 + 120 + 20 + 60) CPU ms over the 200 rows queued.
	for name, f := range map[string]struct{ got, want float64 }{
		"statements": {o.Statements.Value, 14}, "wal": {o.WALBytes.Value, 800}, "db_ms": {o.DBMs.Value, 2.75},
		"wall_ms": {o.WallMs.Value, 1.5}, "millicores": {o.Millicores.Value, 1.2}, "io": {o.IOBytes.Value, 125},
	} {
		if f.got != f.want {
			t.Errorf("action_rule %s = %v, want %v", name, f.got, f.want)
		}
	}
	if o.Statements.State != capacity.Calibrated || o.Statements.Note == "" || !strings.Contains(o.Statements.Run, "production") {
		t.Errorf("action_rule statements = %+v, want calibrated from the production run, saying per what", o.Statements)
	}
	in := fixture(t)
	in.EvalBench.Data = []byte(strings.NewReplacer(`"role":"outbox_write"`, `"role":"x"`, `"role":"delivery"`, `"role":"y"`).Replace(string(in.EvalBench.Data)))
	m, _ := op(class(t, build(t, in), 8, 16), "action_rule")
	if m.Statements.State != capacity.Missing || m.Statements.Value != 0 || !strings.Contains(m.Statements.Note, "#3354") {
		t.Errorf("action_rule with no action rows = %+v, want missing with its reason", m.Statements)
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

// withoutFootprint is the fixture with no run that read the footprint.
func withoutFootprint(t *testing.T) Inputs {
	t.Helper()
	return editCandidates(t, func(c map[string]any) { delete(c, "footprint") })
}

// editCandidates is the fixture with edit applied to every candidate.
func editCandidates(t *testing.T, edit func(map[string]any)) Inputs {
	t.Helper()
	in := fixture(t)
	var m map[string]any
	if err := json.Unmarshal(in.EvalBench.Data, &m); err != nil {
		t.Fatal(err)
	}
	for _, s := range m["sections"].([]any) {
		for _, r := range s.(map[string]any)["runs"].([]any) {
			for _, c := range r.(map[string]any)["candidates"].([]any) {
				edit(c.(map[string]any))
			}
		}
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	in.EvalBench.Data = b
	return in
}

// The ingest queue's row is the landing rows over the samples landed, and
// the calc tick's the two calc kinds' rows together over their evaluations.
func TestLandingAndCalcTickRows(t *testing.T) {
	c := class(t, build(t, fixture(t)), 8, 16)
	l, ok := op(c, capacity.SampleLandingKind)
	if !ok {
		t.Fatalf("no %s row in %+v", capacity.SampleLandingKind, c.Operations)
	}
	// 50 statements, 9 ms, 5000 B WAL, 4 + 6 ms CPU, 2000 B I/O over 500
	// samples; the ingest phase's 100 ms wall.
	if l.Statements.Value != 0.1 || l.DBMs.Value != 0.018 || l.WALBytes.Value != 10 || l.Millicores.Value != 0.02 ||
		l.IOBytes.Value != 4 || l.WallMs.Value != 0.2 || l.DBMs.State != capacity.Calibrated || l.DBMs.Run != "single_replica 2026-12-07 production" {
		t.Errorf("landing = %+v", l)
	}
	k, ok := op(c, capacity.CalcTickKind)
	if !ok {
		t.Fatalf("no %s row", capacity.CalcTickKind)
	}
	// system_calc alone in the fixture: evaluation and claim, 2200
	// statements and 420 ms over 200 evaluations.
	if k.Statements.Value != 11 || k.DBMs.Value != 2.1 || k.Statements.State != capacity.Calibrated {
		t.Errorf("calc tick = %+v", k)
	}
	sz := capacity.SizingFromFile(build(t, fixture(t)))
	if sz.Database.State != capacity.Calibrated || sz.Database.LandingDBMs != 0.018 {
		t.Errorf("the model's database time = %+v, want the landing's 0.018 ms", sz.Database)
	}
}

// The bases and the lanes come from the footprint run; without one each is
// missing and names the run that fills it, and the outpost, which the bench
// does not run, is missing either way.
func TestBasesAndLanesFromTheFootprint(t *testing.T) {
	c := class(t, build(t, fixture(t)), 8, 16)
	base := map[string]capacity.BaseRow{}
	for _, b := range c.Bases {
		base[b.Role] = b
	}
	run := "single_replica 2026-12-07 production footprint"
	if s := base[capacity.RoleServer]; s.RAMBytes.Value != 50<<20 || s.RAMBytes.Run != run || s.DiskBytes.State != capacity.NotApplicable {
		t.Errorf("server base = %+v", s)
	}
	if d := base[capacity.RoleDatabase]; d.RAMBytes.Value != 4<<30 || d.DiskBytes.Value != 1<<30 || !strings.Contains(d.DiskBytes.Note, "3000-system") {
		t.Errorf("database base = %+v", d)
	}
	if o := base[capacity.RoleOutpost]; o.RAMBytes.State != capacity.Missing || o.DiskBytes.State != capacity.Missing {
		t.Errorf("outpost base = %+v, want missing", o)
	}
	lane := map[string]capacity.Figure{}
	for _, r := range c.Retention {
		lane[r.Kind] = r.BytesPerDay
	}
	if m := lane[capacity.LaneMetric]; m.Value != 80 || m.State != capacity.Calibrated || !strings.Contains(m.Note, "metric growth") {
		t.Errorf("metric lane = %+v", m)
	}
	if p := lane[capacity.LaneProperty]; p.Value != 2 || p.State != capacity.Calibrated {
		t.Errorf("property lane = %+v", p)
	}
	if tr := lane[capacity.LaneTrend]; tr.Value != 0.9 || tr.State != capacity.Calibrated {
		t.Errorf("trend lane = %+v", tr)
	}
	for _, k := range []string{"metric_sample", "property_sample"} {
		if _, ok := lane[k]; ok {
			t.Errorf("a %s row, which no lane reads", k)
		}
	}

	c = class(t, build(t, withoutFootprint(t)), 8, 16)
	for _, b := range c.Bases {
		if b.Role == capacity.RoleOutpost {
			continue
		}
		if b.RAMBytes.State != capacity.Missing || !strings.Contains(b.RAMBytes.Note, "-systems 3000 -candidates production") {
			t.Errorf("%s base without a footprint run = %+v, want missing and the run named", b.Role, b.RAMBytes)
		}
	}
	for _, r := range c.Retention {
		if r.Kind == capacity.LaneMetric && (r.BytesPerDay.State != capacity.Missing || !strings.Contains(r.BytesPerDay.Note, "eval-bench")) {
			t.Errorf("metric lane without a footprint run = %+v", r.BytesPerDay)
		}
	}
}

// A lane the footprint run did not grow has no figure: it is missing, not
// free.
func TestALaneThatDidNotGrowIsMissing(t *testing.T) {
	in := editCandidates(t, func(c map[string]any) {
		fp, ok := c["footprint"].(map[string]any)
		if !ok {
			return
		}
		for _, l := range fp["lanes"].([]any) {
			if l.(map[string]any)["lane"] == capacity.LaneProperty {
				delete(l.(map[string]any), "bytes_per_sample")
			}
		}
	})
	for _, r := range class(t, build(t, in), 8, 16).Retention {
		if r.Kind == capacity.LaneProperty && (r.BytesPerDay.State != capacity.Missing || !strings.Contains(r.BytesPerDay.Note, "did not grow")) {
			t.Errorf("property lane = %+v, want missing: it did not grow", r.BytesPerDay)
		}
	}
}

// With a footprint run in the report, every server and database figure the
// model sizes is calibrated: what stays missing is the outbox (#3354) and
// the outpost, which the bench does not run.
func TestAFootprintRunCalibratesTheServerAndDatabase(t *testing.T) {
	sz := capacity.SizingFromFile(build(t, fixture(t)))
	d := capacity.DefaultDeployment()
	d.EvaluatorConcurrency, d.CalcRulesPerSystem = 8, 1
	v := capacity.Volume{SystemsByType: map[string]int{"any": 500}, Standards: 1,
		Polls: []capacity.PollVolume{{Driver: "d", Task: "t", SamplesPerPoll: 20, PollsPerSecond: capacity.PollsAtCadence(500, 30), State: capacity.PollObserved}}}
	f := capacity.Model(v, sz, d, nil)
	for _, n := range f.NotYetCalibrated {
		if strings.HasPrefix(n, capacity.RoleServer) || strings.HasPrefix(n, capacity.RoleDatabase) || n == "ingest" || n == "calc_tick" || n == "database_pool" {
			t.Errorf("%q not yet calibrated with a footprint run", n)
		}
	}
	for _, r := range f.Roles {
		if r.Role == capacity.RoleOutpost {
			continue
		}
		for name, s := range map[string]capacity.FigureState{"cores": r.CoresState, "ram": r.RAMState, "disk": r.DiskState} {
			if s == capacity.FigureNotYetCalibrated {
				t.Errorf("%s %s not yet calibrated", r.Role, name)
			}
		}
	}
}

// The evaluation rates are the production candidate's smallest held step in
// the latest one-replica capacity run (a later two-replica run, whose servers
// each evaluate every system, is not read), its evaluations a second over its systems; the
// calc share is the cost run's (system_calc's 200 of the 300 evaluations),
// and the samples a second per system the same step's samples over its
// systems. A report with no capacity run leaves all three missing, never zero.
func TestRatesAreTheLatestCapacityRunsSmallestHeldStep(t *testing.T) {
	c := class(t, build(t, fixture(t)), 8, 16)
	got := map[string]capacity.Figure{}
	for _, r := range c.Rates {
		got[r.Kind] = r.PerSystemPerSecond
	}
	all, calc := got[capacity.RateEvaluation], got[capacity.RateCalcEvaluation]
	if all.State != capacity.Calibrated || all.Value != 0.03 || all.Run != "capacity 2026-12-07 production 1000 systems" {
		t.Errorf("evaluation rate = %+v, want 30/s over 1000 systems", all)
	}
	if calc.State != capacity.Calibrated || calc.Value != 0.03*200/300 {
		t.Errorf("calc rate = %+v, want two thirds of it", calc)
	}
	if s := got[capacity.RateSample]; s.State != capacity.Calibrated || s.Value != 0.18 {
		t.Errorf("sample rate = %+v, want 180/s over 1000 systems", s)
	}

	in := fixture(t)
	var eb map[string]any
	if err := json.Unmarshal(in.EvalBench.Data, &eb); err != nil {
		t.Fatal(err)
	}
	secs := eb["sections"].([]any)
	eb["sections"] = secs[:len(secs)-1]
	in.EvalBench.Data, _ = json.Marshal(eb)
	for _, r := range class(t, build(t, in), 8, 16).Rates {
		if r.PerSystemPerSecond.State != capacity.Missing || r.PerSystemPerSecond.Note == "" {
			t.Errorf("%s with no capacity run = %+v", r.Kind, r.PerSystemPerSecond)
		}
	}
}

// The sweep pass's wall time per system is the largest p99 sweep lag over
// the systems among the one-replica run's held steps (200 ms over 1,000
// systems beats 250 over 2,500); a later two-replica run is not read.
func TestSweepPassIsTheSlowestHeldPassPerSystem(t *testing.T) {
	c := class(t, build(t, fixture(t)), 8, 16)
	for _, o := range c.Operations {
		if o.Kind != capacity.SweepPassKind {
			continue
		}
		if o.WallMs.State != capacity.Calibrated || o.WallMs.Value != 0.2 {
			t.Fatalf("sweep pass wall = %+v, want 0.2 ms a system", o.WallMs)
		}
		return
	}
	t.Fatal("no sweep pass row")
}

func queueRow(t *testing.T, c capacity.ClassCosts, q string) capacity.QueueRow {
	t.Helper()
	for _, r := range c.Queues {
		if r.Queue == q {
			return r
		}
	}
	t.Fatalf("no %s queue row in %+v", q, c.Queues)
	return capacity.QueueRow{}
}

// withSaturation adds a one-replica saturation run of the production
// candidate to the capacity section's last run.
func withSaturation(t *testing.T) Inputs {
	t.Helper()
	in := fixture(t)
	var eb map[string]any
	if err := json.Unmarshal(in.EvalBench.Data, &eb); err != nil {
		t.Fatal(err)
	}
	eb["host_class"].(map[string]any)["speed_loop_ns"] = 4.5e6
	for _, s := range eb["sections"].([]any) {
		sec := s.(map[string]any)
		if sec["id"] != "capacity" {
			continue
		}
		runs := sec["runs"].([]any)
		runs = append(runs, map[string]any{"date": "2026-12-09", "measurement": true, "saturation": []any{map[string]any{
			"candidate": "production", "replicas": 1, "fleets": []any{
				map[string]any{"systems": 1000, "max": []any{
					map[string]any{"queue": "evaluation", "unit": "evaluations", "per_s": 120, "reached": true},
					map[string]any{"queue": "ingest", "unit": "samples", "per_s": 9000, "reached": false},
					map[string]any{"queue": "database_pool", "unit": "database seconds", "per_s": 3.5, "reached": true}}},
				map[string]any{"systems": 4000, "max": []any{
					map[string]any{"queue": "evaluation", "unit": "evaluations", "per_s": 80, "reached": true}}},
			}}}})
		sec["runs"] = runs
	}
	in.EvalBench.Data, _ = json.Marshal(eb)
	return in
}

// A later saturation run at another fleet size adds its fleet: each size
// keeps its latest measurement.
func TestALaterSaturationRunAddsItsFleet(t *testing.T) {
	in := withSaturation(t)
	var eb map[string]any
	if err := json.Unmarshal(in.EvalBench.Data, &eb); err != nil {
		t.Fatal(err)
	}
	for _, s := range eb["sections"].([]any) {
		sec := s.(map[string]any)
		if sec["id"] == "capacity" {
			sec["runs"] = append(sec["runs"].([]any), map[string]any{"date": "2026-12-10", "measurement": true, "saturation": []any{map[string]any{
				"candidate": "production", "replicas": 1, "fleets": []any{map[string]any{"systems": 8000, "max": []any{
					map[string]any{"queue": "evaluation", "unit": "evaluations", "per_s": 60, "reached": true}}}}}}})
		}
	}
	in.EvalBench.Data, _ = json.Marshal(eb)
	e := queueRow(t, class(t, build(t, in), 8, 16), "evaluation")
	if len(e.Max) != 3 || e.Max[2].Systems != 8000 {
		t.Fatalf("maxima %+v, want 1,000, 4,000 and 8,000", e.Max)
	}
}

// The bench's maxima, measured flat out, are written per fleet size as the
// check on the model; the timing loop rides on the host.
func TestQueueRowsCarryTheBenchsMaxima(t *testing.T) {
	c := class(t, build(t, withSaturation(t)), 8, 16)
	if c.Host.SpeedLoopNanos != 4.5e6 {
		t.Errorf("speed loop %v, want the bench host's 4.5 ms", c.Host.SpeedLoopNanos)
	}
	e := queueRow(t, c, "evaluation")
	if len(e.Max) != 2 || e.Max[0].Systems != 1000 || e.Max[0].PerSecond.Value != 120 || !e.Max[0].Reached ||
		e.Max[1].Systems != 4000 || e.Max[1].PerSecond.State != capacity.Calibrated || e.Max[1].PerSecond.Run == "" {
		t.Fatalf("evaluation maxima %+v, want 120 at 1,000 and 80 at 4,000, sourced", e.Max)
	}
	if i := queueRow(t, c, "ingest"); len(i.Max) != 1 || i.Max[0].Reached {
		t.Errorf("ingest maxima %+v, want one, not reached", i.Max)
	}
	if s := queueRow(t, c, "server_cpu"); len(s.Max) != 0 {
		t.Errorf("server CPU maxima %+v: the bench does not drive the CPU on its own", s.Max)
	}
}

// Each capacity step of the one-replica run is written with the queue's
// utilization there, read by the model from the table's own units, and
// whether its delay met its deadline; the target is the busiest step that
// met it, under every step that did not.
func TestQueueTargetIsTheBusiestStepThatMetItsDeadline(t *testing.T) {
	c := class(t, build(t, fixture(t)), 8, 16)
	e := queueRow(t, c, "evaluation")
	if len(e.Steps) != 4 {
		t.Fatalf("steps %+v, want the one-replica run's four", e.Steps)
	}
	late := 0.0
	best := 0.0
	for _, s := range e.Steps {
		if s.Utilization <= 0 {
			t.Errorf("step %+v has no utilization", s)
		}
		if !s.Met && (late == 0 || s.Utilization < late) {
			late = s.Utilization
		}
	}
	for _, s := range e.Steps {
		if s.Met && s.Utilization < late && s.Utilization > best {
			best = s.Utilization
		}
	}
	if e.Target.State != capacity.Calibrated || e.Target.Value != round4(best) || e.FallbackTarget != capacity.FallbackPipelineTarget {
		t.Fatalf("target %+v (fallback %v), want the measured %.4f", e.Target, e.FallbackTarget, best)
	}
	for _, q := range []string{"database_pool", "server_cpu"} {
		if r := queueRow(t, c, q); r.Target.State != capacity.Missing || r.Target.Note == "" || r.FallbackTarget != capacity.FallbackTarget {
			t.Errorf("%s target %+v, want missing with the fallback named", q, r.Target)
		}
	}
}

// With no capacity run, no target is measured: each queue reads its
// fallback, named as such, and the table still parses and sizes.
func TestNoCapacityRunLeavesTheFallbackTargets(t *testing.T) {
	in := fixture(t)
	var eb map[string]any
	if err := json.Unmarshal(in.EvalBench.Data, &eb); err != nil {
		t.Fatal(err)
	}
	secs := eb["sections"].([]any)
	eb["sections"] = secs[:len(secs)-1]
	in.EvalBench.Data, _ = json.Marshal(eb)
	f := build(t, in)
	for _, r := range class(t, f, 8, 16).Queues {
		if r.Target.State != capacity.Missing || !strings.Contains(r.Target.Note, "fallback") || r.FallbackTarget == 0 {
			t.Errorf("%s target %+v, want missing with its fallback named", r.Queue, r.Target)
		}
	}
	if c := capacity.SizingFromFile(f); len(c.Queues) != 0 {
		t.Errorf("sizing read targets %+v from a table with none", c.Queues)
	}
}

// With the pipeline measured flat out, a step's utilization is read on the
// same scale the model reads: arrival over the measured maximum there.
func TestStepUtilizationReadsTheMeasuredMaximum(t *testing.T) {
	e := queueRow(t, class(t, build(t, withSaturation(t)), 8, 16), "evaluation")
	for _, s := range e.Steps {
		if s.Systems == 1000 && s.Utilization != round4(30.0/120) {
			t.Fatalf("step at 1,000 systems reads %.4f, want 30 evaluations a second over the measured 120", s.Utilization)
		}
	}
}

// The database's time and the server's CPU per item fall with the fleet:
// each capacity step writes, for both, what it measured over what the unit
// costs price at its fleet, so the model reads back what the step measured.
// A step that fell late names what made it late.
func TestStepsCarryTheResourcesMeasuredAndTheLateCause(t *testing.T) {
	in := fixture(t)
	var eb map[string]any
	if err := json.Unmarshal(in.EvalBench.Data, &eb); err != nil {
		t.Fatal(err)
	}
	for _, s := range eb["sections"].([]any) {
		sec := s.(map[string]any)
		if sec["id"] != "capacity" {
			continue
		}
		for _, r := range sec["runs"].([]any) {
			run := r.(map[string]any)
			if run["date"] != "2026-12-07" {
				continue
			}
			for _, c := range run["capacity"].([]any) {
				cap := c.(map[string]any)
				if cap["candidate"] != "production" {
					continue
				}
				for _, st := range cap["steps"].([]any) {
					step := st.(map[string]any)
					if step["systems"].(float64) == 1000 {
						step["db_ms_per_s"] = map[string]any{"calc_tick": 30.0, "ingest": 10.0}
						step["evaluator_millicores"] = 25.0
					}
					if step["systems"].(float64) == 2000 {
						step["calc_tick_lag"] = map[string]any{"p99_ms": 1500.0}
					}
				}
			}
		}
	}
	in.EvalBench.Data, _ = json.Marshal(eb)
	f := build(t, in)
	c := class(t, f, 8, 16)
	db := queueRow(t, c, "database_pool")
	found := false
	for _, s := range db.Steps {
		if s.Systems == 1000 {
			found = s.CostFactor > 0
		}
	}
	if !found {
		t.Fatalf("database steps %+v, want a cost factor at 1,000 systems", db.Steps)
	}
	costs := capacity.SizingFromFile(f)
	dep := capacity.DefaultDeployment()
	dep.EvaluatorConcurrency = 1
	v, _ := capacity.AtBenchRate(capacity.Volume{SystemsByType: map[string]int{"corporate": 1000}}, costs)
	m := capacity.Model(v, costs, dep, nil)
	if d := m.DatabaseSecondsPerSecond; d < 0.0399 || d > 0.0401 {
		t.Errorf("database time at 1,000 systems %.4f, want the 0.04 the step measured", d)
	}
	if cpu := m.ServerCPUCores; cpu < 0.0249 || cpu > 0.0251 {
		t.Errorf("server CPU at 1,000 systems %.4f, want the 0.025 the step measured", cpu)
	}
	for _, s := range queueRow(t, c, "evaluation").Steps {
		if s.Systems == 2000 && (s.Met || s.Phase != "calc_tick") {
			t.Errorf("step at 2,000 %+v, want late on its calc tick", s)
		}
	}
}

// operation is the class's whole row for one kind.
func operation(t *testing.T, c capacity.ClassCosts, kind string) capacity.OperationRow {
	t.Helper()
	for _, o := range c.Operations {
		if o.Kind == kind && o.WindowClass == "" {
			return o
		}
	}
	t.Fatalf("no operation row %s", kind)
	return capacity.OperationRow{}
}

// A report with no dial run yet still makes the table: each dial's row is
// there, missing, naming the dial run that would fill it.
func TestDialRowsAreMissingWithoutADialRun(t *testing.T) {
	t.Parallel()
	c := class(t, build(t, fixture(t)), 8, 16)
	for _, k := range []string{capacity.EventLineKind, capacity.ValueChangeKind} {
		o := operation(t, c, k)
		if o.Millicores.State != capacity.Missing || o.Millicores.Note == "" || o.WallMs.State != capacity.NotApplicable {
			t.Errorf("%s: %+v, want missing with a reason, its wall time not applicable", k, o)
		}
	}
	if n := operation(t, c, capacity.ValueChangeKind).Millicores.Note; !strings.Contains(n, "-capacity-dial change_every") {
		t.Errorf("the change row's note %q does not name the run that fills it", n)
	}
}

// A dial's steps that held give its row: the slope of the bench process's
// CPU and of the database time against the kind's rate. A step that did not
// hold, a second replica's run and a run on another candidate are left out.
// The model then prices a line at it.
func TestDialRowIsTheSlopeOfItsSteps(t *testing.T) {
	t.Parallel()
	in := fixture(t)
	var eb map[string]any
	if err := json.Unmarshal(in.EvalBench.Data, &eb); err != nil {
		t.Fatal(err)
	}
	step := func(held bool, lines, evalMC, db float64) map[string]any {
		return map[string]any{"held": held, "event_lines_per_s": lines, "evaluator_millicores": evalMC,
			"postgres_millicores": 9999, "db_ms_per_s": map[string]float64{"ingest": db}}
	}
	res := func(candidate string, replicas int, steps ...map[string]any) map[string]any {
		return map[string]any{"candidate": candidate, "replicas": replicas, "dial": "events", "steps": steps}
	}
	// 2 CPU ms and 0.5 database ms per line: 100 lines/s cost 200
	// millicores and 50 database ms a second more than none.
	eb["sections"] = append(eb["sections"].([]any), map[string]any{"id": "capacity", "measurement": true, "runs": []any{
		map[string]any{"date": "2026-12-09", "measurement": true, "capacity": []any{
			res("production", 1, step(true, 0, 300, 20), step(true, 100, 500, 70), step(true, 200, 700, 120), step(false, 400, 5000, 900)),
			res("production", 2, step(true, 0, 1, 1), step(true, 100, 9000, 9000)),
			res("per-mark-serial", 1, step(true, 0, 1, 1), step(true, 100, 9000, 9000)),
		}},
	}})
	b, err := json.Marshal(eb)
	if err != nil {
		t.Fatal(err)
	}
	in.EvalBench.Data = b
	out := build(t, in)
	o := operation(t, class(t, out, 8, 16), capacity.EventLineKind)
	if o.Millicores.State != capacity.Calibrated || math.Abs(o.Millicores.Value-2) > 1e-9 ||
		o.DBMs.State != capacity.Calibrated || math.Abs(o.DBMs.Value-0.5) > 1e-9 || !strings.Contains(o.Millicores.Run, "events") {
		t.Fatalf("event line row %+v, want 2 millicores and 0.5 database ms a line, from the events run", o)
	}
	if operation(t, class(t, out, 8, 16), capacity.ValueChangeKind).Millicores.State != capacity.Missing {
		t.Error("a kind with no dial run took a cost")
	}
	// The sizing reads the line's database time.
	if sc := capacity.SizingFromFile(out); !sc.Database.EventLineMeasured || math.Abs(sc.Database.EventLineDBMs-0.5) > 1e-9 {
		t.Errorf("sizing database %+v, want a line's 0.5 ms read", sc.Database)
	}
}

func TestStandardLoadsMarkTheReferences(t *testing.T) {
	t.Parallel()
	shapes := []capacity.StandardShape{
		{Name: "a", Slots: []capacity.SlotFill{{Slot: "x", Product: capacity.ProductLoad{Keys: []capacity.KeyRate{{Key: "k", SamplesPerS: 1.0 / 30, ChangesPerS: 1.0 / 60}}}, Rules: []capacity.KeyRule{{Key: "k"}}}}},
		{Name: "b"},
	}
	variants := map[string]string{"a": "p/a", "b": "b"}
	b, err := GenerateStandardLoads("s", shapes, variants, []string{"p/a"}, capacity.KindRates{}, nil, nil)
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
	if again, _ := GenerateStandardLoads("s", shapes, variants, []string{"p/a"}, capacity.KindRates{}, nil, nil); string(again) != string(b) {
		t.Error("the same shapes gave other bytes")
	}
	if _, err := GenerateStandardLoads("s", shapes, variants, []string{"missing"}, capacity.KindRates{}, nil, nil); err == nil {
		t.Error("a reference with no shape was taken")
	}
}

// A standard's load carries its evaluations by kind, and its transitions at
// the bench's measured share, marked so (#3391).
func TestStandardLoadsCarryKindsAndTheBenchsTransitionShare(t *testing.T) {
	t.Parallel()
	shapes := []capacity.StandardShape{{Name: "a", Slots: []capacity.SlotFill{{Slot: "x",
		Product: capacity.ProductLoad{Keys: []capacity.KeyRate{{Key: "k", SamplesPerS: 0.1, ChangesPerS: 0.02}}},
		Rules:   []capacity.KeyRule{{Key: "k"}, {Key: "k", Calc: true}}}}}}
	b, err := GenerateStandardLoads("s", shapes, map[string]string{"a": "a"}, nil, capacity.KindRates{ComponentEvent: 0.5}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	f, err := capacity.ParseStandardLoads(b)
	if err != nil {
		t.Fatal(err)
	}
	l := f.Standards[0].Load
	if l.EvaluationsByKind != (capacity.KindRates{ComponentEvent: 0.02, ComponentCalc: 0.02}) {
		t.Errorf("by kind %+v", l.EvaluationsByKind)
	}
	if l.TransitionsByKind != (capacity.KindRates{ComponentEvent: 0.01}) || l.TransitionsFrom != capacity.TransitionsBenchShare {
		t.Errorf("transitions %+v from %q", l.TransitionsByKind, l.TransitionsFrom)
	}
}

// A standard the bench ran takes the transition share measured on its own
// fleet, marked as counted on the bench; a standard it did not run keeps the
// bench's shared share (#3454). How often a rule opens or clears a mark is
// the standard's own: a lecture hall's system rules change a mark on under
// one evaluation in a hundred, the synthetic fleet's on one in two.
func TestStandardLoadsTakeTheirOwnBenchShare(t *testing.T) {
	t.Parallel()
	shape := func(name string) capacity.StandardShape {
		return capacity.StandardShape{Name: name, Slots: []capacity.SlotFill{{Slot: "x",
			Product: capacity.ProductLoad{Keys: []capacity.KeyRate{{Key: "k", SamplesPerS: 0.1, ChangesPerS: 0.02}}},
			Rules:   []capacity.KeyRule{{Key: "k"}}}}}
	}
	own := map[string]capacity.KindRates{"a": {ComponentEvent: 0.1}}
	b, err := GenerateStandardLoads("s", []capacity.StandardShape{shape("a"), shape("b")}, map[string]string{"a": "a", "b": "b"}, nil, capacity.KindRates{ComponentEvent: 0.5}, own, nil)
	if err != nil {
		t.Fatal(err)
	}
	f, err := capacity.ParseStandardLoads(b)
	if err != nil {
		t.Fatal(err)
	}
	a, o := f.Standards[0].Load, f.Standards[1].Load
	if a.TransitionsByKind != (capacity.KindRates{ComponentEvent: 0.002}) || a.TransitionsFrom != capacity.TransitionsBench {
		t.Errorf("a: transitions %+v from %q, want its own share, from the bench", a.TransitionsByKind, a.TransitionsFrom)
	}
	if o.TransitionsByKind != (capacity.KindRates{ComponentEvent: 0.01}) || o.TransitionsFrom != capacity.TransitionsBenchShare {
		t.Errorf("b: transitions %+v from %q, want the shared share", o.TransitionsByKind, o.TransitionsFrom)
	}
}

// The share a standard takes is its newest run's largest step that kept
// up, on time or late: its transitions over its evaluations, each event
// kind apart. How often a rule changes a mark is the rules' and the
// stream's, whether or not the outcomes came in time.
func TestBenchTransitionSharesReadTheStandardsStep(t *testing.T) {
	t.Parallel()
	eb := map[string]any{"sections": []any{map[string]any{"id": "capacity", "measurement": true, "runs": []any{
		map[string]any{"date": "2026-12-11", "measurement": true, "settings": map[string]any{"scenario": "s", "standard": "a"},
			"capacity": []any{map[string]any{"candidate": "production", "replicas": 1, "steps": []any{
				map[string]any{"systems": 500, "held": true, "kept_up": true, "per_system": map[string]any{
					"evaluations_by_kind": map[string]any{"component_event": 0.2, "system_event": 0.5},
					"transitions_by_kind": map[string]any{"component_event": 0.01, "system_event": 0.001}}},
				map[string]any{"systems": 1000, "held": false, "kept_up": true, "per_system": map[string]any{
					"evaluations_by_kind": map[string]any{"component_event": 0.2, "system_event": 0.5},
					"transitions_by_kind": map[string]any{"component_event": 0.02, "system_event": 0.005, "system_calc": 0.03}}},
				map[string]any{"systems": 2000, "held": false, "kept_up": false, "per_system": map[string]any{
					"evaluations_by_kind": map[string]any{"component_event": 0.2, "system_event": 0.5},
					"transitions_by_kind": map[string]any{"component_event": 0.2, "system_event": 0.5}}},
			}}}},
	}}}}
	data, _ := json.Marshal(eb)
	got := benchTransitionShares(NamedBytes{Path: "eval-bench.json", Data: data}, "s")
	w := capacity.KindRates{ComponentEvent: 0.1, SystemEvent: 0.01}
	if g := got["a"]; !near(g.ComponentEvent, w.ComponentEvent) || !near(g.SystemEvent, w.SystemEvent) || g.SystemCalc != 0 {
		t.Errorf("share %+v, want %+v", g, w)
	}
}

// On a run that read the backlogs (#3454), a step's queue kept up by the
// step's verdict, not by its p99 delay: a step whose calc tick's p99 passed
// its second while the pipeline's backlog held and its outcomes came in time
// is under the target, and the note says what the target reads.
func TestQueueTargetFollowsTheBacklogVerdict(t *testing.T) {
	in := fixture(t)
	var eb map[string]any
	if err := json.Unmarshal(in.EvalBench.Data, &eb); err != nil {
		t.Fatal(err)
	}
	step := func(systems int, kept bool, calcP99 float64) map[string]any {
		return map[string]any{"systems": systems, "held": kept, "calc_tick_lag": map[string]any{"p99_ms": calcP99},
			"backlogs": []any{map[string]any{"queue": "evaluation", "grew": !kept}},
			"queues": []any{map[string]any{"queue": "evaluation", "phase": "calc_tick", "delay_ratio": calcP99 / 1000, "met": kept},
				map[string]any{"queue": "ingest", "phase": "ingest", "delay_ratio": 0.01, "met": true}}}
	}
	for _, s := range eb["sections"].([]any) {
		sec := s.(map[string]any)
		if sec["id"] == "capacity" {
			sec["runs"] = append(sec["runs"].([]any), map[string]any{"date": "2026-12-11", "measurement": true,
				"settings": map[string]any{"calc_tick_every_s": 1, "sweep_every_s": 5},
				"capacity": []any{map[string]any{"candidate": "production", "replicas": 1, "steps": []any{
					step(3000, true, 400), step(6000, true, 1300), step(12000, false, 900)}}}})
		}
	}
	in.EvalBench.Data, _ = json.Marshal(eb)
	e := queueRow(t, class(t, build(t, in), 8, 16), "evaluation")
	if len(e.Steps) != 3 || !e.Steps[1].Met || e.Steps[1].DelayRatio != 1.3 || e.Steps[2].Met || e.Steps[2].Phase != "" {
		t.Fatalf("steps %+v, want 6,000 kept up past its tick and 12,000 not", e.Steps)
	}
	if e.Target.State != capacity.Calibrated || e.Target.Value != e.Steps[1].Utilization || !strings.Contains(e.Target.Note, "kept up") {
		t.Fatalf("target %+v, want the 6,000-system step's utilization %v, read by the verdict", e.Target, e.Steps[1].Utilization)
	}
}

// A standard's file entry carries the polls one of its systems runs, by
// transport and cadence, so the sizing prices each driver's collection.
func TestStandardLoadsCarryEachStandardsPolls(t *testing.T) {
	t.Parallel()
	polls := map[string][]capacity.PollLoad{"a": {{Transport: "snmp", EverySeconds: 30, PollsPerS: 1.0 / 30, SamplesPerS: 2.0 / 30}}}
	b, err := GenerateStandardLoads("s", []capacity.StandardShape{{Name: "a"}, {Name: "b"}}, map[string]string{"a": "a", "b": "b"}, nil, capacity.KindRates{}, nil, polls)
	if err != nil {
		t.Fatal(err)
	}
	f, err := capacity.ParseStandardLoads(b)
	if err != nil {
		t.Fatal(err)
	}
	if got := f.Standards[0].Polls; len(got) != 1 || got[0].Transport != "snmp" || got[0].PollsPerS != 0.033333 || got[0].SamplesPerS != 0.066667 {
		t.Errorf("a's polls = %+v, want one snmp poll at 1/30 a second, rounded", got)
	}
	if len(f.Standards[1].Polls) != 0 {
		t.Errorf("b's polls = %+v, want none", f.Standards[1].Polls)
	}
}
