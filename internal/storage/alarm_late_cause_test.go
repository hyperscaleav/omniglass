package storage_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/correlate"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// bound has the reachability rule apply to each component and leaves it up.
// Binding takes the rule's row, which an alarm still being written holds, so
// it cannot wait until then.
func (r *causeRig) bound(t *testing.T, comps ...string) {
	t.Helper()
	for _, c := range comps {
		r.down(t, c)
		readsReachable(t, r.ctx, r.gw, c, "up")
	}
	r.sweep(t)
	r.sent(t)
}

// fails has a bound component stop answering, and returns its alarm.
func (r *causeRig) fails(t *testing.T, comp string) *storage.Alarm {
	t.Helper()
	readsReachable(t, r.ctx, r.gw, comp, "down")
	return r.raisedBy(t, comp, "reachability-lost")
}

// lateBelow opens an alarm on comp that names root as its cause, in a
// transaction of its own that has not committed. The caller commits it.
func (r *causeRig) lateBelow(t *testing.T, comp string, root *storage.Alarm) (pgx.Tx, *storage.Alarm) {
	t.Helper()
	tx, err := r.conn.Begin(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(r.ctx) })
	late := &storage.Alarm{ComponentName: comp}
	if err := tx.QueryRow(r.ctx, `insert into alarm (owner_kind, component_id, severity, message, dedup_key, raised_by_rule_id, root_alarm_id)
		select 'component', $1::uuid, severity, message, dedup_key, raised_by_rule_id, id from alarm where id = $2::uuid returning id::text`,
		r.comps[comp], root.ID).Scan(&late.ID); err != nil {
		t.Fatal(err)
	}
	return tx, late
}

// A display goes down behind an edge switch, and its alarm has not committed
// when the core switch goes down and takes the edge switch's alarm. The
// display's names the core after a later sweep, and nobody is told about it
// (#4132).
func TestAnAlarmThatCommitsAsTheOneAboveItMovesFollowsIt(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	r.throughCore(t)
	r.bound(t, "core-1")
	edge := r.down(t, "switch-1")
	tx, late := r.lateBelow(t, "display-1", edge)
	core := r.fails(t, "core-1")
	if err := tx.Commit(r.ctx); err != nil {
		t.Fatal(err)
	}
	sent := r.sent(t)
	for range 4 {
		r.sweep(t)
	}
	for id, n := range r.sent(t) {
		sent[id] += n
	}
	for _, a := range []*storage.Alarm{edge, late} {
		if got := r.root(t, a); got != "core-1" {
			t.Errorf("%s's alarm is under %q, want core-1", a.ComponentName, got)
		}
		if sent[a.ID] != 0 {
			t.Errorf("%s's alarm was sent %d times, want it quiet", a.ComponentName, sent[a.ID])
		}
	}
	if sent[core.ID] == 0 {
		t.Errorf("sent %v, want the core switch's alarm told", sent)
	}
}

// The core switch comes back and fails again before the edge switch's alarm is
// promoted. In between, the edge switch's alarm still names the first outage,
// so it reads as caused, but the chooser takes it as a root: a display that
// goes down then names it. The server itself names it for display-2 here, which
// commits in time.
func TestAnAlarmThatCommitsAsOneWithAClearedRootMovesFollowsIt(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	r.throughCore(t)
	first := r.down(t, "core-1")
	edge := r.down(t, "switch-1")
	if got := r.root(t, edge); got != "core-1" {
		t.Fatalf("the edge switch starts under %q, want core-1", got)
	}
	r.sent(t)
	readsReachable(t, r.ctx, r.gw, "core-1", "up")
	if a := r.alarm(t, "core-1", first.ID); a.ClearedAt == nil {
		t.Fatal("the first core outage did not close")
	}
	// What the server itself names for a display that goes down now.
	probe := r.down(t, "display-2")
	if a := r.alarm(t, "display-2", probe.ID); a.RootAlarmID != edge.ID {
		t.Fatalf("a display failing now names %q, want the edge switch's alarm", a.RootAlarmID)
	}
	if a := r.alarm(t, "switch-1", edge.ID); !a.Caused() {
		t.Fatal("the edge switch's alarm is a root already")
	}
	tx, late := r.lateBelow(t, "display-1", edge)
	again := r.fails(t, "core-1")
	if a := r.alarm(t, "switch-1", edge.ID); a.RootAlarmID != again.ID {
		t.Fatalf("the edge switch's alarm names %q, want the second core outage", a.RootAlarmID)
	}
	if err := tx.Commit(r.ctx); err != nil {
		t.Fatal(err)
	}
	for range 4 {
		r.sweep(t)
	}
	for _, a := range []*storage.Alarm{probe, late} {
		if got := r.root(t, a); got != "core-1" {
			t.Errorf("%s's alarm is under %q, want core-1", a.ComponentName, got)
		}
	}
	if sent := r.sent(t); sent[late.ID] != 0 {
		t.Errorf("the late alarm was sent %d times, want it quiet", sent[late.ID])
	}
}

// The same alarm, moved by the sweep instead: the core switch comes back, and
// the PDU that powers the edge switch is out too, so the sweep puts the edge
// switch's alarm under the PDU's.
func TestAnAlarmThatCommitsAsTheSweepMovesTheOneAboveItFollowsIt(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	r.throughCore(t)
	if _, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: "pdu-1"}, r.all, r.all, r.all, r.all, r.all); err != nil {
		t.Fatal(err)
	}
	core := r.down(t, "core-1")
	edge := r.down(t, "switch-1")
	r.down(t, "pdu-1")
	r.sent(t)
	readsReachable(t, r.ctx, r.gw, "core-1", "up")
	if _, err := r.conn.Exec(r.ctx, `update alarm set cleared_at = cleared_at - interval '1 minute' where id = $1::uuid`, core.ID); err != nil {
		t.Fatal(err)
	}
	probe := r.down(t, "display-2")
	if a := r.alarm(t, "display-2", probe.ID); a.RootAlarmID != edge.ID {
		t.Fatalf("a display failing now names %q, want the edge switch's alarm", a.RootAlarmID)
	}
	tx, late := r.lateBelow(t, "display-1", edge)
	// The lead to the PDU is recorded after the display was read.
	if _, err := storagetest.Connect(r.ctx, r.gw, "", "switch-1", storagetest.Link{Upstream: "pdu-1", Kind: connection.KindPowerCord, Port: "1"}, r.all); err != nil {
		t.Fatal(err)
	}
	r.sweep(t)
	if got := r.root(t, edge); got != "pdu-1" {
		t.Fatalf("the edge switch's alarm is under %q, want pdu-1", got)
	}
	if err := tx.Commit(r.ctx); err != nil {
		t.Fatal(err)
	}
	for range 4 {
		r.sweep(t)
	}
	if got := r.root(t, late); got != "pdu-1" {
		t.Errorf("the late alarm is under %q, want pdu-1", got)
	}
}

// Two moves in a row while the display's alarm waits to commit: the edge
// switch's alarm goes under the core's, then both go under the server's.
func TestAnAlarmThatCommitsAfterTwoMovesFollowsBoth(t *testing.T) {
	t.Parallel()
	for _, sweepBetween := range []bool{false, true} {
		r := newCauseRig(t)
		r.throughCore(t)
		if _, err := storagetest.Connect(r.ctx, r.gw, "", "core-1", storagetest.Link{Upstream: "server-1", Kind: storage.DependencyHost}, r.all); err != nil {
			t.Fatal(err)
		}
		r.bound(t, "core-1", "server-1")
		edge := r.down(t, "switch-1")
		tx, late := r.lateBelow(t, "display-1", edge)
		r.fails(t, "core-1")
		if sweepBetween {
			r.sweep(t)
			r.sweep(t)
		}
		r.fails(t, "server-1")
		if got := r.root(t, edge); got != "server-1" {
			t.Fatalf("the edge switch's alarm is under %q, want server-1", got)
		}
		if err := tx.Commit(r.ctx); err != nil {
			t.Fatal(err)
		}
		for range 4 {
			r.sweep(t)
		}
		if got := r.root(t, late); got != "server-1" {
			t.Errorf("sweep between %v: the late alarm is under %q, want server-1", sweepBetween, got)
		}
	}
}

// The core switch is coming back as the server above it goes down. The edge
// switch's alarm stays under the core's until that has cleared, so it is not
// moved off a root that is clearing at that moment: the sweep moves it after,
// and a display's alarm that commits later follows it.
func TestAnAlarmThatCommitsAsTheRootAboveItClearsFollowsIt(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	r.throughCore(t)
	if _, err := storagetest.Connect(r.ctx, r.gw, "", "core-1", storagetest.Link{Upstream: "server-1", Kind: storage.DependencyHost}, r.all); err != nil {
		t.Fatal(err)
	}
	r.bound(t, "server-1")
	core, edge := r.down(t, "core-1"), r.down(t, "switch-1")
	clearing, err := r.conn.Begin(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = clearing.Rollback(r.ctx) }()
	if _, err := clearing.Exec(r.ctx, `update alarm set cleared_at = now() - interval '1 minute' where id = $1::uuid`, core.ID); err != nil {
		t.Fatal(err)
	}
	r.fails(t, "server-1")
	if a := r.alarm(t, "switch-1", edge.ID); a.RootAlarmID != core.ID {
		t.Fatalf("the edge switch's alarm names %q, want the core's while that is clearing", a.RootAlarmID)
	}
	if err := clearing.Commit(r.ctx); err != nil {
		t.Fatal(err)
	}
	r.sent(t)
	tx, late := r.lateBelow(t, "display-1", edge)
	r.sweep(t)
	if got := r.root(t, edge); got != "server-1" {
		t.Fatalf("the edge switch's alarm is under %q, want server-1", got)
	}
	if err := tx.Commit(r.ctx); err != nil {
		t.Fatal(err)
	}
	for range 4 {
		r.sweep(t)
	}
	if got := r.root(t, late); got != "server-1" {
		t.Errorf("the late alarm is under %q, want server-1", got)
	}
	if sent := r.sent(t); sent[late.ID] != 0 {
		t.Errorf("the late alarm was sent %d times, want it quiet", sent[late.ID])
	}
}

// Two servers on one database take in the same alarms at once, each round
// putting an outage above them, while both sweep, and then both deliver. No one
// waits for another in a ring, and in the end every alarm names the top one.
func TestTwoServersMoveTheSameAlarmsWithoutBlockingEachOther(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	r.throughCore(t)
	if _, err := storagetest.Connect(r.ctx, r.gw, "", "core-1", storagetest.Link{Upstream: "server-1", Kind: storage.DependencyHost}, r.all); err != nil {
		t.Fatal(err)
	}
	other, err := storage.NewPG(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	all := []string{"server-1", "core-1", "switch-1", "display-1", "display-2", "decoder-1"}
	r.bound(t, all...)
	ctx, cancel := context.WithTimeout(r.ctx, 90*time.Second)
	defer cancel()
	// Each component reports to one of the two servers.
	to := map[string]*storage.PG{"switch-1": r.gw, "display-2": r.gw, "core-1": r.gw, "display-1": other, "decoder-1": other, "server-1": other}
	fail := func(comp string) func() error {
		return func() error {
			return insertProperties(ctx, to[comp], []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: comp,
				Key: correlate.ReachableKey, Instance: "tcp", Value: "down", TS: time.Now().UTC()}})
		}
	}
	sweeps := func(gw *storage.PG) func() error {
		return func() error {
			for range 4 {
				if err := gw.SweepEventRules(ctx, time.Now()); err != nil {
					return err
				}
			}
			return nil
		}
	}
	delivers := func(gw *storage.PG) func() error {
		return func() error {
			for range 20 {
				if _, err := gw.DeliverNext(ctx, func(context.Context, storage.NotificationSend) storage.SendResult {
					return storage.SendResult{OK: true, Status: 200}
				}); err != nil {
					return err
				}
			}
			return nil
		}
	}
	for range 5 {
		runTogether(t, fail("switch-1"), fail("display-1"), fail("display-2"), fail("decoder-1"), sweeps(r.gw), sweeps(other))
		runTogether(t, fail("core-1"), fail("server-1"), sweeps(r.gw), sweeps(other))
		runTogether(t, delivers(r.gw), delivers(other), sweeps(r.gw), sweeps(other))
		for range 4 {
			r.sent(t)
			r.sweep(t)
		}
		for _, comp := range all[1:] {
			if got := r.root(t, r.raisedBy(t, comp, "reachability-lost")); got != "server-1" {
				t.Errorf("%s's alarm is under %q, want server-1", comp, got)
			}
		}
		for _, comp := range all {
			readsReachable(t, r.ctx, to[comp], comp, "up")
		}
		r.sweep(t)
		r.sent(t)
	}
	// A write that Postgres stopped to break a ring may be tried again and
	// report nothing, so the database's own count is asked. A connection adds
	// what it counted when it ends.
	other.Close()
	r.gw.Close()
	for open := 1; open > 0; {
		if err := r.conn.QueryRow(ctx, `select count(*) from pg_stat_activity where datname = current_database() and pid <> pg_backend_pid()`).Scan(&open); err != nil {
			t.Fatal(err)
		}
	}
	var rings int
	if err := r.conn.QueryRow(r.ctx, `select deadlocks from pg_stat_database where datname = current_database()`).Scan(&rings); err != nil {
		t.Fatal(err)
	}
	if rings != 0 {
		t.Errorf("Postgres broke %d deadlocks, want none", rings)
	}
}
