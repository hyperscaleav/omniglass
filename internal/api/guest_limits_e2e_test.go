package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// guestSignInFrom starts a guest session as a client at addr, forwarded by
// the loopback proxy the default trust believes.
func guestSignInFrom(t *testing.T, base, addr string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, base+"/api/v1/auth/guest", nil)
	req.Header.Set("X-Forwarded-For", addr)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusTooManyRequests && resp.Header.Get("Retry-After") == "" {
			t.Error("a 429 from guest sign-in carries no Retry-After")
		}
		return resp.StatusCode, ""
	}
	var body struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&body)
	return resp.StatusCode, body.Token
}

// A guest session lives only while the guest is guest-only (#3226 review):
// granted another role, its open sessions end at their next request rather
// than holding that role for every visitor, and guest sign-in refuses; with
// the role taken back, guest sign-in works again.
func TestAGuestSessionEndsWhenTheGuestGainsARole(t *testing.T) {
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
	c.do(owner, http.MethodPatch, "/settings/auth", map[string]any{"guest_enabled": true}, http.StatusOK)
	_, session := guestSignIn(t, srv.URL)
	var me struct {
		User struct{ ID string } `json:"user"`
	}
	if err := json.Unmarshal(c.do(session, http.MethodGet, "/auth/me", nil, http.StatusOK), &me); err != nil || me.User.ID == "" {
		t.Fatalf("the guest's id: %v", err)
	}
	var grant struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(c.do(owner, http.MethodPost, "/users/"+me.User.ID+"/grants", map[string]any{"role": "operator", "scope_kind": "all"}, http.StatusCreated), &grant); err != nil {
		t.Fatal(err)
	}
	if code, _ := c.send(session, http.MethodGet, "/auth/me", nil); code != http.StatusUnauthorized {
		t.Fatalf("an open guest session after the guest was granted operator = %d, want 401", code)
	}
	if code, _ := c.send(session, http.MethodPost, "/locations", map[string]any{"name": "x", "location_type": "campus"}); code != http.StatusUnauthorized {
		t.Fatalf("a write from that session = %d, want 401", code)
	}
	if code, _ := guestSignIn(t, srv.URL); code != http.StatusNotFound {
		t.Fatalf("guest sign-in while the guest holds operator = %d, want 404", code)
	}
	c.do(owner, http.MethodDelete, "/users/"+me.User.ID+"/grants/"+grant.ID, nil, http.StatusNoContent)
	if code, _ := guestSignIn(t, srv.URL); code != http.StatusOK {
		t.Fatalf("guest sign-in with operator taken back = %d, want 200", code)
	}
}

// Guest sign-in is public, so it is bounded (#3226 review): each client
// address has a small bucket of sign-ins, past it a 429 with Retry-After,
// while another address still signs in; and the guest holds at most a cap of
// live sessions, the oldest ended as a new one starts, so a loop cannot grow
// the database or the guest's session list without bound.
func TestGuestSignInIsBounded(t *testing.T) {
	t.Parallel()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	srv := httptest.NewServer(api.NewHandler(gw, api.WithGuestSignInLimits(0.001, 3, 4)))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}
	owner := bootstrapOwnerTok(t, ctx, gw)
	c.do(owner, http.MethodPatch, "/settings/auth", map[string]any{"guest_enabled": true}, http.StatusOK)

	var first string
	for i := 0; i < 3; i++ {
		code, tok := guestSignInFrom(t, srv.URL, "198.51.100.7")
		if code != http.StatusOK {
			t.Fatalf("sign-in %d from one address = %d, want 200 within its burst", i+1, code)
		}
		if i == 0 {
			first = tok
		}
	}
	if code, _ := guestSignInFrom(t, srv.URL, "198.51.100.7"); code != http.StatusTooManyRequests {
		t.Fatalf("a fourth rapid sign-in from one address = %d, want 429", code)
	}
	var last string
	for _, addr := range []string{"198.51.100.8", "198.51.100.9", "198.51.100.10"} {
		code, tok := guestSignInFrom(t, srv.URL, addr)
		if code != http.StatusOK {
			t.Fatalf("a sign-in from %s = %d, want 200: another visitor still signs in", addr, code)
		}
		last = tok
	}
	g, err := gw.PlatformGuest(ctx)
	if err != nil {
		t.Fatal(err)
	}
	creds, err := gw.ListBearerCredentials(ctx, g.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(creds) > 4 {
		t.Fatalf("the guest holds %d live sessions after six sign-ins, want at most the cap of 4", len(creds))
	}
	if code, _ := c.send(first, http.MethodGet, "/auth/me", nil); code != http.StatusUnauthorized {
		t.Fatalf("the oldest guest session past the cap = %d, want 401 (ended)", code)
	}
	if code, _ := c.send(last, http.MethodGet, "/auth/me", nil); code != http.StatusOK {
		t.Fatalf("the newest guest session = %d, want 200", code)
	}
}
