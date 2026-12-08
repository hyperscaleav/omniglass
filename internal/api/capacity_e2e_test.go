package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

type capacityWire struct {
	Queues []struct {
		Queue               string   `json:"queue"`
		ActualUtilization   *float64 `json:"actual_utilization"`
		ForecastUtilization *float64 `json:"forecast_utilization"`
		Calibrated          bool     `json:"calibrated"`
		ScaleAction         string   `json:"scale_action"`
	} `json:"queues"`
	NotMeasured               []string `json:"not_measured"`
	NotYetCalibrated          []string `json:"not_yet_calibrated"`
	NotForecastYet            []string `json:"not_forecast_yet"`
	EvaluationsPerSecondLabel string   `json:"evaluations_per_second_label"`
	SystemsPricedByStandard   int      `json:"systems_priced_by_standard"`
	SystemsPricedPerSample    int      `json:"systems_priced_per_sample"`
	Ceiling                   struct {
		Withheld bool   `json:"withheld"`
		Message  string `json:"message"`
	} `json:"ceiling"`
}

// countingGateway counts the capacity reads a request makes.
type countingGateway struct {
	storage.Gateway
	reads atomic.Int64
}

func (g *countingGateway) CapacityInputs(ctx context.Context) (*storage.CapacityInputs, error) {
	g.reads.Add(1)
	return g.Gateway.CapacityInputs(ctx)
}

// TestCapacityRoutesRefuseWithoutAFleetWidePlatformRead: both routes are the
// Platform health page's gate, so a holder of no platform:read or only a
// location-scoped one is a 403 on each.
func TestCapacityRoutesRefuseWithoutAFleetWidePlatformRead(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	r := newPlatformViewRig(t)
	hq := r.location(t, "hq")
	none := userWithGrants(t, r.ctx, r.dsn, "no-platform-read", []grant{{role: "component-reader", scopeKind: "all"}})
	located := userWithGrants(t, r.ctx, r.dsn, "hq-viewer", []grant{{role: "outpost-reader", scopeKind: "location", scopeID: hq}})
	for _, tok := range []string{none, located} {
		r.c.do(tok, http.MethodGet, "/platform/capacity", nil, http.StatusForbidden)
		r.c.do(tok, http.MethodPost, "/platform/capacity:size", map[string]any{}, http.StatusForbidden)
	}
}

// TestCapacityViewServesTheQueuesAndWhatItCannotSay: the live view lists every
// measured queue with its actual from the latest window, the unmeasured queues
// and what the cost table does not yet price, and labels the evaluation rate
// an upper bound.
func TestCapacityViewServesTheQueuesAndWhatItCannotSay(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	r := newPlatformViewRig(t)
	gw, err := storage.NewPG(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	now := time.Now().UTC().Truncate(time.Second)
	if err := gw.RecordPlatformMetrics(r.ctx, []storage.PlatformMetric{
		{ComponentID: r.server, Key: writerclass.QueueArrivalRate, Instance: "ingest", Value: 50, TS: now},
		{ComponentID: r.server, Key: writerclass.QueueServiceTime, Instance: "ingest", Value: 20, TS: now},
		{ComponentID: r.server, Key: writerclass.QueueWorkers, Instance: "ingest", Value: 4, TS: now},
	}); err != nil {
		t.Fatalf("record queue figures: %v", err)
	}
	var w capacityWire
	if err := json.Unmarshal(r.c.do(userWithGrants(t, r.ctx, r.dsn, "capacity-admin", []grant{{role: "admin", scopeKind: "all"}}), http.MethodGet, "/platform/capacity", nil, http.StatusOK), &w); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, q := range w.Queues {
		seen[q.Queue] = true
		if q.Queue == "ingest" {
			if q.ActualUtilization == nil || *q.ActualUtilization < 0.249 || *q.ActualUtilization > 0.251 {
				t.Errorf("ingest actual = %v, want 0.25 (50/s x 20 ms / 4)", q.ActualUtilization)
			}
		}
	}
	for _, name := range []string{"ingest", "evaluation", "calc_tick", "outbox", "database_pool"} {
		if !seen[name] {
			t.Errorf("queue %s missing from %+v", name, w.Queues)
		}
	}
	if len(w.NotMeasured) != 2 || w.NotMeasured[0] != "worklist_pool" || w.NotMeasured[1] != "outpost_poll" {
		t.Errorf("not_measured = %v, want the worklist and outpost poll pools", w.NotMeasured)
	}
	if len(w.NotYetCalibrated) == 0 {
		t.Error("not_yet_calibrated is empty: the table prices nothing the model needs yet")
	}
	if w.EvaluationsPerSecondLabel != capacity.UpperBoundLabel {
		t.Errorf("evaluations label = %q, want %q", w.EvaluationsPerSecondLabel, capacity.UpperBoundLabel)
	}
	if !w.Ceiling.Withheld || w.Ceiling.Message != capacity.NotEnoughLoadLabel {
		t.Errorf("ceiling = %+v, want withheld as %q", w.Ceiling, capacity.NotEnoughLoadLabel)
	}
}

// TestCapacitySizeIsPure: the what-if answers from the body alone. It reads
// nothing from the database through the capacity read, and two calls with the
// same body answer the same.
func TestCapacitySizeIsPure(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	r := newPlatformViewRig(t)
	pg, err := storage.NewPG(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pg.Close)
	gw := &countingGateway{Gateway: pg}
	srv := httptest.NewServer(api.NewHandler(gw))
	t.Cleanup(srv.Close)
	c := &apiClient{t: t, ctx: r.ctx, base: srv.URL}
	body := map[string]any{
		"systems_by_type": map[string]int{"meeting": 1000}, "standards": 3,
		"polls":      []map[string]any{{"driver": "d", "task": "t", "samples_per_poll": 20, "polls_per_second": 100}},
		"deployment": map[string]any{"evaluator_concurrency": 4},
	}
	first := c.do(r.owner, http.MethodPost, "/platform/capacity:size", body, http.StatusOK)
	second := c.do(r.owner, http.MethodPost, "/platform/capacity:size", body, http.StatusOK)
	var a, b capacityWire
	if err := json.Unmarshal(first, &a); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(second, &b); err != nil {
		t.Fatal(err)
	}
	if len(a.Queues) == 0 || len(a.Queues) != len(b.Queues) {
		t.Fatalf("queues = %d then %d, want the same non-empty set", len(a.Queues), len(b.Queues))
	}
	for _, q := range a.Queues {
		if q.ActualUtilization != nil {
			t.Errorf("%s has an actual in a what-if", q.Queue)
		}
	}
	if n := gw.reads.Load(); n != 0 {
		t.Errorf("the what-if made %d capacity reads, want 0", n)
	}
	c.do(r.owner, http.MethodGet, "/platform/capacity", nil, http.StatusOK)
	if n := gw.reads.Load(); n != 1 {
		t.Errorf("the live view made %d capacity reads, want 1", n)
	}
}

// TestCapacityListsATaskNeverPolledAsNotForecastYet: the live view reads the
// tasks, so a task with no poll figure is listed as not forecast yet and adds
// nothing to the forecast, while a task that has polled is not listed.
func TestCapacityListsATaskNeverPolledAsNotForecastYet(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	r := newPlatformViewRig(t)
	gw, err := storage.NewPG(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	all := scope.Set{All: true}
	for _, name := range []string{"cam-a", "cam-b"} {
		if _, err := gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: name}, all, all, all, all, all); err != nil {
			t.Fatal(err)
		}
		r.c.do(r.owner, http.MethodPost, "/endpoints", map[string]any{"transport": "icmp", "component": name, "params": map[string]any{"target": "127.0.0.1"}}, http.StatusCreated)
	}
	tasks, err := gw.ListTasks(r.ctx, all)
	if err != nil || len(tasks) != 2 {
		t.Fatalf("tasks = %+v, %v; want the two endpoints' poll tasks", tasks, err)
	}
	polled, never := tasks[0].ID, tasks[1].ID
	now := time.Now().UTC().Truncate(time.Second)
	if err := gw.RecordPlatformMetrics(r.ctx, []storage.PlatformMetric{
		{ComponentID: r.server, Key: writerclass.TaskPollSamples, Instance: polled, Value: 3, TS: now},
		{ComponentID: r.server, Key: writerclass.TaskPollCount, Instance: polled, Value: 6, TS: now},
	}); err != nil {
		t.Fatalf("record task figures: %v", err)
	}
	admin := userWithGrants(t, r.ctx, r.dsn, "capacity-tasks-admin", []grant{{role: "admin", scopeKind: "all"}})
	var w capacityWire
	if err := json.Unmarshal(r.c.do(admin, http.MethodGet, "/platform/capacity", nil, http.StatusOK), &w); err != nil {
		t.Fatal(err)
	}
	if len(w.NotForecastYet) != 1 || w.NotForecastYet[0] != "/"+never {
		t.Errorf("not_forecast_yet = %v, want only the never-polled task %q", w.NotForecastYet, "/"+never)
	}
}

// TestCapacitySizeTakesAMixOfStandards: the what-if sizes a mix of standards
// from each one's estimated work: a shipped lab estimate by name, and an
// operator's own standard by the estimate in the body. More systems of a
// standard load the evaluation queue more; a standard with no estimate is
// refused.
func TestCapacitySizeTakesAMixOfStandards(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	r := newPlatformViewRig(t)
	pg, err := storage.NewPG(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pg.Close)
	costs := capacity.SizingCosts{Database: capacity.DatabaseCosts{State: capacity.Missing}}
	for _, k := range capacity.WorkKinds() {
		costs.Work = append(costs.Work, capacity.WorkCost{Kind: k, Millicores: 1, DBMs: 0.1, State: capacity.Calibrated})
	}
	srv := httptest.NewServer(api.NewHandler(pg, api.WithCapacityCosts(costs)))
	t.Cleanup(srv.Close)
	c := &apiClient{t: t, ctx: r.ctx, base: srv.URL}
	eval := func(body map[string]any) float64 {
		t.Helper()
		var w capacityWire
		if err := json.Unmarshal(c.do(r.owner, http.MethodPost, "/platform/capacity:size", body, http.StatusOK), &w); err != nil {
			t.Fatal(err)
		}
		for _, q := range w.Queues {
			if q.Queue == "evaluation" {
				if !q.Calibrated || q.ForecastUtilization == nil {
					t.Fatalf("evaluation %+v, want a forecast from the work costs", q)
				}
				return *q.ForecastUtilization
			}
		}
		t.Fatal("no evaluation queue")
		return 0
	}
	own := []map[string]any{{"standard": "lobby-display", "samples_per_s": 0.2, "changes_per_s": 0.1, "event_rule_evaluations_per_s": 0.1,
		"calc_evaluations_per_s": 0, "window_evaluations_per_s": 0, "event_lines_per_s": 0}}
	small := eval(map[string]any{"systems_by_standard": map[string]int{"medium-classroom": 200, "lobby-display": 30}, "standard_loads": own})
	large := eval(map[string]any{"systems_by_standard": map[string]int{"medium-classroom": 400, "lobby-display": 30}, "standard_loads": own})
	if small <= 0 || large <= small {
		t.Errorf("evaluation forecast %v at 200 and %v at 400; want it to grow with the mix", small, large)
	}
	c.do(r.owner, http.MethodPost, "/platform/capacity:size", map[string]any{"systems_by_standard": map[string]int{"no-such-standard": 1}}, http.StatusUnprocessableEntity)
}

// seedOwnStandard writes, as an operator would, a driver polling two keys
// every 30 s, a product on it and a standard of two slots pinned to it.
func seedOwnStandard(t *testing.T, ctx context.Context, gw *storage.PG) {
	t.Helper()
	spec := []byte(`{"version": 1, "transport": "snmp",
		"inputs": [{"name": "host", "kind": "string", "required": true}, {"name": "community", "kind": "secret", "secret_type": "snmp-community", "required": true}],
		"polls": [{"name": "scalars", "schedule": {"every": "30s"}, "request": {"get": ["1.3.6.1.2.1.1.1.0", "1.3.6.1.2.1.1.3.0"]},
			"emits": [{"name": "model-number", "extract": {"oid": "1.3.6.1.2.1.1.1.0"}}, {"name": "uptime", "extract": {"oid": "1.3.6.1.2.1.1.3.0"}}]}]}`)
	drv, err := gw.CreateDriver(ctx, "", storage.Driver{Name: "own-driver", Label: "Own driver", Version: "1.0.0", Spec: spec})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateProduct(ctx, "", storage.Product{Name: "own-box", Label: "Own box", DriverID: &drv.ID, Kind: "device"}); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateStandard(ctx, "", storage.Standard{Name: "own-standard", Label: "Own standard"}); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"head", "tail"} {
		if _, err := gw.SetSystemSlot(ctx, "", "standard", "own-standard", storage.SystemSlotSpec{Name: s, Quorum: 1, PinnedProducts: []string{"own-box"}}); err != nil {
			t.Fatal(err)
		}
	}
}

// workCosts prices every kind of work, so a load from rates is calibrated.
func workCosts() capacity.SizingCosts {
	costs := capacity.SizingCosts{Database: capacity.DatabaseCosts{State: capacity.Missing}}
	for _, k := range capacity.WorkKinds() {
		costs.Work = append(costs.Work, capacity.WorkCost{Kind: k, Millicores: 1, DBMs: 0.1, State: capacity.Calibrated})
	}
	return costs
}

// TestCapacitySizeEstimatesAStandardInTheDatabase: a mix naming a standard
// the database holds, with no standard_loads, is sized from the standard's
// own slots, products and rules; the response counts those systems as
// priced by their standard.
func TestCapacitySizeEstimatesAStandardInTheDatabase(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	r := newPlatformViewRig(t)
	pg, err := storage.NewPG(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pg.Close)
	seedOwnStandard(t, r.ctx, pg)
	srv := httptest.NewServer(api.NewHandler(pg, api.WithCapacityCosts(workCosts())))
	t.Cleanup(srv.Close)
	c := &apiClient{t: t, ctx: r.ctx, base: srv.URL}
	size := func(n int) capacityWire {
		t.Helper()
		var w capacityWire
		if err := json.Unmarshal(c.do(r.owner, http.MethodPost, "/platform/capacity:size", map[string]any{"systems_by_standard": map[string]int{"own-standard": n}}, http.StatusOK), &w); err != nil {
			t.Fatal(err)
		}
		return w
	}
	eval := func(w capacityWire) float64 {
		for _, q := range w.Queues {
			if q.Queue == "evaluation" && q.Calibrated && q.ForecastUtilization != nil {
				return *q.ForecastUtilization
			}
		}
		t.Fatalf("no calibrated evaluation queue in %+v", w.Queues)
		return 0
	}
	a, b := size(1000), size(2000)
	if a.SystemsPricedByStandard != 1000 || eval(a) <= 0 || !near(eval(b), 2*eval(a)) {
		t.Errorf("1000 systems: priced by standard %d, evaluation %v; 2000: %v; want the forecast from the standard, doubling", a.SystemsPricedByStandard, eval(a), eval(b))
	}
}

// TestCapacityPricesTheLiveFleetByStandard: the live view prices a system
// built to a standard by its standard's estimate and a system with none per
// sample, and says how many it priced each way.
func TestCapacityPricesTheLiveFleetByStandard(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	r := newPlatformViewRig(t)
	pg, err := storage.NewPG(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pg.Close)
	seedOwnStandard(t, r.ctx, pg)
	all := scope.Set{All: true}
	std := "own-standard"
	for _, n := range []string{"built-1", "built-2"} {
		if _, err := pg.CreateSystem(r.ctx, "", storage.SystemSpec{Name: n, StandardID: &std}, all, all, all); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pg.CreateSystem(r.ctx, "", storage.SystemSpec{Name: "loose"}, all, all, all); err != nil {
		t.Fatal(err)
	}
	read := func(gw storage.Gateway, opts ...api.Option) capacityWire {
		t.Helper()
		srv := httptest.NewServer(api.NewHandler(gw, opts...))
		defer srv.Close()
		c := &apiClient{t: t, ctx: r.ctx, base: srv.URL}
		var w capacityWire
		if err := json.Unmarshal(c.do(r.owner, http.MethodGet, "/platform/capacity", nil, http.StatusOK), &w); err != nil {
			t.Fatal(err)
		}
		return w
	}
	w := read(pg, api.WithCapacityCosts(workCosts()))
	if w.SystemsPricedByStandard != 2 || w.SystemsPricedPerSample != 1 {
		t.Errorf("priced by standard %d, per sample %d; want 2 and 1", w.SystemsPricedByStandard, w.SystemsPricedPerSample)
	}
	// With no unit cost of work yet, every system is priced per sample.
	if w := read(pg); w.SystemsPricedByStandard != 0 || w.SystemsPricedPerSample != 3 {
		t.Errorf("uncalibrated: priced by standard %d, per sample %d; want 0 and 3", w.SystemsPricedByStandard, w.SystemsPricedPerSample)
	}
}

func near(a, b float64) bool { return a-b < 1e-9 && b-a < 1e-9 }
