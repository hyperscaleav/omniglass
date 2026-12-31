package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// TestRelationReadsNameOnlyWhatTheirReaderCanOpen is #3032, the rule #3021
// set for a system's health applied to the three reads that list a related
// row from the other tier: a system's slots and members name only components
// the reader's own component:read admits, so neither names a row GET
// /components/{name} would answer 404 for. A component's memberships name every
// system it is in, each it cannot open by name and label alone (ADR-3869). The counts
// beside them (a slot's assigned and understaffed, a membership's
// system_count) are the relation's own, counted over every row, the same for
// everyone who may read the parent.
func TestRelationReadsNameOnlyWhatTheirReaderCanOpen(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := seededDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	t.Cleanup(gw.Close)
	srv := httptest.NewServer(api.NewHandler(gw))
	t.Cleanup(srv.Close)
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}
	owner := userWithGrants(t, ctx, dsn, "owner-all", []grant{{role: "owner", scopeKind: "all"}})

	// room-av's display slot wants three and holds two (disp-1 at position 1,
	// disp-2 at 2), so it is understaffed by one. disp-1 is shared: it is a
	// member of room-b as well.
	c.do(owner, http.MethodPost, "/standards", map[string]any{"name": "relation-room", "label": "Relation Room"}, http.StatusCreated)
	c.do(owner, http.MethodPatch, "/standards/local/relation-room/slots/display", map[string]any{
		"label": "Display", "quorum": 3, "accepted_types": []string{"generic-device"},
	}, http.StatusOK)
	c.do(owner, http.MethodPost, "/systems", map[string]any{"name": "room-av", "standard_id": "relation-room"}, http.StatusCreated)
	c.do(owner, http.MethodPost, "/systems", map[string]any{"name": "room-b"}, http.StatusCreated)
	for _, name := range []string{"disp-1", "disp-2"} {
		c.do(owner, http.MethodPost, "/components", map[string]any{"name": name, "product": "generic-device"}, http.StatusCreated)
		c.do(owner, http.MethodPut, "/systems/room-av/slots/display/assignments/"+name, nil, http.StatusNoContent)
		c.do(owner, http.MethodPut, "/systems/room-av/members/"+name, nil, http.StatusNoContent)
	}
	c.do(owner, http.MethodPut, "/systems/room-b/members/disp-1", nil, http.StatusNoContent)
	ids := map[string]string{
		"room-av": entityID(t, c, owner, "/systems", "room-av"),
		"room-b":  entityID(t, c, owner, "/systems", "room-b"),
		"disp-1":  entityID(t, c, owner, "/components", "disp-1"),
		"disp-2":  entityID(t, c, owner, "/components", "disp-2"),
	}

	type slotWire struct {
		Name         string   `json:"name"`
		AssignedTo   []string `json:"assigned_to"`
		Positions    []int    `json:"positions"`
		Assigned     int      `json:"assigned"`
		Understaffed int      `json:"understaffed"`
		Unopened     []struct {
			Name string `json:"name"`
		} `json:"unopened_occupants"`
	}
	type memberWire struct {
		System      string `json:"system"`
		SystemID    string `json:"system_id"`
		Component   string `json:"component"`
		ComponentID string `json:"component_id"`
		SystemCount int    `json:"system_count"`
	}
	slots := func(tok string) (slotWire, string) {
		t.Helper()
		raw := c.do(tok, http.MethodGet, "/systems/room-av/slots", nil, http.StatusOK)
		var w struct {
			Slots []slotWire `json:"slots"`
		}
		if err := json.Unmarshal(raw, &w); err != nil || len(w.Slots) != 1 {
			t.Fatalf("decode room-av slots %s: %v", raw, err)
		}
		return w.Slots[0], string(raw)
	}
	members := func(tok string) (listed, open []string, body string) {
		t.Helper()
		raw := c.do(tok, http.MethodGet, "/systems/room-av/members", nil, http.StatusOK)
		var w struct {
			Members []memberWire `json:"members"`
		}
		if err := json.Unmarshal(raw, &w); err != nil {
			t.Fatalf("decode room-av members %s: %v", raw, err)
		}
		listed, open = []string{}, []string{}
		for _, m := range w.Members {
			listed = append(listed, m.Component)
			if m.ComponentID != "" {
				open = append(open, m.Component)
			}
		}
		return listed, open, string(raw)
	}
	memberships := func(tok string) ([]memberWire, string) {
		t.Helper()
		raw := c.do(tok, http.MethodGet, "/components/disp-1/memberships", nil, http.StatusOK)
		var w struct {
			Memberships []memberWire `json:"memberships"`
		}
		if err := json.Unmarshal(raw, &w); err != nil {
			t.Fatalf("decode disp-1 memberships %s: %v", raw, err)
		}
		return w.Memberships, string(raw)
	}

	full, _ := slots(owner)
	if !slices.Equal(full.AssignedTo, []string{"disp-1", "disp-2"}) || !slices.Equal(full.Positions, []int{1, 2}) || full.Assigned != 2 || full.Understaffed != 1 {
		t.Fatalf("owner reads slot %+v, want disp-1 and disp-2 at 1 and 2, two assigned, one short (the fixture, not the fix, is wrong)", full)
	}

	viewer := func(kind, name string) grant {
		return grant{role: "viewer", scopeKind: kind, scopeID: ids[name], scopeOp: scope.OpSelf}
	}
	readers := []struct {
		name   string
		grants []grant
		// The rows the reader can open, by name: the only ones a relation
		// read may name to it.
		opens []string
		// Whether the reader may read room-av (its slots and members) and
		// disp-1 (its memberships) at all.
		readsSystem, readsComponent bool
	}{
		{"room-av only", []grant{viewer("system", "room-av")}, []string{"room-av"}, true, false},
		{"room-av and disp-1", []grant{viewer("system", "room-av"), viewer("component", "disp-1")}, []string{"room-av", "disp-1"}, true, true},
		{"disp-1 only", []grant{viewer("component", "disp-1")}, []string{"disp-1"}, false, true},
		{"every row by grant", []grant{
			viewer("system", "room-av"), viewer("system", "room-b"), viewer("component", "disp-1"), viewer("component", "disp-2"),
		}, []string{"room-av", "room-b", "disp-1", "disp-2"}, true, true},
	}
	for i, r := range readers {
		tok := userWithGrants(t, ctx, dsn, "relation-reader-"+string(rune('a'+i)), r.grants)
		// The premise: the reader opens exactly r.opens.
		for _, n := range []string{"room-av", "room-b"} {
			want := http.StatusNotFound
			if slices.Contains(r.opens, n) {
				want = http.StatusOK
			}
			c.do(tok, http.MethodGet, "/systems/"+n, nil, want)
		}
		for _, n := range []string{"disp-1", "disp-2"} {
			want := http.StatusNotFound
			if slices.Contains(r.opens, n) {
				want = http.StatusOK
			}
			c.do(tok, http.MethodGet, "/components/"+n, nil, want)
		}
		// noID is the rule these reads hold to: a row the reader cannot open may
		// be named, and its id is never said.
		noID := func(raw, read string) {
			t.Helper()
			for _, n := range []string{"room-av", "room-b", "disp-1", "disp-2"} {
				if !slices.Contains(r.opens, n) && strings.Contains(raw, ids[n]) {
					t.Errorf("%s: %s carries the id of %s, which the reader cannot open", r.name, read, n)
				}
			}
		}
		closed := func(names ...string) []string {
			out := []string{}
			for _, n := range names {
				if !slices.Contains(r.opens, n) {
					out = append(out, n)
				}
			}
			return out
		}
		opened := func(names ...string) []string {
			out := []string{}
			for _, n := range names {
				if slices.Contains(r.opens, n) {
					out = append(out, n)
				}
			}
			return out
		}

		if r.readsSystem {
			s, raw := slots(tok)
			want := opened("disp-1", "disp-2")
			if !slices.Equal(s.AssignedTo, want) {
				t.Errorf("%s: slot assigned_to %v, want %v", r.name, s.AssignedTo, want)
			}
			wantPos := []int{}
			for _, n := range want {
				wantPos = append(wantPos, full.Positions[slices.Index(full.AssignedTo, n)])
			}
			if !slices.Equal(s.Positions, wantPos) {
				t.Errorf("%s: slot positions %v, want %v (each named occupant's own)", r.name, s.Positions, wantPos)
			}
			if s.Assigned != full.Assigned || s.Understaffed != full.Understaffed {
				t.Errorf("%s: slot assigned %d understaffed %d, want the owner's %d and %d: the counts are the slot's own", r.name, s.Assigned, s.Understaffed, full.Assigned, full.Understaffed)
			}
			unopened := []string{}
			for _, u := range s.Unopened {
				unopened = append(unopened, u.Name)
			}
			if rest := closed("disp-1", "disp-2"); !slices.Equal(unopened, rest) {
				t.Errorf("%s: slot unopened_occupants %v, want %v", r.name, unopened, rest)
			}
			noID(raw, "the slots read")

			all, open, raw := members(tok)
			if !slices.Equal(all, []string{"disp-1", "disp-2"}) || !slices.Equal(open, want) {
				t.Errorf("%s: members %v, opening %v, want both, opening %v", r.name, all, open, want)
			}
			noID(raw, "the members read")
		}
		if r.readsComponent {
			ms, raw := memberships(tok)
			// Every system disp-1 is in is named for whoever reads disp-1
			// (ADR-3869); the id comes only with the ones they can open.
			got, opens := []string{}, []string{}
			for _, m := range ms {
				got = append(got, m.System)
				if m.SystemID != "" {
					opens = append(opens, m.System)
				}
				if m.SystemCount != 2 {
					t.Errorf("%s: disp-1's system_count in %s = %d, want 2: the count is the component's own", r.name, m.System, m.SystemCount)
				}
			}
			if all, want := []string{"room-av", "room-b"}, opened("room-av", "room-b"); !slices.Equal(got, all) || !slices.Equal(opens, want) {
				t.Errorf("%s: memberships name %v and open %v, want %v and %v", r.name, got, opens, all, want)
			}
			for _, n := range []string{"room-av", "room-b"} {
				if !slices.Contains(r.opens, n) && strings.Contains(raw, ids[n]) {
					t.Errorf("%s: the memberships read carries the id of %s, which the reader cannot open", r.name, n)
				}
			}
		}
	}
}
