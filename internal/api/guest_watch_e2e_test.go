package api_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
)

// Every visitor to a public lab is the one guest user (#3226), so the
// per-user cap on open watches would be one budget all of them share: one
// visitor holding the cap open would stop every other console's live
// updates. A guest-only user's watches are capped per session instead, so a
// visitor holds only its own.
func TestAGuestsWatchesAreCappedPerSession(t *testing.T) {
	t.Parallel()
	f := newViewsFixture(t, api.WithViewWatchLimits(1, 0, 0))
	var u struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(f.c.do(f.ownerTok, http.MethodPost, "/users", map[string]string{"username": "guest", "password": "orange-boat-42x"}, http.StatusCreated), &u); err != nil {
		t.Fatal(err)
	}
	f.c.do(f.ownerTok, http.MethodPost, "/users/"+u.ID+"/grants", map[string]any{"role": "guest", "scope_kind": "all"}, http.StatusCreated)
	session := func() string {
		t.Helper()
		b, _ := json.Marshal(map[string]string{"username": "guest", "password": "orange-boat-42x"})
		resp, err := http.Post(f.base+"/api/v1/auth/login", "application/json", bytes.NewReader(b))
		if err != nil || resp.StatusCode != http.StatusNoContent {
			t.Fatalf("sign in: %v %v", err, resp)
		}
		defer resp.Body.Close()
		for _, ck := range resp.Cookies() {
			if ck.Name == "og-session" {
				return ck.Value
			}
		}
		t.Fatal("no session cookie")
		return ""
	}
	one, two := session(), session()
	bindings := []map[string]any{metricBinding(nil)}
	if w := f.openWatch(t, one, bindings, ""); w.status != http.StatusOK {
		t.Fatalf("the first visitor's watch: %d, want 200", w.status)
	}
	if w := f.openWatch(t, one, bindings, ""); w.status != http.StatusTooManyRequests {
		t.Fatalf("the first visitor's second watch: %d, want 429 at its own cap", w.status)
	}
	if w := f.openWatch(t, two, bindings, ""); w.status != http.StatusOK {
		t.Fatalf("another visitor's watch: %d, want 200: a guest's cap is per session, not shared", w.status)
	}
}

// Every visitor to a public lab is the one guest user (#3226), so its session
// list would show each visitor every other visitor's address and browser. A
// guest-only user's list holds its own session alone.
func TestAGuestsSessionListHoldsOnlyItsOwnSession(t *testing.T) {
	t.Parallel()
	f := newViewsFixture(t)
	var u struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(f.c.do(f.ownerTok, http.MethodPost, "/users", map[string]string{"username": "guest", "password": "orange-boat-42x"}, http.StatusCreated), &u); err != nil {
		t.Fatal(err)
	}
	f.c.do(f.ownerTok, http.MethodPost, "/users/"+u.ID+"/grants", map[string]any{"role": "guest", "scope_kind": "all"}, http.StatusCreated)
	var sessions []string
	for range 3 {
		b, _ := json.Marshal(map[string]string{"username": "guest", "password": "orange-boat-42x"})
		resp, err := http.Post(f.base+"/api/v1/auth/login", "application/json", bytes.NewReader(b))
		if err != nil || resp.StatusCode != http.StatusNoContent {
			t.Fatalf("sign in: %v %v", err, resp)
		}
		for _, ck := range resp.Cookies() {
			if ck.Name == "og-session" {
				sessions = append(sessions, ck.Value)
			}
		}
		resp.Body.Close()
	}
	var list struct {
		Sessions []struct {
			Current bool `json:"current"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(f.c.do(sessions[1], http.MethodGet, "/auth/me/sessions", nil, http.StatusOK), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Sessions) != 1 || !list.Sessions[0].Current {
		t.Fatalf("a guest's session list = %+v, want its own session alone", list.Sessions)
	}
}
