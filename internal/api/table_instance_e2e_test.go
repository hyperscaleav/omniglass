package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/jackc/pgx/v5"
)

// A table instance's lifecycle over the API (#2887, ADR-2877 point 4 and
// the Consequences' API reads): an operator ends an instance early through
// an audited `:end`, gated as the component's update; and the metric read
// names each instance's presence, last observed and missing since, and
// counts the missing beside the live, its owner-level value reduced over the
// live alone.

// tableFixture is a component whose endpoint's driver reads a port table,
// each row a port named by its id, and the users the routes are driven as.
type tableFixture struct {
	c         *apiClient
	gw        *storage.PG
	conn      *pgx.Conn
	ctx       context.Context
	owner     string
	comp      string // the component's name
	compID    string
	task      string
	outpost   string
	seq       int
	operator  string // operator scoped to the component, beside the viewer floor
	viewer    string // the viewer floor alone: reads, never updates
	elsewhere string // operator scoped to another component, no read of this one
	otherComp string
}

func newTableFixture(t *testing.T) *tableFixture {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	t.Cleanup(gw.Close)
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(ctx) })
	srv := httptest.NewServer(api.NewHandler(gw))
	t.Cleanup(srv.Close)
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}
	owner := userWithGrants(t, ctx, dsn, "owner-all", []grant{{role: "owner", scopeKind: "all"}})
	f := &tableFixture{c: c, gw: gw, conn: conn, ctx: ctx, owner: owner, comp: "switch-t", otherComp: "switch-u"}
	for _, name := range []string{f.comp, f.otherComp} {
		c.do(owner, http.MethodPost, "/components", map[string]any{"name": name, "product": "generic-device"}, http.StatusCreated)
	}
	f.compID = entityID(t, c, owner, "/components", f.comp)
	otherID := entityID(t, c, owner, "/components", f.otherComp)

	all := scope.Set{All: true}
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "edge-t"}, all, all); err != nil {
		t.Fatalf("create outpost: %v", err)
	}
	spec := []byte(`{"version": 1, "transport": "http",
		"inputs": [{"name": "host", "kind": "string", "required": true}],
		"polls": [{"name": "ports", "schedule": {"every": "30s"}, "request": {"path": "/ports"},
			"records": "ports", "instance": {"jsonpath": "id"},
			"emits": [{"name": "fan-speed", "extract": {"jsonpath": "rpm"}}]}]}`)
	if _, err := gw.CreateDriver(ctx, "", storage.Driver{Name: "port-table", Label: "Port table", Version: "1.0.0", Spec: spec}); err != nil {
		t.Fatalf("create a driver reading a port table: %v", err)
	}
	drv, node, comp := "port-table", "edge-t", f.comp
	if _, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Driver: &drv, Component: &comp, Outpost: &node,
		Inputs: map[string]string{"host": "10.0.0.1"}}, all); err != nil {
		t.Fatalf("attach: %v", err)
	}
	if err := conn.QueryRow(ctx, `select t.id, (select user_id::text from outpost where name = 'edge-t') from task t
		join endpoint e on e.id = t.endpoint_id where e.component = $1::uuid and t.spec->>'function' = 'ports'`, f.compID).Scan(&f.task, &f.outpost); err != nil {
		t.Fatalf("the table poll's task: %v", err)
	}
	floor := grant{role: "viewer", scopeKind: "all"}
	f.operator = userWithGrants(t, ctx, dsn, "operator-here", []grant{{role: "operator", scopeKind: "component", scopeID: f.compID}, floor})
	f.viewer = userWithGrants(t, ctx, dsn, "viewer-only", []grant{floor})
	f.elsewhere = userWithGrants(t, ctx, dsn, "operator-elsewhere", []grant{{role: "operator", scopeKind: "component", scopeID: otherID}})
	return f
}

// read lands one complete read of the port table, a fan-speed per row.
func (f *tableFixture) read(t *testing.T, rows map[string]float64, order ...string) {
	t.Helper()
	f.seq++
	ts := time.Now().UTC().Add(time.Duration(f.seq-100) * time.Minute)
	w := storage.OutpostWriter(f.compID, "http")
	w.Outpost = f.outpost
	g := storage.IngestGroup{TaskID: f.task, Writer: w, TableRead: &storage.TableReadWrite{Instances: order}}
	for _, in := range order {
		g.Metrics = append(g.Metrics, storage.MetricSampleWrite{OwnerKind: "component", OwnerID: f.compID, Key: "fan-speed",
			Instance: in, Source: "http", Value: rows[in], TS: ts})
	}
	res, err := f.gw.LandBatch(f.ctx, storage.IngestBatch{BatchID: fmt.Sprintf("ports-%d", f.seq), Groups: []storage.IngestGroup{g}})
	if err != nil || !res.Landed || len(res.Refused) != 0 {
		t.Fatalf("land read %d: %+v %v", f.seq, res, err)
	}
}

func (f *tableFixture) endPath(component, instance string) string {
	return "/components/" + component + "/instances/" + url.PathEscape(instance) + ":end"
}

type endedInstanceWire struct {
	Component      string    `json:"component"`
	Instance       string    `json:"instance"`
	Presence       string    `json:"presence"`
	EndedAt        time.Time `json:"ended_at"`
	EndReason      string    `json:"end_reason"`
	LastObservedAt time.Time `json:"last_observed_at"`
}

func TestAnOperatorEndsAnInstanceEarlyAudited(t *testing.T) {
	t.Parallel()
	f := newTableFixture(t)
	f.read(t, map[string]float64{"ge-0/0/1": 1200, "ge-0/0/2": 1400}, "ge-0/0/1", "ge-0/0/2")
	f.read(t, map[string]float64{"ge-0/0/1": 1210}, "ge-0/0/1")

	// A viewer reads the component and holds no update: refused at the gate.
	f.c.do(f.viewer, http.MethodPost, f.endPath(f.comp, "ge-0/0/2"), nil, http.StatusForbidden)
	// An operator of another component cannot see this one: not disclosed.
	f.c.do(f.elsewhere, http.MethodPost, f.endPath(f.comp, "ge-0/0/2"), nil, http.StatusNotFound)
	// An instance the component never had is not found.
	f.c.do(f.operator, http.MethodPost, f.endPath(f.comp, "ge-0/0/9"), nil, http.StatusNotFound)

	var ended endedInstanceWire
	raw := f.c.do(f.operator, http.MethodPost, f.endPath(f.comp, "ge-0/0/2"), nil, http.StatusOK)
	if err := json.Unmarshal(raw, &ended); err != nil {
		t.Fatalf("decode end: %v", err)
	}
	if ended.Instance != "ge-0/0/2" || ended.Presence != "ended" || ended.EndReason != "operator" || ended.EndedAt.IsZero() {
		t.Fatalf("the ended instance: %+v (%s)", ended, raw)
	}

	var n int
	var old, nw []byte
	if err := f.conn.QueryRow(f.ctx, `select count(*) over (), old, new from audit_log
		where verb = 'end_instance' and resource = 'component' and resource_id = $1`, f.compID).Scan(&n, &old, &nw); err != nil || n != 1 {
		t.Fatalf("the end's audit row: %d (%v), want one", n, err)
	}
	var b, a map[string]any
	_ = json.Unmarshal(old, &b)
	_ = json.Unmarshal(nw, &a)
	if b["instance"] != "ge-0/0/2" || b["presence"] != "missing" || a["presence"] != "ended" || a["end_reason"] != "operator" {
		t.Fatalf("the audit images: old %s new %s", old, nw)
	}

	// Ending it again changes nothing and writes no second audit row.
	f.c.do(f.operator, http.MethodPost, f.endPath(f.comp, "ge-0/0/2"), nil, http.StatusOK)
	if err := f.conn.QueryRow(f.ctx, `select count(*) from audit_log where verb = 'end_instance' and resource_id = $1`, f.compID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("a second end: %d audit rows (%v), want still one", n, err)
	}

	// An operator may end a live instance too; the next read that sees it
	// makes it live again.
	f.c.do(f.operator, http.MethodPost, f.endPath(f.comp, "ge-0/0/1"), nil, http.StatusOK)
	f.read(t, map[string]float64{"ge-0/0/1": 1220}, "ge-0/0/1")
	var ending *time.Time
	if err := f.conn.QueryRow(f.ctx, `select ended_at from table_instance where instance = 'ge-0/0/1'`).Scan(&ending); err != nil || ending != nil {
		t.Fatalf("ge-0/0/1 seen again after an operator ended it: want live, ended_at %v (%v)", ending, err)
	}
}
