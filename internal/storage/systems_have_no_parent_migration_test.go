package storage_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/migrate"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The upgrade that drops a system's parent (#4588), over a fleet three deep
// with everything it has to handle, run twice.
//
//	boardroom > boardroom-audio > mics
//	hall-a > audio, speakers (named by the platform), long name
//	hall-b > audio, speakers (named by the platform), long name
//	hall-a > stage (also a member of it already)
//	ring-a > ring-b (ring-a is already a member of ring-b: a loop)
//	lost (no location) > lost-inner
func TestUpgradeDropsTheSystemParent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newHealthFixture(t)
	f.mustLocation(t, ctx, "west", "campus", nil)
	f.mustLocation(t, ctx, "north", "building", ptrStr("west"))
	f.mustLocation(t, ctx, "r1", "room", ptrStr("north"))

	long := strings.Repeat("a", 100)
	// Each system is made under a name of its own, and given the name it has
	// before the upgrade by hand: two inner systems could share one then.
	systems := []struct {
		key, parent, location, was string
		generated                  bool
	}{
		{"boardroom", "", "r1", "boardroom", false},
		{"bra", "boardroom", "r1", "boardroom-audio", false},
		{"mics", "bra", "", "mics", false},
		{"hall-a", "", "r1", "hall-a", false},
		{"hall-b", "", "r1", "hall-b", false},
		{"audio-a", "hall-a", "r1", "audio", false},
		{"audio-b", "hall-b", "r1", "audio", false},
		{"speakers-a", "hall-a", "r1", "speakers", true},
		{"speakers-b", "hall-b", "r1", "speakers", true},
		{"long-a", "hall-a", "r1", long, false},
		{"long-b", "hall-b", "r1", long, false},
		{"stage", "hall-a", "r1", "stage", false},
		// An inner system with the name of one that stands alone.
		{"pa", "", "r1", "pa", false},
		{"pa-in", "hall-a", "r1", "pa", false},
		{"ring-a", "", "r1", "ring-a", false},
		{"ring-b", "ring-a", "r1", "ring-b", false},
		{"lost", "", "", "lost", false},
		{"lost-inner", "lost", "", "lost-inner", false},
	}
	ids := map[string]string{}
	for _, s := range systems {
		spec := storage.SystemSpec{Name: s.key}
		if s.location != "" {
			spec.LocationName = &s.location
		}
		made, err := f.gw.CreateSystem(ctx, "", spec, f.all, f.all, f.all)
		if err != nil {
			t.Fatalf("create %s: %v", s.key, err)
		}
		ids[s.key] = made.ID
	}
	for _, m := range [][2]string{{"hall-a", "stage"}, {"ring-b", "ring-a"}} {
		if err := f.gw.AddMemberSystem(ctx, "", ids[m[0]], ids[m[1]], f.all, f.all); err != nil {
			t.Fatalf("%s into %s: %v", m[1], m[0], err)
		}
	}

	if err := migrate.RollbackBelow(f.dsn, dropSystemParentVersion); err != nil {
		t.Fatalf("roll back: %v", err)
	}
	for _, s := range systems {
		var parent *string
		if s.parent != "" {
			id := ids[s.parent]
			parent = &id
		}
		mustExec(t, f.conn, `update system set parent_id = $2, name = $3, name_generated = $4,
			ordinal = case when $4 then 1 end where id = $1`, ids[s.key], parent, s.was, s.generated)
	}

	// Who has a role where: a person on the outer system only, one also on the
	// location, and one on the inner system itself.
	grantee := func(label string, grants ...[2]string) {
		t.Helper()
		var id string
		if err := f.conn.QueryRow(ctx, `insert into users (kind) values ('machine') returning id::text`).Scan(&id); err != nil {
			t.Fatalf("user %s: %v", label, err)
		}
		mustExec(t, f.conn, `insert into machine (user_id, name) values ($1, $2)`, id, label)
		for _, g := range grants {
			mustExec(t, f.conn, `insert into user_grant (user_id, role_id, scope_kind, scope_id, scope_op)
				values ($1, (select id from role where name = 'viewer'), $2, $3, 'subtree')`, id, g[0], g[1])
		}
	}
	var north string
	if err := f.conn.QueryRow(ctx, `select id::text from location where name = 'north'`).Scan(&north); err != nil {
		t.Fatal(err)
	}
	grantee("sam", [2]string{"system", ids["boardroom"]})
	grantee("lee", [2]string{"system", ids["boardroom"]}, [2]string{"location", north})
	grantee("ira", [2]string{"system", ids["mics"]})

	var history int
	count := func() (n int) {
		t.Helper()
		if err := f.conn.QueryRow(ctx, `select count(*) from audit_log`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	history = count()

	if err := migrate.Run(f.dsn); err != nil {
		t.Fatalf("upgrade: %v", err)
	}

	lines := func(sql string) []string {
		t.Helper()
		rows, err := f.conn.Query(ctx, sql)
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
		slices.Sort(out)
		return out
	}
	key := map[string]string{}
	for k, id := range ids {
		key[id] = k
	}
	keyed := func(in []string) []string {
		out := make([]string, len(in))
		for i, line := range in {
			for id, k := range key {
				line = strings.ReplaceAll(line, id, k)
			}
			out[i] = line
		}
		slices.Sort(out)
		return out
	}
	state := func() map[string][]string {
		return map[string][]string{
			"memberships": keyed(lines(`select downstream_system_id::text || ' > ' || upstream_system_id::text
				from membership_relationship where upstream_system_id is not null and ended_at is null`)),
			"systems": keyed(lines(`select s.id::text || ' = ' || s.name || ' @ ' || coalesce(l.name, '-')
				|| case when s.name_generated then ' #' || s.ordinal else '' end
				from system s left join location l on l.id = s.location_id where s.system_type_id is null or s.name <> 'platform'`)),
			"lost": keyed(lines(`select coalesce(new->>'user', new->>'group') || ' ' || resource_id || ' through ' || (new->>'from')
				|| ' still ' || (new->'location_roles')::text from audit_log where new->>'what' = 'lost_reach'`)),
			"loop":    keyed(lines(`select resource_id || ' under ' || (new->>'from') from audit_log where new->>'what' = 'loop'`)),
			"renamed": keyed(lines(`select resource_id || ' ' || (old->>'name') || ' -> ' || (new->>'name') from audit_log where new->>'what' = 'name'`)),
		}
	}
	got := state()

	want := map[string][]string{
		"memberships": {
			"boardroom > bra", "bra > mics", "hall-a > audio-a", "hall-a > long-a", "hall-a > pa-in", "hall-a > speakers-a",
			"hall-a > stage", "hall-b > audio-b", "hall-b > long-b", "hall-b > speakers-b", "lost > lost-inner",
			"ring-b > ring-a",
		},
		"loop": {"ring-b under ring-a"},
		"lost": {
			`lee bra through boardroom still [{"role": "viewer", "location": "north"}]`,
			`lee mics through boardroom still [{"role": "viewer", "location": "north"}]`,
			`sam bra through boardroom still []`,
			`sam mics through boardroom still []`,
		},
	}
	for what, w := range want {
		slices.Sort(w)
		if !slices.Equal(got[what], w) {
			t.Errorf("%s:\n%s\nwant:\n%s", what, strings.Join(got[what], "\n"), strings.Join(w, "\n"))
		}
	}

	names := map[string]string{}
	for _, line := range got["systems"] {
		k, rest, _ := strings.Cut(line, " = ")
		names[k] = rest
	}
	for k, w := range map[string]string{
		"boardroom": "boardroom @ r1", "bra": "boardroom-audio @ r1",
		// Three deep, with no location: it takes the nearest one above.
		"mics":    "mics @ r1",
		"audio-a": "hall-a-audio @ r1", "audio-b": "hall-b-audio @ r1",
		"speakers-a": "hall-a-speakers @ r1 #1", "speakers-b": "hall-b-speakers @ r1 #1",
		"lost-inner": "lost-inner @ -", "stage": "stage @ r1",
		"pa": "pa @ r1", "pa-in": "hall-a-pa @ r1",
		"ring-a": "ring-a @ r1", "ring-b": "ring-b @ r1",
	} {
		if names[k] != w {
			t.Errorf("%s is %q, want %q", k, names[k], w)
		}
	}
	// No room for the outer name: one takes a number, and neither is too long.
	a, b := strings.TrimSuffix(names["long-a"], " @ r1"), strings.TrimSuffix(names["long-b"], " @ r1")
	if a == b || len(a) > storage.MaxEntityNameLen || len(b) > storage.MaxEntityNameLen {
		t.Errorf("long names are %q (%d) and %q (%d)", a, len(a), b, len(b))
	}
	// History is kept: the upgrade only adds to it.
	if after := count(); after <= history {
		t.Errorf("audit rows %d before, %d after", history, after)
	}
	if cols := lines(`select column_name::text from information_schema.columns where table_schema = 'public' and table_name = 'system' and column_name = 'parent_id'`); len(cols) != 0 {
		t.Error("the parent column is still there")
	}

	// A second run changes nothing.
	rows := count()
	runMigrationUp(t, f.conn, dropSystemParentVersion)
	if again := state(); fmt.Sprint(again) != fmt.Sprint(got) {
		t.Errorf("the second run changed the fleet:\n%v\nwas:\n%v", again, got)
	}
	if n := count(); n != rows {
		t.Errorf("the second run wrote %d audit rows", n-rows)
	}
}
