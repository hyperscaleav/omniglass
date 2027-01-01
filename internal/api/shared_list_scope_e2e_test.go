package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// sharedListResources are the lists every location uses: what the rule is about
// (#4229), written out here so the server's own set is checked against it.
var sharedListResources = []string{
	"vendor", "product", "driver", "standard",
	"component_type", "system_type", "location_type",
	"property_type", "metric_type", "event_type", "command_type", "notification_type",
	"tag", "rule", "severity_level", "dashboard", "schedule",
}

// operatorListWrites are the list writes the seeded operator role holds. An
// operator over everything keeps every one of them.
var operatorListWrites = []string{
	"property_type:create", "property_type:update", "metric_type:create", "metric_type:update",
	"event_type:create", "event_type:update", "command_type:create", "command_type:update",
	"notification_type:create", "notification_type:update",
	"dashboard:create", "dashboard:update",
}

// isSharedListWrite reports whether a stamp is a change to a shared list. A read
// and a driver preview store nothing.
func isSharedListWrite(perm string) bool {
	resource, action, _ := strings.Cut(perm, ":")
	return slices.Contains(sharedListResources, resource) && action != "read" && action != "preview"
}

// sharedListWrite is one route that changes a shared list, and the permission it
// asks for to do it. A route two such permissions can apply to is listed twice.
type sharedListWrite struct {
	specRoute
	perm string
}

// sharedListWrites lists every route with a stamp that is a shared-list write,
// whichever stamp carries it.
func sharedListWrites(t *testing.T, gw storage.Gateway) []sharedListWrite {
	t.Helper()
	var out []sharedListWrite
	for _, r := range specRoutes(t, gw) {
		for _, perm := range []string{r.own, r.alternate, r.conditional} {
			if isSharedListWrite(perm) {
				out = append(out, sharedListWrite{specRoute: r, perm: perm})
			}
		}
	}
	return out
}

// changesNoList names the routes on a list's address that are not a GET and still
// change no list: a preview or a check that saves nothing, and a person's own opt
// out of a rule's messages. A new one is added here by hand.
var changesNoList = map[string]bool{
	"preview-event-rule": true, "preview-system-event-rule": true,
	"preview-calc-rule": true, "preview-system-calc-rule": true, "preview-correlation-rule": true,
	"preview-notification-type": true, "preview-driver": true, "validate-driver-spec": true,
	"opt-in-action-rule": true, "opt-out-action-rule": true,
}

// TestEveryListRouteAsksForAListPermission closes the gap the stamps alone leave:
// a write route on a new list, whose resource nobody added to the shared lists,
// would be tested by nothing. A list is a collection some route addresses as
// {namespace}/{name}. It also holds each route to its own list's permission, so a
// product route cannot ask for vendor:update.
func TestEveryListRouteAsksForAListPermission(t *testing.T) {
	t.Parallel()
	routes := specRoutes(t, storage.UnimplementedGateway{})
	collection := func(path string) string {
		first := strings.SplitN(strings.TrimPrefix(path, "/"), "/", 2)[0]
		return strings.SplitN(first, ":", 2)[0]
	}
	lists := map[string]bool{"tags": true}
	for _, r := range routes {
		if strings.HasPrefix(r.path, "/"+collection(r.path)+"/{namespace}/") {
			lists[collection(r.path)] = true
		}
	}
	if len(lists) < 15 {
		t.Fatalf("found %d lists in the spec: the test would prove little", len(lists))
	}
	seen := 0
	for _, r := range routes {
		if !lists[collection(r.path)] || r.method == http.MethodGet || changesNoList[r.id] {
			continue
		}
		seen++
		// /command-types asks for command_type, and every rule catalog for rule.
		own := strings.ReplaceAll(strings.TrimSuffix(collection(r.path), "s"), "-", "_")
		if strings.HasSuffix(own, "_rule") {
			own = "rule"
		}
		if strings.Contains(r.path, "/bindings") {
			// A binding is a list change on one side only: a product or a standard.
			if !isSharedListWrite(r.alternate) {
				t.Errorf("%s binds a rule and names no shared list as its alternate permission: got %q", r.id, r.alternate)
			}
			continue
		}
		if resource, _, _ := strings.Cut(r.own, ":"); !isSharedListWrite(r.own) || resource != own {
			t.Errorf("%s changes a shared list and asks for %q: name the list's own permission (%s), and add a new list to catalogCollections in catalog_key.go and to sharedListResources here", r.id, r.own, own)
		}
	}
	if seen < 50 {
		t.Fatalf("found %d list writes in the spec: the test would prove little", seen)
	}
}

// listFixture shapes, for any shared-list write, a request that would succeed for
// a person allowed to make it, with the rows it needs made fresh by the owner.
type listFixture struct {
	t     *testing.T
	c     *apiClient
	owner string
	n     int
}

// name is a name no other request of the run has used.
func (f *listFixture) name() string {
	f.n++
	return fmt.Sprintf("row-%d", f.n)
}

// row is a body that creates one row of a list. ok is false for a list it does
// not know.
func (f *listFixture) row(collection string) (body map[string]any, ok bool) {
	f.t.Helper()
	name := f.name()
	body = map[string]any{"name": name, "label": "A row"}
	down := map[string]any{"op": "eq", "value": "down"}
	switch collection {
	case "vendors", "drivers", "standards", "location-types", "event-types", "command-types", "tags":
	case "component-types", "system-types":
		body["stem"] = name
	case "products":
		body["kind"], body["component_type"] = "device", "generic-device"
	case "property-types":
		body["data_type"] = "string"
	case "metric-types":
		body["data_type"] = "float"
	case "notification-types":
		body["subject"], body["text"] = "A subject", "A text"
	case "severity-levels":
		body["color"], body["rank"] = "orange", 100+f.n
	case "schedules":
		body["time_zone"], body["weekly"] = "UTC", map[string]any{"monday": []map[string]any{{"from": "08:00", "to": "17:00"}}}
	case "dashboards":
		body["schema_version"] = 1
		body["widgets"] = []map[string]any{{"id": "a", "type": "text", "grid": map[string]any{"x": 0, "y": 0, "w": 4, "h": 2}}}
	case "event-rules":
		body["sample_key"], body["fire_criteria"], body["fire_event_type"] = "endpoint-reachable", down, "rule-fired"
	case "system-event-rules":
		body["fire_criteria"], body["fire_event_type"] = map[string]any{"expr": `any(members, .alarm_effect == "outage")`}, "rule-fired"
	case "action-rules":
		body["on"], body["targets"] = []string{"raised"}, []string{"ops-chat"}
	case "calc-rules", "system-calc-rules":
		out := f.name()
		f.c.do(f.owner, http.MethodPost, "/metric-types", map[string]any{"name": out, "data_type": "float"}, http.StatusCreated)
		body["inputs"] = []map[string]any{{"alias": "t", "key": "room-temperature"}}
		body["reduce"], body["output_key"] = map[string]any{"expr": "max(t)"}, out
	default:
		return nil, false
	}
	return body, true
}

// point is the shared point a rule binds to on a list's bindings route: a product
// or a transport for a component's rule, a standard or the platform for a system's.
func point(collection, perm string) map[string]any {
	switch {
	case perm == "rule:update" && collection == "system-event-rules":
		return map[string]any{"platform": true}
	case perm == "rule:update":
		return map[string]any{"transport": "tcp"}
	case strings.HasPrefix(collection, "system-"):
		return map[string]any{"standard": "sensor-room"}
	}
	return map[string]any{"product": "thermometer"}
}

// request returns the path and body for one try at w. known says the request is
// shaped here in full, so an allowed person must get a 2xx; a list the fixture
// does not know gets sample values.
func (f *listFixture) request(w sharedListWrite) (path string, body any, known bool) {
	f.t.Helper()
	if w.body != nil {
		body = w.body
	}
	unknown := func() (string, any, bool) {
		path := w.path
		for _, p := range w.params {
			path = strings.ReplaceAll(path, "{"+p+"}", "sample")
		}
		return path, body, false
	}
	segs := strings.Split(strings.TrimPrefix(w.path, "/"), "/")
	collection, verb, _ := strings.Cut(segs[0], ":")
	row, ok := f.row(collection)
	if !ok {
		return unknown()
	}
	if len(segs) == 1 {
		switch verb {
		case "":
			return w.path, row, true
		case "createFromTemplate":
			return w.path, map[string]any{"template": "simple-meeting-room", "name": f.name()}, true
		}
		return unknown()
	}

	// A write on a row, or on what is kept under one: {namespace}/{name}[:verb]
	// and, past it, the child.
	f.c.do(f.owner, http.MethodPost, "/"+collection, row, http.StatusCreated)
	at, tail := "/"+collection+"/local/"+row["name"].(string), segs[2:]
	if collection == "tags" {
		at, tail = "/"+collection+"/"+row["name"].(string), segs[1:]
	}
	_, verb, _ = strings.Cut(tail[0], ":")
	if len(tail) == 1 {
		path = at
		if verb != "" {
			path += ":" + verb
		}
		switch {
		case verb == "rename":
			return path, map[string]any{"name": f.name()}, true
		case verb == "setRetention":
			return path, map[string]any{"days": 30}, true
		case verb == "setPlatform":
			return path, map[string]any{"value": "prod"}, true
		case verb == "clearPlatform":
			f.c.do(f.owner, http.MethodPost, at+":setPlatform", map[string]any{"value": "old"}, http.StatusOK)
			return path, nil, true
		case verb == "restore" || verb == "restoreDefaults":
			// Only a shipped row the owner has changed has defaults to go back to.
			at = map[string]string{"component-types": "/component-types/builtin/display", "location-types": "/location-types/builtin/campus"}[collection]
			f.c.do(f.owner, http.MethodPatch, at, map[string]any{"label": f.name()}, http.StatusOK)
			return at + ":" + verb, nil, true
		case w.method == http.MethodPatch:
			return path, map[string]any{"label": "Changed"}, true
		case w.method == http.MethodDelete:
			return path, nil, true
		}
		return unknown()
	}
	var child string
	var childBody map[string]any
	put := http.MethodPut
	status := http.StatusOK
	switch tail[1] {
	case "metrics":
		child, childBody = at+"/metrics/builtin/room-temperature", map[string]any{}
	case "properties":
		child, childBody = at+"/properties/builtin/serial-number", map[string]any{}
	case "slots":
		child, childBody, put = at+"/slots/screen", map[string]any{"label": "Screen", "quorum": 1}, http.MethodPatch
	case "widgets":
		return at + "/widgets/a", map[string]any{"label": "Changed"}, true
	case "bindings":
		childBody, put, status = point(collection, w.perm), http.MethodPost, http.StatusCreated
		if w.method == http.MethodPost {
			return at + "/bindings", childBody, true
		}
		for kind, name := range childBody {
			child = at + "/bindings/" + kind
			if name, ok := name.(string); ok {
				child += ":" + name
			}
		}
	default:
		return unknown()
	}
	// A partial write of a contract line never declares one, so the line has to
	// be there first (#4208).
	patchesLine := w.method == http.MethodPatch && (tail[1] == "metrics" || tail[1] == "properties")
	if w.method == http.MethodDelete || tail[1] == "bindings" || patchesLine {
		to := child
		if tail[1] == "bindings" {
			to = at + "/bindings"
		}
		f.c.do(f.owner, put, to, childBody, status)
	}
	if w.method == http.MethodDelete {
		return child, nil, true
	}
	if tail[1] == "bindings" {
		childBody = map[string]any{"enabled": false}
	}
	if patchesLine {
		childBody = map[string]any{"required": true}
	}
	return child, childBody, true
}

// newListFixture is a server with one location, a standard with a slot, and a
// product that reports a key: what the rules of the run bind to.
func newListFixture(t *testing.T, roles map[string][]string) (f *listFixture, gw storage.Gateway, dsn, site string) {
	t.Helper()
	dsn = seededDSN(t)
	ctx := context.Background()
	pg, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	t.Cleanup(pg.Close)
	// A role must be there before the first request, which reads them all once.
	for name, perms := range roles {
		insertRole(t, ctx, dsn, name, perms)
	}
	owner := bootstrapOwnerTok(t, ctx, pg)
	srv := httptest.NewServer(api.NewHandler(pg))
	t.Cleanup(srv.Close)
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}
	site = createdID(t, c.do(owner, http.MethodPost, "/locations", map[string]any{"name": "ceres", "location_type": "campus"}, http.StatusCreated))
	calcProduct(t, c, owner, "thermometer", []string{"builtin/room-temperature"}, nil)
	// An endpoint on a component of the product, so a rule on reachability fits it.
	c.do(owner, http.MethodPost, "/standards", map[string]any{"name": "sensor-room", "label": "Sensor room"}, http.StatusCreated)
	c.do(owner, http.MethodPatch, "/standards/local/sensor-room/slots/sensor", map[string]any{"label": "Sensor", "quorum": 1}, http.StatusOK)
	c.do(owner, http.MethodPost, "/notification-targets", map[string]any{"name": "ops-chat", "kind": "webhook", "url": "https://hooks.example.com/ops"}, http.StatusCreated)
	return &listFixture{t: t, c: c, owner: owner}, pg, dsn, site
}

// TestSharedListWriteNeedsAWholeInstallGrant holds every route that changes a
// shared list to one rule (#4229): the list's own permission counts only from a
// grant over everything. The routes come from the spec, so a new one that skips
// the check fails here. A refused person changes nothing, down to the audit trail.
func TestSharedListWriteNeedsAWholeInstallGrant(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f, gw, dsn, site := newListFixture(t, map[string][]string{
		// Edits every component and system and no list: the grant over
		// everything that must not lend its reach to a list right held at one
		// location. A rule on a product or a standard asks for both.
		"fleet-hands": {"*:read", "component:update", "system:update"},
	})

	everything := func(role string) grantSpec { return grantSpec{role: role, scopeKind: "all"} }
	atSite := func(role string) grantSpec { return grantSpec{role: role, scopeKind: "location", scopeID: site} }
	nothing := func(sharedListWrite) bool { return false }
	people := []struct {
		name   string
		grants []grantSpec
		may    func(sharedListWrite) bool
	}{
		{"admin of one location", []grantSpec{atSite("admin")}, nothing},
		{"operator of one location", []grantSpec{atSite("operator")}, nothing},
		{"two grants, the right only at one location", []grantSpec{everything("fleet-hands"), atSite("admin")}, nothing},
		{"admin of everything", []grantSpec{everything("admin")}, func(sharedListWrite) bool { return true }},
		{"operator of everything", []grantSpec{everything("operator")}, func(w sharedListWrite) bool {
			// How long a type's data is kept is a platform change, not a list's.
			return w.platform == "" && slices.Contains(operatorListWrites, w.perm)
		}},
	}

	writes := sharedListWrites(t, gw)
	covered := map[string]bool{}
	for _, w := range writes {
		resource, _, _ := strings.Cut(w.perm, ":")
		covered[resource] = true
	}
	for _, r := range sharedListResources {
		if !covered[r] {
			t.Errorf("no write route asks for %s: the list is no longer covered", r)
		}
	}
	for i, p := range people {
		tok := setupScopedUser(t, ctx, dsn, fmt.Sprintf("person-%d", i), p.grants...)
		type try struct {
			w    sharedListWrite
			path string
			body any
		}
		// Every refused request is made ready first, so one pair of checksums
		// around them all proves that none wrote.
		var refused []try
		for _, w := range writes {
			if !p.may(w) {
				path, body, _ := f.request(w)
				refused = append(refused, try{w, path, body})
			}
		}
		before := tableDigests(t, ctx, dsn)
		for _, r := range refused {
			t.Run(p.name+"/"+r.w.id+"/"+r.w.perm, func(t *testing.T) {
				f.t, f.c.t = t, t
				code, out := f.c.send(tok, r.w.method, r.path, r.body)
				want := r.w.perm + " from a grant over the whole install"
				if r.w.platform != "" && code == http.StatusForbidden && strings.Contains(string(out), r.w.platform+" from a grant over the whole install") {
					want = "" // the list right was there, and the platform one was not
				}
				if r.w.perm == r.w.conditional && strings.Contains(string(out), r.w.alternate+" from a grant over the whole install") {
					want = "" // refused by the route's own gate, before the point is read
				}
				if code != http.StatusForbidden || !strings.Contains(string(out), want) {
					t.Errorf("%s %s = %d %s, want a 403 naming %q", r.w.method, r.path, code, out, want)
				}
			})
		}
		f.t, f.c.t = t, t
		for table, sum := range tableDigests(t, ctx, dsn) {
			if sum != before[table] {
				t.Errorf("%s: a refused write changed %s", p.name, table)
			}
		}
		for _, w := range writes {
			if !p.may(w) {
				continue
			}
			t.Run(p.name+"/"+w.id+"/"+w.perm, func(t *testing.T) {
				f.t, f.c.t = t, t
				path, body, known := f.request(w)
				code, out := f.c.send(tok, w.method, path, body)
				if code == http.StatusForbidden || code >= 500 || (known && code/100 != 2) {
					t.Fatalf("%s %s = %d, want it allowed (body %s)", w.method, path, code, out)
				}
			})
		}
		f.t, f.c.t = t, t
	}
}

// TestARuleOnOneComponentOrSystemNeedsOnlyThatScope is the other side of the
// binding routes: a rule on a product or a standard changes a shared list, and the
// same route on one component or system does not. A person whose grant covers just
// that component or system still sets, changes and removes a rule there.
func TestARuleOnOneComponentOrSystemNeedsOnlyThatScope(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f, _, dsn, _ := newListFixture(t, nil)
	c := f.c
	component := createdID(t, c.do(f.owner, http.MethodPost, "/components", map[string]any{"name": "probe", "product": "thermometer", "location": "ceres"}, http.StatusCreated))
	system := createdID(t, c.do(f.owner, http.MethodPost, "/systems", map[string]any{"name": "lab", "standard_id": "sensor-room", "location": "ceres"}, http.StatusCreated))
	c.do(f.owner, http.MethodPost, "/endpoints", map[string]any{"component": "probe", "transport": "icmp", "params": map[string]any{"target": "127.0.0.1"}}, http.StatusCreated)

	for _, tc := range []struct{ collection, role, kind, id, name, shared string }{
		{"event-rules", "admin", "component", component, "probe", "product:update"},
		{"event-rules", "operator", "component", component, "probe", "product:update"},
		{"calc-rules", "admin", "component", component, "probe", "product:update"},
		{"calc-rules", "operator", "component", component, "probe", "product:update"},
		{"system-event-rules", "admin", "system", system, "lab", "standard:update"},
		{"system-event-rules", "deploy", "system", system, "lab", "standard:update"},
		{"system-calc-rules", "admin", "system", system, "lab", "standard:update"},
		{"system-calc-rules", "deploy", "system", system, "lab", "standard:update"},
	} {
		t.Run(tc.collection+"/"+tc.role, func(t *testing.T) {
			f.t, c.t = t, t
			tok := setupScopedUser(t, ctx, dsn, tc.collection+"-"+tc.role, grantSpec{role: tc.role, scopeKind: tc.kind, scopeID: tc.id})
			row, _ := f.row(tc.collection)
			c.do(f.owner, http.MethodPost, "/"+tc.collection, row, http.StatusCreated)
			bindings := "/" + tc.collection + "/local/" + row["name"].(string) + "/bindings"

			body := c.do(tok, http.MethodPost, bindings, point(tc.collection, ""), http.StatusForbidden)
			if !strings.Contains(string(body), tc.shared+" from a grant over the whole install") {
				t.Errorf("refusal = %s, want it to name %s", body, tc.shared)
			}
			c.do(tok, http.MethodPost, bindings, map[string]any{tc.kind: tc.name}, http.StatusCreated)
			c.do(tok, http.MethodPatch, bindings+"/"+tc.kind+":"+tc.name, map[string]any{"enabled": false}, http.StatusOK)
			c.do(tok, http.MethodDelete, bindings+"/"+tc.kind+":"+tc.name, nil, http.StatusNoContent)
		})
	}
}

// TestALocationBuildsFromTheSharedLists proves the lists stay usable from one
// location: a person whose role covers it creates a system from a standard, a
// component for its slot, a component from a product and an endpoint, and not one
// shared row changes on the way.
func TestALocationBuildsFromTheSharedLists(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f, _, dsn, site := newListFixture(t, nil)
	c := f.c
	c.do(f.owner, http.MethodPatch, "/standards/local/sensor-room/slots/sensor", map[string]any{"pinned_products": []string{"thermometer"}}, http.StatusOK)
	c.do(f.owner, http.MethodPost, "/tags", map[string]any{"name": "environment"}, http.StatusCreated)
	lists := func() map[string]string {
		out := map[string]string{}
		for table, sum := range tableDigests(t, ctx, dsn) {
			for _, prefix := range sharedListTables {
				// A tag's value on a component, a system or a location is its own.
				if table != "tag_binding" && (table == prefix || strings.HasPrefix(table, prefix+"_")) {
					out[table] = sum
				}
			}
		}
		if len(out) < 20 {
			t.Fatalf("found %d list tables: the check would prove little", len(out))
		}
		return out
	}
	for _, role := range []string{"admin", "deploy"} {
		t.Run(role, func(t *testing.T) {
			c.t = t
			tok := setupScopedUser(t, ctx, dsn, "builder-"+role, grantSpec{role: role, scopeKind: "location", scopeID: site})
			before := lists()
			var made slotsCreatedSystem
			if err := json.Unmarshal(c.do(tok, http.MethodPost, "/systems", map[string]any{
				"name": role + "-room", "standard_id": "sensor-room", "system_type_id": "meeting", "location": "ceres",
				"slots": map[string]any{"sensor": map[string]any{"product": "thermometer"}},
			}, http.StatusCreated), &made); err != nil {
				t.Fatal(err)
			}
			if len(made.Components) != 1 {
				t.Fatalf("created %+v, want a component in its slot", made)
			}
			c.do(tok, http.MethodPost, "/systems:batchCreate", map[string]any{"requests": []map[string]any{
				{"name": role + "-batch", "standard_id": "sensor-room", "location": "ceres", "slots": map[string]any{"sensor": map[string]any{"product": "thermometer"}}},
			}}, http.StatusCreated)
			c.do(tok, http.MethodPost, "/components", map[string]any{"name": role + "-probe", "product": "thermometer", "location": "ceres"}, http.StatusCreated)
			c.do(tok, http.MethodPost, "/components:batchCreate", map[string]any{"requests": []map[string]any{{"name": role + "-spare", "product": "thermometer", "location": "ceres"}}}, http.StatusCreated)
			c.do(tok, http.MethodPost, "/endpoints", map[string]any{"component": role + "-probe", "transport": "icmp", "params": map[string]any{"target": "127.0.0.1"}}, http.StatusCreated)
			// Only the key is shared: a location sets its own value.
			c.do(tok, http.MethodPost, "/locations/ceres:setTag", map[string]any{"key": "environment", "value": role}, http.StatusOK)
			for table, sum := range lists() {
				if sum != before[table] {
					t.Errorf("building a room as %s changed the shared table %s", role, table)
				}
			}
		})
	}
}

// sharedListTables hold the shared lists and what is kept under them. Each names
// the tables that start with it too (product covers product_property).
var sharedListTables = []string{
	"vendor", "product", "driver", "standard",
	"component_type", "system_type", "location_type",
	"property_type", "metric_type", "event_type", "command_type", "notification_type",
	"tag", "severity_level", "dashboard", "schedule", "system_slot", "slot_choice", "choice_alternate",
	"component_event_rule_binding", "system_event_rule_binding", "component_calc_rule_binding", "system_calc_rule_binding",
}
