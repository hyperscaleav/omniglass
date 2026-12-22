package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// guestSignIn starts a guest session through POST /auth/guest and returns its
// status and the session token the answer carries (cookie and body agree).
func guestSignIn(t *testing.T, base string) (int, string) {
	t.Helper()
	resp, err := http.Post(base+"/api/v1/auth/guest", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, ""
	}
	var body struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil || body.Token == "" {
		t.Fatalf("guest sign-in answered %v (%v), want a session token", body, err)
	}
	cookie := ""
	for _, ck := range resp.Cookies() {
		if ck.Name == "og-session" {
			cookie = ck.Value
		}
	}
	if cookie != body.Token {
		t.Fatalf("guest sign-in's cookie %q and body token %q differ", cookie, body.Token)
	}
	return resp.StatusCode, body.Token
}

// Guest sign-in (#3226, ruled 2026-12-05): every install holds the platform
// guest, and guest sign-in is off until an admin turns on auth.guest_enabled.
// Off, /auth/status says so and POST /auth/guest is a 404. On, each sign-in
// starts a session of its own for the guest, read-only on every route. The
// guest never signs in with a password, and turning the setting off ends
// every guest session at its next request.
func TestGuestSignIn(t *testing.T) {
	t.Parallel()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}
	owner := bootstrapOwnerTok(t, ctx, gw)

	status := func() bool {
		t.Helper()
		var s struct {
			GuestEnabled *bool `json:"guest_enabled"`
		}
		if err := json.Unmarshal(c.do("", http.MethodGet, "/auth/status", nil, http.StatusOK), &s); err != nil || s.GuestEnabled == nil {
			t.Fatalf("auth/status carries no guest_enabled (%v)", err)
		}
		return *s.GuestEnabled
	}
	if status() {
		t.Fatal("guest sign-in is on in a fresh install, want off")
	}
	if code, _ := guestSignIn(t, srv.URL); code != http.StatusNotFound {
		t.Fatalf("guest sign-in while off = %d, want 404", code)
	}

	c.do(owner, http.MethodPatch, "/settings/auth", map[string]any{"guest_enabled": true}, http.StatusOK)
	if !status() {
		t.Fatal("guest sign-in turned on, /auth/status still says off")
	}
	code, one := guestSignIn(t, srv.URL)
	if code != http.StatusOK {
		t.Fatalf("guest sign-in while on = %d, want 200", code)
	}
	_, two := guestSignIn(t, srv.URL)
	if one == two {
		t.Fatal("two guest sign-ins share a session, want one each")
	}
	var me struct {
		Person   struct{ Username string } `json:"person"`
		Grants   []struct{ Role string }   `json:"grants"`
		ReadOnly bool                      `json:"read_only"`
	}
	if err := json.Unmarshal(c.do(one, http.MethodGet, "/auth/me", nil, http.StatusOK), &me); err != nil {
		t.Fatal(err)
	}
	if me.Person.Username != "guest" || len(me.Grants) != 1 || me.Grants[0].Role != "guest" {
		t.Fatalf("a guest session is %+v, want the guest with its one guest grant", me)
	}
	// The session reports it is read-only (#3236), so the console hides the
	// self-service writes the server refuses; a normal user's is not.
	if !me.ReadOnly {
		t.Fatal("a guest session's /auth/me says read_only=false, want true")
	}
	var ownerMe struct {
		ReadOnly bool `json:"read_only"`
	}
	if err := json.Unmarshal(c.do(owner, http.MethodGet, "/auth/me", nil, http.StatusOK), &ownerMe); err != nil || ownerMe.ReadOnly {
		t.Fatalf("an owner's /auth/me read_only = %v (%v), want false", ownerMe.ReadOnly, err)
	}
	if code, _ := c.send(one, http.MethodPost, "/locations", map[string]any{"name": "x", "location_type": "campus"}); code != http.StatusForbidden {
		t.Fatalf("a write from a guest session = %d, want 403", code)
	}
	if code, _ := c.send(two, http.MethodPost, "/auth/me:changePassword", map[string]any{"current_password": "x", "new_password": "orange-boat-42x"}); code != http.StatusForbidden {
		t.Fatalf("a guest changing its password = %d, want 403", code)
	}
	// No password signs the guest in.
	b, _ := json.Marshal(map[string]string{"username": "guest", "password": "guest"})
	resp, err := http.Post(srv.URL+"/api/v1/auth/login", "application/json", bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("password sign-in as guest = %d, want 401", resp.StatusCode)
	}

	// Turned off, the guest's sessions end at their next request.
	c.do(owner, http.MethodPatch, "/settings/auth", map[string]any{"guest_enabled": false}, http.StatusOK)
	if code, _ := c.send(one, http.MethodGet, "/auth/me", nil); code != http.StatusUnauthorized {
		t.Fatalf("a guest session after guest sign-in was turned off = %d, want 401", code)
	}
	if code, _ := guestSignIn(t, srv.URL); code != http.StatusNotFound {
		t.Fatalf("guest sign-in turned off again = %d, want 404", code)
	}
}
