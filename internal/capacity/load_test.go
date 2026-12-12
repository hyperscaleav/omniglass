package capacity

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// twoSlotStandard is a display and a bar: the display reports power (a
// change a minute) and temperature (sampled, never changing), the bar reports
// a count; a component event rule on power, a windowed one on temperature, a
// calc rule on the count, and a system event rule reading power on the
// display slot and the count on a slot the standard does not fill.
func twoSlotStandard() StandardShape {
	return StandardShape{Name: "two-slot", Slots: []SlotFill{
		{Slot: "display", Product: ProductLoad{Product: "panel", EventLinesPerS: 0.1, Keys: []KeyRate{
			{Key: "power", SamplesPerS: 1.0 / 30, ChangesPerS: 1.0 / 60},
			{Key: "temperature", SamplesPerS: 1.0 / 30},
		}}, Rules: []KeyRule{{Key: "power"}, {Key: "temperature", Window: true}}},
		{Slot: "bar", Product: ProductLoad{Product: "bar", Keys: []KeyRate{{Key: "count", SamplesPerS: 0.1, ChangesPerS: 0.05}}},
			Rules: []KeyRule{{Key: "count", Calc: true}}},
	}, Rules: []SystemRule{{Name: "no-picture", Reads: []SlotRead{{"display", "power"}, {"camera", "count"}}}}}
}

func TestEstimateStandardCountsEachKindOfWork(t *testing.T) {
	t.Parallel()
	got := EstimateStandard(twoSlotStandard())
	want := SystemLoad{
		SamplesPerS: 1.0/30 + 1.0/30 + 0.1,
		ChangesPerS: 1.0/60 + 0.05,
		// the power rule on a change; the system rule reads a slot the
		// standard leaves empty, so it has no fill and the engine evaluates
		// nothing (#3454)
		EventRuleEvalsPerS: 1.0 / 60,
		CalcEvalsPerS:      0.05,
		// the windowed rule on every temperature sample
		WindowEvalsPerS: 1.0 / 30,
		EventLinesPerS:  0.1,
	}
	for _, k := range WorkKinds() {
		if !near(got.rate(k), want.rate(k)) {
			t.Errorf("%s: %v, want %v", k, got.rate(k), want.rate(k))
		}
	}
	// The same evaluations by kind: the power rule and the windowed one are
	// a component's event rules; the system rule, with no fill, adds none.
	wantKind := KindRates{ComponentEvent: 1.0/60 + 1.0/30, ComponentCalc: 0.05}
	for _, k := range RuleKinds() {
		if !near(got.EvaluationsByKind.Of(k), wantKind.Of(k)) {
			t.Errorf("%s evaluations: %v, want %v", k, got.EvaluationsByKind.Of(k), wantKind.Of(k))
		}
	}
	if !near(got.EvaluationsByKind.Total(), got.Evaluations()) {
		t.Errorf("by kind %v, all %v", got.EvaluationsByKind.Total(), got.Evaluations())
	}
	// The engine marks a system once for a change of any key its event rules
	// read, then evaluates every one of them (#3454), and a slot's keys
	// polled together mark it at the rate of its fastest-changing key. Only
	// too-hot has a fill, so a mark costs one evaluation.
	two := twoSlotStandard()
	two.Slots[0].Product.Keys[1].ChangesPerS = 1.0 / 120
	two.Rules = append(two.Rules, SystemRule{Name: "too-hot", Reads: []SlotRead{{"display", "temperature"}, {"bar", "count"}}})
	if g, w := EstimateStandard(two).EventRuleEvalsPerS, 1.0/60+(1.0/60+0.05); !near(g, w) {
		t.Errorf("two system rules: %v event rule evaluations a second, want %v", g, w)
	}
	// A rule on a key no product reports, or a slot left empty, costs nothing.
	s := twoSlotStandard()
	s.Slots[0].Rules = append(s.Slots[0].Rules, KeyRule{Key: "absent"})
	if g := EstimateStandard(s); g != got {
		t.Errorf("a rule on an unreported key changed the estimate: %+v", g)
	}
}

// A slot filled twice (a quorum of two) marks its system on a change of
// either member, and the engine evaluates a rule once per fill, one for each
// pick of a member from every slot it reads (#3454): two displays and a
// controller, one rule on the displays and one on both, is four evaluations
// a mark.
func TestEstimateStandardCountsEachCopyAndEachFill(t *testing.T) {
	t.Parallel()
	display := ProductLoad{Product: "panel", Keys: []KeyRate{{Key: "power", SamplesPerS: 1.0 / 30, ChangesPerS: 1.0 / 60}}}
	s := StandardShape{Name: "two-displays", Slots: []SlotFill{
		{Slot: "display", Product: display},
		{Slot: "display#2", Product: display},
		{Slot: "ctl", Product: ProductLoad{Product: "ctl", Keys: []KeyRate{{Key: "source", SamplesPerS: 0.1, ChangesPerS: 0.1}}}},
	}, Rules: []SystemRule{
		{Name: "no-picture", Reads: []SlotRead{{"display", "power"}}},
		{Name: "routing", Reads: []SlotRead{{"ctl", "source"}, {"display", "power"}}},
	}}
	marks, fills := 2.0/60+0.1, 2.0+2.0
	if g, w := EstimateStandard(s).EvaluationsByKind.SystemEvent, fills*marks; !near(g, w) {
		t.Errorf("%v system event evaluations a second, want %v", g, w)
	}
}

// A system rule that reads a window is named by its slot, as an operator
// writes it; each copy of that slot samples on its own, so each copy counts.
func TestEstimateStandardCountsAWindowOnEachCopy(t *testing.T) {
	t.Parallel()
	display := ProductLoad{Product: "panel", Keys: []KeyRate{{Key: "power", SamplesPerS: 1.0 / 30, ChangesPerS: 1.0 / 60}}}
	s := StandardShape{Name: "two-displays", Slots: []SlotFill{
		{Slot: "display", Product: display},
		{Slot: "display#2", Product: display},
	}, Rules: []SystemRule{{Name: "warming", Window: true, Reads: []SlotRead{{"display", "power"}}}}}
	if g, w := EstimateStandard(s).WindowEvalsPerS, 2.0/30; !near(g, w) {
		t.Errorf("%v window evaluations a second, want %v", g, w)
	}
}

func TestMixLoadSumsAMix(t *testing.T) {
	t.Parallel()
	one := EstimateStandard(twoSlotStandard())
	known := []StandardLoad{{Name: "two-slot", Load: one}, {Name: "bare", Load: SystemLoad{SamplesPerS: 9}}}
	own := []StandardLoad{{Name: "bare", Load: SystemLoad{SamplesPerS: 1}}}
	got, n, err := MixLoad(map[string]int{"two-slot": 200, "bare": 30}, known, own)
	if err != nil || n != 230 {
		t.Fatalf("%d systems, %v", n, err)
	}
	// The operator's own estimate of bare wins over the shipped one.
	if want := one.Scale(200).Add(SystemLoad{SamplesPerS: 30}); !near(got.SamplesPerS, want.SamplesPerS) || !near(got.ChangesPerS, want.ChangesPerS) {
		t.Errorf("mix %+v, want %+v", got, want)
	}
	if _, _, err := MixLoad(map[string]int{"nope": 1}, known, nil); !errors.Is(err, ErrUnknownStandard) || !strings.Contains(err.Error(), "nope") {
		t.Errorf("an unknown standard: %v", err)
	}
	if _, _, err := MixLoad(map[string]int{"bare": -1}, known, nil); err == nil {
		t.Error("a negative count was taken")
	}
	if _, _, err := MixLoad(map[string]int{"x": 1}, nil, []StandardLoad{{Name: "x", Load: SystemLoad{ChangesPerS: -1}}}); err == nil {
		t.Error("a negative rate was taken")
	}
}

func TestParseStandardLoads(t *testing.T) {
	t.Parallel()
	f := StandardLoadFile{GeneratedBy: StandardLoadsGeneratedBy, Scenario: "s", Standards: []StandardLoad{{Name: "a", Reference: true, Slots: 2, Load: SystemLoad{SamplesPerS: 1}}}}
	b, err := f.JSON()
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseStandardLoads(b)
	if err != nil || len(got.Standards) != 1 || got.Standards[0].Load.SamplesPerS != 1 {
		t.Fatalf("%+v %v", got, err)
	}
	f.Standards = append(f.Standards, f.Standards[0])
	b, _ = f.JSON()
	if _, err := ParseStandardLoads(b); err == nil {
		t.Error("a standard named twice parsed")
	}
	if _, err := ParseStandardLoads([]byte(`{"standards":[],"extra":1}`)); err == nil {
		t.Error("an unknown field parsed")
	}
}

func TestSlopeOfReadsTheCostOfOneMore(t *testing.T) {
	t.Parallel()
	if v, ok := SlopeOf([]RatePoint{{0, 400}, {100, 600}, {200, 800}}); !ok || !near(v, 2) {
		t.Errorf("slope %v %v, want 2", v, ok)
	}
	for _, bad := range [][]RatePoint{nil, {{1, 1}}, {{5, 1}, {5, 9}}, {{0, 10}, {100, 5}}} {
		if _, ok := SlopeOf(bad); ok {
			t.Errorf("%v read a slope", bad)
		}
	}
	if !Within(110, 100, 0.25) || Within(130, 100, 0.25) || !Within(0, 0, 0.1) {
		t.Error("Within")
	}
}

// A mix of standards is priced on the model's one path: its estimate
// becomes the volume's evaluation rate per system, its samples a poll and its
// lines landed beside them, so a fleet of it forecasts exactly as the same
// rates read from the bench would.
func TestWithStandardsPricesTheMixAsAnyFleet(t *testing.T) {
	t.Parallel()
	costs := fullCosts()
	mix := StandardMix{Systems: 100, Load: SystemLoad{SamplesPerS: 20, EventRuleEvalsPerS: 1, CalcEvalsPerS: 0.5, WindowEvalsPerS: 0.5, EventLinesPerS: 2}}
	v := WithStandards(Volume{}, map[string]int{"a": 100}, mix, costs)
	if v.Rates.From != EvaluationsStandard || !near(v.Rates.PerSystem, 0.02) || !near(v.Rates.CalcPerSystem, 0.005) {
		t.Errorf("rates %+v, want 2 evaluations a second over 100 systems, 0.5 of them calc", v.Rates)
	}
	if v.SystemsByType[StandardSystemsPrefix+"a"] != 100 || !near(v.EventLinesPerSecond, 2) {
		t.Errorf("volume %+v, want the 100 systems and their 2 lines a second", v)
	}
	samples := 0.0
	for _, p := range v.Polls {
		s, _ := p.SamplesPerSecond()
		samples += s
	}
	if !near(samples, 20) {
		t.Errorf("samples %v a second, want the estimate's 20", samples)
	}
	f := Model(v, costs, deployment(), nil)
	if !near(f.EvaluationsPerSecond, 2) || f.EvaluationsLabel != StandardRateLabel {
		t.Errorf("evaluations %v (%s), want the estimate's 2", f.EvaluationsPerSecond, f.EvaluationsLabel)
	}
	// The same rates read as the bench's give the same evaluation forecast.
	bench := AddVolumes(Volume{}, v)
	bench.Rates.From = EvaluationsBench
	if a, b := q(f, QueueEvaluation), q(Model(bench, costs, deployment(), nil), QueueEvaluation); !a.Calibrated || !near(a.Forecast, b.Forecast) {
		t.Errorf("evaluation %+v from the standards, %+v from the same rates as the bench's; want one model", a, b)
	}
	// Systems by type beside the mix evaluate at the bench's rate.
	costs.Rates = EvaluationRates{PerSystem: 0.01, From: EvaluationsBench}
	typed := Volume{SystemsByType: map[string]int{"any": 100}}
	if r := WithStandards(typed, map[string]int{"a": 100}, mix, costs).Rates; !near(r.PerSystem, (2+0.01*100)/200) {
		t.Errorf("blended rate %+v, want (2 + 1) / 200", r)
	}
	// With no rate known for them, the rate is left as it was.
	costs.Rates = EvaluationRates{}
	if r := WithStandards(typed, map[string]int{"a": 100}, mix, costs).Rates; r.Known() {
		t.Errorf("rate %+v with the typed systems' unknown, want none claimed", r)
	}
}

// Event lines land through ingest beside the samples: at the events dial's
// cost a line when the table has one, else as a landed sample, marked
// estimated.
func TestEventLinesLandThroughIngest(t *testing.T) {
	t.Parallel()
	costs := fullCosts()
	v := vol(100, 10, 12)
	base := Model(v, costs, deployment(), nil)
	v.EventLinesPerSecond = 500
	f := Model(v, costs, deployment(), nil)
	// 500 more items a second at 0.2 ms each, over 4 slots.
	if got, want := q(f, QueueIngest).Forecast-q(base, QueueIngest).Forecast, 500*0.0002/4; !near(got, want) {
		t.Errorf("ingest rose %v, want %v", got, want)
	}
	if !slices.Contains(f.Estimated, EventLineKind) {
		t.Errorf("estimated %v, want the event line priced as a sample, marked", f.Estimated)
	}
	costs.Operations = append(costs.Operations, op(EventLineKind, 1))
	costs.Database.EventLineDBMs, costs.Database.EventLineMeasured = 2, true
	g := Model(v, costs, deployment(), nil)
	if slices.Contains(g.Estimated, EventLineKind) || !near(g.ServerCPUCores-f.ServerCPUCores, 500*(0.001-0.0002)) {
		t.Errorf("with a line's own cost: cores %v (was %v), estimated %v", g.ServerCPUCores, f.ServerCPUCores, g.Estimated)
	}
	if !near(g.DatabaseSecondsPerSecond-f.DatabaseSecondsPerSecond, 500*(2-0.05)/1000) {
		t.Errorf("database %v (was %v), want a line's 2 ms in place of a sample's 0.05", g.DatabaseSecondsPerSecond, f.DatabaseSecondsPerSecond)
	}
	if AddVolumes(Volume{EventLinesPerSecond: 1}, Volume{EventLinesPerSecond: 2}).EventLinesPerSecond != 3 {
		t.Error("the sum of two volumes lost their lines")
	}
}

// On a live install a system's standard prices it until the install has
// measured its own rate; the rest evaluate at the bench's rate.
func TestPricedByStandardsYieldsToTheMeasuredRate(t *testing.T) {
	t.Parallel()
	costs := fullCosts()
	costs.Rates = EvaluationRates{PerSystem: 0.01, From: EvaluationsBench}
	mix := StandardMix{Systems: 2, Load: SystemLoad{EventRuleEvalsPerS: 0.5}}
	live := Volume{SystemsByType: map[string]int{"": 3}}
	got, ok := PricedByStandards(live, mix, costs)
	if !ok || got.Rates.From != EvaluationsStandard || !near(got.Rates.PerSystem, (0.5+0.01)/3) {
		t.Errorf("rates %+v (%v), want (0.5 + 0.01) / 3 from the standards", got.Rates, ok)
	}
	live.Rates = EvaluationRates{PerSystem: 1, From: EvaluationsMeasured}
	if got, ok := PricedByStandards(live, mix, costs); ok || got.Rates.From != EvaluationsMeasured {
		t.Errorf("rates %+v (%v), want the install's own measured rate to stand", got.Rates, ok)
	}
}

func TestTransitionsReadAtTheBenchsShare(t *testing.T) {
	t.Parallel()
	// The system rule reads the display alone, so it has a fill to evaluate.
	two := twoSlotStandard()
	two.Rules[0].Reads = []SlotRead{{"display", "power"}}
	l := EstimateStandard(two)
	if l.TransitionsFrom != "" || l.TransitionsByKind.Total() != 0 {
		t.Fatalf("a standard's facts say no transitions: %+v", l.TransitionsByKind)
	}
	s := l.WithTransitionShare(KindRates{ComponentEvent: 0.5, SystemEvent: 0.25, ComponentCalc: 9})
	want := KindRates{ComponentEvent: 0.5 * (1.0/60 + 1.0/30), SystemEvent: 0.25 / 60}
	for _, k := range RuleKinds() {
		if !near(s.TransitionsByKind.Of(k), want.Of(k)) {
			t.Errorf("%s transitions %v, want %v", k, s.TransitionsByKind.Of(k), want.Of(k))
		}
	}
	if s.TransitionsFrom != TransitionsBenchShare {
		t.Errorf("from %q", s.TransitionsFrom)
	}
	// Summed over a mix, the share stays marked; a load with no event
	// rules has none to know and does not unmark it.
	sum := SystemLoad{}.Add(s.Scale(2)).Add(SystemLoad{SamplesPerS: 1})
	if sum.TransitionsFrom != TransitionsBenchShare || !near(sum.TransitionsByKind.Total(), 2*want.Total()) {
		t.Errorf("summed: %+v from %q", sum.TransitionsByKind, sum.TransitionsFrom)
	}
	// One part with event rules and no transitions known: the sum knows none.
	if u := s.Add(l); u.TransitionsFrom != "" {
		t.Errorf("a sum with an unknown part is from %q", u.TransitionsFrom)
	}
}

func TestStandardRatesCarryTheKindsAndTransitions(t *testing.T) {
	t.Parallel()
	l := EstimateStandard(twoSlotStandard()).WithTransitionShare(KindRates{ComponentEvent: 0.5, SystemEvent: 0.5})
	mix := StandardMix{Systems: 10, Load: l.Scale(10)}
	others := EvaluationRates{PerSystem: 0.01, ByKind: KindRates{SystemCalc: 0.01}, From: EvaluationsBench,
		TransitionsFrom: TransitionsBench}
	r, ok := ratesWithStandards(mix, others, 10)
	if !ok {
		t.Fatal("no rate")
	}
	want := l.EvaluationsByKind.Add(KindRates{SystemCalc: 0.01}).Scale(0.5)
	for _, k := range RuleKinds() {
		if !near(r.ByKind.Of(k), want.Of(k)) {
			t.Errorf("%s: %v a system, want %v", k, r.ByKind.Of(k), want.Of(k))
		}
	}
	if !near(r.ByKind.Total(), r.PerSystem) {
		t.Errorf("by kind %v, all %v", r.ByKind.Total(), r.PerSystem)
	}
	if !near(r.TransitionsByKind.Total(), l.TransitionsByKind.Total()/2) || r.TransitionsFrom != TransitionsBenchShare {
		t.Errorf("transitions %+v from %q", r.TransitionsByKind, r.TransitionsFrom)
	}
	// The others with no split by kind: the blend has none either.
	others.ByKind = KindRates{}
	if r, _ := ratesWithStandards(mix, others, 10); r.ByKind.Total() != 0 {
		t.Errorf("a blend with a part not split: %+v", r.ByKind)
	}
}

// A load counted on the bench and one read at the bench's share both know
// their transitions: the sum adds them, marked as the share, the weaker of
// the two (#3454). One that does not know its own still leaves the sum
// not knowing.
func TestAddKeepsTransitionsKnownBothWays(t *testing.T) {
	ev := KindRates{ComponentEvent: 1}
	a := SystemLoad{EventRuleEvalsPerS: 1, EvaluationsByKind: ev, TransitionsByKind: KindRates{ComponentEvent: 0.1}, TransitionsFrom: TransitionsBench}
	b := SystemLoad{EventRuleEvalsPerS: 1, EvaluationsByKind: ev, TransitionsByKind: KindRates{ComponentEvent: 0.5}, TransitionsFrom: TransitionsBenchShare}
	s := a.Add(b)
	if s.TransitionsByKind != (KindRates{ComponentEvent: 0.6}) || s.TransitionsFrom != TransitionsBenchShare {
		t.Errorf("sum %+v from %q, want 0.6 from the share", s.TransitionsByKind, s.TransitionsFrom)
	}
	u := SystemLoad{EventRuleEvalsPerS: 1, EvaluationsByKind: ev}
	if s := a.Add(u); s.TransitionsFrom != "" || s.TransitionsByKind != (KindRates{}) {
		t.Errorf("with an unknown part %+v from %q, want unknown", s.TransitionsByKind, s.TransitionsFrom)
	}
}

// A load's rates are rounded to a millionth each (the standards' file), so
// its kinds can miss its total by a millionth a part: still the whole of it
// (#3454). The training room's 0.053535 + 0.333333 + 0.033333 is 0.420201
// against 0.420202.
func TestByKindKnownAllowsTheFilesRounding(t *testing.T) {
	k := KindRates{ComponentEvent: 0.053535, SystemEvent: 0.333333, SystemCalc: 0.033333}
	if !byKindKnown(k, 0.420202) {
		t.Error("the kinds, rounded a millionth each, did not split the rate")
	}
	if byKindKnown(k, 0.4203) {
		t.Error("kinds a ten-thousandth short split the rate")
	}
}
