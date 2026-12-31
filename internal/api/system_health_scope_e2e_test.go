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

// TestASystemHealthNamesOnlyTheComponentsItsReaderCanOpen is #3021: every
// component a system's health read names, in its members and in its slots
// (assigned_to, down, and the alarms with their ids and messages), is one the
// reader's own component:read admits, so the read names nothing GET
// /components/{name} would answer 404 for, save the root that caused its
// outage, named by name and label alone (ADR-3869). The verdict and each slot's counts
// are the system's own, counted over every assignee, the same for everyone who
// may read the system (as a location's health counts systems its reader cannot
// open, #2487).
func TestASystemHealthNamesOnlyTheComponentsItsReaderCanOpen(t *testing.T) {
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

	// One display slot (quorum 1) holding two displays, both out
	// on a high alarm, so the slot is impaired with two down and two alarms.
	c.do(owner, http.MethodPost, "/standards", map[string]any{"name": "scope-room", "label": "Scope Room"}, http.StatusCreated)
	c.do(owner, http.MethodPatch, "/standards/local/scope-room/slots/display", map[string]any{
		"label": "Display", "quorum": 1, "accepted_types": []string{"generic-device"},
	}, http.StatusOK)
	c.do(owner, http.MethodPost, "/systems", map[string]any{"name": "room-av", "standard_id": "scope-room"}, http.StatusCreated)
	alarmIDs := map[string]string{}
	for _, name := range []string{"disp-1", "disp-2"} {
		c.do(owner, http.MethodPost, "/components", map[string]any{"name": name, "product": "generic-device"}, http.StatusCreated)
		c.do(owner, http.MethodPut, "/systems/room-av/slots/display/assignments/"+name, nil, http.StatusNoContent)
		c.do(owner, http.MethodPut, "/systems/room-av/members/"+name, nil, http.StatusNoContent)
		var raised alarmWire
		if err := json.Unmarshal(c.do(owner, http.MethodPost, "/components/"+name+"/alarms", map[string]any{
			"severity": "high", "message": name + " is dark",
		}, http.StatusCreated), &raised); err != nil {
			t.Fatalf("decode alarm on %s: %v", name, err)
		}
		alarmIDs[name] = raised.ID
	}
	sysID := entityID(t, c, owner, "/systems", "room-av")
	disp1ID := entityID(t, c, owner, "/components", "disp-1")
	disp2ID := entityID(t, c, owner, "/components", "disp-2")
	ids := map[string]string{"disp-1": disp1ID, "disp-2": disp2ID}

	type slotWire struct {
		Satisfying int         `json:"satisfying"`
		Short      int         `json:"short"`
		Spare      int         `json:"spare"`
		Impaired   bool        `json:"impaired"`
		AssignedTo []string    `json:"assigned_to"`
		Down       []string    `json:"down"`
		Hidden     int         `json:"hidden"`
		Alarms     []alarmWire `json:"alarms"`
	}
	type wire struct {
		Verdict string     `json:"health"`
		Reason  string     `json:"reason"`
		Slots   []slotWire `json:"slots"`
		Members []struct {
			Name string `json:"name"`
		} `json:"members"`
	}
	read := func(tok string) (wire, string) {
		t.Helper()
		tick(t, ctx, gw)
		raw := c.do(tok, http.MethodGet, "/systems/room-av/health", nil, http.StatusOK)
		var w wire
		if err := json.Unmarshal(raw, &w); err != nil {
			t.Fatalf("decode room-av health: %v", err)
		}
		return w, string(raw)
	}
	full, _ := read(owner)
	if full.Slots[0].Hidden != 0 {
		t.Errorf("owner: hidden = %d, want 0: a reader who can open every occupant has none hidden", full.Slots[0].Hidden)
	}
	if full.Verdict != "outage" || len(full.Slots) != 1 || len(full.Slots[0].Down) != 2 || len(full.Slots[0].Alarms) != 2 {
		t.Fatalf("owner reads %+v, want an outage with both displays down and alarmed (the fixture, not the fix, is wrong)", full)
	}

	system := grant{role: "viewer", scopeKind: "system", scopeID: sysID, scopeOp: scope.OpSelf}
	readers := []struct {
		name   string
		grants []grant
		opens  []string // the components the reader can open, so the only ones it may be told of
	}{
		{"system grant", []grant{system}, []string{}},
		{"system grant and one component", []grant{system, {role: "viewer", scopeKind: "component", scopeID: disp1ID}}, []string{"disp-1"}},
	}
	for i, r := range readers {
		tok := userWithGrants(t, ctx, dsn, "reader-"+string(rune('a'+i)), r.grants)
		for _, name := range []string{"disp-1", "disp-2"} {
			want := http.StatusNotFound
			if slices.Contains(r.opens, name) {
				want = http.StatusOK
			}
			c.do(tok, http.MethodGet, "/components/"+name, nil, want)
		}

		w, raw := read(tok)
		if w.Verdict != full.Verdict || w.Reason != full.Reason {
			t.Errorf("%s: health %q (%q), want %q (%q): the verdict is the system's own", r.name, w.Verdict, w.Reason, full.Verdict, full.Reason)
		}
		s, fs := w.Slots[0], full.Slots[0]
		if s.Satisfying != fs.Satisfying || s.Short != fs.Short || s.Spare != fs.Spare || s.Impaired != fs.Impaired {
			t.Errorf("%s: slot counts %+v, want the owner's %+v", r.name, s, fs)
		}
		if !slices.Equal(s.AssignedTo, r.opens) || !slices.Equal(s.Down, r.opens) {
			t.Errorf("%s: assigned_to %v, down %v, want %v in both", r.name, s.AssignedTo, s.Down, r.opens)
		}
		if wantHidden := 2 - len(r.opens); s.Hidden != wantHidden {
			t.Errorf("%s: hidden = %d, want %d (the occupants outside the reader's scope, counted and never named)", r.name, s.Hidden, wantHidden)
		}
		named := []string{}
		for _, a := range s.Alarms {
			named = append(named, a.Component)
		}
		for _, m := range w.Members {
			named = append(named, m.Name)
		}
		for _, n := range named {
			if !slices.Contains(r.opens, n) {
				t.Errorf("%s: the health read names %s, which the reader cannot open", r.name, n)
			}
		}
		// Nothing of a hidden display travels but the name and label of the
		// one whose alarm caused the outage, in a root_alarm (ADR-3869, the
		// guard's keyed exemption): not its id, its alarm's id or message, and
		// not its name anywhere else.
		var body any
		if err := json.Unmarshal([]byte(raw), &body); err != nil {
			t.Fatal(err)
		}
		rest, _ := json.Marshal(stripExempt("/systems/{name}/health", body))
		for _, hidden := range []string{"disp-1", "disp-2"} {
			if slices.Contains(r.opens, hidden) {
				continue
			}
			for _, leak := range []string{hidden, ids[hidden], alarmIDs[hidden], hidden + " is dark"} {
				if strings.Contains(string(rest), leak) {
					t.Errorf("%s: the health body carries %q of %s, which the reader cannot open: %s", r.name, leak, hidden, clip(rest, leak))
				}
			}
		}
	}
}
