package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/hyperscaleav/omniglass/sim/simfleet"
	"github.com/hyperscaleav/omniglass/sim/simhub"
)

// simWriteSpy is the real Gateway, counting how often a simulated system's
// write starts, its dry run included.
type simWriteSpy struct {
	storage.Gateway
	started atomic.Int64
}

func (s *simWriteSpy) CreateSimSystem(ctx context.Context, actorID string, spec storage.SimSystemSpec, sc storage.PlanScopes) (*storage.SimSystem, error) {
	s.started.Add(1)
	return s.Gateway.CreateSimSystem(ctx, actorID, spec, sc)
}

type simRights struct {
	*instFixture
	spy  *simWriteSpy
	hub  *fakeHub
	base string
	wing string
	n    int
}

// newSimRights is a fleet with two locations, a system "wing" at hq, and an
// outpost at hq with a simulator connected.
func newSimRights(t *testing.T) *simRights {
	t.Helper()
	f := newInstFixture(t)
	storagetest.CreateShippedStandards(t, f.gw)
	all := scope.Set{All: true}
	hq := "hq"
	if _, err := f.gw.CreateOutpost(f.ctx, "", storage.OutpostSpec{Name: "sim-hq", LocationName: &hq}, all, all); err != nil {
		t.Fatal(err)
	}
	f.c.do(f.owner, http.MethodPost, "/systems", map[string]any{"name": "wing", "location": "hq"}, http.StatusCreated)
	hub := &fakeHub{Registry: simhub.New()}
	spy := &simWriteSpy{Gateway: f.gw}
	srv := httptest.NewServer(api.NewHandler(spy, api.WithSimHub(hub)))
	t.Cleanup(srv.Close)
	return &simRights{instFixture: f, spy: spy, hub: hub, base: srv.URL, wing: entityID(t, f.c, f.owner, "/systems", "wing")}
}

func (f *simRights) who(grants ...grant) string {
	f.n++
	return userWithGrants(f.t, f.ctx, f.dsn, fmt.Sprintf("sim-rights-%d", f.n), grants)
}

// add asks for a simulated meeting room at location (none when empty) and
// answers the status and the refusal's detail.
func (f *simRights) add(tok, location string) (int, string) {
	f.t.Helper()
	// The simulator pulls before each request: the route refuses one not seen
	// lately, however long the run has taken.
	f.hub.Pulled("sim-hq", collection.SimCapabilities{PortOffset: 10000}, nil)
	body := map[string]any{"standard": "meeting-room", "system_type": "meeting"}
	if location != "" {
		body["location"] = location
	}
	raw, err := json.Marshal(body)
	if err != nil {
		f.t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(f.ctx, http.MethodPost, f.base+"/api/v1/outposts/sim-hq/simulation/systems", strings.NewReader(string(raw)))
	if err != nil {
		f.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	out, err := io.ReadAll(res.Body)
	if err != nil {
		f.t.Fatal(err)
	}
	var problem struct {
		Detail string `json:"detail"`
	}
	if res.StatusCode != http.StatusCreated {
		if err := json.Unmarshal(out, &problem); err != nil {
			f.t.Fatalf("%d %s", res.StatusCode, out)
		}
	}
	return res.StatusCode, problem.Detail
}

var simRightsLandings = []string{"hq", "annex", ""}

// simRightsAnswers is what each shipped role, granted on each kind of place,
// got for a simulated system at hq, at annex and with no location, read off
// the route before it checked reach (#4138). The check must not move any of
// them.
var simRightsAnswers = map[string][3]int{
	"admin all":         {201, 201, 201},
	"admin location":    {403, 403, 403},
	"admin system":      {403, 403, 403},
	"deploy all":        {403, 403, 403},
	"deploy location":   {403, 403, 403},
	"deploy system":     {403, 403, 403},
	"guest all":         {403, 403, 403},
	"guest location":    {403, 403, 403},
	"guest system":      {403, 403, 403},
	"operator all":      {403, 403, 403},
	"operator location": {403, 403, 403},
	"operator system":   {403, 403, 403},
	"owner all":         {201, 201, 201},
	"owner location":    {403, 403, 403},
	"owner system":      {403, 403, 403},
	"viewer all":        {403, 403, 403},
	"viewer location":   {403, 403, 403},
	"viewer system":     {403, 403, 403},
}

// TestSimulatedSystemAnswersByShippedRole (#4138): who can add a simulated
// system, and who cannot, over every shipped role at every kind of place.
func TestSimulatedSystemAnswersByShippedRole(t *testing.T) {
	t.Parallel()
	f := newSimRights(t)
	places := []grant{{scopeKind: "all"}, {scopeKind: "location", scopeID: f.locationID("hq")}, {scopeKind: "system", scopeID: f.wing}}
	var roles []string
	for _, r := range seed.SeededRoles() {
		roles = append(roles, r.ID)
	}
	slices.Sort(roles)
	for _, role := range roles {
		for _, at := range places {
			at.role = role
			name := role + " " + at.scopeKind
			tok := f.who(at)
			var got [3]int
			for i, location := range simRightsLandings {
				status, detail := f.add(tok, location)
				got[i] = status
				t.Logf("%s, at %q: %d %s", name, location, status, detail)
			}
			if want := simRightsAnswers[name]; got != want {
				t.Errorf("%q: {%d, %d, %d},", name, got[0], got[1], got[2])
			}
		}
	}
}

// simRightsRoles are the parts the callers below are put together from.
var simRightsRoles = map[string][]string{
	"sm-base":     {"simulation:update", "outpost:read", "location:read"},
	"sm-nopost":   {"simulation:update", "location:read"},
	"sm-outpost":  {"outpost:read"},
	"sm-sys":      {"system:create,read,update"},
	"sm-syscr":    {"system:create,read"},
	"sm-sysup":    {"system:update"},
	"sm-sysread":  {"system:read"},
	"sm-comp":     {"component:create,read,update"},
	"sm-compcr":   {"component:create"},
	"sm-compup":   {"component:update"},
	"sm-endpoint": {"endpoint:create"},
}

// TestSimulatedSystemRefusalNamesThePermission (#4138): a caller who holds
// every permission a simulated system takes, one of them over a place that does
// not cover it, is refused before the write starts, by a 403 that names that
// permission. The same parts over the right place land.
func TestSimulatedSystemRefusalNamesThePermission(t *testing.T) {
	t.Parallel()
	f := newSimRights(t)
	for name, perms := range simRightsRoles {
		if _, err := f.conn.Exec(f.ctx, `insert into role (name, official, permissions, inherits) values ($1, false, $2, '{}')`, name, perms); err != nil {
			t.Fatalf("role %s: %v", name, err)
		}
	}
	at := func(role, location string) grant {
		return grant{role: role, scopeKind: "location", scopeID: f.locationID(location)}
	}
	base, sys, comp, ep := everywhere("sm-base"), everywhere("sm-sys"), everywhere("sm-comp"), everywhere("sm-endpoint")
	rows := func() int {
		return f.count(`select (select count(*) from system) + (select count(*) from component) + (select count(*) from endpoint)`)
	}
	for _, tc := range []struct {
		name     string
		as       []grant
		location string
		names    string
	}{
		{"system:update elsewhere", []grant{base, everywhere("sm-syscr"), at("sm-sysup", "annex"), comp, ep}, "hq", "system:update"},
		{"component:update elsewhere", []grant{base, sys, everywhere("sm-compcr"), at("sm-compup", "annex"), ep}, "hq", "component:update"},
		{"component:create elsewhere", []grant{base, sys, at("sm-compcr", "annex"), everywhere("sm-compup"), ep}, "hq", "component:create"},
		{"endpoint:create elsewhere", []grant{base, sys, comp, at("sm-endpoint", "annex")}, "hq", "endpoint:create"},
		{"system:create elsewhere", []grant{base, at("sm-syscr", "annex"), everywhere("sm-sysup"), everywhere("sm-sysread"), comp, ep}, "hq", "system:create"},
		{"component rights at a location, none named", []grant{base, sys, at("sm-comp", "hq"), ep}, "", "component:create"},
		{"outpost:read at a location", []grant{everywhere("sm-nopost"), at("sm-outpost", "hq"), sys, comp, ep}, "hq", "outpost:read"},
		{"admin at the location", []grant{at("admin", "hq")}, "hq", "outpost:read"},
	} {
		tok := f.who(tc.as...)
		before := rows()
		f.spy.started.Store(0)
		status, detail := f.add(tok, tc.location)
		if status != http.StatusForbidden || !strings.Contains(detail, "also needs "+tc.names) {
			t.Errorf("%s: %d %q, want a 403 naming %s", tc.name, status, detail, tc.names)
		}
		if n := f.spy.started.Load(); n != 0 {
			t.Errorf("%s: the write was started %d times", tc.name, n)
		}
		if n := rows(); n != before {
			t.Errorf("%s: a refused add left %d rows", tc.name, n-before)
		}
	}
	for _, tc := range []struct {
		name string
		as   []grant
	}{
		{"every right at the location, the outpost read everywhere", []grant{base, at("sm-sys", "hq"), at("sm-comp", "hq"), at("sm-endpoint", "hq")}},
		{"updates at the location", []grant{base, everywhere("sm-syscr"), at("sm-sysup", "hq"), everywhere("sm-compcr"), at("sm-compup", "hq"), ep}},
		{"admin at the location, viewer everywhere", []grant{at("admin", "hq"), everywhere("viewer")}},
	} {
		if status, detail := f.add(f.who(tc.as...), "hq"); status != http.StatusCreated {
			t.Errorf("%s: %d %q, want it to land", tc.name, status, detail)
		}
	}
}

// TestSimulatedSystemKeepsTheSecretAdminTier (#4138 over ADR-4501): the add
// asks no secret permission up front. It binds a plain secret with no admin
// tier held, and an admin-only one only where the admin tier reaches it.
func TestSimulatedSystemKeepsTheSecretAdminTier(t *testing.T) {
	t.Parallel()
	f := newSimRights(t)
	roles := map[string][]string{
		"sm-base":      {"simulation:update", "outpost:read", "location:read", "system:create,read,update", "component:create,read,update", "endpoint:create"},
		"sm-secret":    {"secret:read,bind"},
		"sm-bindadmin": {"secret:bind:admin"},
	}
	for name, perms := range roles {
		if _, err := f.conn.Exec(f.ctx, `insert into role (name, official, permissions, inherits) values ($1, false, $2, '{}')`, name, perms); err != nil {
			t.Fatalf("role %s: %v", name, err)
		}
	}
	at := func(role, location string) grant {
		return grant{role: role, scopeKind: "location", scopeID: f.locationID(location)}
	}
	base, secrets := everywhere("sm-base"), everywhere("sm-secret")
	community := func(location string, adminOnly bool) {
		t.Helper()
		all := scope.Set{All: true}
		if _, err := f.gw.CreateSecret(f.ctx, "", storage.SecretSpec{Name: simfleet.CommunitySecret, SecretType: "snmp-community",
			OwnerKind: "location", OwnerName: &location, AdminSensitive: &adminOnly, Fields: map[string]string{"community": "public"}},
			all, all); err != nil {
			t.Fatal(err)
		}
	}
	bound := func() int {
		return f.count(`select count(*) from endpoint e join secret s on position(s.id::text in e.inputs::text) > 0 where s.name = $1`, simfleet.CommunitySecret)
	}

	// A plain secret at annex, so an snmp attach is offered anywhere, and no
	// secret at all that applies at hq yet.
	community("annex", false)
	if status, detail := f.add(f.who(base, secrets), "annex"); status != http.StatusCreated {
		t.Fatalf("a plain secret, no admin tier: %d %q, want it to land", status, detail)
	}
	if bound() == 0 {
		t.Fatal("the add at annex bound no community secret, so this test proves nothing about binding one")
	}

	// Now hq has an admin-only one.
	community("hq", true)
	before := bound()
	status, detail := f.add(f.who(base, secrets, at("sm-bindadmin", "annex")), "hq")
	if status != http.StatusUnprocessableEntity || !strings.Contains(detail, "not yours to use here") {
		t.Errorf("admin tier at another location: %d %q, want the admin-only secret refused here", status, detail)
	}
	if n := bound(); n != before {
		t.Errorf("a refused add bound %d endpoints", n-before)
	}
	if status, detail := f.add(f.who(base, secrets, at("sm-bindadmin", "hq")), "hq"); status != http.StatusCreated || bound() == before {
		t.Errorf("admin tier here: %d %q, %d bound, want it to land with the secret bound", status, detail, bound()-before)
	}
}
