package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// TestPasswordLoginCookieSession drives the whole login path against the real
// binary: a wrong password is 401, a right one sets an httpOnly session cookie
// that authenticates /auth/me, no cookie is 401, and logout revokes the token so
// the same cookie stops working. Skipped under -short.
func TestPasswordLoginCookieSession(t *testing.T) {
	t.Parallel()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()

	pwHash, err := auth.HashPassword("s3cret-pw")
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	_, bh, bp, _ := auth.NewBearerToken()
	if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{
		Username: "ops", SecretHash: bh, Prefix: bp, PasswordHash: pwHash,
	}); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}

	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()

	login := func(user, pw string) *http.Response {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"username": user, "password": pw})
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/api/v1/auth/login", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("login request: %v", err)
		}
		return resp
	}
	me := func(c *http.Cookie) (int, []byte) {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/v1/auth/me", nil)
		if c != nil {
			req.AddCookie(c)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("me request: %v", err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, b
	}

	// Wrong password: 401, no cookie.
	if bad := login("ops", "nope"); bad.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong password: want 401, got %d", bad.StatusCode)
	} else {
		bad.Body.Close()
	}

	// Right password: 204 plus an httpOnly session cookie.
	ok := login("ops", "s3cret-pw")
	if ok.StatusCode != http.StatusNoContent {
		t.Fatalf("login: want 204, got %d", ok.StatusCode)
	}
	var session *http.Cookie
	for _, c := range ok.Cookies() {
		if c.Name == "og-session" {
			session = c
		}
	}
	ok.Body.Close()
	if session == nil || session.Value == "" {
		t.Fatal("expected an og-session cookie")
	}
	if !session.HttpOnly {
		t.Fatal("the session cookie must be HttpOnly")
	}
	// The session cookie carries a bounded absolute lifetime (not a forever cookie):
	// Max-Age is the fixed session lifetime in seconds, so a stolen cookie expires.
	if want := int(12 * time.Hour / time.Second); session.MaxAge != want {
		t.Fatalf("session cookie Max-Age = %d, want %d (the 12h session lifetime)", session.MaxAge, want)
	}

	// The cookie authenticates /auth/me; no cookie is 401.
	if code, body := me(session); code != http.StatusOK || !bytes.Contains(body, []byte(`"username":"ops"`)) {
		t.Fatalf("me via cookie: want 200 with ops, got %d (%s)", code, body)
	}
	if code, _ := me(nil); code != http.StatusUnauthorized {
		t.Fatalf("me without cookie: want 401, got %d", code)
	}

	// A stale or invalid bearer header must not shadow a valid session cookie: the
	// authn middleware falls through to the cookie.
	stale, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/v1/auth/me", nil)
	stale.AddCookie(session)
	stale.Header.Set("Authorization", "Bearer ogp_deadbeef_notarealtoken")
	staleResp, err := http.DefaultClient.Do(stale)
	if err != nil {
		t.Fatalf("me with stale bearer + cookie: %v", err)
	}
	staleResp.Body.Close()
	if staleResp.StatusCode != http.StatusOK {
		t.Fatalf("a stale bearer should fall through to the cookie: want 200, got %d", staleResp.StatusCode)
	}

	// Logout revokes the session token: the same cookie no longer authenticates.
	lreq, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/api/v1/auth/logout", nil)
	lreq.AddCookie(session)
	lresp, err := http.DefaultClient.Do(lreq)
	if err != nil {
		t.Fatalf("logout: %v", err)
	}
	lresp.Body.Close()
	if code, _ := me(session); code != http.StatusUnauthorized {
		t.Fatalf("me after logout: want 401, got %d", code)
	}
}

// TestLoginLockoutEndpoint drives the brute-force lockout through the real login
// endpoint (issue #158): a run of wrong passwords locks the account so that even
// the correct password returns the same generic 401, and once the lock window
// passes the correct password logs in again. Skipped under -short.
func TestLoginLockoutEndpoint(t *testing.T) {
	t.Parallel()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	pwHash, err := auth.HashPassword("orange-boat-42x")
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	_, bh, bp, _ := auth.NewBearerToken()
	if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{
		Username: "ops", SecretHash: bh, Prefix: bp, PasswordHash: pwHash,
	}); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}

	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()

	login := func(pw string) int {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"username": "ops", "password": pw})
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/api/v1/auth/login", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("login request: %v", err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}

	// Five wrong passwords lock the account.
	for i := 0; i < 5; i++ {
		if code := login("nope"); code != http.StatusUnauthorized {
			t.Fatalf("wrong attempt %d: want 401, got %d", i+1, code)
		}
	}
	// The correct password is now refused with the SAME generic 401 (the lock is not
	// distinguishable from a bad credential to the client).
	if code := login("orange-boat-42x"); code != http.StatusUnauthorized {
		t.Fatalf("correct password while locked: want a generic 401, got %d", code)
	}

	// Force the lock window to expire, then the correct password logs in (204).
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("raw conn: %v", err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, `update person set locked_until = now() - interval '1 hour' where username = 'ops'`); err != nil {
		t.Fatalf("expire lock: %v", err)
	}
	if code := login("orange-boat-42x"); code != http.StatusNoContent {
		t.Fatalf("correct password after cooldown: want 204, got %d", code)
	}
}

// TestAuthStatus proves the public /auth/status flips from not-bootstrapped to
// bootstrapped when the first owner is created, with no auth required (it drives
// the login screen's bootstrap hint). Skipped under -short.
func TestAuthStatus(t *testing.T) {
	t.Parallel()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()

	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()

	status := func() bool {
		t.Helper()
		resp, err := http.DefaultClient.Get(srv.URL + "/api/v1/auth/status")
		if err != nil {
			t.Fatalf("status: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status code: want 200, got %d", resp.StatusCode)
		}
		var body struct {
			Bootstrapped bool `json:"bootstrapped"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&body)
		return body.Bootstrapped
	}

	if status() {
		t.Fatal("a fresh system should report not bootstrapped")
	}
	_, bh, bp, _ := auth.NewBearerToken()
	if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{Username: "ops", SecretHash: bh, Prefix: bp}); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	if !status() {
		t.Fatal("after bootstrap the system should report bootstrapped")
	}
}

// TestAuthStatusReportsALab proves the public /auth/status says whether the
// server runs as a lab (#1195): the console's "lab instance" banner reads it,
// on the login page before anyone signs in. A server that is not a lab says
// so too, so the banner never shows on a real deployment.
func TestAuthStatusReportsALab(t *testing.T) {
	t.Parallel()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	for _, tc := range []struct {
		name string
		opts []api.Option
		want bool
	}{
		{"a real server", nil, false},
		{"a lab", []api.Option{api.WithLab(true)}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(api.NewHandler(gw, tc.opts...))
			defer srv.Close()
			resp, err := http.DefaultClient.Get(srv.URL + "/api/v1/auth/status")
			if err != nil {
				t.Fatalf("status: %v", err)
			}
			defer resp.Body.Close()
			var body map[string]any
			if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
				t.Fatalf("decode: %v", err)
			}
			lab, present := body["lab"]
			if !present || lab != tc.want {
				t.Fatalf("auth/status lab = %v (present %v), want %v", lab, present, tc.want)
			}
		})
	}
}

// A lab reports how its console renders (#3225): lab by default, showcase when
// the run asked. A server that is not a lab reports none at all, whatever it
// was handed: a showcase is always a lab.
func TestAuthStatusReportsThePresentationOnALab(t *testing.T) {
	t.Parallel()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	for _, tc := range []struct {
		name string
		opts []api.Option
		want any // nil: the key is absent
	}{
		{"a real server", nil, nil},
		{"a real server handed a showcase", []api.Option{api.WithPresentation("showcase")}, nil},
		{"a lab with no presentation named", []api.Option{api.WithLab(true)}, "lab"},
		{"a lab", []api.Option{api.WithLab(true), api.WithPresentation("lab")}, "lab"},
		{"a showcase", []api.Option{api.WithLab(true), api.WithPresentation("showcase")}, "showcase"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(api.NewHandler(gw, tc.opts...))
			defer srv.Close()
			resp, err := http.DefaultClient.Get(srv.URL + "/api/v1/auth/status")
			if err != nil {
				t.Fatalf("status: %v", err)
			}
			defer resp.Body.Close()
			var body map[string]any
			if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
				t.Fatalf("decode: %v", err)
			}
			got, present := body["presentation"]
			if tc.want == nil && present {
				t.Fatalf("auth/status presentation = %v, want it absent", got)
			}
			if tc.want != nil && got != tc.want {
				t.Fatalf("auth/status presentation = %v (present %v), want %v", got, present, tc.want)
			}
		})
	}
}

// A public lab (#3226) publishes its guest login on the public /auth/status,
// so the sign-in page can name it before anyone signs in; any other server,
// a lab included, names none.
func TestAuthStatusNamesAPublicLabsGuestLogin(t *testing.T) {
	t.Parallel()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	for _, tc := range []struct {
		name string
		opts []api.Option
		want map[string]any
	}{
		{"a real server", nil, nil},
		{"a lab", []api.Option{api.WithLab(true)}, nil},
		{"a public lab", []api.Option{api.WithLab(true), api.WithPublicGuest("guest", "guest")}, map[string]any{"username": "guest", "password": "guest"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(api.NewHandler(gw, tc.opts...))
			defer srv.Close()
			resp, err := http.DefaultClient.Get(srv.URL + "/api/v1/auth/status")
			if err != nil {
				t.Fatalf("status: %v", err)
			}
			defer resp.Body.Close()
			var body map[string]any
			if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
				t.Fatalf("decode: %v", err)
			}
			got, _ := body["guest_login"].(map[string]any)
			if tc.want == nil {
				if body["guest_login"] != nil {
					t.Fatalf("auth/status guest_login = %v, want none", body["guest_login"])
				}
				return
			}
			if got["username"] != tc.want["username"] || got["password"] != tc.want["password"] {
				t.Fatalf("auth/status guest_login = %v, want %v", got, tc.want)
			}
		})
	}
}

// A public lab in the showcase reports both on /auth/status (#3226, #3225):
// the showcase presentation, so the console drops the lab's surfaces, and the
// guest login, so the sign-in page names it.
func TestAuthStatusReportsAPublicShowcase(t *testing.T) {
	t.Parallel()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	srv := httptest.NewServer(api.NewHandler(gw, api.WithLab(true), api.WithPresentation("showcase"), api.WithPublicGuest("guest", "guest")))
	defer srv.Close()
	resp, err := http.DefaultClient.Get(srv.URL + "/api/v1/auth/status")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body struct {
		Presentation string                    `json:"presentation"`
		GuestLogin   struct{ Username string } `json:"guest_login"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body.Presentation != "showcase" || body.GuestLogin.Username != "guest" {
		t.Fatalf("auth/status = %+v, want the showcase and the guest login", body)
	}
}
