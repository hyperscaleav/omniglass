package storage_test

import (
	"slices"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// kept_record marks which of a service's instances are its records', so its own
// reads leave their rows out (#3820). A mark lasts as long as something is left
// for it to mark, and no longer: a service that names its records by ids that
// change would grow the table for good.
func TestRetentionPrunesAKeptRecordOnlyOnceItMarksNothing(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t) // zr-1 is linked to proj-1, live
	old := time.Now().UTC().AddDate(-1, 0, 0)
	note := func(values ...string) {
		t.Helper()
		r.exec(t, `insert into kept_record (service_id, key_id, value, first_kept_at)
			select $1::uuid, (select id from property_type where name = 'ucc-room-id'), v, $3 from unnest($2::text[]) v on conflict do nothing`, r.service, values, old)
	}
	kept := func() []string {
		t.Helper()
		got := r.rows(t, `select value from kept_record where service_id = $1::uuid`, r.service)
		slices.Sort(got)
		return got
	}
	prune := func(limit int) int64 {
		t.Helper()
		n, err := r.gw.PruneKeptRecords(r.ctx, time.Now().UTC().AddDate(0, 0, -30), limit)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	at := func(value string) string { return r.rec(t, value) }
	// Each of these still marks something.
	r.keepPropertyFor(t, r.service, "", "has-value", "power-state", "on")
	r.exec(t, `insert into metric_series (metric_type_id, owner_kind, component_id, instance, provenance, source)
		values ((select id from metric_type where name = 'light-source-hours'), 'component', $1::uuid, $2, 'observed', 'feed')`, r.service, at("has-metric"))
	r.exec(t, `insert into event (owner_kind, component_id, event_type_id, instance, message, provenance, source)
		values ('component', $1::uuid, (select id from event_type limit 1), $2, 'm', 'observed', 'feed')`, r.service, at("has-event"))
	if err := r.gw.InsertLogLines(r.ctx, []storage.LogLineWrite{
		{OwnerKind: "component", OwnerID: r.service, Instance: at("has-line"), Source: "syslog", Message: "m"},
		{OwnerKind: "component", OwnerID: r.service, Instance: at("has-part") + "/mic-1", Source: "syslog", Message: "m"},
		{OwnerKind: "component", OwnerID: r.service, Instance: at("with/slash"), Source: "syslog", Message: "m"}}); err != nil {
		t.Fatal(err)
	}
	r.exec(t, `insert into unmatched_record (upstream_component_id, key_id, value, heard_count, first_heard_at, last_heard_at)
		values ($1::uuid, (select id from property_type where name = 'ucc-room-id'), 'is-unmatched', 1, now(), now())`, r.service)
	ended, err := r.gw.CreateRelationship(r.ctx, "", manage("meetings-cloud", "is-ended", r.projectorN), allRelScopes())
	if err != nil {
		t.Fatal(err)
	}
	if err := r.gw.EndRelationship(r.ctx, "", ended.ID, allRelScopes()); err != nil {
		t.Fatal(err)
	}
	needed := []string{"has-event", "has-line", "has-metric", "has-part", "has-value", "is-ended", "is-unmatched", "with/slash", "zr-1"}
	note(needed...)
	r.exec(t, `update kept_record set first_kept_at = $2 where service_id = $1::uuid`, r.service, old)
	note("spent-1", "spent-2", "spent-3")
	r.exec(t, `insert into kept_record (service_id, key_id, value) values ($1::uuid, (select id from property_type where name = 'ucc-room-id'), 'too-new')`, r.service)

	// Bounded: a call takes at most its limit, and the next the rest.
	if n := prune(2); n != 2 {
		t.Errorf("a prune of at most 2 took %d", n)
	}
	if n := prune(100); n != 1 {
		t.Errorf("the next prune took %d, want the 1 left", n)
	}
	if n := prune(100); n != 0 {
		t.Errorf("a prune with nothing spent took %d", n)
	}
	want := slices.Sorted(slices.Values(append(slices.Clone(needed), "too-new")))
	if got := kept(); !slices.Equal(got, want) {
		t.Errorf("the kept records are %v, want %v", got, want)
	}
	// What a mark guards goes, and then the mark does.
	r.exec(t, `delete from log_line where component_id = $1::uuid`, r.service)
	if n := prune(100); n != 3 {
		t.Errorf("%d kept records went with their last lines, want 3", n)
	}
}

// A landing finds its record noted already and goes on to write rows under it.
// A prune between the two would leave rows nothing marks, so it waits for the
// landing, or leaves the service for the next pass.
func TestAKeptRecordIsNotPrunedUnderALanding(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t)
	r.exec(t, `insert into kept_record (service_id, key_id, value, first_kept_at)
		values ($1::uuid, (select id from property_type where name = 'ucc-room-id'), 'spent', now() - interval '1 year')`, r.service)
	tx, err := connectDSN(t, r.dsn).Begin(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(r.ctx) }()
	// What a landing takes before it writes a record's rows (lockRecordServices).
	if _, err := tx.Exec(r.ctx, `select 1 from component where id = $1::uuid for key share`, r.service); err != nil {
		t.Fatal(err)
	}
	if n, err := r.gw.PruneKeptRecords(r.ctx, time.Now(), 100); err != nil || n != 0 {
		t.Errorf("a prune beside a landing took %d (%v), want none and no error", n, err)
	}
	if err := tx.Rollback(r.ctx); err != nil {
		t.Fatal(err)
	}
	if n, err := r.gw.PruneKeptRecords(r.ctx, time.Now(), 100); err != nil || n != 1 {
		t.Errorf("the next prune took %d (%v), want the 1 spent mark", n, err)
	}
}
