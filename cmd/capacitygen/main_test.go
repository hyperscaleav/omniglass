package main

import (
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
	// the bench has no CPU figure, and no evaluation row for system_event
	// (its claim overhead row has zero evaluations) or for action rules.
	for _, kind := range []string{"system_event", "component_calc", "action_rule"} {
		o, ok := op(c, kind)
		if !ok {
			t.Fatalf("no %s row: a kind the bench lacks must still be listed", kind)
		}
		if o.Statements.State != capacity.Missing || o.Statements.Value != 0 || o.Statements.Note == "" {
			t.Errorf("%s statements = %+v", kind, o.Statements)
		}
	}
	o, _ := op(c, "system_calc")
	if o.Millicores.State != capacity.Missing {
		t.Errorf("the bench has no CPU figure; millicores = %+v", o.Millicores)
	}
	if got := c.UnitCosts().Operations[0]; got.State != capacity.Missing {
		t.Errorf("a row with a missing figure must read Missing, got %+v", got)
	}
}

func TestEntitiesAndRetention(t *testing.T) {
	f := build(t, fixture(t))
	c := class(t, f, 8, 16)
	ent := map[string]capacity.Figure{}
	for _, e := range c.Entities {
		ent[e.Entity] = e.RAMBytes
	}
	if ent["evaluation_key_map_entry"].Value != 195 || ent["evaluation_key_map_entry"].State != capacity.Calibrated {
		t.Errorf("evaluation key entry = %+v", ent["evaluation_key_map_entry"])
	}
	for _, n := range []string{"binding", "fingerprint"} {
		if ent[n].State != capacity.Missing {
			t.Errorf("%s = %+v", n, ent[n])
		}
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
