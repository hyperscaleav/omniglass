package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// upRef is the component a value came through: its name and label, and its id
// when the caller may view it (#3739).
type upRef struct {
	Name  string `json:"name"`
	ID    string `json:"id"`
	Label string `json:"label"`
}

// shown is the component as a reader reads it: its label, else its name;
// empty for none.
func (o *upRef) shown() string {
	switch {
	case o == nil:
		return ""
	case o.Label != "":
		return o.Label
	}
	return o.Name
}

// originBody is the value_origin block every value read carries (#2864).
type originBody struct {
	Kind        string   `json:"kind"`
	Label       string   `json:"label"`
	Summary     string   `json:"summary"`
	Driver      string   `json:"driver"`
	Polls       []string `json:"polls"`
	Listeners   []string `json:"listeners"`
	Endpoint    string   `json:"endpoint"`
	ManagedBy   *upRef   `json:"managed_by"`
	ScheduledBy *upRef   `json:"scheduled_by"`
	Rule        string   `json:"rule"`
	RuleID      string   `json:"rule_id"`
	Restricted  bool     `json:"restricted"`
}

// originSpec is the fixture driver: one poll, rooms, reading the room list and
// emitting a metric, a property and an event, so one driver shows all three
// lanes' origins. Its identity makes it a managing component when attached to a component
// a platform's rooms are observed through.
var originSpec = []byte(`{"version": 1, "transport": "http",
	"inputs": [{"name": "host", "kind": "string", "required": true}],
	"polls": [{"name": "rooms", "schedule": {"every": "30s"}, "request": {"path": "/api/rooms"},
		"records": "rooms", "record_key": {"key": "ucc-room-id", "extract": {"jsonpath": "id"}},
		"emits": [{"name": "participant-count", "extract": {"jsonpath": "n"}},
			{"name": "call-state", "extract": {"jsonpath": "s"}},
			{"name": "call-started", "message": {"value": "Meeting started"}}]}]}`)

type originRig struct {
	c      *apiClient
	gw     *storage.PG
	dsn    string
	ctx    context.Context
	owner  string
	system string // the system the managing component fans out to
	roomPC string // a component with its own endpoint on the fixture driver
}

func newOriginRig(t *testing.T) *originRig {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test needs Postgres + nats-server")
	}
	ctx := context.Background()
	dsn := seededDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	t.Cleanup(gw.Close)
	tok, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{Username: "root", SecretHash: hash, Prefix: prefix}); err != nil {
		t.Fatal(err)
	}
	all := scope.Set{All: true}
	for n, label := range map[string]string{"meetings-cloud": "Meetings Cloud", "room-pc": "", "bookings-cloud": "Booking Calendar"} {
		if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: n, Label: label}, all, all, all, all, all); err != nil {
			t.Fatalf("create %s: %v", n, err)
		}
	}
	for _, n := range []string{"boardroom", "huddle"} {
		if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: n}, all, all, all); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := gw.CreateDriver(ctx, "", storage.Driver{Name: "origin-rooms", Label: "Origin rooms", Version: "1.0.0", Spec: originSpec}); err != nil {
		t.Fatalf("create driver: %v", err)
	}
	drv := "origin-rooms"
	for _, n := range []string{"meetings-cloud", "room-pc", "bookings-cloud"} {
		comp := n
		if _, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Driver: &drv, Component: &comp, Inputs: map[string]string{"host": "10.0.0.9"}}, all); err != nil {
			t.Fatalf("attach %s: %v", n, err)
		}
	}
	if _, err := gw.CreateRelationship(ctx, "", storage.RelationshipSpec{Type: "manages", Upstream: "meetings-cloud",
		DownstreamKind: "system", Downstream: "boardroom", Key: "ucc-room-id", Value: "zr-1"},
		storage.RelationshipScopes{ComponentRead: all, ComponentUpdate: all, SystemRead: all, SystemUpdate: all, ComponentCommand: all}); err != nil {
		t.Fatalf("manage the boardroom: %v", err)
	}
	if _, err := gw.CreateRelationship(ctx, "", storage.RelationshipSpec{Type: "schedules", Upstream: "bookings-cloud",
		DownstreamKind: "system", Downstream: "huddle", Key: "ucc-room-id", Value: "cal-1"},
		storage.RelationshipScopes{ComponentRead: all, ComponentUpdate: all, SystemRead: all, SystemUpdate: all, ComponentCommand: all}); err != nil {
		t.Fatalf("schedule the huddle: %v", err)
	}
	busSrv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, gw)
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	t.Cleanup(busSrv.Shutdown)
	srv := httptest.NewServer(api.NewHandler(gw, api.WithTelemetryPublisher(busSrv)))
	t.Cleanup(srv.Close)
	return &originRig{c: &apiClient{t: t, ctx: ctx, base: srv.URL}, gw: gw, dsn: dsn, ctx: ctx, owner: tok, system: "boardroom", roomPC: "room-pc"}
}

func (r *originRig) componentID(t *testing.T, name string) string {
	t.Helper()
	return entityID(t, r.c, r.owner, "/components", name)
}

// fan lands one fanned sample on the system, through the managing component's own writer.
func (r *originRig) fan(t *testing.T) {
	t.Helper()
	managedBy := r.componentID(t, "meetings-cloud")
	sysID := entityID(t, r.c, r.owner, "/systems", r.system)
	w := storage.FanoutWriter(managedBy)
	if err := r.gw.InsertMetricSamples(r.ctx, w, []storage.MetricSampleWrite{{OwnerKind: "system", OwnerID: sysID, Key: "participant-count", Value: 7, Source: "meetings-cloud/http"}}); err != nil {
		t.Fatalf("fan a metric: %v", err)
	}
	if err := r.gw.InsertPropertySamples(r.ctx, w, []storage.PropertySampleWrite{{OwnerKind: "system", OwnerID: sysID, Key: "call-state", Value: "active", Source: "meetings-cloud/http"}}); err != nil {
		t.Fatalf("fan a property: %v", err)
	}
}

type metricOrigin struct {
	Name      string      `json:"metric_type_name"`
	Origin    *originBody `json:"value_origin"`
	Instances []struct {
		Origin *originBody `json:"value_origin"`
	} `json:"instances"`
}

func (r *originRig) metrics(t *testing.T, tok, path string) map[string]metricOrigin {
	t.Helper()
	var body struct {
		Metrics []metricOrigin `json:"metrics"`
	}
	if err := json.Unmarshal(r.c.do(tok, http.MethodGet, path, nil, http.StatusOK), &body); err != nil {
		t.Fatal(err)
	}
	out := map[string]metricOrigin{}
	for _, m := range body.Metrics {
		out[m.Name] = m
	}
	return out
}

type propOrigin struct {
	Name           string      `json:"property_type_name"`
	Origin         *originBody `json:"value_origin"`
	Reconciliation *struct {
		IsOrigin *originBody `json:"is_origin"`
	} `json:"reconciliation"`
}

func (r *originRig) props(t *testing.T, tok, path string) map[string]propOrigin {
	t.Helper()
	var body struct {
		Properties []propOrigin `json:"properties"`
	}
	if err := json.Unmarshal(r.c.do(tok, http.MethodGet, path, nil, http.StatusOK), &body); err != nil {
		t.Fatal(err)
	}
	out := map[string]propOrigin{}
	for _, p := range body.Properties {
		out[p.Name] = p
	}
	return out
}

func (r *originRig) push(t *testing.T, body map[string]any) {
	t.Helper()
	r.c.do(r.owner, http.MethodPost, "/telemetry:push", body, http.StatusAccepted)
}

// A polled metric names the driver and the poll that emit it and the endpoint
// that read it; the read's own sentence says so.
func TestPolledMetricNamesItsDriverAndPoll(t *testing.T) {
	t.Parallel()
	r := newOriginRig(t)
	r.push(t, map[string]any{"owner": map[string]any{"kind": "component", "ref": r.roomPC}, "source": "http",
		"metrics": []map[string]any{{"name": "participant-count", "value": 4}}})
	var o *originBody
	waitFor(t, "the polled sample", func() bool {
		o = r.metrics(t, r.owner, "/components/room-pc/metrics")["participant-count"].Origin
		return o != nil
	})
	if o.Kind != "polled" || o.Driver != "origin-rooms" || len(o.Polls) != 1 || o.Polls[0] != "rooms" || o.Endpoint != "http" || o.ManagedBy != nil {
		t.Fatalf("polled metric origin = %+v", o)
	}
	if o.Label != "origin-rooms, poll rooms" || o.Summary != "Read by origin-rooms' rooms poll over http." {
		t.Errorf("label %q, summary %q", o.Label, o.Summary)
	}
}

// A value a managing component fanned out to a system names the managing component it came through,
// on the metric and on the property.
func TestFannedValueNamesTheManager(t *testing.T) {
	t.Parallel()
	r := newOriginRig(t)
	r.fan(t)
	m := r.metrics(t, r.owner, "/systems/boardroom/metrics")["participant-count"].Origin
	if m == nil || m.Kind != "polled" || m.ManagedBy.shown() != "Meetings Cloud" || m.ScheduledBy != nil || m.Driver != "origin-rooms" || len(m.Polls) != 1 || m.Polls[0] != "rooms" || m.Restricted {
		t.Fatalf("fanned metric origin = %+v", m)
	}
	if m.Label != "origin-rooms, poll rooms, managed by Meetings Cloud" {
		t.Errorf("label %q", m.Label)
	}
	if m.ManagedBy.Name != "meetings-cloud" || m.ManagedBy.ID != r.componentID(t, "meetings-cloud") {
		t.Errorf("managed_by = %+v, want its name and its id for a caller who can read it (#3739)", m.ManagedBy)
	}
	p := r.props(t, r.owner, "/systems/boardroom/properties")["call-state"]
	if p.Origin != nil || p.Reconciliation == nil || p.Reconciliation.IsOrigin == nil || p.Reconciliation.IsOrigin.ManagedBy.shown() != "Meetings Cloud" || p.Reconciliation.IsOrigin.Polls[0] != "rooms" {
		t.Fatalf("fanned property origin = %+v / %+v", p.Origin, p.Reconciliation)
	}
}

// A value that came through a schedules relationship says scheduled by, and
// names no managing component (#3633): the word follows the relationship.
func TestAScheduledValueSaysScheduledBy(t *testing.T) {
	t.Parallel()
	r := newOriginRig(t)
	booking := r.componentID(t, "bookings-cloud")
	sysID := entityID(t, r.c, r.owner, "/systems", "huddle")
	w := storage.FanoutWriter(booking)
	if err := r.gw.InsertMetricSamples(r.ctx, w, []storage.MetricSampleWrite{{OwnerKind: "system", OwnerID: sysID, Key: "participant-count", Value: 3, Source: "bookings-cloud/http"}}); err != nil {
		t.Fatalf("fan a metric: %v", err)
	}
	if err := r.gw.InsertPropertySamples(r.ctx, w, []storage.PropertySampleWrite{{OwnerKind: "system", OwnerID: sysID, Key: "call-state", Value: "idle", Source: "bookings-cloud/http"}}); err != nil {
		t.Fatalf("fan a property: %v", err)
	}
	m := r.metrics(t, r.owner, "/systems/huddle/metrics")["participant-count"].Origin
	if m == nil || m.ScheduledBy.shown() != "Booking Calendar" || m.ManagedBy != nil {
		t.Fatalf("scheduled metric origin = %+v, want scheduled_by Booking Calendar and no managed_by", m)
	}
	if m.Label != "origin-rooms, poll rooms, scheduled by Booking Calendar" {
		t.Errorf("label %q", m.Label)
	}
	if want := "Read by origin-rooms' rooms poll. Scheduled by Booking Calendar, which reports on this as one of its records."; m.Summary != want {
		t.Errorf("summary %q, want %q", m.Summary, want)
	}
	p := r.props(t, r.owner, "/systems/huddle/properties")["call-state"]
	if p.Reconciliation == nil || p.Reconciliation.IsOrigin == nil || p.Reconciliation.IsOrigin.ScheduledBy.shown() != "Booking Calendar" || p.Reconciliation.IsOrigin.ManagedBy != nil {
		t.Fatalf("scheduled property origin = %+v", p.Reconciliation)
	}
}

// A declared property says declared; it names no driver.
func TestDeclaredPropertySaysDeclared(t *testing.T) {
	t.Parallel()
	r := newOriginRig(t)
	all := scope.Set{All: true}
	if _, err := r.gw.SetProperty(r.ctx, "", "component", r.roomPC, "video-input", "", json.RawMessage(`"hdmi1"`), all, all); err != nil {
		t.Fatal(err)
	}
	o := r.props(t, r.owner, "/components/room-pc/properties")["video-input"].Origin
	if o == nil || o.Kind != "declared" || o.Driver != "" || o.Label != "declared" || o.Summary != "Declared by an operator, not observed." {
		t.Fatalf("declared origin = %+v", o)
	}
}

// A calc rule's output names its rule, by name and id.
func TestCalcOutputNamesItsRule(t *testing.T) {
	t.Parallel()
	r := newOriginRig(t)
	all := scope.Set{All: true}
	if _, err := r.gw.CreateMetricType(r.ctx, "", storage.MetricTypeSpec{Name: "occupancy-load", DataType: "float"}); err != nil {
		t.Fatal(err)
	}
	rule, err := r.gw.CreateCalcRule(r.ctx, "", storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "room-occupancy", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "n", Key: "participant-count"}}, Reduce: rules.CalcReduce{Expr: "avg(n)"}, OutputKey: "occupancy-load"}, all)
	if err != nil {
		t.Fatal(err)
	}
	// A rule computes only where bound (#3256).
	if _, err := r.gw.CreateCalcRuleBinding(r.ctx, "", rules.OwnerComponent, "room-occupancy",
		storage.CalcRuleBindingSpec{CalcRulePoint: storage.CalcRulePoint{Component: r.roomPC}}, all, all, all); err != nil {
		t.Fatal(err)
	}
	r.push(t, map[string]any{"owner": map[string]any{"kind": "component", "ref": r.roomPC}, "source": "http",
		"metrics": []map[string]any{{"name": "participant-count", "value": 6}}})
	waitFor(t, "the calc output", func() bool {
		_, _ = r.gw.DrainCalcPending(r.ctx, 100)
		return r.metrics(t, r.owner, "/components/room-pc/metrics")["occupancy-load"].Origin != nil
	})
	o := r.metrics(t, r.owner, "/components/room-pc/metrics")["occupancy-load"].Origin
	if o.Kind != "calculated" || o.Rule != "room-occupancy" || o.RuleID != rule.ID || o.Summary != "Calculated by calc rule room-occupancy." {
		t.Fatalf("calc origin = %+v", o)
	}
}

// An event a driver's poll caught names that poll; one a rule derived names the rule.
func TestEventNamesItsDriverPoll(t *testing.T) {
	t.Parallel()
	r := newOriginRig(t)
	r.push(t, map[string]any{"owner": map[string]any{"kind": "component", "ref": r.roomPC}, "source": "http",
		"events": []map[string]any{{"name": "call-started", "message": "Meeting started", "ts": time.Now().UTC().Add(-time.Minute).Format(time.RFC3339)}}})
	var evs struct {
		Events []struct {
			Key    string      `json:"key"`
			Origin *originBody `json:"value_origin"`
		} `json:"events"`
	}
	waitFor(t, "the event", func() bool {
		evs.Events = nil
		_ = json.Unmarshal(r.c.do(r.owner, http.MethodGet, "/components/room-pc/events", nil, http.StatusOK), &evs)
		return len(evs.Events) > 0
	})
	o := evs.Events[0].Origin
	if o == nil || o.Kind != "polled" || o.Driver != "origin-rooms" || o.Polls[0] != "rooms" || o.Endpoint != "http" {
		t.Fatalf("event origin = %+v", o)
	}
}

// A caller who can read the system but not the managing component sees the managing component's name
// and nothing of its driver or endpoint.
func TestOriginWithholdsAManagerTheCallerCannotRead(t *testing.T) {
	t.Parallel()
	r := newOriginRig(t)
	r.fan(t)
	sysID := entityID(t, r.c, r.owner, "/systems", r.system)
	viewer := userWithGrants(t, r.ctx, r.dsn, "system-only", []grant{{role: "viewer", scopeKind: "system", scopeID: sysID}})
	m := r.metrics(t, viewer, "/systems/boardroom/metrics")["participant-count"].Origin
	if m == nil || !m.Restricted || m.ManagedBy.shown() != "Meetings Cloud" || m.ManagedBy.ID != "" || m.Driver != "" || m.Endpoint != "" || len(m.Polls) != 0 {
		t.Fatalf("restricted origin = %+v, want the managing component's name alone", m)
	}
}

// A table's row names the driver and the very poll that read its table.
func TestInstanceRowNamesThePollThatReadItsTable(t *testing.T) {
	t.Parallel()
	f := newTableFixture(t)
	f.read(t, map[string]float64{"ge-0/0/1": 1200}, "ge-0/0/1")
	var body struct {
		Keys []struct {
			Key       string `json:"key"`
			Instances []struct {
				Instance string      `json:"instance"`
				Origin   *originBody `json:"value_origin"`
			} `json:"instances"`
		} `json:"keys"`
	}
	if err := json.Unmarshal(f.c.do(f.owner, http.MethodGet, "/components/"+f.comp+"/instances", nil, http.StatusOK), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Keys) != 1 || len(body.Keys[0].Instances) != 1 {
		t.Fatalf("instances = %+v", body)
	}
	o := body.Keys[0].Instances[0].Origin
	if o == nil || o.Kind != "polled" || o.Driver != "port-table" || len(o.Polls) != 1 || o.Polls[0] != "ports" || o.Endpoint != "http" {
		t.Fatalf("a table row's origin = %+v", o)
	}
}

// A seeded sample's source is the seeder's tool name; the read says it was
// seeded by the scene and never names the tool (#2864).
func TestSeededMetricNamesTheSceneNotTheTool(t *testing.T) {
	t.Parallel()
	r := newOriginRig(t)
	r.push(t, map[string]any{"owner": map[string]any{"kind": "component", "ref": r.roomPC}, "source": "devseed-breadth",
		"metrics": []map[string]any{{"name": "participant-count", "value": 4}}})
	var o *originBody
	waitFor(t, "the seeded sample", func() bool {
		o = r.metrics(t, r.owner, "/components/room-pc/metrics")["participant-count"].Origin
		return o != nil
	})
	if o.Kind != "seeded" || o.Label != "seeded by the training scene" || strings.Contains(o.Summary, "devseed") {
		t.Fatalf("seeded origin = %+v", o)
	}
}
