package storage_test

import (
	"context"
	"maps"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A Relationships tab asks for the health of the components it shows that are in no
// system it can see, such as a platform or a spare (#4036): only those it names, only
// those its reader may read, and unknown for one nothing has observed.
func TestComponentHealthsAreOfTheOnesAskedForThatTheReaderMaySee(t *testing.T) {
	t.Parallel()
	f := newFleetFixture(t)
	ctx := context.Background()
	ids := map[string]string{}
	for _, name := range []string{"platform", "booking", "spare", "other"} {
		c, err := f.gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: name}, f.all, f.all, f.all, f.all, f.all)
		if err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		ids[name] = c.ID
	}
	conn, err := pgx.Connect(ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	for name, health := range map[string]string{"platform": "outage", "booking": "healthy", "other": "degraded"} {
		if _, err := conn.Exec(ctx, `insert into property (ts, owner_kind, component_id, property_type_id, value, provenance, source_rule)
			values (now(), 'component', $1, (select id from property_type where namespace = 'builtin' and name = 'health'), to_jsonb($2::text), 'calculated', 'health-rollup')`, ids[name], health); err != nil {
			t.Fatal(err)
		}
	}
	const nobody = "00000000-0000-7000-8000-000000000000"
	asked := []string{ids["platform"], ids["booking"], ids["spare"], ids["spare"], nobody}
	for _, tc := range []struct {
		name string
		read scope.Set
		want map[string]string
	}{
		{"a reader of everything", f.all, map[string]string{ids["platform"]: "outage", ids["booking"]: "healthy", ids["spare"]: "unknown"}},
		{"a reader of the platform alone", scope.Set{SelfIDs: []string{ids["platform"]}}, map[string]string{ids["platform"]: "outage"}},
		{"a reader of no component", scope.Set{}, map[string]string{}},
	} {
		got, err := f.gw.ComponentHealths(ctx, asked, tc.read)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		byID := map[string]string{}
		for _, h := range got {
			byID[h.ComponentID] = h.Verdict
		}
		if len(byID) != len(got) || !maps.Equal(byID, tc.want) {
			t.Errorf("%s is told %+v, want %v", tc.name, got, tc.want)
		}
	}
}
