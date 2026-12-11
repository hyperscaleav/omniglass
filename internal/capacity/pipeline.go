package capacity

import (
	"math"
	"slices"
)

// The evaluation pipeline's formula (#3391). Each second the pipeline's
// worker runs its passes: the event pass (component event rules), the calc
// drain (calc rules) and the system pass (system event rules). The sweep is
// not among them: the server runs it on its own loop beside the tick
// (internal/bus), so it is a queue of its own, not the worker's time
// (#3454). Each pass costs a fixed time however many systems there are
// (reading its set, its statements' round trips), plus a time for each
// evaluation it runs and more for each one that opens or clears a mark (a
// transition). So one worker's busy time a second is a fixed part F and a
// part that grows with the systems, c a system:
//
//	systems = (W x 1000 ms x u - F) / c
//
// with W the pipeline's workers and u the share of each worker's second it
// is sized to (its target). The systems' work divides between the workers;
// the fixed cost of a pass does only where the pass divides its work (the
// calc drain). The event pass and the system pass each read their whole
// set on every worker, so every worker pays their fixed cost, and F counts
// it once per worker.

// The pipeline's phases, by the names the bench reports them under.
const (
	PhaseEventPass  = "event_pass"
	PhaseCalcDrain  = "calc_drain"
	PhaseSystemPass = "system_pass"
	PhaseSweep      = "sweep"
)

// PipelinePhase is one part of the pipeline's work: the rule kinds it
// evaluates, whether its fixed cost divides between the workers, and
// whether it runs on a loop of its own beside the worker (OwnLoop: the
// bench times it, and the formula leaves it out).
type PipelinePhase struct {
	Phase       string
	Kinds       []string
	FixedSplits bool
	OwnLoop     bool
}

// PipelinePhases are the pipeline's phases, in the order a tick runs them,
// and the sweep, which the bench times beside them on its own loop. Only
// the calc drain divides its fixed cost between workers: its claims are
// shared out. The event pass and the system pass read their whole set on
// each worker (internal/storage/pipeline.go), so each worker pays theirs in
// full.
func PipelinePhases() []PipelinePhase {
	return []PipelinePhase{
		{Phase: PhaseEventPass, Kinds: []string{KindComponentEvent}},
		{Phase: PhaseCalcDrain, Kinds: []string{KindComponentCalc, KindSystemCalc}, FixedSplits: true},
		{Phase: PhaseSystemPass, Kinds: []string{KindSystemEvent}},
		{Phase: PhaseSweep, OwnLoop: true},
	}
}

// PhaseCost is a phase's measured cost: how many passes it runs a second,
// the time one pass takes whatever the fleet, and (for the sweep, whose time
// is its walk over the systems, not evaluations) the time a pass takes for
// each system. Measured is false while the bench has not measured the
// passes and the fixed time.
type PhaseCost struct {
	Phase              string
	PassesPerSecond    float64
	FixedMsPerPass     float64
	PerSystemMsPerPass float64
	Measured           bool
}

// KindCost is one rule kind's measured cost: the time one evaluation takes
// that changes nothing, and the time more one takes that opens or clears a
// mark (an event kind's). Measured is false while either is not measured.
type KindCost struct {
	Kind         string
	EvaluationMs float64
	TransitionMs float64
	Measured     bool
}

// PipelineCosts is the pipeline's costs the formula reads, from the bench:
// each phase's and each kind's. TransitionShare is each event kind's
// transitions per evaluation on the bench's fleet, what a load that does not
// know its own transitions is read at.
type PipelineCosts struct {
	Phases          []PhaseCost
	Kinds           []KindCost
	TransitionShare KindRates
}

func (p PipelineCosts) phase(name string) (PhaseCost, bool) {
	for _, c := range p.Phases {
		if c.Phase == name && c.Measured {
			return c, true
		}
	}
	return PhaseCost{}, false
}

func (p PipelineCosts) kind(name string) (KindCost, bool) {
	for _, c := range p.Kinds {
		if c.Kind == name && c.Measured {
			return c, true
		}
	}
	return KindCost{}, false
}

// PipelinePhaseTerm is one phase's part of the formula, in worker
// milliseconds a second: its fixed cost and its cost per system.
type PipelinePhaseTerm struct {
	Phase       string  `json:"phase"`
	FixedMs     float64 `json:"fixed_ms"`
	PerSystemMs float64 `json:"per_system_ms"`
	FixedSplits bool    `json:"fixed_splits"`
}

// PipelineFormula is the formula's parts for one fleet. All times are worker
// milliseconds a second, on this host.
type PipelineFormula struct {
	// Workers is W, the pipeline's workers.
	Workers int
	// Target is u, the share of each worker's second it is sized to.
	Target         float64
	TargetMeasured bool
	// CostPerSystemMs is c: a system's evaluations and transitions, and its
	// share of the sweep's walk, a second.
	CostPerSystemMs float64
	// FixedNotSplitMs is the fixed cost every worker pays (the phases in
	// NotSplit); FixedSplitMs the fixed cost the workers divide (the calc
	// drain's, and the platform's own rules, which run whatever the fleet).
	FixedNotSplitMs float64
	FixedSplitMs    float64
	// FixedMs is F at Workers: FixedNotSplitMs once per worker, plus
	// FixedSplitMs.
	FixedMs  float64
	NotSplit []string
	Phases   []PipelinePhaseTerm
	// Systems is the systems the pipeline holds at the target: the
	// formula's answer, 0 when it is not Complete or no system fits.
	Systems int
	// Utilization is each worker's busy share at the fleet asked.
	Utilization float64
	// TransitionsFrom says where the transitions came from: the load's own
	// (TransitionsBench, counted on the bench's fleet) or the bench's
	// measured share of the evaluations (TransitionsBenchShare).
	TransitionsFrom string
	// Complete is true when every part is measured; Missing names each part
	// that is not ("pipeline:<phase or kind>:<figure>").
	Complete bool
	Missing  []string
}

// PipelineUtilization is each of workers' busy share at systems: the fixed
// cost every worker pays, plus its share of the fixed cost that divides and
// of the systems' cost, over the 1000 ms of a second.
func PipelineUtilization(systems, costPerSystemMs, fixedNotSplitMs, fixedSplitMs float64, workers int) float64 {
	if workers <= 0 {
		return 0
	}
	return (fixedNotSplitMs + (fixedSplitMs+costPerSystemMs*systems)/float64(workers)) / 1000
}

// PipelineSystems is the systems at which workers reach target u:
// (W x 1000 ms x u - F) / c, F being the fixed cost that does not divide
// once per worker plus the one that does. 0 when nothing fits (no cost per
// system, no worker, or the fixed cost alone past the target).
func PipelineSystems(costPerSystemMs, fixedNotSplitMs, fixedSplitMs float64, workers int, u float64) float64 {
	if !positive(costPerSystemMs) || workers <= 0 {
		return 0
	}
	w := float64(workers)
	return math.Max(0, (w*1000*u-(w*fixedNotSplitMs+fixedSplitMs))/costPerSystemMs)
}

// BuildPipelineFormula is the formula's parts for systems at rates, from the
// bench's pipeline costs, on workers sized to target. scale reads the
// bench's times on this host (a calibration or the per-core speed). Pure.
func BuildPipelineFormula(pc PipelineCosts, rates EvaluationRates, systems, workers int, target float64, targetMeasured bool, scale float64) PipelineFormula {
	f := PipelineFormula{Workers: workers, Target: target, TargetMeasured: targetMeasured}
	missing := func(what string) {
		if !slices.Contains(f.Missing, what) {
			f.Missing = append(f.Missing, what)
		}
	}
	if !positive(scale) {
		scale = 1
	}
	if workers <= 0 {
		missing("pipeline:workers")
	}
	byKind := rates.ByKind
	if !byKindKnown(byKind, nonNegative(rates.PerSystem)) {
		missing("pipeline:evaluations_by_kind")
		byKind = KindRates{}
	}
	trans := rates.TransitionsByKind
	f.TransitionsFrom = rates.TransitionsFrom
	if f.TransitionsFrom == "" {
		share := pc.TransitionShare
		if (byKind.ComponentEvent > 0 && !positive(share.ComponentEvent)) || (byKind.SystemEvent > 0 && !positive(share.SystemEvent)) {
			missing("pipeline:transitions")
		}
		trans = byKind.Times(KindRates{ComponentEvent: share.ComponentEvent, SystemEvent: share.SystemEvent})
		f.TransitionsFrom = TransitionsBenchShare
	}

	evalMs := 0.0 // the evaluations' cost a second per system, the sweep's walk left out
	for _, ph := range PipelinePhases() {
		if ph.OwnLoop {
			continue
		}
		term := PipelinePhaseTerm{Phase: ph.Phase, FixedSplits: ph.FixedSplits}
		if c, ok := pc.phase(ph.Phase); ok {
			term.FixedMs = c.FixedMsPerPass * c.PassesPerSecond * scale
			term.PerSystemMs = c.PerSystemMsPerPass * c.PassesPerSecond * scale
		} else {
			missing("pipeline:" + ph.Phase + ":fixed_ms_per_pass")
		}
		for _, k := range ph.Kinds {
			n := byKind.Of(k)
			if n <= 0 {
				continue
			}
			c, ok := pc.kind(k)
			if !ok {
				missing("pipeline:" + k + ":evaluation_ms")
				continue
			}
			ms := (n*c.EvaluationMs + trans.Of(k)*c.TransitionMs) * scale
			term.PerSystemMs += ms
			evalMs += ms
		}
		f.Phases = append(f.Phases, term)
		f.CostPerSystemMs += term.PerSystemMs
		if ph.FixedSplits {
			f.FixedSplitMs += term.FixedMs
		} else {
			f.FixedNotSplitMs += term.FixedMs
			f.NotSplit = append(f.NotSplit, ph.Phase)
		}
	}
	// The platform's own rules run whatever the fleet: a fixed load, at
	// the mean cost of one of the fleet's evaluations, shared out.
	if own := nonNegative(rates.PlatformPerSecond); own > 0 && positive(rates.PerSystem) {
		f.FixedSplitMs += own * evalMs / rates.PerSystem
	}
	f.FixedMs = float64(max(workers, 0))*f.FixedNotSplitMs + f.FixedSplitMs
	slices.Sort(f.Missing)
	f.Complete = len(f.Missing) == 0
	if f.Complete {
		f.Utilization = PipelineUtilization(float64(max(systems, 0)), f.CostPerSystemMs, f.FixedNotSplitMs, f.FixedSplitMs, workers)
		f.Systems = int(PipelineSystems(f.CostPerSystemMs, f.FixedNotSplitMs, f.FixedSplitMs, workers, target))
	}
	return f
}

// utilizationAt is the formula's busy share at n systems.
func (f PipelineFormula) utilizationAt(n float64) float64 {
	return PipelineUtilization(n, f.CostPerSystemMs, f.FixedNotSplitMs, f.FixedSplitMs, f.Workers)
}
