package capacity

import (
	"math"
	"os"
	"slices"
	"testing"
)

// standardsSteps reads the standards campaign (#3618) out of the committed
// bench report.
func standardsSteps(t *testing.T) []StepObservation {
	t.Helper()
	b, err := os.ReadFile("../../docs/src/generated/eval-bench.json")
	if err != nil {
		t.Fatal(err)
	}
	obs, err := StepObservationsFromBench(b, "standards")
	if err != nil {
		t.Fatal(err)
	}
	return obs
}

// round2 rounds to 2 decimals, the precision the analysis reports ratios at.
func round2(v float64) float64 { return math.Round(v*100) / 100 }

// The numbers below are the analysis's (fit.py, J(1,100), run on the same 37
// runs of the standards section): the Go port must give the same answer.
func TestTheFixedFormPassesTheHeldOutTestOnTheStandardsCampaign(t *testing.T) {
	obs := standardsSteps(t)
	if len(obs) != 165 {
		t.Fatalf("read %d steps, want the 165 the analysis read", len(obs))
	}
	idle := IdleMsPerPass(obs)
	wantIdle := map[string]float64{PhaseEventPass: 2.2384695347879786, PhaseCalcDrain: 2.048145238095238, PhaseSystemPass: 0.689872619047619}
	for ph, want := range wantIdle {
		if !closeTo(idle[ph], want, 1e-9) {
			t.Errorf("idle %s = %v ms a pass, want %v", ph, idle[ph], want)
		}
	}
	steps := FittableSteps(obs)
	if len(steps) != 143 {
		t.Fatalf("%d steps to fit, want 143", len(steps))
	}
	want := []string{"divisible-conference", "ds55", "large-classroom", "lecture-hall", "medium-classroom", "small-classroom", "training-room"}
	if got := standardNames(steps); !slices.Equal(got, want) {
		t.Fatalf("standards = %v, want %v", got, want)
	}

	res := HeldOutTest(steps, FixedCostForm(), idle, NeverFittedStandard)
	if len(res.Steps) != 143 {
		t.Errorf("%d steps forecast, want every one of the 143", len(res.Steps))
	}
	if res.BandPassed != 49 || res.BandSteps != 49 || res.BelowPassed != 92 || res.BelowSteps != 92 {
		t.Errorf("band %d/%d, below %d/%d; want 49/49 and 92/92", res.BandPassed, res.BandSteps, res.BelowPassed, res.BelowSteps)
	}
	t.Logf("band %d/%d, below %d/%d, ratio %.6f..%.6f", res.BandPassed, res.BandSteps, res.BelowPassed, res.BelowSteps, res.MinBandRatio, res.MaxBandRatio)
	if round2(res.MinBandRatio) != 0.82 || round2(res.MaxBandRatio) != 1.22 {
		t.Errorf("band ratio %.4f..%.4f, want 0.82..1.22", res.MinBandRatio, res.MaxBandRatio)
	}
	if v, why := res.Verdict(); v != VerdictProven {
		t.Errorf("verdict %s (%s), want proven", v, why)
	}
}

func TestTheFixedFormCostsMatchTheAnalysis(t *testing.T) {
	obs := standardsSteps(t)
	idle := IdleMsPerPass(obs)
	var train []StepObservation
	for _, o := range FittableSteps(obs) {
		if o.Standard != NeverFittedStandard {
			train = append(train, o)
		}
	}
	form := FixedCostForm()
	costs := FitCosts(train, form, idle)
	// Milliseconds per unit of each term, all standards but the never-fitted
	// one. A 0 is a term the fit held at zero.
	want := map[string][]float64{
		PhaseEventPass:  {7.470756048029774, 0, 9.119808190938524},
		PhaseCalcDrain:  {6.564042904066062, 0.40723746366366603, 0},
		PhaseSystemPass: {0.41655204019620873, 0.07735956598876527, 18.274239296942355},
	}
	for _, ph := range CostPhases {
		t.Logf("%s: %v %v", ph, form[ph], costs[ph])
		for i, w := range want[ph] {
			if got := costs[ph][i]; math.Abs(got-w) > 1e-6*math.Max(1, w) {
				t.Errorf("%s %s = %v ms, want %v", ph, form[ph][i], got, w)
			}
		}
	}
}
