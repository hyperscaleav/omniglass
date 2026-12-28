package main

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/hyperscaleav/omniglass/internal/capacity"
)

// standardsSection is the bench section the per-phase cost model is fitted
// on (#3618, #3619).
const standardsSection = "standards"

// standardsRuns is the part of the standards section the model's source
// record reads; the steps themselves are read by the capacity package.
type standardsRuns struct {
	Sections []benchRunsSection `json:"sections"`
}

type benchRunsSection struct {
	ID   string `json:"id"`
	Runs []struct {
		Date  string              `json:"date"`
		Build capacity.BenchBuild `json:"build"`
	} `json:"runs"`
}

// phaseModel fits the fixed cost form on the bench's standards section and
// records the costs, their source and the held-out verdict. It is nil when
// the bench has no standards section. Runs of more than one evaluator are
// refused: their costs are of different code. So are runs of an evaluator
// that is not current, the hash of the evaluator's source in this tree
// (#3620): a speedup or a slowdown since would ship as stale costs, so the
// campaign is run again on this build instead.
func phaseModel(src NamedBytes, current string) (*capacity.PhaseModel, error) {
	var sr standardsRuns
	if err := json.Unmarshal(src.Data, &sr); err != nil {
		return nil, fmt.Errorf("%s: %w", src.Path, err)
	}
	i := slices.IndexFunc(sr.Sections, func(s benchRunsSection) bool { return s.ID == standardsSection })
	if i < 0 || len(sr.Sections[i].Runs) == 0 {
		return nil, nil
	}
	runs := sr.Sections[i].Runs
	source := capacity.PhaseModelSource{File: src.Path, Section: standardsSection, Runs: len(runs), Standards: []string{}, NeverFittedStandard: capacity.NeverFittedStandard}
	var hashes []string
	for _, r := range runs {
		if !slices.Contains(source.Dates, r.Date) {
			source.Dates = append(source.Dates, r.Date)
		}
		if !slices.Contains(source.Builds, r.Build) {
			source.Builds = append(source.Builds, r.Build)
		}
		if !slices.Contains(hashes, r.Build.EvaluatorHash) {
			hashes = append(hashes, r.Build.EvaluatorHash)
		}
	}
	if len(hashes) > 1 {
		return nil, fmt.Errorf("%s: the %s runs measured %d evaluators (%s); fit one at a time", src.Path, standardsSection, len(hashes), strings.Join(hashes, ", "))
	}
	if current == "" {
		return nil, fmt.Errorf("%s: could not read the evaluator's code in this tree, so the %s runs cannot be checked against it", src.Path, standardsSection)
	}
	if hashes[0] != current {
		var commits []string
		for _, b := range source.Builds {
			if !slices.Contains(commits, b.Commit) {
				commits = append(commits, b.Commit)
			}
		}
		return nil, fmt.Errorf("%s: the %s runs were measured on evaluator %s (build %s), but the evaluator's code has changed since (it is now %s), so their costs are stale. "+
			"Run the standards campaign again on this build (make eval-bench, then make eval-bench-merge) and run make gen again",
			src.Path, standardsSection, hashes[0], strings.Join(commits, ", "), current)
	}
	slices.Sort(source.Dates)
	slices.SortFunc(source.Builds, func(a, b capacity.BenchBuild) int { return strings.Compare(a.Commit, b.Commit) })

	obs, err := capacity.StepObservationsFromBench(src.Data, standardsSection)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", src.Path, err)
	}
	idle := capacity.IdleMsPerPass(obs)
	passes := capacity.PassBounds(obs)
	steps := capacity.FittableSteps(obs)
	var train []capacity.StepObservation
	for _, o := range steps {
		if !slices.Contains(source.Standards, o.Standard) {
			source.Standards = append(source.Standards, o.Standard)
		}
		if o.Standard != capacity.NeverFittedStandard {
			train = append(train, o)
		}
	}
	slices.Sort(source.Standards)
	form := capacity.FixedCostForm()
	costs := capacity.FitCosts(train, form, idle)
	pm := &capacity.PhaseModel{Source: source}
	for _, ph := range capacity.CostPhases {
		p := capacity.PhaseModelPhase{Phase: ph, IdleMsPerPass: idle[ph], PassesPerS: passes[ph], Terms: []capacity.PhaseModelTerm{}}
		for n, term := range form[ph] {
			p.Terms = append(p.Terms, capacity.PhaseModelTerm{Term: term.String(), MsPerUnit: costs[ph][n]})
		}
		pm.Phases = append(pm.Phases, p)
	}
	res := capacity.HeldOutTest(steps, form, idle, capacity.NeverFittedStandard)
	verdict, reason := res.Verdict()
	pm.HeldOut = capacity.PhaseModelHeldOut{
		Verdict: verdict, Reason: reason,
		BandSteps: res.BandSteps, BandPassed: res.BandPassed, BelowSteps: res.BelowSteps, BelowPassed: res.BelowPassed,
		MinBandRatio: res.MinBandRatio, MaxBandRatio: res.MaxBandRatio,
		Gate: capacity.PhaseModelGate{BandLowBusy: capacity.BandLowBusy, BandHighBusy: capacity.BandHighBusy,
			LowRatio: capacity.GateLowRatio, HighRatio: capacity.GateHighRatio, BelowPoints: capacity.GateBelowPoints,
			MinBandStepsPerStandard: capacity.MinBandStepsPerStandard},
	}
	return pm, nil
}
