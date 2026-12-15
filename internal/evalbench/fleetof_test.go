package evalbench

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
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

// A fleet of one standard runs only the rules its standard and products bind:
// the bench's own peak and window rules are for the scenario's mix. Window
// rules on every component made 700 medium classrooms fall behind (#3589).
func TestAFleetOfOneStandardGetsNoBenchRules(t *testing.T) {
	if testing.Short() {
		t.Skip("seeds a real fleet")
	}
	ctx := context.Background()
	db, err := startContainer(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer db.stop()
	fleet := fleetOf{Scenario: "university", Standard: "medium-classroom"}
	// The second call finds the fleet already there, the other way in.
	for _, pass := range []string{"seeded", "reused"} {
		if _, err := prepare(ctx, db.dsn, 10, fleet); err != nil {
			t.Fatal(err)
		}
		conn, err := pgx.Connect(ctx, db.dsn)
		if err != nil {
			t.Fatal(err)
		}
		var n int
		err = conn.QueryRow(ctx, `select count(*) from component_calc_rule where name like $1 || '%' or name like $2 || '%'`, benchCalcPrefix, windowCalcPrefix).Scan(&n)
		_ = conn.Close(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Fatalf("%s: %d bench calc rules on a fleet of one standard, want 0", pass, n)
		}
	}
}
