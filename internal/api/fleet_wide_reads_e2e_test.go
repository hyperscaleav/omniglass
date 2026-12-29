package api_test

import (
	"net/http"
	"sort"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// fleetWideOnly are the fleet-wide resources whose reads take the permission
// held over the whole fleet: a person with a role at one location is refused.
var fleetWideOnly = map[string]bool{
	"audit": true, "notification_target": true, "outpost": true, "platform": true, "user": true, "user_group": true,
}

// readAnywhere are the fleet-wide resources whose reads take the permission
// alone, wherever it is held, each with why. One that says nothing of what
// anybody else has put in the fleet belongs here; any other goes above.
var readAnywhere = map[string]string{
	"assistant": "a person's own conversations, held to their owner (ADR-2113)",
	"view":      "the door to the views, each of which holds its reader to the scope of what it reads (ADR-1830)",
	"file":      "the files kept with the fleet, which every reader browses",
	"rule":      "the rules by kind; what each is bound to is read by scope",
	"tag":       "the tag vocabulary, and the values in use for a key",
	"role":      "the shipped roles, the same on every install; it names nobody who holds one",
	"settings":  "the settings of the install, held by the permission alone (ADR-0034)",
	"dashboard": "the shared dashboards: the document alone, whose data each reader fetches in their own scope (ADR-1829)",
	// The catalogs: what a thing in the fleet may be.
	"command_type": "a catalog", "component_type": "a catalog", "driver": "a catalog", "event_type": "a catalog",
	"location_type": "a catalog", "metric_type": "a catalog", "notification_type": "a catalog", "product": "a catalog",
	"property_type": "a catalog", "relationship_type": "a catalog", "schedule": "a catalog", "severity_level": "a catalog", "standard": "a catalog",
	"system_type": "a catalog", "template": "a catalog", "vendor": "a catalog",
}

// oneGrant are the resources whose reads take the admin read from one grant over
// the whole fleet: a wide grant of a lesser role and an admin role at one
// location do not add up to it.
var oneGrant = map[string]bool{"audit": true, "user": true, "user_group": true}

// refusedAsMissing are the reads that refuse with a 404, as a row that is not
// there, rather than a 403.
var refusedAsMissing = map[string]bool{"/outposts/{name}/endpoints": true}

// TestEveryFleetWideReadAsAnAdminOfOneLocation walks every read the API publishes
// on a fleet-wide resource (internal/scope) as each role that can hold it at one
// location. A read of a resource above is refused, one of the rest answers as it
// does for the owner, and a resource on neither list fails: a new fleet-wide read
// has to say which it is. A read of oneGrant, or any that takes an admin tier, is
// refused as well for a person whose two grants only add up to it.
func TestEveryFleetWideReadAsAnAdminOfOneLocation(t *testing.T) {
	t.Parallel()
	f := newInstFixture(t)
	hq := f.locationID("hq")
	at := map[string]string{}
	for _, role := range []string{"viewer", "operator", "deploy", "admin"} {
		at[role] = userWithGrants(t, f.ctx, f.dsn, "one-location-"+role, []grant{{role: role, scopeKind: "location", scopeID: hq}})
	}
	everywhere := userWithGrants(t, f.ctx, f.dsn, "everywhere-admin", []grant{{role: "admin", scopeKind: "all"}})
	addedUp := userWithGrants(t, f.ctx, f.dsn, "viewer-and-one-location-admin", []grant{{role: "viewer", scopeKind: "all"}, {role: "admin", scopeKind: "location", scopeID: hq}})
	var user string
	if err := f.conn.QueryRow(f.ctx, `select user_id::text from person limit 1`).Scan(&user); err != nil {
		t.Fatal(err)
	}
	f.c.do(f.owner, http.MethodPost, "/user-groups", map[string]any{"name": "field-team"}, http.StatusCreated)
	real := map[string]string{"/outposts/{name}": "edge-1", "/users/{id}": user, "/user-groups/{group}": "field-team"}

	ops := operations(t, f.gw)
	sort.Slice(ops, func(i, j int) bool { return ops[i].path+ops[i].method < ops[j].path+ops[j].method })
	refused, answered, held := 0, 0, 0
	for _, op := range ops {
		resource, action, _ := strings.Cut(op.perm, ":")
		if resource == "" || !scope.FleetWide(resource) || (op.method != http.MethodGet && !strings.HasPrefix(action, "read")) {
			continue
		}
		path := op.path
		for prefix, name := range real {
			if rest, ok := strings.CutPrefix(path, prefix); ok {
				path = prefix[:strings.Index(prefix, "{")] + name + rest
			}
		}
		for _, p := range op.pathParams {
			path = strings.ReplaceAll(path, "{"+p+"}", "00000000-0000-0000-0000-000000000001")
		}
		var body any
		if op.method != http.MethodGet {
			body = map[string]any{}
		}
		what := op.method + " " + op.path + " (" + op.perm + ")"
		if _, open := readAnywhere[resource]; open == fleetWideOnly[resource] {
			t.Errorf("%s: %q is fleet-wide and on neither list here, or on both: say whether its reads take the permission over the whole fleet", what, resource)
			continue
		}
		owner, _ := f.c.send(f.owner, op.method, path, body)
		wide, _ := f.c.send(everywhere, op.method, path, body)
		if owner == http.StatusForbidden || wide != owner {
			t.Errorf("%s: an admin everywhere = %d, the owner = %d, want the same and no refusal", what, wide, owner)
		}
		if fleetWideOnly[resource] {
			refused++
			want := http.StatusForbidden
			if refusedAsMissing[op.path] {
				want = http.StatusNotFound
			}
			for role, tok := range at {
				if got, raw := f.c.send(tok, op.method, path, body); got != want {
					t.Errorf("%s: %s at one location = %d, want %d: %s", what, role, got, want, raw)
				}
			}
			if oneGrant[resource] || strings.HasSuffix(action, ":admin") {
				held++
				if got, raw := f.c.send(addedUp, op.method, path, body); got != http.StatusForbidden {
					t.Errorf("%s: viewer everywhere with admin at one location = %d, want 403: %s", what, got, raw)
				}
			}
			continue
		}
		answered++
		if got, _ := f.c.send(at["admin"], op.method, path, body); got != owner {
			t.Errorf("%s: an admin of one location = %d, the owner = %d, want the same (%s)", what, got, owner, readAnywhere[resource])
		}
	}
	if refused == 0 || answered == 0 || held == 0 {
		t.Fatalf("%d reads refused, %d answered and %d held to one grant: the walk found nothing", refused, answered, held)
	}
}

// TestTheAuditLogTakesOneFleetWideGrant holds the audit log to a grant that
// carries audit:read:admin over the whole fleet: every shipped role at each
// reach, and a person whose fleet-wide grant is another role.
func TestTheAuditLogTakesOneFleetWideGrant(t *testing.T) {
	t.Parallel()
	f := newInstFixture(t)
	hq := f.locationID("hq")
	made, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: "panel-hq"}, scope.Set{All: true}, scope.Set{All: true}, scope.Set{All: true}, scope.Set{All: true}, scope.Set{All: true})
	if err != nil {
		t.Fatal(err)
	}
	cmp := made.ID
	for _, role := range []string{"guest", "viewer", "operator", "deploy", "admin", "owner"} {
		want := http.StatusForbidden
		if role == "admin" || role == "owner" {
			want = http.StatusOK
		}
		f.c.do(userWithGrants(t, f.ctx, f.dsn, "audit-all-"+role, []grant{{role: role, scopeKind: "all"}}), http.MethodGet, "/audit-log", nil, want)
		if role == "owner" {
			continue // an owner grant is always the whole install
		}
		f.c.do(userWithGrants(t, f.ctx, f.dsn, "audit-loc-"+role, []grant{{role: role, scopeKind: "location", scopeID: hq}}), http.MethodGet, "/audit-log", nil, http.StatusForbidden)
		f.c.do(userWithGrants(t, f.ctx, f.dsn, "audit-comp-"+role, []grant{{role: role, scopeKind: "component", scopeID: cmp}}), http.MethodGet, "/audit-log", nil, http.StatusForbidden)
	}
	both := userWithGrants(t, f.ctx, f.dsn, "audit-both", []grant{{role: "viewer", scopeKind: "all"}, {role: "admin", scopeKind: "location", scopeID: hq}})
	f.c.do(both, http.MethodGet, "/audit-log", nil, http.StatusForbidden)
}
