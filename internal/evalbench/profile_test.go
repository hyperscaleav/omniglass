package evalbench

import (
	"encoding/json"
	"strings"
	"testing"
)

// The base profile changes nothing: a stream settled from it lands the same
// samples as the stream did before the dials (the hashes were taken from the
// code before #3391), so a run with no dial set leaves the same digest.
func TestBaseProfileKeepsTheStream(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		cfg  StreamConfig
		want string
	}{
		{StreamConfig{Seed: 3340, Cadence: 30, ChangeEvery: 600, FaultHold: 60}, "87c8430f3c41a0e42d4fbebca27e671a11c32f8f980c388149c542c1106d6b70"},
		{StreamConfig{Seed: 7, Cadence: 3, ChangeEvery: 6, FaultHold: 6}, "57d5737a89e98359294492bda83cc5dfb89bf01fcbfb66faee3f890a18122ba7"},
	} {
		for _, p := range []LoadProfile{{}, {ChangeEvery: c.cfg.ChangeEvery, Cadence: c.cfg.Cadence, RulesPerKey: 1}} {
			_, s := settle(p, c.cfg, 600)
			if got := streamHash(s, 3000); got != c.want {
				t.Errorf("profile %+v over %+v: stream %s, want the stream from before the dials %s", p, c.cfg, got, c.want)
			}
		}
	}
	if BaseProfile().seeds() {
		t.Error("the base profile seeds rows the fleet does not hold")
	}
	p, s := settle(LoadProfile{}, DefaultConfig().Stream, 600)
	if p != BaseProfile() || s != DefaultConfig().Stream {
		t.Errorf("the default config settles to %+v, stream %+v; want the base profile and the stream as it was", p, s)
	}
	_, s = settle(LoadProfile{}, StreamConfig{Seed: 1, Cadence: 30, ChangeEvery: 600}, 600)
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "burst") {
		t.Errorf("a stream with no burst reports one: %s", b)
	}
}

// A profile's change and sample times override the stream's, and its burst
// lands halfway through the stream.
func TestSettleSetsTheStreamFromTheProfile(t *testing.T) {
	t.Parallel()
	p, s := settle(LoadProfile{ChangeEvery: 60, Cadence: 10, Burst: 0.5}, StreamConfig{Seed: 1, Cadence: 30, ChangeEvery: 600}, 300)
	if s.ChangeEvery != 60 || s.Cadence != 10 || s.BurstShare != 0.5 || s.BurstUnits != 0 || s.BurstAt != 150 || p.RulesPerKey != 1 {
		t.Fatalf("settled %+v, stream %+v; want the profile's times, rules per key 1 and the burst at 150 s", p, s)
	}
}

func TestDialValuesRoundTrip(t *testing.T) {
	t.Parallel()
	for _, d := range Dials() {
		base, err := BaseProfile().Value(d)
		if err != nil {
			t.Fatal(err)
		}
		v := base + 1
		if lowerIsHeavier(d) {
			v = base / 2
		}
		if d == DialWindowShare || d == DialBurst {
			v = 0.25
		}
		p, err := BaseProfile().With(d, v)
		if err != nil {
			t.Fatalf("%s=%v: %v", d, v, err)
		}
		if got, _ := p.Value(d); got != v {
			t.Errorf("%s set to %v reads %v", d, v, got)
		}
		for _, o := range Dials() {
			if o == d {
				continue
			}
			a, _ := p.Value(o)
			b, _ := BaseProfile().Value(o)
			if a != b {
				t.Errorf("setting %s moved %s from %v to %v", d, o, b, a)
			}
		}
	}
	if _, err := BaseProfile().With(DialRulesPerKey, 1.5); err == nil {
		t.Error("rules per key took a fraction")
	}
	if _, err := BaseProfile().With("speed", 1); err == nil {
		t.Error("an unknown dial was taken")
	}
	if _, err := BaseProfile().With(DialBurst, 2); err == nil {
		t.Error("a burst share over 1 was taken")
	}
}

func TestParseDialSteps(t *testing.T) {
	t.Parallel()
	d, v, err := ParseDialSteps("rules_per_key=1, 2,4")
	if err != nil || d != DialRulesPerKey || len(v) != 3 || v[2] != 4 {
		t.Fatalf("got %s %v %v", d, v, err)
	}
	if _, v, err := ParseDialSteps("change_every=600,300,60"); err != nil || v[2] != 60 {
		t.Fatalf("falling change times: %v %v", v, err)
	}
	for _, bad := range []string{"rules_per_key", "rules_per_key=", "nope=1,2", "rules_per_key=2,1", "change_every=60,300", "window_share=0.5,2", "events=1,x"} {
		if _, _, err := ParseDialSteps(bad); err == nil {
			t.Errorf("%q was taken", bad)
		}
	}
}

// A burst sized as a share faults that share of the faultable units in its
// one second, off their phases, each sampled in that second; the second
// before and after move only what their phases would.
func TestBurstMovesItsShareInOneSecond(t *testing.T) {
	t.Parallel()
	units := make([]Unit, 40)
	for i := range units {
		units[i] = Unit{Kind: unitComponentKey, Levels: 2, Series: []int{i}}
	}
	// No scripted change but the burst: a change every 10^6 s.
	cfg := StreamConfig{Seed: 5, Cadence: 30, ChangeEvery: 1_000_000, FaultHold: 60, BurstShare: 0.25, BurstAt: 100}
	s := NewStream(cfg, units, len(units))
	s.Prime()
	for sec := range 100 {
		for _, x := range s.Step(sec) {
			if x.Changed {
				t.Fatalf("second %d: unit %d changed before the burst", sec, x.Unit)
			}
		}
	}
	changed := 0
	for _, x := range s.Step(100) {
		if x.Changed {
			changed++
			if s.Level(x.Unit) != 1 {
				t.Errorf("burst unit %d at level %d, want faulted", x.Unit, s.Level(x.Unit))
			}
		}
	}
	if changed != 10 {
		t.Fatalf("the burst changed %d of 40 units, want a quarter, 10", changed)
	}
	for _, x := range s.Step(101) {
		if x.Changed {
			t.Errorf("second 101: unit %d changed after the burst", x.Unit)
		}
	}
	// With no burst the same stream moves nothing at second 100.
	cfg.BurstShare = 0
	q := NewStream(cfg, units, len(units))
	q.Prime()
	for sec := range 101 {
		for _, x := range q.Step(sec) {
			if x.Changed {
				t.Fatalf("no burst, yet unit %d changed at %d", x.Unit, sec)
			}
		}
	}
}

// Each device lands exactly its lines a minute, spread over the minute.
func TestEventLinesLandTheirRate(t *testing.T) {
	t.Parallel()
	for _, per := range []int{0, 1, 7, 60, 150} {
		for d := range 5 {
			total, most := 0, 0
			for sec := range 600 {
				n := EventLines(d, sec, per)
				total += n
				most = max(most, n)
			}
			if total != per*10 {
				t.Errorf("device %d at %d a minute landed %d lines in 10 minutes, want %d", d, per, total, per*10)
			}
			if want := (per + 59) / 60; most > want {
				t.Errorf("device %d at %d a minute landed %d in one second, want at most %d", d, per, most, want)
			}
		}
	}
}

// A run over a dial holds the fleet and steps the one dial, the others at
// the run's profile; a run over sizes steps the fleet at the run's profile.
func TestCapacityPlanStepsOneDial(t *testing.T) {
	t.Parallel()
	cfg := DefaultConfig()
	cfg.Load = BaseProfile()
	cfg.Load.EventsPerMinute = 2
	cfg.CapacityDial, cfg.CapacityDialSteps = DialRulesPerKey, []float64{1, 2, 4}
	plan, err := capacityPlan(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan) != 3 {
		t.Fatalf("%d steps, want 3", len(plan))
	}
	for i, st := range plan {
		if st.systems != 3000 || st.value != cfg.CapacityDialSteps[i] || st.load.RulesPerKey != int(st.value) || st.load.EventsPerMinute != 2 || st.load.ChangeEvery != 600 {
			t.Errorf("step %d: %+v, want 3,000 systems, rules per key %v, the rest at the run's profile", i, st, st.value)
		}
	}
	cfg.CapacityDial, cfg.CapacityDialSteps = "", nil
	cfg.CapacitySteps = []int{3000, 6000}
	plan, err = capacityPlan(cfg)
	if err != nil || len(plan) != 2 || plan[1].systems != 6000 || plan[1].load != cfg.Load {
		t.Fatalf("plan over sizes: %+v %v", plan, err)
	}
	// Over a dial, the held value is the heaviest step that held before the
	// first that did not.
	res := &CapacityResult{Dial: DialEvents, Steps: []CapacityStep{{Value: 0, Held: true}, {Value: 60, Held: true}, {Value: 600, Verdict: "sweep lagged"}}}
	finishCapacity(res, cfg, map[int]Candidate{})
	if res.HeldValue == nil || *res.HeldValue != 60 || res.Next == nil || res.Next.Value != 600 {
		t.Errorf("held %v, bottleneck %+v; want 60 held and the bottleneck at 600", res.HeldValue, res.Next)
	}
}
