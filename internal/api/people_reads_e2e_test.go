package api_test

import (
	"net/http"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// peopleReads are the reads of users and user groups, on one person (named by
// username, and by uuid) and one group.
func peopleReads(userID string) []string {
	return []string{
		"/users", "/users/" + userID, "/users/dana", "/users/" + userID + "/identity-links", "/users/dana/identity-links",
		"/user-groups", "/user-groups/field-team", "/user-groups/field-team/members", "/user-groups/field-team/grants",
		"/user-groups/field-team/idp-mappings",
	}
}

// newPeopleReads is one person, dana, in one group, on the two-location fixture.
func newPeopleReads(t *testing.T) (*instFixture, string) {
	t.Helper()
	f := newInstFixture(t)
	f.c.do(f.owner, http.MethodPost, "/users", map[string]any{"username": "dana", "email": "dana@example.com", "password": "correct horse battery staple"}, http.StatusCreated)
	var dana string
	if err := f.conn.QueryRow(f.ctx, `select user_id::text from person where username = 'dana'`).Scan(&dana); err != nil {
		t.Fatal(err)
	}
	f.c.do(f.owner, http.MethodPost, "/user-groups", map[string]any{"name": "field-team"}, http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/user-groups/field-team/members", map[string]any{"user_id": dana}, http.StatusNoContent)
	return f, dana
}

// TestPeopleReadsTakeOneFleetWideGrant holds every read of users and user groups
// to a grant that carries the admin read over the whole fleet: every shipped role
// at each reach, and people whose fleet-wide grant is another role.
func TestPeopleReadsTakeOneFleetWideGrant(t *testing.T) {
	t.Parallel()
	f, dana := newPeopleReads(t)
	hq := f.locationID("hq")
	all := scope.Set{All: true}
	panel, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: "panel-hq"}, all, all, all, all, all)
	if err != nil {
		t.Fatal(err)
	}
	reads := func(who string, grants []grant, want int) {
		t.Helper()
		tok := userWithGrants(t, f.ctx, f.dsn, "people-"+who, grants)
		for _, path := range peopleReads(dana) {
			if got, raw := f.c.send(tok, http.MethodGet, path, nil); got != want {
				t.Errorf("%s: GET %s = %d, want %d: %s", who, path, got, want, raw)
			}
		}
		// A person with no picture is a 404, once the read is allowed.
		picture := want
		if want == http.StatusOK {
			picture = http.StatusNotFound
		}
		for _, ref := range []string{dana, "dana"} {
			if got, raw := f.c.send(tok, http.MethodGet, "/users/"+ref+"/avatar", nil); got != picture {
				t.Errorf("%s: GET /users/%s/avatar = %d, want %d: %s", who, ref, got, picture, raw)
			}
		}
		// What a person reads about themselves takes no grant.
		for _, own := range []string{"/auth/me", "/auth/me/sessions"} {
			if got, raw := f.c.send(tok, http.MethodGet, own, nil); got != http.StatusOK {
				t.Errorf("%s: GET %s = %d, want 200: %s", who, own, got, raw)
			}
		}
		// One answer for a name that exists and one that does not.
		if want == http.StatusForbidden {
			if got, _ := f.c.send(tok, http.MethodGet, "/users/nobody-here", nil); got != want {
				t.Errorf("%s: GET a user that does not exist = %d, want %d", who, got, want)
			}
		}
	}
	for _, role := range []string{"guest", "viewer", "operator", "deploy", "admin", "owner"} {
		want := http.StatusForbidden
		if role == "admin" || role == "owner" {
			want = http.StatusOK
		}
		reads(role+"-everywhere", []grant{{role: role, scopeKind: "all"}}, want)
		if role == "owner" {
			continue // an owner grant is always the whole install
		}
		reads(role+"-location", []grant{{role: role, scopeKind: "location", scopeID: hq}}, http.StatusForbidden)
		reads(role+"-component", []grant{{role: role, scopeKind: "component", scopeID: panel.ID}}, http.StatusForbidden)
	}
	for _, role := range []string{"viewer", "operator", "deploy"} {
		reads(role+"-everywhere-admin-location", []grant{{role: role, scopeKind: "all"}, {role: "admin", scopeKind: "location", scopeID: hq}}, http.StatusForbidden)
	}
}
