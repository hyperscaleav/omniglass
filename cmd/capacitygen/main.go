// Command capacitygen renders the unit-cost table of the capacity model
// (docs/src/generated/unitcosts.json) from the committed measurements: the
// evaluation bench report (eval-bench.json), the driver cost table
// (drivercost.json) and the lab footprint baselines
// (internal/labfootprint/baseline), with the rate bounds read from the lab's
// catalog as the bench drove it (internal/labload). Nothing in the table is
// hand-written, and any figure the sources lack is written as missing with
// the reason, never as a guess or a zero, so the docs read "not yet
// calibrated" for it (#3281). The phase model records the evaluator its runs
// measured, never the tree's: the server compares it with the hash its build
// stamped (#3620), so the table changes only when the bench runs again.
package main

import (
	"log"
	"os"
	"path/filepath"
	"sort"

	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/labload"
)

const (
	evalBenchSrc  = "docs/src/generated/eval-bench.json"
	driverCostSrc = "docs/src/generated/drivercost.json"
	baselineGlob  = "internal/labfootprint/baseline/*.json"
	dst           = "docs/src/generated/unitcosts.json"
)

func main() {
	var in Inputs
	var err error
	if in.EvalBench, err = readNamed(evalBenchSrc); err != nil {
		log.Fatalf("capacitygen: %v", err)
	}
	if in.DriverCost, err = readNamed(driverCostSrc); err != nil {
		log.Fatalf("capacitygen: %v", err)
	}
	paths, err := filepath.Glob(baselineGlob)
	if err != nil {
		log.Fatalf("capacitygen: %v", err)
	}
	sort.Strings(paths)
	for _, p := range paths {
		n, err := readNamed(p)
		if err != nil {
			log.Fatalf("capacitygen: %v", err)
		}
		in.Baselines = append(in.Baselines, n)
	}
	snap, err := labload.CatalogSnapshot(labload.Scenario, labload.BenchDrive)
	if err != nil {
		log.Fatalf("capacitygen: the benched catalog: %v", err)
	}
	in.Catalog = &snap
	out, err := Generate(in)
	if err != nil {
		log.Fatalf("capacitygen: %v", err)
	}
	if err := os.WriteFile(dst, out, 0o644); err != nil {
		log.Fatalf("capacitygen: write %s: %v", dst, err)
	}
	f, _ := capacity.ParseUnitCosts(out)
	log.Printf("wrote the unit-cost table (%d host classes) to %s", len(f.Classes), dst)
}

func readNamed(path string) (NamedBytes, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return NamedBytes{}, err
	}
	return NamedBytes{Path: path, Data: b}, nil
}
