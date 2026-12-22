package capacity

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
)

// The evaluation tick's phases the per-phase cost model prices (#3619). The
// sweep keeps its own flat figure and is not fitted here.
const (
	PhaseEventPass  = "event_pass"
	PhaseCalcDrain  = "calc_drain"
	PhaseSystemPass = "system_pass"
)

// CostPhases lists the fitted phases in the order the tick runs them.
var CostPhases = []string{PhaseEventPass, PhaseCalcDrain, PhaseSystemPass}

// NeverFittedStandard is the standard left out of every fit, so there is
// always one standard whose forecast is a fresh test of the costs.
const NeverFittedStandard = "divisible-conference"

// The gate a held-out forecast must pass. A step between BandLowBusy and
// BandHighBusy busy must be forecast within GateLowRatio..GateHighRatio of
// what was measured. A quieter step may instead be within GateBelowPoints of
// it, since a small error there is a large ratio that does not matter for
// sizing. Steps above the band are counted in neither.
const (
	BandLowBusy     = 0.3
	BandHighBusy    = 0.9
	GateLowRatio    = 0.8
	GateHighRatio   = 1.25
	GateBelowPoints = 0.03
)

// fitMaxBusy is the busiest step a fit reads: past it the tick is near full
// and its time per pass stops being the cost of the work alone.
const fitMaxBusy = 0.95

// fitWeightFloorMs keeps a nearly idle step from weighing more than a busy
// one in the fit: each step is weighted by 1 over its wall time a second, but
// never by more than 1 over this.
const fitWeightFloorMs = 5.0

// PhaseRate is one phase's work over one capacity step, each a rate a second
// of the step's wall time: passes run, milliseconds spent in the phase,
// evaluation keys visited and alarm changes (evaluations that opened or
// cleared a mark), the last two summed over rule kinds.
type PhaseRate struct {
	Passes      float64
	WallMs      float64
	Visits      float64
	Transitions float64
}

// StepObservation is one capacity step of a bench run, read for the cost
// fit: the standard the fleet was built to, its size, how busy the tick was,
// whether it held, the mean members per system, and each fitted phase's rates.
type StepObservation struct {
	Standard         string
	Systems          int
	BusyShare        float64
	Held             bool
	MembersPerSystem float64
	Phases           map[string]PhaseRate
}

// benchSection is the part of eval-bench.json the cost fit reads.
type benchSection struct {
	ID   string `json:"id"`
	Runs []struct {
		Settings struct {
			Standard string `json:"standard"`
		} `json:"settings"`
		Capacity []struct {
			Steps []benchPhaseStep `json:"steps"`
		} `json:"capacity"`
	} `json:"runs"`
}

type benchPhaseStep struct {
	Systems          int     `json:"systems"`
	WallSeconds      float64 `json:"wall_seconds"`
	TickBusyShare    float64 `json:"tick_busy_share"`
	Held             bool    `json:"held"`
	MembersPerSystem *struct {
		Mean float64 `json:"mean"`
	} `json:"members_per_system"`
	PipelinePhases []struct {
		Phase       string           `json:"phase"`
		Passes      float64          `json:"passes"`
		WallMs      float64          `json:"wall_ms"`
		Visited     map[string]int64 `json:"visited"`
		Transitions map[string]int64 `json:"transitions"`
	} `json:"pipeline_phases"`
}

// StepObservationsFromBench reads every capacity step of every run in one
// section of a bench report (eval-bench.json), in file order. It is the cost
// fit's only reader; everything after it is arithmetic on what it returns.
func StepObservationsFromBench(report []byte, sectionID string) ([]StepObservation, error) {
	var rep struct {
		Sections []benchSection `json:"sections"`
	}
	if err := json.Unmarshal(report, &rep); err != nil {
		return nil, fmt.Errorf("read bench report: %w", err)
	}
	i := slices.IndexFunc(rep.Sections, func(s benchSection) bool { return s.ID == sectionID })
	if i < 0 {
		return nil, fmt.Errorf("bench report has no section %q", sectionID)
	}
	var out []StepObservation
	for _, run := range rep.Sections[i].Runs {
		for _, c := range run.Capacity {
			for _, s := range c.Steps {
				o, err := stepObservation(run.Settings.Standard, s)
				if err != nil {
					return nil, err
				}
				out = append(out, o)
			}
		}
	}
	return out, nil
}

// stepObservation turns one step's totals into rates a second.
func stepObservation(standard string, s benchPhaseStep) (StepObservation, error) {
	if s.WallSeconds <= 0 {
		return StepObservation{}, fmt.Errorf("%s step at %d systems has no wall time", standard, s.Systems)
	}
	o := StepObservation{Standard: standard, Systems: s.Systems, BusyShare: s.TickBusyShare, Held: s.Held, Phases: map[string]PhaseRate{}}
	if s.MembersPerSystem != nil {
		o.MembersPerSystem = s.MembersPerSystem.Mean
	}
	for _, p := range s.PipelinePhases {
		if !slices.Contains(CostPhases, p.Phase) {
			continue
		}
		t := s.WallSeconds
		o.Phases[p.Phase] = PhaseRate{Passes: p.Passes / t, WallMs: p.WallMs / t, Visits: float64(sumCounts(p.Visited)) / t, Transitions: float64(sumCounts(p.Transitions)) / t}
	}
	return o, nil
}

func sumCounts(m map[string]int64) int64 {
	var n int64
	for _, v := range m {
		n += v
	}
	return n
}

// IdleMsPerPass is each phase's cost of one pass with nothing to do: the mean
// of milliseconds per pass over the steps with no systems. A phase never seen
// idle costs 0. Measuring it, instead of fitting an intercept, is what makes
// an empty fleet forecast what an empty fleet costs.
func IdleMsPerPass(obs []StepObservation) map[string]float64 {
	idle := map[string]float64{}
	for _, ph := range CostPhases {
		sum, n := 0.0, 0
		for _, o := range obs {
			if p := o.Phases[ph]; o.Systems == 0 && p.Passes > 0 {
				sum += p.WallMs / p.Passes
				n++
			}
		}
		if n > 0 {
			idle[ph] = sum / float64(n)
		}
	}
	return idle
}

// FittableSteps keeps the steps a fit may read: those that held and were at
// most 95 percent busy.
func FittableSteps(obs []StepObservation) []StepObservation {
	var out []StepObservation
	for _, o := range obs {
		if o.Held && o.BusyShare <= fitMaxBusy {
			out = append(out, o)
		}
	}
	return out
}

// TermKind is what a cost term counts.
type TermKind int

const (
	// TermBatchFill counts batches filled by visits (BF<size>).
	TermBatchFill TermKind = iota
	// TermMemberBatchFill counts batches filled by member visits (BM<size>).
	TermMemberBatchFill
	// TermMemberVisits counts visits times members per system (VM).
	TermMemberVisits
	// TermVisits counts visits (V).
	TermVisits
	// TermTransitions counts alarm changes (Tr).
	TermTransitions
)

// Term is one priced quantity of a phase's work. Batch is the batch size of
// the two batch-fill kinds and unused by the others.
type Term struct {
	Kind  TermKind
	Batch float64
}

// BatchFill is the batch-fill term over visits with batches of size n.
func BatchFill(n float64) Term { return Term{Kind: TermBatchFill, Batch: n} }

// MemberBatchFill is the batch-fill term over member visits with batches of
// size n.
func MemberBatchFill(n float64) Term { return Term{Kind: TermMemberBatchFill, Batch: n} }

// MemberVisits is the term of visits times members per system.
func MemberVisits() Term { return Term{Kind: TermMemberVisits} }

// Visits is the term of visits.
func Visits() Term { return Term{Kind: TermVisits} }

// Transitions is the term of alarm changes.
func Transitions() Term { return Term{Kind: TermTransitions} }

// String names the term as the analysis that chose the form did (BF1,
// BM100, VM, V, Tr), so a fitted cost can be checked against it by name.
func (t Term) String() string {
	size := strconv.FormatFloat(t.Batch, 'g', -1, 64)
	switch t.Kind {
	case TermBatchFill:
		return "BF" + size
	case TermMemberBatchFill:
		return "BM" + size
	case TermMemberVisits:
		return "VM"
	case TermVisits:
		return "V"
	case TermTransitions:
		return "Tr"
	}
	return "?"
}

// Value is the term's amount a second for one phase of one step.
func (t Term) Value(o StepObservation, phase string) float64 {
	p := o.Phases[phase]
	switch t.Kind {
	case TermBatchFill:
		return batchFill(p.Passes, p.Visits, t.Batch)
	case TermMemberBatchFill:
		return batchFill(p.Passes, p.Visits*o.MembersPerSystem, t.Batch)
	case TermMemberVisits:
		return p.Visits * o.MembersPerSystem
	case TermVisits:
		return p.Visits
	case TermTransitions:
		return p.Transitions
	}
	return 0
}

// batchFill is how many batches of the given size a second's passes fill
// with the given items, on average when items land at random: about one
// batch an item while a pass has few, levelling off at one batch per
// size-worth a pass when passes are full. It is passes * size *
// (1 - e^(-items/passes/size)), and 0 with no passes.
func batchFill(passes, items, size float64) float64 {
	if passes == 0 {
		return 0
	}
	return passes * size * (1 - math.Exp(-items/passes/size))
}

// TermValues is each term's Value for one phase of one step.
func TermValues(o StepObservation, phase string, terms []Term) []float64 {
	out := make([]float64, len(terms))
	for i, t := range terms {
		out[i] = t.Value(o, phase)
	}
	return out
}

// CostForm is the terms each phase is priced by.
type CostForm map[string][]Term

// FixedCostForm is the form chosen before the standards campaign and tested
// on it (#3619): the event pass and calc drain priced by batches of one,
// visits and alarm changes; the system pass by member visits in batches of
// 100, member visits and alarm changes.
func FixedCostForm() CostForm {
	return CostForm{
		PhaseEventPass:  {BatchFill(1), Visits(), Transitions()},
		PhaseCalcDrain:  {BatchFill(1), Visits(), Transitions()},
		PhaseSystemPass: {MemberBatchFill(100), MemberVisits(), Transitions()},
	}
}

// FitPhaseCosts fits one phase's cost per unit of each term, in milliseconds,
// to the steps: what each step spent in the phase above its idle cost, by
// weighted non-negative least squares. Each step is weighted by 1 over its
// phase wall time (floored at fitWeightFloorMs), so the fit is on relative
// error and a busy step does not drown a quiet one.
func FitPhaseCosts(steps []StepObservation, phase string, terms []Term, idle map[string]float64) []float64 {
	x := make([][]float64, len(steps))
	y := make([]float64, len(steps))
	for i, o := range steps {
		p := o.Phases[phase]
		w := 1 / math.Max(p.WallMs, fitWeightFloorMs)
		row := TermValues(o, phase, terms)
		for j := range row {
			row[j] *= w
		}
		x[i], y[i] = row, (p.WallMs-idle[phase]*p.Passes)*w
	}
	if len(x) == 0 {
		return make([]float64, len(terms))
	}
	return nonNegativeLeastSquares(x, y)
}

// PhaseCosts is the fitted cost per unit of each term of a form, per phase.
type PhaseCosts map[string][]float64

// FitCosts fits every phase of the form to the steps.
func FitCosts(steps []StepObservation, form CostForm, idle map[string]float64) PhaseCosts {
	costs := PhaseCosts{}
	for _, ph := range CostPhases {
		costs[ph] = FitPhaseCosts(steps, ph, form[ph], idle)
	}
	return costs
}

// PredictPhaseWallMs forecasts each phase's milliseconds a second for a
// step: its idle cost per pass times its passes, plus each term's cost times
// its amount.
func PredictPhaseWallMs(o StepObservation, form CostForm, costs PhaseCosts, idle map[string]float64) map[string]float64 {
	out := map[string]float64{}
	for _, ph := range CostPhases {
		ms := idle[ph] * o.Phases[ph].Passes
		for i, v := range TermValues(o, ph, form[ph]) {
			ms += costs[ph][i] * v
		}
		out[ph] = ms
	}
	return out
}

// WithinGate says whether a forecast busy share is close enough to the
// measured one: within GateLowRatio..GateHighRatio of it, or, for a step
// under BandLowBusy, within GateBelowPoints of it.
func WithinGate(measured, predicted float64) bool {
	r := predicted / measured
	if r >= GateLowRatio && r <= GateHighRatio {
		return true
	}
	return measured < BandLowBusy && math.Abs(predicted-measured) <= GateBelowPoints
}

// PhaseWall is one phase's forecast and measured milliseconds a second.
type PhaseWall struct {
	Predicted float64
	Measured  float64
}

// HeldOutStep is one step forecast from costs fitted without its standard.
type HeldOutStep struct {
	Standard      string
	Systems       int
	MeasuredBusy  float64
	PredictedBusy float64
	Phases        map[string]PhaseWall
}

// HeldOutResult is the whole held-out test: every step's forecast, and how
// many passed the gate in the band (BandLowBusy..BandHighBusy busy) and below
// it, with the lowest and highest forecast-to-measured ratio in the band.
type HeldOutResult struct {
	Steps        []HeldOutStep
	BandPassed   int
	BandSteps    int
	BelowPassed  int
	BelowSteps   int
	MinBandRatio float64
	MaxBandRatio float64
}

// HeldOutTest forecasts each standard's steps from costs fitted on the other
// standards only, never fitting neverFitted, and scores the forecasts against
// the gate. Standards run in name order, each one's steps in input order. A
// form that passes it prices a standard it has not seen, which is what an
// install with its own standards needs.
func HeldOutTest(steps []StepObservation, form CostForm, idle map[string]float64, neverFitted string) HeldOutResult {
	var res HeldOutResult
	for _, g := range standardNames(steps) {
		var train []StepObservation
		for _, o := range steps {
			if o.Standard != g && o.Standard != neverFitted {
				train = append(train, o)
			}
		}
		costs := FitCosts(train, form, idle)
		for _, o := range steps {
			if o.Standard == g {
				res.Steps = append(res.Steps, heldOutStep(o, form, costs, idle))
			}
		}
	}
	res.score()
	return res
}

func heldOutStep(o StepObservation, form CostForm, costs PhaseCosts, idle map[string]float64) HeldOutStep {
	q := PredictPhaseWallMs(o, form, costs, idle)
	s := HeldOutStep{Standard: o.Standard, Systems: o.Systems, MeasuredBusy: o.BusyShare, Phases: map[string]PhaseWall{}}
	for _, ph := range CostPhases {
		s.PredictedBusy += q[ph] / 1000
		s.Phases[ph] = PhaseWall{Predicted: q[ph], Measured: o.Phases[ph].WallMs}
	}
	return s
}

// score counts the steps that pass the gate in and below the band and the
// band's ratio range.
func (r *HeldOutResult) score() {
	r.MinBandRatio, r.MaxBandRatio = math.Inf(1), math.Inf(-1)
	for _, s := range r.Steps {
		ok := WithinGate(s.MeasuredBusy, s.PredictedBusy)
		switch {
		case s.MeasuredBusy < BandLowBusy:
			r.BelowSteps++
			if ok {
				r.BelowPassed++
			}
		case s.MeasuredBusy <= BandHighBusy:
			r.BandSteps++
			if ok {
				r.BandPassed++
			}
			ratio := s.PredictedBusy / s.MeasuredBusy
			r.MinBandRatio, r.MaxBandRatio = math.Min(r.MinBandRatio, ratio), math.Max(r.MaxBandRatio, ratio)
		}
	}
	if r.BandSteps == 0 {
		r.MinBandRatio, r.MaxBandRatio = 0, 0
	}
}

// standardNames lists the standards the steps belong to, sorted.
func standardNames(steps []StepObservation) []string {
	var names []string
	for _, o := range steps {
		if !slices.Contains(names, o.Standard) {
			names = append(names, o.Standard)
		}
	}
	slices.Sort(names)
	return names
}

// The held-out test's verdicts, as the unit-cost file writes them.
const (
	VerdictProven   = "proven"
	VerdictUnproven = "unproven"
)

// MinBandStepsPerStandard is the fewest steps in the band a standard needs
// for its forecasts to count as proof: a pass on one or two steps is luck as
// much as a fit.
const MinBandStepsPerStandard = 3

// Verdict is whether the held-out test proves the form: every step in and
// below the band within the gate, and every standard with at least
// MinBandStepsPerStandard steps in the band. When it does not, the reason
// names the first failure, in plain words.
func (r HeldOutResult) Verdict() (verdict, reason string) {
	pct := func(v float64) float64 { return math.Round(v * 100) }
	for _, inBand := range []bool{true, false} {
		for _, s := range r.Steps {
			if s.MeasuredBusy > BandHighBusy || (s.MeasuredBusy >= BandLowBusy) != inBand || WithinGate(s.MeasuredBusy, s.PredictedBusy) {
				continue
			}
			return VerdictUnproven, fmt.Sprintf("the %s step at %d systems was forecast %.0f percent busy but measured %.0f percent, outside the gate",
				s.Standard, s.Systems, pct(s.PredictedBusy), pct(s.MeasuredBusy))
		}
	}
	counts := map[string]int{}
	var names []string
	for _, s := range r.Steps {
		if !slices.Contains(names, s.Standard) {
			names = append(names, s.Standard)
		}
		if s.MeasuredBusy >= BandLowBusy && s.MeasuredBusy <= BandHighBusy {
			counts[s.Standard]++
		}
	}
	if len(names) == 0 {
		return VerdictUnproven, "no step was forecast"
	}
	for _, n := range names {
		if counts[n] < MinBandStepsPerStandard {
			return VerdictUnproven, fmt.Sprintf("%s has %d steps between %.0f and %.0f percent busy, fewer than the %d a proof needs",
				n, counts[n], pct(BandLowBusy), pct(BandHighBusy), MinBandStepsPerStandard)
		}
	}
	return VerdictProven, ""
}
