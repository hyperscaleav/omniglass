package sim

import (
	"testing"

	"github.com/hyperscaleav/omniglass/sim/impair"
)

// A component is dark when something holds it unplugged or a scripted problem has
// it offline, and up with neither (#3829). Loss and delay alone do not darken it.
func TestIsDarkNeedsAHeldUnplugOrAScriptedProblem(t *testing.T) {
	for _, tc := range []struct {
		name     string
		held     impair.Impairment
		scripted bool
		want     bool
	}{
		{"nothing", impair.Impairment{}, false, false},
		{"held unplugged", impair.Impairment{Unplugged: true}, false, true},
		{"scripted problem", impair.Impairment{}, true, true},
		{"both", impair.Impairment{Unplugged: true}, true, true},
	} {
		if got := isDark(tc.held, tc.scripted); got != tc.want {
			t.Errorf("%s: isDark = %v, want %v", tc.name, got, tc.want)
		}
	}
}
