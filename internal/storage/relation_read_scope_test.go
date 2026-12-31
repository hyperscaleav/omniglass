package storage_test

import (
	"context"
	"slices"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A system's slots and members name only the components the reader may read,
// and a component's memberships only the systems it may read (#3032, the rule
// a system's health follows, #3021): the far end of each relation is filtered
// to the caller's read scope on that end's own tier, in the query. The counts
// beside the names (a slot's assigned and understaffed, a membership's
// system count) are the relation's own, over every row.
func TestRelationReadsStayInTheFarEndsReadScope(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()

	// table-mic (quorum 1) holds bar-1 and bar-2; bar-1 is shared into a
	// second system.
	f.mustComponent(t, ctx, "bar-2")
	if err := f.gw.AssignSlot(ctx, "", "hq-huddle", "table-mic", "bar-2", f.all, f.all, f.all, f.all); err != nil {
		t.Fatalf("assign bar-2: %v", err)
	}
	if _, err := f.gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "hq-other"}, f.all, f.all, all); err != nil {
		t.Fatalf("create hq-other: %v", err)
	}
	if err := f.gw.AddMember(ctx, "", "hq-other", "bar-1", f.all, f.all, f.all, f.all); err != nil {
		t.Fatalf("share bar-1: %v", err)
	}
	id := func(tbl, name string) string {
		t.Helper()
		var out string
		if err := f.conn.QueryRow(ctx, `select id::text from `+tbl+` where name = $1`, name).Scan(&out); err != nil {
			t.Fatalf("%s %s id: %v", tbl, name, err)
		}
		return out
	}
	bar1, bar2 := id("component", "bar-1"), id("component", "bar-2")
	huddle, other := id("system", "hq-huddle"), id("system", "hq-other")

	fullSlots, err := f.gw.EffectiveSlots(ctx, "hq-huddle", f.all, f.all)
	if err != nil {
		t.Fatalf("all-scoped slots: %v", err)
	}
	if len(fullSlots) != 1 || !slices.Equal(fullSlots[0].AssignedTo, []string{"bar-1", "bar-2"}) || fullSlots[0].Assigned() != 2 {
		t.Fatalf("an all-scoped reader's slots = %+v, want table-mic holding bar-1 and bar-2 (the fixture, not the fix, is wrong)", fullSlots)
	}
	full := fullSlots[0]

	compReaders := []struct {
		name string
		read scope.Set
		want []string // the components the reader may read
	}{
		{"no component read", scope.Set{}, []string{}},
		{"a malformed root", scope.Set{IDs: []string{"bar-1"}}, []string{}},
		{"bar-1 only", scope.Set{IDs: []string{bar1}}, []string{"bar-1"}},
		{"both by id", scope.Set{IDs: []string{bar1, bar2}}, []string{"bar-1", "bar-2"}},
		{"all", f.all, []string{"bar-1", "bar-2"}},
	}
	for _, r := range compReaders {
		slots, err := f.gw.EffectiveSlots(ctx, "hq-huddle", f.all, r.read)
		if err != nil {
			t.Fatalf("%s: slots: %v", r.name, err)
		}
		s := slots[0]
		got := s.AssignedTo
		if got == nil {
			got = []string{}
		}
		if !slices.Equal(got, r.want) {
			t.Errorf("%s: assigned_to = %v, want %v", r.name, got, r.want)
		}
		wantPos := []int{}
		for _, n := range r.want {
			wantPos = append(wantPos, full.Positions[slices.Index(full.AssignedTo, n)])
		}
		if pos := s.Positions; !slices.Equal(append([]int{}, pos...), wantPos) {
			t.Errorf("%s: positions = %v, want %v (index for index with assigned_to)", r.name, pos, wantPos)
		}
		if s.Assigned() != full.Assigned() || s.Understaffed() != full.Understaffed() {
			t.Errorf("%s: assigned %d understaffed %d, want %d and %d: the counts are the slot's own", r.name, s.Assigned(), s.Understaffed(), full.Assigned(), full.Understaffed())
		}

		members, err := f.gw.ListMembers(ctx, "hq-huddle", f.all, r.read)
		if err != nil {
			t.Fatalf("%s: members: %v", r.name, err)
		}
		named := []string{}
		// Every member is listed (ADR-4472); only one the reader may open has
		// its id.
		if len(members) != 2 {
			t.Errorf("%s: %d members, want both", r.name, len(members))
		}
		for _, m := range members {
			if m.ComponentUUID != "" {
				named = append(named, m.ComponentID)
			}
		}
		if !slices.Equal(named, r.want) {
			t.Errorf("%s: members = %v, want %v", r.name, named, r.want)
		}
	}

	// Every system bar-1 is in is named for whoever reads bar-1; the id that
	// opens one comes only with a scope that reads it (#3869).
	sysReaders := []struct {
		name string
		read scope.Set
		want []string // the systems the reader may open
	}{
		{"no system read", scope.Set{}, []string{}},
		{"hq-huddle only", scope.Set{IDs: []string{huddle}}, []string{"hq-huddle"}},
		{"both by id", scope.Set{IDs: []string{huddle, other}}, []string{"hq-huddle", "hq-other"}},
		{"all", f.all, []string{"hq-huddle", "hq-other"}},
	}
	for _, r := range sysReaders {
		ms, err := f.gw.ComponentMemberships(ctx, "bar-1", f.all, r.read)
		if err != nil {
			t.Fatalf("%s: memberships: %v", r.name, err)
		}
		named, opens := []string{}, []string{}
		for _, m := range ms {
			named = append(named, m.SystemID)
			if m.SystemUUID != "" {
				opens = append(opens, m.SystemID)
			}
			if m.SystemCount != 2 {
				t.Errorf("%s: bar-1's system count in %s = %d, want 2: the count is the component's own", r.name, m.SystemID, m.SystemCount)
			}
		}
		if want := []string{"hq-huddle", "hq-other"}; !slices.Equal(named, want) || !slices.Equal(opens, r.want) {
			t.Errorf("%s: memberships name %v and open %v, want %v and %v", r.name, named, opens, want, r.want)
		}
	}

	// A set resolved for the wrong tier is refused, never read as another
	// tier's roots.
	if _, err := f.gw.ListMembers(ctx, "hq-huddle", f.all, scope.Set{Resource: "system", IDs: []string{huddle}}); err == nil {
		t.Error("ListMembers took a system-tier set as its component scope, want a wiring error")
	}
	if _, err := f.gw.EffectiveSlots(ctx, "hq-huddle", f.all, scope.Set{Resource: "system", IDs: []string{huddle}}); err == nil {
		t.Error("EffectiveSlots took a system-tier set as its component scope, want a wiring error")
	}
	if _, err := f.gw.ComponentMemberships(ctx, "bar-1", f.all, scope.Set{Resource: "component", IDs: []string{bar1}}); err == nil {
		t.Error("ComponentMemberships took a component-tier set as its system scope, want a wiring error")
	}
}
