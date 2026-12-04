package storage_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// roomRig is a seeded store with a projector staffing two rooms (shared gear,
// #3175): sys-a and sys-b, each a system with one slot.
type roomRig struct {
	t    *testing.T
	ctx  context.Context
	gw   *storage.PG
	conn *pgx.Conn
	all  scope.Set
	ids  map[string]string
	st   storage.RuleReconcileState
}

func newRoomRig(t *testing.T) *roomRig {
	t.Helper()
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(ctx) })
	r := &roomRig{t: t, ctx: ctx, gw: gw, conn: conn, all: scope.Set{All: true}, ids: map[string]string{}}
	typ := "collaboration"
	for _, name := range []string{"sys-a", "sys-b"} {
		s, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: name, SystemTypeID: &typ}, r.all, r.all, r.all)
		if err != nil {
			t.Fatal(err)
		}
		r.ids[name] = s.ID
		if _, err := gw.SetSystemSlot(ctx, "", "system", name, storage.SystemSlotSpec{Name: "projection", Label: "Projection", Quorum: 1, Impact: "none"}); err != nil {
			t.Fatal(err)
		}
	}
	product := "boreal-beam-340"
	c, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "projector-1", ProductName: &product}, r.all, r.all, r.all, r.all, r.all)
	if err != nil {
		t.Fatal(err)
	}
	r.ids["projector-1"] = c.ID
	if err := gw.AssignSlot(ctx, "", "sys-a", "projection", "projector-1", r.all, r.all, r.all, r.all); err != nil {
		t.Fatal(err)
	}
	return r
}

func (r *roomRig) land(ownerKind, owner, key, value string) {
	r.t.Helper()
	if err := insertProperties(r.ctx, r.gw, []storage.PropertySampleWrite{{OwnerKind: ownerKind, OwnerID: r.ids[owner], Key: key,
		Value: value, TS: time.Now().UTC()}}); err != nil {
		r.t.Fatal(err)
	}
}

// settle runs what the server's loops would: the reconcile pass, then the
// sustain sweep once the rule's 30 s sustain has run.
func (r *roomRig) settle() {
	r.t.Helper()
	if err := r.gw.ReconcileEventRules(r.ctx, &r.st); err != nil {
		r.t.Fatal(err)
	}
	if _, err := r.conn.Exec(r.ctx, `update event_rule_state set since = since - interval '40 seconds'`); err != nil {
		r.t.Fatal(err)
	}
	if err := r.gw.SweepEventRules(r.ctx, time.Now()); err != nil {
		r.t.Fatal(err)
	}
}

func (r *roomRig) open() int {
	r.t.Helper()
	as, err := r.gw.ListAlarms(r.ctx, "projector-1", storage.AlarmFilter{})
	if err != nil {
		r.t.Fatal(err)
	}
	n := 0
	for _, a := range as {
		if a.RaisedByRule != nil && *a.RaisedByRule == "no-signal-in-use" {
			n++
		}
	}
	return n
}

// The shipped no-signal rule reads the room its component serves (#3175,
// ADR-3175): a projector with no signal in an empty room raises nothing; the
// room's booking arriving judges it again with no new sample of its own, so
// a sync lost before class raises when class starts and clears when it ends;
// an occupancy sensor reading the booked room vacant (a no-show) clears it;
// and gear shared by two rooms is in use when either one is.
func TestNoSignalAlarmsOnlyWhileTheRoomIsInUse(t *testing.T) {
	t.Parallel()
	r := newRoomRig(t)
	r.settle() // the reconcile's first pass sets its marks

	r.land("component", "projector-1", "signal-state", "absent")
	r.settle()
	if n := r.open(); n != 0 {
		t.Fatalf("no signal in a room nobody booked raised %d alarms, want 0", n)
	}

	r.land("system", "sys-a", "booking-state", "booked")
	r.settle()
	if n := r.open(); n != 1 {
		t.Fatalf("class starting on a projector with no signal holds %d alarms, want 1", n)
	}

	r.land("system", "sys-a", "occupancy-state", "vacant")
	r.settle()
	if n := r.open(); n != 0 {
		t.Fatalf("a booked room read vacant holds %d alarms, want 0", n)
	}
	r.land("system", "sys-a", "occupancy-state", "occupied")
	r.settle()
	if n := r.open(); n != 1 {
		t.Fatalf("the room read occupied again holds %d alarms, want 1", n)
	}

	r.land("system", "sys-a", "booking-state", "free")
	r.settle()
	if n := r.open(); n != 0 {
		t.Fatalf("class over holds %d alarms, want 0", n)
	}

	// Shared gear: in a second room too, it is in use while that one is booked.
	if err := r.gw.AssignSlot(r.ctx, "", "sys-b", "projection", "projector-1", r.all, r.all, r.all, r.all); err != nil {
		t.Fatal(err)
	}
	r.land("system", "sys-b", "booking-state", "booked")
	r.settle()
	if n := r.open(); n != 1 {
		t.Fatalf("its other room booked holds %d alarms, want 1", n)
	}

	r.land("component", "projector-1", "signal-state", "present")
	r.settle()
	if n := r.open(); n != 0 {
		t.Fatalf("the signal back holds %d alarms, want 0", n)
	}
}

// The lamp and filter rules (#3175) judge what the projector reports of
// itself: under a tenth of its rated life left, and its filter due.
func TestTheLampAndFilterRulesJudgeTheProjectorsOwnReadings(t *testing.T) {
	t.Parallel()
	r := newRoomRig(t)
	count := func(rule string) int {
		t.Helper()
		as, err := r.gw.ListAlarms(r.ctx, "projector-1", storage.AlarmFilter{})
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, a := range as {
			if a.RaisedByRule != nil && *a.RaisedByRule == rule {
				n++
			}
		}
		return n
	}
	life := func(v float64) {
		t.Helper()
		if err := r.gw.InsertMetricSamples(r.ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.ids["projector-1"],
			Key: "light-source-life", Value: v, Source: "test", TS: time.Now()}}); err != nil {
			t.Fatal(err)
		}
	}
	life(0.38)
	if count("light-source-worn") != 0 {
		t.Fatal("38% of its life left raised light-source-worn")
	}
	life(0.03)
	if count("light-source-worn") != 1 {
		t.Fatal("3% of its life left did not raise light-source-worn")
	}
	life(1)
	if count("light-source-worn") != 0 {
		t.Fatal("a new light source did not clear light-source-worn")
	}
	r.land("component", "projector-1", "filter-state", "due")
	if count("filter-due") != 1 {
		t.Fatal("a filter due did not raise filter-due")
	}
	r.land("component", "projector-1", "filter-state", "clean")
	if count("filter-due") != 0 {
		t.Fatal("a cleaned filter did not clear filter-due")
	}
}
