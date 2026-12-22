package api_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// Testing a device before it is saved (#3871): POST /components:test runs the
// driver's polls through the outpost the new endpoint would take and stores
// nothing. It is reached by the rights a create takes (component:create and
// endpoint:create where the component would sit, secret:bind on each secret),
// not by driver:preview. The outpost is the recording stand-in. Skipped under
// -short.

// componentTestStack is the run stack with a place to add a component: a
// campus whose outpost is edge-api, a wing under it, a bare annex beside it
// that no outpost serves, a credential the wing owns, and two narrow roles.
func componentTestStack(t *testing.T) *outpostRunStack {
	t.Helper()
	s := newOutpostRunStack(t)
	// Roles are read once the first request is served, so the ones the tests
	// grant are made first: one that may add a component but not attach its
	// endpoint, and one that may do both but not bind a secret.
	conn, err := pgx.Connect(s.ctx, s.dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(s.ctx, `insert into role (name, permissions, inherits) values
		('adds-no-endpoint', '{"component:create","secret:read,bind"}', '{viewer}'),
		('adds-no-bind', '{"component:create","endpoint:create","secret:read"}', '{viewer}')`); err != nil {
		t.Fatal(err)
	}
	conn.Close(s.ctx)
	s.c.do(s.owner, http.MethodPost, "/locations", map[string]any{"name": "hq", "location_type": "campus"}, http.StatusCreated)
	s.c.do(s.owner, http.MethodPost, "/locations", map[string]any{"name": "wing", "location_type": "building", "parent": "hq"}, http.StatusCreated)
	s.c.do(s.owner, http.MethodPost, "/locations", map[string]any{"name": "annex", "location_type": "campus"}, http.StatusCreated)
	s.c.do(s.owner, http.MethodPut, "/locations/hq/outpost-binding", map[string]any{"outpost": "edge-api"}, http.StatusOK)
	s.c.do(s.owner, http.MethodPost, "/secrets", map[string]any{"name": "wing-login", "secret_type": "basic-auth", "owner_kind": "location", "owner": "hq.wing",
		"fields": map[string]any{"username": "admin", "password": outpostRunSecret}}, http.StatusCreated)
	return s
}

var componentTestBody = map[string]any{"location": "hq.wing", "product": "generic-device", "driver": "boreal-edge-web",
	"inputs": map[string]string{"host": "10.20.4.31", "login": "wing-login"}}

// rowCounts is how many components and endpoints there are.
func rowCounts(t *testing.T, s *outpostRunStack) (components, endpoints int) {
	t.Helper()
	conn, err := pgx.Connect(s.ctx, s.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(s.ctx)
	if err := conn.QueryRow(s.ctx, `select (select count(*) from component), (select count(*) from endpoint)`).Scan(&components, &endpoints); err != nil {
		t.Fatal(err)
	}
	return components, endpoints
}

// A test runs on the outpost the location gives, hands it the secret, comes
// back masked of it, audits the secret's use, and writes no component or
// endpoint row.
func TestTestingAComponentSavesNothing(t *testing.T) {
	t.Parallel()
	s := componentTestStack(t)
	comps, eps := rowCounts(t, s)
	raw := s.c.do(s.owner, http.MethodPost, "/components:test", componentTestBody, http.StatusOK)
	var out struct {
		Outpost, Driver, Target string
		Stored                  bool
		Results                 []struct {
			Poll    string `json:"poll"`
			Excerpt string `json:"excerpt"`
		} `json:"results"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if out.Outpost != "edge-api" || out.Driver != "boreal-edge-web" || out.Target != "10.20.4.31:80" || out.Stored || len(out.Results) != 1 || out.Results[0].Poll != "identity" {
		t.Fatalf("test = %s", raw)
	}
	if strings.Contains(string(raw), outpostRunSecret) || !strings.Contains(out.Results[0].Excerpt, "[redacted]") {
		t.Errorf("the answer carries the secret: %s", raw)
	}
	if len(s.runner.previews) != 1 || s.runner.previews[0][0].Secrets["login"]["password"] != outpostRunSecret {
		t.Errorf("the outpost was asked %+v", s.runner.previews)
	}
	if c, e := rowCounts(t, s); c != comps || e != eps {
		t.Errorf("a test wrote rows: components %d -> %d, endpoints %d -> %d", comps, c, eps, e)
	}
	var audit struct {
		Events []struct {
			Resource string `json:"resource"`
		} `json:"events"`
	}
	if err := json.Unmarshal(s.c.do(s.owner, http.MethodGet, "/audit-log?verb=preview&resource=secret", nil, http.StatusOK), &audit); err != nil {
		t.Fatal(err)
	}
	if len(audit.Events) != 1 {
		t.Errorf("the secret's use is audited %d times, want once: %+v", len(audit.Events), audit.Events)
	}

	// With no driver named, the product's driver is the one tested; with
	// neither, there is nothing to test.
	if code, raw := s.c.send(s.owner, http.MethodPost, "/components:test", map[string]any{"location": "hq.wing"}); code != http.StatusUnprocessableEntity {
		t.Errorf("a test with no driver = %d %s, want 422", code, raw)
	}
}

// The rights a create takes: a Deploy user at the location may test there; a
// viewer may not; one who may read the place but not add a component there,
// or not attach its endpoint, is refused naming what is missing; one who may
// not bind the secret is refused naming secret:bind. None reaches the outpost.
func TestTestingAComponentTakesTheRightsACreateTakes(t *testing.T) {
	t.Parallel()
	s := componentTestStack(t)
	wing := entityID(t, s.c, s.owner, "/locations", "wing")
	annex := entityID(t, s.c, s.owner, "/locations", "annex")

	deploy := userWithGrants(t, s.ctx, s.dsn, "test-deploy", []grant{{role: "deploy", scopeKind: "location", scopeID: wing}})
	if code, raw := s.c.send(deploy, http.MethodPost, "/components:test", componentTestBody); code != http.StatusOK {
		t.Fatalf("a Deploy user at the location = %d %s, want 200", code, raw)
	}
	asked := len(s.runner.previews)

	viewer := userWithGrants(t, s.ctx, s.dsn, "test-viewer", []grant{{role: "viewer", scopeKind: "all"}})
	if code, _ := s.c.send(viewer, http.MethodPost, "/components:test", componentTestBody); code != http.StatusForbidden {
		t.Errorf("a viewer = %d, want 403", code)
	}
	elsewhere := userWithGrants(t, s.ctx, s.dsn, "test-elsewhere", []grant{{role: "viewer", scopeKind: "all"}, {role: "deploy", scopeKind: "location", scopeID: annex}})
	if code, raw := s.c.send(elsewhere, http.MethodPost, "/components:test", componentTestBody); code != http.StatusForbidden || !strings.Contains(string(raw), "component:create") {
		t.Errorf("a user who may add components only elsewhere = %d %s, want 403 naming component:create", code, raw)
	}
	noEndpoint := userWithGrants(t, s.ctx, s.dsn, "test-no-endpoint", []grant{{role: "adds-no-endpoint", scopeKind: "all"}})
	if code, raw := s.c.send(noEndpoint, http.MethodPost, "/components:test", componentTestBody); code != http.StatusForbidden || !strings.Contains(string(raw), "endpoint:create") {
		t.Errorf("a user who may not attach the endpoint = %d %s, want 403 naming endpoint:create", code, raw)
	}
	noBind := userWithGrants(t, s.ctx, s.dsn, "test-no-bind", []grant{{role: "adds-no-bind", scopeKind: "all"}})
	if code, raw := s.c.send(noBind, http.MethodPost, "/components:test", componentTestBody); code != http.StatusForbidden || !strings.Contains(string(raw), "secret:bind") {
		t.Errorf("a user who may not bind the secret = %d %s, want 403 naming secret:bind", code, raw)
	}
	if len(s.runner.previews) != asked {
		t.Errorf("a refused test asked the outpost: %d asks, want %d", len(s.runner.previews), asked)
	}
}

// A device the server would collect cannot be tested before it is saved: a
// 422 that says so, and nothing is asked.
func TestTestingAComponentTheServerWouldCollect(t *testing.T) {
	t.Parallel()
	s := componentTestStack(t)
	body := map[string]any{"location": "annex", "driver": "boreal-edge-web", "inputs": map[string]string{"host": "10.20.4.31", "login": "display-login"}}
	if code, raw := s.c.send(s.owner, http.MethodPost, "/components:test", body); code != http.StatusUnprocessableEntity || !strings.Contains(string(raw), "outpost") {
		t.Errorf("a test the server would collect = %d %s, want 422 naming the outpost", code, raw)
	}
	// A pin picks the outpost as an endpoint create's pin does.
	body["outpost"] = "edge-api"
	s.c.do(s.owner, http.MethodPost, "/components:test", body, http.StatusOK)
	if len(s.runner.previews) != 1 {
		t.Errorf("the outpost was asked %d times, want once", len(s.runner.previews))
	}
}
