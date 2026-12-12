package capacity

import "math"

// Pricing systems by their standards (#3391). A standard's estimate
// (EstimateStandard) says how many samples, evaluations and event lines one
// of its systems makes a second. The model does not price that with costs of
// its own: the estimate becomes the volume's evaluation rate per system, its
// samples a poll and its event lines landed beside them, and Model prices
// them at the bench's measured unit costs and scale like any other fleet.

// StandardMix is systems priced by their standards' estimates: how many
// they are, and the load all of them make together (MixLoad).
type StandardMix struct {
	Systems int
	Load    SystemLoad
	// Polls are the polls all those systems run, by transport, cadence and
	// collector (MixPolls). A sample the load counts that no poll here
	// carries (an operator's own estimate names none) is priced as one
	// poll of no known transport.
	Polls []PollLoad
}

// ratesWithStandards is one evaluation rate per system for mix.Systems
// systems at their estimate and otherSystems more at others: the evaluations
// of both over all of them. The platform's own evaluations are others'. ok
// is false with no systems in the mix, or with other systems and no known
// rate for them, so the caller keeps the rate it had.
func ratesWithStandards(mix StandardMix, others EvaluationRates, otherSystems int) (EvaluationRates, bool) {
	if mix.Systems <= 0 || (otherSystems > 0 && !others.Known()) {
		return EvaluationRates{}, false
	}
	n, o := float64(mix.Systems+max(otherSystems, 0)), float64(max(otherSystems, 0))
	r := EvaluationRates{
		PerSystem:     (mix.Load.Evaluations() + nonNegative(others.PerSystem)*o) / n,
		CalcPerSystem: (mix.Load.CalcEvalsPerS + nonNegative(others.CalcPerSystem)*o) / n,
		From:          EvaluationsStandard,
	}
	if others.Known() {
		r.PlatformPerSecond, r.PlatformCalcPerSecond = others.PlatformPerSecond, others.PlatformCalcPerSecond
	}
	// By kind, and the transitions, only where both parts say: a part that
	// does not would leave its evaluations out of the split.
	if byKindKnown(mix.Load.EvaluationsByKind, mix.Load.Evaluations()) && (o == 0 || byKindKnown(others.ByKind, others.PerSystem)) {
		r.ByKind = mix.Load.EvaluationsByKind.Add(others.ByKind.Scale(o)).Scale(1 / n)
		if mix.Load.TransitionsFrom != "" && (o == 0 || others.TransitionsFrom != "") {
			r.TransitionsByKind = mix.Load.TransitionsByKind.Add(others.TransitionsByKind.Scale(o)).Scale(1 / n)
			r.TransitionsFrom = mix.Load.TransitionsFrom
			if o > 0 && others.TransitionsFrom != mix.Load.TransitionsFrom {
				r.TransitionsFrom = TransitionsBenchShare
			}
		}
	}
	return r, true
}

// byKindKnown is whether k splits all of evaluations by kind, within the
// rounding of the standards' file: each rate there is rounded to a
// millionth, so four kinds and their total can differ by a few (#3454).
func byKindKnown(k KindRates, evaluations float64) bool {
	if evaluations <= 0 {
		return k.Total() == 0
	}
	return math.Abs(k.Total()-evaluations) <= 5e-6*math.Max(1, evaluations)
}

// StandardSystemsPrefix names, in a what-if's SystemsByType, the systems
// added by standard: "standard/<name>".
const StandardSystemsPrefix = "standard/"

// WithStandards is a what-if's volume v with systems of standards added:
// byStandard counts them, mix is their summed estimate. The evaluation rate
// per system becomes the mix's and v's systems' together (v's at its own
// rate, else the bench's from costs); their samples are one poll per system
// every ProductionPollSeconds, as the bench basis polls (AtBenchRate); their
// event lines land beside. Pure: v is not changed.
func WithStandards(v Volume, byStandard map[string]int, mix StandardMix, costs SizingCosts) Volume {
	out := AddVolumes(Volume{}, v)
	if mix.Systems <= 0 {
		return out
	}
	base, _ := evaluationRates(v, costs)
	if r, ok := ratesWithStandards(mix, base, systemCount(v)); ok {
		out.Rates = r
	}
	for name, n := range byStandard {
		if n > 0 {
			out.SystemsByType[StandardSystemsPrefix+name] += n
		}
	}
	rest := mix.Load.SamplesPerS
	for _, p := range mix.Polls {
		if !positive(p.PollsPerS) || !positive(p.EverySeconds) {
			continue
		}
		rest -= p.SamplesPerS
		out.Polls = append(out.Polls, PollVolume{Driver: "standards", Task: "estimate/" + p.Transport, State: PollObserved,
			SamplesPerPoll: p.SamplesPerS / p.PollsPerS, PollsPerSecond: p.PollsPerS,
			Transport: p.Transport, EverySeconds: p.EverySeconds, Collector: p.Collector})
	}
	if rest > 1e-9*max(1, mix.Load.SamplesPerS) {
		out.Polls = append(out.Polls, PollVolume{Driver: "standards", Task: "estimate", State: PollObserved,
			SamplesPerPoll: rest * ProductionPollSeconds / float64(mix.Systems),
			PollsPerSecond: PollsAtCadence(mix.Systems, ProductionPollSeconds), EverySeconds: ProductionPollSeconds})
	}
	out.EventLinesPerSecond += nonNegative(mix.Load.EventLinesPerS)
	return out
}

// PricedByStandards is the live volume v, mix.Systems of whose systems are
// built to a standard with an estimate: until this install has measured its
// own evaluation rate, those systems evaluate at their standards' estimate
// and the rest at the bench's rate per system. Their samples are the polls v
// measured already. ok is false, v unchanged, when the install's own rate
// stands or no rate can be blended.
func PricedByStandards(v Volume, mix StandardMix, costs SizingCosts) (Volume, bool) {
	if v.Rates.From == EvaluationsMeasured || mix.Systems <= 0 {
		return v, false
	}
	base, _ := evaluationRates(v, costs)
	r, ok := ratesWithStandards(mix, base, max(systemCount(v)-mix.Systems, 0))
	if !ok {
		return v, false
	}
	out := AddVolumes(Volume{}, v)
	out.Rates = r
	return out, true
}
