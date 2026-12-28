package storage_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/health"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/querycount"
)

// A system inside another, with no location of its own, is where the outer one
// is (#4030), so that location's health counts it (#4061).

// nestedFixture is two sites, each a campus over a building over two rooms,
// with hall in the first site's first room, stage inside hall and lights inside
// stage. Neither stage nor lights has a location of its own.
type nestedFixture struct {
	*healthFixture
	ctx context.Context
	ids map[string]string
}

func newNestedFixture(t *testing.T) *nestedFixture {
	t.Helper()
	n := &nestedFixture{healthFixture: newHealthFixture(t), ctx: context.Background(), ids: map[string]string{}}
	for _, site := range []string{"north", "south"} {
		n.mustLocation(t, n.ctx, site, "campus", nil)
		n.mustLocation(t, n.ctx, site+"-b", "building", ptrStr(site))
		n.mustLocation(t, n.ctx, site+"-r1", "room", ptrStr(site+"-b"))
		n.mustLocation(t, n.ctx, site+"-r2", "room", ptrStr(site+"-b"))
	}
	n.system(t, "hall", "", "north-r1")
	n.system(t, "stage", "hall", "")
	n.system(t, "lights", "stage", "")
	n.system(t, "annex", "", "south-r1")
	return n
}

func (n *nestedFixture) system(t *testing.T, name, parent, location string) {
	t.Helper()
	spec := storage.SystemSpec{Name: name}
	if parent != "" {
		spec.ParentName = &parent
	}
	if location != "" {
		spec.LocationName = &location
	}
	s, err := n.gw.CreateSystem(n.ctx, "", spec, n.all, n.all, n.all)
	if err != nil {
		t.Fatalf("create system %s: %v", name, err)
	}
	n.ids[name] = s.ID
}

// down raises an alarm of the system's own, which takes it out.
func (n *nestedFixture) down(t *testing.T, system string) *storage.Alarm {
	t.Helper()
	a, _, err := n.gw.ExportRaiseSystemAlarm(n.ctx, n.ids[system], storage.SystemAlarmSpec{Severity: "high", Message: system + " is down", DedupKey: "down"})
	if err != nil {
		t.Fatalf("take %s down: %v", system, err)
	}
	return a
}

func (n *nestedFixture) move(t *testing.T, system string, parent, location *string) {
	t.Helper()
	if _, err := n.gw.MoveSystem(n.ctx, "", system, storage.SystemMove{ParentName: parent, LocationName: location}, n.all, n.all, n.all); err != nil {
		t.Fatalf("move %s: %v", system, err)
	}
}

// outAt holds the live read and the recorded one, of every location of the two
// sites, to an outage at each location in out and healthy at every other.
func (n *nestedFixture) outAt(t *testing.T, after string, out ...string) {
	t.Helper()
	for _, l := range []string{"north", "north-b", "north-r1", "north-r2", "south", "south-b", "south-r1", "south-r2"} {
		want := "healthy"
		if slices.Contains(out, l) {
			want = "outage"
		}
		rep, err := n.gw.LocationHealth(n.ctx, l, storage.HealthRange{}, n.all, n.all)
		if err != nil {
			t.Fatalf("health of %s: %v", l, err)
		}
		if rep.Verdict != want {
			t.Errorf("after %s: %s reads %s live, want %s", after, l, rep.Verdict, want)
		}
		if got := health.RollUp(reportedVerdicts(rep.Systems)).String(); got != rep.Verdict {
			t.Errorf("after %s: %s reads %s over the systems it lists, %+v", after, l, rep.Verdict, rep.Systems)
		}
		if _, got := n.recorded(t, n.ctx, "location", l); got != want && (got != "" || want != "healthy") {
			t.Errorf("after %s: %s is recorded %q, want %s", after, l, got, want)
		}
	}
	n.assertMatchesFullRecompute(t, n.ctx, after)
	n.assertTransitionOnly(t, n.ctx)
}

func TestALocationsHealthCountsASystemInsideAnother(t *testing.T) {
	t.Parallel()
	n := newNestedFixture(t)
	for _, system := range []string{"stage", "lights"} {
		a := n.down(t, system)
		n.outAt(t, system+" went down", "north-r1", "north-b", "north")

		rep, err := n.gw.LocationHealth(n.ctx, "north", storage.HealthRange{}, n.all, n.all)
		if err != nil {
			t.Fatal(err)
		}
		var listed []string
		for _, s := range rep.Systems {
			listed = append(listed, s.Name)
			if s.Location != "north.north-b.north-r1" {
				t.Errorf("%s is listed at %q, want where hall is", s.Name, s.Location)
			}
		}
		if want := []string{"hall", "lights", "stage"}; !slices.Equal(listed, want) {
			t.Errorf("north lists %v, want %v", listed, want)
		}
		if rep.Cause == "" {
			t.Error("north is out and its report gives no cause")
		}

		if _, err := n.gw.ExportClearSystemAlarm(n.ctx, n.ids[system], a.ID, storage.ClearReasonResolved); err != nil {
			t.Fatal(err)
		}
		n.outAt(t, system+" came back")
	}
}

// The health a system inside another carries follows it: whichever system
// moves, the location it was at and the one it is at now are both worked out
// again.
func TestALocationsHealthFollowsASystemInsideAnother(t *testing.T) {
	t.Parallel()
	north := []string{"north-r1", "north-b", "north"}
	south := []string{"south-r1", "south-b", "south"}
	for _, tc := range []struct {
		name string
		do   func(t *testing.T, n *nestedFixture)
		out  []string
	}{
		{"the outer system moves", func(t *testing.T, n *nestedFixture) { n.move(t, "hall", nil, ptrStr("south-r1")) }, south},
		{"the outer system moves next door", func(t *testing.T, n *nestedFixture) { n.move(t, "hall", nil, ptrStr("north-r2")) }, []string{"north-r2", "north-b", "north"}},
		{"the outer system goes nowhere", func(t *testing.T, n *nestedFixture) { n.move(t, "hall", nil, ptrStr("")) }, nil},
		{"the outer system goes and comes back", func(t *testing.T, n *nestedFixture) {
			n.move(t, "hall", nil, ptrStr(""))
			n.move(t, "hall", nil, ptrStr("south-r1"))
		}, south},
		{"it gets a new parent", func(t *testing.T, n *nestedFixture) { n.move(t, "lights", ptrStr("annex"), nil) }, south},
		{"the system it is in gets a new parent", func(t *testing.T, n *nestedFixture) { n.move(t, "stage", ptrStr("annex"), nil) }, south},
		{"it leaves its parent for no location", func(t *testing.T, n *nestedFixture) { n.move(t, "lights", ptrStr(""), nil) }, nil},
		{"it gets a location of its own", func(t *testing.T, n *nestedFixture) { n.move(t, "lights", nil, ptrStr("south-r1")) }, south},
		{"the system it is in gets a location of its own", func(t *testing.T, n *nestedFixture) { n.move(t, "stage", nil, ptrStr("south-r1")) }, south},
		{"it loses its own location again", func(t *testing.T, n *nestedFixture) {
			n.move(t, "lights", nil, ptrStr("south-r1"))
			n.move(t, "lights", nil, ptrStr(""))
		}, north},
		{"a new parent at the same location", func(t *testing.T, n *nestedFixture) { n.move(t, "lights", ptrStr("hall"), nil) }, north},
		{"the location it is at moves", func(t *testing.T, n *nestedFixture) {
			if _, err := n.gw.MoveLocation(n.ctx, "", "north-r1", storage.LocationMove{ParentName: ptrStr("south-b")}, n.all, n.all); err != nil {
				t.Fatal(err)
			}
		}, []string{"north-r1", "south-b", "south"}},
		{"it is deleted", func(t *testing.T, n *nestedFixture) {
			if err := n.gw.DeleteSystem(n.ctx, "", "lights", n.all, n.all); err != nil {
				t.Fatal(err)
			}
		}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			n := newNestedFixture(t)
			n.down(t, "lights")
			n.outAt(t, "lights went down", north...)
			tc.do(t, n)
			n.outAt(t, tc.name, tc.out...)
		})
	}
}

// An install from before #4061 can hold a location recorded healthy over a
// system inside another that is down. A server puts it right once as it starts:
// it records what the health is now, and leaves what was recorded before.
func TestAnOlderInstallsLocationHealthIsPutRightAtStart(t *testing.T) {
	t.Parallel()
	n := newNestedFixture(t)
	n.settle(t, n.ctx)
	n.down(t, "lights")
	// What the older server left: the location's record says healthy.
	if _, err := n.conn.Exec(n.ctx, `delete from property where value = '"outage"' and location_id is not null`); err != nil {
		t.Fatal(err)
	}
	type row struct{ id, value string }
	rows := func() []row {
		t.Helper()
		var out []row
		r, err := n.conn.Query(n.ctx, `select id::text, value #>> '{}' from property where location_id is not null
			and property_type_id = (select id from property_type where name = 'health') order by property.id`)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		for r.Next() {
			var x row
			if err := r.Scan(&x.id, &x.value); err != nil {
				t.Fatal(err)
			}
			out = append(out, x)
		}
		return out
	}
	before := rows()

	for start := range 2 {
		gw, err := storage.NewPG(n.ctx, n.dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer gw.Close()
		if _, err := gw.CalcTick(n.ctx); err != nil {
			t.Fatal(err)
		}
		after := rows()
		if len(after) != len(before)+3 || !slices.Equal(after[:len(before)], before) {
			t.Fatalf("start %d: the record went from %v to %v, want the same rows and one more for each of the 3 locations", start+1, before, after)
		}
		for _, x := range after[len(before):] {
			if x.value != "outage" {
				t.Errorf("start %d recorded %s, want outage", start+1, x.value)
			}
		}
	}
	n.outAt(t, "the server started", "north-r1", "north-b", "north")
}

// An older server beside a new one moves an inner system that is down, and does
// not recompute the location it left (#4061). Nothing at that location is inside
// another any more, and the next server to start still puts it right.
func TestALocationAnOlderServerLeftInOutageIsPutRightAtStart(t *testing.T) {
	t.Parallel()
	n := newNestedFixture(t)
	n.down(t, "lights")
	n.outAt(t, "lights went down", "north-r1", "north-b", "north")
	// The older server's move: the row, and no location's health.
	if _, err := n.conn.Exec(n.ctx, `update system set parent_id = $1 where name = 'stage'`, n.ids["annex"]); err != nil {
		t.Fatal(err)
	}
	gw, err := storage.NewPG(n.ctx, n.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	if _, err := gw.CalcTick(n.ctx); err != nil {
		t.Fatal(err)
	}
	n.outAt(t, "the server started", "south-r1", "south-b", "south")
}

// A system made inside one that is on the move waits for the move, so it is at
// the new place, and its health is counted there. If it did not wait, the move
// would hold no lock on it, and an alarm on it could be recorded at the location
// left and nowhere else.
func TestASystemMadeInsideOneOnTheMoveWaitsForIt(t *testing.T) {
	t.Parallel()
	south, annex := "south-r1", "annex"
	for name, tc := range map[string]struct {
		system string
		move   storage.SystemMove
	}{
		"to another location": {"hall", storage.SystemMove{LocationName: &south}},
		"to another parent":   {"stage", storage.SystemMove{ParentName: &annex}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			n := newNestedFixture(t)
			h := newLockHolder(t, n.dsn)
			h.lock(n.ctx, t, "health/system/"+n.ids["lights"])
			moved, made := make(chan error, 1), make(chan error, 1)
			go func() {
				_, err := n.gw.MoveSystem(n.ctx, "", tc.system, tc.move, n.all, n.all, n.all)
				moved <- err
			}()
			h.awaitWaiter(t, "health/system/"+n.ids["lights"], moved)
			var spot *storage.System
			go func() {
				var err error
				spot, err = n.gw.CreateSystem(n.ctx, "", storage.SystemSpec{Name: "spot", ParentName: &tc.system}, n.all, n.all, n.all)
				made <- err
			}()
			h.awaitWaiter(t, "label/recompute", made)
			h.commit(n.ctx, t)
			for what, done := range map[string]chan error{"the move": moved, "the create": made} {
				if err := <-done; err != nil {
					t.Fatalf("%s: %v", what, err)
				}
			}
			n.ids["spot"] = spot.ID
			n.down(t, "spot")
			n.outAt(t, "spot went down", "south-r1", "south-b", "south")
		})
	}
}

// A move that waited for another one leaves the location the other one took the
// system to, not the one it was at before the wait.
func TestAMoveThatWaitedLeavesWhereTheSystemIsNow(t *testing.T) {
	t.Parallel()
	n := newNestedFixture(t)
	n.down(t, "lights")
	n.move(t, "hall", nil, ptrStr("north-r2"))
	place := func(location string) {
		t.Helper()
		if _, err := n.conn.Exec(n.ctx, `update system set location_id = (select id from location where name = $1) where name = 'hall'`, location); err != nil {
			t.Fatal(err)
		}
	}
	// Back in the first room, as if the other move had not committed yet.
	place("north-r1")
	h := newLockHolder(t, n.dsn)
	h.lock(n.ctx, t, "label/recompute")
	moved := make(chan error, 1)
	go func() {
		_, err := n.gw.MoveSystem(n.ctx, "", "hall", storage.SystemMove{LocationName: ptrStr("south-r1")}, n.all, n.all, n.all)
		moved <- err
	}()
	h.awaitWaiter(t, "label/recompute", moved)
	place("north-r2")
	h.commit(n.ctx, t)
	if err := <-moved; err != nil {
		t.Fatal(err)
	}
	n.outAt(t, "hall moved", "south-r1", "south-b", "south")
}

// Two servers at once: the inner system goes down and comes back on one while
// the outer one moves on the other. Whichever commits first, the location the
// inner system ends at has its health and the one it left does not, and neither
// waits on the other for good.
func TestAnInnerSystemsHealthAndItsOutersMoveNeverCross(t *testing.T) {
	t.Parallel()
	n := newNestedFixture(t)
	other, err := storage.NewPG(n.ctx, n.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(other.Close)
	deadlocks := func() (d int64) {
		t.Helper()
		if _, err := n.conn.Exec(n.ctx, `select pg_stat_force_next_flush()`); err != nil {
			t.Fatal(err)
		}
		if err := n.conn.QueryRow(n.ctx, `select deadlocks from pg_stat_database where datname = current_database()`).Scan(&d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	before := deadlocks()
	const rounds = 60
	var a *storage.Alarm
	for round := range rounds {
		to := []string{"south-r1", "north-r1"}[round%2]
		runTogether(t,
			func() error {
				if a != nil {
					_, err := n.gw.ExportClearSystemAlarm(n.ctx, n.ids["lights"], a.ID, storage.ClearReasonResolved)
					a = nil
					return err
				}
				var err error
				a, _, err = n.gw.ExportRaiseSystemAlarm(n.ctx, n.ids["lights"], storage.SystemAlarmSpec{Severity: "high", Message: "down", DedupKey: fmt.Sprint(round)})
				return err
			},
			func() error {
				_, err := other.MoveSystem(n.ctx, "", "hall", storage.SystemMove{LocationName: &to}, n.all, n.all, n.all)
				return err
			},
			// The systems beside them, on both servers, under the same campuses.
			func() error { return n.gw.ExportRecompute(n.ctx, []string{n.ids["annex"], n.ids["stage"]}, nil) },
			func() error { return other.ExportRecompute(n.ctx, []string{n.ids["lights"], n.ids["annex"]}, nil) },
		)
		n.assertMatchesFullRecompute(t, n.ctx, fmt.Sprintf("round %d", round))
		if t.Failed() {
			return
		}
	}
	got := deadlocks() - before
	t.Logf("%d rounds of 4 writes on two servers: %d deadlocks", rounds, got)
	if got != 0 {
		t.Errorf("%d deadlocks, want none", got)
	}
}

// A system given a new outer system can fire a rule on a member of it, which now
// reads the new one's variable, and it changes the health of both locations.
// It takes its health locks in the one order (components, then systems,
// then locations, each by id), and the systems inside the moved one are among
// them. Two recomputes in the move would take the systems' locks after a
// location's, and a second server's raise takes them the other way round.
func TestAMoveUnderAnotherSystemTakesItsHealthLocksInOrder(t *testing.T) {
	t.Parallel()
	r := newVarRig(t)
	all := r.f.all
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	ids := map[string]string{}
	for _, s := range []storage.SystemSpec{{Name: "wing", LocationName: ptrStr("west")}, {Name: "outer", LocationName: ptrStr("east")}, {Name: "inner", ParentName: ptrStr("outer")}} {
		sys, err := r.f.gw.CreateSystem(r.ctx, "", s, all, all, all)
		must(err)
		ids[s.Name] = sys.ID
	}
	_, err := r.variable("system", "wing", "max-rtt", "float", "50")
	must(err)
	_, err = r.f.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: "m-1", ProductName: &r.p.Name}, all, all, all, all, all)
	must(err)
	mustExec(t, r.f.conn, `insert into endpoint (name, transport, component, params) select 'icmp', 'icmp', id, '{}'::jsonb from component where name = 'm-1'`)
	_, err = r.f.gw.SetSystemSlot(r.ctx, "", "system", "outer", storage.SystemSlotSpec{Name: "screen", AcceptedTypes: []string{"display"}})
	must(err)
	must(r.f.gw.AssignSlot(r.ctx, "", "outer", "screen", "m-1", all, all, all, all))
	r.rtt("m-1", 80)
	r.expectOpen("m-1", 0)

	counter := querycount.New()
	gw, err := storage.NewPG(r.ctx, r.f.dsn, storage.WithQueryTracer(counter))
	must(err)
	t.Cleanup(gw.Close)
	_, err = gw.MoveSystem(r.ctx, "", "outer", storage.SystemMove{ParentName: ptrStr("wing"), LocationName: ptrStr("")}, all, all, all)
	must(err)
	r.expectOpen("m-1", 1)

	var locked []string
	for _, c := range counter.Calls() {
		if !strings.Contains(c.SQL, "pg_advisory_xact_lock") {
			continue
		}
		for _, a := range c.Args {
			keys, _ := a.([]string)
			for _, k := range keys {
				// Asking again for a lock it holds waits on nothing.
				if strings.HasPrefix(k, "health/") && !slices.Contains(locked, k) {
					locked = append(locked, k)
				}
			}
		}
	}
	// By rank, then id: the text of the kinds happens to sort components,
	// locations, systems, so each is given its place.
	place := func(key string) string {
		return strings.NewReplacer("health/component/", "1/", "health/system/", "2/", "health/location/", "3/").Replace(key)
	}
	if !slices.IsSortedFunc(locked, func(a, b string) int { return strings.Compare(place(a), place(b)) }) {
		t.Errorf("the move took its health locks out of order: %v", locked)
	}
	for _, s := range []string{"outer", "inner"} {
		if !slices.Contains(locked, "health/system/"+ids[s]) {
			t.Errorf("the move did not take %s's health lock: %v", s, locked)
		}
	}
	if place(locked[0])[0] != '1' || place(locked[len(locked)-1])[0] != '3' {
		t.Errorf("the move locked %v, want a component's health first and a location's last", locked)
	}
}
