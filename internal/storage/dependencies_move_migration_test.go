package storage_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/db"
	"github.com/hyperscaleav/omniglass/internal/migrate"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// Every component dependency is copied into the relationship table of its
// type, and every dependency proposal into relationship_proposal (#3634).
// These tests stand a database at the schema before the new tables, fill the
// old ones as the old server did, migrate forward, and compare. The old
// dependency table is gone at the end, once each row of it is a relationship.

// dependenciesMoveVersion is the migration that copies the rows.
const (
	dependenciesMoveVersion = "20261217165000"
	dependenciesMoveFile    = "migrations/20261217165000_dependencies_become_relationships.sql"
	// dependencyDropVersion is the migration that drops the old table.
	dependencyDropVersion = "20261217200500"
	// dropProposalsVersion is the migration that drops the old proposal table.
	dropProposalsVersion = "20261217172000"
)

// edgeRow is one dependency as either store holds it.
type edgeRow struct {
	ID, Type, Upstream, Instance, Downstream, Carries string
	CreatedAt                                         time.Time
}

// proposedRow is one proposal as either store holds it.
type proposedRow struct {
	ID, Type, Upstream, Instance, Downstream, Source, Evidence, State, DecidedBy string
	CreatedAt, ObservedAt                                                        time.Time
	DecidedAt                                                                    *time.Time
}

const oldEdgesSQL = `select id::text, case kind when 'path' then 'connection' else kind end, upstream_id::text,
	coalesce(outlet, port, ''), component_id::text, coalesce(signal, ''), created_at from component_dependency order by id`

// newEdgesSQL is every relationship of the four types, live and ended.
const newEdgesSQL = `select id::text, type, up::text, coalesce(inst, ''), down::text, carries, created_at from (
	select id, 'power' as type, upstream_component_id as up, upstream_instance as inst, downstream_component_id as down, '' as carries, created_at from power_relationship
	union all select id, 'connection', upstream_component_id, upstream_instance, downstream_component_id, '', created_at from connection_relationship
	union all select id, 'host', upstream_component_id, upstream_instance, downstream_component_id, '', created_at from host_relationship
	union all select id, 'signal', upstream_component_id, upstream_instance, downstream_component_id, carries, created_at from signal_relationship) r order by id`

// oldProposalsSQL reads the old table with its states in the inbox's words.
const oldProposalsSQL = `select id::text, case kind when 'path' then 'connection' else kind end, upstream_id::text, outlet || port, component_id::text,
	source, evidence::text, case state when 'open' then 'waiting' when 'accepted' then 'approved' else 'rejected' end,
	coalesce(decided_by::text, ''), proposed_at, observed_at, decided_at from dependency_proposal order by id`

const newProposalsSQL = `select id::text, relationship_type, upstream_component_id::text, coalesce(upstream_instance, ''), downstream_component_id::text,
	source, evidence::text, state, coalesce(decided_by::text, ''), proposed_at, observed_at, decided_at from relationship_proposal order by id`

// plantDependencies is a database below the move with 60 displays (d-1 to
// d-60), 4 upstreams (up-1 to up-4) and, over them: 60 power rows, 20 of them
// a second supply; 50 path rows, 20 with no port; 30 signal rows over the three
// roles; and host rows for d-1 (one), d-2 (two) and d-3 (three, two made at
// the same moment). Beside them are proposals of each kind in each state.
func plantDependencies(t *testing.T) oldStore {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	dsn := storagetest.NewDSN(t)
	if err := migrate.RollbackBelow(dsn, powerTypesVersion); err != nil {
		t.Fatalf("roll back below the move: %v", err)
	}
	o := oldStore{dsn: dsn, conn: connectDSN(t, dsn)}
	newCommandFixture(t, o.conn)
	if err := o.conn.QueryRow(context.Background(), `insert into users (kind) values ('machine') returning id::text`).Scan(&o.person); err != nil {
		t.Fatalf("person: %v", err)
	}
	for _, sql := range []string{
		`insert into component (name, product_id) select n, (select id from product where name = 'generic-device')
			from (select 'up-' || i as n from generate_series(1, 4) i union all select 'd-' || i from generate_series(1, 60) i) x`,
		`insert into component_dependency (component_id, upstream_id, kind, outlet, created_at)
			select d.id, u.id, 'power', (i % 8 + 1)::text, timestamptz '2026-11-01' + (i / 2) * interval '1 hour'
			from generate_series(1, 40) i join component d on d.name = 'd-' || i join component u on u.name = 'up-1'
			union all select d.id, u.id, 'power', 'B' || i, timestamptz '2026-11-05'
			from generate_series(1, 20) i join component d on d.name = 'd-' || i join component u on u.name = 'up-2'`,
		`insert into component_dependency (component_id, upstream_id, kind, port, created_at)
			select d.id, u.id, 'path', case when i > 20 then 'ge' || i end, timestamptz '2026-11-02' + i * interval '1 minute'
			from generate_series(1, 50) i join component d on d.name = 'd-' || i join component u on u.name = 'up-3'`,
		`insert into component_dependency (component_id, upstream_id, kind, signal, created_at)
			select d.id, u.id, 'signal', (array['media', 'audio', 'control'])[i % 3 + 1], timestamptz '2026-11-03' + i * interval '1 minute'
			from generate_series(1, 30) i join component d on d.name = 'd-' || i join component u on u.name = 'up-4'`,
		`insert into component_dependency (component_id, upstream_id, kind, created_at)
			select d.id, u.id, 'host', x.at::timestamptz
			from (values ('d-1', 'up-1', '2026-11-04'), ('d-2', 'up-1', '2026-11-06'), ('d-2', 'up-2', '2026-11-05'),
				('d-3', 'up-3', '2026-11-04'), ('d-3', 'up-2', '2026-11-04'), ('d-3', 'up-1', '2026-11-07')) x(d, u, at)
			join component d on d.name = x.d join component u on u.name = x.u`,
	} {
		mustExec(t, o.conn, sql)
	}
	mustExec(t, o.conn, `insert into dependency_proposal (component_id, upstream_id, kind, outlet, port, source, evidence, state, proposed_at, observed_at, decided_at, decided_by)
		select d.id, u.id, k.kind, case k.kind when 'power' then 'P' || i else '' end, case when k.kind = 'path' and i % 2 = 0 then 'ge' || i else '' end,
			'switch-tables', jsonb_build_array(jsonb_build_object('table', 'lldp', 'row', i)), s.state,
			timestamptz '2026-11-10' + i * interval '1 minute', timestamptz '2026-11-11' + i * interval '1 minute',
			case when s.state <> 'open' then timestamptz '2026-11-12' + i * interval '1 minute' end, case when s.state = 'dismissed' then $1::uuid end
		from generate_series(1, 6) i
		cross join (values ('power'), ('host'), ('path')) k(kind)
		cross join (values ('open', 0), ('accepted', 10), ('dismissed', 20)) s(state, plus)
		join component d on d.name = 'd-' || (i + s.plus) join component u on u.name = 'up-4'`, o.person)
	return o
}

func requireSame[T any](t *testing.T, what string, before, after []T) {
	t.Helper()
	if len(after) != len(before) {
		t.Fatalf("%d %s, want one for each old row, %d", len(after), what, len(before))
	}
	for i := range before {
		if b, a := fmt.Sprintf("%+v", before[i]), fmt.Sprintf("%+v", after[i]); b != a {
			t.Fatalf("%s: %s became %s", what, b, a)
		}
	}
}

// proposals reads a store's proposals as text, the decision time by value, so
// two reads of one row print the same.
func proposals(t *testing.T, o oldStore, sql string) []string {
	t.Helper()
	var out []string
	for _, p := range collect[proposedRow](t, o.conn, sql) {
		decided := "undecided"
		if p.DecidedAt != nil {
			decided = p.DecidedAt.UTC().String()
		}
		p.DecidedAt = nil
		out = append(out, fmt.Sprintf("%+v %s", p, decided))
	}
	return out
}

// TestEveryDependencyBecomesOneRelationship: row for row, each dependency is
// one relationship of its type with the same id, ends, instance, what it
// carries and time made, and each proposal one relationship proposal with
// every column. The old rows stay as they were.
func TestEveryDependencyBecomesOneRelationship(t *testing.T) {
	t.Parallel()
	o := plantDependencies(t)
	edges, props := collect[edgeRow](t, o.conn, oldEdgesSQL), proposals(t, o, oldProposalsSQL)
	if len(edges) != 146 || len(props) != 54 {
		t.Fatalf("planted %d dependencies and %d proposals, want 146 and 54", len(edges), len(props))
	}
	if err := migrate.Run(o.dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}
	requireSame(t, "relationships", edges, collect[edgeRow](t, o.conn, newEdgesSQL))
	requireSame(t, "relationship proposals", props, proposals(t, o, newProposalsSQL))
	if n := o.scalar(t, `select count(*) from pg_class where relname in ('component_dependency', 'dependency_proposal')`); n != 0 {
		t.Errorf("%d of the old tables are still here after the last migration", n)
	}
	for table, want := range map[string]int{"power_relationship": 60, "connection_relationship": 50, "signal_relationship": 30, "host_relationship": 6} {
		if n := o.scalar(t, `select count(*) from `+table); n != want {
			t.Errorf("%s holds %d rows, want %d", table, n, want)
		}
	}
	if n := o.scalar(t, `select count(*) from relationship where relationship_type in ('power', 'connection', 'host', 'signal')`); n != 143 {
		t.Errorf("the list of live relationships holds %d of them, want 143: all but the three hosts that ended", n)
	}
	if n := o.scalar(t, `select count(*) from connection_relationship where upstream_instance is null`); n != 20 {
		t.Errorf("%d connections name no port, want 20", n)
	}
}

// TestAComponentWithSeveralHostsKeepsItsEarliest: one component runs on one
// host, so the earliest stays live (two made at the same moment go by id) and
// the others become relationships that ended when the move ran.
func TestAComponentWithSeveralHostsKeepsItsEarliest(t *testing.T) {
	t.Parallel()
	o := plantDependencies(t)
	var tied string
	if err := o.conn.QueryRow(context.Background(), `select d.id::text from component_dependency d join component c on c.id = d.component_id
		where c.name = 'd-3' and d.kind = 'host' order by d.created_at, d.id limit 1`).Scan(&tied); err != nil {
		t.Fatal(err)
	}
	started := time.Now().Add(-time.Minute)
	if err := migrate.Run(o.dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}
	type host struct{ ID, Component, Host string }
	live := collect[host](t, o.conn, `select r.id::text, d.name, u.name from host_relationship r join component d on d.id = r.downstream_component_id
		join component u on u.id = r.upstream_component_id where r.ended_at is null order by d.name`)
	if len(live) != 3 || live[0].Host != "up-1" || live[1].Host != "up-2" || live[2].ID != tied {
		t.Errorf("live hosts = %+v, want d-1 on up-1, d-2 on up-2 and d-3 on the relationship %s", live, tied)
	}
	if n := o.scalar(t, `select count(*) from host_relationship where ended_at >= $1`, started); n != 3 {
		t.Errorf("%d hosts ended when the move ran, want 3", n)
	}
	for _, table := range []string{"power_relationship", "connection_relationship", "signal_relationship"} {
		if n := o.scalar(t, `select count(*) from `+table+` where ended_at is not null`); n != 0 {
			t.Errorf("%d rows of %s ended, want none", n, table)
		}
	}
	if n := o.scalar(t, `select count(*) from host_relationship r
		join relationship_history made on made.relationship_id = r.id and made.change = 'created' and made.at = r.created_at and made.ended_at is null
		join relationship_history gone on gone.relationship_id = r.id and gone.change = 'ended' and gone.at = r.ended_at and gone.ended_at = r.ended_at and gone.id > made.id
		where r.ended_at is not null and made.downstream_name = gone.downstream_name and made.upstream_name = gone.upstream_name`); n != 3 {
		t.Errorf("%d ended hosts have a history that says made, then ended, want 3", n)
	}
}

// TestAMovedRelationshipsHistoryOutlivesItsEnds: each moved relationship has
// its history row, dated when the dependency was made and naming both ends,
// so deleting an end later still leaves both names to read.
func TestAMovedRelationshipsHistoryOutlivesItsEnds(t *testing.T) {
	t.Parallel()
	o := plantDependencies(t)
	if err := migrate.Run(o.dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}
	if n := o.scalar(t, `select count(*) from (`+strings.TrimSuffix(newEdgesSQL, " order by id")+`) r
		join relationship_history h on h.relationship_id::text = r.id and h.relationship_type = r.type and h.change = 'created' and h.at = r.created_at
		join component u on u.id::text = r.up and u.name = h.upstream_name join component d on d.id::text = r.down and d.name = h.downstream_name
		where coalesce(h.upstream_instance, '') = r.coalesce and coalesce(h.extra ->> 'carries', '') = r.carries`); n != 146 {
		t.Fatalf("%d relationships have a history row that names both ends at the time they were made, want 146", n)
	}
	if n := o.scalar(t, `select count(*) from relationship_history`); n != 149 {
		t.Errorf("%d history rows, want 146 made and 3 ended", n)
	}
	mustExec(t, o.conn, `delete from component where name = 'd-2'`)
	mustExec(t, o.conn, `delete from component where name = 'up-4'`)
	// d-2 had two supplies, a connection, a signal and two hosts.
	if n := o.scalar(t, `select count(*) from relationship_history where change = 'deleted' and downstream_name = 'd-2' and upstream_name like 'up-%'`); n != 6 {
		t.Errorf("d-2's delete left %d history rows naming both ends, want 6", n)
	}
	// up-4 sent a signal to 30 displays, and d-2's went with d-2.
	if n := o.scalar(t, `select count(*) from relationship_history where change = 'deleted' and upstream_name = 'up-4' and downstream_name like 'd-%'
		and downstream_name <> 'd-2' and extra ->> 'carries' in ('media', 'audio', 'control')`); n != 29 {
		t.Errorf("up-4's delete left %d history rows naming both ends and what they carried, want 29", n)
	}
	if n := o.scalar(t, `select count(*) from relationship_proposal p where not exists (select 1 from component c where c.id = p.upstream_component_id)`); n != 0 {
		t.Errorf("%d proposals outlived an end", n)
	}
}

// TestAMovedDependencySaysHowItWasMade: a dependency has no column for who
// made it, so the audit row of its latest write says. A person's write is by
// hand, unless it was the accept of a proposal, which writes both in one
// transaction. A write that names nobody was the seed's, and so is a row with
// no audit row at all, since nothing says a person made it.
func TestAMovedDependencySaysHowItWasMade(t *testing.T) {
	t.Parallel()
	o := plantDependencies(t)
	var ids []string
	for _, e := range collect[edgeRow](t, o.conn, strings.Replace(oldEdgesSQL, "order by", "where kind = 'path' order by", 1)) {
		ids = append(ids, e.ID)
	}
	audit := func(id, verb, person, at string) {
		t.Helper()
		user := ""
		if person == "olga" {
			user = o.person
		}
		mustExec(t, o.conn, `insert into audit_log (verb, resource, resource_id, actor_user_id, actor_username, ts)
			values ($1, 'component_dependency', $2, nullif($3, '')::uuid, nullif($4, ''), $5::timestamptz)`, verb, id, user, person, at)
	}
	accept := func(id, at string) {
		t.Helper()
		mustExec(t, o.conn, `insert into dependency_proposal (component_id, upstream_id, kind, port, source, state, decided_at)
			select component_id, upstream_id, kind, coalesce(port, ''), 'switch-tables', 'accepted', $2::timestamptz from component_dependency where id::text = $1`, id, at)
	}
	const first, second = "2026-11-20 10:00:00.123456+00", "2026-11-21 10:00:00.654321+00"
	seeded, byPerson, byDeleted, accepted, moved, again, silent, silentAccepted := ids[0], ids[1], ids[2], ids[3], ids[4], ids[5], ids[6], ids[7]
	audit(seeded, "create", "", first)
	audit(byPerson, "create", "olga", first)
	audit(byDeleted, "create", "gone", first) // the person's account was deleted; the row keeps the name
	audit(accepted, "create", "olga", first)
	accept(accepted, first)
	audit(moved, "create", "olga", first) // declared by hand, then an accept moved it to another port
	audit(moved, "update", "olga", second)
	accept(moved, second)
	audit(again, "create", "olga", second) // accepted once, removed, then declared again by hand
	accept(again, first)
	accept(silentAccepted, first)
	if err := migrate.Run(o.dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}
	for _, c := range []struct{ what, id, want string }{
		{"one the seed made", seeded, "seed"}, {"one a person made", byPerson, "hand"}, {"one made by a person since deleted", byDeleted, "hand"},
		{"an accepted proposal", accepted, "proposal"}, {"one an accept moved", moved, "proposal"}, {"one declared again by hand", again, "hand"},
		{"one with no audit row", silent, "seed"}, {"an accepted proposal with no audit row", silentAccepted, "proposal"},
	} {
		var by, history string
		if err := o.conn.QueryRow(context.Background(), `select r.by, h.by from connection_relationship r join relationship_history h on h.relationship_id = r.id
			where r.id::text = $1`, c.id).Scan(&by, &history); err != nil {
			t.Fatalf("%s: %v", c.what, err)
		}
		if by != c.want || history != c.want {
			t.Errorf("%s reads by %q, and %q in its history, want %q", c.what, by, history, c.want)
		}
	}
	if n := o.scalar(t, `select count(*) from audit_log where resource = 'component_dependency'`); n != 7 {
		t.Errorf("%d old audit rows, want the 7 that were here", n)
	}
}

// TestMovingTheDependenciesTwiceChangesNothing: the file run again over a
// migrated database changes no row. Rolling it all back takes the new rows and
// their history away and leaves the old tables as they were, ready to move
// again.
func TestMovingTheDependenciesTwiceChangesNothing(t *testing.T) {
	t.Parallel()
	o := plantDependencies(t)
	before, propsBefore := collect[edgeRow](t, o.conn, oldEdgesSQL), proposals(t, o, oldProposalsSQL)
	if err := migrate.Run(o.dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}
	// Two later migrations drop the old tables. Taking them back brings their
	// rows back from the new ones, so the move runs over both.
	if err := migrate.RollbackBelow(o.dsn, dropProposalsVersion); err != nil {
		t.Fatalf("roll the drop back: %v", err)
	}
	requireSame(t, "old proposals restored", propsBefore, proposals(t, o, oldProposalsSQL))
	image := func() string {
		t.Helper()
		var parts []string
		for _, table := range []string{"power_relationship", "connection_relationship", "host_relationship", "signal_relationship",
			"relationship_proposal", "relationship_history", "component_dependency", "dependency_proposal"} {
			var s string
			if err := o.conn.QueryRow(context.Background(), `select count(*) || ' ' || coalesce(md5(string_agg(r::text, '|' order by id)), '') from `+table+` r`).Scan(&s); err != nil {
				t.Fatal(err)
			}
			parts = append(parts, table+" "+s)
		}
		return strings.Join(parts, "\n")
	}
	want := image()
	for i := 1; i <= 2; i++ {
		moveDependencies(t, o)
		if got := image(); got != want {
			t.Fatalf("run %d of the move over a migrated database changed a row:\n%s\nwant\n%s", i, got, want)
		}
	}
	if err := migrate.RollbackBelow(o.dsn, dependenciesMoveVersion); err != nil {
		t.Fatalf("roll the move back: %v", err)
	}
	// The three hosts that ended are in no old row. They go with their table.
	if n := o.scalar(t, `select (select count(*) from relationship) + (select count(*) from host_relationship where ended_at is null) + (select count(*) from relationship_proposal)
		+ (select count(*) from relationship_history h where not exists (select 1 from host_relationship r where r.id = h.relationship_id))`); n != 0 {
		t.Errorf("the rollback left %d relationship rows", n)
	}
	if err := migrate.RollbackBelow(o.dsn, powerTypesVersion); err != nil {
		t.Fatalf("roll the tables back: %v", err)
	}
	if err := migrate.Run(o.dsn); err != nil {
		t.Fatalf("migrate forward again: %v", err)
	}
	requireSame(t, "relationships after the second move", withoutExtraHosts(before), collect[edgeRow](t, o.conn, newEdgesSQL))
	requireSame(t, "relationship proposals after the second move", propsBefore, proposals(t, o, newProposalsSQL))
}

// bringBackTheOldTable rolls back the drop of component_dependency, which
// fills it from the live relationships.
func bringBackTheOldTable(t *testing.T, o oldStore) {
	t.Helper()
	if err := migrate.RollbackBelow(o.dsn, dependencyDropVersion); err != nil {
		t.Fatalf("bring the old table back: %v", err)
	}
}

// withoutExtraHosts is the dependencies the drop's rollback brings back: each
// but the hosts that ended because the component has an earlier one.
func withoutExtraHosts(edges []edgeRow) []edgeRow {
	first := map[string]edgeRow{}
	for _, e := range edges {
		if f, ok := first[e.Downstream]; e.Type == "host" && (!ok || e.CreatedAt.Before(f.CreatedAt) || (e.CreatedAt.Equal(f.CreatedAt) && e.ID < f.ID)) {
			first[e.Downstream] = e
		}
	}
	var out []edgeRow
	for _, e := range edges {
		if e.Type != "host" || first[e.Downstream].ID == e.ID {
			out = append(out, e)
		}
	}
	return out
}

func moveDependencies(t *testing.T, o oldStore) {
	t.Helper()
	raw, err := db.FS.ReadFile(dependenciesMoveFile)
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(raw), "-- migrate:down")
	mustExec(t, o.conn, strings.TrimPrefix(up, "-- migrate:up"))
}

// TestALaterMoveTakesWhatTheOldServerWroteSince: the old tables took writes
// until the readers moved, so the copy may run again later. It takes
// the rows made since and leaves the ones it already moved. A second host, or
// a dependency removed and declared again, moves as one that ended, since the
// relationship already here is live.
func TestALaterMoveTakesWhatTheOldServerWroteSince(t *testing.T) {
	t.Parallel()
	o := plantDependencies(t)
	if err := migrate.Run(o.dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}
	if err := migrate.RollbackBelow(o.dsn, dropProposalsVersion); err != nil {
		t.Fatalf("roll the drop of the old proposal table back: %v", err)
	}
	mustExec(t, o.conn, `insert into component_dependency (component_id, upstream_id, kind, outlet)
		select d.id, u.id, 'power', '9' from component d, component u where d.name = 'd-60' and u.name = 'up-1'`)
	mustExec(t, o.conn, `insert into component_dependency (component_id, upstream_id, kind, created_at)
		select d.id, u.id, 'host', timestamptz '2026-01-01' from component d, component u where d.name = 'd-1' and u.name = 'up-2'`)
	mustExec(t, o.conn, `with gone as (delete from component_dependency d using component c where c.id = d.component_id and c.name = 'd-30' and d.kind = 'path' returning d.*)
		insert into component_dependency (component_id, upstream_id, kind, port) select component_id, upstream_id, kind, port from gone`)
	mustExec(t, o.conn, `insert into dependency_proposal (component_id, upstream_id, kind, port, source)
		select d.id, u.id, 'path', 'ge60', 'switch-tables' from component d, component u where d.name = 'd-60' and u.name = 'up-3'`)
	moveDependencies(t, o)
	if n := o.scalar(t, `select count(*) from component_dependency d where not exists (select 1 from (`+newEdgesSQL+`) r
		where r.id = d.id::text and r.up = d.upstream_id::text and r.down = d.component_id::text and r.created_at = d.created_at)`); n != 0 {
		t.Errorf("%d dependencies have no relationship after the later move", n)
	}
	ended := collect[struct{ Type, Upstream string }](t, o.conn, `select h.relationship_type, h.upstream_name from relationship_history h
		where h.change = 'ended' and h.downstream_name in ('d-1', 'd-30', 'd-60') order by 1`)
	if len(ended) != 2 || ended[0].Type != "connection" || ended[1].Type != "host" || ended[1].Upstream != "up-2" {
		t.Errorf("moved as ended: %+v, want d-30's second connection and d-1's second host", ended)
	}
	if n := o.scalar(t, `select count(*) from relationship_proposal`); n != 55 {
		t.Errorf("%d proposals, want the 54 and the new one", n)
	}
}

// TestTheOldTableBringsBackEveryDependencyThatFits: rolling the drop back
// fills the old table with each live relationship it can hold, as it was.
func TestTheOldTableBringsBackEveryDependencyThatFits(t *testing.T) {
	t.Parallel()
	o := plantDependencies(t)
	before := collect[edgeRow](t, o.conn, oldEdgesSQL)
	if err := migrate.Run(o.dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}
	// The old table had no place for a second outlet of one PDU, a row on the
	// downstream, or a card slot.
	mustExec(t, o.conn, `insert into power_relationship (upstream_component_id, upstream_instance, downstream_component_id, by)
		select u.id, '9', d.id, 'hand' from component u, component d where u.name = 'up-1' and d.name = 'd-1'`)
	mustExec(t, o.conn, `insert into power_relationship (upstream_component_id, upstream_instance, downstream_component_id, downstream_instance, by)
		select u.id, '1', d.id, 'psu-2', 'hand' from component u, component d where u.name = 'up-4' and d.name = 'd-59'`)
	mustExec(t, o.conn, `insert into host_relationship (upstream_component_id, upstream_instance, downstream_component_id, by)
		select u.id, 'slot-2', d.id, 'hand' from component u, component d where u.name = 'up-4' and d.name = 'd-58'`)
	bringBackTheOldTable(t, o)
	requireSame(t, "dependencies after the rollback", withoutExtraHosts(before), collect[edgeRow](t, o.conn, oldEdgesSQL))
	if err := migrate.Run(o.dsn); err != nil {
		t.Fatalf("migrate forward again: %v", err)
	}
	if n := o.scalar(t, `select count(*) from power_relationship where downstream_instance = 'psu-2' and ended_at is null`); n != 1 {
		t.Errorf("%d supplies on psu-2 after going back and forth, want the one made", n)
	}
}

// TestTheOldTableIsDroppedWithWhatNobodyMovedBroughtOver: a server built
// between the move and the drop still wrote the old table. The drop brings
// over what it wrote since, by the rules of the first move: a dependency made
// since, one moved to another port, one removed. Only a dependency that
// cannot be moved stops it, with what an admin can do about it.
func TestTheOldTableIsDroppedWithWhatNobodyMovedBroughtOver(t *testing.T) {
	t.Parallel()
	o := plantDependencies(t)
	if err := migrate.Run(o.dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}
	bringBackTheOldTable(t, o)

	// Made since.
	mustExec(t, o.conn, `insert into component_dependency (component_id, upstream_id, kind, outlet)
		select d.id, u.id, 'power', '9' from component d, component u where d.name = 'd-60' and u.name = 'up-1'`)
	// Moved to another port since.
	mustExec(t, o.conn, `update component_dependency set port = 'ge99' from component d where d.id = component_id and d.name = 'd-1' and kind = 'path'`)
	// Removed since: its audit row says so.
	mustExec(t, o.conn, `with gone as (delete from component_dependency d using component c where c.id = d.component_id and c.name = 'd-2' and d.kind = 'path' returning d.id)
		insert into audit_log (verb, resource, resource_id) select 'delete', 'component_dependency', id::text from gone`)
	if err := migrate.Run(o.dsn); err != nil {
		t.Fatalf("migrate with late dependencies = %v, want them brought over", err)
	}
	if n := o.scalar(t, `select count(*) from power_relationship r join component d on d.id = r.downstream_component_id
		where d.name = 'd-60' and r.upstream_instance = '9' and r.ended_at is null`); n != 1 {
		t.Errorf("%d power relationships for the dependency made since, want 1", n)
	}
	if n := o.scalar(t, `select count(*) from connection_relationship r join component d on d.id = r.downstream_component_id
		where d.name = 'd-1' and r.upstream_instance = 'ge99' and r.ended_at is null`); n != 1 {
		t.Errorf("%d connections of d-1 on ge99, want the one the old table held", n)
	}
	if n := o.scalar(t, `select count(*) from connection_relationship r join component d on d.id = r.downstream_component_id
		where d.name = 'd-2' and r.ended_at is null`); n != 0 {
		t.Errorf("%d live connections of d-2, want none: its dependency was removed", n)
	}
	if n := o.scalar(t, `select count(*) from pg_class where relname = 'component_dependency'`); n != 0 {
		t.Error("the old table is still there")
	}
}

// A dependency that cannot be moved stops the drop, leaves everything as it
// was, and the message says what an admin can do.
func TestTheOldTableIsNotDroppedWithADependencyThatCannotMove(t *testing.T) {
	t.Parallel()
	o := plantDependencies(t)
	if err := migrate.Run(o.dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}
	bringBackTheOldTable(t, o)
	// d-1's connection moved to ge99 since, and a relationship made by hand
	// already holds that place: two cannot share it.
	mustExec(t, o.conn, `insert into connection_relationship (upstream_component_id, upstream_instance, downstream_component_id, by)
		select u.id, 'ge99', d.id, 'hand' from component u, component d where u.name = 'up-3' and d.name = 'd-1'`)
	mustExec(t, o.conn, `update component_dependency set port = 'ge99' from component d where d.id = component_id and d.name = 'd-1' and kind = 'path'`)
	err := migrate.Run(o.dsn)
	if err == nil || !strings.Contains(err.Error(), "1 component dependencies could not be moved") || !strings.Contains(err.Error(), "d-1") ||
		!strings.Contains(err.Error(), "then run omniglass migrate again") {
		t.Fatalf("migrate = %v, want it refused: one dependency that cannot move, naming it and what to do", err)
	}
	if n := o.scalar(t, `select count(*) from component_dependency`); n == 0 {
		t.Error("a refused drop left no dependency")
	}
	// Doing what it says lets it through.
	mustExec(t, o.conn, `delete from component_dependency d using component c where c.id = d.component_id and c.name = 'd-1' and d.kind = 'path'`)
	if err := migrate.Run(o.dsn); err != nil {
		t.Fatalf("migrate after removing the dependency: %v", err)
	}
}

// The proposals decided, or made, by an old server between the copy and the
// drop come over, and a decision made in the inbox since is kept.
func TestLateProposalsAndDecisionsComeOverBeforeTheDrop(t *testing.T) {
	t.Parallel()
	o := plantDependencies(t)
	if err := migrate.Run(o.dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}
	if err := migrate.RollbackBelow(o.dsn, dropProposalsVersion); err != nil {
		t.Fatalf("bring the old proposal table back: %v", err)
	}
	// The inbox approved one waiting proposal while the old table still said open.
	mustExec(t, o.conn, `update relationship_proposal set state = 'approved', decided_at = now() where id = (select id from relationship_proposal where relationship_type = 'connection' and state = 'waiting' order by id limit 1)`)
	approvedInInbox := o.scalar(t, `select count(*) from relationship_proposal where state = 'approved' and decided_at > now() - interval '1 minute'`)
	// The old server dismissed the open path proposals and made one more, already decided.
	mustExec(t, o.conn, `update dependency_proposal set state = 'dismissed', decided_at = now() where state = 'open' and kind = 'path'`)
	mustExec(t, o.conn, `insert into dependency_proposal (component_id, upstream_id, kind, port, source, state, decided_at)
		select d.id, u.id, 'path', 'ge60', 'switch-tables', 'dismissed', now() from component d, component u where d.name = 'd-60' and u.name = 'up-3'`)
	if err := migrate.Run(o.dsn); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if n := o.scalar(t, `select count(*) from relationship_proposal where relationship_type = 'connection' and state = 'waiting'`); n != 0 {
		t.Errorf("%d connection proposals still waiting, want none: the old server dismissed them", n)
	}
	if n := o.scalar(t, `select count(*) from relationship_proposal where upstream_instance = 'ge60' and state = 'rejected'`); n != 1 {
		t.Errorf("%d late proposals on ge60 came over rejected, want 1", n)
	}
	if n := o.scalar(t, `select count(*) from relationship_proposal where state = 'approved' and decided_at > now() - interval '1 minute'`); n != approvedInInbox {
		t.Errorf("%d approved now, want the %d the inbox approved kept", n, approvedInInbox)
	}
}

// The tables the copies fill are analyzed in the migration, so the first pass
// over them after an upgrade does not plan on empty statistics.
func TestTheCopiedTablesAreAnalyzed(t *testing.T) {
	t.Parallel()
	o := plantDependencies(t)
	if err := migrate.Run(o.dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}
	if n := o.scalar(t, `select count(*) from pg_stat_user_tables where relname in ('power_relationship', 'connection_relationship', 'host_relationship', 'signal_relationship', 'relationship_proposal', 'relationship_history')
		and last_analyze is null`); n != 0 {
		t.Errorf("%d of the relationship tables were never analyzed", n)
	}
}
