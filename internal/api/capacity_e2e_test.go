package api_test

import (
	"bytes"
	"context"
	"encoding/json"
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
		ForecastWithheld    string   `json:"forecast_withheld"`
		ForecastLow         *float64 `json:"forecast_utilization_low"`
		ForecastHigh        *float64 `json:"forecast_utilization_high"`
		Headroom            *float64 `json:"headroom"`
		FullAtSystems       *int     `json:"full_at_systems"`
		LateAtSystems       *int     `json:"late_at_systems"`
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
		Role        string `json:"role"`
		Cores       int    `json:"cores"`
		CoresState  string `json:"cores_state"`
		CoresReason string `json:"cores_reason"`
		RAMState    string `json:"ram_state"`
		DiskState   string `json:"disk_state"`
	} `json:"roles"`
	NotMeasured               []string `json:"not_measured"`
	NotYetCalibrated          []string `json:"not_yet_calibrated"`
	NotForecastYet            []string `json:"not_forecast_yet"`
	SystemsPerServer          *int     `json:"systems_per_server"`
	Bottleneck                string   `json:"bottleneck"`
	EvaluationsPerSecond      float64  `json:"evaluations_per_second"`
	EvaluationsPerSecondLabel string   `json:"evaluations_per_second_label"`
	Ceiling                   struct {
		Withheld           bool     `json:"withheld"`
		Message            string   `json:"message"`
		ReferencePerSecond *float64 `json:"reference_per_second"`
		ReferenceUnit      string   `json:"reference_unit"`
	} `json:"ceiling"`
	Basis      string `json:"basis"`
	BasisLabel string `json:"basis_label"`
	Plan       struct {
		Servers             int    `json:"servers"`
		ServerCores         int    `json:"server_cores"`
		ServerCoresReason   string `json:"server_cores_reason"`
		DatabaseCores       int    `json:"database_cores"`
		DatabaseCoresReason string `json:"database_cores_reason"`
		DatabasePool        int    `json:"database_pool_per_server"`
		Fits                bool   `json:"fits"`
		Gaps                []struct {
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

// TestCapacitySizeIsPure: a sizing that names every figure answers from the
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
	// Every role carries a state per figure, one of the four the API names.
	if len(a.Roles) != 3 {
		t.Fatalf("roles = %d, want 3", len(a.Roles))
	}
	for _, ro := range a.Roles {
		for _, st := range []string{ro.CoresState, ro.RAMState, ro.DiskState} {
			if st != "calibrated" && st != "not_yet_calibrated" && st != "not_proven" && st != "not_used" {
				t.Errorf("%s has figure state %q", ro.Role, st)
			}
		}
	}
	for _, q := range a.Queues {
		if q.ActualUtilization != nil {
			t.Errorf("%s has an actual in a sizing", q.Queue)
		}
	}
	if n := gw.reads.Load(); n != 0 {
		t.Errorf("the sizing made %d capacity reads, want 0", n)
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
		Fields: map[string]string{"community": "public"}}, all, scope.Set{All: true}); err != nil {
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
	}
	if driven != 2 {
		t.Errorf("driver tasks = %d, want one per endpoint", driven)
	}
	return r, userWithGrants(t, r.ctx, r.dsn, "capacity-size-admin", []grant{{role: "admin", scopeKind: "all"}})
}

// shippedModelCurrent is whether the cost table in the binary was measured on
// the evaluation code the binary was built from (#3620). A plain go test is
// not stamped, so it is false here unless the test run was stamped.
func shippedModelCurrent(t *testing.T) bool {
	t.Helper()
	f, err := capacity.ParseUnitCosts(generated.UnitCostsJSON)
	if err != nil {
		t.Fatal(err)
	}
	pm := capacity.SizingFromFile(f).PhaseModel
	return capacity.MeasuredOnBuild(pm, capacity.BuildEvaluatorHash())
}

// assertEvaluationForecastHidden: the evaluation queue carries its reason
// (why) and none of the figures that come from its forecast (#3613, #3621),
// and no queue's forecast is its bottleneck.
func assertEvaluationForecastHidden(t *testing.T, w capacityWire, why string) {
	t.Helper()
	found := false
	for _, q := range w.Queues {
		if q.Queue == "database_pool" || q.Queue == "server_cpu" {
			if q.ForecastWithheld != capacity.ForecastNotProven || q.ForecastUtilization != nil || q.Headroom != nil || q.ScaleAction != "none" || q.Bottleneck {
				t.Errorf("%s still carries its forecast: %+v", q.Queue, q)
			}
			continue
		}
		if q.Queue != "evaluation" {
			continue
		}
		found = true
		if q.ForecastWithheld != why {
			t.Errorf("evaluation reason = %q, want %q", q.ForecastWithheld, why)
		}
		if q.ForecastUtilization != nil || q.ForecastLow != nil || q.ForecastHigh != nil || q.Headroom != nil || q.FullAtSystems != nil || q.LateAtSystems != nil {
			t.Errorf("evaluation still carries forecast figures: %+v", q)
		}
		if q.ScaleAction != "none" {
			t.Errorf("evaluation scale action = %q, want none", q.ScaleAction)
		}
	}
	if !found {
		t.Fatal("no evaluation queue")
	}
	if w.Bottleneck == "evaluation" && len(w.FallingBehind) == 0 {
		t.Error("the bottleneck is the evaluation queue by its hidden forecast")
	}
	if w.SystemsPerServer != nil {
		t.Errorf("systems_per_server = %d, want none while the evaluation forecast is hidden", *w.SystemsPerServer)
	}
	for _, g := range w.Plan.Gaps {
		if g.Queue == "evaluation" {
			t.Errorf("plan names an evaluation gap: %+v", g)
		}
	}
	if w.Plan.ServerCores != 0 || w.Plan.ServerCoresReason != capacity.ForecastNotProven {
		t.Errorf("plan server cores = %d (%q), want withheld with the reason", w.Plan.ServerCores, w.Plan.ServerCoresReason)
	}
	if w.Ceiling.ReferencePerSecond != nil {
		t.Errorf("ceiling still carries the calibrated reference %v", *w.Ceiling.ReferencePerSecond)
	}
	if w.Plan.DatabaseCores != 0 || w.Plan.DatabasePool != 0 || w.Plan.DatabaseCoresReason != capacity.ForecastNotProven {
		t.Errorf("plan database = %d cores, pool %d (%q), want left out with the reason", w.Plan.DatabaseCores, w.Plan.DatabasePool, w.Plan.DatabaseCoresReason)
	}
	for _, r := range w.Roles {
		if (r.Role == "server" || r.Role == "database") && (r.CoresState != "not_proven" || r.CoresReason != capacity.ForecastNotProven) {
			t.Errorf("server role = %+v, want its cores not proven with the reason", r)
		}
	}
}

// TestCapacitySizeLeftEmptyUsesTheFleetMix: a sizing that names only systems
// sizes them at the live fleet's load per system, so "Same as now" is true:
// the polls the fleet runs now, scaled to the systems asked for. Sizing 500
// systems is not zero, and 1,000 is twice 500.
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
	// A sizing prices no catalog, so it has no range to show: the
	// evaluation forecast is withheld as not priced (#3621), or, while the
	// shipped model was measured on other evaluation code than this binary
	// was built from, as not current (#3620), which the gate checks first.
	why := capacity.ForecastNotPriced
	if !shippedModelCurrent(t) {
		why = capacity.ForecastStale
	}
	assertEvaluationForecastHidden(t, five, why)
	assertEvaluationForecastHidden(t, thousand, why)
	// The fleet's mix still prices the load: the evaluations a second are
	// the rate per system times the systems, so 1,000 systems is twice 500.
	if e5, e10 := five.EvaluationsPerSecond, thousand.EvaluationsPerSecond; e10 < 1.99*e5 || e10 > 2.01*e5 {
		t.Errorf("evaluations a second for 1,000 systems = %v, 500 = %v; want twice", e10, e5)
	}
	// Another queue's forecast is still served.
	for _, q := range five.Queues {
		if q.Queue == "ingest" && (q.ForecastUtilization == nil || q.ForecastWithheld != "") {
			t.Errorf("ingest = %+v, want its forecast kept", q)
		}
	}
}

// TestCapacitySizeAtTheBenchsLoadPerSystem: a sizing at basis bench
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
	for _, q := range w.Queues {
		if q.Queue != "evaluation" {
			continue
		}
		// The shipped phase model is proven and the rig's catalog prices, so
		// the range is shown (#3621); while the model was measured on other
		// evaluation code than this binary was built from it is withheld as
		// not current (#3620). Either way
		// the growing backlog still leads.
		if shippedModelCurrent(t) {
			if q.ForecastWithheld != "" || q.ForecastHigh == nil || q.ForecastUtilization == nil || *q.ForecastUtilization != *q.ForecastHigh {
				t.Errorf("evaluation = %+v, want its range shown beside the growing backlog", q)
			}
		} else if q.ForecastWithheld != capacity.ForecastStale || q.ForecastUtilization != nil || q.ForecastHigh != nil {
			t.Errorf("evaluation = %+v, want its forecast withheld as stale beside the growing backlog", q)
		}
		if q.ActualUtilization != nil && *q.ActualUtilization < 0 {
			t.Errorf("evaluation actual utilization %v is below zero", *q.ActualUtilization)
		}
	}
	if w.HostFacts.ServerCores <= 0 || w.HostFacts.SpeedRatio <= 0 {
		t.Errorf("host facts = %+v, want the cores and a speed ratio", w.HostFacts)
	}
}

// TestCapacityWhatIfLabelsAnotherFleetsRateProjected: the live view says the
// evaluation rate was measured on this install. A sizing for a fleet other
// than the install's scales that measured rate per system, so it says
// projected, not measured (#3617).
func TestCapacityWhatIfLabelsAnotherFleetsRateProjected(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	r, admin := sizeFleetRig(t)
	gw, err := storage.NewPG(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	now := time.Now().UTC().Truncate(time.Second)
	if err := gw.RecordPlatformMetrics(r.ctx, []storage.PlatformMetric{
		{ComponentID: r.server, Key: writerclass.QueueArrivalRate, Instance: "evaluation:threshold", Value: 4, TS: now},
		{ComponentID: r.server, Key: writerclass.QueueServiceTime, Instance: "evaluation:threshold", Value: 5, TS: now},
		{ComponentID: r.server, Key: writerclass.QueueWorkers, Instance: "evaluation:threshold", Value: 1, TS: now},
	}); err != nil {
		t.Fatalf("record queue figures: %v", err)
	}
	var live capacityWire
	if err := json.Unmarshal(r.c.do(admin, http.MethodGet, "/platform/capacity", nil, http.StatusOK), &live); err != nil {
		t.Fatal(err)
	}
	if live.EvaluationsPerSecondLabel != capacity.MeasuredLabel {
		t.Fatalf("live label = %q, want %q", live.EvaluationsPerSecondLabel, capacity.MeasuredLabel)
	}
	var w capacityWire
	body := map[string]any{"systems_by_type": map[string]int{"classroom": 500}}
	if err := json.Unmarshal(r.c.do(admin, http.MethodPost, "/platform/capacity:size", body, http.StatusOK), &w); err != nil {
		t.Fatal(err)
	}
	if w.EvaluationsPerSecondLabel != capacity.ProjectedLabel {
		t.Errorf("sizing for 500 systems label = %q, want %q", w.EvaluationsPerSecondLabel, capacity.ProjectedLabel)
	}
}
