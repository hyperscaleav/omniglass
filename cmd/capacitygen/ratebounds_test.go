package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/labload"
)

// The phase model carries the benched catalog's rate bounds: read from the
// lab's catalog as the bench drove it, over the standards the bench ran, and
// read back from the table as written. The keys inside them are checked in
// labload.
func TestThePhaseModelCarriesTheRateBounds(t *testing.T) {
	t.Parallel()
	read := func(p string) NamedBytes {
		b, err := os.ReadFile(filepath.Join("..", "..", p))
		if err != nil {
			t.Fatal(err)
		}
		return NamedBytes{Path: p, Data: b}
	}
	snap, err := labload.CatalogSnapshot(labload.Scenario, labload.BenchDrive)
	if err != nil {
		t.Fatal(err)
	}
	eb := read(evalBenchSrc)
	// The rate bounds, not the build check (#3620), are under test: check
	// the runs against the evaluator they measured.
	f := build(t, Inputs{EvalBench: eb, DriverCost: read(driverCostSrc), Catalog: &snap, EvaluatorHash: measuredEvaluator(t, eb)})
	var pm *capacity.PhaseModel
	for _, c := range f.Classes {
		if c.PhaseModel != nil {
			pm = c.PhaseModel
		}
	}
	if pm == nil {
		t.Fatal("no phase model")
	}
	want := capacity.RateBoundsOf(snap, pm.Source.Standards)
	if len(want) < 2 || !reflect.DeepEqual(pm.RateBounds, want) {
		t.Fatalf("rate bounds %+v, want %+v", pm.RateBounds, want)
	}
	for _, rb := range pm.RateBounds {
		if rb.High.SamplesPerS <= 0 || (rb.Faulted && (rb.Low.FaultsPerS <= 0 || rb.Low.FaultS <= 0)) || (!rb.Faulted && rb.High.FaultsPerS != 0) {
			t.Errorf("bound %+v", rb)
		}
	}
}

// With no catalog read, the phase model writes no rate bounds.
func TestNoCatalogWritesNoRateBounds(t *testing.T) {
	t.Parallel()
	f := build(t, withStandards(t, standardsFixture(t, nil)))
	for _, c := range f.Classes {
		if c.PhaseModel != nil && c.PhaseModel.RateBounds != nil {
			t.Fatalf("rate bounds %+v", c.PhaseModel.RateBounds)
		}
	}
}

// measuredEvaluator is the evaluator hash the bench file's standards runs
// measured.
func measuredEvaluator(t *testing.T, eb NamedBytes) string {
	t.Helper()
	var sr standardsRuns
	if err := json.Unmarshal(eb.Data, &sr); err != nil {
		t.Fatal(err)
	}
	for _, s := range sr.Sections {
		if s.ID == standardsSection && len(s.Runs) > 0 {
			return s.Runs[0].Build.EvaluatorHash
		}
	}
	t.Fatal("no standards runs")
	return ""
}
