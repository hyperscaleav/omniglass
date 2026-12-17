package storage_test

import (
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// A recompute of many components and systems records exactly what
// recomputing them one at a time does (#3447): each component's verdict from
// its own alarms, a caused alarm's cause naming its root, each system's from
// its slots' members and its own alarms.
func TestARecomputeOfManyOwnersRecordsWhatOneAtATimeDoes(t *testing.T) {
	t.Parallel()
	bf := newRuleBenchFull(t, 6, time.Hour, false)
	conn, err := pgx.Connect(bf.ctx, bf.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(bf.ctx) }()
	var systems []string
	rows, err := conn.Query(bf.ctx, `select id::text from system where name like 'bench-room-%' order by name`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		systems = append(systems, id)
	}
	rows.Close()
	p := bf.projectors
	// Alarms written straight to the table, so no recompute has seen them.
	var root string
	if err := conn.QueryRow(bf.ctx, `insert into alarm (owner_kind, component_id, severity, message, dedup_key)
		values ('component', $1, 'high', 'down', 'down') returning id::text`, p[0]).Scan(&root); err != nil {
		t.Fatal(err)
	}
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`insert into alarm (owner_kind, component_id, severity, message, dedup_key) values ('component', $1, 'average', 'warm', 'warm')`, []any{p[2]}},
		{`insert into alarm (owner_kind, component_id, severity, message, dedup_key, root_alarm_id) values ('component', $1, 'disaster', 'gone', 'gone', $2)`, []any{p[3], root}},
		{`insert into alarm (owner_kind, component_id, severity, message, dedup_key) values ('component', $1, 'high', 'down', 'down')`, []any{p[6]}},
		{`insert into alarm (owner_kind, component_id, severity, message, dedup_key) values ('component', $1, 'high', 'down', 'down')`, []any{p[7]}},
		{`insert into alarm (owner_kind, system_id, severity, message, dedup_key) values ('system', $1, 'average', 'room', 'room')`, []any{systems[4]}},
	} {
		if _, err := conn.Exec(bf.ctx, q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	batch, single, err := bf.gw.ExportRecomputeBothWays(bf.ctx, p, systems)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(batch, "\n") != strings.Join(single, "\n") {
		t.Fatalf("the batch recorded\n%s\n\none at a time recorded\n%s", strings.Join(batch, "\n"), strings.Join(single, "\n"))
	}
	var unhealthy, rooted int
	for _, l := range single {
		parts := strings.Split(l, "|")
		if parts[1] != "healthy" {
			unhealthy++
		}
		if parts[3] != "" {
			rooted++
		}
	}
	if unhealthy < 6 || rooted == 0 {
		t.Fatalf("%d owners unhealthy and %d rooted; the fixture reaches too little:\n%s", unhealthy, rooted, strings.Join(single, "\n"))
	}
}

// A tick that moves many systems' health recomputes them in a fixed handful of
// statements, not a handful a system (#3447): the tick raising alarms on forty
// systems takes about what the tick raising them on five does.
func TestARecomputeOfManySystemsCostsAFixedHandfulOfStatements(t *testing.T) {
	t.Parallel()
	run := func(systems int) int {
		r := newSysTickRig(t, systems, 0)
		r.land(t, "absent")
		r.counter.Reset()
		r.tick(t)
		n := len(r.counter.Summary())
		if got := r.openAlarms(t); got != systems*2 {
			t.Fatalf("%d alarms open, want %d", got, systems*2)
		}
		return n
	}
	few, many := run(5), run(40)
	t.Logf("%d statements for the tick raising on 5 systems, %d on 40", few, many)
	if many > few+10 {
		t.Fatalf("%d statements for 40 systems against %d for 5: a handful a system, want a fixed handful a batch", many, few)
	}
}
