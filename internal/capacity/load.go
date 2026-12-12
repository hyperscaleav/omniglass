package capacity

import (
	"math"
	"strings"
)

// Load from rates (#3391): what one system of a standard makes each second,
// estimated from the products in its slots and the rules it binds. The model
// prices it as it prices any fleet (StandardMix, WithStandards): its samples
// land through ingest, its evaluations run on the pipeline, each at the
// bench's measured unit costs and scale. Any standard can be estimated this
// way, one an operator writes included; nothing here knows a standard by
// name.

// SystemLoad is the work one system makes each second, by kind.
type SystemLoad struct {
	// SamplesPerS are the samples its devices report.
	SamplesPerS float64 `json:"samples_per_s"`
	// ChangesPerS are the samples that carry a new value.
	ChangesPerS float64 `json:"changes_per_s"`
	// EventRuleEvalsPerS are event rule evaluations (component and system)
	// that a change sets off.
	EventRuleEvalsPerS float64 `json:"event_rule_evaluations_per_s"`
	// CalcEvalsPerS are calc rule evaluations that a change sets off.
	CalcEvalsPerS float64 `json:"calc_evaluations_per_s"`
	// WindowEvalsPerS are evaluations of rules that read a window: they
	// cannot be skipped, so every sample of their key costs one.
	WindowEvalsPerS float64 `json:"window_evaluations_per_s"`
	// EventLinesPerS are event lines its devices land.
	EventLinesPerS float64 `json:"event_lines_per_s"`
	// EvaluationsByKind is the same evaluations (event rule, calc and
	// window) by the rule kind that runs them: each kind runs in its own
	// part of the pipeline at its own cost (#3391). All zero when the load
	// does not say.
	EvaluationsByKind KindRates `json:"evaluations_by_kind"`
	// TransitionsByKind is the event rule evaluations that open or clear
	// a mark, by kind: a transition costs far more than an evaluation that
	// changes nothing. A standard's facts do not say how often a rule's
	// state flips, so it is the bench's measured share of the evaluations
	// (TransitionsFrom says so), or zero when not known.
	TransitionsByKind KindRates `json:"transitions_by_kind"`
	// TransitionsFrom says where TransitionsByKind came from:
	// TransitionsBenchShare, or empty when it is not known.
	TransitionsFrom string `json:"transitions_from,omitempty"`
}

// TransitionsBenchShare marks transitions read as the bench's measured
// share of a kind's evaluations, not estimated from the standard itself.
const TransitionsBenchShare = "bench_share"

// The rule kinds the pipeline evaluates, each in its own pass.
const (
	KindComponentEvent = "component_event"
	KindSystemEvent    = "system_event"
	KindComponentCalc  = "component_calc"
	KindSystemCalc     = "system_calc"
)

// RuleKinds are the four rule kinds, in the bench's order.
func RuleKinds() []string {
	return []string{KindComponentEvent, KindSystemEvent, KindComponentCalc, KindSystemCalc}
}

// KindRates is a rate a second for each rule kind.
type KindRates struct {
	ComponentEvent float64 `json:"component_event"`
	SystemEvent    float64 `json:"system_event"`
	ComponentCalc  float64 `json:"component_calc"`
	SystemCalc     float64 `json:"system_calc"`
}

// Of is the rate of one kind, 0 for a kind it does not know.
func (k KindRates) Of(kind string) float64 {
	switch kind {
	case KindComponentEvent:
		return k.ComponentEvent
	case KindSystemEvent:
		return k.SystemEvent
	case KindComponentCalc:
		return k.ComponentCalc
	case KindSystemCalc:
		return k.SystemCalc
	}
	return 0
}

// Total is every kind's rate together.
func (k KindRates) Total() float64 {
	return k.ComponentEvent + k.SystemEvent + k.ComponentCalc + k.SystemCalc
}

// Add is k plus o.
func (k KindRates) Add(o KindRates) KindRates {
	return KindRates{k.ComponentEvent + o.ComponentEvent, k.SystemEvent + o.SystemEvent, k.ComponentCalc + o.ComponentCalc, k.SystemCalc + o.SystemCalc}
}

// Scale is k times n.
func (k KindRates) Scale(n float64) KindRates {
	return KindRates{k.ComponentEvent * n, k.SystemEvent * n, k.ComponentCalc * n, k.SystemCalc * n}
}

// Times is each kind's rate times the same kind's in o.
func (k KindRates) Times(o KindRates) KindRates {
	return KindRates{k.ComponentEvent * o.ComponentEvent, k.SystemEvent * o.SystemEvent, k.ComponentCalc * o.ComponentCalc, k.SystemCalc * o.SystemCalc}
}

// Add is a plus b. Where one does not know its transitions, the sum's are
// not known; where both know them from different places (one counted on
// the bench, one at its share), the sum adds them, marked as the share, the
// weaker of the two (#3454). A load with no event rule evaluations has no
// transitions to know, and takes the other's.
func (a SystemLoad) Add(b SystemLoad) SystemLoad {
	out := SystemLoad{SamplesPerS: a.SamplesPerS + b.SamplesPerS, ChangesPerS: a.ChangesPerS + b.ChangesPerS,
		EventRuleEvalsPerS: a.EventRuleEvalsPerS + b.EventRuleEvalsPerS, CalcEvalsPerS: a.CalcEvalsPerS + b.CalcEvalsPerS,
		WindowEvalsPerS: a.WindowEvalsPerS + b.WindowEvalsPerS, EventLinesPerS: a.EventLinesPerS + b.EventLinesPerS,
		EvaluationsByKind: a.EvaluationsByKind.Add(b.EvaluationsByKind)}
	switch {
	case a.TransitionsFrom == b.TransitionsFrom:
		out.TransitionsFrom = a.TransitionsFrom
	case a.noEvents():
		out.TransitionsFrom = b.TransitionsFrom
	case b.noEvents():
		out.TransitionsFrom = a.TransitionsFrom
	case a.TransitionsFrom != "" && b.TransitionsFrom != "":
		out.TransitionsFrom = TransitionsBenchShare
	default:
		return out
	}
	out.TransitionsByKind = a.TransitionsByKind.Add(b.TransitionsByKind)
	return out
}

// noEvents is whether the load runs no event rule evaluation, by kind or
// in all.
func (a SystemLoad) noEvents() bool {
	return a.EventRuleEvalsPerS == 0 && a.EvaluationsByKind.ComponentEvent == 0 && a.EvaluationsByKind.SystemEvent == 0
}

// WithTransitionShare is a with its transitions read as share (each event
// kind's transitions per evaluation, measured on the bench) times its
// evaluations, marked TransitionsBenchShare. A load that knows its own
// transitions keeps them, and a share of nothing measured changes nothing.
func (a SystemLoad) WithTransitionShare(share KindRates) SystemLoad {
	if (a.TransitionsFrom != "" && a.TransitionsFrom != TransitionsBenchShare) || (share.ComponentEvent <= 0 && share.SystemEvent <= 0) {
		return a
	}
	a.TransitionsByKind = a.EvaluationsByKind.Times(KindRates{ComponentEvent: share.ComponentEvent, SystemEvent: share.SystemEvent})
	a.TransitionsFrom = TransitionsBenchShare
	return a
}

// Evaluations is the rule evaluations a second the load sets off: its event
// rule, calc and window evaluations.
func (a SystemLoad) Evaluations() float64 {
	return a.EventRuleEvalsPerS + a.CalcEvalsPerS + a.WindowEvalsPerS
}

// Scale is a times n.
func (a SystemLoad) Scale(n float64) SystemLoad {
	return SystemLoad{SamplesPerS: a.SamplesPerS * n, ChangesPerS: a.ChangesPerS * n, EventRuleEvalsPerS: a.EventRuleEvalsPerS * n,
		CalcEvalsPerS: a.CalcEvalsPerS * n, WindowEvalsPerS: a.WindowEvalsPerS * n, EventLinesPerS: a.EventLinesPerS * n,
		EvaluationsByKind: a.EvaluationsByKind.Scale(n), TransitionsByKind: a.TransitionsByKind.Scale(n), TransitionsFrom: a.TransitionsFrom}
}

// KeyRate is one key a product reports: how many samples a second and how
// many of them carry a new value.
type KeyRate struct {
	Key         string  `json:"key"`
	SamplesPerS float64 `json:"samples_per_s"`
	ChangesPerS float64 `json:"changes_per_s"`
}

// ProductLoad is what one product reports: its keys and its event lines.
type ProductLoad struct {
	Product        string    `json:"product"`
	Keys           []KeyRate `json:"keys"`
	EventLinesPerS float64   `json:"event_lines_per_s"`
}

// KeyRule is a rule that reads one key on a component: a component event
// rule or a component calc rule bound to the product.
type KeyRule struct {
	Key string `json:"key"`
	// Calc is true for a calc rule, false for an event rule.
	Calc bool `json:"calc,omitempty"`
	// Window is true when the rule reads a window or an age.
	Window bool `json:"window,omitempty"`
}

// SlotRead is one key a system rule reads on one slot.
type SlotRead struct {
	Slot string `json:"slot"`
	Key  string `json:"key"`
}

// SystemRule is a rule a standard binds to its systems: a system event rule
// or a system calc rule, and the keys it reads on each slot.
type SystemRule struct {
	Name   string     `json:"name"`
	Calc   bool       `json:"calc,omitempty"`
	Window bool       `json:"window,omitempty"`
	Reads  []SlotRead `json:"reads"`
}

// SlotFill is one slot of a standard and the product in it, with the rules
// bound to that product.
type SlotFill struct {
	Slot    string      `json:"slot"`
	Product ProductLoad `json:"product"`
	Rules   []KeyRule   `json:"rules,omitempty"`
}

// StandardShape is a standard as its load is estimated from: its filled
// slots and its system rules.
type StandardShape struct {
	Name string `json:"name"`
	// ChangesUpperBound is set when a product's changes were not known and
	// every sample was taken as a change (ShapeOf).
	ChangesUpperBound bool         `json:"changes_upper_bound,omitempty"`
	Slots             []SlotFill   `json:"slots"`
	Rules             []SystemRule `json:"rules,omitempty"`
}

// EstimateStandard is the load one system of s makes each second. A
// component rule costs an evaluation on each change of its key (on each
// sample when it reads a window). The engine marks a system once for a
// change of any key its event rules read, on any member of a slot, and then
// evaluates every one of them once per fill (#3454): a fill picks one member
// from each slot the rule reads, so a rule reading a slot of two members has
// two, and one reading a slot left empty has none. A slot's keys are polled
// together, so each member marks the system at the rate of its
// fastest-changing read key. A system calc rule costs one on
// each change of any key it reads on any of its slots; a system rule that
// reads a window, one on each sample of each member of the slot. A read of a slot s does not fill adds
// nothing.
func EstimateStandard(s StandardShape) SystemLoad {
	var out SystemLoad
	bySlot := map[string]map[string]KeyRate{}
	for _, f := range s.Slots {
		keys := map[string]KeyRate{}
		for _, k := range f.Product.Keys {
			keys[k.Key] = k
			out.SamplesPerS += k.SamplesPerS
			out.ChangesPerS += k.ChangesPerS
		}
		bySlot[f.Slot] = keys
		out.EventLinesPerS += f.Product.EventLinesPerS
		for _, r := range f.Rules {
			out = out.Add(ruleLoad(r.Calc, r.Window, false, keys[r.Key]))
		}
	}
	members := map[string]int{}
	for _, f := range s.Slots {
		members[slotOf(f.Slot)]++
	}
	fills := 0
	read := map[string][]string{}
	for _, r := range s.Rules {
		if r.Calc {
			// ShapeOf already names a calc rule's reads by fill.
			for _, rd := range r.Reads {
				out = out.Add(ruleLoad(true, r.Window, true, bySlot[rd.Slot][rd.Key]))
			}
			continue
		}
		if r.Window {
			// A window rule names its slot; each copy samples on its own.
			for _, rd := range r.Reads {
				for _, f := range s.Slots {
					if slotOf(f.Slot) == slotOf(rd.Slot) {
						out = out.Add(ruleLoad(false, true, true, bySlot[f.Slot][rd.Key]))
					}
				}
			}
			continue
		}
		n, seen := 1, map[string]bool{}
		for _, rd := range r.Reads {
			read[rd.Slot] = append(read[rd.Slot], rd.Key)
			if !seen[rd.Slot] {
				seen[rd.Slot] = true
				n *= members[rd.Slot]
			}
		}
		fills += n
	}
	marks := 0.0
	for _, f := range s.Slots {
		m := 0.0
		for _, k := range read[slotOf(f.Slot)] {
			m = max(m, bySlot[f.Slot][k].ChangesPerS)
		}
		marks += m
	}
	out.EventRuleEvalsPerS += float64(fills) * marks
	out.EvaluationsByKind.SystemEvent += float64(fills) * marks
	return out
}

// slotOf is the standard's slot a fill belongs to: ShapeOf names a slot's
// second and later members slot#2, slot#3.
func slotOf(fill string) string {
	slot, _, _ := strings.Cut(fill, "#")
	return slot
}

// ruleLoad is the evaluations one rule costs on one key's rate, counted
// also under the rule's kind: a component rule's or a system rule's
// (system), an event rule's or a calc rule's.
func ruleLoad(calc, window, system bool, k KeyRate) SystemLoad {
	var out SystemLoad
	n := k.ChangesPerS
	switch {
	case window:
		n = k.SamplesPerS
		out.WindowEvalsPerS = n
	case calc:
		out.CalcEvalsPerS = n
	default:
		out.EventRuleEvalsPerS = n
	}
	switch {
	case system && calc:
		out.EvaluationsByKind.SystemCalc = n
	case system:
		out.EvaluationsByKind.SystemEvent = n
	case calc:
		out.EvaluationsByKind.ComponentCalc = n
	default:
		out.EvaluationsByKind.ComponentEvent = n
	}
	return out
}

// The kinds of work a load counts, by the name its JSON gives each.
const (
	WorkSample        = "sample"
	WorkChange        = "change"
	WorkEventRuleEval = "event_rule_evaluation"
	WorkCalcEval      = "calc_evaluation"
	WorkWindowEval    = "window_evaluation"
	WorkEventLine     = "event_line"
)

// WorkKinds are the kinds of work, in the order the docs list them.
func WorkKinds() []string {
	return []string{WorkSample, WorkChange, WorkEventRuleEval, WorkCalcEval, WorkWindowEval, WorkEventLine}
}

// rate is load's rate of one kind of work.
func (a SystemLoad) rate(kind string) float64 {
	switch kind {
	case WorkSample:
		return a.SamplesPerS
	case WorkChange:
		return a.ChangesPerS
	case WorkEventRuleEval:
		return a.EventRuleEvalsPerS
	case WorkCalcEval:
		return a.CalcEvalsPerS
	case WorkWindowEval:
		return a.WindowEvalsPerS
	case WorkEventLine:
		return a.EventLinesPerS
	}
	return 0
}

// Within is whether estimate is within margin (a share, 0.25 for 25
// percent) of measured: the check a reference standard's bench run holds its
// estimate to.
func Within(estimate, measured, margin float64) bool {
	if measured == 0 {
		return estimate == 0
	}
	return math.Abs(estimate-measured)/math.Abs(measured) <= margin
}

// RatePoint is one bench step: the rate of one kind of work it made and
// what it cost (the server's millicores, or the database's milliseconds a
// second).
type RatePoint struct {
	Rate float64
	Cost float64
}

// SlopeOf is the cost of one more unit of work a second, the least squares
// slope of cost against rate over the steps of one dial: a dial's steps hold
// every other kind of work still, so the rise in cost is this kind's. ok is
// false with fewer than two distinct rates, or a slope that does not rise
// (noise larger than the work), which no unit cost can be read from.
func SlopeOf(points []RatePoint) (perUnit float64, ok bool) {
	if len(points) < 2 {
		return 0, false
	}
	var sx, sy, sxx, sxy float64
	for _, p := range points {
		sx += p.Rate
		sy += p.Cost
		sxx += p.Rate * p.Rate
		sxy += p.Rate * p.Cost
	}
	n := float64(len(points))
	den := n*sxx - sx*sx
	if den <= 1e-12 {
		return 0, false
	}
	slope := (n*sxy - sx*sy) / den
	if slope <= 0 || math.IsNaN(slope) {
		return 0, false
	}
	return slope, true
}
