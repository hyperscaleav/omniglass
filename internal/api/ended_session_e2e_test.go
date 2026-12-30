package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// impersonationEnded is the problem type a client tells an ended View as or
// Act as session by (#4251).
const impersonationEnded = "urn:omniglass:impersonation-ended"

// endedStack is one server with an owner signed in by password, the way a
// browser is: a session cookie, plus whatever bearer the page sends.
type endedStack struct {
	t    *testing.T
	ctx  context.Context
	base string
	gw   *storage.PG
	db   *pgx.Conn
	c    *apiClient
	root string // the owner's bearer, for the test's own set-up
}

const endedPassword = "orange-boat-42x"

func newEndedStack(t *testing.T) *endedStack {
	t.Helper()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	t.Cleanup(gw.Close)
	srv := httptest.NewServer(api.NewHandler(gw, api.WithViewWatchLimits(0, 0, 200*time.Millisecond)))
	t.Cleanup(srv.Close)
	db, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = db.Close(ctx) })
	s := &endedStack{t: t, ctx: ctx, base: srv.URL, gw: gw, db: db, c: &apiClient{t: t, ctx: ctx, base: srv.URL}}
	s.root = bootstrapOwnerTok(t, ctx, gw)
	return s
}

// person creates a person with a password and one fleet-wide role.
func (s *endedStack) person(name, role string) string {
	s.t.Helper()
	var out struct {
		ID string `json:"id"`
	}
	b := s.c.do(s.root, http.MethodPost, "/users", map[string]string{"username": name, "password": endedPassword}, http.StatusCreated)
	if err := json.Unmarshal(b, &out); err != nil {
		s.t.Fatalf("create %s: %v", name, err)
	}
	if _, err := s.db.Exec(s.ctx, `insert into user_grant (user_id, role_id, scope_kind, scope_op) values ($1, (select id from role where name = $2), 'all', 'subtree')`, out.ID, role); err != nil {
		s.t.Fatalf("grant %s: %v", name, err)
	}
	return out.ID
}

// signIn is a password sign-in, answering the session cookie's value.
func (s *endedStack) signIn(name string) string {
	s.t.Helper()
	resp := s.raw("", "", http.MethodPost, "/auth/login", map[string]string{"username": name, "password": endedPassword})
	if resp.status != http.StatusNoContent || resp.cookie == "" {
		s.t.Fatalf("sign in %s: %d (%s)", name, resp.status, resp.body)
	}
	return resp.cookie
}

type endedAnswer struct {
	status int
	kind   string // the problem's type
	body   string
	cookie string
	// cleared is whether the answer drops the session cookie.
	cleared bool
}

// raw sends a request as a browser page does: the page's bearer and the
// browser's cookie, either left out when empty.
func (s *endedStack) raw(bearer, cookie, method, path string, body any) endedAnswer {
	s.t.Helper()
	var rdr io.Reader = http.NoBody
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	}
	ctx, cancel := context.WithTimeout(s.ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, s.base+"/api/v1"+path, rdr)
	if err != nil {
		s.t.Fatalf("request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: "og-session", Value: cookie})
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		s.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	out := endedAnswer{status: resp.StatusCode}
	for _, c := range resp.Cookies() {
		if c.Name == "og-session" {
			out.cookie, out.cleared = c.Value, c.MaxAge < 0
		}
	}
	b, _ := io.ReadAll(resp.Body)
	out.body = string(b)
	assertMarkedProblem(s.t, resp, b)
	var problem struct {
		Type string `json:"type"`
	}
	_ = json.Unmarshal(b, &problem)
	out.kind = problem.Type
	return out
}

// impersonate starts a session from a sign-in and answers its token.
func (s *endedStack) impersonate(cookie, target, mode string) string {
	s.t.Helper()
	a := s.raw("", cookie, http.MethodPost, "/users/"+target+":impersonate", map[string]any{"mode": mode})
	var out struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal([]byte(a.body), &out); err != nil || a.status != http.StatusCreated || out.Token == "" {
		s.t.Fatalf("impersonate %s %s: %d (%s)", target, mode, a.status, a.body)
	}
	return out.Token
}

func (s *endedStack) exec(sql string, args ...any) {
	s.t.Helper()
	if _, err := s.db.Exec(s.ctx, sql, args...); err != nil {
		s.t.Fatalf("%s: %v", sql, err)
	}
}

func (s *endedStack) audits() (n int) {
	s.t.Helper()
	if err := s.db.QueryRow(s.ctx, `select count(*) from audit_log`).Scan(&n); err != nil {
		s.t.Fatalf("count audit rows: %v", err)
	}
	return n
}

func (s *endedStack) live(what, token string) {
	s.t.Helper()
	if a := s.raw(token, "", http.MethodGet, "/auth/me", nil); a.status != http.StatusOK {
		s.t.Errorf("%s: the session answers %d, want it still live", what, a.status)
	}
}

func (s *endedStack) ended(what, token string) {
	s.t.Helper()
	if a := s.raw(token, "", http.MethodGet, "/auth/me", nil); a.status != http.StatusUnauthorized || a.kind != impersonationEnded {
		s.t.Errorf("%s: the session answers %d %q, want a 401 %s", what, a.status, a.kind, impersonationEnded)
	}
}

// A View as or Act as session that has ended is refused with its own reason,
// however it ended, on reads and writes alike, and nothing is written.
func TestEndedImpersonationIsRefused(t *testing.T) {
	t.Parallel()
	s := newEndedStack(t)
	s.person("admin-a", "owner")
	cookie := s.signIn("admin-a")
	hashOf := func(tok string) []byte { return auth.HashToken(tok) }

	ways := []struct {
		name string
		end  func(token, target string)
	}{
		{"expired", func(tok, _ string) {
			s.exec(`update impersonation_session set expires_at = now() - interval '1 second' where token_hash = $1`, hashOf(tok))
		}},
		{"revoked", func(tok, _ string) {
			s.exec(`update impersonation_session set revoked_at = now() where token_hash = $1`, hashOf(tok))
		}},
		{"stopped", func(tok, _ string) {
			if a := s.raw(tok, cookie, http.MethodPost, "/auth/me:stopImpersonation", nil); a.status != http.StatusNoContent {
				t.Fatalf("stop: %d (%s)", a.status, a.body)
			}
		}},
		{"target disabled", func(_, target string) {
			s.c.do(s.root, http.MethodPost, "/users/"+target+":disable", nil, http.StatusNoContent)
		}},
		{"target purged", func(_, target string) {
			s.c.do(s.root, http.MethodDelete, "/users/"+target, nil, http.StatusNoContent)
			s.c.do(s.root, http.MethodPost, "/users/"+target+":purge", nil, http.StatusNoContent)
		}},
	}
	requests := []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, "/auth/me", nil},
		{http.MethodGet, "/locations", nil},
		{http.MethodGet, "/auth/me/avatar", nil},
		{http.MethodGet, "/auth/me/sessions", nil},
		{http.MethodPost, "/locations", map[string]any{"name": "not-written", "location_type": "campus"}},
		{http.MethodPatch, "/auth/me", map[string]any{"label": "not written"}},
		{http.MethodPost, "/auth/me/tokens", map[string]any{"description": "not minted"}},
		{http.MethodPost, "/auth/me:stopImpersonation", nil},
	}
	for i, way := range ways {
		for _, mode := range []string{"view_as", "act_as"} {
			t.Run(way.name+"/"+mode, func(t *testing.T) {
				target := s.person(strings.ReplaceAll(mode, "_", "-")+"-target-"+string(rune('a'+i)), "viewer")
				tok := s.impersonate(cookie, target, mode)
				s.live("before it ends", tok)
				way.end(tok, target)
				before := s.audits()
				for _, r := range requests {
					a := s.raw(tok, cookie, r.method, r.path, r.body)
					if a.status != http.StatusUnauthorized || a.kind != impersonationEnded {
						t.Errorf("%s %s = %d %q, want a 401 %s", r.method, r.path, a.status, a.kind, impersonationEnded)
					}
				}
				if after := s.audits(); after != before {
					t.Errorf("%d audit rows were written by refused requests", after-before)
				}
			})
		}
	}
}

// A bearer the server does not know is not an ended session: the session
// cookie beside it still signs the person in.
func TestUnknownBearerLeavesTheCookie(t *testing.T) {
	t.Parallel()
	s := newEndedStack(t)
	s.person("admin-a", "owner")
	cookie := s.signIn("admin-a")
	stale, _, _, err := auth.NewBearerToken()
	if err != nil {
		t.Fatalf("mint: %v", err)
	}
	for _, bearer := range []string{stale, "not-a-token"} {
		if a := s.raw(bearer, cookie, http.MethodGet, "/locations", nil); a.status != http.StatusOK {
			t.Errorf("a read with an unknown bearer and a good cookie = %d, want 200", a.status)
		}
		if a := s.raw(bearer, cookie, http.MethodPatch, "/auth/me", map[string]any{"label": "A"}); a.status != http.StatusOK {
			t.Errorf("a write with an unknown bearer and a good cookie = %d, want 200", a.status)
		}
	}
}

// publicRoutes answer without signing anyone in, so no session is asked about.
var publicRoutes = map[string]bool{
	"GET /healthz":           true,
	"GET /auth/status":       true,
	"POST /auth/login":       true,
	"POST /auth/guest":       true,
	"POST /auth/logout":      true,
	"POST /outposts:claim":   true,
	"POST /webhooks/{token}": true,
	"GET /webhooks/{token}":  true,
	"HEAD /webhooks/{token}": true,
}

// Every route in the API spec refuses an ended session with its own reason, so
// a new route cannot forget it.
func TestEveryRouteRefusesAnEndedImpersonation(t *testing.T) {
	t.Parallel()
	s := newEndedStack(t)
	s.person("admin-a", "owner")
	target := s.person("target-a", "viewer")
	cookie := s.signIn("admin-a")
	tok := s.impersonate(cookie, target, "view_as")
	s.exec(`update impersonation_session set expires_at = now() - interval '1 second'`)
	walked := 0
	for _, op := range operations(t, s.gw) {
		key := op.method + " " + op.path
		if publicRoutes[key] {
			continue
		}
		walked++
		path := op.path
		for _, p := range op.pathParams {
			path = strings.ReplaceAll(path, "{"+p+"}", "x")
		}
		var body any
		if op.method == http.MethodPost || op.method == http.MethodPatch || op.method == http.MethodPut {
			body = map[string]any{}
		}
		if a := s.raw(tok, cookie, op.method, path, body); a.status != http.StatusUnauthorized || (a.kind != impersonationEnded && op.method != http.MethodHead) {
			t.Errorf("%s = %d %q, want a 401 %s", key, a.status, a.kind, impersonationEnded)
		}
	}
	if walked < 100 {
		t.Fatalf("only %d routes were walked", walked)
	}
}

// Signing out ends the View as and Act as sessions the person started, and
// nobody else's.
func TestSignOutEndsImpersonation(t *testing.T) {
	t.Parallel()
	s := newEndedStack(t)
	s.person("admin-a", "owner")
	s.person("admin-b", "owner")
	target := s.person("target-a", "viewer")
	other := s.impersonate(s.signIn("admin-b"), target, "act_as")

	signOut := func(bearer, cookie string) {
		t.Helper()
		if a := s.raw(bearer, cookie, http.MethodPost, "/auth/logout", nil); a.status != http.StatusNoContent {
			t.Fatalf("sign out: %d (%s)", a.status, a.body)
		}
	}
	for _, mode := range []string{"view_as", "act_as"} {
		cookie := s.signIn("admin-a")
		tok := s.impersonate(cookie, target, mode)
		signOut(tok, cookie)
		s.ended(mode+", signed out as the page does", tok)
		if a := s.raw("", cookie, http.MethodGet, "/auth/me", nil); a.status != http.StatusUnauthorized {
			t.Errorf("the sign-in answers %d after signing out, want 401", a.status)
		}

		cookie = s.signIn("admin-a")
		first, second := s.impersonate(cookie, target, mode), s.impersonate(cookie, target, mode)
		signOut("", cookie)
		s.ended(mode+", signed out with the cookie alone", first)
		s.ended(mode+", signed out with the cookie alone, the second", second)

		tok = s.impersonate(s.signIn("admin-a"), target, mode)
		signOut(tok, "")
		s.ended(mode+", signed out with the token alone", tok)
	}
	s.live("another person's", other)
}

// Whatever cuts a person off ends the sessions they started: their sessions
// revoked, one or all, their password reset or changed, their account disabled.
// A session ended by disabling somebody does not come back when they do.
func TestCuttingAPersonOffEndsTheirImpersonations(t *testing.T) {
	t.Parallel()
	s := newEndedStack(t)
	target := s.person("target-a", "viewer")
	bystander := s.impersonate(func() string { s.person("bystander", "owner"); return s.signIn("bystander") }(), target, "act_as")

	cases := []struct {
		name string
		cut  func(id, name, cookie string)
	}{
		{"all sessions revoked by an administrator", func(id, _, _ string) {
			s.c.do(s.root, http.MethodPost, "/users/"+id+"/sessions:revokeAll", map[string]string{"purpose": "session"}, http.StatusOK)
		}},
		{"the one session revoked by an administrator", func(id, _, _ string) {
			var list struct {
				Sessions []struct {
					ID string `json:"id"`
				} `json:"sessions"`
			}
			if err := json.Unmarshal(s.c.do(s.root, http.MethodGet, "/users/"+id+"/sessions", nil, http.StatusOK), &list); err != nil || len(list.Sessions) != 1 {
				t.Fatalf("list sessions: %v, %d of them", err, len(list.Sessions))
			}
			s.c.do(s.root, http.MethodPost, "/users/"+id+"/sessions/"+list.Sessions[0].ID+":revoke", nil, http.StatusNoContent)
		}},
		{"the password reset", func(id, _, _ string) {
			s.c.do(s.root, http.MethodPost, "/users/"+id+":resetPassword", map[string]string{"password": "purple-train-77y"}, http.StatusNoContent)
		}},
		{"the password changed by the person", func(_, _, cookie string) {
			if a := s.raw("", cookie, http.MethodPost, "/auth/me:changePassword", map[string]string{"current_password": endedPassword, "new_password": "purple-train-77y"}); a.status != http.StatusNoContent {
				t.Fatalf("change password: %d (%s)", a.status, a.body)
			}
		}},
		{"the account disabled and enabled again", func(id, _, _ string) {
			s.c.do(s.root, http.MethodPost, "/users/"+id+":disable", nil, http.StatusNoContent)
			s.c.do(s.root, http.MethodPost, "/users/"+id+":enable", nil, http.StatusNoContent)
		}},
		{"the account archived and restored", func(id, _, _ string) {
			s.c.do(s.root, http.MethodDelete, "/users/"+id, nil, http.StatusNoContent)
			s.c.do(s.root, http.MethodPost, "/users/"+id+":undelete", nil, http.StatusNoContent)
		}},
	}
	for i, tc := range cases {
		name := "admin-" + string(rune('a'+i))
		id := s.person(name, "admin")
		cookie := s.signIn(name)
		tok := s.impersonate(cookie, target, "view_as")
		s.live(tc.name+", before", tok)
		tc.cut(id, name, cookie)
		s.ended(tc.name, tok)
	}

	viewed := s.person("target-b", "viewer")
	tok := s.impersonate(s.signIn("bystander"), viewed, "view_as")
	s.c.do(s.root, http.MethodPost, "/users/"+viewed+":disable", nil, http.StatusNoContent)
	s.c.do(s.root, http.MethodPost, "/users/"+viewed+":enable", nil, http.StatusNoContent)
	s.ended("the target disabled and enabled again", tok)
	s.live("somebody else's", bystander)
}

// A live stream stops once the session it was opened with has ended.
func TestStreamStopsWhenImpersonationEnds(t *testing.T) {
	t.Parallel()
	s := newEndedStack(t)
	s.person("admin-a", "owner")
	target := s.person("target-a", "viewer")
	cookie := s.signIn("admin-a")
	tok := s.impersonate(cookie, target, "view_as")
	ctx, cancel := context.WithTimeout(s.ctx, 15*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, s.base+"/api/v1/views:watch?topics=component:none", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	req.AddCookie(&http.Cookie{Name: "og-session", Value: cookie})
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("open the stream: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("open the stream: %d (%s)", resp.StatusCode, b)
	}
	if a := s.raw("", cookie, http.MethodPost, "/auth/logout", nil); a.status != http.StatusNoContent {
		t.Fatalf("sign out: %d", a.status)
	}
	if _, err := io.Copy(io.Discard, resp.Body); err != nil {
		t.Fatalf("the stream was still open when the wait ran out: %v", err)
	}
}

// The MCP server answers an ended session as every route does: not at all.
func TestMCPRefusesAnEndedImpersonation(t *testing.T) {
	t.Parallel()
	s := newEndedStack(t)
	s.person("admin-a", "owner")
	cookie := s.signIn("admin-a")
	tok := s.impersonate(cookie, s.person("target-a", "viewer"), "act_as")
	ask := func() int {
		t.Helper()
		req, _ := http.NewRequestWithContext(s.ctx, http.MethodPost, s.base+"/mcp", strings.NewReader(
			`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Authorization", "Bearer "+tok)
		req.AddCookie(&http.Cookie{Name: "og-session", Value: cookie})
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("mcp: %v", err)
		}
		defer resp.Body.Close()
		return resp.StatusCode
	}
	if code := ask(); code != http.StatusOK {
		t.Fatalf("a live session on MCP = %d, want 200", code)
	}
	s.exec(`update impersonation_session set revoked_at = now()`)
	if code := ask(); code != http.StatusUnauthorized {
		t.Fatalf("an ended session on MCP = %d, want 401", code)
	}
}

// A personal token can start a session, so revoking one ends its person's. An
// agent token cannot, so an agent's token ending leaves them alone.
func TestTokensAndImpersonation(t *testing.T) {
	t.Parallel()
	s := newEndedStack(t)
	id := s.person("admin-a", "admin")
	cookie := s.signIn("admin-a")
	tok := s.impersonate(cookie, s.person("target-a", "viewer"), "view_as")
	mint := func(body map[string]any) {
		t.Helper()
		if a := s.raw("", cookie, http.MethodPost, "/auth/me/tokens", body); a.status != http.StatusCreated {
			t.Fatalf("mint: %d (%s)", a.status, a.body)
		}
	}
	revokeTokens := func() {
		t.Helper()
		s.c.do(s.root, http.MethodPost, "/users/"+id+"/sessions:revokeAll", map[string]string{"purpose": "token"}, http.StatusOK)
	}
	mint(map[string]any{"description": "an agent's", "agent": "helper", "ttl_days": 1})
	revokeTokens()
	s.live("an agent's token revoked", tok)
	mint(map[string]any{"description": "their own"})
	revokeTokens()
	s.ended("a personal token revoked", tok)
}

// failingGateway cannot end anything.
type failingGateway struct{ *storage.PG }

func (failingGateway) EndImpersonation(context.Context, string) error { return errors.New("down") }
func (failingGateway) EndImpersonationByToken(context.Context, []byte) error {
	return errors.New("down")
}
func (failingGateway) RevokeBearer(context.Context, []byte) error { return errors.New("down") }

// A stop or a sign-out the server could not carry out says so, and keeps the
// sign-in, so the person can try again.
func TestAFailedStopOrSignOutSaysSo(t *testing.T) {
	t.Parallel()
	s := newEndedStack(t)
	s.person("admin-a", "owner")
	cookie := s.signIn("admin-a")
	tok := s.impersonate(cookie, s.person("target-a", "viewer"), "view_as")
	srv := httptest.NewServer(api.NewHandler(failingGateway{s.gw}))
	defer srv.Close()
	down := *s
	down.base = srv.URL
	for _, r := range []struct{ name, bearer, cookie, path string }{
		{"stop", tok, cookie, "/auth/me:stopImpersonation"},
		{"sign out with the token", tok, "", "/auth/logout"},
		{"sign out with the cookie", "", cookie, "/auth/logout"},
	} {
		a := down.raw(r.bearer, r.cookie, http.MethodPost, r.path, nil)
		if a.status != http.StatusInternalServerError || a.cleared {
			t.Errorf("%s = %d (cookie cleared: %v), want a 500 that keeps the cookie", r.name, a.status, a.cleared)
		}
	}
	s.live("after the failures", tok)
}
