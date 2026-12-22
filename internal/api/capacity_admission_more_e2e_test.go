package api_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
	"github.com/hyperscaleav/omniglass/sim/simhub"
)

// TestAdmissionBatchCreateAdmitsEverySystem: a batch adds its systems at once,
// so its response warns for all of them and a limit holds the whole batch.
func TestAdmissionBatchCreateAdmitsEverySystem(t *testing.T) {
	t.Parallel()
	r := newAdmissionRig(t, api.WithCapacityCosts(calibratedCosts()), api.WithCapacityDeployment(calibratedDeployment()))
	batch := func(names ...string) map[string]any {
		reqs := []map[string]any{}
		for _, n := range names {
			reqs = append(reqs, map[string]any{"name": n})
		}
		return map[string]any{"requests": reqs}
	}
	w := decode[struct {
		Warnings []warningWire `json:"capacity_warnings"`
	}](t, r.c.do(r.owner, http.MethodPost, "/systems:batchCreate", batch("b-1", "b-2"), http.StatusCreated))
	if len(w.Warnings) != 1 || w.Warnings[0].Queue != "calc_tick" || w.Warnings[0].UtilizationAfter < 1.99 {
		t.Fatalf("batch warnings = %+v, want calc_tick at two systems' load", w.Warnings)
	}
	in, err := r.gw.CapacityInputs(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	held := 0
	for _, n := range in.SystemsByType {
		held += n
	}
	r.c.do(r.owner, http.MethodPatch, "/settings/capacity", map[string]any{"plan_limit": map[string]any{"max_systems": held + 1}}, http.StatusOK)
	r.c.do(r.owner, http.MethodPost, "/systems:batchCreate", batch("b-3", "b-4"), http.StatusConflict)
	r.c.do(r.owner, http.MethodGet, "/systems/b-3", nil, http.StatusNotFound)
	r.c.do(r.owner, http.MethodPost, "/systems:batchCreate", batch("b-5"), http.StatusCreated)
}

// TestAdmissionProductLevelDriver: a driver set on a product loads every
// component of the product, so it warns and is refused by how many there are.
func TestAdmissionProductLevelDriver(t *testing.T) {
	t.Parallel()
	r := newAdmissionRig(t, api.WithCapacityCosts(calibratedCosts()), api.WithCapacityDeployment(calibratedDeployment()))
	r.c.do(r.owner, http.MethodPost, "/products", map[string]any{"name": "amp-p", "label": "Amp", "kind": "device", "component_type": "generic-device"}, http.StatusCreated)
	r.c.do(r.owner, http.MethodPost, "/products", map[string]any{"name": "empty-p", "label": "Empty", "kind": "device", "component_type": "generic-device"}, http.StatusCreated)
	all := scope.Set{All: true}
	p := "amp-p"
	for _, n := range []string{"pa-1", "pa-2", "pa-3"} {
		if _, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: n, ProductName: &p}, all, all, all, all, all); err != nil {
			t.Fatal(err)
		}
	}
	// A product nothing is built from adds no load.
	none := decode[struct {
		Warnings []warningWire `json:"capacity_warnings"`
	}](t, r.c.do(r.owner, http.MethodPatch, "/products/local/empty-p", map[string]any{"driver_id": "snmp-generic"}, http.StatusOK))
	if len(none.Warnings) != 0 {
		t.Errorf("a product with no components warned %+v", none.Warnings)
	}
	r.c.do(r.owner, http.MethodPatch, "/settings/capacity", map[string]any{"plan_limit": map[string]any{"max_utilization": map[string]any{"ingest": 1}}}, http.StatusOK)
	over := decode[struct {
		Limit string `json:"limit"`
		Queue string `json:"queue"`
	}](t, r.c.do(r.owner, http.MethodPatch, "/products/local/amp-p", map[string]any{"driver_id": "snmp-generic"}, http.StatusConflict))
	if over.Limit != "max_utilization" || over.Queue != "ingest" {
		t.Errorf("product driver problem = %+v", over)
	}
	r.c.do(r.owner, http.MethodDelete, "/settings/capacity", nil, http.StatusNoContent)
	w := decode[struct {
		Warnings []warningWire `json:"capacity_warnings"`
	}](t, r.c.do(r.owner, http.MethodPatch, "/products/local/amp-p", map[string]any{"driver_id": "snmp-generic"}, http.StatusOK))
	// snmp-generic: two emits a minute on each of three components, 0.1 samples a second at 600 s each.
	if len(w.Warnings) != 1 || w.Warnings[0].Queue != "ingest" || w.Warnings[0].UtilizationAfter < 59 || w.Warnings[0].UtilizationAfter > 61 {
		t.Errorf("product driver warnings = %+v, want ingest near 60 (3 components x 2 samples / 60 s x 600 s)", w.Warnings)
	}
}

// TestAdmissionCalcRulesPerSystemIsComputed: on a stock deployment the calc
// tick is forecast from the calc rules actually bound, so it is calibrated and
// binding a standard warns, with no deployment set by hand.
func TestAdmissionCalcRulesPerSystemIsComputed(t *testing.T) {
	t.Parallel()
	costs := calibratedCosts()
	costs.Operations[0].Millicores, costs.Operations[0].WallMs = 30000, 30000
	d := capacity.DefaultDeployment()
	d.EvaluatorConcurrency, d.IngestSlots = 1, 1
	r := newAdmissionRig(t, api.WithCapacityCosts(costs), api.WithCapacityDeployment(d))
	r.c.do(r.owner, http.MethodPost, "/metric-types", map[string]any{"name": "avg-temp", "data_type": "float"}, http.StatusCreated)
	r.c.do(r.owner, http.MethodPost, "/standards", map[string]any{"name": "busy", "label": "Busy"}, http.StatusCreated)
	if _, err := r.gw.SetSystemSlot(r.ctx, "", "standard", "busy", storage.SystemSlotSpec{Name: "left", Label: "left", Quorum: new(0)}); err != nil {
		t.Fatal(err)
	}
	r.c.do(r.owner, http.MethodPost, "/system-calc-rules", map[string]any{"name": "temp-mean",
		"inputs": []map[string]any{{"alias": "t", "key": "room-temperature"}}, "reduce": map[string]any{"expr": "avg(t)"}, "output_key": "avg-temp"}, http.StatusCreated)
	r.c.do(r.owner, http.MethodPost, "/system-calc-rules/local/temp-mean/bindings", map[string]any{"standard": "busy"}, http.StatusCreated)
	r.c.do(r.owner, http.MethodPost, "/systems", map[string]any{"name": "sys-a", "standard_id": "busy"}, http.StatusCreated)
	r.c.do(r.owner, http.MethodPost, "/systems", map[string]any{"name": "sys-b"}, http.StatusCreated)

	in, err := r.gw.CapacityInputs(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	systems := 0
	for _, n := range in.SystemsByType {
		systems += n
	}
	if want := 1 / float64(systems); in.CalcRulesPerSystem < want-1e-9 || in.CalcRulesPerSystem > want+1e-9 {
		t.Fatalf("calc rules per system = %v, want 1 bound evaluation over %d systems", in.CalcRulesPerSystem, systems)
	}
	view := decode[capacityWire](t, r.c.do(r.owner, http.MethodGet, "/platform/capacity", nil, http.StatusOK))
	for _, q := range view.Queues {
		if q.Queue == "calc_tick" && (!q.Calibrated || q.ForecastUtilization == nil) {
			t.Errorf("calc_tick on the live view = %+v, want a forecast from the bound rules", q)
		}
	}
	w := decode[warnedWire](t, r.c.do(r.owner, http.MethodPatch, "/systems/sys-b", map[string]any{"standard_id": "busy"}, http.StatusOK))
	if len(w.Warnings) != 1 || w.Warnings[0].Queue != "calc_tick" || w.Warnings[0].UtilizationAfter <= w.Warnings[0].UtilizationBefore {
		t.Errorf("standard bind warnings = %+v, want calc_tick up", w.Warnings)
	}
}

const portTableDriver = `{"version": 1, "transport": "http",
	"inputs": [{"name": "host", "kind": "string", "required": true}],
	"polls": [{"name": "ports", "schedule": {"every": "30s"}, "request": {"path": "/ports"},
		"records": "ports", "row": "port", "instance": {"jsonpath": "id"},
		"emits": [{"name": "fan-speed", "extract": {"jsonpath": "rpm"}}]}]}`

// TestAdmissionTablePollUsesObservedSamples: a driver that reads a table of
// rows is counted at its declared emits and labelled a lower bound until a task
// of the same driver has polled, then at the samples that task returned.
func TestAdmissionTablePollUsesObservedSamples(t *testing.T) {
	t.Parallel()
	r := newAdmissionRig(t, api.WithCapacityCosts(calibratedCosts()), api.WithCapacityDeployment(calibratedDeployment()))
	var spec map[string]any
	if err := jsonUnmarshal([]byte(portTableDriver), &spec); err != nil {
		t.Fatal(err)
	}
	r.c.do(r.owner, http.MethodPost, "/drivers", map[string]any{"name": "port-table", "label": "Port table", "spec": spec}, http.StatusCreated)
	all := scope.Set{All: true}
	for _, n := range []string{"sw-1", "sw-2"} {
		if _, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: n}, all, all, all, all, all); err != nil {
			t.Fatal(err)
		}
	}
	type wire struct {
		Warnings []struct {
			warningWire
			LowerBound bool `json:"lower_bound"`
		} `json:"capacity_warnings"`
	}
	attach := func(c string) wire {
		return decode[wire](t, r.c.do(r.owner, http.MethodPost, "/endpoints", map[string]any{"driver": "port-table", "component": c, "inputs": map[string]string{"host": "10.0.0.1"}}, http.StatusCreated))
	}
	first := attach("sw-1")
	if len(first.Warnings) != 1 || !first.Warnings[0].LowerBound {
		t.Fatalf("first attach warnings = %+v, want ingest labelled a lower bound", first.Warnings)
	}
	tasks, err := r.gw.ListTasks(r.ctx, all)
	if err != nil || len(tasks) == 0 {
		t.Fatalf("tasks = %v, %v", tasks, err)
	}
	server, err := r.gw.EnsureServerComponent(r.ctx, "admission-server")
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range tasks {
		if err := r.gw.RecordPlatformMetrics(r.ctx, []storage.PlatformMetric{{ComponentID: server, Key: writerclass.TaskPollSamples, Instance: task.ID, Value: 24, TS: nowUTC()}}); err != nil {
			t.Fatal(err)
		}
	}
	second := attach("sw-2")
	if len(second.Warnings) != 1 || second.Warnings[0].LowerBound {
		t.Fatalf("second attach warnings = %+v, want an observed figure, not a lower bound", second.Warnings)
	}
	d1 := first.Warnings[0].UtilizationAfter - first.Warnings[0].UtilizationBefore
	d2 := second.Warnings[0].UtilizationAfter - second.Warnings[0].UtilizationBefore
	if d2 < 20*d1 {
		t.Errorf("observed 24 samples a poll added %v against %v declared, want 24 times it", d2, d1)
	}
}

// TestAdmissionSimulatedSystemIsAdmitted: adding a planned simulated system
// adds a system and attaches its components to their drivers, so it warns on
// both, and a max_systems or an ingest limit refuses it whole.
func TestAdmissionSimulatedSystemIsAdmitted(t *testing.T) {
	t.Parallel()
	hub := &fakeHub{Registry: simhub.New()}
	hub.Pulled("site-a", collection.SimCapabilities{PortOffset: 10000}, nil)
	r := newAdmissionRig(t, api.WithSimHub(hub), api.WithCapacityCosts(calibratedCosts()), api.WithCapacityDeployment(calibratedDeployment()))
	storagetest.CreateShippedStandards(t, r.gw)
	all := scope.Set{All: true}
	if _, err := r.gw.CreateOutpost(r.ctx, "", storage.OutpostSpec{Name: "site-a"}, all, all); err != nil {
		t.Fatal(err)
	}
	body := map[string]any{"standard": "meeting-room", "system_type": "meeting"}
	r.create(t, "pre-existing", http.StatusCreated)
	in, err := r.gw.CapacityInputs(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	held := 0
	for _, n := range in.SystemsByType {
		held += n
	}
	r.c.do(r.owner, http.MethodPatch, "/settings/capacity", map[string]any{"plan_limit": map[string]any{"max_systems": held}}, http.StatusOK)
	r.c.do(r.owner, http.MethodPost, "/outposts/site-a/simulation/systems", body, http.StatusConflict)
	r.c.do(r.owner, http.MethodDelete, "/settings/capacity", nil, http.StatusNoContent)
	w := decode[struct {
		Warnings []warningWire `json:"capacity_warnings"`
	}](t, r.c.do(r.owner, http.MethodPost, "/outposts/site-a/simulation/systems", body, http.StatusCreated))
	queues := map[string]bool{}
	for _, x := range w.Warnings {
		queues[x.Queue] = true
	}
	if len(w.Warnings) != 2 || !queues["calc_tick"] || !queues["ingest"] {
		t.Errorf("simulated system warnings = %+v, want calc_tick (the system) and ingest (its attached drivers)", w.Warnings)
	}
	// Each staffed component is attached to its product's driver, the load a
	// driver attach is admitted for: under an ingest limit that refuses one
	// attach, the simulated system is refused too.
	r.c.do(r.owner, http.MethodPatch, "/settings/capacity", map[string]any{"plan_limit": map[string]any{"max_utilization": map[string]any{"ingest": 0.5}}}, http.StatusOK)
	r.c.do(r.owner, http.MethodPost, "/outposts/site-a/simulation/systems", body, http.StatusConflict)
}

// TestAdmissionSlotAttachIsADriverAttach: a create given slots that attach
// their components gives each a driver endpoint, the load POST /endpoints is
// admitted for. Under an ingest limit that refuses a driver attach, the
// create is refused too, and nothing lands; without the attach it lands.
func TestAdmissionSlotAttachIsADriverAttach(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	r := newAdmissionRigOn(t, labSeededDSN(t), api.WithLab(true), api.WithCapacityCosts(calibratedCosts()), api.WithCapacityDeployment(calibratedDeployment()))
	all := scope.Set{All: true}
	if _, err := r.gw.CreateOutpost(r.ctx, "", storage.OutpostSpec{Name: "edge-1"}, all, all); err != nil {
		t.Fatal(err)
	}
	r.c.do(r.owner, http.MethodPost, "/standards", map[string]any{"name": "huddle", "label": "Huddle"}, http.StatusCreated)
	r.c.do(r.owner, http.MethodPatch, "/standards/local/huddle/slots/touch", map[string]any{
		"label": "Touch", "quorum": 1, "accepted_types": []string{"touch-panel"}, "pinned_products": []string{"newtron-panel-7"},
	}, http.StatusOK)
	r.c.do(r.owner, http.MethodPatch, "/settings/capacity", map[string]any{"plan_limit": map[string]any{"max_utilization": map[string]any{"ingest": 0.5}}}, http.StatusOK)
	create := func(name string, attach bool, want int) {
		slot := map[string]any{"product": "newtron-panel-7"}
		if attach {
			slot["attach"] = []map[string]string{{"host": "10.30.0.5"}}
		}
		r.c.do(r.owner, http.MethodPost, "/systems", map[string]any{"name": name, "standard_id": "huddle", "outpost": "edge-1",
			"slots": map[string]any{"touch": slot}}, want)
	}
	create("attached", true, http.StatusConflict)
	r.c.do(r.owner, http.MethodGet, "/systems/attached", nil, http.StatusNotFound)
	create("unattached", false, http.StatusCreated)
	r.c.do(r.owner, http.MethodPost, "/systems:batchCreate", map[string]any{"requests": []map[string]any{{"name": "batched", "standard_id": "huddle",
		"outpost": "edge-1", "slots": map[string]any{"touch": map[string]any{"product": "newtron-panel-7", "attach": []map[string]string{{"host": "10.30.0.6"}}}}}}},
		http.StatusConflict)
	r.c.do(r.owner, http.MethodGet, "/systems/batched", nil, http.StatusNotFound)
}

// TestAdmissionRefusesAnOutboxPlanLimit: the outbox has no forecast (#3411),
// so a ceiling on it would refuse nothing; the setting is refused instead.
func TestAdmissionRefusesAnOutboxPlanLimit(t *testing.T) {
	t.Parallel()
	r := newAdmissionRig(t, api.WithCapacityCosts(calibratedCosts()), api.WithCapacityDeployment(calibratedDeployment()))
	body := r.c.do(r.owner, http.MethodPatch, "/settings/capacity", map[string]any{"plan_limit": map[string]any{"max_utilization": map[string]any{"outbox": 0.5}}}, http.StatusUnprocessableEntity)
	if !strings.Contains(string(body), "outbox") {
		t.Errorf("refusal does not name the outbox: %s", body)
	}
}
