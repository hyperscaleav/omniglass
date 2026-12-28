package capacity

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
)

// The priced range (#3619): an install's catalog priced by the phase model,
// once with every rate at the bench's low bound and once at its high bound.
// Until the install measures its own rates (#3954), the evaluation forecast
// is this range, not one number.
//
// Pure: no I/O, no clock.

// PhaseModelPasses is the fewest and the most passes a second a phase ran.
type PhaseModelPasses struct {
	Low  float64 `json:"low"`
	High float64 `json:"high"`
}

// end is the passes a second at e.
func (p PhaseModelPasses) end(e RangeEnd) float64 {
	if e == RangeHigh {
		return p.High
	}
	return p.Low
}

// PassBounds is each fitted phase's fewest and most passes a second over the
// steps a fit may read (FittableSteps). A phase runs more passes when work
// wakes it, and fewer when the tick is near full; more passes cost more, so
// the low end of a range reads the fewest and the high end the most.
func PassBounds(obs []StepObservation) map[string]PhaseModelPasses {
	out := map[string]PhaseModelPasses{}
	for _, o := range FittableSteps(obs) {
		for _, ph := range CostPhases {
			n := o.Phases[ph].Passes
			b, ok := out[ph]
			if !ok {
				out[ph] = PhaseModelPasses{Low: n, High: n}
				continue
			}
			out[ph] = PhaseModelPasses{Low: math.Min(b.Low, n), High: math.Max(b.High, n)}
		}
	}
	return out
}

// FleetWork is the work a whole fleet makes each second, in the amounts the
// phase model prices: the component event rules' (the event pass), both calc
// kinds' (the calc drain) and the system event rules' (the system pass), with
// the system pass's visits times the members of the system visited.
type FleetWork struct {
	ComponentEvent, Calc, SystemEvent CatalogKindWork
	MemberVisits                      float64
}

// Add adds n systems that each make w.
func (f *FleetWork) Add(w CatalogWork, n float64) {
	add := func(dst *CatalogKindWork, ws ...CatalogKindWork) {
		for _, k := range ws {
			dst.Visits += n * k.Visits
			dst.Transitions += n * k.Transitions
		}
	}
	add(&f.ComponentEvent, w.ComponentEvent)
	add(&f.Calc, w.ComponentCalc, w.SystemCalc)
	add(&f.SystemEvent, w.SystemEvent)
	f.MemberVisits += n * w.SystemEvent.Visits * w.Members
}

// parseTerm reads a term as Term.String names it.
func parseTerm(s string) (Term, error) {
	switch s {
	case "VM":
		return MemberVisits(), nil
	case "V":
		return Visits(), nil
	case "Tr":
		return Transitions(), nil
	}
	for prefix, mk := range map[string]func(float64) Term{"BF": BatchFill, "BM": MemberBatchFill} {
		if rest, ok := strings.CutPrefix(s, prefix); ok {
			n, err := strconv.ParseFloat(rest, 64)
			if err != nil || n <= 0 {
				return Term{}, fmt.Errorf("term %q has no batch size", s)
			}
			return mk(n), nil
		}
	}
	return Term{}, fmt.Errorf("unknown term %q", s)
}

// PhaseMs is each fitted phase's milliseconds a second for the fleet's work,
// with each phase's passes a second at e: its idle cost per pass times its
// passes, plus each term's cost times its amount (PredictPhaseWallMs, the
// sum the costs were fitted and tested on). A model missing a phase, with a
// term it cannot read, or with no passes a second prices nothing.
func (m PhaseModel) PhaseMs(f FleetWork, e RangeEnd) (map[string]float64, error) {
	form, costs, idle := CostForm{}, PhaseCosts{}, map[string]float64{}
	o := StepObservation{Phases: map[string]PhaseRate{}}
	if f.SystemEvent.Visits > 0 {
		o.MembersPerSystem = f.MemberVisits / f.SystemEvent.Visits
	}
	work := map[string]CatalogKindWork{PhaseEventPass: f.ComponentEvent, PhaseCalcDrain: f.Calc, PhaseSystemPass: f.SystemEvent}
	for _, ph := range CostPhases {
		var p *PhaseModelPhase
		for i := range m.Phases {
			if m.Phases[i].Phase == ph {
				p = &m.Phases[i]
			}
		}
		if p == nil {
			return nil, fmt.Errorf("the phase model has no %s", ph)
		}
		passes := p.PassesPerS.end(e)
		if passes <= 0 {
			return nil, fmt.Errorf("the phase model has no passes a second for %s", ph)
		}
		for _, t := range p.Terms {
			term, err := parseTerm(t.Term)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", ph, err)
			}
			form[ph] = append(form[ph], term)
			costs[ph] = append(costs[ph], t.MsPerUnit)
		}
		idle[ph] = p.IdleMsPerPass
		o.Phases[ph] = PhaseRate{Passes: passes, Visits: work[ph].Visits, Transitions: work[ph].Transitions}
	}
	return PredictPhaseWallMs(o, form, costs, idle), nil
}

// PhaseRange is one phase's milliseconds a second at the low and the high
// end of the rates.
type PhaseRange struct {
	Phase  string
	LowMs  float64
	HighMs float64
}

// EvaluationRange is the evaluation pipeline's work priced at both ends:
// each phase's milliseconds a second, their total, and the busy share of the
// pipeline's one worker (1 is the worker busy the whole of every second, as
// the evaluation queue's forecast utilization reads).
type EvaluationRange struct {
	Phases            []PhaseRange
	LowMs, HighMs     float64
	LowBusy, HighBusy float64
}

// PriceEvaluationRange prices the install's evaluation work at each end of
// the rate bounds: the snapshot filled at that end (FillRates), each
// standard's work per system (EstimateCatalogWork) times its systems, the
// platform's own work once, priced by the phase model (PhaseMs) with the
// phase's passes at the same end. A standard the snapshot does not hold adds
// nothing. speed is how much slower one core of this host is than the
// bench's (1, or 0, for the same): the milliseconds are the bench's, the
// busy share this host's.
func PriceEvaluationRange(snap CatalogSnapshot, bounds []RateBound, m PhaseModel, systems map[string]int, speed float64) (EvaluationRange, error) {
	p, err := newRangePricer(snap, bounds, m, speed)
	if err != nil {
		return EvaluationRange{}, err
	}
	n := map[string]float64{}
	for name, c := range systems {
		n[name] = float64(c)
	}
	return p.price(n)
}

// rangePricer holds each standard's work per system, and the platform's, at
// both ends of the rate bounds, so a fleet of any size is priced without
// building the standards again.
type rangePricer struct {
	m        PhaseModel
	speed    float64
	work     map[RangeEnd]map[string]CatalogWork
	platform map[RangeEnd]CatalogWork
}

func newRangePricer(snap CatalogSnapshot, bounds []RateBound, m PhaseModel, speed float64) (rangePricer, error) {
	if len(bounds) == 0 {
		return rangePricer{}, errors.New("no rate bounds to price at")
	}
	if speed <= 0 {
		speed = 1
	}
	o := CurrentCatalogOptions()
	p := rangePricer{m: m, speed: speed, work: map[RangeEnd]map[string]CatalogWork{}, platform: map[RangeEnd]CatalogWork{}}
	for _, e := range []RangeEnd{RangeLow, RangeHigh} {
		filled := FillRates(snap, bounds, e)
		p.work[e] = map[string]CatalogWork{}
		for name, st := range BuildCatalogStandards(filled) {
			p.work[e][name] = EstimateCatalogWork(st, o)
		}
		p.platform[e] = EstimateCatalogWork(BuildPlatformStandard(filled), o)
	}
	return p, nil
}

// price is the range for systems, a count (not always whole) by standard.
func (p rangePricer) price(systems map[string]float64) (EvaluationRange, error) {
	var out EvaluationRange
	ms := map[RangeEnd]map[string]float64{}
	for _, e := range []RangeEnd{RangeLow, RangeHigh} {
		var f FleetWork
		// In name order, so the same fleet sums to the same figure.
		for _, name := range slices.Sorted(maps.Keys(systems)) {
			if w, ok := p.work[e][name]; ok && systems[name] > 0 {
				f.Add(w, systems[name])
			}
		}
		f.Add(p.platform[e], 1)
		ph, err := p.m.PhaseMs(f, e)
		if err != nil {
			return EvaluationRange{}, err
		}
		ms[e] = ph
	}
	for _, ph := range CostPhases {
		lo, hi := ms[RangeLow][ph], ms[RangeHigh][ph]
		out.Phases = append(out.Phases, PhaseRange{Phase: ph, LowMs: lo, HighMs: hi})
		out.LowMs += lo
		out.HighMs += hi
	}
	out.LowBusy, out.HighBusy = out.LowMs/1000*p.speed, out.HighMs/1000*p.speed
	return out, nil
}
