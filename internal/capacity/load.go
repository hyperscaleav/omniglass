package capacity

import (
	"fmt"
	"math"
	"sort"
)

// Load from rates (#3391): what one system of a standard makes each second,
// estimated from the products in its slots and the rules it binds, priced by
// the unit cost of each kind of work the bench measured. Any standard can be
// estimated this way, one an operator writes included; nothing here knows a
// standard by name.

// SystemLoad is the work one system makes each second, by kind.
type SystemLoad struct {
	// DatapointsPerS are the samples its devices report.
	DatapointsPerS float64 `json:"datapoints_per_s"`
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
}

// Add is a plus b.
func (a SystemLoad) Add(b SystemLoad) SystemLoad {
	return SystemLoad{a.DatapointsPerS + b.DatapointsPerS, a.ChangesPerS + b.ChangesPerS, a.EventRuleEvalsPerS + b.EventRuleEvalsPerS,
		a.CalcEvalsPerS + b.CalcEvalsPerS, a.WindowEvalsPerS + b.WindowEvalsPerS, a.EventLinesPerS + b.EventLinesPerS}
}

// Scale is a times n.
func (a SystemLoad) Scale(n float64) SystemLoad {
	return SystemLoad{a.DatapointsPerS * n, a.ChangesPerS * n, a.EventRuleEvalsPerS * n, a.CalcEvalsPerS * n, a.WindowEvalsPerS * n, a.EventLinesPerS * n}
}

// KeyRate is one key a product reports: how many samples a second and how
// many of them carry a new value.
type KeyRate struct {
	Key            string  `json:"key"`
	DatapointsPerS float64 `json:"datapoints_per_s"`
	ChangesPerS    float64 `json:"changes_per_s"`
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
	Name  string       `json:"name"`
	Slots []SlotFill   `json:"slots"`
	Rules []SystemRule `json:"rules,omitempty"`
}

// EstimateStandard is the load one system of s makes each second. A
// component rule costs an evaluation on each change of its key (on each
// sample when it reads a window); a system rule costs one on each change of
// any key it reads on any of its slots (each sample when it reads a window);
// a read of a slot s does not fill adds nothing.
func EstimateStandard(s StandardShape) SystemLoad {
	var out SystemLoad
	bySlot := map[string]map[string]KeyRate{}
	for _, f := range s.Slots {
		keys := map[string]KeyRate{}
		for _, k := range f.Product.Keys {
			keys[k.Key] = k
			out.DatapointsPerS += k.DatapointsPerS
			out.ChangesPerS += k.ChangesPerS
		}
		bySlot[f.Slot] = keys
		out.EventLinesPerS += f.Product.EventLinesPerS
		for _, r := range f.Rules {
			out = out.Add(ruleLoad(r.Calc, r.Window, keys[r.Key]))
		}
	}
	for _, r := range s.Rules {
		for _, rd := range r.Reads {
			out = out.Add(ruleLoad(r.Calc, r.Window, bySlot[rd.Slot][rd.Key]))
		}
	}
	return out
}

// ruleLoad is the evaluations one rule costs on one key's rate.
func ruleLoad(calc, window bool, k KeyRate) SystemLoad {
	switch {
	case window:
		return SystemLoad{WindowEvalsPerS: k.DatapointsPerS}
	case calc:
		return SystemLoad{CalcEvalsPerS: k.ChangesPerS}
	}
	return SystemLoad{EventRuleEvalsPerS: k.ChangesPerS}
}

// The kinds of work a unit cost prices, by the name unitcosts.json gives each.
const (
	WorkDatapoint     = "datapoint"
	WorkChange        = "change"
	WorkEventRuleEval = "event_rule_evaluation"
	WorkCalcEval      = "calc_evaluation"
	WorkWindowEval    = "window_evaluation"
	WorkEventLine     = "event_line"
)

// WorkKinds are the kinds of work, in the order the docs list them.
func WorkKinds() []string {
	return []string{WorkDatapoint, WorkChange, WorkEventRuleEval, WorkCalcEval, WorkWindowEval, WorkEventLine}
}

// rate is load's rate of one kind of work.
func (a SystemLoad) rate(kind string) float64 {
	switch kind {
	case WorkDatapoint:
		return a.DatapointsPerS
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

// WorkCost is the cost of one unit of one kind of work: the server's CPU
// (millicores at one a second, which is CPU milliseconds each) and the
// database's time in milliseconds.
type WorkCost struct {
	Kind       string
	Millicores float64
	DBMs       float64
	State      CostState
}

// LoadCost is what a load costs each second: the server's busy cores and
// the database's busy seconds, from the unit cost of each kind of work it
// makes. A kind the load makes with no calibrated cost is named in missing
// and left out, never counted as free; a kind it does not make needs none.
func LoadCost(load SystemLoad, costs []WorkCost) (serverCores, databaseSeconds float64, missing []string) {
	by := map[string]WorkCost{}
	for _, c := range costs {
		by[c.Kind] = c
	}
	for _, k := range WorkKinds() {
		r := load.rate(k)
		if r <= 0 {
			continue
		}
		c, ok := by[k]
		if !ok || c.State != Calibrated {
			missing = append(missing, "work:"+k)
			continue
		}
		serverCores += r * c.Millicores / 1000
		databaseSeconds += r * c.DBMs / 1000
	}
	return serverCores, databaseSeconds, missing
}

// SystemsOf is a mix of standards' load: each standard's estimate times
// its count, summed. A standard the shapes do not hold is an error naming it.
func SystemsOf(mix map[string]int, shapes []StandardShape) (SystemLoad, int, error) {
	by := map[string]StandardShape{}
	for _, s := range shapes {
		by[s.Name] = s
	}
	names := make([]string, 0, len(mix))
	for n := range mix {
		names = append(names, n)
	}
	sort.Strings(names)
	var out SystemLoad
	systems := 0
	for _, n := range names {
		c := mix[n]
		if c < 0 {
			return SystemLoad{}, 0, fmt.Errorf("capacity: standard %q: %d systems, want 0 or more", n, c)
		}
		s, ok := by[n]
		if !ok {
			return SystemLoad{}, 0, fmt.Errorf("capacity: no standard %q to estimate", n)
		}
		out = out.Add(EstimateStandard(s).Scale(float64(c)))
		systems += c
	}
	return out, systems, nil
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
