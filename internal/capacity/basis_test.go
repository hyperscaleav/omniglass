package capacity

import (
	"math"
	"testing"

	"github.com/hyperscaleav/omniglass/docs/src/generated"
)

func benchCosts() SizingCosts {
	c := fullCosts()
	c.Rates = EvaluationRates{PerSystem: 0.0166, CalcPerSystem: 0.007, From: EvaluationsBench}
	c.SamplesPerSystem = 0.178
	return c
}

// At the bench's rate, 500 systems land the bench's samples and run its
// evaluations a second per system, whatever this install runs.
func TestAtBenchRateIsTheBenchsLoadPerSystem(t *testing.T) {
	req := Volume{SystemsByType: map[string]int{"conference": 500}}
	v, ok := AtBenchRate(req, benchCosts())
	if !ok {
		t.Fatal("want the bench's rate")
	}
	if v.Rates.From != EvaluationsBench || v.Rates.PerSystem != 0.0166 {
		t.Fatalf("rates %+v, want the bench's", v.Rates)
	}
	got := 0.0
	for _, p := range v.Polls {
		s, _ := p.SamplesPerSecond()
		got += s
	}
	if math.Abs(got-0.178*500) > 1e-9 {
		t.Fatalf("samples a second %.4f, want %.4f", got, 0.178*500)
	}
	f := Model(v, benchCosts(), planDep(), nil)
	if math.Abs(f.EvaluationsPerSecond-0.0166*500) > 1e-9 {
		t.Fatalf("evaluations %.4f, want %.4f", f.EvaluationsPerSecond, 0.0166*500)
	}
	if len(req.Polls) != 0 || req.Rates.From != "" {
		t.Fatal("AtBenchRate changed its input")
	}
}

// Polls the request names are kept: the bench's rate fills only what is
// left empty.
func TestAtBenchRateKeepsNamedPolls(t *testing.T) {
	named := []PollVolume{{Driver: "d", Task: "t", SamplesPerPoll: 3, PollsPerSecond: 2, State: PollObserved}}
	v, ok := AtBenchRate(Volume{SystemsByType: map[string]int{"x": 10}, Polls: named}, benchCosts())
	if !ok || len(v.Polls) != 1 || v.Polls[0].Task != "t" {
		t.Fatalf("polls %+v, want the named poll alone", v.Polls)
	}
}

// With no measured bench rate there is no basis to size at, and the
// request comes back as it was.
func TestAtBenchRateNeedsTheBenchsRates(t *testing.T) {
	c := benchCosts()
	c.SamplesPerSystem = 0
	if _, ok := AtBenchRate(Volume{SystemsByType: map[string]int{"x": 1}}, c); ok {
		t.Fatal("no bench samples rate, want not ok")
	}
	c = benchCosts()
	c.Rates = EvaluationRates{}
	if _, ok := AtBenchRate(Volume{SystemsByType: map[string]int{"x": 1}}, c); ok {
		t.Fatal("no bench evaluation rate, want not ok")
	}
}

// The committed unit-cost table carries the bench's samples a second per
// system beside its evaluations, so the bench's basis is there to size at.
func TestCommittedTableHasTheBenchsLoadPerSystem(t *testing.T) {
	file, err := ParseUnitCosts(generated.UnitCostsJSON)
	if err != nil {
		t.Fatal(err)
	}
	c := SizingFromFile(file)
	if !positive(c.SamplesPerSystem) || c.Rates.From != EvaluationsBench {
		t.Fatalf("samples per system %.4f, rates from %q: want both from the bench", c.SamplesPerSystem, c.Rates.From)
	}
}

func TestBasisLabels(t *testing.T) {
	if BasisBench.Label() != BasisBenchLabel || BasisInstall.Label() != BasisInstallLabel || Basis("").Label() != BasisInstallLabel {
		t.Fatal("basis labels")
	}
}

// The shipped table carries its phase model, rate bounds included, into the
// costs the routes read.
func TestTheSizingCostsCarryThePhaseModel(t *testing.T) {
	f, err := ParseUnitCosts(generated.UnitCostsJSON)
	if err != nil {
		t.Fatal(err)
	}
	c := SizingFromFile(f)
	if c.PhaseModel == nil || len(c.PhaseModel.Phases) != len(CostPhases) || len(c.PhaseModel.RateBounds) == 0 {
		t.Fatalf("phase model = %+v", c.PhaseModel)
	}
}
