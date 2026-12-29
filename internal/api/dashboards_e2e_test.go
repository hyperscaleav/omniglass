package api_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"gopkg.in/yaml.v3"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// dashboardYAML is one whole dashboard as a person would write it.
const dashboardYAML = `
schema_version: 1
name: system-health
label: System health
description: What one system is doing
template_ref: {name: system-health, version: "3"}
variables:
  - name: system
    label: System
    kind: system
    filter: {system_type: meeting}
    default: [hq-boardroom]
widgets:
  - id: temperature
    type: metric-chart
    label: Temperature
    grid: {x: 0, y: 0, w: 12, h: 6}
    binding:
      primitive: metric
      kind: component
      filter: {system: hq-boardroom}
      keys: [room-temperature]
      from: 2026-12-01T00:00:00Z
      step_seconds: 300
    options: {threshold: 26.5, show: yes, colors: {high: red}}
  - id: events
    type: event-list
    grid: {x: 12, y: 0, w: 12, h: 6}
    stack_order: 1
    variable: system
    binding: {primitive: event, kind: system}
  - id: note
    type: text
    grid: {x: 0, y: 6, w: 24, h: 2}
    options: {text: "Call the desk on 1234"}
`

type dashboardWire struct {
	ID            string           `json:"id"`
	Namespace     string           `json:"namespace"`
	Name          string           `json:"name"`
	Label         string           `json:"label"`
	Description   string           `json:"description"`
	SchemaVersion int              `json:"schema_version"`
	Revision      int              `json:"revision"`
	TemplateRef   map[string]any   `json:"template_ref"`
	Variables     []map[string]any `json:"variables"`
	Widgets       []map[string]any `json:"widgets"`
	Official      bool             `json:"official"`
}

type problemWire struct {
	Detail string `json:"detail"`
	Errors []struct {
		Location string `json:"location"`
		Message  string `json:"message"`
	} `json:"errors"`
}

func (p problemWire) at(location string) string {
	for _, e := range p.Errors {
		if e.Location == location {
			return e.Message
		}
	}
	return ""
}

type dashboardFixture struct {
	*apiClient
	dsn, owner, base string
}

func newDashboardFixture(t *testing.T) *dashboardFixture {
	t.Helper()
	ctx := t.Context()
	dsn := seededDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	srv := httptest.NewServer(api.NewHandler(gw))
	t.Cleanup(srv.Close)
	return &dashboardFixture{apiClient: &apiClient{t: t, ctx: ctx, base: srv.URL}, dsn: dsn, owner: bootstrapOwnerTok(t, ctx, gw), base: srv.URL}
}

// raw sends a body as it is, under its own content type, asking for an answer
// in any type: the response is JSON all the same.
func (f *dashboardFixture) raw(method, path, contentType, body string) (int, string, []byte) {
	f.t.Helper()
	req, err := http.NewRequestWithContext(f.ctx, method, f.base+"/api/v1"+path, strings.NewReader(body))
	if err != nil {
		f.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+f.owner)
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Accept", "application/yaml, */*")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header.Get("Content-Type"), out
}

func (f *dashboardFixture) refused(method, path string, body any, want int) problemWire {
	f.t.Helper()
	status, out := f.send(f.owner, method, path, body)
	var p problemWire
	if err := json.Unmarshal(out, &p); err != nil || status != want {
		f.t.Fatalf("%s %s = %d %s, want %d", method, path, status, out, want)
	}
	return p
}

func decodeDashboard(t *testing.T, raw []byte) dashboardWire {
	t.Helper()
	var d dashboardWire
	if err := json.Unmarshal(raw, &d); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return d
}

// A dashboard written as YAML and the same one written as JSON are stored as
// the same document, answered as JSON, and read back as they were written.
func TestDashboardYAMLAndJSONAreTheSameDocument(t *testing.T) {
	t.Parallel()
	f := newDashboardFixture(t)
	status, ct, out := f.raw(http.MethodPost, "/dashboards", "application/yaml; charset=utf-8", dashboardYAML)
	if status != http.StatusCreated || !strings.Contains(ct, "application/json") {
		t.Fatalf("create from YAML = %d %s %s, want a 201 in JSON", status, ct, out)
	}
	fromYAML := decodeDashboard(t, out)
	if fromYAML.Namespace != "local" || fromYAML.Official || len(fromYAML.Variables) != 1 || len(fromYAML.Widgets) != 3 {
		t.Fatalf("created %+v", fromYAML)
	}
	grid, _ := fromYAML.Widgets[0]["grid"].(map[string]any)
	if grid["y"] != 0.0 || grid["w"] != 12.0 {
		t.Fatalf("grid = %v: a YAML key named y is the letter, not true", grid)
	}

	var doc map[string]any
	if err := yaml.Unmarshal([]byte(dashboardYAML), &doc); err != nil {
		t.Fatal(err)
	}
	doc["name"] = "system-health-json"
	fromJSON := decodeDashboard(t, f.do(f.owner, http.MethodPost, "/dashboards", doc, http.StatusCreated))
	if !reflect.DeepEqual(fromYAML.Widgets, fromJSON.Widgets) || !reflect.DeepEqual(fromYAML.Variables, fromJSON.Variables) || !reflect.DeepEqual(fromYAML.TemplateRef, fromJSON.TemplateRef) {
		t.Fatalf("YAML and JSON differ:\n%+v\n%+v", fromYAML, fromJSON)
	}
	read := decodeDashboard(t, f.do(f.owner, http.MethodGet, "/dashboards/local/system-health", nil, http.StatusOK))
	if !reflect.DeepEqual(read, fromYAML) {
		t.Fatalf("read back:\n%+v\nwant\n%+v", read, fromYAML)
	}

	page, err := os.ReadFile("../../docs/src/content/docs/developer/architecture/dashboards.md")
	if err != nil {
		t.Fatal(err)
	}
	_, rest, _ := strings.Cut(string(page), "```yaml\n")
	example, _, _ := strings.Cut(rest, "```")
	f.do(f.owner, http.MethodDelete, "/dashboards/local/system-health", nil, http.StatusNoContent)
	if status, _, out := f.raw(http.MethodPost, "/dashboards", "application/yaml", example); status != http.StatusCreated {
		t.Errorf("the docs page's example = %d %s, want a 201", status, out)
	}

	for name, body := range map[string]string{
		"not YAML":      "a: [",
		"a key twice":   "schema_version: 1\nname: a\nname: b\n",
		"two documents": "schema_version: 1\nname: a\n---\nname: b\n",
		"a number key":  "schema_version: 1\nname: a\nwidgets: [{1: a}]\n",
		"not a number":  "schema_version: 1\nname: a\nwidgets: [{id: a, type: t, grid: {x: .nan, y: 0, w: 1, h: 1}}]\n",
	} {
		if status, _, out := f.raw(http.MethodPost, "/dashboards", "application/yaml", body); status != http.StatusBadRequest {
			t.Errorf("%s = %d %s, want a 400", name, status, out)
		}
	}
	if status, _, out := f.raw(http.MethodPost, "/vendors", "application/yaml", "name: acme\nlabel: Acme\n"); status != http.StatusUnsupportedMediaType {
		t.Errorf("YAML on a route that does not take it = %d %s, want a 415", status, out)
	}
}

// Text with a zero byte is refused by field, whichever way it was written, as
// on every other route.
func TestDashboardZeroByte(t *testing.T) {
	t.Parallel()
	f := newDashboardFixture(t)
	for ct, body := range map[string]string{
		"application/json": `{"schema_version":1,"name":"lobby","label":"a\u0000b"}`,
		"application/yaml": "schema_version: 1\nname: lobby\nlabel: \"a\\0b\"\n",
	} {
		status, _, out := f.raw(http.MethodPost, "/dashboards", ct, body)
		if status != http.StatusUnprocessableEntity || !strings.Contains(string(out), "body.label") {
			t.Errorf("%s: got %d %s, want 422 at body.label", ct, status, out)
		}
	}
}

// The five routes, and that a list names dashboards without their documents.
func TestDashboardCRUD(t *testing.T) {
	t.Parallel()
	f := newDashboardFixture(t)
	f.do(f.owner, http.MethodPost, "/dashboards", map[string]any{"schema_version": 1, "name": "empty"}, http.StatusCreated)
	f.do(f.owner, http.MethodPost, "/dashboards", map[string]any{"schema_version": 1, "name": "empty"}, http.StatusConflict)
	f.refused(http.MethodPost, "/dashboards", map[string]any{"schema_version": 1, "name": "x", "namespace": "builtin"}, http.StatusUnprocessableEntity)

	empty := decodeDashboard(t, f.do(f.owner, http.MethodGet, "/dashboards/local/empty", nil, http.StatusOK))
	if empty.Variables == nil || empty.Widgets == nil {
		t.Fatalf("an empty dashboard reads as %+v, want empty lists", empty)
	}

	var list struct {
		Dashboards []map[string]any `json:"dashboards"`
	}
	if err := json.Unmarshal(f.do(f.owner, http.MethodGet, "/dashboards", nil, http.StatusOK), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Dashboards) != 1 || list.Dashboards[0]["name"] != "empty" {
		t.Fatalf("list = %+v", list)
	}
	if _, ok := list.Dashboards[0]["widgets"]; ok {
		t.Fatalf("the list carries documents: %+v", list.Dashboards[0])
	}

	widget := map[string]any{"id": "a", "type": "text", "grid": map[string]any{"x": 0, "y": 0, "w": 1, "h": 1}}
	got := decodeDashboard(t, f.do(f.owner, http.MethodPatch, "/dashboards/local/empty", map[string]any{"label": "Full", "widgets": []any{widget}, "schema_version": 1, "revision": empty.Revision}, http.StatusOK))
	if got.Label != "Full" || len(got.Widgets) != 1 || got.SchemaVersion != 1 {
		t.Fatalf("patched to %+v", got)
	}
	got = decodeDashboard(t, f.do(f.owner, http.MethodPatch, "/dashboards/local/empty", map[string]any{"description": "d"}, http.StatusOK))
	if got.Label != "Full" || got.Description != "d" || len(got.Widgets) != 1 {
		t.Fatalf("a patch of one field changed another: %+v", got)
	}
	got = decodeDashboard(t, f.do(f.owner, http.MethodPatch, "/dashboards/local/empty", map[string]any{"widgets": []any{}, "label": "", "schema_version": 1, "revision": got.Revision}, http.StatusOK))
	if got.Label != "" || len(got.Widgets) != 0 {
		t.Fatalf("an empty list did not clear the widgets: %+v", got)
	}

	f.do(f.owner, http.MethodDelete, "/dashboards/local/empty", nil, http.StatusNoContent)
	f.do(f.owner, http.MethodGet, "/dashboards/local/empty", nil, http.StatusNotFound)
	f.do(f.owner, http.MethodPatch, "/dashboards/local/empty", map[string]any{"label": "x"}, http.StatusNotFound)
	f.do(f.owner, http.MethodDelete, "/dashboards/local/empty", nil, http.StatusNotFound)
}

// Every refusal says where the problem is, and those of one kind come at once:
// what the schema refuses first, then what only the server can check.
func TestDashboardRefusalsNameTheField(t *testing.T) {
	t.Parallel()
	f := newDashboardFixture(t)
	grid := map[string]any{"x": 0, "y": 0, "w": 6, "h": 4}

	p := f.refused(http.MethodPost, "/dashboards", map[string]any{"schema_version": 1, "name": "bad", "colour": "red", "widgets": []any{
		map[string]any{"id": "a", "type": "text", "grid": map[string]any{"x": 0, "y": -1, "w": 25, "h": 4}},
		map[string]any{"id": "b", "grid": grid, "binding": map[string]any{"primitive": "trace", "kind": "component"}},
	}}, http.StatusUnprocessableEntity)
	for _, loc := range []string{"body.colour", "body.widgets[0].grid.y", "body.widgets[0].grid.w", "body.widgets[1].type", "body.widgets[1].binding.primitive"} {
		found := p.at(loc) != ""
		for _, e := range p.Errors {
			found = found || (strings.HasPrefix(loc, e.Location+".") && strings.Contains(e.Message, loc[len(e.Location)+1:]))
		}
		if !found {
			t.Errorf("no error at %s in %+v", loc, p.Errors)
		}
	}

	metric := func(extra map[string]any) map[string]any {
		b := map[string]any{"primitive": "metric", "kind": "component", "keys": []string{"room-temperature"}}
		for k, v := range extra {
			b[k] = v
		}
		return b
	}
	widget := func(id string, extra map[string]any) map[string]any {
		w := map[string]any{"id": id, "type": "chart", "grid": grid}
		for k, v := range extra {
			w[k] = v
		}
		return w
	}
	p = f.refused(http.MethodPost, "/dashboards", map[string]any{"schema_version": 1, "name": "bad",
		"variables": []any{
			map[string]any{"name": "system", "kind": "system"},
			map[string]any{"name": "system", "kind": "system"},
			map[string]any{"name": "wrong-filter", "kind": "system", "filter": map[string]any{"product": "x"}},
			map[string]any{"name": "two", "kind": "system", "default": []string{"a", "b"}},
			map[string]any{"name": "many", "kind": "system", "multi": true, "default": []string{"a", "b"}},
		},
		"widgets": []any{
			widget("a", nil),
			widget("a", nil),
			widget("wide", map[string]any{"grid": map[string]any{"x": 20, "y": 0, "w": 6, "h": 1}}),
			widget("no-keys", map[string]any{"binding": map[string]any{"primitive": "metric", "kind": "component"}}),
			widget("paged", map[string]any{"binding": map[string]any{"primitive": "event", "kind": "component", "page": "x"}}),
			widget("unknown-variable", map[string]any{"variable": "nope", "binding": metric(map[string]any{"kind": "system"})}),
			widget("no-binding", map[string]any{"variable": "system"}),
			widget("other-kind", map[string]any{"variable": "system", "binding": metric(nil)}),
			widget("both", map[string]any{"variable": "system", "binding": metric(map[string]any{"kind": "system", "refs": []string{"x"}})}),
			widget("good", map[string]any{"variable": "many", "binding": metric(map[string]any{"kind": "system"})}),
		}}, http.StatusUnprocessableEntity)
	want := []string{"body.variables[1].name", "body.variables[2].filter", "body.variables[3].default",
		"body.widgets[1].id", "body.widgets[2].grid", "body.widgets[3].binding", "body.widgets[4].binding.page", "body.widgets[5].variable",
		"body.widgets[6].variable", "body.widgets[7].binding.kind", "body.widgets[8].variable"}
	if len(p.Errors) != len(want) {
		t.Errorf("%d errors, want %d: %+v", len(p.Errors), len(want), p.Errors)
	}
	for _, loc := range want {
		if p.at(loc) == "" {
			t.Errorf("no error at %s in %+v", loc, p.Errors)
		}
	}
}

// A document in a version this server does not know is refused by its version
// alone, since nothing else in it can be read with confidence.
func TestDashboardUnknownSchemaVersionIsRefused(t *testing.T) {
	t.Parallel()
	f := newDashboardFixture(t)
	f.do(f.owner, http.MethodPost, "/dashboards", map[string]any{"schema_version": 1, "name": "ok", "widgets": []any{
		map[string]any{"id": "a", "type": "text", "grid": map[string]any{"x": 0, "y": 0, "w": 1, "h": 1}}}}, http.StatusCreated)
	future := map[string]any{"schema_version": 2, "name": "future", "panels": []any{}}
	for _, at := range []struct{ method, path string }{{http.MethodPost, "/dashboards"}, {http.MethodPatch, "/dashboards/local/ok"}} {
		p := f.refused(at.method, at.path, future, http.StatusUnprocessableEntity)
		if len(p.Errors) != 1 || p.at("body.schema_version") != "schema_version 2 is not one this server knows; it reads version 1" {
			t.Errorf("%s: %+v, want one plain refusal of the version", at.method, p.Errors)
		}
	}
	p := f.refused(http.MethodPost, "/dashboards", map[string]any{"name": "none"}, http.StatusUnprocessableEntity)
	if len(p.Errors) != 1 || !strings.Contains(p.Errors[0].Message, "schema_version") {
		t.Errorf("no version: %+v, want it asked for", p.Errors)
	}
}

// One widget changes by its id and every other one stays byte for byte.
func TestDashboardWidgetUpdateLeavesTheOthersAlone(t *testing.T) {
	t.Parallel()
	f := newDashboardFixture(t)
	if status, _, out := f.raw(http.MethodPost, "/dashboards", "application/yaml", dashboardYAML); status != http.StatusCreated {
		t.Fatalf("create = %d %s", status, out)
	}
	read := func() dashboardWire {
		return decodeDashboard(t, f.do(f.owner, http.MethodGet, "/dashboards/local/system-health", nil, http.StatusOK))
	}
	const at = "/dashboards/local/system-health/widgets/"
	before := read()

	if status, _, out := f.raw(http.MethodPatch, at+"events", "application/yaml", "grid: {x: 0, y: 8, w: 24, h: 4}\nlabel: Events\n"); status != http.StatusOK {
		t.Fatalf("move a widget = %d %s", status, out)
	}
	after := read()
	if !reflect.DeepEqual(before.Widgets[0], after.Widgets[0]) || !reflect.DeepEqual(before.Widgets[2], after.Widgets[2]) || !reflect.DeepEqual(before.Variables, after.Variables) {
		t.Fatalf("another part of the dashboard changed:\n%+v\n%+v", before, after)
	}
	moved := after.Widgets[1]
	if moved["id"] != "events" || moved["label"] != "Events" || moved["grid"].(map[string]any)["y"] != 8.0 || moved["stack_order"] != 1.0 || moved["variable"] != "system" {
		t.Fatalf("the moved widget is %+v", moved)
	}

	f.do(f.owner, http.MethodPatch, at+"events", map[string]any{"update_mask": []string{"stack_order", "variable", "binding"}}, http.StatusOK)
	cleared := read().Widgets[1]
	for _, k := range []string{"stack_order", "variable", "binding"} {
		if _, ok := cleared[k]; ok {
			t.Errorf("%s is still set: %+v", k, cleared)
		}
	}

	if p := f.refused(http.MethodPatch, at+"temperature", map[string]any{"grid": map[string]any{"x": 23, "y": 0, "w": 2, "h": 1}}, http.StatusUnprocessableEntity); p.at("body.grid") == "" {
		t.Errorf("a widget past the last column: %+v", p)
	}
	if p := f.refused(http.MethodPatch, at+"temperature", map[string]any{"variable": "system"}, http.StatusUnprocessableEntity); p.at("body.variable") == "" {
		t.Errorf("a variable beside a binding with its own filter: %+v", p)
	}
	f.refused(http.MethodPatch, at+"temperature", map[string]any{"id": "other"}, http.StatusUnprocessableEntity)
	f.refused(http.MethodPatch, at+"temperature", map[string]any{"update_mask": []string{"id"}}, http.StatusUnprocessableEntity)
	f.refused(http.MethodPatch, at+"nope", map[string]any{"label": "x"}, http.StatusNotFound)
	if got := read(); !reflect.DeepEqual(got.Widgets[0], before.Widgets[0]) {
		t.Fatalf("a refused change was stored: %+v", got.Widgets[0])
	}
}

// Many people each changing their own widget at once all keep their change.
func TestDashboardWidgetUpdatesAtOnceAllLand(t *testing.T) {
	t.Parallel()
	f := newDashboardFixture(t)
	const n = 12
	var widgets []any
	for i := range n {
		widgets = append(widgets, map[string]any{"id": fmt.Sprintf("w%d", i), "type": "text", "grid": map[string]any{"x": 0, "y": i, "w": 1, "h": 1}})
	}
	f.do(f.owner, http.MethodPost, "/dashboards", map[string]any{"schema_version": 1, "name": "busy", "widgets": widgets}, http.StatusCreated)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			if status, out := f.send(f.owner, http.MethodPatch, fmt.Sprintf("/dashboards/local/busy/widgets/w%d", i), map[string]any{"label": "changed"}); status != http.StatusOK {
				t.Errorf("widget %d = %d %s", i, status, out)
			}
		})
	}
	wg.Wait()
	for _, w := range decodeDashboard(t, f.do(f.owner, http.MethodGet, "/dashboards/local/busy", nil, http.StatusOK)).Widgets {
		if w["label"] != "changed" {
			t.Errorf("a change was lost: %+v", w)
		}
	}
}

// Everybody reads the shared dashboards, an operator builds them, only an
// admin deletes one, and a write needs the whole fleet: an operator at one
// location cannot change what everybody sees.
func TestDashboardPermissions(t *testing.T) {
	t.Parallel()
	f := newDashboardFixture(t)
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(f.ctx) })
	if _, err := conn.Exec(f.ctx, `insert into dashboard (namespace, name, schema_version, official) values ('builtin', 'shipped', 1, true)`); err != nil {
		t.Fatal(err)
	}
	f.do(f.owner, http.MethodPost, "/locations", map[string]any{"name": "hq", "location_type": "campus"}, http.StatusCreated)
	var hq string
	if err := conn.QueryRow(f.ctx, `select id::text from location where name = 'hq'`).Scan(&hq); err != nil {
		t.Fatal(err)
	}
	who := map[string]string{
		"viewer": userWithGrants(t, f.ctx, f.dsn, "dash-viewer", []grant{{role: "viewer", scopeKind: "location", scopeID: hq}}),
		"local":  userWithGrants(t, f.ctx, f.dsn, "dash-local", []grant{{role: "operator", scopeKind: "location", scopeID: hq}}),
		"deploy": userWithGrants(t, f.ctx, f.dsn, "dash-deploy", []grant{{role: "deploy", scopeKind: "all"}}),
		"oper":   userWithGrants(t, f.ctx, f.dsn, "dash-oper", []grant{{role: "operator", scopeKind: "all"}}),
		"admin":  userWithGrants(t, f.ctx, f.dsn, "dash-admin", []grant{{role: "admin", scopeKind: "all"}}),
	}
	const ok, no = http.StatusOK, http.StatusForbidden
	for _, tc := range []struct {
		who                                string
		create, read, update, remove, list int
	}{
		{"viewer", no, ok, no, no, ok},
		{"local", no, ok, no, no, ok},
		{"deploy", no, ok, no, no, ok},
		{"oper", http.StatusCreated, ok, ok, no, ok},
		{"admin", http.StatusCreated, ok, ok, http.StatusNoContent, ok},
	} {
		tok := who[tc.who]
		f.do(tok, http.MethodPost, "/dashboards", map[string]any{"schema_version": 1, "name": "by-" + tc.who}, tc.create)
		if tc.create != http.StatusCreated {
			f.do(f.owner, http.MethodPost, "/dashboards", map[string]any{"schema_version": 1, "name": "by-" + tc.who}, http.StatusCreated)
		}
		at := "/dashboards/local/by-" + tc.who
		f.do(tok, http.MethodGet, "/dashboards", nil, tc.list)
		f.do(tok, http.MethodGet, at, nil, tc.read)
		f.do(tok, http.MethodPatch, at, map[string]any{"label": "x"}, tc.update)
		f.do(tok, http.MethodDelete, at, nil, tc.remove)
	}
	f.do(who["admin"], http.MethodGet, "/dashboards/builtin/shipped", nil, ok)
	f.do(who["admin"], http.MethodPatch, "/dashboards/builtin/shipped", map[string]any{"label": "x"}, http.StatusConflict)
	f.do(who["admin"], http.MethodDelete, "/dashboards/builtin/shipped", nil, http.StatusConflict)
}

// A dashboard carries the query and never its answer. What a reader gets is
// decided when they run a widget's binding, in their own scope: the same
// binding that reads two components for its author reads one for a viewer at
// one location, and a component outside their scope is not found.
func TestDashboardBindingIsReadInTheReadersOwnScope(t *testing.T) {
	t.Parallel()
	v := newViewsFixture(t)
	v.pushMetric("codec-a", 21)
	v.pushMetric("codec-b", 99.25)
	waitFor(t, "both samples landed", func() bool {
		return len(v.run(t, v.ownerTok, metricBinding(nil)).Results[0].Metric) == 2
	})
	bound := func(id string, extra map[string]any) map[string]any {
		return map[string]any{"id": id, "type": "metric-chart", "grid": map[string]any{"x": 0, "y": 0, "w": 1, "h": 1}, "binding": metricBinding(extra)}
	}
	v.c.do(v.ownerTok, http.MethodPost, "/dashboards", map[string]any{"schema_version": 1, "name": "both", "widgets": []any{
		bound("everything", nil), bound("theirs", map[string]any{"refs": []string{"codec-b"}})}}, http.StatusCreated)

	conn, err := pgx.Connect(v.ctx, v.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(v.ctx)
	var locA string
	if err := conn.QueryRow(v.ctx, `select id::text from location where name = 'loc-a'`).Scan(&locA); err != nil {
		t.Fatal(err)
	}
	viewer := setupScopedViewer(t, v.ctx, v.dsn, "dash-group-a", "viewer", "location", locA)

	out := v.c.do(viewer, http.MethodGet, "/dashboards/local/both", nil, http.StatusOK)
	if bytes.Contains(out, []byte("99.25")) {
		t.Fatalf("the dashboard carries a sample: %s", out)
	}
	widgets := decodeDashboard(t, out).Widgets
	everything, theirs := widgets[0]["binding"].(map[string]any), widgets[1]["binding"].(map[string]any)
	if got := v.run(t, v.ownerTok, everything).Results[0]; len(got.Entities) != 2 {
		t.Fatalf("the author reads %+v, want both", got.Entities)
	}
	if got := v.run(t, viewer, everything).Results[0]; len(got.Entities) != 1 || got.Entities[0].Name != "codec-a" {
		t.Fatalf("a viewer at loc-a reads %+v, want codec-a alone", got.Entities)
	}
	if status, body := v.c.send(viewer, http.MethodPost, "/views:run", map[string]any{"bindings": []any{theirs}}); status != http.StatusNotFound {
		t.Fatalf("a viewer at loc-a running a widget on codec-b = %d %s, want a 404", status, body)
	}
}

// Two people change one dashboard. A list saved from an old copy is refused
// rather than undoing what the other did, and what they did survives.
func TestDashboardStaleListIsRefused(t *testing.T) {
	t.Parallel()
	f := newDashboardFixture(t)
	widget := func(id string, y int) map[string]any {
		return map[string]any{"id": id, "type": "text", "grid": map[string]any{"x": 0, "y": y, "w": 1, "h": 1}}
	}
	const at = "/dashboards/local/shared"
	old := decodeDashboard(t, f.do(f.owner, http.MethodPost, "/dashboards", map[string]any{"schema_version": 1, "name": "shared",
		"widgets": []any{widget("w1", 0), widget("w2", 1)}}, http.StatusCreated))
	if old.Revision != 1 {
		t.Fatalf("a new dashboard is at revision %d, want 1", old.Revision)
	}

	// B moves w1. A widget's own patch needs no revision.
	moved := decodeDashboard(t, f.do(f.owner, http.MethodPatch, at+"/widgets/w1", map[string]any{"grid": map[string]any{"x": 5, "y": 7, "w": 1, "h": 1}}, http.StatusOK))
	if moved.Revision != 2 {
		t.Fatalf("after one change it is at revision %d, want 2", moved.Revision)
	}

	// A saves the list they opened before that, then a list with no revision.
	for _, list := range []string{"widgets", "variables"} {
		stale := map[string]any{"schema_version": 1, "revision": old.Revision, list: []any{}}
		if p := f.refused(http.MethodPatch, at, stale, http.StatusConflict); !strings.Contains(p.Detail, "changed since you read it") {
			t.Errorf("a stale %s says %q", list, p.Detail)
		}
		delete(stale, "revision")
		if p := f.refused(http.MethodPatch, at, stale, http.StatusUnprocessableEntity); p.at("body.revision") == "" {
			t.Errorf("%s with no revision: %+v, want it asked for", list, p)
		}
		if p := f.refused(http.MethodPatch, at, map[string]any{"schema_version": 1, "update_mask": []string{list}}, http.StatusUnprocessableEntity); p.at("body.revision") == "" {
			t.Errorf("clearing %s with no revision: %+v, want it asked for", list, p)
		}
	}
	f.refused(http.MethodPatch, at, map[string]any{"revision": old.Revision, "label": "x"}, http.StatusConflict)
	kept := decodeDashboard(t, f.do(f.owner, http.MethodGet, at, nil, http.StatusOK))
	if !reflect.DeepEqual(kept, moved) {
		t.Fatalf("a refused save changed the dashboard:\n%+v\nwant\n%+v", kept, moved)
	}

	// A label is one value, so it needs no revision; the list does, and the
	// revision the last write answered with is enough.
	named := decodeDashboard(t, f.do(f.owner, http.MethodPatch, at, map[string]any{"label": "Shared"}, http.StatusOK))
	got := decodeDashboard(t, f.do(f.owner, http.MethodPatch, at, map[string]any{"schema_version": 1, "revision": named.Revision, "widgets": []any{widget("w1", 0)}}, http.StatusOK))
	if len(got.Widgets) != 1 || got.Revision != named.Revision+1 {
		t.Fatalf("a save from the current revision left %+v", got)
	}
	if out := f.do(f.owner, http.MethodGet, "/dashboards", nil, http.StatusOK); !bytes.Contains(out, []byte(fmt.Sprintf(`"revision":%d`, got.Revision))) {
		t.Errorf("the list does not say the revision: %s", out)
	}
}

// A whole-dashboard change can be written as YAML too.
func TestDashboardPatchTakesYAML(t *testing.T) {
	t.Parallel()
	f := newDashboardFixture(t)
	f.do(f.owner, http.MethodPost, "/dashboards", map[string]any{"schema_version": 1, "name": "a"}, http.StatusCreated)
	status, ct, out := f.raw(http.MethodPatch, "/dashboards/local/a", "Application/YAML", `
schema_version: 1
revision: 1
label: From a file
widgets:
  - {id: note, type: text, grid: {x: 0, y: 0, w: 2, h: 2}, options: {since: 2026-12-01}}
`)
	if status != http.StatusOK || !strings.Contains(ct, "application/json") {
		t.Fatalf("patch from YAML = %d %s %s", status, ct, out)
	}
	got := decodeDashboard(t, out)
	if got.Label != "From a file" || len(got.Widgets) != 1 || got.Widgets[0]["options"].(map[string]any)["since"] != "2026-12-01" {
		t.Fatalf("patched to %+v", got)
	}
}

// A widget's options come back as they were sent, and stay that way while
// another widget changes. A whole number past 2^53 is where a float gives up.
func TestDashboardOptionsKeepTheirValues(t *testing.T) {
	t.Parallel()
	f := newDashboardFixture(t)
	const options = `{"big":9007199254740993,"max":1234567890123456789012345,"step":1.10,"text":"<a> & b","none":null}`
	if status, _, out := f.raw(http.MethodPost, "/dashboards", "application/json", `{"schema_version":1,"name":"exact","widgets":[
		{"id":"a","type":"t","grid":{"x":0,"y":0,"w":1,"h":1},"options":`+options+`},
		{"id":"b","type":"t","grid":{"x":0,"y":1,"w":1,"h":1}}]}`); status != http.StatusCreated {
		t.Fatalf("create = %d %s", status, out)
	}
	check := func(when string, raw []byte) {
		t.Helper()
		var d struct {
			Widgets []struct {
				Options json.RawMessage `json:"options"`
			} `json:"widgets"`
		}
		if err := json.Unmarshal(raw, &d); err != nil {
			t.Fatal(err)
		}
		exact := func(raw []byte) map[string]any {
			dec, m := json.NewDecoder(bytes.NewReader(raw)), map[string]any{}
			dec.UseNumber()
			if err := dec.Decode(&m); err != nil {
				t.Fatalf("%s: %s: %v", when, raw, err)
			}
			return m
		}
		if got, want := exact(d.Widgets[0].Options), exact([]byte(options)); !reflect.DeepEqual(got, want) {
			t.Errorf("%s the options are %v, want %v", when, got, want)
		}
	}
	const at = "/dashboards/local/exact"
	check("read back", f.do(f.owner, http.MethodGet, at, nil, http.StatusOK))
	f.do(f.owner, http.MethodPatch, at+"/widgets/b", map[string]any{"label": "x"}, http.StatusOK)
	check("after another widget changed", f.do(f.owner, http.MethodGet, at, nil, http.StatusOK))

	for name, options := range map[string]string{"a list": `[1]`, "a string": `"x"`} {
		if status, _, out := f.raw(http.MethodPatch, at+"/widgets/b", "application/json", `{"options":`+options+`}`); status != http.StatusUnprocessableEntity {
			t.Errorf("options that are %s = %d %s, want a 422", name, status, out)
		}
	}
	// Written out in full these take thousands of digits.
	for _, n := range []string{"1e-16000", "1e-99999999", "1" + strings.Repeat("0", 200)} {
		status, _, out := f.raw(http.MethodPatch, at+"/widgets/b", "application/json", `{"options":{"deep":[{"n":`+n+`}]}}`)
		if status != http.StatusUnprocessableEntity || !bytes.Contains(out, []byte("body.options")) {
			t.Errorf("options with the number %.20s = %d %.200s, want a 422 at body.options", n, status, out)
		}
	}
	f.do(f.owner, http.MethodPatch, at+"/widgets/a", map[string]any{"update_mask": []string{"options"}}, http.StatusOK)
	if got := decodeDashboard(t, f.do(f.owner, http.MethodGet, at, nil, http.StatusOK)); got.Widgets[0]["options"] != nil {
		t.Errorf("cleared options read as %v", got.Widgets[0]["options"])
	}
}

// One size limit holds for every way in: a dashboard cannot be grown past it
// one widget at a time.
func TestDashboardSizeLimitHoldsForWidgetPatches(t *testing.T) {
	t.Parallel()
	f := newDashboardFixture(t)
	widget := func(id string) map[string]any {
		return map[string]any{"id": id, "type": "t", "grid": map[string]any{"x": 0, "y": 0, "w": 1, "h": 1}}
	}
	f.do(f.owner, http.MethodPost, "/dashboards", map[string]any{"schema_version": 1, "name": "large", "widgets": []any{widget("a"), widget("b")}}, http.StatusCreated)
	big := map[string]any{"options": map[string]any{"text": strings.Repeat("x", 600<<10)}}
	f.do(f.owner, http.MethodPatch, "/dashboards/local/large/widgets/a", big, http.StatusOK)
	status, out := f.send(f.owner, http.MethodPatch, "/dashboards/local/large/widgets/b", big)
	if status != http.StatusUnprocessableEntity || !bytes.Contains(out, []byte("1 MiB")) {
		t.Fatalf("a second 600 KiB widget = %d %.200s, want a 422 naming the limit", status, out)
	}
}

// A dashboard a newer server wrote may use the same fields differently, so
// this one leaves it alone, and a list has to say which version it is in.
func TestDashboardVersionsOnAPatch(t *testing.T) {
	t.Parallel()
	f := newDashboardFixture(t)
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(f.ctx)
	if _, err := conn.Exec(f.ctx, `insert into dashboard (name, schema_version, widgets) values ('newer', 2, '[{"id": "a", "type": "t", "grid": {"x": 0, "y": 0, "w": 1, "h": 1}, "later": true}]')`); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"", "/widgets/a"} {
		if p := f.refused(http.MethodPatch, "/dashboards/local/newer"+path, map[string]any{"label": "x"}, http.StatusConflict); !strings.Contains(p.Detail, "version 2") {
			t.Errorf("a change to a newer document says %q", p.Detail)
		}
	}
	var version int
	var widgets string
	if err := conn.QueryRow(f.ctx, `select schema_version, widgets::text from dashboard where name = 'newer'`).Scan(&version, &widgets); err != nil || version != 2 || !strings.Contains(widgets, "later") {
		t.Errorf("the newer document is now version %d %s %v", version, widgets, err)
	}

	f.do(f.owner, http.MethodPost, "/dashboards", map[string]any{"schema_version": 1, "name": "ok"}, http.StatusCreated)
	for _, list := range []string{"widgets", "variables"} {
		if p := f.refused(http.MethodPatch, "/dashboards/local/ok", map[string]any{"revision": 1, list: []any{}}, http.StatusUnprocessableEntity); p.at("body.schema_version") == "" {
			t.Errorf("%s with no schema_version: %+v, want it asked for", list, p)
		}
	}
}

// The media type is compared whole. A JSON Patch is not a dashboard, whatever
// its name ends in, and every type that is read has its version checked.
func TestDashboardMediaTypes(t *testing.T) {
	t.Parallel()
	f := newDashboardFixture(t)
	for _, ct := range []string{"application/json-patch+json", "application/merge-patch+json", "application/jsonx", "text/json", "application/yaml-seq", "nonsense"} {
		if status, _, out := f.raw(http.MethodPost, "/dashboards", ct, `{"schema_version":1,"name":"a"}`); status != http.StatusUnsupportedMediaType {
			t.Errorf("%s = %d %s, want a 415", ct, status, out)
		}
	}
	for _, ct := range []string{"application/json", "application/json; charset=utf-8", "APPLICATION/JSON", "", "application/yaml", "application/x-yaml", "text/yaml", "text/x-yaml"} {
		status, _, out := f.raw(http.MethodPost, "/dashboards", ct, `{"schema_version":2,"name":"a","panels":[]}`)
		var p problemWire
		if err := json.Unmarshal(out, &p); err != nil || status != http.StatusUnprocessableEntity || len(p.Errors) != 1 || p.at("body.schema_version") == "" {
			t.Errorf("%q = %d %s, want its version refused alone", ct, status, out)
		}
	}
}

// A document may name the schema an editor checked it against.
func TestDashboardMayNameItsSchema(t *testing.T) {
	t.Parallel()
	f := newDashboardFixture(t)
	f.do(f.owner, http.MethodPost, "/dashboards", map[string]any{"$schema": "./dashboard.schema.json", "schema_version": 1, "name": "a"}, http.StatusCreated)
}
