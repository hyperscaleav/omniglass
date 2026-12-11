package api_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// A write that changes which collector an endpoint resolves to sends the
// endpoint's attached secrets to the new collector, so it takes secret:bind on
// each of them, as an endpoint edit does (#3514). A write that moves nothing
// carrying a secret needs nothing more. The refused write changes nothing.
func TestMovingACollectorTakesSecretBindOverTheSecretsItHands(t *testing.T) {
	t.Parallel()
	s := newOutpostRunStack(t)
	conn, err := pgx.Connect(s.ctx, s.dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(s.ctx, `insert into role (name, permissions, inherits) values
		('placer', '{"location:update,move","component:update,move","secret:read"}', '{viewer}'),
		('placer-bind', '{"location:update,move","component:update,move","secret:read,bind"}', '{viewer}'),
		('plat-less', '{"platform:update","secret:read"}', '{viewer}'),
		('plat-bind', '{"platform:update","secret:read,bind"}', '{viewer}')`); err != nil {
		t.Fatal(err)
	}
	conn.Close(s.ctx)
	placer := userWithGrants(t, s.ctx, s.dsn, "placer", []grant{{role: "placer", scopeKind: "all"}})
	binder := userWithGrants(t, s.ctx, s.dsn, "placer-bind", []grant{{role: "placer-bind", scopeKind: "all"}})
	platLess := userWithGrants(t, s.ctx, s.dsn, "plat-less", []grant{{role: "plat-less", scopeKind: "all"}})
	platBind := userWithGrants(t, s.ctx, s.dsn, "plat-bind", []grant{{role: "plat-bind", scopeKind: "all"}})

	own := func(method, path string, body any, want int) []byte {
		return s.c.do(s.owner, method, path, body, want)
	}
	for _, l := range []map[string]any{
		{"name": "site-a", "location_type": "campus"},
		{"name": "site-b", "location_type": "campus"},
		{"name": "hq2", "location_type": "campus"},
		{"name": "hq3", "location_type": "campus"},
		{"name": "wing-s", "location_type": "building", "parent": "hq2"},
		{"name": "wing-p", "location_type": "building", "parent": "hq2"},
	} {
		own(http.MethodPost, "/locations", l, http.StatusCreated)
	}
	for comp, loc := range map[string]string{"sec-dev": "site-a", "plain-dev": "site-b", "sec-wing": "wing-s", "plain-wing": "wing-p"} {
		own(http.MethodPost, "/components", map[string]any{"name": comp, "product": "generic-device", "location": loc}, http.StatusCreated)
	}
	attach := func(comp, host string) string {
		var ep struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(own(http.MethodPost, "/endpoints", map[string]any{"component": comp, "driver": "boreal-edge-web",
			"inputs": map[string]string{"host": host, "login": "display-login"}}, http.StatusCreated), &ep); err != nil {
			t.Fatal(err)
		}
		return ep.ID
	}
	secEP := attach("sec-dev", "10.20.4.41")
	wingEP := attach("sec-wing", "10.20.4.42")
	var plainEP struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(own(http.MethodPost, "/endpoints", map[string]any{"transport": "tcp", "component": "plain-dev", "params": map[string]any{"target": "203.0.113.9:22"}}, http.StatusCreated), &plainEP); err != nil {
		t.Fatal(err)
	}

	collector := func(id string) string {
		t.Helper()
		var ep struct {
			Placement struct {
				Outpost string `json:"outpost"`
				Source  string `json:"source"`
			} `json:"placement"`
		}
		if err := json.Unmarshal(own(http.MethodGet, "/endpoints/"+id, nil, http.StatusOK), &ep); err != nil {
			t.Fatal(err)
		}
		if ep.Placement.Outpost == "" {
			return "server"
		}
		return ep.Placement.Outpost
	}
	refused := func(tok, method, path string, body any) {
		t.Helper()
		code, raw := s.c.send(tok, method, path, body)
		if code != http.StatusForbidden || !strings.Contains(string(raw), "secret:bind") || !strings.Contains(string(raw), "display-login") {
			t.Fatalf("%s %s = %d %s, want 403 naming display-login and secret:bind", method, path, code, raw)
		}
	}
	bind := map[string]any{"outpost": "edge-api"}

	// Binding a location whose endpoint carries a secret.
	refused(placer, http.MethodPut, "/locations/site-a/outpost-binding", bind)
	if got := collector(secEP); got != "server" {
		t.Fatalf("the refused binding moved the endpoint to %s", got)
	}
	s.c.do(placer, http.MethodPut, "/locations/site-b/outpost-binding", bind, http.StatusOK) // nothing there carries a secret
	s.c.do(binder, http.MethodPut, "/locations/site-a/outpost-binding", bind, http.StatusOK)
	if got := collector(secEP); got != "edge-api" {
		t.Fatalf("collector after the allowed binding = %s", got)
	}
	// Removing it moves the secret back off the outpost.
	refused(placer, http.MethodDelete, "/locations/site-a/outpost-binding", nil)
	if got := collector(secEP); got != "edge-api" {
		t.Fatalf("the refused removal moved the endpoint to %s", got)
	}
	s.c.do(binder, http.MethodDelete, "/locations/site-a/outpost-binding", nil, http.StatusNoContent)

	// The platform binding moves every unbound endpoint at once, so it takes
	// secret:bind over every secret those endpoints carry.
	refused(platLess, http.MethodPut, "/platform/outpost-binding", bind)
	if got := collector(secEP); got != "server" {
		t.Fatalf("the refused platform binding moved the endpoint to %s", got)
	}
	s.c.do(platBind, http.MethodPut, "/platform/outpost-binding", bind, http.StatusOK)
	if got := collector(secEP); got != "edge-api" {
		t.Fatalf("collector after the allowed platform binding = %s", got)
	}
	refused(platLess, http.MethodDelete, "/platform/outpost-binding", nil)
	s.c.do(platBind, http.MethodDelete, "/platform/outpost-binding", nil, http.StatusNoContent)

	// A component binding.
	refused(placer, http.MethodPut, "/components/sec-dev/outpost-binding", bind)
	s.c.do(binder, http.MethodPut, "/components/sec-dev/outpost-binding", bind, http.StatusOK)
	refused(placer, http.MethodDelete, "/components/sec-dev/outpost-binding", nil)
	s.c.do(binder, http.MethodDelete, "/components/sec-dev/outpost-binding", nil, http.StatusNoContent)

	// A component move into a bound location (site-b is bound to edge-api).
	refused(placer, http.MethodPost, "/components/sec-dev:move", map[string]any{"location": "site-b"})
	if got := collector(secEP); got != "server" {
		t.Fatalf("the refused move changed the collector to %s", got)
	}
	s.c.do(binder, http.MethodPost, "/components/sec-dev:move", map[string]any{"location": "site-b"}, http.StatusOK)
	if got := collector(secEP); got != "edge-api" {
		t.Fatalf("collector after the allowed move = %s", got)
	}
	// Moving out again hands it back to the server: the same gate.
	refused(placer, http.MethodPost, "/components/sec-dev:move", map[string]any{"location": "site-a"})
	// A move of a component with no secret to hand needs no secret:bind.
	s.c.do(placer, http.MethodPost, "/components/plain-dev:move", map[string]any{"location": "site-a"}, http.StatusOK)
	if got := collector(plainEP.ID); got != "server" {
		t.Fatalf("plain-dev collector after leaving site-b = %s", got)
	}

	// A location reparent: hq3 is bound to edge-api, hq2 is not.
	s.c.do(binder, http.MethodPut, "/locations/hq3/outpost-binding", bind, http.StatusOK)
	refused(placer, http.MethodPost, "/locations/wing-s:move", map[string]any{"parent": "hq3"})
	if got := collector(wingEP); got != "server" {
		t.Fatalf("the refused reparent changed the collector to %s", got)
	}
	s.c.do(placer, http.MethodPost, "/locations/wing-p:move", map[string]any{"parent": "hq3"}, http.StatusOK) // no secret there
	s.c.do(binder, http.MethodPost, "/locations/wing-s:move", map[string]any{"parent": "hq3"}, http.StatusOK)
	if got := collector(wingEP); got != "edge-api" {
		t.Fatalf("collector after the allowed reparent = %s", got)
	}
}

// Deleting an outpost drops its bindings, so the endpoints that inherited it
// fall back to what resolves above, and their secrets go to that collector
// (#3514). The delete takes secret:bind over them, as the binding write did.
func TestDeletingAnOutpostTakesSecretBindOverTheSecretsItHandsBack(t *testing.T) {
	t.Parallel()
	s := newOutpostRunStack(t)
	conn, err := pgx.Connect(s.ctx, s.dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(s.ctx, `insert into role (name, permissions, inherits) values
		('decommission', '{"outpost:*","secret:read"}', '{viewer}'),
		('decommission-bind', '{"outpost:*","secret:read,bind"}', '{viewer}')`); err != nil {
		t.Fatal(err)
	}
	conn.Close(s.ctx)
	less := userWithGrants(t, s.ctx, s.dsn, "decommission", []grant{{role: "decommission", scopeKind: "all"}})
	binder := userWithGrants(t, s.ctx, s.dsn, "decommission-bind", []grant{{role: "decommission-bind", scopeKind: "all"}})

	s.c.do(s.owner, http.MethodPost, "/outposts", map[string]any{"name": "edge-gone"}, http.StatusCreated)
	s.c.do(s.owner, http.MethodPost, "/locations", map[string]any{"name": "site-del", "location_type": "campus"}, http.StatusCreated)
	s.c.do(s.owner, http.MethodPost, "/components", map[string]any{"name": "del-dev", "product": "generic-device", "location": "site-del"}, http.StatusCreated)
	s.c.do(s.owner, http.MethodPost, "/components", map[string]any{"name": "del-plain", "product": "generic-device"}, http.StatusCreated)
	s.c.do(s.owner, http.MethodPost, "/endpoints", map[string]any{"component": "del-dev", "driver": "boreal-edge-web",
		"inputs": map[string]string{"host": "10.20.4.51", "login": "display-login"}}, http.StatusCreated)
	s.c.do(s.owner, http.MethodPut, "/locations/site-del/outpost-binding", map[string]any{"outpost": "edge-gone"}, http.StatusOK)

	code, raw := s.c.send(less, http.MethodDelete, "/outposts/edge-gone", nil)
	if code != http.StatusForbidden || !strings.Contains(string(raw), "secret:bind") || !strings.Contains(string(raw), "display-login") {
		t.Fatalf("a delete without secret:bind = %d %s, want 403 naming display-login and secret:bind", code, raw)
	}
	s.c.do(s.owner, http.MethodGet, "/outposts/edge-gone", nil, http.StatusOK) // still there
	s.c.do(binder, http.MethodDelete, "/outposts/edge-gone", nil, http.StatusNoContent)
	s.c.do(s.owner, http.MethodGet, "/outposts/edge-gone", nil, http.StatusNotFound)
}

// A pin comes off with {"outpost": ""} (or pinned_to_server false for the
// server pin), and the endpoint follows its bindings again (#3514). That moves
// the collector, so it takes secret:bind over the endpoint's secrets, whether
// the endpoint was pinned to an outpost or to the server.
func TestClearingAPinTakesSecretBindWhenItMovesTheCollector(t *testing.T) {
	t.Parallel()
	s := newOutpostRunStack(t)
	conn, err := pgx.Connect(s.ctx, s.dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(s.ctx, `insert into role (name, permissions, inherits) values
		('pin-less', '{"endpoint:update","secret:read"}', '{viewer}'),
		('pin-bind', '{"endpoint:update","secret:read,bind"}', '{viewer}')`); err != nil {
		t.Fatal(err)
	}
	conn.Close(s.ctx)
	less := userWithGrants(t, s.ctx, s.dsn, "pin-less", []grant{{role: "pin-less", scopeKind: "all"}})
	binder := userWithGrants(t, s.ctx, s.dsn, "pin-bind", []grant{{role: "pin-bind", scopeKind: "all"}})

	s.c.do(s.owner, http.MethodPost, "/outposts", map[string]any{"name": "edge-other"}, http.StatusCreated)
	s.c.do(s.owner, http.MethodPost, "/locations", map[string]any{"name": "site-pin", "location_type": "campus"}, http.StatusCreated)
	s.c.do(s.owner, http.MethodPut, "/locations/site-pin/outpost-binding", map[string]any{"outpost": "edge-other"}, http.StatusOK)
	var ids [2]string
	for i, comp := range []string{"pin-out", "pin-srv"} {
		s.c.do(s.owner, http.MethodPost, "/components", map[string]any{"name": comp, "product": "generic-device", "location": "site-pin"}, http.StatusCreated)
		body := map[string]any{"component": comp, "driver": "boreal-edge-web",
			"inputs": map[string]string{"host": "10.20.4.6" + string(rune('1'+i)), "login": "display-login"}}
		if i == 0 {
			body["outpost"] = "edge-api"
		} else {
			body["pinned_to_server"] = true
		}
		var ep struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(s.c.do(s.owner, http.MethodPost, "/endpoints", body, http.StatusCreated), &ep); err != nil {
			t.Fatal(err)
		}
		ids[i] = ep.ID
	}
	collector := func(id string) string {
		t.Helper()
		var ep struct {
			Placement struct {
				Outpost string `json:"outpost"`
				Source  string `json:"source"`
			} `json:"placement"`
		}
		if err := json.Unmarshal(s.c.do(s.owner, http.MethodGet, "/endpoints/"+id, nil, http.StatusOK), &ep); err != nil {
			t.Fatal(err)
		}
		return ep.Placement.Source + ":" + ep.Placement.Outpost
	}
	if got := collector(ids[0]); got != "pin:edge-api" {
		t.Fatalf("pinned endpoint = %s", got)
	}
	for _, c := range []struct {
		id   string
		body map[string]any
		want string
	}{
		{ids[0], map[string]any{"outpost": ""}, "location:edge-other"},
		{ids[1], map[string]any{"pinned_to_server": false}, "location:edge-other"},
	} {
		code, raw := s.c.send(less, http.MethodPatch, "/endpoints/"+c.id, c.body)
		if code != http.StatusForbidden || !strings.Contains(string(raw), "secret:bind") {
			t.Fatalf("clearing %v without secret:bind = %d %s, want 403 naming secret:bind", c.body, code, raw)
		}
		if got := collector(c.id); got == c.want {
			t.Fatalf("the refused clear moved the endpoint to %s", got)
		}
		s.c.do(binder, http.MethodPatch, "/endpoints/"+c.id, c.body, http.StatusOK)
		if got := collector(c.id); got != c.want {
			t.Fatalf("after clearing %v the endpoint is %s, want %s", c.body, got, c.want)
		}
	}
	// A clear that moves nothing needs no secret:bind.
	s.c.do(less, http.MethodPatch, "/endpoints/"+ids[0], map[string]any{"outpost": ""}, http.StatusOK)
}
