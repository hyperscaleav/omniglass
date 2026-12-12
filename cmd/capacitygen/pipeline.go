package main

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/hyperscaleav/omniglass/internal/capacity"
)

// The evaluation pipeline's formula reads its costs split three ways (#3391):
// each phase's fixed time a pass, each rule kind's time an evaluation, and
// each event kind's time more a transition. They are fitted from the bench's
// capacity steps: a step's phase time is its passes times the fixed time,
// plus its evaluations and transitions times theirs. A step reports them in
// pipeline_phases; a report with none leaves every figure missing, naming
// that output.

// pipelineNeed is the bench output the fit reads, for a figure it lacks.
const pipelineNeed = "needs the evaluation bench to report each capacity step's pipeline_phases (internal/evalbench): for each phase (event_pass, calc_drain, system_pass, sweep) its passes in the step, their wall_ms together, and its evaluations and transitions by rule kind (an evaluation that opened or cleared a mark is a transition), on the production candidate's one-replica steps over two or more fleet sizes and the change_every dial"

// pipelineDialNeed says why steps that do not vary the share of transitions
// cannot split a transition's time from an evaluation's.
const pipelineDialNeed = "the steps do not tell these figures apart: a fleet curve holds the share of transitions and the mix of kinds still, so the fit needs steps that move them (the change_every dial's) in pipeline_phases"

// pipelineBench is the report as the pipeline's fit reads it.
type pipelineBench struct {
	Sections []struct {
		ID          string `json:"id"`
		Measurement bool   `json:"measurement"`
		Runs        []struct {
			Date        string `json:"date"`
			Measurement bool   `json:"measurement"`
			Settings    struct {
				CalcEvery  float64 `json:"calc_tick_every_s"`
				SweepEvery float64 `json:"sweep_every_s"`
			} `json:"settings"`
			Capacity []struct {
				Candidate string `json:"candidate"`
				Replicas  int    `json:"replicas"`
				Dial      string `json:"dial"`
				Steps     []struct {
					Systems        int          `json:"systems"`
					KeptUp         *bool        `json:"kept_up"`
					PipelinePhases []benchPhase `json:"pipeline_phases"`
				} `json:"steps"`
			} `json:"capacity"`
		} `json:"runs"`
	} `json:"sections"`
}

// benchPhase is one phase of one step: its passes, their wall time
// together, and its evaluations and transitions by rule kind.
type benchPhase struct {
	Phase       string             `json:"phase"`
	Passes      float64            `json:"passes"`
	WallMs      float64            `json:"wall_ms"`
	Evaluations map[string]float64 `json:"evaluations"`
	Transitions map[string]float64 `json:"transitions"`
}

// phasePoint is one step's phase, with the systems it ran over.
type phasePoint struct {
	systems float64
	benchPhase
}

// pipelineRow is the pipeline's row from the bench report: each phase fitted
// over every step of the production candidate's one-replica capacity runs
// that reports its phases (a fleet curve and a dial alike: the fit reads
// time against work, not a fleet's size), and each kind's transition share
// from the cost run's outcomes (outcomes, by kind) over its evaluations
// (sums).
func pipelineRow(src NamedBytes, sums map[string]*cost, outcomes map[string]float64, costRun string) *capacity.PipelineRow {
	var pb pipelineBench
	_ = json.Unmarshal(src.Data, &pb)
	points := map[string][]phasePoint{}
	passes := map[string]capacity.Figure{}
	run, best := "", ""
	for _, s := range pb.Sections {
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
				found := false
				for _, st := range c.Steps {
					// A step that could not keep up measures its overrun,
					// not its work: its passes run long as the backlog
					// grows (#3454).
					if st.KeptUp != nil && !*st.KeptUp {
						continue
					}
					for _, p := range st.PipelinePhases {
						if p.Passes > 0 {
							points[p.Phase] = append(points[p.Phase], phasePoint{systems: float64(st.Systems), benchPhase: p})
							found = true
						}
					}
				}
				if found && r.Date >= best && r.Settings.CalcEvery > 0 && r.Settings.SweepEvery > 0 {
					best, run = r.Date, s.ID+" "+r.Date+" production settings"
					for _, ph := range capacity.PipelinePhases() {
						every := r.Settings.CalcEvery
						if ph.Phase == capacity.PhaseSweep {
							every = r.Settings.SweepEvery
						}
						passes[ph.Phase] = calibrated(1/every, src.Path, run)
						passes[ph.Phase] = withNote(passes[ph.Phase], "one pass each "+trimFloat(every)+" s, the bench's cadence, the server's own")
					}
				}
			}
		}
	}
	runs := fitRuns(pb, src)
	out := &capacity.PipelineRow{Phases: []capacity.PipelinePhaseRow{}, Kinds: []capacity.PipelineKindRow{}}
	kindFigs := map[string][2]capacity.Figure{}
	for _, ph := range capacity.PipelinePhases() {
		row := capacity.PipelinePhaseRow{Phase: ph.Phase, PassesPerSecond: missing(pipelineNeed),
			FixedMsPerPass: missing(pipelineNeed), PerSystemMsPerPass: capacity.Figure{State: capacity.NotApplicable,
				Note: "the phase's time per system is its evaluations', priced on its kinds"}}
		if f, ok := passes[ph.Phase]; ok {
			row.PassesPerSecond = f
		}
		sweep := ph.Phase == capacity.PhaseSweep
		if sweep {
			row.PerSystemMsPerPass = missing(pipelineNeed)
		}
		for _, k := range ph.Kinds {
			kindFigs[k] = [2]capacity.Figure{missing(pipelineNeed), missing(pipelineNeed)}
		}
		pts := points[ph.Phase]
		if len(pts) > 0 {
			fit := fitPhase(pts, ph.Kinds, sweep)
			fig := func(name string, v float64, ok bool, why string) capacity.Figure {
				if !ok {
					return missing(why)
				}
				f := calibrated(v, src.Path, runs)
				if fit.zero[name] {
					f = withNote(f, "held at zero: the least-squares fit put it below, inside the steps' noise, so the phase's other figures carry its time")
				}
				return f
			}
			row.FixedMsPerPass = fig("fixed", fit.fixed, fit.ok, fit.why)
			if sweep {
				row.PerSystemMsPerPass = fig("per_system", fit.perSystem, fit.ok, fit.why)
			}
			for _, k := range ph.Kinds {
				e, eok := fit.eval[k]
				x, xok := fit.trans[k]
				kindFigs[k] = [2]capacity.Figure{fig("eval:"+k, e, fit.ok && eok, fit.whyKind(k)), fig("trans:"+k, x, fit.ok && xok, fit.whyKind(k))}
			}
		}
		out.Phases = append(out.Phases, row)
	}
	for _, k := range capacity.RuleKinds() {
		figs := kindFigs[k]
		row := capacity.PipelineKindRow{Kind: k, EvaluationMs: figs[0], TransitionMs: figs[1]}
		if !eventKind(k) {
			na := capacity.Figure{State: capacity.NotApplicable, Note: "a calc rule opens and clears no mark"}
			row.TransitionMs, row.TransitionShare = na, na
		} else {
			row.TransitionShare = transitionShare(k, sums, outcomes, src.Path, costRun)
		}
		out.Kinds = append(out.Kinds, row)
	}
	return out
}

// fitRuns names the runs the fit read, for a figure's run.
func fitRuns(pb pipelineBench, src NamedBytes) string {
	var names []string
	for _, s := range pb.Sections {
		for _, r := range s.Runs {
			for _, c := range r.Capacity {
				if c.Candidate != productionCandidate || c.Replicas > 1 {
					continue
				}
				for _, st := range c.Steps {
					if len(st.PipelinePhases) > 0 {
						n := s.ID + " " + r.Date + " production"
						if c.Dial != "" {
							n += " " + c.Dial
						}
						names = append(names, n)
						break
					}
				}
			}
		}
	}
	return "the steps' pipeline_phases, fitted: " + strings.Join(names, "; ")
}

func eventKind(k string) bool {
	return k == capacity.KindComponentEvent || k == capacity.KindSystemEvent
}

// transitionShare is an event kind's outcomes in the cost run (each a fire
// or a clear the bench timed) over its evaluations there.
func transitionShare(kind string, sums map[string]*cost, outcomes map[string]float64, source, run string) capacity.Figure {
	x := sums[kind]
	if run == "" || x == nil || x.evals <= 0 {
		return missing("the cost run evaluated no " + kind + " rule")
	}
	n, ok := outcomes[kind]
	if !ok {
		return missing("the cost run reports no outcome_latency for " + kind + ": its fires and clears are the transitions")
	}
	f := calibrated(n/x.evals, source, run)
	f.Note = "the fires and clears the bench timed (outcome_latency n) over the kind's evaluations"
	return f
}

// kindRateRows split the evaluation rate (all, from rateRows) by kind as the
// cost run's evaluations were split (sums), and give each event kind's
// transitions a second per system, its outcomes' share of the evaluations
// times the rate.
func kindRateRows(all capacity.Figure, sums map[string]*cost, outcomes map[string]float64, source, run string) []capacity.RateRow {
	total := 0.0
	for _, k := range capacity.RuleKinds() {
		if x := sums[k]; x != nil {
			total += x.evals
		}
	}
	var out []capacity.RateRow
	for _, k := range capacity.RuleKinds() {
		ev := missing("needs the evaluation rate and a cost run that evaluated rules: " + all.Note)
		tr := missing(ev.Note)
		if all.State == capacity.Calibrated && total > 0 {
			n := 0.0
			if x := sums[k]; x != nil {
				n = x.evals
			}
			ev = calibrated(all.Value*n/total, source, all.Run+", split as the cost run's evaluations ("+run+")")
			switch o, ok := outcomes[k]; {
			case !eventKind(k):
				tr = capacity.Figure{State: capacity.NotApplicable, Note: "a calc rule opens and clears no mark"}
			case n == 0:
				tr = missing("the cost run evaluated no " + k + " rule")
			case !ok:
				tr = missing("the cost run reports no outcome_latency for " + k)
			default:
				tr = calibrated(all.Value*o/total, source, all.Run+", the cost run's fires and clears of the kind over its evaluations ("+run+")")
			}
		}
		out = append(out, capacity.RateRow{Kind: capacity.RateEvaluationKind(k), PerSystemPerSecond: ev})
		if eventKind(k) {
			out = append(out, capacity.RateRow{Kind: capacity.RateTransitionKind(k), PerSystemPerSecond: tr})
		}
	}
	return out
}

// phaseFit is one phase's fit: its fixed time a pass, its time a pass per
// system (the sweep's), and each kind's time an evaluation and more a
// transition. ok is false when the steps cannot say (why); a kind absent
// from eval had no evaluation in any step (absent from trans, no
// transition). zero names each figure the fit held at zero because the
// least-squares answer put it below.
type phaseFit struct {
	fixed, perSystem float64
	eval, trans      map[string]float64
	ok               bool
	why              string
	absent           map[string]bool
	zero             map[string]bool
}

func (f phaseFit) whyKind(k string) string {
	if f.absent[k] {
		return "no step of the bench ran a " + k + " evaluation"
	}
	return f.why
}

// fitPhase fits wall_ms = fixed x passes [+ perSystem x passes x systems] +
// the sum over kinds of eval x evaluations + trans x transitions, by least
// squares over the points. A column every point holds at zero is left out.
// No time is below zero: a figure the fit puts there is held at zero and
// the rest fitted again without it, the most negative first, until none is
// (non-negative least squares by dropping columns).
func fitPhase(pts []phasePoint, kinds []string, sweep bool) phaseFit {
	type col struct {
		name string
		at   func(p phasePoint) float64
	}
	cols := []col{{"fixed", func(p phasePoint) float64 { return p.Passes }}}
	if sweep {
		cols = append(cols, col{"per_system", func(p phasePoint) float64 { return p.Passes * p.systems }})
	}
	out := phaseFit{eval: map[string]float64{}, trans: map[string]float64{}, absent: map[string]bool{}, zero: map[string]bool{}}
	any := func(f func(p phasePoint) float64) bool {
		for _, p := range pts {
			if f(p) != 0 {
				return true
			}
		}
		return false
	}
	for _, k := range kinds {
		e := func(p phasePoint) float64 { return p.Evaluations[k] }
		x := func(p phasePoint) float64 { return p.Transitions[k] }
		if !any(e) {
			out.absent[k] = true
			continue
		}
		cols = append(cols, col{"eval:" + k, e})
		if eventKind(k) && any(x) {
			cols = append(cols, col{"trans:" + k, x})
		}
	}
	if len(pts) <= len(cols) {
		out.why = fmt.Sprintf("%d steps report the phase, and the fit of its %d figures needs more", len(pts), len(cols))
		return out
	}
	y := make([]float64, len(pts))
	for i, p := range pts {
		y[i] = p.WallMs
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
			out.why = pipelineDialNeed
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
			out.why = "the fit gives the " + active[worst].name + " figure below zero: the steps' noise is larger than the work, and more or longer steps are needed"
			return out
		}
		out.zero[active[worst].name] = true
		active = slices.Delete(slices.Clone(active), worst, worst+1)
	}
	at := map[string]float64{}
	for j, c := range active {
		at[c.name] = beta[j]
	}
	for _, c := range cols {
		v := math.Max(0, at[c.name])
		switch {
		case c.name == "fixed":
			out.fixed = v
		case c.name == "per_system":
			out.perSystem = v
		case strings.HasPrefix(c.name, "eval:"):
			out.eval[strings.TrimPrefix(c.name, "eval:")] = v
		case strings.HasPrefix(c.name, "trans:"):
			out.trans[strings.TrimPrefix(c.name, "trans:")] = v
		}
	}
	// An event kind that ran no transition in any step has none to price:
	// its time more a transition is not measured.
	for _, k := range kinds {
		if _, e := out.eval[k]; e && eventKind(k) {
			if _, t := out.trans[k]; !t {
				out.why = "no step of the bench opened or cleared a " + k + " mark"
			}
		}
	}
	out.ok = true
	return out
}

// minPivot is the smallest pivot leastSquares takes. With columns scaled to
// one, a pivot is about one less the square of how closely a column follows
// the others, and an error in the steps grows by one over it: below 1e-4
// (columns that follow each other past 99.995%) the figures could be large
// and cancel out, so the fit is refused.
const minPivot = 1e-4

// leastSquares solves min |x b - y| by the normal equations, the columns
// scaled to one first; ok is false when two columns do not move apart (the
// steps cannot tell them apart).
func leastSquares(x [][]float64, y []float64) ([]float64, bool) {
	n := len(x[0])
	scale := make([]float64, n)
	for j := range n {
		for i := range x {
			scale[j] += x[i][j] * x[i][j]
		}
		scale[j] = math.Sqrt(scale[j])
		if scale[j] == 0 {
			return nil, false
		}
	}
	a := make([][]float64, n)
	for j := range n {
		a[j] = make([]float64, n+1)
		for k := range n {
			for i := range x {
				a[j][k] += x[i][j] / scale[j] * x[i][k] / scale[k]
			}
		}
		for i := range x {
			a[j][n] += x[i][j] / scale[j] * y[i]
		}
	}
	for c := range n {
		p := c
		for r := c + 1; r < n; r++ {
			if math.Abs(a[r][c]) > math.Abs(a[p][c]) {
				p = r
			}
		}
		if math.Abs(a[p][c]) < minPivot {
			return nil, false
		}
		a[c], a[p] = a[p], a[c]
		for r := range n {
			if r == c {
				continue
			}
			m := a[r][c] / a[c][c]
			for k := c; k <= n; k++ {
				a[r][k] -= m * a[c][k]
			}
		}
	}
	out := make([]float64, n)
	for j := range n {
		out[j] = a[j][n] / a[j][j] / scale[j]
	}
	return out, true
}

func withNote(f capacity.Figure, note string) capacity.Figure {
	f.Note = note
	return f
}

func trimFloat(v float64) string {
	return strings.TrimSuffix(strings.TrimRight(fmt.Sprintf("%.3f", v), "0"), ".")
}
