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
// refused: their costs are of different code. Runs of an evaluator that is
// not current, the hash of the evaluator's code in this tree, are written
// and marked so (#3620): the forecast they price is hidden as stale, and make
// gen and CI keep running. An empty current hash, one that could not be
// read, is never current.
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
	pm := &capacity.PhaseModel{Source: source, CurrentEvaluatorHash: current, MeasuredOnCurrentEvaluator: current != "" && hashes[0] == current}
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

// staleWarning is the one line capacitygen prints when the phase model was
// measured on an evaluator that is not current (#3620), naming both and how
// to measure again; empty when it is current or there is no model.
func staleWarning(pm *capacity.PhaseModel) string {
	if pm == nil || pm.MeasuredOnCurrentEvaluator {
		return ""
	}
	var measured []string
	for _, b := range pm.Source.Builds {
		if !slices.Contains(measured, b.EvaluatorHash) {
			measured = append(measured, b.EvaluatorHash)
		}
	}
	now := pm.CurrentEvaluatorHash
	if now == "" {
		now = "unknown (it could not be read)"
	}
	return fmt.Sprintf("warning: the phase model was measured on evaluator %s, but the evaluator in this tree is %s, so the evaluation forecast is hidden as stale; "+
		"to measure it again, run make eval-bench, then make eval-bench-merge, then make gen", strings.Join(measured, ", "), now)
}
