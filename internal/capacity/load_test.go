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
			{Key: "power", DatapointsPerS: 1.0 / 30, ChangesPerS: 1.0 / 60},
			{Key: "temperature", DatapointsPerS: 1.0 / 30},
		}}, Rules: []KeyRule{{Key: "power"}, {Key: "temperature", Window: true}}},
		{Slot: "bar", Product: ProductLoad{Product: "bar", Keys: []KeyRate{{Key: "count", DatapointsPerS: 0.1, ChangesPerS: 0.05}}},
			Rules: []KeyRule{{Key: "count", Calc: true}}},
	}, Rules: []SystemRule{{Name: "no-picture", Reads: []SlotRead{{"display", "power"}, {"camera", "count"}}}}}
}

func TestEstimateStandardCountsEachKindOfWork(t *testing.T) {
	t.Parallel()
	got := EstimateStandard(twoSlotStandard())
	want := SystemLoad{
		DatapointsPerS: 1.0/30 + 1.0/30 + 0.1,
		ChangesPerS:    1.0/60 + 0.05,
		// the power rule and the system rule's power read, each on a change
		EventRuleEvalsPerS: 2.0 / 60,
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
	// A rule on a key no product reports, or a slot left empty, costs nothing.
	s := twoSlotStandard()
	s.Slots[0].Rules = append(s.Slots[0].Rules, KeyRule{Key: "absent"})
	if g := EstimateStandard(s); g != got {
		t.Errorf("a rule on an unreported key changed the estimate: %+v", g)
	}
}

func TestLoadCostPricesEachKindAndNamesTheMissing(t *testing.T) {
	t.Parallel()
	load := SystemLoad{DatapointsPerS: 100, ChangesPerS: 10, EventLinesPerS: 5}
	costs := []WorkCost{
		{Kind: WorkDatapoint, Millicores: 0.5, DBMs: 0.1, State: Calibrated},
		{Kind: WorkChange, Millicores: 2, DBMs: 1, State: Calibrated},
		{Kind: WorkEventLine, State: Missing},
		{Kind: WorkWindowEval, Millicores: 99, State: Calibrated},
	}
	cores, db, miss := LoadCost(load, costs)
	if !near(cores, (100*0.5+10*2)/1000.0) || !near(db, (100*0.1+10*1)/1000.0) {
		t.Errorf("cores %v, database seconds %v", cores, db)
	}
	// The event lines' cost is missing; window evaluations are not made, so
	// their cost is not needed.
	if !slices.Equal(miss, []string{"work:" + WorkEventLine}) {
		t.Errorf("missing %v, want the event line alone", miss)
	}
}

func TestMixLoadSumsAMix(t *testing.T) {
	t.Parallel()
	one := EstimateStandard(twoSlotStandard())
	known := []StandardLoad{{Name: "two-slot", Load: one}, {Name: "bare", Load: SystemLoad{DatapointsPerS: 9}}}
	own := []StandardLoad{{Name: "bare", Load: SystemLoad{DatapointsPerS: 1}}}
	got, n, err := MixLoad(map[string]int{"two-slot": 200, "bare": 30}, known, own)
	if err != nil || n != 230 {
		t.Fatalf("%d systems, %v", n, err)
	}
	// The operator's own estimate of bare wins over the shipped one.
	if want := one.Scale(200).Add(SystemLoad{DatapointsPerS: 30}); !near(got.DatapointsPerS, want.DatapointsPerS) || !near(got.ChangesPerS, want.ChangesPerS) {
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
	f := StandardLoadFile{GeneratedBy: StandardLoadsGeneratedBy, Scenario: "s", Standards: []StandardLoad{{Name: "a", Reference: true, Slots: 2, Load: SystemLoad{DatapointsPerS: 1}}}}
	b, err := f.JSON()
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseStandardLoads(b)
	if err != nil || len(got.Standards) != 1 || got.Standards[0].Load.DatapointsPerS != 1 {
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

// With a load from rates, the model prices the evaluation queue by the
// server's cores the work takes and the database by its time, and a missing
// kind leaves both uncalibrated, named.
func TestModelPricesALoadByTheWorkCosts(t *testing.T) {
	t.Parallel()
	costs := fullCosts()
	costs.Work = []WorkCost{
		{Kind: WorkDatapoint, Millicores: 1, DBMs: 0.5, State: Calibrated},
		{Kind: WorkChange, Millicores: 4, DBMs: 2, State: Calibrated},
	}
	load := SystemLoad{DatapointsPerS: 2000, ChangesPerS: 500}
	v := Volume{SystemsByType: map[string]int{"any": 100}, Load: &load}
	f := Model(v, costs, deployment(), nil)
	// (2000 x 1 + 500 x 4) millicores = 4 cores over 8 evaluators.
	if e := q(f, QueueEvaluation); !e.Calibrated || !near(e.Forecast, 0.5) {
		t.Errorf("evaluation %+v, want 0.5", e)
	}
	// (2000 x 0.5 + 500 x 2) ms = 2 database seconds a second over 4.
	if d := q(f, QueueDatabasePool); !d.Calibrated || !near(d.Forecast, 0.5) {
		t.Errorf("database %+v, want 0.5", d)
	}
	load.EventLinesPerS = 1
	f = Model(v, costs, deployment(), nil)
	if q(f, QueueEvaluation).Calibrated || !slices.Contains(f.NotYetCalibrated, "work:"+WorkEventLine) {
		t.Errorf("a load with an unpriced kind: evaluation %+v, not calibrated %v", q(f, QueueEvaluation), f.NotYetCalibrated)
	}
	// What-if sums the loads.
	w := WhatIf(Volume{Load: &SystemLoad{ChangesPerS: 1}}, Volume{Load: &SystemLoad{ChangesPerS: 2}}, costs, deployment(), nil)
	if w.Queues == nil {
		t.Fatal("no queues")
	}
	if got := AddVolumes(Volume{Load: &SystemLoad{ChangesPerS: 1}}, Volume{Load: &SystemLoad{ChangesPerS: 2}}).Load; got == nil || got.ChangesPerS != 3 {
		t.Errorf("summed load %+v", got)
	}
}

// The work rows read from the file: a kind is calibrated only when both its
// figures are.
func TestWorkCostsFromTheFile(t *testing.T) {
	t.Parallel()
	cal := Figure{Value: 2, State: Calibrated, Source: "s", Run: "r"}
	c := ClassCosts{Work: []WorkRow{{Kind: WorkChange, Millicores: cal, DBMs: cal}, {Kind: WorkEventLine, Millicores: cal, DBMs: Figure{State: Missing}}}}
	got := c.WorkCosts()
	if len(got) != 2 || got[0].State != Calibrated || got[0].Millicores != 2 || got[1].State != Missing || got[1].Millicores != 0 {
		t.Errorf("work costs %+v", got)
	}
	f := UnitCostFile{GeneratedBy: UnitCostsGeneratedBy, Classes: []ClassCosts{{Host: HostRecord{Name: "h"}, Work: []WorkRow{{Kind: WorkChange, Millicores: Figure{Value: 1, State: Missing}, DBMs: cal}}}}}
	b, _ := f.JSON()
	if _, err := ParseUnitCosts(b); err == nil {
		t.Error("a missing work figure with a value parsed")
	}
	if s := SizingFromFile(UnitCostFile{Classes: []ClassCosts{c}}); len(s.Work) != 2 {
		t.Errorf("sizing costs carry %d work rows, want 2", len(s.Work))
	}
}

// Beside a load, the share of the polls' samples the load does not cover is
// priced per sample, as the model prices samples with no load.
func TestModelPricesTheSystemsALoadDoesNotCover(t *testing.T) {
	t.Parallel()
	costs := fullCosts()
	costs.Work = []WorkCost{{Kind: WorkChange, Millicores: 4, DBMs: 2, State: Calibrated}}
	load := SystemLoad{ChangesPerS: 500}
	// 8000 samples a second from the polls; half of them priced per sample at
	// 0.5 millicores each (the mean evaluation row): 2 cores, plus the load's
	// 2 cores, over 8 evaluators.
	v := Volume{Polls: []PollVolume{{Driver: "d", Task: "t", SamplesPerPoll: 80, PollsPerSecond: 100, State: PollObserved}}, Load: &load, SampleShare: 0.5}
	if e := q(Model(v, costs, deployment(), nil), QueueEvaluation); !e.Calibrated || !near(e.Forecast, 0.5) {
		t.Errorf("evaluation %+v, want (2 + 2) / 8 = 0.5", e)
	}
	v.SampleShare = 0
	if e := q(Model(v, costs, deployment(), nil), QueueEvaluation); !near(e.Forecast, 0.25) {
		t.Errorf("evaluation %+v with the load covering every system, want 0.25", e)
	}
}
