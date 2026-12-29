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
	"github.com/hyperscaleav/omniglass/internal/rules"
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
	dsn       string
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

// portTableSpec is the fixture driver's spec: one poll reading a port table,
// a fan-speed per row.
var portTableSpec = []byte(`{"version": 1, "transport": "http",
		"inputs": [{"name": "host", "kind": "string", "required": true}],
		"polls": [{"name": "ports", "schedule": {"every": "30s"}, "request": {"path": "/ports"},
			"records": "ports", "row": "port", "instance": {"jsonpath": "id"},
			"emits": [{"name": "fan-speed", "extract": {"jsonpath": "rpm"}}]}]}`)

func newTableFixture(t *testing.T) *tableFixture {
	t.Helper()
	return newTableFixtureSpec(t, portTableSpec)
}

// newTableFixtureSpec is newTableFixture over a driver spec of the caller's,
// which reads its table with a poll named ports.
func newTableFixtureSpec(t *testing.T, spec []byte) *tableFixture {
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
	f := &tableFixture{c: c, dsn: dsn, gw: gw, conn: conn, ctx: ctx, owner: owner, comp: "switch-t", otherComp: "switch-u"}
	for _, name := range []string{f.comp, f.otherComp} {
		c.do(owner, http.MethodPost, "/components", map[string]any{"name": name, "product": "generic-device"}, http.StatusCreated)
	}
	f.compID = entityID(t, c, owner, "/components", f.comp)
	otherID := entityID(t, c, owner, "/components", f.otherComp)

	all := scope.Set{All: true}
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "edge-t"}, all, all); err != nil {
		t.Fatalf("create outpost: %v", err)
	}
	if _, err := gw.CreateDriver(ctx, "", storage.Driver{Name: "port-table", Label: "Port table", Version: "1.0.0", Spec: spec}); err != nil {
		t.Fatalf("create a driver reading a port table: %v", err)
	}
	drv, node, comp := "port-table", "edge-t", f.comp
	if _, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Driver: &drv, Component: &comp, Outpost: &node, Choice: storage.AnyOutpost,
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

// endPath is an instance of a component as its soft delete addresses it
// (DELETE, the alarm clear's precedent): the row leaves its tables, its
// lifecycle ended with the reason operator, its history kept.
func (f *tableFixture) endPath(component, instance string) string {
	return "/components/" + component + "/instances/" + url.PathEscape(instance)
}

func TestAnOperatorDeletesAnInstanceSoftlyAudited(t *testing.T) {
	t.Parallel()
	f := newTableFixture(t)
	f.read(t, map[string]float64{"ge-0/0/1": 1200, "ge-0/0/2": 1400}, "ge-0/0/1", "ge-0/0/2")
	f.read(t, map[string]float64{"ge-0/0/1": 1210}, "ge-0/0/1")

	// A viewer reads the component and holds no update: refused at the gate.
	f.c.do(f.viewer, http.MethodDelete, f.endPath(f.comp, "ge-0/0/2"), nil, http.StatusForbidden)
	// An operator of another component cannot see this one: not disclosed.
	f.c.do(f.elsewhere, http.MethodDelete, f.endPath(f.comp, "ge-0/0/2"), nil, http.StatusNotFound)
	// An instance the component never had is not found.
	f.c.do(f.operator, http.MethodDelete, f.endPath(f.comp, "ge-0/0/9"), nil, http.StatusNotFound)

	f.c.do(f.operator, http.MethodDelete, f.endPath(f.comp, "ge-0/0/2"), nil, http.StatusNoContent)
	var endedAt *time.Time
	var reason *string
	if err := f.conn.QueryRow(f.ctx, `select ended_at, end_reason from table_instance where instance = 'ge-0/0/2'`).Scan(&endedAt, &reason); err != nil ||
		endedAt == nil || reason == nil || *reason != "operator" {
		t.Fatalf("the removed instance: ended_at %v reason %v (%v), want ended by an operator", endedAt, reason, err)
	}
	// The read leaves it out.
	if k := f.instances(t, f.viewer, "")["fan-speed"]; fmt.Sprint(instanceNames(k)) != "[ge-0/0/1:live]" {
		t.Fatalf("after the delete: %v, want ge-0/0/2 gone", instanceNames(k))
	}
	// The custom method it replaced is no route.
	if st := f.c.status(f.operator, http.MethodPost, "/components/"+f.comp+"/instances/"+url.PathEscape("ge-0/0/2")+":end"); st != http.StatusNotFound && st != http.StatusMethodNotAllowed {
		t.Fatalf("POST :end = %d, want no such route (404 or 405)", st)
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

	// Deleting it again changes nothing and writes no second audit row.
	f.c.do(f.operator, http.MethodDelete, f.endPath(f.comp, "ge-0/0/2"), nil, http.StatusNoContent)
	if err := f.conn.QueryRow(f.ctx, `select count(*) from audit_log where verb = 'end_instance' and resource_id = $1`, f.compID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("a second end: %d audit rows (%v), want still one", n, err)
	}

	// An operator may delete a live instance too; the next read that sees
	// it brings it back live.
	f.c.do(f.operator, http.MethodDelete, f.endPath(f.comp, "ge-0/0/1"), nil, http.StatusNoContent)
	f.read(t, map[string]float64{"ge-0/0/1": 1220}, "ge-0/0/1")
	var ending *time.Time
	if err := f.conn.QueryRow(f.ctx, `select ended_at from table_instance where instance = 'ge-0/0/1'`).Scan(&ending); err != nil || ending != nil {
		t.Fatalf("ge-0/0/1 seen again after an operator ended it: want live, ended_at %v (%v)", ending, err)
	}
}

type metricInstanceWire struct {
	Instance       string          `json:"instance"`
	Source         string          `json:"source"`
	Value          json.RawMessage `json:"value"`
	Presence       string          `json:"presence"`
	LastObservedAt *time.Time      `json:"last_observed_at"`
	MissingSince   *time.Time      `json:"missing_since"`
}

type metricWire struct {
	MetricTypeName string               `json:"metric_type_name"`
	Value          json.RawMessage      `json:"value"`
	Instance       string               `json:"instance"`
	InstanceCount  int                  `json:"instance_count"`
	MissingCount   int                  `json:"missing_count"`
	Instances      []metricInstanceWire `json:"instances"`
}

func (f *tableFixture) metric(t *testing.T, tok, name string) metricWire {
	t.Helper()
	var body struct {
		Metrics []metricWire `json:"metrics"`
	}
	if err := json.Unmarshal(f.c.do(tok, http.MethodGet, "/components/"+f.comp+"/metrics", nil, http.StatusOK), &body); err != nil {
		t.Fatalf("decode metrics: %v", err)
	}
	for _, m := range body.Metrics {
		if m.MetricTypeName == name {
			return m
		}
	}
	t.Fatalf("metric %s not in the read", name)
	return metricWire{}
}

func TestTheMetricReadNamesEachInstancesPresence(t *testing.T) {
	t.Parallel()
	f := newTableFixture(t)
	f.read(t, map[string]float64{"p1": 1200, "p2": 1400, "p3": 900}, "p1", "p2", "p3")
	f.read(t, map[string]float64{"p1": 1210}, "p1")
	f.c.do(f.operator, http.MethodDelete, f.endPath(f.comp, "p3"), nil, http.StatusNoContent)

	m := f.metric(t, f.viewer, "fan-speed")
	if m.InstanceCount != 1 || m.MissingCount != 1 || m.Instance != "p1" || string(m.Value) != "1210" {
		t.Fatalf("one live, one missing, one ended: want the value p1's alone (1210), one live and one missing counted, got %+v", m)
	}
	by := map[string]metricInstanceWire{}
	for _, in := range m.Instances {
		by[in.Instance] = in
	}
	if len(by) != 3 {
		t.Fatalf("want every instance listed with its presence, got %+v", m.Instances)
	}
	if p1 := by["p1"]; p1.Presence != "live" || p1.LastObservedAt == nil || p1.MissingSince != nil {
		t.Fatalf("p1: %+v", p1)
	}
	p2 := by["p2"]
	if p2.Presence != "missing" || p2.MissingSince == nil || p2.LastObservedAt == nil || !p2.MissingSince.After(*p2.LastObservedAt) || string(p2.Value) != "1400" {
		t.Fatalf("p2: want missing since the read after it was last observed, its last value kept, got %+v", p2)
	}
	if p3 := by["p3"]; p3.Presence != "ended" || p3.LastObservedAt == nil {
		t.Fatalf("p3: %+v", p3)
	}

	// All of them missing: nothing live to show, the instances still listed.
	f.read(t, nil)
	m = f.metric(t, f.viewer, "fan-speed")
	if m.InstanceCount != 0 || m.MissingCount != 2 || len(m.Instances) != 3 {
		t.Fatalf("an empty read: want none live, two missing, all three listed, got %+v", m)
	}
}

// A key whose one instance has gone missing still names it, so a reader
// learns which row is missing and since when.
func TestAKeysOnlyInstanceMissingIsStillListed(t *testing.T) {
	t.Parallel()
	f := newTableFixture(t)
	f.read(t, map[string]float64{"p1": 1200}, "p1")
	f.read(t, nil)
	m := f.metric(t, f.viewer, "fan-speed")
	if m.InstanceCount != 0 || m.MissingCount != 1 || len(m.Instances) != 1 || m.Instances[0].Instance != "p1" ||
		m.Instances[0].Presence != "missing" || m.Instances[0].MissingSince == nil {
		t.Fatalf("p1, the only row, missing: want it listed as missing, got %+v", m)
	}
}

type heldAlarmWire struct {
	ID                   string     `json:"id"`
	Instance             string     `json:"instance"`
	Active               bool       `json:"active"`
	InstanceMissingSince *time.Time `json:"instance_missing_since"`
}

// alarmOn is the component's alarm on instance, cleared ones included.
func (f *tableFixture) alarmOn(t *testing.T, tok, instance string) heldAlarmWire {
	t.Helper()
	var body struct {
		Alarms []heldAlarmWire `json:"alarms"`
	}
	if err := json.Unmarshal(f.c.do(tok, http.MethodGet, "/components/"+f.comp+"/alarms?include_cleared=true", nil, http.StatusOK), &body); err != nil {
		t.Fatalf("decode alarms: %v", err)
	}
	for _, a := range body.Alarms {
		if a.Instance == instance {
			return a
		}
	}
	t.Fatalf("no alarm on %s among %+v", instance, body.Alarms)
	return heldAlarmWire{}
}

// An alarm on a port that goes missing reads held over the API, and an
// operator's :end of the port clears it with that reason on its timeline
// (#2888, ADR-2877 point 5).
func TestAnOperatorsEndClearsTheHeldAlarmOnTheInstance(t *testing.T) {
	t.Parallel()
	f := newTableFixture(t)
	if _, err := f.gw.CreateEventRule(f.ctx, "", storage.EventRuleSpec{Name: "port-hot", SampleKey: "fan-speed",
		Fire: rulesGT(1300), Severity: "high", FireEventType: "rule-fired", ClearEventType: "rule-cleared"},
		scope.Set{All: true}); err != nil {
		t.Fatalf("create the port-hot rule: %v", err)
	}
	f.c.do(f.owner, http.MethodPost, "/event-rules/local/port-hot/bindings", map[string]any{"component": f.comp}, http.StatusCreated)
	f.read(t, map[string]float64{"ge-0/0/1": 1200, "ge-0/0/2": 1400}, "ge-0/0/1", "ge-0/0/2")
	f.read(t, map[string]float64{"ge-0/0/1": 1210}, "ge-0/0/1")

	held := f.alarmOn(t, f.viewer, "ge-0/0/2")
	if !held.Active || held.InstanceMissingSince == nil {
		t.Fatalf("ge-0/0/2 missing: want its alarm open and annotated, got %+v", held)
	}

	f.c.do(f.operator, http.MethodDelete, f.endPath(f.comp, "ge-0/0/2"), nil, http.StatusNoContent)
	cleared := f.alarmOn(t, f.viewer, "ge-0/0/2")
	if cleared.ID != held.ID || cleared.Active || cleared.InstanceMissingSince != nil {
		t.Fatalf("ge-0/0/2 ended: want the held alarm cleared, got %+v", cleared)
	}
	var timeline struct {
		Entries []struct {
			What    string `json:"what"`
			Actor   string `json:"actor"`
			Message string `json:"message"`
		} `json:"entries"`
	}
	raw := f.c.do(f.viewer, http.MethodGet, "/components/"+f.comp+"/alarms/"+held.ID+":timeline", nil, http.StatusOK)
	if err := json.Unmarshal(raw, &timeline); err != nil {
		t.Fatalf("decode timeline: %v", err)
	}
	var hold, clear bool
	for _, e := range timeline.Entries {
		hold = hold || (e.What == "hold" && e.Message != "")
		clear = clear || (e.What == "clear" && e.Actor == "operator-here" && e.Message == "instance ge-0/0/2 ended by an operator")
	}
	if !hold || !clear {
		t.Fatalf("the timeline: want the hold, and the clear by the operator naming the end, got %s", raw)
	}
}

func rulesGT(v float64) rules.Criteria {
	b, _ := json.Marshal(v)
	return rules.Criteria{Op: "gt", Value: b}
}

// status is the status a request as tok answers, whatever it is.
func (c *apiClient) status(tok, method, path string) int {
	c.t.Helper()
	req, err := http.NewRequestWithContext(c.ctx, method, c.base+"/api/v1"+path, nil)
	if err != nil {
		c.t.Fatalf("request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatalf("do %s %s: %v", method, path, err)
	}
	resp.Body.Close()
	return resp.StatusCode
}
