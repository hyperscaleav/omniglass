package cli

import (
	"strings"
	"testing"
)

// The positional of `simulation add-component` and `plan-component` is the
// outpost whose simulator serves the device, and help says so (#2267): an
// operator who types the new component's name there got a bare 404.
func TestSimulationComponentHelpNamesTheOutpostArgument(t *testing.T) {
	for _, cmd := range []string{"add-component", "plan-component", "add-system"} {
		out := execute(t, "simulation", cmd, "--help")
		if !strings.Contains(out, "omniglass simulation "+cmd+" <outpost>") {
			t.Errorf("simulation %s help does not name its positional as <outpost>:\n%s", cmd, out)
		}
		if strings.Contains(out, cmd+" <name>") {
			t.Errorf("simulation %s help still calls the outpost <name>:\n%s", cmd, out)
		}
	}
}
