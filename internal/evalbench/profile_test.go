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
	if p != BaseProfile() || s.Burst != 0 || s.BurstAt != 0 {
		t.Errorf("the default config settles to %+v, stream %+v; want the base profile and no burst", p, s)
	}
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
	if s.ChangeEvery != 60 || s.Cadence != 10 || s.Burst != 0.5 || s.BurstAt != 150 || p.RulesPerKey != 1 {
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
