package storage_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/db"
	"github.com/hyperscaleav/omniglass/internal/migrate"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/jackc/pgx/v5"
)

// The move of the power, network and signal links into connections (#3752). The
// tests stand a database just below the move, fill the old table as the old
// server did, and compare what the move and its undo leave.

const (
	connectionTablesVersion = "20261228181445"
	connectionMoveVersion   = "20261228181447"
	connectionMoveFile      = "migrations/20261228181447_connection_backfill.sql"
)

// oldLinks fills component_dependency on a database below the move: ten
// devices on one switch (every other one on a named port), nine of them on one
// PDU's outlets, three fed a signal in each role, and two hosted.
func oldLinks(t *testing.T, conn *pgx.Conn) {
	t.Helper()
	for _, sql := range []string{
		`insert into component (name, product_id) select n, (select id from product where name = 'generic-device')
			from (select 'dev-' || i from generate_series(1, 10) i union all select unnest(array['sw', 'pdu', 'box'])) x(n)`,
		`insert into component_dependency (component_id, upstream_id, kind, port, created_at)
			select c.id, u.id, 'path', case when i % 2 = 0 then 'ge' || i end, timestamptz '2026-11-01' + i * interval '1 hour'
			from generate_series(1, 10) i join component c on c.name = 'dev-' || i join component u on u.name = 'sw'`,
		`insert into component_dependency (component_id, upstream_id, kind, outlet, created_at)
			select c.id, u.id, 'power', i::text, timestamptz '2026-11-02' + i * interval '1 hour'
			from generate_series(1, 9) i join component c on c.name = 'dev-' || i join component u on u.name = 'pdu'`,
		`insert into component_dependency (component_id, upstream_id, kind, signal, created_at)
			select c.id, u.id, 'signal', (array['media', 'audio', 'control'])[i], timestamptz '2026-11-03' + i * interval '1 hour'
			from generate_series(1, 3) i join component c on c.name = 'dev-' || i join component u on u.name = 'dev-10'`,
		`insert into component_dependency (component_id, upstream_id, kind, created_at)
			select c.id, u.id, 'host', timestamptz '2026-11-04' + i * interval '1 hour'
			from generate_series(1, 2) i join component c on c.name = 'dev-' || i join component u on u.name = 'box'`,
	} {
		mustExec(t, conn, sql)
	}
}

// textRows is each row of a one-column read.
func textRows(t *testing.T, conn *pgx.Conn, sql string) []string {
	t.Helper()
	rows, err := conn.Query(context.Background(), sql)
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return out
}

// connectionMoveUp is what the move runs on its way up.
func connectionMoveUp(t *testing.T) string {
	t.Helper()
	raw, err := db.FS.ReadFile(connectionMoveFile)
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(strings.TrimPrefix(string(raw), "-- migrate:up"), "-- migrate:down")
	return up
}

// A link an old server is still writing when the move starts is moved too: the
// move waits for it.
func TestTheMoveWaitsForALinkBeingWritten(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	if err := migrate.RollbackBelow(dsn, connectionMoveVersion); err != nil {
		t.Fatalf("roll back below the move: %v", err)
	}
	conn, mover := connectDSN(t, dsn), connectDSN(t, dsn)
	oldLinks(t, conn)
	writer, err := connectDSN(t, dsn).Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Exec(ctx, `insert into component_dependency (component_id, upstream_id, kind)
		select c.id, u.id, 'path' from component c, component u where c.name = 'pdu' and u.name = 'sw'`); err != nil {
		t.Fatal(err)
	}
	moved := make(chan error, 1)
	up := connectionMoveUp(t)
	go func() {
		_, err := mover.Exec(ctx, up)
		moved <- err
	}()
	waitForLock(t, conn, 1, moved)
	if err := writer.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if t.Failed() {
		return
	}
	if err := <-moved; err != nil {
		t.Fatal(err)
	}
	same(t, "links left behind", textRows(t, conn, `select kind from component_dependency where kind <> 'host'`))
	same(t, "connections", textRows(t, conn, `select count(*)::text from connection_relationship`), "23")
}

// Every link that is not a host link becomes one connection with its id, ends,
// port and creation time, and the derived table holds it and the host links.
// Running the move again changes nothing.
func TestEveryLinkMovesToOneConnection(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	dsn := storagetest.NewDSN(t)
	if err := migrate.RollbackBelow(dsn, connectionMoveVersion); err != nil {
		t.Fatalf("roll back below the move: %v", err)
	}
	conn := connectDSN(t, dsn)
	oldLinks(t, conn)
	const allOld = `select id::text || ' ' || component_id || ' ' || upstream_id || ' ' || kind || ' ' || coalesce(outlet, port, '-') || ' ' || coalesce(signal, '-') || ' ' || created_at
		from component_dependency`
	links := textRows(t, conn, allOld+` where kind <> 'host' order by id`)
	hosts := textRows(t, conn, allOld+` where kind = 'host' order by id`)
	if len(links) != 22 || len(hosts) != 2 {
		t.Fatalf("planted %d links and %d host links, want 22 and 2", len(links), len(hosts))
	}

	up := connectionMoveUp(t)
	// Every table the move writes, whole. A mark to check an alarm again is
	// taken by the sweep, and one more does no harm.
	image := func() []string {
		var out []string
		for _, table := range []string{"connection_medium", "connection_protocol", "connection_kind", "connection_kind_protocol", "component_dependency",
			"connection_relationship", "connection_relationship_protocol", "connection_claim", "connection_edge"} {
			out = append(out, textRows(t, conn, `select '`+table+` ' || r::text from `+table+` r order by 1`)...)
		}
		return out
	}
	mustExec(t, conn, up)
	first := image()
	if marked := textRows(t, conn, `select c.name from alarm_root_recheck_due d join component c on c.id = d.component_id`); !slices.Equal(marked, []string{"dev-3"}) {
		t.Errorf("components to check again = %v, want dev-3 alone, the one with a control link", marked)
	}
	mustExec(t, conn, up)
	if again := image(); !slices.Equal(first, again) {
		t.Fatal("the move run a second time changed a row")
	}

	moved := textRows(t, conn, `select c.id::text || ' ' || to_component_id || ' ' || from_component_id || ' '
			|| case kind when 'power-cord' then 'power' when 'network-link' then 'path' else 'signal' end || ' ' || coalesce(from_port, '-') || ' '
			|| case kind when 'hdmi-cable' then 'media' when 'speaker-wire' then 'audio' when 'rs232-control' then 'control' else '-' end || ' ' || created_at
		from connection_relationship c where ended_at is null and to_port is null order by id`)
	if !slices.Equal(moved, links) {
		t.Errorf("connections =\n%s\nwant\n%s", strings.Join(moved, "\n"), strings.Join(links, "\n"))
	}
	if left := textRows(t, conn, allOld+` order by id`); !slices.Equal(left, hosts) {
		t.Errorf("left in the old table = %v, want the host links %v", left, hosts)
	}
	if got := textRows(t, conn, `select source || ' ' || count(*) from connection_claim group by source`); !slices.Equal(got, []string{"backfill 22"}) {
		t.Errorf("claims = %v, want one from the backfill each", got)
	}
	// An HDMI cable carries two protocols, so the media link has two rows. No
	// network link carries PoE.
	if got, want := textRows(t, conn, `select protocol || ' ' || count(*) || ' ' || bool_and(reached_through) from connection_edge group by protocol order by 1`),
		[]string{"ac_power 9 false", "audio 2 false", "host 2 false", "network 10 true", "rs232_control 1 false", "video 1 false"}; !slices.Equal(got, want) {
		t.Errorf("derived rows = %v, want %v", got, want)
	}
	checkEdges(t, conn)
	if err := migrate.Run(dsn); err != nil {
		t.Fatalf("migrate the rest of the way: %v", err)
	}
	checkEdges(t, conn)
}

// Going down puts every link back as it was, and going up again moves it once
// more, under the same id.
func TestTheMoveToConnectionsGoesDownAndUpAgain(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	dsn := storagetest.NewDSN(t)
	conn := connectDSN(t, dsn)
	down := func() {
		t.Helper()
		if err := migrate.RollbackBelow(dsn, connectionTablesVersion); err != nil {
			t.Fatalf("migrate down: %v", err)
		}
	}
	up := func() {
		t.Helper()
		if err := migrate.Run(dsn); err != nil {
			t.Fatalf("migrate up: %v", err)
		}
	}
	const old = `select (to_jsonb(d))::text from component_dependency d order by id`
	const now = `select (to_jsonb(c))::text from connection_relationship c order by id`
	down()
	oldLinks(t, conn)
	before := textRows(t, conn, old)
	up()
	connections := textRows(t, conn, now)
	if len(connections) != 22 {
		t.Fatalf("%d connections after the move, want 22", len(connections))
	}
	down()
	if back := textRows(t, conn, old); !slices.Equal(back, before) {
		t.Errorf("the old table after going down =\n%s\nwant\n%s", strings.Join(back, "\n"), strings.Join(before, "\n"))
	}
	// The old server's own trigger is back: a removed link marks its dependent.
	mustExec(t, conn, `delete from alarm_root_recheck_due`)
	mustExec(t, conn, `delete from component_dependency where id = (select d.id from component_dependency d join component c on c.id = d.component_id where c.name = 'dev-10' and d.kind = 'path')`)
	if marked := textRows(t, conn, `select c.name from alarm_root_recheck_due d join component c on c.id = d.component_id`); !slices.Equal(marked, []string{"dev-10"}) {
		t.Errorf("marked = %v, want dev-10", marked)
	}
	up()
	if again := textRows(t, conn, now); len(again) != 21 || slices.ContainsFunc(again, func(c string) bool { return !slices.Contains(connections, c) }) {
		t.Errorf("connections after going up again =\n%s\nwant all but one of\n%s", strings.Join(again, "\n"), strings.Join(connections, "\n"))
	}
	checkEdges(t, conn)
}
