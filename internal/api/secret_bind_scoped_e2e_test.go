package api_test

import (
	"net/http"
	"testing"
)

// A user scoped to a location attaches an endpoint with a credential that
// location owns (#3875): the secret's scope is checked while its candidates are
// read, and both must not share one connection at once. Skipped under -short.
func TestALocationScopedUserAttachesWithTheLocationsCredential(t *testing.T) {
	t.Parallel()
	s := newOutpostRunStack(t)
	s.c.do(s.owner, http.MethodPost, "/locations", map[string]any{"name": "hq", "location_type": "campus"}, http.StatusCreated)
	s.c.do(s.owner, http.MethodPost, "/locations", map[string]any{"name": "wing", "location_type": "building", "parent": "hq"}, http.StatusCreated)
	s.c.do(s.owner, http.MethodPut, "/locations/hq/outpost-binding", map[string]any{"outpost": "edge-api"}, http.StatusOK)
	s.c.do(s.owner, http.MethodPost, "/secrets", map[string]any{"name": "wing-login", "secret_type": "basic-auth", "owner_kind": "location", "owner": "hq.wing",
		"fields": map[string]any{"username": "admin", "password": outpostRunSecret}}, http.StatusCreated)
	wing := entityID(t, s.c, s.owner, "/locations", "wing")
	deploy := userWithGrants(t, s.ctx, s.dsn, "attach-deploy", []grant{{role: "deploy", scopeKind: "location", scopeID: wing}})
	s.c.do(deploy, http.MethodPost, "/components", map[string]any{"name": "wing-display", "product": "generic-device", "location": "hq.wing"}, http.StatusCreated)
	if code, raw := s.c.send(deploy, http.MethodPost, "/endpoints", map[string]any{"component": "wing-display", "driver": "boreal-edge-web",
		"inputs": map[string]string{"host": "10.20.4.31", "login": "wing-login"}}); code != http.StatusCreated {
		t.Fatalf("a Deploy user's attach with the location's credential = %d %s, want 201", code, raw)
	}
}
