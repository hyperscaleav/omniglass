package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/jackc/pgx/v5"
)

// adminPlaces is a fleet of two places under one site, for the rule that the
// admin right on a secret counts where the role that gives it applies (#4501).
// Place a is wing-a and rack-a, place b is wing-b and rack-b, and the place
// above both is site and frame. Each person holds a role on a place by a grant
// on its location and one on its component.
type adminPlaces struct {
	t     *testing.T
	ctx   context.Context
	c     *apiClient
	dsn   string
	owner string
	ids   map[string]string
}

const adminPlacesEnvVar = "OMNIGLASS_SECRET__SEALED_ENV"

func newAdminPlaces(t *testing.T) *adminPlaces {
	t.Helper()
	ctx := context.Background()
	dsn := labSeededDSN(t)
	gw, err := storage.NewPG(ctx, dsn, storage.WithSecretProvider(secret.NewStaticProvider(bytes.Repeat([]byte{0x7}, 32))))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	decl, err := secret.ParseEnv([]string{adminPlacesEnvVar + `={"type":"oauth2-client","fields":{"client_id":"id","client_secret":"x"}}`})
	if err != nil {
		t.Fatal(err)
	}
	if err := gw.InstallEnvSecrets(ctx, decl); err != nil {
		t.Fatal(err)
	}
	all := scope.Set{All: true}
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "edge-api"}, all, all); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	// wide holds every right a write that hands over a secret asks for, and not
	// the admin right on secrets.
	if _, err := conn.Exec(ctx, `insert into role (name, permissions, inherits) values ('wide',
		'{"location:*","system:*","component:*","endpoint:*","outpost:*","notification_target:*","settings:*","platform:*","driver:*","secret:*"}', '{viewer}')`); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(api.NewHandler(gw, api.WithOutpostRunner(&recordingRunner{})))
	t.Cleanup(srv.Close)
	f := &adminPlaces{t: t, ctx: ctx, dsn: dsn, c: &apiClient{t: t, ctx: ctx, base: srv.URL}, owner: bootstrapOwnerTok(t, ctx, gw), ids: map[string]string{}}
	f.make("/locations", map[string]any{"name": "site", "location_type": "campus"})
	f.make("/locations", map[string]any{"name": "wing-a", "location_type": "building", "parent": "site"})
	f.make("/locations", map[string]any{"name": "wing-b", "location_type": "building", "parent": "site"})
	f.make("/components", map[string]any{"name": "frame", "product": "generic-device", "location": "site"})
	f.make("/components", map[string]any{"name": "rack-a", "product": "generic-device", "parent": "frame", "location": "wing-a"})
	f.make("/components", map[string]any{"name": "rack-b", "product": "generic-device", "parent": "frame", "location": "wing-b"})
	return f
}

// make creates a row as the owner and keeps its id by name.
func (f *adminPlaces) make(path string, body map[string]any) string {
	f.t.Helper()
	var row struct{ ID, Name string }
	if err := json.Unmarshal(f.c.do(f.owner, http.MethodPost, path, body, http.StatusCreated), &row); err != nil {
		f.t.Fatal(err)
	}
	f.ids[row.Name] = row.ID
	return row.ID
}

// grants is each role[@place], where a place is a, b or above, and a role with
// no place holds everywhere.
func (f *adminPlaces) grants(roles ...string) []grant {
	places := map[string][2]string{"a": {"wing-a", "rack-a"}, "b": {"wing-b", "rack-b"}, "above": {"site", "frame"}}
	var grants []grant
	for _, r := range roles {
		role, place, at := strings.Cut(r, "@")
		if !at {
			grants = append(grants, grant{role: role, scopeKind: "all"})
			continue
		}
		grants = append(grants, grant{role: role, scopeKind: "location", scopeID: f.ids[places[place][0]]},
			grant{role: role, scopeKind: "component", scopeID: f.ids[places[place][1]]})
	}
	return grants
}

// person is a caller holding those roles.
func (f *adminPlaces) person(name string, roles ...string) string {
	f.t.Helper()
	return userWithGrants(f.t, f.ctx, f.dsn, name, f.grants(roles...))
}

// login is the create body of a basic-auth secret, admin-only when sealed.
func login(name, kind, owner string, sealed bool) map[string]any {
	b := map[string]any{"name": name, "secret_type": "basic-auth", "owner_kind": kind, "admin_sensitive": sealed,
		"fields": map[string]string{"username": "u", "password": "p"}}
	if owner != "" {
		b["owner"] = owner
	}
	return b
}

// lists reports whether the person's secret list, and the list of the secrets
// that apply to rack-b, carry a secret of this name.
func (f *adminPlaces) lists(tok, name string) (listed, applies bool) {
	f.t.Helper()
	listed = slices.ContainsFunc(listSecrets(f.t, f.c, tok), func(s secretListItem) bool { return s.Name == name })
	code, raw := f.c.send(tok, http.MethodGet, "/components/rack-b/effective-secrets", nil)
	if code != http.StatusOK {
		return listed, false
	}
	return listed, bytes.Contains(raw, []byte(`"name":"`+name+`"`))
}

// An admin-only secret is open to a person whose admin role covers its owner,
// and hidden from anyone else, for every action on it (#4501).
func TestTheAdminRightOnASecretCountsWhereItsRoleApplies(t *testing.T) {
	t.Parallel()
	f := newAdminPlaces(t)
	people := []struct {
		name  string
		roles []string
		// place and platform say whether the person opens an admin-only secret of
		// place b, and one of the platform.
		place, platform bool
	}{
		{"operator-b", []string{"operator@b"}, false, false},
		{"admin-a", []string{"admin@a"}, false, false},
		{"operator-b-admin-a", []string{"operator@b", "admin@a"}, false, false},
		{"operator-all-admin-a", []string{"operator", "admin@a"}, false, false},
		{"operator-all-admin-b", []string{"operator", "admin@b"}, true, false},
		{"admin-b", []string{"admin@b"}, true, false},
		{"admin-above", []string{"admin@above"}, true, false},
		{"admin-all", []string{"admin"}, true, true},
		{"operator-b-admin-all", []string{"operator@b", "admin"}, true, true},
	}
	owners := []struct{ kind, owner string }{{"location", "wing-b"}, {"component", "rack-b"}, {"platform", ""}}
	for _, p := range people {
		tok := f.person(p.name, p.roles...)
		for _, o := range owners {
			t.Run(p.name+"/"+o.kind, func(t *testing.T) {
				c := &apiClient{t: t, ctx: f.ctx, base: f.c.base}
				opens := p.place
				if o.kind == "platform" {
					opens = p.platform
				}
				name := "sealed-" + p.name + "-" + o.kind
				id := f.make("/secrets", login(name, o.kind, o.owner, true))

				if listed, applies := f.lists(tok, name); listed != opens || applies != opens {
					t.Errorf("listed %v, applies %v, want both %v", listed, applies, opens)
				}
				// By id, by name and by owner and name, the answer is one.
				at := o.owner
				if at == "" {
					at = "$platform"
				}
				for _, ref := range []string{id, name, url.PathEscape(at + "/" + name)} {
					for _, call := range []struct {
						method, suffix string
						body           any
					}{
						{http.MethodPost, ":reveal", nil},
						{http.MethodPost, ":copy", nil},
						{http.MethodPatch, "", map[string]any{"label": "Edited"}},
					} {
						want := http.StatusNotFound
						if opens {
							want = http.StatusOK
						}
						if code, raw := c.send(tok, call.method, "/secrets/"+ref+call.suffix, call.body); code != want {
							t.Errorf("%s %s%s = %d %s, want %d", call.method, ref, call.suffix, code, raw, want)
						}
					}
				}

				// Used on an endpoint of rack-b, a hidden one reads as one that
				// does not exist.
				attach := func(ref string) (int, string) {
					code, raw := c.send(tok, http.MethodPost, "/endpoints", map[string]any{"component": "rack-b", "driver": "boreal-edge-web",
						"inputs": map[string]string{"host": "10.20.4.31", "login": ref}})
					return code, string(raw)
				}
				missing, missingText := attach("no-such-login")
				for _, ref := range []string{name, id} {
					code, text := attach(ref)
					if !opens && (code != missing || text != missingText) {
						t.Errorf("attach with a hidden secret = %d %s, want the answer for a missing one: %d %s", code, text, missing, missingText)
					}
					if opens {
						var made struct{ ID string }
						if json.Unmarshal([]byte(text), &made); code != http.StatusCreated {
							t.Errorf("attach = %d %s, want 201", code, text)
						} else {
							c.do(f.owner, http.MethodDelete, "/endpoints/"+made.ID, nil, http.StatusNoContent)
						}
					}
				}

				// Only an admin role carries the delete at all.
				want := http.StatusNotFound
				switch {
				case opens:
					want = http.StatusNoContent
				case !slices.ContainsFunc(p.roles, func(r string) bool { return strings.HasPrefix(r, "admin") }):
					want = http.StatusForbidden
				}
				if code, raw := c.send(tok, http.MethodDelete, "/secrets/"+id, nil); code != want {
					t.Errorf("delete = %d %s, want %d", code, raw, want)
				}

				code, raw := c.send(tok, http.MethodPost, "/secrets", login("made-"+name, o.kind, o.owner, true))
				if (code == http.StatusCreated) != opens || (!opens && code != http.StatusForbidden && code != http.StatusUnprocessableEntity) {
					t.Errorf("create = %d %s, want created %v", code, raw, opens)
				}
			})
		}
	}
}

// One name on two secrets is only a clash for a person who can open both: the
// admin-only one never shows in the answer to anyone else.
func TestANameClashDoesNotShowAHiddenSecret(t *testing.T) {
	t.Parallel()
	f := newAdminPlaces(t)
	f.make("/secrets", login("twin", "location", "wing-b", false))
	f.make("/secrets", login("twin", "component", "rack-b", true))
	both := f.person("both", "operator@b", "admin@a")
	f.c.do(both, http.MethodPost, "/secrets/twin:reveal", nil, http.StatusOK)
	f.c.do(both, http.MethodPost, "/secrets/rack-b%2Ftwin:reveal", nil, http.StatusNotFound)
	if code, raw := f.c.send(f.person("admin-b", "admin@b"), http.MethodPost, "/secrets/twin:reveal", nil); code == http.StatusOK || !strings.Contains(string(raw), "rack-b") {
		t.Errorf("a name on two secrets the person opens = %d %s, want a refusal naming both", code, raw)
	}
}

// A secret the server's environment declares is the platform's, so an
// admin-only one opens to an admin of the whole platform alone.
func TestAnAdminOnlyEnvSecretTakesAdminOverThePlatform(t *testing.T) {
	t.Parallel()
	f := newAdminPlaces(t)
	for _, p := range []struct {
		name  string
		roles []string
		opens bool
	}{
		{"admin-b", []string{"admin@b"}, false},
		{"wide-admin-b", []string{"wide", "admin@b"}, false},
		{"admin-all", []string{"admin"}, true},
	} {
		tok := f.person(p.name, p.roles...)
		if listed, applies := f.lists(tok, "sealed-env"); listed != p.opens || applies != p.opens {
			t.Errorf("%s: listed %v, applies %v, want both %v", p.name, listed, applies, p.opens)
		}
		want := http.StatusNotFound
		if p.opens {
			want = http.StatusConflict
		}
		for _, ref := range []string{"sealed-env", "env%3Asealed-env", "$platform%2Fsealed-env"} {
			for _, call := range [][2]string{{http.MethodPost, ":reveal"}, {http.MethodPost, ":copy"}, {http.MethodDelete, ""}} {
				code, raw := f.c.send(tok, call[0], "/secrets/"+ref+call[1], nil)
				if code != want || strings.Contains(string(raw), adminPlacesEnvVar) != p.opens {
					t.Errorf("%s: %s %s%s = %d %s, want %d", p.name, call[0], ref, call[1], code, raw, want)
				}
			}
		}
	}
}

// Every write that hands a secret to a target asks the same question: the
// person's admin role covers the secret's owner.
func TestHandingOverAnAdminOnlySecretTakesAdminWhereItIs(t *testing.T) {
	t.Parallel()
	f := newAdminPlaces(t)
	f.make("/secrets", login("wing-login", "location", "wing-b", true))
	f.make("/secrets", login("main-login", "platform", "", true))
	key := func(name string) {
		f.make("/secrets", map[string]any{"name": name, "secret_type": "hmac-key", "owner_kind": "platform", "admin_sensitive": true, "fields": map[string]string{"key": "k"}})
	}
	key("hook-key")
	ep := f.make("/endpoints", map[string]any{"component": "rack-b", "driver": "boreal-edge-web", "inputs": map[string]string{"host": "10.20.4.41", "login": "wing-login"}})

	calls := []struct {
		name, method, path string
		body               map[string]any
		// platform is a secret of the platform's, not of wing-b's.
		platform bool
		// text is in the refusal.
		text string
	}{
		{"edit an endpoint", http.MethodPatch, "/endpoints/" + ep, map[string]any{"inputs": map[string]string{"login": "main-login"}}, true, "login"},
		{"preview a driver", http.MethodPost, "/drivers:preview", map[string]any{"outpost": "edge-api", "driver": "boreal-edge-web", "inputs": map[string]string{"host": "10.20.4.31", "login": "wing-login"}}, false, "login"},
		{"send it to another outpost", http.MethodPut, "/locations/wing-b/outpost-binding", map[string]any{"outpost": "edge-api"}, false, "secret:bind"},
		{"sign a notification", http.MethodPost, "/notification-targets", map[string]any{"name": "ops-%s", "kind": "webhook", "url": "https://hooks.example.com/x", "secret": "hook-key"}, true, ""},
		{"sign in to the mail relay", http.MethodPatch, "/settings/notification", map[string]any{"mail_relay": "smtp.example.com:587", "mail_from": "og@example.com", "mail_secret": "main-login"}, true, ""},
	}
	for _, p := range []struct {
		name            string
		roles           []string
		place, platform bool
	}{
		{"wide-admin-a", []string{"wide", "admin@a"}, false, false},
		{"wide-admin-b", []string{"wide", "admin@b"}, true, false},
		{"wide-admin-all", []string{"wide", "admin"}, true, true},
	} {
		tok := f.person(p.name, p.roles...)
		for _, call := range calls {
			opens := p.place
			if call.platform {
				opens = p.platform
			}
			body := map[string]any{}
			for k, v := range call.body {
				if s, ok := v.(string); ok && strings.Contains(s, "%s") {
					v = fmt.Sprintf(s, p.name)
				}
				body[k] = v
			}
			code, raw := f.c.send(tok, call.method, call.path, body)
			if ok := code < 300; ok != opens || code >= 500 || (!opens && !strings.Contains(string(raw), call.text)) {
				t.Errorf("%s: %s = %d %s, want allowed %v", p.name, call.name, code, raw, opens)
			}
		}
		// Leave the wing as it was for the next person.
		f.c.send(f.owner, http.MethodDelete, "/locations/wing-b/outpost-binding", nil)
	}
}

// An agent keeps its own limits inside its person's (#1179): it opens an
// admin-only secret only where its person does, and only with the admin role.
func TestAnAgentOpensAnAdminOnlySecretWhereItsPersonDoes(t *testing.T) {
	t.Parallel()
	f := newAdminPlaces(t)
	f.make("/secrets", login("wing-login", "location", "wing-b", true))
	for _, p := range []struct {
		name       string
		roles      []string
		agentRoles []string
		opens      bool
	}{
		{"admin-b", []string{"admin@b"}, nil, true},
		{"admin-b-operator-agent", []string{"admin@b"}, []string{"operator"}, false},
		{"operator-b-admin-a", []string{"operator@b", "admin@a"}, nil, false},
	} {
		// Only a person with a sign-in of their own mints an agent.
		var who struct{ ID string }
		if err := json.Unmarshal(f.c.do(f.owner, http.MethodPost, "/users", map[string]string{"username": p.name, "password": "orange-boat-42x"}, http.StatusCreated), &who); err != nil {
			t.Fatal(err)
		}
		for _, g := range f.grants(p.roles...) {
			f.c.do(f.owner, http.MethodPost, "/users/"+who.ID+"/grants", map[string]any{"role": g.role, "scope_kind": g.scopeKind, "scope_id": g.scopeID}, http.StatusCreated)
		}
		body := map[string]any{"description": "bot", "agent": "bot", "ttl_days": 1}
		if p.agentRoles != nil {
			body["roles"] = p.agentRoles
		}
		agent := mintAgent(t, f.c, loginBearer(t, f.c, p.name, "orange-boat-42x"), body).Token
		if listed, applies := f.lists(agent, "wing-login"); listed != p.opens || applies != p.opens {
			t.Errorf("%s: listed %v, applies %v, want both %v", p.name, listed, applies, p.opens)
		}
		f.c.do(agent, http.MethodPost, "/secrets/wing-login:reveal", nil, http.StatusForbidden)
		code, raw := f.c.send(agent, http.MethodPost, "/endpoints", map[string]any{"component": "rack-b", "driver": "boreal-edge-web",
			"inputs": map[string]string{"host": "10.20.4.31", "login": "wing-login"}})
		if (code == http.StatusCreated) != p.opens {
			t.Errorf("%s: attach = %d %s, want allowed %v", p.name, code, raw, p.opens)
		}
		if code == http.StatusCreated {
			var made struct{ ID string }
			if err := json.Unmarshal(raw, &made); err != nil {
				t.Fatal(err)
			}
			f.c.do(f.owner, http.MethodDelete, "/endpoints/"+made.ID, nil, http.StatusNoContent)
		}
	}
}

// An admin role that leaves out the place itself still sees the place's own
// admin-only secret and is told it may not change it, as with any other secret
// there.
func TestAdminUnderAPlaceIsToldItMayNotChangeThePlacesOwnSecret(t *testing.T) {
	t.Parallel()
	f := newAdminPlaces(t)
	id := f.make("/secrets", login("wing-login", "location", "wing-b", true))
	under := grant{role: "admin", scopeKind: "location", scopeID: f.ids["wing-b"], scopeOp: "subtree_excl_root"}
	for name, grants := range map[string][]grant{
		"under":          {under},
		"under-operator": {under, {role: "operator", scopeKind: "location", scopeID: f.ids["wing-b"]}},
	} {
		tok := userWithGrants(t, f.ctx, f.dsn, name, grants)
		for _, ref := range []string{id, "wing-login"} {
			f.c.do(tok, http.MethodPatch, "/secrets/"+ref, map[string]any{"label": "x"}, http.StatusForbidden)
			f.c.do(tok, http.MethodPost, "/secrets/"+ref+":reveal", nil, http.StatusForbidden)
		}
	}
}

// A role on a location reaches the components there, and a role on a system
// reaches the components in it, so the admin right on their secrets comes with
// it, and only from a role that gives the right.
func TestTheAdminRightOnAComponentsSecretFollowsALocationOrSystemRole(t *testing.T) {
	t.Parallel()
	f := newAdminPlaces(t)
	for _, w := range []string{"a", "b"} {
		f.make("/systems", map[string]any{"name": "room-" + w, "location": "wing-" + w})
		f.c.do(f.owner, http.MethodPut, "/systems/"+f.ids["room-"+w]+"/members/"+f.ids["rack-"+w], nil, http.StatusNoContent)
	}
	id := f.make("/secrets", login("rack-login", "component", "rack-b", true))
	on := func(role, kind, name string) grant { return grant{role: role, scopeKind: kind, scopeID: f.ids[name]} }
	for _, p := range []struct {
		name   string
		grants []grant
		opens  bool
	}{
		{"location-operator-b", []grant{on("operator", "location", "wing-b")}, false},
		{"location-operator-b-admin-a", []grant{on("operator", "location", "wing-b"), on("admin", "location", "wing-a")}, false},
		{"location-admin-b", []grant{on("admin", "location", "wing-b")}, true},
		{"location-admin-above", []grant{on("admin", "location", "site")}, true},
		{"location-operator-b-system-admin-a", []grant{on("operator", "location", "wing-b"), on("admin", "system", "room-a")}, false},
		{"system-operator-b-location-admin-a", []grant{on("operator", "system", "room-b"), on("admin", "location", "wing-a")}, false},
		{"location-operator-b-system-admin-b", []grant{on("operator", "location", "wing-b"), on("admin", "system", "room-b")}, true},
	} {
		t.Run(p.name, func(t *testing.T) {
			tok := userWithGrants(t, f.ctx, f.dsn, p.name, p.grants)
			if listed, applies := f.lists(tok, "rack-login"); listed != p.opens || applies != p.opens {
				t.Errorf("listed %v, applies %v, want both %v", listed, applies, p.opens)
			}
			want := http.StatusNotFound
			if p.opens {
				want = http.StatusOK
			}
			for _, ref := range []string{id, "rack-login", "rack-b%2Frack-login"} {
				for _, verb := range []string{":reveal", ":copy"} {
					if code, raw := f.c.send(tok, http.MethodPost, "/secrets/"+ref+verb, nil); code != want {
						t.Errorf("%s%s = %d %s, want %d", ref, verb, code, raw, want)
					}
				}
			}
		})
	}
}
