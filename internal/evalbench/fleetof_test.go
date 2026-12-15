package evalbench

import (
	"strings"
	"testing"
)

func TestFleetOfDefaultsToTheCorporateScenario(t *testing.T) {
	f, err := Config{}.fleetOf()
	if err != nil || f.Scenario != Scenario || f.Standard != "" {
		t.Fatalf("%+v %v", f, err)
	}
}

func TestFleetOfNamesAStandardTheScenarioBuilds(t *testing.T) {
	f, err := Config{Scenario: "university", Standard: "medium-classroom"}.fleetOf()
	if err != nil || f.Scenario != "university" || f.Standard != "medium-classroom" {
		t.Fatalf("%+v %v", f, err)
	}
	for _, c := range []Config{
		{Scenario: "university", Standard: "no-such-standard"},
		{Scenario: "no-such-scenario"},
	} {
		if _, err := c.fleetOf(); err == nil {
			t.Fatalf("%+v was accepted", c)
		}
	}
}

func TestOneStandardMakesEverySystemTheSameStandard(t *testing.T) {
	plan, err := scenarioPlan("university", 60)
	if err != nil {
		t.Fatal(err)
	}
	out, err := oneStandard(plan, "medium-classroom")
	if err != nil {
		t.Fatal(err)
	}
	var n int
	for _, site := range out.Sites {
		for _, sys := range site.Systems {
			n++
			if sys.Standard != "medium-classroom" {
				t.Fatalf("system %s is %s", sys.Name, sys.Standard)
			}
		}
	}
	if n == 0 {
		t.Fatal("no systems")
	}
	// The plan it was made from is left as it was.
	var other bool
	for _, site := range plan.Sites {
		for _, sys := range site.Systems {
			other = other || sys.Standard != "medium-classroom"
		}
	}
	if !other {
		t.Fatal("the source plan held only one standard, so the test shows nothing")
	}
	if _, err := oneStandard(plan, "no-such-standard"); err == nil || !strings.Contains(err.Error(), "no system of standard") {
		t.Fatalf("err %v", err)
	}
}
