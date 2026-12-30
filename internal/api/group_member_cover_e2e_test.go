package api_test

import (
	"net/http"
	"testing"
)

// A member can be added to a group, and a provider group mapped to it, only by
// someone who holds the rights of every grant the group carries, from grants
// over everything: the rule a direct grant of the same roles follows. The
// owner, who holds everything, adds to any group.
func TestAMemberCanBeAddedOnlyBySomeoneWhoHoldsTheGroupsRights(t *testing.T) {
	t.Parallel()
	c, dsn, admin := grantGuardServer(t)
	owner := userWithGrants(t, c.ctx, dsn, "second-owner", []grant{{role: "owner", scopeKind: "all"}})
	c.do(admin, http.MethodPost, "/users", map[string]string{"username": "erin", "password": "orange-boat-42x"}, http.StatusCreated)
	c.do(admin, http.MethodPost, "/locations", map[string]any{"name": "hq", "location_type": "campus"}, http.StatusCreated)
	hq := roleRowID(t, dsn, `select id::text from location where name = 'hq'`)
	// Holding owner over one location adds nothing to what the admin holds over
	// everything.
	split := userWithGrants(t, c.ctx, dsn, "split-admin", []grant{{role: "admin", scopeKind: "all"}, {role: "owner", scopeKind: "location", scopeID: hq}})

	group := func(name string, grants ...map[string]any) {
		c.do(owner, http.MethodPost, "/user-groups", map[string]any{"name": name}, http.StatusCreated)
		for _, g := range grants {
			c.do(owner, http.MethodPost, "/user-groups/"+name+"/grants", g, http.StatusCreated)
		}
	}
	all := func(role string) map[string]any { return map[string]any{"role": role, "scope_kind": "all"} }
	ownerAtHQ := map[string]any{"role": "owner", "scope_kind": "location", "scope_id": "hq"}
	group("no-grants")
	group("covered", all("viewer"), all("operator"), all("deploy"), all("admin"))
	group("owners", all("owner"))
	group("site-owners", ownerAtHQ)
	group("mixed", all("viewer"), ownerAtHQ)

	for _, tc := range []struct {
		who, token, group string
		want              int
	}{
		{"an admin", admin, "no-grants", http.StatusNoContent},
		{"an admin", admin, "covered", http.StatusNoContent},
		{"an admin", admin, "owners", http.StatusForbidden},
		{"an admin", admin, "site-owners", http.StatusForbidden},
		{"an admin", admin, "mixed", http.StatusForbidden},
		{"an admin who owns one location", split, "site-owners", http.StatusForbidden},
		{"an owner", owner, "owners", http.StatusNoContent},
		{"an owner", owner, "mixed", http.StatusNoContent},
	} {
		if code, body := c.send(tc.token, http.MethodPost, "/user-groups/"+tc.group+"/members", map[string]any{"user_id": "erin"}); code != tc.want {
			t.Errorf("%s adding a member to %s = %d %s, want %d", tc.who, tc.group, code, body, tc.want)
		}
	}

	mapping := map[string]any{"claim_value": "av-support", "issuer": "https://login.example"}
	for _, tc := range []struct {
		who, token, group string
		want              int
	}{
		{"an admin", admin, "covered", http.StatusCreated},
		{"an admin", admin, "owners", http.StatusForbidden},
		{"an admin who owns one location", split, "site-owners", http.StatusForbidden},
		// The owner holds the rights, and meets the rule that no provider group
		// reaches an owner.
		{"an owner", owner, "owners", http.StatusConflict},
	} {
		if code, body := c.send(tc.token, http.MethodPost, "/user-groups/"+tc.group+"/idp-mappings", mapping); code != tc.want {
			t.Errorf("%s mapping a provider group to %s = %d %s, want %d", tc.who, tc.group, code, body, tc.want)
		}
	}

	// Taking someone out needs no more than it did.
	c.do(admin, http.MethodDelete, "/user-groups/owners/members/erin", nil, http.StatusNoContent)
}

// A group's grant is measured as the exact role row it stores, so a local role
// that shares a builtin one's name is held to the rule as itself, for a member
// and for a provider group alike.
func TestAGroupsGrantIsMeasuredAsTheRoleItStores(t *testing.T) {
	t.Parallel()
	c, dsn, admin := grantGuardServer(t)
	owner := userWithGrants(t, c.ctx, dsn, "second-owner", []grant{{role: "owner", scopeKind: "all"}})
	wideID := roleRowID(t, dsn, `insert into role (name, namespace, official, permissions) values ('duty-lead', 'local', false, '{>}') returning id::text`)
	narrowID := roleRowID(t, dsn, `insert into role (name, namespace, official, permissions) values ('duty-lead', 'builtin', true, '{component:read}') returning id::text`)
	c.do(admin, http.MethodPost, "/users", map[string]string{"username": "gale", "password": "orange-boat-42x"}, http.StatusCreated)

	for _, tc := range []struct {
		group, role    string
		member, mapped int
	}{
		{"wide", wideID, http.StatusForbidden, http.StatusForbidden},
		{"narrow", narrowID, http.StatusNoContent, http.StatusCreated},
	} {
		c.do(owner, http.MethodPost, "/user-groups", map[string]any{"name": tc.group}, http.StatusCreated)
		c.do(owner, http.MethodPost, "/user-groups/"+tc.group+"/grants", map[string]any{"role": tc.role, "scope_kind": "all"}, http.StatusCreated)
		if code, body := c.send(admin, http.MethodPost, "/user-groups/"+tc.group+"/members", map[string]any{"user_id": "gale"}); code != tc.member {
			t.Errorf("adding a member to %s = %d %s, want %d", tc.group, code, body, tc.member)
		}
		if code, body := c.send(admin, http.MethodPost, "/user-groups/"+tc.group+"/idp-mappings", map[string]any{"claim_value": "leads", "issuer": "https://login.example"}); code != tc.mapped {
			t.Errorf("mapping a provider group to %s = %d %s, want %d", tc.group, code, body, tc.mapped)
		}
	}
}
