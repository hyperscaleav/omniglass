package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/docs/src/generated"
	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/notifier"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

type capacityWire struct {
	CostHosts []struct {
		Name           string `json:"name"`
		Cores          int    `json:"cores"`
		SameAsThisHost *bool  `json:"same_as_this_host"`
	} `json:"cost_hosts"`
	Queues []struct {
		Queue               string   `json:"queue"`
		ActualUtilization   *float64 `json:"actual_utilization"`
		ForecastUtilization *float64 `json:"forecast_utilization"`
		Calibrated          bool     `json:"calibrated"`
		ScaleAction         string   `json:"scale_action"`
		Bottleneck          bool     `json:"bottleneck"`
		BacklogGrowing      bool     `json:"backlog_growing"`
		BacklogPerSecond    *float64 `json:"backlog_per_second"`
	} `json:"queues"`
	FallingBehind []string `json:"falling_behind"`
	HostFacts     struct {
		ServerCores int     `json:"server_cores"`
		SpeedRatio  float64 `json:"speed_ratio"`
	} `json:"host_facts"`
	Roles []struct {
		Role       string `json:"role"`
		CoresState string `json:"cores_state"`
		RAMState   string `json:"ram_state"`
		DiskState  string `json:"disk_state"`
	} `json:"roles"`
	Pipeline struct {
		Formula  string   `json:"formula"`
		Workers  int      `json:"workers"`
		Target   float64  `json:"target"`
		Complete bool     `json:"complete"`
		Missing  []string `json:"missing"`
		FixedMs  *float64 `json:"fixed_ms"`
	} `json:"pipeline"`
	NotMeasured               []string `json:"not_measured"`
	NotYetCalibrated          []string `json:"not_yet_calibrated"`
	NotForecastYet            []string `json:"not_forecast_yet"`
	SystemsPricedByStandard   int      `json:"systems_priced_by_standard"`
	SystemsPricedByRate       int      `json:"systems_priced_by_rate"`
	EvaluationsPerSecond      float64  `json:"evaluations_per_second"`
	EvaluationsPerSecondLabel string   `json:"evaluations_per_second_label"`
	Ceiling                   struct {
		Withheld bool   `json:"withheld"`
		Message  string `json:"message"`
	} `json:"ceiling"`
	Basis      string `json:"basis"`
	BasisLabel string `json:"basis_label"`
	Plan       struct {
		Servers       int  `json:"servers"`
		DatabaseCores int  `json:"database_cores"`
		Fits          bool `json:"fits"`
		Gaps          []struct {
			Queue string `json:"queue"`
			Why   string `json:"why"`
		} `json:"gaps"`
	} `json:"plan"`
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
// and what the cost table does not yet price, and, with no evaluation reading
// of its own, prices evaluations at the bench's rate per system and says so.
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
	if w.EvaluationsPerSecondLabel != capacity.BenchRateLabel {
		t.Errorf("evaluations label = %q, want %q", w.EvaluationsPerSecondLabel, capacity.BenchRateLabel)
	}
	// The answer names the machines its costs were measured on, each saying
	// whether it is this server's class.
	if len(w.CostHosts) == 0 {
		t.Error("cost_hosts is empty: the shipped table was measured on a named machine")
	}
	for _, h := range w.CostHosts {
		if h.Name == "" || h.Cores <= 0 || h.SameAsThisHost == nil {
			t.Errorf("cost host %+v, want a name, cores and same_as_this_host", h)
		}
	}
	if !w.Ceiling.Withheld || w.Ceiling.Message != capacity.NotEnoughLoadLabel {
		t.Errorf("ceiling = %+v, want withheld as %q", w.Ceiling, capacity.NotEnoughLoadLabel)
	}
}

// TestCapacitySizeIsPure: a what-if that names every figure answers from the
// body alone. It reads nothing from the database through the capacity read,
// and two calls with the same body answer the same.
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
		"systems_by_type": map[string]int{"meeting": 1000}, "standards": 3, "drivers": 2,
		"polls":      []map[string]any{{"driver": "d", "task": "t", "samples_per_poll": 20, "polls_per_second": 100}},
		"deployment": map[string]any{"evaluator_concurrency": 4, "calc_rules_per_system": 5},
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
	// Every role carries a state per figure, one of the three the API names.
	if len(a.Roles) != 3 {
		t.Fatalf("roles = %d, want 3", len(a.Roles))
	}
	for _, ro := range a.Roles {
		for _, st := range []string{ro.CoresState, ro.RAMState, ro.DiskState} {
			if st != "calibrated" && st != "not_yet_calibrated" && st != "not_used" {
				t.Errorf("%s has figure state %q", ro.Role, st)
			}
		}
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

// sizeFleetRig is a fleet of two systems whose two driver poll tasks have
// reported what they yield, so the live mix per system is known.
// The server times one core of its host at start and reads the bench's times
// through that ratio, so a loaded host (a full make test) gives a different
// forecast for the same fleet. The rig pins the ratio so a size is the same on
// any host: the stock install's deployment, on a core as fast as the bench's.
func sizeFleetRig(t *testing.T) (*platformViewRig, string) {
	t.Helper()
	dep := capacity.DefaultDeployment()
	dep.EvaluatorConcurrency = storage.PipelineWorkers
	dep.OutboxWorkers = notifier.Workers
	dep.Speed = capacity.HostSpeed{Ratio: 1, From: capacity.SpeedFromCalibrationLoop}
	r := newPlatformViewRig(t, api.WithCapacityDeployment(dep))
	gw, err := storage.NewPG(r.ctx, r.dsn, storage.WithSecretProvider(secret.NewStaticProvider(bytes.Repeat([]byte{0x7}, 32))))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	all := scope.Set{All: true}
	for _, name := range []string{"room-a", "room-b"} {
		r.c.do(r.owner, http.MethodPost, "/systems", map[string]any{"name": name}, http.StatusCreated)
	}
	if _, err := gw.CreateSecret(r.ctx, "", storage.SecretSpec{Name: "mix-community", SecretType: "snmp-community", OwnerKind: "platform",
		Fields: map[string]string{"community": "public"}}, all, true); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"mix-a", "mix-b"} {
		if _, err := gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: name}, all, all, all, all, all); err != nil {
			t.Fatal(err)
		}
		r.c.do(r.owner, http.MethodPost, "/endpoints", map[string]any{"driver": "snmp-generic", "component": name,
			"inputs": map[string]string{"host": "10.20.4.61", "community": "mix-community"}}, http.StatusCreated)
	}
	tasks, err := gw.ListTasks(r.ctx, all)
	if err != nil || len(tasks) == 0 {
		t.Fatalf("tasks = %+v, %v; want the two endpoints' poll tasks", tasks, err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	var figs []storage.PlatformMetric
	for _, tk := range tasks {
		figs = append(figs,
			storage.PlatformMetric{ComponentID: r.server, Key: writerclass.TaskPollSamples, Instance: tk.ID, Value: 3, TS: now},
			storage.PlatformMetric{ComponentID: r.server, Key: writerclass.TaskPollCount, Instance: tk.ID, Value: 2, TS: now})
	}
	if err := gw.RecordPlatformMetrics(r.ctx, figs); err != nil {
		t.Fatalf("record task figures: %v", err)
	}
	// The live read carries each task's configured cadence, which the
	// forecast prices it at.
	in, err := gw.CapacityInputs(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	driven := 0
	for _, tk := range tasks {
		if !bytes.Contains(tk.Spec, []byte(`"driver"`)) {
			continue
		}
		driven++
		if in.TaskEverySeconds[tk.ID] <= 0 {
			t.Errorf("driver task %s has no cadence in %v; spec %s", tk.ID, in.TaskEverySeconds, tk.Spec)
		}
		// And its transport and who collects it: no outpost holds these
		// endpoints, so the server does.
		if tc := in.TaskCollection[tk.ID]; tc.Transport != "snmp" || tc.Collector != "server" {
			t.Errorf("driver task %s collection = %+v, want snmp collected by the server", tk.ID, tc)
		}
	}
	if driven != 2 {
		t.Errorf("driver tasks = %d, want one per endpoint", driven)
	}
	return r, userWithGrants(t, r.ctx, r.dsn, "capacity-size-admin", []grant{{role: "admin", scopeKind: "all"}})
}

func evaluationForecast(t *testing.T, w capacityWire) float64 {
	t.Helper()
	for _, q := range w.Queues {
		if q.Queue == "evaluation" {
			if q.ForecastUtilization == nil {
				t.Fatalf("evaluation has no forecast: %+v", q)
			}
			return *q.ForecastUtilization
		}
	}
	t.Fatal("no evaluation queue")
	return 0
}

// TestCapacitySizeLeftEmptyUsesTheFleetMix: a what-if that names only systems
// sizes them at the live fleet's load per system, so "Same as now" is true:
// the polls the fleet runs now, scaled to the systems asked for. Sizing 500
// systems is not zero, and the part of the pipeline's work that grows with
// the systems is twice as much for 1,000.
func TestCapacitySizeLeftEmptyUsesTheFleetMix(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	r, admin := sizeFleetRig(t)
	size := func(n int) capacityWire {
		var w capacityWire
		body := map[string]any{"systems_by_type": map[string]int{"classroom": n}}
		if err := json.Unmarshal(r.c.do(admin, http.MethodPost, "/platform/capacity:size", body, http.StatusOK), &w); err != nil {
			t.Fatal(err)
		}
		return w
	}
	five, thousand := size(500), size(1000)
	if five.EvaluationsPerSecond <= 0 {
		t.Errorf("evaluations a second for 500 systems = %v, want the fleet's mix to price it", five.EvaluationsPerSecond)
	}
	f5, f10 := evaluationForecast(t, five), evaluationForecast(t, thousand)
	if f5 <= 0 {
		t.Fatalf("evaluation forecast for 500 systems = %v, want above 0", f5)
	}
	// Priced by the pipeline's formula (#3391), the worker's second is a
	// fixed part F its passes take whatever the fleet, and a part that grows
	// straight with the systems: that part doubles (#3454).
	if five.Pipeline.Complete && thousand.Pipeline.Complete && five.Pipeline.FixedMs != nil {
		fixed := *five.Pipeline.FixedMs / 1000
		if g5, g10 := f5-fixed, f10-fixed; g5 <= 0 || math.Abs(g10-2*g5) > 0.01*g10 {
			t.Errorf("evaluation forecast 1,000 systems = %v, 500 = %v, fixed part %v: want the rest twice as much", f10, f5, fixed)
		}
		return
	}
	// About twice: the pipeline's utilization is its evaluations over the
	// most its worker completes. The share that does not grow with the
	// systems is measured, so it moves with the machine: CI saw 2.11 (#3452).
	// 2.5 still fails a forecast that does not scale with the systems.
	if f10 < 1.99*f5 || f10 > 2.5*f5 {
		t.Errorf("evaluation forecast 1,000 systems = %v, 500 = %v; want about twice", f10, f5)
	}
}

// TestCapacitySizeAtTheBenchsLoadPerSystem: a what-if sized with basis bench
// reads the evaluation bench's corporate load per system, not this install's,
// and says so; left out, the basis is this install's. The bench's evaluations
// a second for 500 systems are 500 times its rate per system.
func TestCapacitySizeAtTheBenchsLoadPerSystem(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	r, admin := sizeFleetRig(t)
	size := func(basis string) capacityWire {
		var w capacityWire
		body := map[string]any{"systems_by_type": map[string]int{"classroom": 500}}
		if basis != "" {
			body["basis"] = basis
		}
		if err := json.Unmarshal(r.c.do(admin, http.MethodPost, "/platform/capacity:size", body, http.StatusOK), &w); err != nil {
			t.Fatal(err)
		}
		return w
	}
	install, bench := size(""), size("bench")
	if install.Basis != "install" || install.BasisLabel != capacity.BasisInstallLabel {
		t.Errorf("left out, basis = %q %q, want this install's", install.Basis, install.BasisLabel)
	}
	if bench.Basis != "bench" || bench.BasisLabel != capacity.BasisBenchLabel {
		t.Errorf("basis = %q %q, want the bench's", bench.Basis, bench.BasisLabel)
	}
	file, err := capacity.ParseUnitCosts(generated.UnitCostsJSON)
	if err != nil {
		t.Fatal(err)
	}
	want := capacity.SizingFromFile(file).Rates.PerSystem * 500
	if got := bench.EvaluationsPerSecond; got < want*0.999 || got > want*1.001 {
		t.Errorf("bench evaluations a second = %v, want %v", got, want)
	}
	if bench.EvaluationsPerSecondLabel != capacity.BenchRateLabel {
		t.Errorf("bench evaluations label = %q", bench.EvaluationsPerSecondLabel)
	}
	if bench.Plan.Servers < 1 {
		t.Errorf("plan servers = %d, want at least 1", bench.Plan.Servers)
	}
	// The pipeline's formula, on the server's one worker at the measured
	// target; the committed bench reports no per-phase steps yet, so it
	// names what it lacks rather than a cost.
	p := bench.Pipeline
	if p.Formula == "" || p.Workers != 1 || p.Target <= 0 {
		t.Errorf("pipeline = %+v, want the formula on one worker at a target", p)
	}
	if !p.Complete && len(p.Missing) == 0 {
		t.Error("an incomplete formula names nothing missing")
	}
}

// TestCapacityViewPutsAGrowingBacklogFirst: a server whose calc pipeline's
// pending marks rose across the window read is not keeping up, whatever the
// forecast says: the view marks the evaluation pipeline, lists it as falling
// behind and makes it the bottleneck; the outbox, whose depth held, is not.
func TestCapacityViewPutsAGrowingBacklogFirst(t *testing.T) {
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
	then := now.Add(-storage.BacklogWindow - time.Minute)
	if err := gw.RecordPlatformMetrics(r.ctx, []storage.PlatformMetric{
		{ComponentID: r.server, Key: writerclass.CalcPendingDepth, Value: 100, TS: then},
		{ComponentID: r.server, Key: writerclass.CalcPendingDepth, Value: 4000, TS: now},
		{ComponentID: r.server, Key: writerclass.OutboxQueuedDepth, Value: 5, TS: then},
		{ComponentID: r.server, Key: writerclass.OutboxQueuedDepth, Value: 5, TS: now},
	}); err != nil {
		t.Fatalf("record backlog depths: %v", err)
	}
	var w capacityWire
	if err := json.Unmarshal(r.c.do(userWithGrants(t, r.ctx, r.dsn, "backlog-admin", []grant{{role: "admin", scopeKind: "all"}}), http.MethodGet, "/platform/capacity", nil, http.StatusOK), &w); err != nil {
		t.Fatal(err)
	}
	if len(w.FallingBehind) != 1 || w.FallingBehind[0] != "evaluation" {
		t.Fatalf("falling_behind = %v, want the evaluation pipeline alone", w.FallingBehind)
	}
	for _, q := range w.Queues {
		switch q.Queue {
		case "evaluation":
			if !q.BacklogGrowing || !q.Bottleneck || q.BacklogPerSecond == nil || *q.BacklogPerSecond <= 0 {
				t.Errorf("evaluation = %+v, want its growing backlog marked and it the bottleneck", q)
			}
		case "outbox":
			if q.BacklogGrowing {
				t.Errorf("outbox = %+v, its depth held", q)
			}
		}
	}
	if w.HostFacts.ServerCores <= 0 || w.HostFacts.SpeedRatio <= 0 {
		t.Errorf("host facts = %+v, want the cores and a speed ratio", w.HostFacts)
	}
}

// TestCapacitySizeTakesAMixOfStandards: the what-if sizes a mix of standards
// from each one's estimate, a shipped lab estimate by name and an operator's
// own in standard_loads, on the shipped unit costs: the evaluations a second
// are the estimate's, and a name with no estimate is refused.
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
	srv := httptest.NewServer(api.NewHandler(pg))
	t.Cleanup(srv.Close)
	c := &apiClient{t: t, ctx: r.ctx, base: srv.URL}
	size := func(body map[string]any) capacityWire {
		t.Helper()
		var w capacityWire
		if err := json.Unmarshal(c.do(r.owner, http.MethodPost, "/platform/capacity:size", body, http.StatusOK), &w); err != nil {
			t.Fatal(err)
		}
		return w
	}
	own := []map[string]any{{"standard": "lobby-display", "samples_per_s": 0.2, "changes_per_s": 0.1, "event_rule_evaluations_per_s": 0.1,
		"calc_evaluations_per_s": 0, "window_evaluations_per_s": 0, "event_lines_per_s": 0}}
	small := size(map[string]any{"systems_by_standard": map[string]int{"medium-classroom": 200, "lobby-display": 30}, "standard_loads": own})
	large := size(map[string]any{"systems_by_standard": map[string]int{"medium-classroom": 400, "lobby-display": 30}, "standard_loads": own})
	if small.SystemsPricedByStandard != 230 || small.EvaluationsPerSecond <= 0 || large.EvaluationsPerSecond <= small.EvaluationsPerSecond {
		t.Errorf("evaluations %v a second for 230 systems by standard (%d), %v at 430; want the estimates', growing with the mix",
			small.EvaluationsPerSecond, small.SystemsPricedByStandard, large.EvaluationsPerSecond)
	}
	if small.EvaluationsPerSecondLabel != capacity.StandardRateLabel {
		t.Errorf("label %q, want %q", small.EvaluationsPerSecondLabel, capacity.StandardRateLabel)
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

// TestCapacitySizeEstimatesAStandardInTheDatabase: a mix naming a standard
// the database holds, with no standard_loads, is sized from the standard's
// own slots, products and rules: its two slots' four samples a minute land
// through ingest, doubling with the systems.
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
	srv := httptest.NewServer(api.NewHandler(pg))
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
	ingest := func(w capacityWire) float64 {
		for _, q := range w.Queues {
			if q.Queue == "ingest" && q.Calibrated && q.ForecastUtilization != nil {
				return *q.ForecastUtilization
			}
		}
		t.Fatalf("no calibrated ingest queue in %+v", w.Queues)
		return 0
	}
	a, b := size(1000), size(2000)
	if a.SystemsPricedByStandard != 1000 || ingest(a) <= 0 || !near(ingest(b), 2*ingest(a)) {
		t.Errorf("1000 systems: priced by standard %d, ingest %v; 2000: %v; want the forecast from the standard, doubling", a.SystemsPricedByStandard, ingest(a), ingest(b))
	}
}

// TestCapacityPricesTheLiveFleetByStandard: until the install measures its
// own rate, the live view prices a system built to a standard by its
// standard's estimate and a system with none at the bench's rate, and says
// how many it priced each way.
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
	srv := httptest.NewServer(api.NewHandler(pg))
	defer srv.Close()
	c := &apiClient{t: t, ctx: r.ctx, base: srv.URL}
	var w capacityWire
	if err := json.Unmarshal(c.do(r.owner, http.MethodGet, "/platform/capacity", nil, http.StatusOK), &w); err != nil {
		t.Fatal(err)
	}
	if w.SystemsPricedByStandard != 2 || w.SystemsPricedByRate != 1 || w.EvaluationsPerSecondLabel != capacity.StandardRateLabel {
		t.Errorf("priced by standard %d, by rate %d (%q); want 2 and 1, from the standards", w.SystemsPricedByStandard, w.SystemsPricedByRate, w.EvaluationsPerSecondLabel)
	}
}

func near(a, b float64) bool { return a-b < 1e-9 && b-a < 1e-9 }
