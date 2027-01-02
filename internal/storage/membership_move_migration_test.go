package storage_test

import (
	"context"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/db"
	"github.com/hyperscaleav/omniglass/internal/migrate"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// Every system member becomes one membership and every slot assignment one
// slot fill, and a child system in a slot, which had no member row, becomes
// a member of the system whose slot it fills (#3636). The test stands a
// database just below the move, fills the old tables as the old server did,
// runs the move's backfill twice, migrates the rest of the way, and compares.

const membershipMoveVersion = "20261222161500"

const membershipMoveFile = "migrations/20261222161500_membership_and_slot_fills.sql"

func TestEveryMemberAndAssignmentMovesOnce(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	if err := migrate.RollbackBelow(dsn, membershipMoveVersion); err != nil {
		t.Fatalf("roll back below the move: %v", err)
	}
	conn := connectDSN(t, dsn)
	for _, sql := range []string{
		`insert into system (name) select 'room-' || i from generate_series(1, 30) i`,
		`insert into system (name, parent_id) select 'half-' || i, (select id from system where name = 'room-' || i) from generate_series(1, 10) i`,
		`insert into component (name, product_id) select 'dev-' || i, (select id from product where name = 'generic-device') from generate_series(1, 90) i`,
		// Each device in one room, its primary, made at its own time; every
		// third one in a second room too, not its primary.
		`insert into system_member (component_id, system_id, is_primary, created_at, updated_at)
			select c.id, s.id, true, timestamptz '2026-11-01' + i * interval '1 hour', timestamptz '2026-11-02' + i * interval '1 hour'
			from generate_series(1, 90) i join component c on c.name = 'dev-' || i join system s on s.name = 'room-' || (i % 30 + 1)`,
		`insert into system_member (component_id, system_id, is_primary, created_at)
			select c.id, s.id, false, timestamptz '2026-11-05' + i * interval '1 minute'
			from generate_series(3, 90, 3) i join component c on c.name = 'dev-' || i join system s on s.name = 'room-' || ((i + 7) % 30 + 1)`,
		`insert into system_slot (owner_kind, system_id, name, capacity) select 'system', id, 'display', 3 from system where name like 'room-%'`,
		`insert into system_slot (owner_kind, system_id, name, holds) select 'system', id, 'halves', 'systems' from system where name like 'room-%'`,
		// The first two members of each room fill its display slot, the
		// first with a route.
		`insert into system_slot_assignment (system_id, slot_id, component_id, position, route_instance, created_at)
			select x.system_id, sl.id, x.component_id, x.n, case when x.n = 1 then 'hdmi' || x.n end, timestamptz '2026-11-10' + x.n * interval '1 second'
			from (select m.system_id, m.component_id, row_number() over (partition by m.system_id order by m.component_id) n
			      from system_member m where m.is_primary) x
			join system_slot sl on sl.system_id = x.system_id and sl.name = 'display'
			where x.n <= 2`,
		// Each half fills its room's halves slot.
		`insert into system_slot_assignment (system_id, slot_id, child_system_id, position, created_at)
			select h.parent_id, sl.id, h.id, 1, timestamptz '2026-11-11'
			from system h join system_slot sl on sl.system_id = h.parent_id and sl.name = 'halves' where h.name like 'half-%'`,
	} {
		mustExec(t, conn, sql)
	}
	scalar := func(sql string) int {
		t.Helper()
		var n int
		if err := conn.QueryRow(ctx, sql).Scan(&n); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return n
	}
	lines := func(sql string) []string {
		t.Helper()
		rows, err := conn.Query(ctx, sql)
		if err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			out = append(out, s)
		}
		return out
	}
	members, assignments, children := scalar(`select count(*) from system_member`), scalar(`select count(*) from system_slot_assignment`),
		scalar(`select count(*) from system_slot_assignment where child_system_id is not null`)
	if members != 120 || assignments != 70 || children != 10 {
		t.Fatalf("planted %d members, %d assignments (%d children), want 120, 70 (10)", members, assignments, children)
	}
	oldMembers := lines(`select id::text || ' ' || component_id::text || ' ' || system_id::text || ' ' || is_primary::text || ' ' || created_at::text from system_member order by id`)
	oldFills := lines(`select a.id::text || ' ' || a.system_id::text || ' ' || a.slot_id::text || ' ' || a.position::text || ' ' ||
		coalesce(a.route_instance, '-') || ' ' || coalesce(a.component_id, a.child_system_id)::text || ' ' || a.created_at::text
		from system_slot_assignment a order by a.id`)

	raw, err := db.FS.ReadFile(membershipMoveFile)
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(raw), "-- migrate:down")
	// A column a later migration adds to a fill is not one the move wrote.
	image := func() string {
		var s string
		if err := conn.QueryRow(ctx, `select md5(coalesce((select string_agg(r::text, '|' order by id) from membership_relationship r), '')
			|| coalesce((select string_agg((to_jsonb(f) - 'manages_relationship_id')::text, '|' order by id) from slot_fill f), ''))`).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	mustExec(t, conn, strings.TrimPrefix(up, "-- migrate:up"))
	want := image()
	mustExec(t, conn, strings.TrimPrefix(up, "-- migrate:up"))
	if got := image(); got != want {
		t.Fatal("the backfill run a second time changed a row")
	}
	if err := migrate.Run(dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}
	if got := image(); got != want {
		t.Fatal("migrating the rest of the way changed a moved row")
	}

	// One membership per member, same id, ends, default and creation time.
	newMembers := lines(`select id::text || ' ' || upstream_component_id::text || ' ' || downstream_system_id::text || ' ' || is_primary::text || ' ' || created_at::text
		from membership_relationship where upstream_component_id is not null order by id`)
	if strings.Join(newMembers, "\n") != strings.Join(oldMembers, "\n") {
		t.Errorf("component memberships differ from the members they came from:\n%d before, %d after", len(oldMembers), len(newMembers))
	}
	// The child memberships are counted on their own: one per child fill.
	if n := scalar(`select count(*) from membership_relationship where upstream_system_id is not null`); n != children {
		t.Errorf("%d child memberships, want %d", n, children)
	}
	if n := scalar(`select count(*) from membership_relationship m join system c on c.id = m.upstream_system_id
		join system o on o.id = m.downstream_system_id
		where c.name = replace(o.name, 'room-', 'half-') and m.created_at = timestamptz '2026-11-11'`); n != children {
		t.Errorf("%d child memberships name the child's parent and its fill time, want %d", n, children)
	}
	// One fill per assignment, same id, system, slot, position, route, filler
	// and creation time.
	newFills := lines(`select f.id::text || ' ' || f.system_id::text || ' ' || f.slot_id::text || ' ' || f.position::text || ' ' ||
		coalesce(f.route_instance, '-') || ' ' || coalesce(m.upstream_component_id, m.upstream_system_id)::text || ' ' || f.created_at::text
		from slot_fill f join membership_relationship m on m.id = f.membership_relationship_id order by f.id`)
	if strings.Join(newFills, "\n") != strings.Join(oldFills, "\n") {
		t.Errorf("slot fills differ from the assignments they came from:\n%d before, %d after", len(oldFills), len(newFills))
	}
	if n := scalar(`select count(*) from information_schema.tables where table_schema = 'public' and table_name in ('system_member', 'system_slot_assignment')`); n != 0 {
		t.Errorf("%d old tables left, want none", n)
	}
	// Each membership has its made row in the relationship history.
	if n := scalar(`select count(*) from relationship_history where relationship_type = 'membership' and change = 'created'`); n != members+children {
		t.Errorf("%d membership history rows, want %d", n, members+children)
	}
}
