package profile

import (
	"math"
	"testing"

	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/spec/spectest"
)

func TestADriftMovesByAStepAtMostInsideItsBand(t *testing.T) {
	b := benchOf(t, `      steps:
        - { use: drift, with: { path: status.n, low: 10, high: 20, step: 1.5, places: 1 } }
`)
	_ = b.Write("status.n", 15.0)
	seen := map[float64]bool{}
	for range 500 {
		was := spec.Float(b, "status.n")
		b.turn(spectest.IdleRoom())
		now := spec.Float(b, "status.n")
		if now < 10 || now > 20 || math.Abs(now-was) > 1.55 || math.Abs(now*10-math.Round(now*10)) > 1e-6 {
			t.Fatalf("from %v to %v", was, now)
		}
		seen[now] = true
	}
	if len(seen) < 20 {
		t.Errorf("it moved through %d values, want it to wander", len(seen))
	}
}

func TestADriftKeepsToTensWithPlacesOfMinusOne(t *testing.T) {
	b := benchOf(t, `      steps:
        - { use: drift, with: { path: status.n, low: 1000, high: 2000, step: 150, places: -1 } }
`)
	_ = b.Write("status.n", 1500)
	for range 50 {
		b.turn(spectest.IdleRoom())
		if n := spec.Float(b, "status.n"); math.Mod(n, 10) != 0 {
			t.Fatalf("%v is not in tens", n)
		}
	}
}

func TestADriftRefusesABandThatCannotWork(t *testing.T) {
	const with = "      steps:\n        - { use: drift, with: { path: status.n, low: 0, "
	refusedBlock(t, with+"high: 0, step: 1, places: 0 } }\n", "low should be under high")
	refusedBlock(t, with+"high: 9, step: 0, places: 0 } }\n", "step should be more than 0")
	refusedBlock(t, with+"high: 9, step: 1, places: 0.5 } }\n", "places should be a whole number")
}
