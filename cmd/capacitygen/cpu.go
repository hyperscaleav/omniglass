package main

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/hyperscaleav/omniglass/internal/capacity"
)

// The evaluator's CPU is priced by the samples that land and by the
// transitions it makes, per rule kind (#3454). It is fitted from the same
// capacity steps as the pipeline's time: a step's CPU (evaluator_millicores)
// is its samples a second times the CPU of a sample, plus each kind's
// evaluations a second times the CPU of one, plus each event kind's
// transitions a second times the CPU more of one. An evaluation that changes
// nothing costs almost no CPU, and the fit says so by holding its figure at
// zero.

// cpuNeed is the bench output the fit reads, for a figure it lacks.
const cpuNeed = "needs the evaluation bench to report each capacity step's evaluator_millicores, samples_per_s, wall_seconds and pipeline_phases (internal/evalbench) on the production candidate's one-replica steps that kept up, over fleets whose mix of evaluations and transitions differs"

// cpuBench is the report as the CPU fit reads it.
type cpuBench struct {
	Sections []struct {
		ID          string `json:"id"`
		Measurement bool   `json:"measurement"`
		Runs        []struct {
			Date        string `json:"date"`
			Measurement bool   `json:"measurement"`
			Settings    struct {
				Standard string `json:"standard"`
				Scenario string `json:"scenario"`
			} `json:"settings"`
			Capacity []struct {
				Candidate string `json:"candidate"`
				Replicas  int    `json:"replicas"`
				Steps     []struct {
					Systems             int          `json:"systems"`
					KeptUp              *bool        `json:"kept_up"`
					WallSeconds         float64      `json:"wall_seconds"`
					SamplesPerS         float64      `json:"samples_per_s"`
					EvaluatorMillicores float64      `json:"evaluator_millicores"`
					PipelinePhases      []benchPhase `json:"pipeline_phases"`
				} `json:"steps"`
			} `json:"capacity"`
		} `json:"runs"`
	} `json:"sections"`
}

// cpuPoint is one step: the CPU it took, and the rates a second it ran at.
type cpuPoint struct {
	millicores  float64
	samples     float64
	evaluations map[string]float64
	transitions map[string]float64
}

// evaluatorCPURow is the CPU row from the bench report: the fit over every
// step of the production candidate's one-replica capacity runs that kept up
// and reported its phases, whatever the fleet (a fleet of one standard, the
// synthetic corporate fleet, a dial): the fit reads CPU against work, not a
// fleet's name.
func evaluatorCPURow(src NamedBytes) *capacity.EvaluatorCPURow {
	var b cpuBench
	_ = json.Unmarshal(src.Data, &b)
	var pts []cpuPoint
	var runs []string
	for _, s := range b.Sections {
		if !s.Measurement {
			continue
		}
		for _, r := range s.Runs {
			if !r.Measurement {
				continue
			}
			for _, c := range r.Capacity {
				if c.Candidate != productionCandidate || c.Replicas > 1 {
					continue
				}
				used := false
				for _, st := range c.Steps {
					// A step that could not keep up measures its overrun,
					// not its work (#3454).
					if (st.KeptUp != nil && !*st.KeptUp) || st.WallSeconds <= 0 || len(st.PipelinePhases) == 0 {
						continue
					}
					p := cpuPoint{millicores: st.EvaluatorMillicores, samples: st.SamplesPerS,
						evaluations: map[string]float64{}, transitions: map[string]float64{}}
					for _, ph := range st.PipelinePhases {
						for k, v := range ph.Evaluations {
							p.evaluations[k] += v / st.WallSeconds
						}
						for k, v := range ph.Transitions {
							p.transitions[k] += v / st.WallSeconds
						}
					}
					pts = append(pts, p)
					used = true
				}
				if used {
					name := s.ID + " " + r.Date + " production"
					if r.Settings.Standard != "" {
						name += " " + r.Settings.Standard
					} else if r.Settings.Scenario != "" {
						name += " " + r.Settings.Scenario
					}
					runs = append(runs, name)
				}
			}
		}
	}
	run := "the steps' evaluator_millicores against their samples, evaluations and transitions a second, fitted: " + strings.Join(runs, "; ")
	out := &capacity.EvaluatorCPURow{PerSampleMs: missing(cpuNeed), Kinds: []capacity.EvaluatorCPUKindRow{}}
	fit := fitCPU(pts)
	fig := func(name string, ok bool, v float64, why string) capacity.Figure {
		if !ok {
			return missing(why)
		}
		f := calibrated(v, src.Path, run)
		if fit.zero[name] {
			f = withNote(f, "held at zero: the least-squares fit put it below, inside the steps' noise, so the other figures carry the CPU")
		}
		return f
	}
	if len(pts) == 0 {
		fit.why, fit.absent = cpuNeed, map[string]bool{}
	}
	out.PerSampleMs = fig("samples", fit.ok, fit.at["samples"], fit.why)
	for _, k := range capacity.RuleKinds() {
		row := capacity.EvaluatorCPUKindRow{Kind: k}
		_, haveEval := fit.at["eval:"+k]
		row.EvaluationMs = fig("eval:"+k, fit.ok && haveEval, fit.at["eval:"+k], fit.whyKind(k))
		if !eventKind(k) {
			row.TransitionMs = capacity.Figure{State: capacity.NotApplicable, Note: "a calc rule opens and clears no mark"}
		} else {
			_, haveTrans := fit.at["trans:"+k]
			why := fit.whyKind(k)
			if fit.ok && haveEval && !haveTrans {
				why = "no step of the bench opened or cleared a " + k + " mark"
			}
			row.TransitionMs = fig("trans:"+k, fit.ok && haveTrans, fit.at["trans:"+k], why)
		}
		out.Kinds = append(out.Kinds, row)
	}
	return out
}

// cpuFit is the fit: each figure by name ("samples", "eval:<kind>",
// "trans:<kind>"), in millicores for each item a second. ok is false when
// the steps cannot say (why). zero names each figure held at zero.
type cpuFit struct {
	at     map[string]float64
	zero   map[string]bool
	absent map[string]bool
	ok     bool
	why    string
}

func (f cpuFit) whyKind(k string) string {
	if f.absent[k] {
		return "no step of the bench ran a " + k + " evaluation"
	}
	return f.why
}

// fitCPU fits millicores = per_sample x samples + the sum over kinds of
// per_evaluation x evaluations + per_transition x transitions, by least
// squares over the points. A column every point holds at zero is left out.
// No CPU is below zero: a figure the fit puts there is held at zero and the
// rest fitted again without it, the most negative first, until none is.
func fitCPU(pts []cpuPoint) cpuFit {
	out := cpuFit{at: map[string]float64{}, zero: map[string]bool{}, absent: map[string]bool{}}
	type col struct {
		name string
		at   func(p cpuPoint) float64
	}
	any := func(f func(p cpuPoint) float64) bool {
		for _, p := range pts {
			if f(p) != 0 {
				return true
			}
		}
		return false
	}
	var cols []col
	if s := func(p cpuPoint) float64 { return p.samples }; any(s) {
		cols = append(cols, col{"samples", s})
	}
	for _, k := range capacity.RuleKinds() {
		e := func(p cpuPoint) float64 { return p.evaluations[k] }
		x := func(p cpuPoint) float64 { return p.transitions[k] }
		if !any(e) {
			out.absent[k] = true
			continue
		}
		cols = append(cols, col{"eval:" + k, e})
		if eventKind(k) && any(x) {
			cols = append(cols, col{"trans:" + k, x})
		}
	}
	if len(cols) == 0 || len(pts) <= len(cols) {
		out.why = fmt.Sprintf("%d steps kept up and report their phases, and the fit of its %d figures needs more: %s", len(pts), len(cols), cpuNeed)
		return out
	}
	y := make([]float64, len(pts))
	for i, p := range pts {
		y[i] = p.millicores
	}
	active := cols
	var beta []float64
	for {
		x := make([][]float64, len(pts))
		for i, p := range pts {
			x[i] = make([]float64, len(active))
			for j, c := range active {
				x[i][j] = c.at(p)
			}
		}
		b, ok := leastSquares(x, y)
		if !ok {
			out.why = "the steps do not tell these figures apart: their evaluations and transitions move together, so the fit needs steps from fleets that mix them differently"
			return out
		}
		worst := -1
		for j := range b {
			if b[j] < -1e-9 && (worst < 0 || b[j] < b[worst]) {
				worst = j
			}
		}
		if worst < 0 {
			beta = b
			break
		}
		if len(active) == 1 {
			out.why = "the fit gives the " + active[worst].name + " figure below zero: the steps' noise is larger than the work"
			return out
		}
		out.zero[active[worst].name] = true
		active = slices.Delete(slices.Clone(active), worst, worst+1)
	}
	for _, c := range cols {
		out.at[c.name] = 0
	}
	for j, c := range active {
		out.at[c.name] = math.Max(0, beta[j])
	}
	out.ok = true
	return out
}
