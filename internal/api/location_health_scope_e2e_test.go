package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// TestALocationHealthNamesOnlyTheSystemsItsReaderLists is #2487: a location's
// health drill-down names exactly the systems its reader can list and open,
// whatever grant shape admitted the location. A `self` location grant reads
// annex itself and reaches no system placed in it (a leaf-lock,
// TestTheCrossTierReachIsOnlyASubtreeLocationGrants), so before #2487 its
// health read named av while the system list was empty and av 404ed.
//
// The verdict is the location's own health, folded over every system beneath
// it, and the drill-down is what the reader can open (ADR-2487): annex holds
// boardroom, whose one display is down, so annex reads boardroom's outage for
// every reader while only a reader who can open boardroom is told which system
// it is.
func TestALocationHealthNamesOnlyTheSystemsItsReaderLists(t *testing.T) {
	t.Parallel()
	f := newLocationGrantFixture(t)
	ctx := context.Background()

	f.c.do(f.owner, http.MethodPost, "/standards", map[string]any{"name": "annex-room", "label": "Annex Room"}, http.StatusCreated)
	f.c.do(f.owner, http.MethodPatch, "/standards/local/annex-room/slots/display", map[string]any{
		"label": "Display", "quorum": 1, "accepted_types": []string{"generic-device"},
	}, http.StatusOK)
	f.c.do(f.owner, http.MethodPost, "/systems", map[string]any{
		"name": "boardroom", "standard_id": "annex-room", "location": "annex",
	}, http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/components", map[string]any{"name": "panel", "product": "generic-device", "system": "boardroom"}, http.StatusCreated)
	f.c.do(f.owner, http.MethodPut, "/systems/boardroom/slots/display/assignments/panel", nil, http.StatusNoContent)
	f.c.do(f.owner, http.MethodPost, "/components/panel/alarms", map[string]any{"severity": "high", "message": "panel off"}, http.StatusCreated)
	gw, err := storage.NewPG(ctx, f.dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	t.Cleanup(gw.Close)
	tick(t, ctx, gw)
	var board healthWire
	if err := json.Unmarshal(f.c.do(f.owner, http.MethodGet, "/systems/boardroom/health", nil, http.StatusOK), &board); err != nil {
		t.Fatalf("decode boardroom health: %v", err)
	}
	if board.Verdict != "outage" {
		t.Fatalf("boardroom reads %s, want outage for the location to fold (the fixture, not the fix, is wrong)", board.Verdict)
	}

	annexID := entityID(t, f.c, f.owner, "/locations", "annex")
	eastID := entityID(t, f.c, f.owner, "/locations", "east")
	avID := entityID(t, f.c, f.owner, "/systems", "av")
	selfAnnex := grant{role: "viewer", scopeKind: "location", scopeID: annexID, scopeOp: "self"}
	readers := []struct {
		name   string
		grants []grant
		// want is the systems under annex the reader lists, and so the
		// systems annex's health must name.
		want []string
	}{
		{"self location grant", []grant{selfAnnex}, []string{}},
		{"self location grant and one system", []grant{selfAnnex, {role: "viewer", scopeKind: "system", scopeID: avID}}, []string{"av"}},
		{"subtree location grant", []grant{{role: "viewer", scopeKind: "location", scopeID: eastID}}, []string{"av", "boardroom"}},
		{"under-only deploy grant", []grant{{role: "deploy", scopeKind: "location", scopeID: eastID, scopeOp: "subtree_excl_root"}}, []string{"av", "boardroom"}},
	}
	for i, r := range readers {
		tok := userWithGrants(t, ctx, f.dsn, "reader-"+string(rune('a'+i)), r.grants)

		listed := listNames(t, f.c, tok, "/systems")
		slices.Sort(listed)
		if listed == nil {
			listed = []string{}
		}
		if !slices.Equal(listed, r.want) {
			t.Fatalf("%s: lists systems %v, want %v (the fixture, not the fix, is wrong)", r.name, listed, r.want)
		}

		var w healthWire
		if err := json.Unmarshal(f.c.do(tok, http.MethodGet, "/locations/annex/health", nil, http.StatusOK), &w); err != nil {
			t.Fatalf("%s: decode annex health: %v", r.name, err)
		}
		named := make([]string, 0, len(w.Systems))
		for _, s := range w.Systems {
			named = append(named, s.Name)
		}
		slices.Sort(named)
		if !slices.Equal(named, listed) {
			t.Errorf("%s: annex health names systems %v, but the reader lists %v", r.name, named, listed)
		}
		// Every system it names opens, by name and by its health.
		for _, name := range named {
			f.c.do(tok, http.MethodGet, "/systems/"+name, nil, http.StatusOK)
			f.c.do(tok, http.MethodGet, "/systems/"+name+"/health", nil, http.StatusOK)
		}
		if w.Verdict != board.Verdict {
			t.Errorf("%s: annex health = %q, want %q, the location's own health over every system beneath it", r.name, w.Verdict, board.Verdict)
		}
	}

	// The owner reads both systems and the same verdict, so each narrower
	// drill-down above is the scope boundary rather than a missing system.
	var w healthWire
	if err := json.Unmarshal(f.c.do(f.owner, http.MethodGet, "/locations/annex/health", nil, http.StatusOK), &w); err != nil {
		t.Fatalf("decode owner annex health: %v", err)
	}
	if len(w.Systems) != 2 || w.Verdict != board.Verdict {
		t.Errorf("owner annex health = %q over %+v, want %q over av and boardroom", w.Verdict, w.Systems, board.Verdict)
	}
}
