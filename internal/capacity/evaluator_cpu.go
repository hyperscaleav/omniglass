package capacity

import "math"

// The evaluator's CPU (#3454). One CPU cost for every evaluation fits a
// fleet whose evaluations change marks about as often as the bench's
// synthetic fleet did, and no other. An evaluation that changes nothing
// costs almost no CPU: the time goes to the samples that arrive and to the
// evaluations that open or clear a mark (a transition). So the bench's
// capacity steps are fitted for the CPU of each sample a second, and of each
// evaluation and transition a second by rule kind. A millicore a second of
// work is a millisecond of CPU for one item, so the figures are in
// milliseconds of CPU an item.

// EvaluatorCPURow is the evaluator's CPU priced by sample and by rule kind.
// Each figure is missing, its note naming what the bench lacks, when the
// steps cannot say.
type EvaluatorCPURow struct {
	PerSampleMs Figure                `json:"per_sample_ms"`
	Kinds       []EvaluatorCPUKindRow `json:"kinds"`
}

// EvaluatorCPUKindRow is one rule kind's CPU: for an evaluation, and for
// each one more that opens or clears a mark (an event kind's; not
// applicable to a calc kind).
type EvaluatorCPUKindRow struct {
	Kind         string `json:"kind"`
	EvaluationMs Figure `json:"evaluation_ms"`
	TransitionMs Figure `json:"transition_ms"`
}

// KindCPU is one rule kind's measured CPU in milliseconds an item.
// Measured is false while either figure is not measured.
type KindCPU struct {
	Kind         string
	EvaluationMs float64
	TransitionMs float64
	Measured     bool
}

// EvaluatorCPUCosts is the row in the model's types. Measured is true when
// the CPU a sample is measured; a kind is read only where it is measured
// too, so a kind the fleet runs and the bench never priced leaves the whole
// price unread (see EvaluatorCPUCosts.Cores).
type EvaluatorCPUCosts struct {
	PerSampleMs float64
	Kinds       []KindCPU
	Measured    bool
}

// EvaluatorCPUCosts reads the row: nothing is read from a figure that is
// not calibrated.
func (r *EvaluatorCPURow) EvaluatorCPUCosts() EvaluatorCPUCosts {
	if r == nil {
		return EvaluatorCPUCosts{}
	}
	out := EvaluatorCPUCosts{}
	if r.PerSampleMs.State == Calibrated {
		out.PerSampleMs, out.Measured = r.PerSampleMs.Value, true
	}
	for _, k := range r.Kinds {
		c := KindCPU{Kind: k.Kind}
		if k.EvaluationMs.State == Calibrated && k.TransitionMs.settled() {
			c.EvaluationMs, c.TransitionMs, c.Measured = k.EvaluationMs.Value, k.TransitionMs.Value, true
		}
		out.Kinds = append(out.Kinds, c)
	}
	return out
}

func (e EvaluatorCPUCosts) kind(name string) (KindCPU, bool) {
	for _, c := range e.Kinds {
		if c.Kind == name && c.Measured {
			return c, true
		}
	}
	return KindCPU{}, false
}

// Cores is the evaluator's CPU in cores, at one a second, for samples a
// second landing and systems at rates, read on this host by scale. fixed is
// the part that does not grow with the systems: the platform's own
// evaluations, at the mean cost of one of the fleet's. ok is false when the
// price cannot be read: no CPU a sample measured, no rate by kind, a kind
// the fleet runs with no measured figure, or transitions the load does not
// know and the bench's share does not give. share is the bench's
// transitions per evaluation by event kind, read when the load does not
// bring its own. The bench's process lands its samples as well as it
// evaluates, so a sample's CPU in the row includes its landing; landing is
// the CPU in cores that one sample a second costs to land, which ingest
// already prices, and it is taken out of the evaluator's part so it is not
// paid twice.
func (e EvaluatorCPUCosts) Cores(rates EvaluationRates, share KindRates, samples float64, systems int, landing, scale float64) (cores, fixed float64, ok bool) {
	if !e.Measured || !byKindKnown(rates.ByKind, nonNegative(rates.PerSystem)) || rates.ByKind.Total() <= 0 {
		return 0, 0, false
	}
	if !positive(scale) {
		scale = 1
	}
	byKind, trans := rates.ByKind, rates.TransitionsByKind
	if rates.TransitionsFrom == "" {
		if (byKind.ComponentEvent > 0 && !positive(share.ComponentEvent)) || (byKind.SystemEvent > 0 && !positive(share.SystemEvent)) {
			return 0, 0, false
		}
		trans = byKind.Times(KindRates{ComponentEvent: share.ComponentEvent, SystemEvent: share.SystemEvent})
	}
	perSystemMs := 0.0
	for _, k := range RuleKinds() {
		n := byKind.Of(k)
		if n <= 0 {
			continue
		}
		c, have := e.kind(k)
		if !have {
			return 0, 0, false
		}
		perSystemMs += n*c.EvaluationMs + trans.Of(k)*c.TransitionMs
	}
	n := float64(max(systems, 0))
	if own := nonNegative(rates.PlatformPerSecond); own > 0 && positive(rates.PerSystem) {
		fixed = own * perSystemMs / rates.PerSystem / 1000 * scale
	}
	perSample := math.Max(0, e.PerSampleMs/1000*scale-nonNegative(landing))
	cores = nonNegative(samples)*perSample + n*perSystemMs/1000*scale + fixed
	return cores, fixed, true
}
