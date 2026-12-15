package capacity

import "testing"

func liveFleet() Volume {
	return Volume{
		SystemsByType: map[string]int{"classroom": 2},
		Standards:     3, Drivers: 4,
		Polls: []PollVolume{
			{Driver: "d", Task: "a", SamplesPerPoll: 3, PollsPerSecond: 0.1, State: PollObserved},
			{Driver: "d", Task: "b", State: PollNeverPolled},
		},
	}
}

// TestAtFleetMixScalesTheFleetPerSystem: systems alone are sized at the
// fleet's load per system, and the standards and drivers are the fleet's.
func TestAtFleetMixScalesTheFleetPerSystem(t *testing.T) {
	got := AtFleetMix(liveFleet(), Volume{SystemsByType: map[string]int{"lecture": 500}})
	if got.SystemsByType["lecture"] != 500 || len(got.SystemsByType) != 1 {
		t.Errorf("systems = %v, want only the 500 asked for", got.SystemsByType)
	}
	if got.Standards != 3 || got.Drivers != 4 {
		t.Errorf("standards, drivers = %d, %d; want the fleet's 3, 4", got.Standards, got.Drivers)
	}
	if len(got.Polls) != 2 || !near(got.Polls[0].PollsPerSecond, 25) {
		t.Fatalf("polls = %+v, want task a at 0.1/s x 250", got.Polls)
	}
	if got.Polls[1].State != PollNeverPolled {
		t.Errorf("never-polled task = %+v, want still named as never polled", got.Polls[1])
	}
	if s, _ := got.Polls[0].SamplesPerSecond(); !near(s, 75) {
		t.Errorf("samples a second = %v, want 75", s)
	}
}

// TestAtFleetMixKeepsWhatTheRequestNames: a figure the request names is its
// own, and given polls are not mixed with the fleet's.
func TestAtFleetMixKeepsWhatTheRequestNames(t *testing.T) {
	req := Volume{SystemsByType: map[string]int{"x": 10}, Standards: 1, Drivers: 2,
		Polls: []PollVolume{{Driver: "e", Task: "t", SamplesPerPoll: 1, PollsPerSecond: 5, State: PollObserved}}}
	got := AtFleetMix(liveFleet(), req)
	if got.Standards != 1 || got.Drivers != 2 || len(got.Polls) != 1 || got.Polls[0].Driver != "e" {
		t.Errorf("got %+v, want the request as it is", got)
	}
}

// TestAtFleetMixWithNoFleet: an empty fleet has no mix, so nothing is added
// and nothing divides by zero; the live volume is not changed.
func TestAtFleetMixWithNoFleet(t *testing.T) {
	got := AtFleetMix(Volume{}, Volume{SystemsByType: map[string]int{"x": 10}})
	if len(got.Polls) != 0 {
		t.Errorf("polls = %+v, want none", got.Polls)
	}
	live := liveFleet()
	AtFleetMix(live, Volume{SystemsByType: map[string]int{"x": 10}})
	if live.Polls[0].PollsPerSecond != 0.1 {
		t.Errorf("the live volume was changed: %+v", live.Polls[0])
	}
}

// TestAtFleetMixCallsTheRateProjectedForAnotherFleet: the fleet's measured
// rate per system, taken for a fleet of another size, is a projection, not a
// measurement. The rate itself is unchanged; only its source and label are.
func TestAtFleetMixCallsTheRateProjectedForAnotherFleet(t *testing.T) {
	live := liveFleet()
	live.Rates = EvaluationRates{PerSystem: 0.5, CalcPerSystem: 0.1, From: EvaluationsMeasured}

	got := AtFleetMix(live, Volume{SystemsByType: map[string]int{"lecture": 500}})
	if got.Rates.From != EvaluationsProjected || got.Rates.PerSystem != 0.5 || got.Rates.CalcPerSystem != 0.1 {
		t.Errorf("500 systems: rates = %+v, want the fleet's rate per system, projected", got.Rates)
	}
	if f := Model(got, fullCosts(), deployment(), nil); f.EvaluationsLabel != ProjectedLabel {
		t.Errorf("label = %q, want %q", f.EvaluationsLabel, ProjectedLabel)
	}

	for name, req := range map[string]Volume{
		"the fleet's own count": {SystemsByType: map[string]int{"lecture": 2}},
		"no systems named":      {},
	} {
		if got := AtFleetMix(live, req); got.Rates.From != EvaluationsMeasured {
			t.Errorf("%s: source = %q, want measured: it is the fleet's own", name, got.Rates.From)
		}
	}

	req := Volume{SystemsByType: map[string]int{"lecture": 500}, Rates: EvaluationRates{PerSystem: 1, From: EvaluationsBench}}
	if got := AtFleetMix(live, req); got.Rates.From != EvaluationsBench {
		t.Errorf("rates the request names: source = %q, want bench, untouched", got.Rates.From)
	}
}
