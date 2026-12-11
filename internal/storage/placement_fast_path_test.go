package storage_test

import (
	"context"
	"fmt"
	"sort"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The placement functions answer from the pin and the platform binding alone
// when no place or component binding exists, and walk the trees otherwise
// (#3553). Whichever way a call goes, asking for a few endpoints must give the
// rows the whole-fleet view gives for them, and a write must show on the next
// read, so a fast path never serves an answer a binding has outdated.
func TestPlacementFastPathsAgreeWithTheFullWalk(t *testing.T) {
	t.Parallel()
	r := newBindingRig(t)
	ctx := context.Background()

	rowsOf := func(query string, args ...any) []string {
		t.Helper()
		rows, err := r.conn.Query(ctx, query, args...)
		if err != nil {
			t.Fatalf("query: %v", err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var id string
			var outpost, kind, comp, loc *string
			if err := rows.Scan(&id, &outpost, &kind, &comp, &loc); err != nil {
				t.Fatal(err)
			}
			val := func(s *string) string {
				if s == nil {
					return "-"
				}
				return *s
			}
			out = append(out, fmt.Sprintf("%s %s %s %s %s", id, val(outpost), val(kind), val(comp), val(loc)))
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		sort.Strings(out)
		return out
	}
	const cols = `endpoint_id::text, outpost_id::text, source_kind, source_component_id::text, source_location_id::text`
	check := func(state string) {
		t.Helper()
		whole := rowsOf(`select ` + cols + ` from endpoint_placement`)
		if len(whole) == 0 {
			t.Fatalf("%s: the view is empty", state)
		}
		for _, ep := range r.ep {
			one := rowsOf(`select `+cols+` from endpoint_placement_for(array[$1::uuid])`, ep.ID)
			found := false
			for _, w := range whole {
				if len(w) >= len(ep.ID) && w[:len(ep.ID)] == ep.ID {
					found = true
					if len(one) != 1 || one[0] != w {
						t.Fatalf("%s: point read of %s = %v, whole view = %q", state, ep.ID, one, w)
					}
				}
			}
			if !found {
				t.Fatalf("%s: %s is not in the view", state, ep.ID)
			}
		}
	}

	check("nothing bound")
	r.bind(t, "platform", "", strptr("edge-b"))
	check("platform only")
	r.bind(t, "location", "campus-a", strptr("edge-a"))
	check("a place binding, no component binding")
	r.unbind(t, "location", "campus-a")
	r.bind(t, "component", "comp-a1", strptr("edge-a"))
	check("a component binding, no place binding")
	r.bind(t, "location", "bldg-a", strptr("edge-a"))
	r.bind(t, "location", "campus-a", strptr("edge-b"))
	check("both kinds")

	// A write is on the next read: the point read follows each change at once.
	wantCollectors(t, r.collectors(t), map[string]string{"comp-a1": "edge-a", "comp-b1": "edge-b"})
	r.unbind(t, "component", "comp-a1")
	r.unbind(t, "location", "bldg-a")
	r.unbind(t, "location", "campus-a")
	wantCollectors(t, r.collectors(t), map[string]string{"comp-a1": "edge-b", "comp-b1": "edge-b"})
	r.unbind(t, "platform", "")
	wantCollectors(t, r.collectors(t), map[string]string{"comp-a1": storage.ServerToken, "comp-x": storage.ServerToken})
}
