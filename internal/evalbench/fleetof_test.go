package evalbench

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
)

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
