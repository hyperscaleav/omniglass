// Command capacitygen renders the unit-cost table of the capacity model
// (docs/src/generated/unitcosts.json) from the committed measurements: the
// evaluation bench report (eval-bench.json), the driver cost table
// (drivercost.json) and the lab footprint baselines
// (internal/labfootprint/baseline). Nothing in the table is hand-written, and
// any figure the sources lack is written as missing with the reason, never as
// a guess or a zero, so the docs read "not yet calibrated" for it (#3281).
// It also renders each lab standard's estimated load
// (docs/src/generated/standardloads.json) from the lab catalog (#3391), and
// each reference standard's estimate beside the bench's measure and a real
// system's figures (docs/src/generated/standardcompare.json, #3454).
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
	loadsDst      = "docs/src/generated/standardloads.json"
	compareDst    = "docs/src/generated/standardcompare.json"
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
	out, err := Generate(in)
	if err != nil {
		log.Fatalf("capacitygen: %v", err)
	}
	if err := os.WriteFile(dst, out, 0o644); err != nil {
		log.Fatalf("capacitygen: write %s: %v", dst, err)
	}
	f, err := capacity.ParseUnitCosts(out)
	if err != nil {
		log.Fatalf("capacitygen: %v", err)
	}
	log.Printf("wrote the unit-cost table (%d host classes) to %s", len(f.Classes), dst)
	shapes, err := labload.Shapes()
	if err != nil {
		log.Fatalf("capacitygen: %v", err)
	}
	variants, err := labload.Variants()
	if err != nil {
		log.Fatalf("capacitygen: %v", err)
	}
	pollLoads, err := labload.PollLoads()
	if err != nil {
		log.Fatalf("capacitygen: %v", err)
	}
	share := capacity.SizingFromFile(f).Pipeline.TransitionShare
	loads, err := GenerateStandardLoads(labload.Scenario, shapes, variants, labload.References, share, benchTransitionShares(in.EvalBench, labload.Scenario), pollLoads)
	if err != nil {
		log.Fatalf("capacitygen: %v", err)
	}
	if err := os.WriteFile(loadsDst, loads, 0o644); err != nil {
		log.Fatalf("capacitygen: write %s: %v", loadsDst, err)
	}
	log.Printf("wrote %d standards' estimated loads to %s", len(shapes), loadsDst)
	lf, err := capacity.ParseStandardLoads(loads)
	if err != nil {
		log.Fatalf("capacitygen: %v", err)
	}
	real, err := labload.RealSystems()
	if err != nil {
		log.Fatalf("capacitygen: %v", err)
	}
	cmp, err := GenerateStandardCompare(lf, in.EvalBench, real)
	if err != nil {
		log.Fatalf("capacitygen: %v", err)
	}
	if err := os.WriteFile(compareDst, cmp, 0o644); err != nil {
		log.Fatalf("capacitygen: write %s: %v", compareDst, err)
	}
	log.Printf("wrote the bench beside %d real systems to %s", len(real), compareDst)
}

func readNamed(path string) (NamedBytes, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return NamedBytes{}, err
	}
	return NamedBytes{Path: path, Data: b}, nil
}
