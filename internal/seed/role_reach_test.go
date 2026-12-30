package seed_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/rbac"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
)

// The shipped roles say what a grant on a place reaches (ADR-4464), since an
// admin reads the role's description when they give it (#714). This file holds
// the two together: what each role does at a location and on a system, worked out
// by the resolver the server uses, and the words that say so. What the routes
// then do is TestEveryPermissionFollowsWhereItsResourceSits (internal/api).

func shippedRoles() rbac.RoleIndex {
	var rr []rbac.Role
	for _, r := range seed.SeededRoles() {
		rr = append(rr, rbac.Role{ID: r.ID, Permissions: r.Permissions, Inherits: r.Inherits})
	}
	return rbac.NewRoleIndex(rr)
}

// A role does at a location exactly what it does everywhere, on everything that
// sits in a place, and on a system the same for what is in it. Nothing in the
// answer depends on which resource or which action it is.
func TestAShippedRoleDoesInAPlaceWhatItDoesEverywhere(t *testing.T) {
	idx := shippedRoles()
	for _, r := range seed.SeededRoles() {
		counted := 0
		for _, resource := range []string{"location", "system", "component", "endpoint", "task", "alarm", "notification", "command", "simulation", "telemetry", "secret", "variable", "field"} {
			for _, action := range []string{"read", "create", "update", "rename", "move", "delete", "reveal", "bind", "run", "retry", "issue", "push", "acknowledge", "snooze"} {
				reaches := func(kind, id string) bool {
					return !scope.Resolve([]scope.Grant{{Role: r.ID, ScopeKind: kind, ScopeID: id}}, idx, resource, action).Empty()
				}
				everywhere := reaches("all", "")
				if everywhere {
					counted++
				}
				if got := reaches("location", "L"); got != everywhere {
					t.Errorf("%s at a location: %s:%s = %v, and everywhere = %v", r.ID, resource, action, got, everywhere)
				}
				if got := reaches("system", "S"); got != (everywhere && resource != "location") {
					t.Errorf("%s on a system: %s:%s = %v, and everywhere = %v", r.ID, resource, action, got, everywhere)
				}
			}
		}
		if counted == 0 {
			t.Errorf("%s does nothing anywhere; the walk tests nothing", r.ID)
		}
	}
}

// Whoever gives a role on a place reads what it reaches there, and each role that
// can delete or move a component reads the one exception.
func TestTheRoleDescriptionsSayWhatAPlaceReaches(t *testing.T) {
	idx := shippedRoles()
	for _, id := range []string{"viewer", "operator", "deploy", "admin"} {
		desc := describeSeededRole(t, id)
		for _, says := range []string{"On a location,", "there and below", "On a system,", "components in it"} {
			if !strings.Contains(desc, says) {
				t.Errorf("the %s description does not say %q:\n%s", id, says, desc)
			}
		}
		held := idx.Flatten([]string{id})
		excepted := held.Allows("component", "move") || held.Allows("component", "delete")
		if got := strings.Contains(desc, "in more than one system") || strings.Contains(desc, "more than one system takes"); got != excepted {
			t.Errorf("the %s description names the exception for a shared component: %v, want %v:\n%s", id, got, excepted, desc)
		}
	}
}

// describeSeededRole reads one official role's operator-facing description from
// the same embedded YAML the boot seed upserts, via the generated facts
// document, so the test reads what an operator is shown rather than a copy.
func describeSeededRole(t *testing.T, id string) string {
	t.Helper()
	facts, err := seed.FactsJSON()
	if err != nil {
		t.Fatalf("seed facts: %v", err)
	}
	var doc struct {
		Roles []struct {
			ID          string `json:"id"`
			Description string `json:"description"`
		} `json:"roles"`
	}
	if err := json.Unmarshal(facts, &doc); err != nil {
		t.Fatalf("parse seed facts: %v", err)
	}
	for _, r := range doc.Roles {
		if r.ID == id {
			return r.Description
		}
	}
	t.Fatalf("no role %q in the seed facts", id)
	return ""
}
