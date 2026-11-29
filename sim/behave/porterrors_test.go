package behave_test

import (
	"testing"

	"github.com/hyperscaleav/omniglass/sim/behave"
)

func TestPortErrorsOnlyRiseAndOnlyOnALiveLink(t *testing.T) {
	p := behave.PortErrorParams{Chance: 0.2, Burst: 3}
	if got := behave.PortErrors(40, false, p, never{t}); got != 40 {
		t.Fatalf("a link that is down counts %d, want it held at 40", got)
	}
	if got := behave.PortErrors(40, true, p, &stub{chance: false}); got != 40 {
		t.Fatalf("a clean tick counts %d, want 40", got)
	}
	rng := &stub{chance: true}
	if got := behave.PortErrors(40, true, p, rng); got != 40+1 {
		t.Fatalf("a bad tick counts %d, want the lowest burst, 41", got)
	}
	if got := behave.PortErrors(40, true, p, &stub{chance: true, pickHi: true}); got != 43 {
		t.Fatalf("the worst burst counts %d, want 43", got)
	}
}
