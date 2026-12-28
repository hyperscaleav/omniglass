package storage_test

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The health record (#4170, ADR-4170): health_transition holds each change to a
// component's or a system's health for as long as that owner exists. Until the
// readers move, the write that adds a row to it adds the same row to property.

const healthTypeIDSQL = `(select id from property_type where namespace = 'builtin' and name = 'health')`

// bothRecords returns the rows each record holds for an owner, in the order
// each keeps them: time, value, cause, root, and the transaction that wrote it.
func bothRecords(t *testing.T, ctx context.Context, f *healthFixture, kind, id string) (kept, old []string) {
	t.Helper()
	read := func(sql string) []string {
		rows, err := f.conn.Query(ctx, sql, id)
		if err != nil {
			t.Fatalf("read the %s's record: %v", kind, err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var ts time.Time
			var value, cause, root, tx string
			if err := rows.Scan(&ts, &value, &cause, &root, &tx); err != nil {
				t.Fatal(err)
			}
			out = append(out, fmt.Sprintf("%s|%s|%s|%s|%s", ts.UTC().Format(time.RFC3339Nano), value, cause, root, tx))
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return out
	}
	cols := `coalesce(cause, ''), coalesce(root_alarm_id::text, ''), xmin::text`
	kept = read(`select ts, value, ` + cols + ` from health_transition where owner_kind = '` + kind + `' and ` + kind + `_id = $1::uuid order by id`)
	old = read(`select ts, value #>> '{}', ` + cols + ` from property where ` + kind + `_id = $1::uuid and property_type_id = ` + healthTypeIDSQL + ` order by id`)
	return kept, old
}

// Every change to a component's or a system's health lands in both records, the
// same row in one transaction. A location's lands only where it does today.
func TestAHealthChangeWritesTheSameRowToBothRecords(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()
	f.mustComponent(t, ctx, "sw-1")
	if _, err := f.gw.CreateComponentDependency(ctx, "", "bar-1", storage.ComponentDependencySpec{Upstream: "sw-1", Kind: "path"}, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	// An outage with a root, and then a change of cause alone.
	root := stopAnswering(t, ctx, f.gw, "sw-1")
	stopAnswering(t, ctx, f.gw, "bar-1")
	f.settle(t, ctx)
	own, err := f.gw.RaiseAlarm(ctx, "", "bar-1", storage.AlarmSpec{Severity: "disaster", Message: "fan failed", DedupKey: "fan"})
	if err != nil {
		t.Fatal(err)
	}
	f.settle(t, ctx)
	if err := f.gw.ClearAlarm(ctx, "", "bar-1", own.ID); err != nil {
		t.Fatal(err)
	}
	f.settle(t, ctx)

	for _, o := range []struct {
		kind, name string
		rows       int
	}{{"component", "bar-1", 3}, {"component", "sw-1", 1}, {"system", "hq-huddle", 2}} {
		kept, old := bothRecords(t, ctx, f, o.kind, f.idOf(t, ctx, o.kind, o.name))
		if !slices.Equal(kept, old) {
			t.Errorf("%s's two records differ:\nkept  %s\n\nproperty %s", o.name, strings.Join(kept, "\n"), strings.Join(old, "\n"))
		}
		if len(kept) < o.rows {
			t.Errorf("%s has %d rows, want at least %d", o.name, len(kept), o.rows)
		}
		if o.name == "bar-1" && !strings.Contains(strings.Join(kept, "\n"), "outage|impacted|"+root.ID) {
			t.Errorf("bar-1's record names no outage under sw-1's alarm:\n%s", strings.Join(kept, "\n"))
		}
	}
	kept, old := bothRecords(t, ctx, f, "location", f.idOf(t, ctx, "location", "hq-r1"))
	if len(kept) != 0 || len(old) < 2 {
		t.Errorf("hq-r1 has %d rows in health_transition and %d in property, want none in the first and its changes in the second", len(kept), len(old))
	}
	if n := f.count(t, ctx, `select count(*) from health_transition where owner_kind not in ('component', 'system')`); n != 0 {
		t.Errorf("%d rows owned by something other than a component or a system, want none written", n)
	}
}

// A recompute that finds nothing changed writes to neither record.
func TestAHealthThatDidNotChangeWritesNothing(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()
	f.settle(t, ctx)
	sys := f.idOf(t, ctx, "system", "hq-huddle")
	before, _ := bothRecords(t, ctx, f, "system", sys)
	if err := f.gw.ExportRecompute(ctx, []string{sys}, nil); err != nil {
		t.Fatal(err)
	}
	after, _ := bothRecords(t, ctx, f, "system", sys)
	if len(before) == 0 || !slices.Equal(before, after) {
		t.Errorf("a recompute with nothing changed left %v, want the %v before it", after, before)
	}
}

// A server whose clock steps back writes a row no earlier than the owner's last
// one, so no stretch of time between two rows is negative.
func TestAHealthRowIsNeverEarlierThanTheOneBeforeIt(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()
	comp := f.idOf(t, ctx, "component", "bar-1")
	alarm, err := f.gw.RaiseAlarm(ctx, "", "bar-1", storage.AlarmSpec{Severity: "high", Message: "down", DedupKey: "down"})
	if err != nil {
		t.Fatal(err)
	}
	// The clock was two hours ahead when that outage was written, and has been
	// put right since.
	for _, table := range []string{"health_transition", "property"} {
		if tag, err := f.conn.Exec(ctx, `update `+table+` set ts = ts + interval '2 hours'
			where id = (select max(id) from `+table+` where component_id = $1::uuid
				and `+map[string]string{"health_transition": "true", "property": "property_type_id = " + healthTypeIDSQL}[table]+`)`, comp); err != nil || tag.RowsAffected() != 1 {
			t.Fatalf("move %s's newest row ahead: %v (%s)", table, err, tag)
		}
	}
	if err := f.gw.ClearAlarm(ctx, "", "bar-1", alarm.ID); err != nil {
		t.Fatal(err)
	}
	if n := f.count(t, ctx, `select count(*) from (select ts - lag(ts) over (order by id) as stretch
		from health_transition where component_id = $1::uuid) s where stretch < interval '0'`, comp); n != 0 {
		t.Errorf("%d stretches have a negative length, want none", n)
	}
	kept, old := bothRecords(t, ctx, f, "component", comp)
	last := kept[len(kept)-1]
	if !strings.Contains(last, "|healthy|") {
		t.Fatalf("the newest row is %s, want healthy", last)
	}
	if last != old[len(old)-1] {
		t.Errorf("the two records' newest rows differ: %s and %s", last, old[len(old)-1])
	}
}

// An owner's rows go when the owner does, and no earlier.
func TestAHealthRecordGoesWithItsOwner(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()
	f.mustComponent(t, ctx, "gone-1")
	gone := f.idOf(t, ctx, "component", "gone-1")
	if _, err := f.gw.RaiseAlarm(ctx, "", "gone-1", storage.AlarmSpec{Severity: "high", Message: "down", DedupKey: "down"}); err != nil {
		t.Fatal(err)
	}
	total := f.count(t, ctx, `select count(*) from health_transition`)
	its := f.count(t, ctx, `select count(*) from health_transition where component_id = $1::uuid`, gone)
	if its == 0 {
		t.Fatal("gone-1 has no health rows to lose")
	}
	if _, err := f.conn.Exec(ctx, `delete from alarm where component_id = $1::uuid`, gone); err != nil {
		t.Fatal(err)
	}
	if _, err := f.conn.Exec(ctx, `delete from component where id = $1::uuid`, gone); err != nil {
		t.Fatal(err)
	}
	if left := f.count(t, ctx, `select count(*) from health_transition`); left != total-its {
		t.Errorf("%d rows left of %d, want only gone-1's %d gone", left, total, its)
	}
}

// The table takes the owners the health record has: a component, a system, a
// location, or the fleet, which is one owner and has no id.
func TestAHealthRowNamesExactlyOneOwner(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()
	comp, sys := f.idOf(t, ctx, "component", "bar-1"), f.idOf(t, ctx, "system", "hq-huddle")
	for _, tc := range []struct {
		name, kind string
		comp, sys  *string
		ok         bool
	}{
		{"the fleet", "fleet", nil, nil, true},
		{"a component", "component", &comp, nil, true},
		{"the fleet with an id", "fleet", &comp, nil, false},
		{"a system with no id", "system", nil, nil, false},
		{"a system naming a component", "system", &comp, nil, false},
		{"two owners", "component", &comp, &sys, false},
	} {
		_, err := f.conn.Exec(ctx, `insert into health_transition (ts, owner_kind, component_id, system_id, value)
			values (now() + interval '1 day', $1, $2::uuid, $3::uuid, 'healthy')`, tc.kind, tc.comp, tc.sys)
		if (err == nil) != tc.ok {
			t.Errorf("%s: insert error = %v, want accepted %v", tc.name, err, tc.ok)
		}
	}
}

// A throwaway lab's seeded past goes in front of both records alike, and leaves
// a location's alone.
func TestASeededPastLandsInBothRecords(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()
	sys, loc := f.idOf(t, ctx, "system", "hq-huddle"), f.idOf(t, ctx, "location", "hq-r1")
	if _, err := f.gw.RaiseAlarm(ctx, "", "bar-1", storage.AlarmSpec{Severity: "high", Message: "down", DedupKey: "down"}); err != nil {
		t.Fatal(err)
	}
	f.settle(t, ctx)
	past := time.Now().UTC().Add(-240 * time.Hour).Truncate(time.Second)
	n, err := f.gw.LandSeededHealth(ctx, "devseed", []storage.SeededHealthTransition{
		{OwnerKind: "system", OwnerID: sys, TS: past, Value: "healthy"},
		{OwnerKind: "system", OwnerID: sys, TS: past.Add(time.Hour), Value: "outage"},
		{OwnerKind: "system", OwnerID: sys, TS: past.Add(2 * time.Hour), Value: "healthy"},
		{OwnerKind: "location", OwnerID: loc, TS: past, Value: "degraded"},
	})
	if err != nil || n != 4 {
		t.Fatalf("land the past: %d, %v, want 4", n, err)
	}
	kept, old := bothRecords(t, ctx, f, "system", sys)
	if !slices.Equal(kept, old) {
		t.Errorf("the two records differ:\nkept  %s\n\nproperty %s", strings.Join(kept, "\n"), strings.Join(old, "\n"))
	}
	if len(kept) != 4 || !strings.Contains(kept[1], "|outage|") || !strings.Contains(kept[3], "|outage|") {
		t.Errorf("hq-huddle's record = %v, want the seeded healthy, outage, healthy, then its own outage", kept)
	}
	if kept, _ := bothRecords(t, ctx, f, "location", loc); len(kept) != 0 {
		t.Errorf("a location's seeded past wrote %d rows to health_transition, want none", len(kept))
	}
}

// removesHealthTransition matches SQL that deletes, empties or rewrites rows of
// health_transition.
var removesHealthTransition = regexp.MustCompile(`(?i)\b(delete\s+from|truncate(\s+table)?|update)\s+(only\s+)?(public\s*\.\s*)?"?health_transition\b`)

// Health changes are kept for as long as their owner exists (#4170), so nothing
// in the server deletes one, retention or not. The lab's seeding is the one
// exception: it takes an owner's rows out to put a past in front of them, and
// puts them back. TestARetentionPassKeepsEveryHealthTransition runs the real pass.
func TestNothingDeletesAHealthTransition(t *testing.T) {
	t.Parallel()
	var found []string
	for _, root := range []string{"../../internal", "../../cmd"} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for range removesHealthTransition.FindAll(src, -1) {
				found = append(found, filepath.Base(path))
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(found, []string{"seeded_history.go"}) {
		t.Errorf("health_transition's rows are deleted or rewritten in %v, want only the lab's seeding", found)
	}
}
