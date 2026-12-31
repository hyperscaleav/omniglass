package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/sim/simhub"
)

// This file walks the one rule of ADR-4464 over every permission a route asks
// for: a role on a location, or on a system, does what it says to everything in
// that place, and nothing to anything elsewhere.

// placeKit is one location with a system, two components in it, and one of
// everything a component can own. Each probe gets a new one, so no probe sees
// what another changed. Ids, but for the location a create names.
type placeKit struct {
	n                                        int
	location, empty, system, component, bare string
	endpoint, task, alarm, failed, command   string
	secret, variable                         string
}

// placeProbe is one request that uses a permission on a kit. A read says what
// its answer holds when the caller may see it. past is part of a refusal that
// comes only after the check, for a route that needs a device to answer.
type placeProbe struct {
	do    func(k placeKit) (method, path string, body any)
	holds func(k placeKit) string
	past  string
}

func send(method, path string, body any) (string, string, any) { return method, path, body }

// placeProbes has one probe for each permission over something in a place.
// TestEveryPermissionFollowsWhereItsResourceSits fails for a permission with
// none, so a new one is held to the rule before it ships.
var placeProbes = map[string]placeProbe{
	"location:read": {do: func(k placeKit) (string, string, any) { return send("GET", "/locations/"+k.location, nil) }},
	"location:create": {do: func(k placeKit) (string, string, any) {
		return send("POST", "/locations", map[string]any{"name": fmt.Sprintf("new-%d", k.n), "location_type": "floor", "parent": k.location})
	}},
	"location:update": {do: func(k placeKit) (string, string, any) {
		return send("PATCH", "/locations/"+k.location, map[string]any{"label": "Changed"})
	}},
	"location:rename": {do: func(k placeKit) (string, string, any) {
		return send("POST", "/locations/"+k.location+":rename", map[string]any{"name": fmt.Sprintf("renamed-%d", k.n)})
	}},
	"location:move": {do: func(k placeKit) (string, string, any) {
		return send("POST", "/locations/"+k.empty+":move", map[string]any{"parent": k.location})
	}},
	"location:delete": {do: func(k placeKit) (string, string, any) { return send("DELETE", "/locations/"+k.empty, nil) }},

	"system:read": {do: func(k placeKit) (string, string, any) { return send("GET", "/systems/"+k.system, nil) }},
	"system:create": {do: func(k placeKit) (string, string, any) {
		return send("POST", "/systems", map[string]any{"name": fmt.Sprintf("new-%d", k.n), "location": k.location})
	}},
	"system:update": {do: func(k placeKit) (string, string, any) {
		return send("PATCH", "/systems/"+k.system, map[string]any{"label": "Changed"})
	}},
	"system:rename": {do: func(k placeKit) (string, string, any) {
		return send("POST", "/systems/"+k.system+":rename", map[string]any{"name": fmt.Sprintf("renamed-%d", k.n)})
	}},
	"system:move": {do: func(k placeKit) (string, string, any) {
		return send("POST", "/systems/"+k.system+":move", map[string]any{"location": k.empty})
	}},
	"system:delete": {do: func(k placeKit) (string, string, any) { return send("DELETE", "/systems/"+k.system, nil) }},

	"component:read": {do: func(k placeKit) (string, string, any) { return send("GET", "/components/"+k.component, nil) }},
	"component:create": {do: func(k placeKit) (string, string, any) {
		return send("POST", "/components", map[string]any{"name": fmt.Sprintf("new-%d", k.n), "product": "generic-device", "parent": k.component})
	}},
	"component:update": {do: func(k placeKit) (string, string, any) {
		return send("PATCH", "/components/"+k.component, map[string]any{"label": "Changed"})
	}},
	"component:rename": {do: func(k placeKit) (string, string, any) {
		return send("POST", "/components/"+k.component+":rename", map[string]any{"name": fmt.Sprintf("renamed-%d", k.n)})
	}},
	"component:move": {do: func(k placeKit) (string, string, any) {
		return send("POST", "/components/"+k.bare+":move", map[string]any{"parent": k.component})
	}},
	"component:delete": {do: func(k placeKit) (string, string, any) { return send("DELETE", "/components/"+k.bare, nil) }},

	"endpoint:read": {do: func(k placeKit) (string, string, any) { return send("GET", "/endpoints/"+k.endpoint, nil) }},
	"endpoint:create": {do: func(k placeKit) (string, string, any) {
		return send("POST", "/endpoints", map[string]any{"transport": "icmp", "component": k.component, "params": map[string]any{"target": "192.0.2.9"}})
	}},
	"endpoint:update": {do: func(k placeKit) (string, string, any) {
		return send("PATCH", "/endpoints/"+k.endpoint, map[string]any{"params": map[string]any{"target": "192.0.2.8:23"}})
	}},
	"endpoint:retry": {do: func(k placeKit) (string, string, any) { return send("POST", "/endpoints/"+k.endpoint+":retry", nil) }},
	"endpoint:run": {do: func(k placeKit) (string, string, any) {
		return send("POST", "/endpoints/"+k.endpoint+"/polls/identity:run", nil)
	}, past: "has no driver attached"},
	"endpoint:delete": {do: func(k placeKit) (string, string, any) { return send("DELETE", "/endpoints/"+k.endpoint, nil) }},
	"task:read":       {do: func(k placeKit) (string, string, any) { return send("GET", "/tasks/"+k.task, nil) }},

	"alarm:read": {do: func(k placeKit) (string, string, any) {
		return send("GET", "/components/"+k.component+"/alarms/"+k.alarm+":timeline", nil)
	}},
	"alarm:acknowledge": {do: func(k placeKit) (string, string, any) {
		return send("POST", "/components/"+k.component+"/alarms/"+k.alarm+":acknowledge", nil)
	}},
	"alarm:snooze": {do: func(k placeKit) (string, string, any) {
		return send("POST", "/components/"+k.component+"/alarms/"+k.alarm+":snooze", map[string]any{"duration": "1h"})
	}},
	"notification:read":  {do: func(k placeKit) (string, string, any) { return send("GET", "/notifications/"+k.failed, nil) }},
	"notification:retry": {do: func(k placeKit) (string, string, any) { return send("POST", "/notifications/"+k.failed+":retry", nil) }},

	"command:read": {do: func(k placeKit) (string, string, any) {
		return send("GET", "/components/"+k.component+"/commands", nil)
	}, holds: func(k placeKit) string { return k.command }},
	"command:issue": {do: func(k placeKit) (string, string, any) {
		return send("POST", "/components/"+k.component+"/commands:issue", map[string]any{"command_type": "reboot"})
	}},
	"simulation:read": {do: func(k placeKit) (string, string, any) {
		return send("GET", "/components/"+k.component+"/impairment", nil)
	}},
	"simulation:update": {do: func(k placeKit) (string, string, any) {
		return send("PUT", "/components/"+k.component+"/impairment", map[string]any{"unplugged": true})
	}},
	"telemetry:push": {do: func(k placeKit) (string, string, any) {
		return send("POST", "/telemetry:push", map[string]any{"owner": map[string]any{"kind": "component", "ref": k.component},
			"metrics": []map[string]any{{"name": "room-temperature", "value": 21.5}}})
	}},

	"secret:read": {do: func(k placeKit) (string, string, any) { return send("GET", "/secrets", nil) }, holds: func(k placeKit) string { return k.secret }},
	"secret:create": {do: func(k placeKit) (string, string, any) {
		return send("POST", "/secrets", secretOn(k.component, fmt.Sprintf("new-%d", k.n)))
	}},
	"secret:update": {do: func(k placeKit) (string, string, any) {
		return send("PATCH", "/secrets/"+k.secret, map[string]any{"fields": map[string]any{"community": "changed"}})
	}},
	"secret:reveal": {do: func(k placeKit) (string, string, any) { return send("POST", "/secrets/"+k.secret+":reveal", nil) }},
	"secret:bind": {do: func(k placeKit) (string, string, any) {
		return send("POST", "/endpoints", map[string]any{"driver": "snmp-generic", "component": k.component,
			"inputs": map[string]any{"host": "192.0.2.9", "community": fmt.Sprintf("secret-%d", k.n)}})
	}},
	"secret:delete": {do: func(k placeKit) (string, string, any) { return send("DELETE", "/secrets/"+k.secret, nil) }},
	"variable:read": {do: func(k placeKit) (string, string, any) { return send("GET", "/variables", nil) }, holds: func(k placeKit) string { return k.variable }},
	"variable:create": {do: func(k placeKit) (string, string, any) {
		return send("POST", "/variables", variableOn(k.component, fmt.Sprintf("new-%d", k.n)))
	}},
	"variable:update": {do: func(k placeKit) (string, string, any) {
		return send("PATCH", "/variables/"+k.variable, map[string]any{"value": 7})
	}},
	"variable:delete": {do: func(k placeKit) (string, string, any) { return send("DELETE", "/variables/"+k.variable, nil) }},
}

// notOverAPlace are the permissions on a tier that no row in a place answers for.
var notOverAPlace = map[string]string{
	"notification:subscribe": "a person's own subscriptions: a rule of theirs tells them only about what they can read",
}

func secretOn(component, name string) map[string]any {
	return map[string]any{"name": name, "secret_type": "snmp-community", "owner_kind": "component", "owner": component, "fields": map[string]any{"community": "public"}}
}

func variableOn(component, name string) map[string]any {
	return map[string]any{"name": name, "value_type": "int", "owner_kind": "component", "owner": component, "value": 5}
}

// placeRule is the fleet the walk runs on.
type placeRule struct {
	t     *testing.T
	c     *apiClient
	ctx   context.Context
	dsn   string
	conn  *pgx.Conn
	owner string
	here  string // a campus the person's role is on
	there string // a campus it is not on
	n     int
}

func newPlaceRule(t *testing.T) *placeRule {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	dsn, ctx := labSeededDSN(t), context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	insertRole(t, ctx, dsn, "everything", []string{">"})
	for perm := range placeProbes {
		insertRole(t, ctx, dsn, roleWithout(perm), withoutPermission(perm))
	}
	gw, err := storage.NewPG(ctx, dsn, storage.WithSecretProvider(secret.NewStaticProvider(bytes.Repeat([]byte{0x7}, 32))))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	srv := httptest.NewServer(api.NewHandler(gw, api.WithTelemetryPublisher(discardPublisher{}), api.WithOutpostRunner(noOutpost{}), api.WithSimHub(&fakeHub{Registry: simhub.New()})))
	t.Cleanup(srv.Close)
	r := &placeRule{t: t, c: &apiClient{t: t, ctx: ctx, base: srv.URL}, ctx: ctx, dsn: dsn, conn: conn,
		owner: userWithGrants(t, ctx, dsn, "owner-all", []grant{{role: "owner", scopeKind: "all"}})}
	r.here = r.create("/locations", map[string]any{"name": "here", "location_type": "campus"})
	r.there = r.create("/locations", map[string]any{"name": "there", "location_type": "campus"})
	return r
}

// noOutpost is a bus with no outpost on it.
type noOutpost struct{}

func (noOutpost) RunPreview(context.Context, string, []storage.WorklistTask, []string, time.Duration) (collection.RunReply, error) {
	return collection.RunReply{}, collection.ErrOutpostAbsent
}

func (noOutpost) RunTaskNow(context.Context, string, string, time.Duration) (collection.RunReply, error) {
	return collection.RunReply{}, collection.ErrOutpostAbsent
}

func roleWithout(perm string) string { return "no-" + strings.ReplaceAll(perm, ":", "-") }

// withoutPermission is every probed permission but perm. Holding any action on
// something implies reading it, so a role that may not read it holds none.
func withoutPermission(perm string) []string {
	resource, action, _ := strings.Cut(perm, ":")
	var out []string
	for p := range placeProbes {
		if p != perm && !(action == "read" && strings.HasPrefix(p, resource+":")) {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out
}

func (r *placeRule) create(path string, body map[string]any) string {
	r.t.Helper()
	return createdID(r.t, r.c.do(r.owner, http.MethodPost, path, body, http.StatusCreated))
}

func (r *placeRule) row(sql string, args ...any) string {
	r.t.Helper()
	var id string
	if err := r.conn.QueryRow(r.ctx, sql+" returning id::text", args...).Scan(&id); err != nil {
		r.t.Fatalf("%s: %v", sql, err)
	}
	return id
}

// kit makes a building under campus and everything in it. With a system given,
// the components join that one instead of the building's own.
func (r *placeRule) kit(campus, system string) placeKit {
	r.t.Helper()
	r.n++
	k := placeKit{n: r.n}
	name := func(s string) string { return fmt.Sprintf("%s-%d", s, r.n) }
	k.location = r.create("/locations", map[string]any{"name": name("building"), "location_type": "building", "parent": campus})
	k.empty = r.create("/locations", map[string]any{"name": name("floor"), "location_type": "floor", "parent": campus})
	k.system = system
	if system == "" {
		k.system = r.create("/systems", map[string]any{"name": name("system"), "location": k.location})
	}
	for _, c := range []struct {
		into *string
		name string
	}{{&k.component, "component"}, {&k.bare, "bare"}} {
		*c.into = r.create("/components", map[string]any{"name": name(c.name), "product": "generic-device", "location": k.location, "system": k.system})
	}
	k.endpoint = r.create("/endpoints", map[string]any{"transport": "telnet", "component": k.component, "params": map[string]any{"target": "192.0.2.9:23"}})
	k.secret = r.create("/secrets", secretOn(k.component, name("secret")))
	k.variable = r.create("/variables", variableOn(k.component, name("variable")))
	k.task = r.row(`insert into task (id, mode, endpoint_id, spec) values ($1, 'poll', $2::uuid, '{}'::jsonb)`, name("task"), k.endpoint)
	k.alarm = r.row(`insert into alarm (owner_kind, component_id, severity, message, dedup_key) values ('component', $1::uuid, 'high', 'down', 'down')`, k.component)
	k.failed = r.row(`insert into notification (alarm_id, component_id, transition, rule_name, type_name, target_name, status, subject, text, attempts)
		values ($1::uuid, $2::uuid, 'raised', 'page', 'webhook', 'on-call', 'failed', 'down', 'down', 1)`, k.alarm, k.component)
	k.command = r.row(`insert into command (owner_kind, component_id, command_type_id) select 'component', $1::uuid, id from command_type where name = 'reboot'`, k.component)
	return k
}

// may reports whether tok is let through the permission's check on k.
func (r *placeRule) may(tok, perm string, k placeKit) (bool, string) {
	r.t.Helper()
	p := placeProbes[perm]
	method, path, body := p.do(k)
	code, raw := r.c.send(tok, method, path, body)
	said := fmt.Sprintf("%s %s = %d %.300s", method, path, code, raw)
	if code >= 500 {
		r.t.Errorf("%s: %s", perm, said)
	}
	if p.holds != nil {
		return code < 300 && strings.Contains(string(raw), p.holds(k)), said
	}
	return code < 300 || (p.past != "" && strings.Contains(string(raw), p.past)), said
}

// tieredPermissions is every permission a live route asks for over a resource
// that sits in a place, read from the API's own description of itself.
func tieredPermissions(t *testing.T, r *placeRule) []string {
	t.Helper()
	_, raw := r.c.send(r.owner, http.MethodGet, "/openapi.json", nil)
	var doc struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil || len(doc.Paths) == 0 {
		t.Fatalf("read the API's description: %v (%d paths)", err, len(doc.Paths))
	}
	found := map[string]bool{}
	for _, ops := range doc.Paths {
		for _, op := range ops {
			var stamps map[string]any
			if json.Unmarshal(op, &stamps) != nil {
				continue
			}
			for _, stamp := range []string{"x-omniglass-permission", "x-omniglass-conditional-permission"} {
				perm, _ := stamps[stamp].(string)
				if resource, _, _ := strings.Cut(perm, ":"); perm != "" && !scope.FleetWide(resource) {
					found[perm] = true
				}
			}
		}
	}
	return slices.Sorted(maps.Keys(found))
}

// One rule for every resource and every action (ADR-4464). For each permission
// any route asks for, somebody whose role is on one location may use it on what
// is there and not on the same thing elsewhere, and somebody whose role there
// lacks that one permission may not. The same for a role on one system over the
// components in it, though they stand at a location the person has no role on.
func TestEveryPermissionFollowsWhereItsResourceSits(t *testing.T) {
	t.Parallel()
	r := newPlaceRule(t)
	perms := tieredPermissions(t, r)
	for _, perm := range perms {
		if _, ok := placeProbes[perm]; !ok && notOverAPlace[perm] == "" {
			t.Errorf("%s: a route asks for it and no probe here holds it to the rule. Add one to placeProbes", perm)
		}
	}
	for perm := range placeProbes {
		if !slices.Contains(perms, perm) {
			t.Errorf("%s: no route asks for it. Take its probe out", perm)
		}
	}
	mine := r.create("/systems", map[string]any{"name": "mine", "location": r.there})
	theirs := r.create("/systems", map[string]any{"name": "theirs", "location": r.there})
	onLocation := userWithGrants(t, r.ctx, r.dsn, "on-location", []grant{{role: "everything", scopeKind: "location", scopeID: r.here}})
	onSystem := userWithGrants(t, r.ctx, r.dsn, "on-system", []grant{{role: "everything", scopeKind: "system", scopeID: mine}})
	for _, perm := range slices.Sorted(maps.Keys(placeProbes)) {
		if ok, said := r.may(onLocation, perm, r.kit(r.here, "")); !ok {
			t.Errorf("%s: a role on the location is refused there: %s", perm, said)
		}
		if ok, said := r.may(onLocation, perm, r.kit(r.there, "")); ok {
			t.Errorf("%s: a role on the location works elsewhere: %s", perm, said)
		}
		lacking := userWithGrants(t, r.ctx, r.dsn, "lacks-"+roleWithout(perm), []grant{{role: roleWithout(perm), scopeKind: "location", scopeID: r.here}})
		if ok, said := r.may(lacking, perm, r.kit(r.here, "")); ok {
			t.Errorf("%s: a role without it is let through at its own location: %s", perm, said)
		}
		resource, _, _ := strings.Cut(perm, ":")
		if !scope.Covers(resource, "component") {
			continue
		}
		if ok, said := r.may(onSystem, perm, r.kit(r.there, mine)); !ok {
			t.Errorf("%s: a role on the system is refused on a component in it: %s", perm, said)
		}
		if ok, said := r.may(onSystem, perm, r.kit(r.there, theirs)); ok {
			t.Errorf("%s: a role on the system works on a component of another: %s", perm, said)
		}
	}
}
