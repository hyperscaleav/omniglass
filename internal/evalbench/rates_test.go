package evalbench

import (
	"math"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A unit at its product's rates (#3454) is sampled every Every seconds on
// its phase (its component's) and carries a new value on about Churn of its samples: a
// filler unit between its two values, a component key unit between its two
// healthy levels (never to its fault level by churn), and a churn is marked
// on its samples. The scripted faults still come, unmarked.
func TestStreamChurnsAtTheProductRate(t *testing.T) {
	t.Parallel()
	units := []Unit{
		{Kind: unitFiller, Levels: 2, Series: []int{0}, Every: 10, Churn: 0.5, Healthy: []int{0, 1}, Phase: 3},
		{Kind: unitComponentKey, Levels: 3, Series: []int{1}, Every: 4, Churn: 1, Healthy: []int{0, 2}, Phase: 3},
		{Kind: unitSystemCalc, Levels: 4, Series: []int{2}, Every: 6, Churn: 0.25, Phase: 7},
	}
	cfg := StreamConfig{Seed: 11, Cadence: 30, ChangeEvery: 200, FaultHold: 8}
	s := NewStream(cfg, units, 3)
	s.Prime()
	const secs = 20000
	samples, changes := make([]int, 3), make([]int, 3)
	faults := 0
	for sec := range secs {
		for _, smp := range s.Step(sec) {
			u := units[smp.Unit]
			if u.Phase%u.Every != sec%u.Every {
				t.Fatalf("unit %d sampled at second %d, off its phase %d of %d s", smp.Unit, sec, u.Phase, u.Every)
			}
			samples[smp.Unit]++
			if !smp.Changed {
				continue
			}
			changes[smp.Unit]++
			switch {
			case smp.Unit == 1 && smp.Level == 1:
				faults++
				if smp.Churn {
					t.Fatalf("second %d: a fault marked as a churn", sec)
				}
			case smp.Unit == 1 && smp.Level == 2 && !smp.Churn:
				t.Fatalf("second %d: a move to the healthy level not marked as a churn", sec)
			case smp.Unit == 0 && !smp.Churn:
				t.Fatalf("second %d: a filler change not marked as a churn", sec)
			}
		}
	}
	for i, u := range units {
		if want := secs / u.Every; samples[i] < want || samples[i] > want+1 {
			t.Errorf("unit %d: %d samples, want one every %d s (%d)", i, samples[i], u.Every, want)
		}
	}
	if got := float64(changes[0]) / float64(samples[0]); math.Abs(got-0.5) > 0.05 {
		t.Errorf("filler: %.3f of its samples changed, want about 0.5", got)
	}
	if got := float64(changes[2]) / float64(samples[2]); math.Abs(got-0.25) > 0.04 {
		t.Errorf("calc member: %.3f of its samples changed, want about 0.25", got)
	}
	if faults == 0 || changes[1] < samples[1]/2 {
		t.Errorf("component key: %d faults and %d changes over %d samples; want faults and mostly churn", faults, changes[1], samples[1])
	}
}

// The prime spreads its samples over the span by series, oldest first, so
// a windowed rule's windows come due over the span rather than in one
// second; no second holds much more than its share.
func TestPrimeSpreadsOverTheWindow(t *testing.T) {
	t.Parallel()
	var samples []Sample
	for i := range 3000 {
		samples = append(samples, Sample{Series: i})
	}
	if g := primeGroups(samples, 0); len(g) != 1 || g[0].age != 0 || len(g[0].samples) != 3000 {
		t.Fatalf("no span: %d groups, want one at age 0", len(g))
	}
	gs := primeGroups(samples, 300)
	if len(gs) != 300 {
		t.Fatalf("%d groups, want one a second of the span", len(gs))
	}
	n := 0
	for i, g := range gs {
		if i > 0 && g.age >= gs[i-1].age {
			t.Fatalf("group %d at age %d after %d: want oldest first", i, g.age, gs[i-1].age)
		}
		if len(g.samples) > 11 {
			t.Errorf("age %d holds %d samples, want about 10", g.age, len(g.samples))
		}
		n += len(g.samples)
	}
	if n != 3000 {
		t.Errorf("groups hold %d samples, want 3000", n)
	}
}

// The per-system figures split the shipped rules' evaluations by the
// estimate's kinds (event and calc rules that read no window, and those
// that read one), put the bench's own rules apart and leave the platform's
// keys and rules out, every figure a second a system.
func TestPerSystemSplitsTheShippedRules(t *testing.T) {
	t.Parallel()
	var classes [nKinds][nClasses]classTotals
	var apart [nApart][nKinds][nClasses]int64
	none, short := classIndex(WindowNone), classIndex(WindowShort)
	ce, se := kindIndex(storage.EvalComponentEvent), kindIndex(storage.EvalSystemEvent)
	cc, sc := kindIndex(storage.EvalComponentCalc), kindIndex(storage.EvalSystemCalc)
	classes[ce][none].evaluations = 130 // 30 of them the platform's rules
	apart[apartPlatform][ce][none] = 30
	classes[se][none].evaluations = 20
	classes[cc][none].evaluations = 60 // 50 of them the bench's peak rules
	apart[apartBench][cc][none] = 50
	classes[sc][none].evaluations = 10
	classes[cc][short].evaluations = 40 // all the bench's window rules
	apart[apartBench][cc][short] = 40
	c := &Candidate{Samples: 1100, Changes: 420, EventLines: 10,
		Costs: []KindCost{{Role: RoleEvaluation, Kind: storage.EvalComponentEvent, Transitions: 6}, {Role: RoleLanding, Transitions: 99}}}
	r := runCounts{c: c, classes: classes, apart: apart, platformSamples: 100, platformChanges: 20}
	got := perSystem(r, 10, 10)
	want := &SystemRates{SystemLoad: capacity.SystemLoad{SamplesPerS: 10, ChangesPerS: 4, EventRuleEvalsPerS: 1.2, CalcEvalsPerS: 0.2,
		WindowEvalsPerS: 0, EventLinesPerS: 0.1, EvaluationsByKind: capacity.KindRates{ComponentEvent: 1, SystemEvent: 0.2, ComponentCalc: 0.1, SystemCalc: 0.1},
		TransitionsByKind: capacity.KindRates{ComponentEvent: 0.06}}, BenchRuleEvalsPerS: 0.9, TransitionsPerS: 0.06}
	if *got != *want {
		t.Fatalf("per system %+v, want %+v", *got, *want)
	}
	if perSystem(r, 0, 10) != nil {
		t.Error("a run of no seconds has per-system figures")
	}
}

// A key's poll is its samples a second rounded to a whole second, and its
// churn its changes over its samples at that poll.
func TestEveryAndChurnOfAKey(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		k     capacity.KeyRate
		every int
		churn float64
	}{
		{capacity.KeyRate{SamplesPerS: 1.0 / 30, ChangesPerS: 1.0 / 30}, 30, 1},
		{capacity.KeyRate{SamplesPerS: 1.0 / 300, ChangesPerS: 0.5 / 300}, 300, 0.5},
		{capacity.KeyRate{SamplesPerS: 4.0 / 30, ChangesPerS: 4.0 / 30}, 8, 1},
		{capacity.KeyRate{SamplesPerS: 5, ChangesPerS: 1}, 1, 1},
	} {
		if e, ch := everyOf(c.k), churnOf(c.k); e != c.every || math.Abs(ch-c.churn) > 1e-9 {
			t.Errorf("%+v: every %d churn %v, want %d and %v", c.k, e, ch, c.every, c.churn)
		}
	}
}
