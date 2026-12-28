package storage_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/db"
	"github.com/hyperscaleav/omniglass/internal/migrate"
)

const (
	healthTransitionVersion  = "20261228182956"
	healthTransitionCopyFile = "migrations/20261228182959_health_transition_copy.sql"
)

// The upgrade copies every recorded health row to the record that is kept for
// good (#4170): each owner's values, causes and roots in the order they were
// written, a location's included, each with the time it was stored with, right or
// wrong. What is not health history stays behind, and a second run copies nothing.
// The rows written afterwards are numbered above the copied ones.
func TestTheUpgradeCopiesEveryHealthRow(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()
	comp, sys, loc := f.idOf(t, ctx, "component", "bar-1"), f.idOf(t, ctx, "system", "hq-huddle"), f.idOf(t, ctx, "location", "hq-r1")
	if err := migrate.RollbackBelow(f.dsn, healthTransitionVersion); err != nil {
		t.Fatalf("roll back below the health record: %v", err)
	}
	mustExec(t, f.conn, `delete from property where property_type_id = `+healthTypeIDSQL+` and coalesce(component_id, system_id, location_id) = any($1::uuid[])`, []string{comp, sys, loc})
	root := "11111111-1111-1111-1111-111111111111"
	base := time.Now().UTC().Add(-100 * 24 * time.Hour).Truncate(time.Hour)
	type row struct {
		hours       float64
		value       string
		cause, root *string
	}
	own, impacted := new("own"), new("impacted")
	plant := func(kind, id string, rows []row, rule string) {
		t.Helper()
		for _, r := range rows {
			mustExec(t, f.conn, `insert into property (ts, owner_kind, `+kind+`_id, property_type_id, instance, value, provenance, source_rule, cause, root_alarm_id)
				values ($1, $2, $3::uuid, `+healthTypeIDSQL+`, '', to_jsonb($4::text), 'calculated', $5, $6, $7::uuid)`,
				base.Add(time.Duration(r.hours*float64(time.Hour))), kind, id, r.value, rule, r.cause, r.root)
		}
	}
	// The component's clock stepped back three hours after its outage, a little
	// later on, and once stood five years ahead.
	const ahead = 5 * 365 * 24
	stepped := []row{{0, "healthy", nil, nil}, {10, "outage", own, &root}, {7, "outage", impacted, &root}, {8, "degraded", own, nil}, {12, "healthy", nil, nil}, {11.5, "outage", own, nil},
		{ahead, "healthy", nil, nil}, {20, "outage", own, nil}}
	// The rows of two owners are written in turn, as they are in life.
	plant("component", comp, stepped[:3], "health-rollup")
	// A row from before causes existed, with a value and a rule older versions wrote.
	plant("system", sys, []row{{1, "incomplete", nil, nil}, {2, "healthy", nil, nil}, {3, "outage", impacted, &root}}[:2], "health")
	plant("component", comp, stepped[3:], "health-rollup")
	plant("system", sys, []row{{3, "outage", impacted, &root}, {3, "outage", own, &root}}, "health-rollup")
	plant("location", loc, []row{{1, "healthy", nil, nil}, {3, "outage", impacted, &root}}, "health-rollup")
	// Not health history: another key, a health somebody declared.
	mustExec(t, f.conn, `insert into property (ts, owner_kind, system_id, property_type_id, instance, value, provenance)
		values (now(), 'system', $1::uuid, `+healthTypeIDSQL+`, '', '"healthy"', 'declared')`, sys)
	mustExec(t, f.conn, `insert into property (ts, owner_kind, component_id, property_type_id, instance, value, provenance, source_rule)
		values (now(), 'component', $1::uuid, (select id from property_type where namespace = 'builtin' and name <> 'health' order by name limit 1), '', '"outage"', 'calculated', 'health-rollup')`, comp)

	if err := migrate.Run(f.dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}
	history := func(id string) []string {
		t.Helper()
		rows, err := f.conn.Query(ctx, `select ts, value, coalesce(cause, ''), coalesce(root_alarm_id::text, '')
			from health_transition where coalesce(component_id, system_id, location_id) = $1::uuid order by id`, id)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var ts time.Time
			var value, cause, root string
			if err := rows.Scan(&ts, &value, &cause, &root); err != nil {
				t.Fatal(err)
			}
			out = append(out, fmt.Sprintf("%v %s %s %s", ts.Sub(base).Hours(), value, cause, root))
		}
		return out
	}
	want := map[string][]string{
		comp: {"0 healthy  ", "10 outage own " + root, "7 outage impacted " + root, "8 degraded own ", "12 healthy  ", "11.5 outage own ", "43800 healthy  ", "20 outage own "},
		sys:  {"1 incomplete  ", "2 healthy  ", "3 outage impacted " + root, "3 outage own " + root},
		loc:  {"1 healthy  ", "3 outage impacted " + root},
	}
	check := func(when string) {
		t.Helper()
		for id, w := range want {
			if got := history(id); !slices.Equal(got, w) {
				t.Errorf("%s, the history of %s is\n%s\nwant\n%s", when, id, strings.Join(got, "\n"), strings.Join(w, "\n"))
			}
		}
		old := f.count(t, ctx, `select count(*) from property where property_type_id = `+healthTypeIDSQL+` and provenance = 'calculated'`)
		if n := f.count(t, ctx, `select count(*) from health_transition`); n != old {
			t.Errorf("%s, %d rows copied of %d recorded", when, n, old)
		}
	}
	check("after the upgrade")
	if left := f.count(t, ctx, `select count(*) from property where component_id = $1::uuid and property_type_id = `+healthTypeIDSQL, comp); left != len(stepped) {
		t.Errorf("the old record kept %d of the component's %d rows, want all: every reader still reads it", left, len(stepped))
	}

	// The same file again: nothing over a record already filled, the same rows
	// over an empty one.
	raw, err := db.FS.ReadFile(healthTransitionCopyFile)
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(raw), "-- migrate:down")
	mustExec(t, f.conn, up)
	check("after a second run")
	mustExec(t, f.conn, `delete from health_transition`)
	mustExec(t, f.conn, up)
	check("after a run over an empty record")

	// The next change follows on from the copy.
	if err := f.gw.ExportRecompute(ctx, []string{sys}, nil); err != nil {
		t.Fatal(err)
	}
	kept, old := bothRecords(t, ctx, f, "system", sys)
	if len(kept) != 5 || !strings.Contains(kept[4], "|healthy|") || kept[4] != old[len(old)-1] {
		t.Errorf("the change after the upgrade left %v and %v, want one more row, healthy, the same in both", kept, old)
	}
	// Every owner's rows, copied and new, are numbered in the order property's were.
	if n := f.count(t, ctx, `select count(*) from (
			select ts, value, row_number() over (partition by coalesce(component_id, system_id, location_id) order by id) as n, coalesce(component_id, system_id, location_id) as owner from health_transition) k
		full join (
			select ts, value #>> '{}' as value, row_number() over (partition by coalesce(component_id, system_id, location_id) order by id) as n, coalesce(component_id, system_id, location_id) as owner
			from property where property_type_id = `+healthTypeIDSQL+` and provenance = 'calculated' and location_id is null) o using (owner, n)
		where (k.ts, k.value) is distinct from (o.ts, o.value) and not exists (select 1 from location l where l.id = owner)`); n != 0 {
		t.Errorf("%d rows are not in the order they were written, want none", n)
	}
}
