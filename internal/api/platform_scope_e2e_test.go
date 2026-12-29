package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// specRoute is one route as the generated spec publishes it, so a test over
// routes covers a new one without a list to keep.
type specRoute struct {
	id, method, path string
	params           []string
	body             map[string]any // a body sampled from its schema, nil when it takes none
	// The four permission stamps, empty where the route has none.
	own, platform, conditional, alternate string
}

// platformWrite is one route that changes something for the whole install.
type platformWrite struct {
	specRoute
	perm string // the platform permission it asks for
}

// specRoutes reads every route from the generated spec, in name order.
func specRoutes(t *testing.T, gw storage.Gateway) []specRoute {
	t.Helper()
	raw, err := api.OpenAPIJSON(gw)
	if err != nil {
		t.Fatalf("openapi: %v", err)
	}
	var doc struct {
		Paths map[string]map[string]struct {
			OperationID string `json:"operationId"`
			Parameters  []struct {
				Name string `json:"name"`
				In   string `json:"in"`
			} `json:"parameters"`
			RequestBody struct {
				Content map[string]struct {
					Schema map[string]any `json:"schema"`
				} `json:"content"`
			} `json:"requestBody"`
			Permission            string `json:"x-omniglass-permission"`
			PlatformPermission    string `json:"x-omniglass-platform-permission"`
			ConditionalPermission string `json:"x-omniglass-conditional-permission"`
			AlternatePermission   string `json:"x-omniglass-alternate-permission"`
		} `json:"paths"`
		Components struct {
			Schemas map[string]map[string]any `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse openapi: %v", err)
	}
	var out []specRoute
	for path, methods := range doc.Paths {
		for method, op := range methods {
			r := specRoute{id: op.OperationID, method: strings.ToUpper(method), path: path,
				own: op.Permission, platform: op.PlatformPermission, conditional: op.ConditionalPermission, alternate: op.AlternatePermission}
			for _, p := range op.Parameters {
				if p.In == "path" {
					r.params = append(r.params, p.Name)
				}
			}
			for _, c := range op.RequestBody.Content {
				r.body, _ = sampleValue(doc.Components.Schemas, c.Schema).(map[string]any)
				if r.body == nil {
					r.body = map[string]any{}
				}
			}
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].id < out[j].id })
	return out
}

// platformWrites lists every route whose stamps ask for a platform right that is
// not a read: as its second permission, or as the route's own.
func platformWrites(t *testing.T, gw storage.Gateway) []platformWrite {
	t.Helper()
	isWrite := func(perm string) bool {
		return strings.HasPrefix(perm, "platform:") && perm != "platform:read"
	}
	var out []platformWrite
	for _, r := range specRoutes(t, gw) {
		// The two stamps a platform write must not use: neither runs the
		// whole-install rule for a platform right.
		if isWrite(r.conditional) || isWrite(r.alternate) || (r.alternate != "" && isWrite(r.own)) {
			t.Errorf("%s asks for a platform write with conditionalGated or gatedEither: declare it with platformGated, or as the route's own permission with gated", r.id)
		}
		perm := r.platform
		if perm == "" {
			perm = r.own
		}
		if isWrite(perm) {
			out = append(out, platformWrite{specRoute: r, perm: perm})
		}
	}
	return out
}

// sampleValue builds the smallest value a schema accepts: an object's required
// fields, an enum's platform choice where it has one, else its first.
func sampleValue(schemas map[string]map[string]any, s map[string]any) any {
	if ref, ok := s["$ref"].(string); ok {
		return sampleValue(schemas, schemas[strings.TrimPrefix(ref, "#/components/schemas/")])
	}
	if enum, ok := s["enum"].([]any); ok && len(enum) > 0 {
		for _, e := range enum {
			if e == "platform" {
				return e
			}
		}
		return enum[0]
	}
	kind, _ := s["type"].(string)
	if kinds, ok := s["type"].([]any); ok && len(kinds) > 0 {
		kind, _ = kinds[0].(string)
	}
	switch kind {
	case "object":
		out := map[string]any{}
		props, _ := s["properties"].(map[string]any)
		required, _ := s["required"].([]any)
		for _, r := range required {
			name, _ := r.(string)
			prop, _ := props[name].(map[string]any)
			out[name] = sampleValue(schemas, prop)
		}
		return out
	case "array":
		return []any{}
	case "integer", "number":
		if least, ok := s["minimum"].(float64); ok {
			return least
		}
		return 1
	case "boolean":
		return true
	}
	return "sample"
}

// platformFixture makes the rows a platform write acts on and shapes a request
// that would succeed for a person allowed to make it.
type platformFixture struct {
	t     *testing.T
	c     *apiClient
	owner string
	n     int
}

// request returns the path and body for one try at w, with any row it needs
// made fresh by the owner. known says the request is written out here, so an
// allowed person must get a 2xx; a route it does not know gets sample values.
func (f *platformFixture) request(w platformWrite) (path string, body any, known bool) {
	f.t.Helper()
	f.n++
	name := fmt.Sprintf("row-%d", f.n)
	path = w.path
	for _, p := range w.params {
		switch p {
		case "secret":
			id := createdID(f.t, f.c.do(f.owner, http.MethodPost, "/secrets", secretReq(name, "platform", "", "public"), http.StatusCreated))
			path = strings.ReplaceAll(path, "{secret}", id)
		case "variable":
			id := createdID(f.t, f.c.do(f.owner, http.MethodPost, "/variables", varReq(name, "string", "platform", "", "x"), http.StatusCreated))
			path = strings.ReplaceAll(path, "{variable}", id)
		}
	}
	if w.body != nil {
		body = w.body
	}
	known = true
	switch w.id {
	case "create-secret":
		body = secretReq(name, "platform", "", "public")
	case "update-secret":
		body = secretFieldsReq("rotated")
	case "create-variable":
		body = varReq(name, "string", "platform", "", "x")
	case "update-variable":
		body = map[string]any{"value": "y"}
	case "patch-settings-namespace":
		path = "/settings/ui"
		body = map[string]any{"theme": "omniglass-light"}
	case "delete-settings-namespace":
		path = "/settings/ui"
	case "set-metric-type-retention":
		path = "/metric-types/builtin/tcp-connect-time:setRetention"
		body = map[string]any{"days": 30}
	case "set-property-type-retention":
		path = "/property-types/builtin/endpoint-reachable:setRetention"
		body = map[string]any{"days": 30}
	case "set-platform-tag":
		path = "/tags/environment:setPlatform"
		body = map[string]any{"value": "prod"}
	case "clear-platform-tag":
		path = "/tags/environment:clearPlatform"
		f.c.do(f.owner, http.MethodPost, "/tags/environment:setPlatform", map[string]any{"value": "old"}, http.StatusOK)
	case "set-platform-outpost-binding":
		body = map[string]any{"server_collects": true}
	case "delete-platform-outpost-binding":
		f.c.do(f.owner, http.MethodPut, "/platform/outpost-binding", map[string]any{"server_collects": true}, http.StatusOK)
	case "delete-secret", "delete-variable", "restore-settings-defaults":
	default:
		known = false
		for _, p := range w.params {
			path = strings.ReplaceAll(path, "{"+p+"}", "sample")
		}
	}
	return path, body, known
}

// tableDigests is a checksum of every table's rows, but for the tables a request
// touches just by signing in.
func tableDigests(t *testing.T, ctx context.Context, dsn string) map[string]string {
	t.Helper()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer conn.Close(ctx)
	rows, err := conn.Query(ctx, `select tablename from pg_tables where schemaname = 'public' and tablename <> 'credential' order by 1`)
	if err != nil {
		t.Fatalf("list tables: %v", err)
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatalf("list tables: %v", err)
	}
	if len(names) < 20 {
		t.Fatalf("found %d tables: the check would prove nothing", len(names))
	}
	out := make(map[string]string, len(names))
	for _, n := range names {
		var sum string
		q := `select md5(coalesce(string_agg(r::text, '|' order by r::text), '')) from ` + pgx.Identifier{n}.Sanitize() + ` r`
		if err := conn.QueryRow(ctx, q).Scan(&sum); err != nil {
			t.Fatalf("digest %s: %v", n, err)
		}
		out[n] = sum
	}
	return out
}

// TestPlatformWriteNeedsAWholeInstallGrant holds every route that asks for a
// platform right to one rule (#4209): the right counts only from a grant over
// everything. The routes come from the spec, so a new one that skips the check
// fails here. A refused person changes nothing, down to the audit trail.
func TestPlatformWriteNeedsAWholeInstallGrant(t *testing.T) {
	t.Parallel()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn, storage.WithSecretProvider(secret.NewStaticProvider(bytes.Repeat([]byte{0x7}, 32))))
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	// Everything a platform write takes but the platform right, for the person
	// whose two grants must not add up to one.
	insertRole(t, ctx, dsn, "no-platform", append(append([]string{}, fleetWriterPerms...), "metric_type:*", "property_type:*"))
	ownerTok := bootstrapOwnerTok(t, ctx, gw)

	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}
	site := createdID(t, c.do(ownerTok, http.MethodPost, "/locations", map[string]any{"name": "ceres", "location_type": "campus"}, http.StatusCreated))
	c.do(ownerTok, http.MethodPost, "/tags", map[string]any{"name": "environment"}, http.StatusCreated)

	f := &platformFixture{t: t, c: c, owner: ownerTok}

	everything := func(role string) grantSpec { return grantSpec{role: role, scopeKind: "all"} }
	atSite := func(role string) grantSpec { return grantSpec{role: role, scopeKind: "location", scopeID: site} }
	people := []struct {
		name    string
		grants  []grantSpec
		allowed bool
		// hidden says the person cannot read a platform secret or variable, so a
		// change to one answers the 404 a missing row gets.
		hidden bool
	}{
		{name: "admin of one location", grants: []grantSpec{atSite("admin")}, hidden: true},
		{name: "owner of one location", grants: []grantSpec{atSite("owner")}, hidden: true},
		{name: "two grants, the right only at one location", grants: []grantSpec{everything("no-platform"), atSite("admin")}},
		{name: "admin of everything", grants: []grantSpec{everything("admin")}, allowed: true},
		{name: "owner of everything", grants: []grantSpec{everything("owner")}, allowed: true},
	}

	writes := platformWrites(t, gw)
	if len(writes) < 10 {
		t.Fatalf("found %d platform writes in the spec: the test would prove little", len(writes))
	}
	for i, p := range people {
		tok := setupScopedUser(t, ctx, dsn, fmt.Sprintf("person-%d", i), p.grants...)
		for _, w := range writes {
			t.Run(p.name+"/"+w.id, func(t *testing.T) {
				path, body, known := f.request(w)
				if p.allowed {
					code, out := c.send(tok, w.method, path, body)
					if code == http.StatusForbidden || code >= 500 || (known && code/100 != 2) {
						t.Fatalf("%s %s = %d, want it allowed (body %s)", w.method, path, code, out)
					}
					return
				}
				before := tableDigests(t, ctx, dsn)
				code, out := c.send(tok, w.method, path, body)
				rowHidden := p.hidden && (strings.Contains(w.path, "{secret}") || strings.Contains(w.path, "{variable}"))
				switch {
				case rowHidden && code == http.StatusNotFound:
				case code != http.StatusForbidden:
					t.Errorf("%s %s = %d, want 403: %s counts only from a grant over the whole install (body %s)", w.method, path, code, w.perm, out)
				// A route on a shared list refuses its own permission first, by
				// the same rule (shared_list_scope_e2e_test.go).
				case !strings.Contains(string(out), "a grant over the whole install") || !(strings.Contains(string(out), w.perm) || strings.Contains(string(out), w.own)):
					t.Errorf("%s %s refusal = %s, want it to name %s and a grant over the whole install", w.method, path, out, w.perm)
				}
				for table, sum := range tableDigests(t, ctx, dsn) {
					if sum != before[table] {
						t.Errorf("a refused %s %s changed %s", w.method, path, table)
					}
				}
			})
		}
	}
}

// TestPlatformReadsKeepTheirScope pins that the write rule moved no read: a
// person holding platform:read at one location still sees the platform's own
// placement binding in the list.
func TestPlatformReadsKeepTheirScope(t *testing.T) {
	t.Parallel()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	ownerTok := bootstrapOwnerTok(t, ctx, gw)
	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}
	site := createdID(t, c.do(ownerTok, http.MethodPost, "/locations", map[string]any{"name": "ceres", "location_type": "campus"}, http.StatusCreated))
	c.do(ownerTok, http.MethodPut, "/platform/outpost-binding", map[string]any{"server_collects": true}, http.StatusOK)
	tok := setupScopedUser(t, ctx, dsn, "site-admin", grantSpec{role: "admin", scopeKind: "location", scopeID: site})
	if out := c.do(tok, http.MethodGet, "/outpost-bindings", nil, http.StatusOK); !strings.Contains(string(out), `"owner_kind":"platform"`) {
		t.Fatalf("bindings = %s, want the platform's among them", out)
	}
}

// TestPlatformRowNeedsTheResourceRightEverywhereToo covers the other half: the
// platform right over everything, and the variable or secret right only at one
// location. The refusal names the right that falls short.
func TestPlatformRowNeedsTheResourceRightEverywhereToo(t *testing.T) {
	t.Parallel()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn, storage.WithSecretProvider(secret.NewStaticProvider(bytes.Repeat([]byte{0x7}, 32))))
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	insertRole(t, ctx, dsn, "platform-only", []string{"platform:*", "variable:read", "secret:read"})
	ownerTok := bootstrapOwnerTok(t, ctx, gw)
	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}
	site := createdID(t, c.do(ownerTok, http.MethodPost, "/locations", map[string]any{"name": "ceres", "location_type": "campus"}, http.StatusCreated))
	variableID := createdID(t, c.do(ownerTok, http.MethodPost, "/variables", varReq("kept", "string", "platform", "", "x"), http.StatusCreated))
	secretID := createdID(t, c.do(ownerTok, http.MethodPost, "/secrets", secretReq("kept", "platform", "", "public"), http.StatusCreated))
	tok := setupScopedUser(t, ctx, dsn, "half",
		grantSpec{role: "platform-only", scopeKind: "all"},
		grantSpec{role: "admin", scopeKind: "location", scopeID: site})

	for _, tc := range []struct {
		perm, method, path string
		body               any
	}{
		{"variable:create", http.MethodPost, "/variables", varReq("new", "string", "platform", "", "x")},
		{"variable:update", http.MethodPatch, "/variables/" + variableID, map[string]any{"value": "y"}},
		{"variable:delete", http.MethodDelete, "/variables/" + variableID, nil},
		{"secret:create", http.MethodPost, "/secrets", secretReq("new", "platform", "", "public")},
		{"secret:update", http.MethodPatch, "/secrets/" + secretID, secretFieldsReq("rotated")},
		{"secret:delete", http.MethodDelete, "/secrets/" + secretID, nil},
	} {
		t.Run(tc.perm, func(t *testing.T) {
			before := tableDigests(t, ctx, dsn)
			code, out := c.send(tok, tc.method, tc.path, tc.body)
			if want := tc.perm + " from a grant over the whole install"; code != http.StatusForbidden || !strings.Contains(string(out), want) {
				t.Errorf("%s %s = %d %s, want a 403 naming %q", tc.method, tc.path, code, out, want)
			}
			for table, sum := range tableDigests(t, ctx, dsn) {
				if sum != before[table] {
					t.Errorf("a refused %s %s changed %s", tc.method, tc.path, table)
				}
			}
		})
	}
}
