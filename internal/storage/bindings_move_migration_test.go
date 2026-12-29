package storage_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/db"
	"github.com/hyperscaleav/omniglass/internal/migrate"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// Every identity binding becomes one relationship (a booking service's binding
// of a room a schedules row, any other a manages row) and every
// unbound identity one unmatched record, then both old tables go (#3633).
// These tests stand a database at the schema before the move, fill the old
// tables as the old server did, migrate forward, and compare.

const bindingsMoveVersion = "20261217140005"

const bindingsMoveFile = "migrations/20261217140005_bindings_become_relationships.sql"

// oldStore is a database one step below the move: 3 services, 40 systems and
// 40 components with 1,200 bindings between them, 700 unbound identities, one
// record both stores hold, and the audit rows the old server wrote.
type oldStore struct {
	dsn  string
	conn *pgx.Conn
	// person is the operator who made every fifth binding.
	person string
}

// bindingRow is one relationship as either store holds it.
type bindingRow struct {
	ID, Service, Key, Value, Kind, About string
	CreatedAt                            time.Time
}

func plantOldStore(t *testing.T) oldStore {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	dsn := storagetest.NewDSN(t)
	if err := migrate.RollbackBelow(dsn, bindingsMoveVersion); err != nil {
		t.Fatalf("roll back below the move: %v", err)
	}
	o := oldStore{dsn: dsn, conn: connectDSN(t, dsn)}
	newCommandFixture(t, o.conn)
	for _, sql := range []string{
		`insert into property_type (name, official, data_type) values ('t-room-id', false, 'string'), ('t-device-id', false, 'string')`,
		`insert into component (name, product_id) select n, (select id from product where name = 'generic-device')
			from (select 'svc-' || i as n from generate_series(1, 3) i union all select 'dev-' || i from generate_series(1, 40) i) x`,
		`insert into system (name) select 'room-' || i from generate_series(1, 40) i`,
		// Rooms by t-room-id on every service, devices by t-device-id, and the
		// same value under both keys, which is two records.
		`insert into identity_binding (upstream_component_id, property_type_id, value, owner_kind, system_id, created_at)
			select c.id, pt.id, 'R-' || i, 'system', s.id, timestamptz '2026-11-01' + i * interval '1 hour'
			from generate_series(1, 200) i, component c, property_type pt, system s
			where c.name like 'svc-%' and pt.name = 't-room-id' and s.name = 'room-' || (i % 40 + 1)`,
		`insert into identity_binding (upstream_component_id, property_type_id, value, owner_kind, component_id, created_at)
			select c.id, pt.id, 'R-' || i, 'component', d.id, timestamptz '2026-11-02' + i * interval '1 minute'
			from generate_series(1, 200) i, component c, property_type pt, component d
			where c.name like 'svc-%' and pt.name = 't-device-id' and d.name = 'dev-' || (i % 40 + 1)`,
		`insert into unbound_identity (upstream_component_id, property_type_id, value, heard_count, first_heard_at, last_heard_at, carried_type_ids)
			select c.id, pt.id, 'U-' || i, i, now() - interval '6 days', now() - i * interval '1 minute', array[pt.id, c.id]
			from generate_series(1, 350) i, component c, property_type pt
			where c.name in ('svc-1', 'svc-2') and pt.name = 't-room-id'`,
	} {
		mustExec(t, o.conn, sql)
	}
	if err := o.conn.QueryRow(context.Background(), `insert into users (kind) values ('machine') returning id::text`).Scan(&o.person); err != nil {
		t.Fatalf("person: %v", err)
	}
	// The audit rows the old server wrote with each binding: the seed's name
	// nobody, every fifth a person's, every seventh by a person since deleted,
	// and every eleventh first the seed's and then moved by a person.
	mustExec(t, o.conn, `insert into audit_log (verb, resource, resource_id, actor_user_id, actor_username)
		select 'create', 'identity_binding', b.id::text,
			case when n % 5 = 0 then $1::uuid end, case when n % 5 = 0 then 'olga' when n % 7 = 0 then 'gone' end
		from (select id, row_number() over (order by id) as n from identity_binding) b order by n`, o.person)
	mustExec(t, o.conn, `insert into audit_log (verb, resource, resource_id, actor_user_id, actor_username)
		select 'update', 'identity_binding', b.id::text, $1::uuid, 'olga'
		from (select id, row_number() over (order by id) as n from identity_binding) b where n % 11 = 0`, o.person)
	return o
}

func collect[T any](t *testing.T, conn *pgx.Conn, sql string, args ...any) []T {
	t.Helper()
	rows, err := conn.Query(context.Background(), sql, args...)
	if err != nil {
		t.Fatalf("%v\n%s", err, sql)
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[T])
	if err != nil {
		t.Fatalf("%v\n%s", err, sql)
	}
	return out
}

func (o oldStore) scalar(t *testing.T, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := o.conn.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatalf("%v\n%s", err, sql)
	}
	return n
}

func (o oldStore) scalarText(t *testing.T, sql string, args ...any) string {
	t.Helper()
	var v string
	if err := o.conn.QueryRow(context.Background(), sql, args...).Scan(&v); err != nil {
		t.Fatalf("%v\n%s", err, sql)
	}
	return v
}

const oldBindingsSQL = `select id::text, upstream_component_id::text, property_type_id::text, value, owner_kind, coalesce(component_id, system_id)::text, created_at
	from identity_binding order by id`

const liveManagesSQL = `select id::text, upstream_component_id::text, key_id::text, value,
	case when downstream_system_id is not null then 'system' else 'component' end,
	coalesce(downstream_component_id, downstream_system_id)::text, created_at
	from manages_relationship where ended_at is null and upstream_instance = value and downstream_instance is null order by id`

type unmatchedRow struct {
	Service, Key, Value string
	Count               int64
	First, Last         time.Time
	Carried             string
}

// TestEveryBindingBecomesOneManagesRelationship: row for row, each old
// binding is one live manages relationship with the same id, service, key,
// value, system or component and time made; each unbound identity is one
// unmatched record with every column; and the old tables are gone.
func TestEveryBindingBecomesOneManagesRelationship(t *testing.T) {
	t.Parallel()
	o := plantOldStore(t)
	before := collect[bindingRow](t, o.conn, oldBindingsSQL)
	unbound := collect[unmatchedRow](t, o.conn, `select upstream_component_id::text, property_type_id::text, value, heard_count, first_heard_at, last_heard_at, carried_type_ids::text
		from unbound_identity order by 1, 2, 3`)
	if len(before) != 1200 || len(unbound) != 700 {
		t.Fatalf("planted %d bindings and %d unbound identities, want 1200 and 700", len(before), len(unbound))
	}
	if err := migrate.Run(o.dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}
	after := collect[bindingRow](t, o.conn, liveManagesSQL)
	if len(after) != len(before) {
		t.Fatalf("%d live manages relationships, want one per binding, %d", len(after), len(before))
	}
	for i := range before {
		if b, a := before[i], after[i]; !a.CreatedAt.Equal(b.CreatedAt) || a.ID != b.ID || a.Service != b.Service || a.Key != b.Key || a.Value != b.Value || a.Kind != b.Kind || a.About != b.About {
			t.Fatalf("binding %+v became %+v", b, a)
		}
	}
	unmatched := collect[unmatchedRow](t, o.conn, `select upstream_component_id::text, key_id::text, value, heard_count, first_heard_at, last_heard_at, carried_type_ids::text
		from unmatched_record order by 1, 2, 3`)
	if len(unmatched) != len(unbound) {
		t.Fatalf("%d unmatched records, want one per unbound identity, %d", len(unmatched), len(unbound))
	}
	for i := range unbound {
		if b, a := unbound[i], unmatched[i]; !a.First.Equal(b.First) || !a.Last.Equal(b.Last) || a.Service != b.Service || a.Key != b.Key || a.Value != b.Value || a.Count != b.Count || a.Carried != b.Carried {
			t.Fatalf("unbound identity %+v became %+v", b, a)
		}
	}
	if n := o.scalar(t, `select count(*) from pg_class where relname in ('identity_binding', 'unbound_identity')`); n != 0 {
		t.Errorf("%d of the old tables are still here", n)
	}
}

// TestABookingServicesBindingOfARoomBecomesASchedulesRow: a binding under a
// booking service's room key (sched-room-id or the lab's booking-room-id) to
// a system becomes a schedules row with the binding's id, ends, record and
// time made, and its history says schedules. The same key bound to a
// component stays a manages row, since a schedules row reaches only a system.
func TestABookingServicesBindingOfARoomBecomesASchedulesRow(t *testing.T) {
	t.Parallel()
	o := plantOldStore(t)
	mustExec(t, o.conn, `insert into property_type (name, official, data_type)
		select n, false, 'string' from unnest(array['sched-room-id', 'booking-room-id']) n
		where not exists (select 1 from property_type where name = n)`)
	mustExec(t, o.conn, `insert into identity_binding (upstream_component_id, property_type_id, value, owner_kind, system_id, created_at)
		select c.id, pt.id, 'B-' || pt.name, 'system', s.id, timestamptz '2026-11-03'
		from component c, property_type pt, system s
		where c.name = 'svc-3' and pt.name in ('sched-room-id', 'booking-room-id') and s.name = 'room-7'`)
	mustExec(t, o.conn, `insert into identity_binding (upstream_component_id, property_type_id, value, owner_kind, component_id, created_at)
		select c.id, pt.id, 'B-panel', 'component', d.id, timestamptz '2026-11-04'
		from component c, property_type pt, component d
		where c.name = 'svc-3' and pt.name = 'booking-room-id' and d.name = 'dev-7'`)
	type booked struct{ ID, Service, Key, Value, System string }
	want := collect[booked](t, o.conn, `select b.id::text, b.upstream_component_id::text, b.property_type_id::text, b.value, b.system_id::text
		from identity_binding b join property_type pt on pt.id = b.property_type_id
		where pt.name in ('sched-room-id', 'booking-room-id') and b.system_id is not null order by b.id`)
	panel := o.scalarText(t, `select b.id::text from identity_binding b where b.value = 'B-panel'`)
	if err := migrate.Run(o.dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}
	got := collect[booked](t, o.conn, `select id::text, upstream_component_id::text, key_id::text, value, downstream_system_id::text
		from schedules_relationship where ended_at is null and upstream_instance = value and created_at = timestamptz '2026-11-03' order by id`)
	if len(want) != 2 || !slices.Equal(got, want) {
		t.Fatalf("schedules rows = %+v, want the two room bindings %+v", got, want)
	}
	if n := o.scalar(t, `select count(*) from schedules_relationship`); n != 2 {
		t.Errorf("%d schedules rows, want only the two room bindings", n)
	}
	if n := o.scalar(t, `select count(*) from manages_relationship where id::text = $1 and ended_at is null`, panel); n != 1 {
		t.Errorf("the booking key bound to a component is in %d live manages rows, want 1", n)
	}
	if n := o.scalar(t, `select count(*) from relationship_history h join schedules_relationship r on r.id = h.relationship_id
		where h.relationship_type = 'schedules' and h.change = 'created' and h.at = r.created_at and h.downstream_kind = 'system'`); n != 2 {
		t.Errorf("%d schedules rows have their created history, want 2", n)
	}
	if n := o.scalar(t, `select count(*) from relationship where relationship_type = 'schedules'`); n != 2 {
		t.Errorf("the list holds %d schedules relationships, want 2", n)
	}
	if n := o.scalar(t, `select count(*) from manages_relationship_live l join schedules_relationship r on r.id = l.relationship_id`); n != 0 {
		t.Errorf("%d schedules rows were given a presence, want none", n)
	}
}

// TestAMovedRelationshipSaysHowItWasMade: the audit row written with a binding
// says who made it. A person's latest write makes the relationship by hand,
// even one since deleted (the row keeps their name); a write that names
// nobody was the seed's, and so is a binding with no audit row, which nothing
// says a person made. The audit rows themselves are untouched, and still name
// the relationship by its id.
func TestAMovedRelationshipSaysHowItWasMade(t *testing.T) {
	t.Parallel()
	o := plantOldStore(t)
	mustExec(t, o.conn, `delete from audit_log where resource_id = (select max(id::text) from identity_binding)`)
	wantHand := o.scalar(t, `select count(*) from identity_binding b where (select coalesce(a.actor_username, '') <> '' from audit_log a
		where a.resource = 'identity_binding' and a.resource_id = b.id::text order by a.seq desc limit 1)`)
	audits := o.scalar(t, `select count(*) from audit_log where resource = 'identity_binding'`)
	if err := migrate.Run(o.dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}
	hand := o.scalar(t, `select count(*) from manages_relationship where by = 'hand'`)
	seeded := o.scalar(t, `select count(*) from manages_relationship where by = 'seed'`)
	if hand != wantHand || hand == 0 || hand+seeded != 1200 {
		t.Errorf("%d by hand and %d by the seed, want %d by hand and the rest the seed's", hand, seeded, wantHand)
	}
	if n := o.scalar(t, `select count(*) from manages_relationship r join audit_log a on a.resource_id = r.id::text and a.resource = 'identity_binding'
		where r.by = 'seed' and a.actor_username is not null`); n != 0 {
		t.Errorf("%d relationships a person made read as the seed's", n)
	}
	if n := o.scalar(t, `select count(*) from audit_log a join manages_relationship r on r.id::text = a.resource_id where a.resource = 'identity_binding'`); n != audits {
		t.Errorf("%d of the %d old audit rows still name a relationship", n, audits)
	}
	// The audit read finds them by the name they were written under, and only
	// them: an old row reads as what it was.
	gw, err := storage.NewPG(context.Background(), o.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	rows, err := gw.ListAuditLog(context.Background(), storage.AuditFilter{Resource: "identity_binding", Limit: 5}, scope.Set{All: true})
	if err != nil || len(rows) != 5 || rows[0].Resource != "identity_binding" || rows[0].CurrentResource != "identity_binding" || rows[0].ActorName != "olga" {
		t.Errorf("the audit trail read by identity_binding = %+v (%v), want the bindings' rows under their own name, naming who wrote them", rows, err)
	}
	if rows, err := gw.ListAuditLog(context.Background(), storage.AuditFilter{Resource: "relationship", Limit: 5}, scope.Set{All: true}); err != nil || len(rows) != 0 {
		t.Errorf("the audit trail read by relationship = %+v (%v), want no binding's row", rows, err)
	}
}

// TestAMovedRelationshipKeepsItsNames: each moved relationship has one history
// row, dated when the binding was made and naming both ends and the record, so
// the history of one whose system, component or service is deleted later still
// says what it joined.
func TestAMovedRelationshipKeepsItsNames(t *testing.T) {
	t.Parallel()
	o := plantOldStore(t)
	if err := migrate.Run(o.dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}
	if n := o.scalar(t, `select count(*) from relationship_history`); n != 1200 {
		t.Fatalf("%d history rows, want one per relationship", n)
	}
	if n := o.scalar(t, `select count(*) from manages_relationship r
		join relationship_history h on h.relationship_id = r.id and h.change = 'created' and h.at = r.created_at and h.by = r.by and h.ended_at is null
		join component u on u.id = r.upstream_component_id and u.name = h.upstream_name
		left join component dc on dc.id = r.downstream_component_id left join system ds on ds.id = r.downstream_system_id
		join property_type pt on pt.id = r.key_id
		where h.downstream_name = coalesce(dc.name, ds.name) and h.extra = jsonb_build_object('key', pt.name, 'value', r.value)`); n != 1200 {
		t.Fatalf("%d history rows name both ends and the record at the time it was made, want 1200", n)
	}
	mustExec(t, o.conn, `delete from system where name = 'room-7'`)
	mustExec(t, o.conn, `delete from component where name = 'svc-3'`)
	if n := o.scalar(t, `select count(*) from relationship_history where change = 'deleted' and (upstream_name = '' or downstream_name = '' or extra ->> 'key' is null)`); n != 0 {
		t.Errorf("%d deletes lost a name", n)
	}
	// room-7 is observed on five records by each of the three services.
	if n := o.scalar(t, `select count(*) from relationship_history where change = 'deleted' and downstream_name = 'room-7'`); n != 15 {
		t.Errorf("room-7's delete left %d history rows naming it, want 15", n)
	}
	if n := o.scalar(t, `select count(*) from relationship_history where change = 'deleted' and upstream_name = 'svc-3'`); n != 400 {
		t.Errorf("svc-3's delete left %d history rows naming it, want 400", n)
	}
}

// TestARecordInBothStoresLosesNeitherRow: the old server never put one record
// in both stores, but if one is, the relationship goes on placing it and the
// binding moves as one that ended, with its own history, so neither is lost
// and the record still has one subject.
func TestARecordInBothStoresLosesNeitherRow(t *testing.T) {
	t.Parallel()
	o := plantOldStore(t)
	mustExec(t, o.conn, `insert into manages_relationship (upstream_component_id, upstream_instance, downstream_system_id, key_id, value, by)
		select b.upstream_component_id, b.value, (select id from system where name = 'room-40'), b.property_type_id, b.value, 'hand'
		from identity_binding b join component c on c.id = b.upstream_component_id join property_type pt on pt.id = b.property_type_id
		where c.name = 'svc-1' and pt.name = 't-room-id' and b.value = 'R-3'`)
	var kept, binding string
	if err := o.conn.QueryRow(context.Background(), `select r.id::text, b.id::text from manages_relationship r join identity_binding b
		on b.upstream_component_id = r.upstream_component_id and b.property_type_id = r.key_id and b.value = r.value`).Scan(&kept, &binding); err != nil {
		t.Fatal(err)
	}
	if err := migrate.Run(o.dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}
	if n := o.scalar(t, `select count(*) from manages_relationship`); n != 1201 {
		t.Fatalf("%d relationships, want the 1200 bindings and the one that was here", n)
	}
	if n := o.scalar(t, `select count(*) from manages_relationship where id = $1 and ended_at is null`, kept); n != 1 {
		t.Error("the relationship that placed the record no longer does")
	}
	if n := o.scalar(t, `select count(*) from manages_relationship r join relationship_history h on h.relationship_id = r.id
		where r.id = $1 and r.ended_at is not null and ((h.change = 'created' and h.at = r.created_at and h.ended_at is null)
			or (h.change = 'ended' and h.at = r.ended_at and h.ended_at = r.ended_at and h.downstream_name = 'room-4'))`, binding); n != 2 {
		t.Errorf("the binding's relationship has %d history rows that say it was made then ended, want 2", n)
	}
}

// TestMovingTheBindingsTwiceChangesNothing: the file run again over a migrated
// database changes no row, and rolling it back puts every binding and unbound
// identity back where the older server reads them, ready to move again.
func TestMovingTheBindingsTwiceChangesNothing(t *testing.T) {
	t.Parallel()
	o := plantOldStore(t)
	before := collect[bindingRow](t, o.conn, oldBindingsSQL)
	if err := migrate.Run(o.dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}
	image := func() string {
		var s string
		if err := o.conn.QueryRow(context.Background(), `select md5((select string_agg(r::text, '|' order by id) from manages_relationship r)
			|| (select string_agg(h::text, '|' order by id) from relationship_history h)
			|| (select string_agg(u::text, '|' order by upstream_component_id, key_id, value) from unmatched_record u))`).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	want := image()
	raw, err := db.FS.ReadFile(bindingsMoveFile)
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(raw), "-- migrate:down")
	for i := 1; i <= 2; i++ {
		mustExec(t, o.conn, strings.TrimPrefix(up, "-- migrate:up"))
		if got := image(); got != want {
			t.Fatalf("run %d of the move over a migrated database changed a row", i)
		}
	}

	if err := migrate.RollbackBelow(o.dsn, bindingsMoveVersion); err != nil {
		t.Fatalf("roll back: %v", err)
	}
	back := collect[bindingRow](t, o.conn, oldBindingsSQL)
	if len(back) != len(before) {
		t.Fatalf("%d bindings after the rollback, want %d", len(back), len(before))
	}
	for i := range before {
		if fmt.Sprint(before[i]) != fmt.Sprint(back[i]) {
			t.Fatalf("binding %+v came back as %+v", before[i], back[i])
		}
	}
	if n := o.scalar(t, `select (select count(*) from manages_relationship) + (select count(*) from relationship_history)`); n != 0 {
		t.Errorf("the rollback left %d relationship rows", n)
	}
	if n := o.scalar(t, `select count(*) from unbound_identity`); n != 700 {
		t.Errorf("%d unbound identities after the rollback, want 700", n)
	}
	if err := migrate.Run(o.dsn); err != nil {
		t.Fatalf("migrate forward again: %v", err)
	}
	if got := image(); o.scalar(t, `select count(*) from manages_relationship where ended_at is null`) != 1200 || got == "" {
		t.Errorf("the second move left %d live relationships, want 1200", o.scalar(t, `select count(*) from manages_relationship where ended_at is null`))
	}
}

// TestEveryRecordLandsWhereItsBindingSent: each record every service reports
// is about the same system or component after the move as its binding said
// before it, resolved by the server's own read, and an unbound one is still
// about nothing.
func TestEveryRecordLandsWhereItsBindingSent(t *testing.T) {
	t.Parallel()
	o := plantOldStore(t)
	type route struct{ Service, Key, Value, Kind, About string }
	before := collect[route](t, o.conn, `select b.upstream_component_id::text, pt.name, b.value, b.owner_kind, coalesce(b.component_id, b.system_id)::text
		from identity_binding b join property_type pt on pt.id = b.property_type_id`)
	asks := map[string][]storage.IdentityKey{}
	for _, r := range before {
		asks[r.Service] = append(asks[r.Service], storage.IdentityKey{Key: r.Key, Value: r.Value})
	}
	for s := range asks {
		asks[s] = append(asks[s], storage.IdentityKey{Key: "t-room-id", Value: "U-1"})
	}
	if err := migrate.Run(o.dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}
	gw, err := storage.NewPG(context.Background(), o.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	got, err := gw.ResolveRecordOwners(context.Background(), asks)
	if err != nil {
		t.Fatal(err)
	}
	placed := 0
	for _, res := range got {
		placed += len(res.Owners)
	}
	if placed != len(before) {
		t.Errorf("%d records are about something, want the %d bound ones", placed, len(before))
	}
	for _, r := range before {
		o := got[r.Service].Owners[storage.IdentityKey{Key: r.Key, Value: r.Value}]
		if o.Kind != r.Kind || o.ID != r.About || o.RelationshipID == "" {
			t.Fatalf("%s=%s on %s is about %+v, its binding said %s %s", r.Key, r.Value, r.Service, o, r.Kind, r.About)
		}
	}
}

// The two branches of slice 2 each wrote migrations, so this one sorts before
// one a database may already hold (#3633).
const pushedServicesVersion = "20261217150000"

const pushedServicesFile = "migrations/20261217150000_pushed_services.sql"

// schemaSQL is the whole public schema as text, one line per thing: columns in
// order (numbered by their place among the live columns, since a column a
// rollback dropped leaves its attnum behind), constraints, indexes, views, functions and triggers.
const schemaSQL = `select line from (
	select format('column %s.%s %s %s null=%s default=%s', c.relname, row_number() over (partition by c.oid order by a.attnum), a.attname, format_type(a.atttypid, a.atttypmod), not a.attnotnull, pg_get_expr(d.adbin, d.adrelid)) as line
		from pg_class c join pg_attribute a on a.attrelid = c.oid and a.attnum > 0 and not a.attisdropped
		left join pg_attrdef d on d.adrelid = c.oid and d.adnum = a.attnum
		where c.relnamespace = 'public'::regnamespace and c.relkind in ('r', 'p', 'v', 'm')
	union all select format('constraint %s.%s %s', conrelid::regclass, conname, pg_get_constraintdef(oid)) from pg_constraint where connamespace = 'public'::regnamespace
	union all select 'index ' || indexdef from pg_indexes where schemaname = 'public'
	union all select format('view %s %s', viewname, definition) from pg_views where schemaname = 'public'
	union all select format('function %s', pg_get_functiondef(oid)) from pg_proc where pronamespace = 'public'::regnamespace and prokind in ('f', 'p')
	union all select format('trigger %s', pg_get_triggerdef(t.oid)) from pg_trigger t join pg_class c on c.oid = t.tgrelid
		where c.relnamespace = 'public'::regnamespace and not t.tgisinternal
) x order by line`

// TestMovingTheBindingsLateEndsAtTheSameSchema: a database that took every
// other migration first, the later pushed services one too, still takes the
// move, and ends with the schema a fresh database has. A manages relationship
// made by hand before the move is untouched, and the binding for the same
// record moves as an ended row, so the record still has one subject.
func TestMovingTheBindingsLateEndsAtTheSameSchema(t *testing.T) {
	t.Parallel()
	o := plantOldStore(t)
	raw, err := db.FS.ReadFile(pushedServicesFile)
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(raw), "-- migrate:down")
	mustExec(t, o.conn, strings.TrimPrefix(up, "-- migrate:up"))
	mustExec(t, o.conn, `insert into schema_migrations (version) values ($1)`, pushedServicesVersion)
	// The service manages the very device its binding for the same record names.
	mustExec(t, o.conn, `insert into manages_relationship (upstream_component_id, upstream_instance, downstream_component_id, key_id, value, by)
		select upstream_component_id, value, component_id, property_type_id, value, 'hand' from identity_binding
		where component_id is not null order by id limit 1`)

	if err := migrate.Run(o.dsn); err != nil {
		t.Fatalf("migrate the late move: %v", err)
	}
	if err := migrate.Check(o.dsn); err != nil {
		t.Errorf("the server refuses the database after the late move: %v", err)
	}
	type line struct{ Text string }
	late, fresh := collect[line](t, o.conn, schemaSQL), collect[line](t, connectDSN(t, storagetest.NewDSN(t)), schemaSQL)
	if len(fresh) < 1000 {
		t.Fatalf("read %d lines of schema, so the read is wrong", len(fresh))
	}
	count := map[string]int{}
	for _, l := range fresh {
		count[l.Text]++
	}
	for _, l := range late {
		count[l.Text]--
	}
	for text, n := range count {
		if n != 0 {
			t.Errorf("a fresh database holds this %+d times more than one that took the move late: %s", n, text)
		}
	}

	// The hand-made row keeps routing its record, so the binding for the same
	// record moved as an ended row: 1,199 moved and live, one by hand.
	if n := o.scalar(t, `select count(*) from relationship where relationship_type = 'manages'`); n != 1200 {
		t.Errorf("the list holds %d live manages relationships, want 1200", n)
	}
	if n := o.scalar(t, `select count(*) from manages_relationship where ended_at is not null`); n != 1 {
		t.Errorf("%d moved bindings ended, want the 1 whose record a hand-made row already routed", n)
	}
}

// TestAMovedRecordTakesTheTimeOfTheNewestValueItsServiceLanded: a binding kept
// no time of its own for when its service last reported the record, so a
// command through a manager would be refused as never reported until the
// service reported again, hours later for a service that pushes only on
// change. Each moved record takes the time of the newest value its service
// landed on its owner; a value another service landed counts for nothing; and
// a record with no value stays never reported (#3633).
func TestAMovedRecordTakesTheTimeOfTheNewestValueItsServiceLanded(t *testing.T) {
	t.Parallel()
	o := plantOldStore(t)
	mustExec(t, o.conn, `insert into property_type (name, official, data_type) values ('t-mode', false, 'string')`)
	// svc-1 landed a property on dev-2 (record R-1 of t-device-id), svc-2 a
	// later one on it, and svc-1 a metric on room-2 (record R-1 of t-room-id)
	// and an older property there too.
	mustExec(t, o.conn, `insert into property (owner_kind, component_id, property_type_id, value, provenance, source, upstream_component_id, ts)
		select 'component', d.id, pt.id, '"x"', 'observed', 'svc/ep', s.id, timestamptz '2026-12-01 10:00+00'
		from component d, component s, property_type pt where d.name = 'dev-2' and s.name = 'svc-1' and pt.name = 't-mode'`)
	mustExec(t, o.conn, `insert into property (owner_kind, component_id, property_type_id, value, provenance, source, upstream_component_id, ts)
		select 'component', d.id, pt.id, '"y"', 'observed', 'svc/ep', s.id, timestamptz '2026-12-03 10:00+00'
		from component d, component s, property_type pt where d.name = 'dev-2' and s.name = 'svc-2' and pt.name = 't-mode'`)
	mustExec(t, o.conn, `insert into property (owner_kind, system_id, property_type_id, value, provenance, source, upstream_component_id, ts)
		select 'system', d.id, pt.id, '"x"', 'observed', 'svc/ep', s.id, timestamptz '2020-01-01 08:00+00'
		from system d, component s, property_type pt where d.name = 'room-2' and s.name = 'svc-1' and pt.name = 't-mode'`)
	mustExec(t, o.conn, `with s as (insert into metric_series (metric_type_id, owner_kind, system_id, provenance, source, upstream_component_id)
			select (select id from metric_type limit 1), 'system', d.id, 'observed', 'svc/ep', c.id
			from system d, component c where d.name = 'room-2' and c.name = 'svc-1' returning id)
		insert into metric (series_id, ts, value) select id, ts, 1 from s, (values (date_trunc('minute', now()) - interval '1 hour'), (date_trunc('minute', now()) - interval '2 hours')) v(ts)`)
	// Read the newest metric's time from the row itself, before the move: a
	// minute that turns while the migrations run must not move the want.
	var newestAt time.Time
	if err := o.conn.QueryRow(context.Background(), `select max(m.ts) from metric m join metric_series s on s.id = m.series_id
		join component c on c.id = s.upstream_component_id where c.name = 'svc-1'`).Scan(&newestAt); err != nil {
		t.Fatal(err)
	}
	newestMetric := newestAt.UTC().Format("2006-01-02 15:04")
	// A later migration takes these times back where the record is in doubt
	// (#4186), as it is with no audit row. This is about the one that gives them.
	migrateBelow(t, o.conn, bindingsMoveVersion, metricSeriesDoubtVersion)
	reported := func(service, key, value string) string {
		t.Helper()
		var at *time.Time
		err := o.conn.QueryRow(context.Background(), `select l.last_reported_at from manages_relationship r
			join component c on c.id = r.upstream_component_id join property_type pt on pt.id = r.key_id
			left join manages_relationship_live l on l.relationship_id = r.id
			where c.name = $1 and pt.name = $2 and r.value = $3`, service, key, value).Scan(&at)
		if err != nil {
			t.Fatalf("%s %s %s: %v", service, key, value, err)
		}
		if at == nil {
			return "never"
		}
		return at.UTC().Format("2006-01-02 15:04")
	}
	for _, c := range []struct{ service, key, value, want string }{
		{"svc-1", "t-device-id", "R-1", "2026-12-01 10:00"}, // its own property, not svc-2's later one
		{"svc-1", "t-room-id", "R-1", newestMetric},         // its newest metric, over an older property
		{"svc-2", "t-device-id", "R-1", "2026-12-03 10:00"}, // svc-2's own
		{"svc-2", "t-room-id", "R-1", "never"},              // landed nothing on room-2
		{"svc-1", "t-device-id", "R-2", "never"},
	} {
		if got := reported(c.service, c.key, c.value); got != c.want {
			t.Errorf("%s's record %s %s last reported %s, want %s", c.service, c.key, c.value, got, c.want)
		}
	}
}
