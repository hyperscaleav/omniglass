package lab

import (
	"slices"
	"strings"
	"testing"
)

// A lab renders as a lab or as a showcase (#3225): the same world, with the
// lab-only surfaces shown or hidden. Anything else is refused, naming both.
func TestCheckPresentation(t *testing.T) {
	for _, ok := range []string{"", PresentationLab, PresentationShowcase} {
		if err := CheckPresentation(ok); err != nil {
			t.Errorf("CheckPresentation(%q) = %v, want nil", ok, err)
		}
	}
	err := CheckPresentation("demo")
	if err == nil || !strings.Contains(err.Error(), `"demo"`) || !strings.Contains(err.Error(), "lab") || !strings.Contains(err.Error(), "showcase") {
		t.Fatalf("CheckPresentation(demo) = %v, want a refusal naming lab and showcase", err)
	}
}

// The server container is told its presentation on its command line, so a
// restarted lab renders as the run says; a plan that names none leaves the
// server on its own default (lab).
func TestPlanPassesThePresentationToTheServer(t *testing.T) {
	o := testOptions()
	s, err := Plan(o)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(s.Server.Cmd, "--presentation") {
		t.Errorf("a plan with no presentation passes one: %v", s.Server.Cmd)
	}
	o.Presentation = PresentationShowcase
	s, err = Plan(o)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.Index(s.Server.Cmd, "--presentation")
	if i < 0 || i+1 >= len(s.Server.Cmd) || s.Server.Cmd[i+1] != "showcase" || !slices.Contains(s.Server.Cmd, "--lab") {
		t.Errorf("server command %v, want --lab --presentation showcase", s.Server.Cmd)
	}
	o.Presentation = "demo"
	if _, err := Plan(o); err == nil {
		t.Error("a plan with an unknown presentation is accepted")
	}
}
