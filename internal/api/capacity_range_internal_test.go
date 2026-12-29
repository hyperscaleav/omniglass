package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/docs/src/generated"
	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/devseed"
	"github.com/hyperscaleav/omniglass/internal/lab/scenario"
	"github.com/hyperscaleav/omniglass/internal/labload"
	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// The evaluation row carries its range only where its forecast is shown:
// withheld, neither end is in the answer; shown, both are, and the single
// forecast is the high end.
func TestTheEvaluationRangeIsShownOnlyWithTheForecast(t *testing.T) {
	t.Parallel()
	q := capacity.ViewQueue{Queue: capacity.QueueEvaluation, Calibrated: true, Forecast: 0.3, Headroom: 0.2,
		ForecastLow: 0.1, ForecastHigh: 0.4, HasRange: true, Withheld: capacity.ForecastNotProven}
	b := toCapacityBody(capacity.View{Queues: []capacity.ViewQueue{q}}, nil, capacity.BasisInstall, time.Unix(0, 0))
	if e := b.Queues[0]; e.ForecastLow != nil || e.ForecastHigh != nil || e.ForecastUtilization != nil {
		t.Errorf("withheld: low %v, high %v, forecast %v; want all left out", e.ForecastLow, e.ForecastHigh, e.ForecastUtilization)
	}
	q.Withheld = ""
	b = toCapacityBody(capacity.View{Queues: []capacity.ViewQueue{q}}, nil, capacity.BasisInstall, time.Unix(0, 0))
	e := b.Queues[0]
	if e.ForecastLow == nil || *e.ForecastLow != 0.1 || e.ForecastHigh == nil || *e.ForecastHigh != 0.4 {
		t.Fatalf("shown: low %v, high %v; want 0.1 and 0.4", e.ForecastLow, e.ForecastHigh)
	}
	if e.ForecastUtilization == nil || *e.ForecastUtilization != 0.4 {
		t.Errorf("shown: forecast %v, want the high end 0.4", e.ForecastUtilization)
	}
	raw, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(raw, []byte(`"forecast_utilization_low":0.1`)) || !bytes.Contains(raw, []byte(`"forecast_utilization_high":0.4`)) {
		t.Errorf("wire = %s", raw)
	}
}

// The live view prices the lab's catalog as a range on a database the lab
// seeded with a fleet of every benched standard: low above zero and never
// above high, phase by phase and in all. The shipped cost table's phase
// model is proven but was measured on older evaluation code, so the view
// withholds the range as not current (#3620). A copy marked current shows
// it (#3621): the answer carries both ends, and its one figure is the high
// end, not the old figure.
func TestTheLiveViewPricesTheLabCatalogAsARange(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	m, err := scenario.Shipped(labload.Scenario)
	if err != nil {
		t.Fatal(err)
	}
	cat, err := scenario.ShippedCatalog()
	if err != nil {
		t.Fatal(err)
	}
	var plan *scenario.Plan
	for _, size := range []int{50, 250, 1000} {
		if size < scenario.MinSystems(m) {
			continue
		}
		p, err := scenario.Resolve(m, cat, size)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, s := range p.Totals.Standards {
			if s.Count > 0 {
				n++
			}
		}
		if n == len(m.Standards) {
			plan = p
			break
		}
	}
	if plan == nil {
		t.Fatal("no plan holds every standard")
	}
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, storagetest.NewDSN(t), storage.WithSecretProvider(secret.NewStaticProvider(bytes.Repeat([]byte{0x7}, 32))))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	if _, err := devseed.SeedPlan(ctx, gw, "", plan, devseed.PlanOptions{Endpoints: true}); err != nil {
		t.Fatal(err)
	}
	f, err := capacity.ParseUnitCosts(generated.UnitCostsJSON)
	if err != nil {
		t.Fatal(err)
	}
	costs := capacity.SizingFromFile(f)

	in, err := gw.CapacityInputs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	systems := 0
	for _, n := range in.SystemsByStandard {
		systems += n
	}
	if systems == 0 {
		t.Fatalf("no system counted by standard: %v", in.SystemsByStandard)
	}
	if costs.PhaseModel == nil || costs.PhaseModel.HeldOut.Verdict != capacity.VerdictProven {
		t.Fatalf("the shipped cost table's phase model is not proven: %+v", costs.PhaseModel)
	}
	measured := capacity.MeasuredEvaluatorHash(costs.PhaseModel)
	if measured == "" {
		t.Fatalf("the shipped cost table's phase model names no one evaluator: %+v", costs.PhaseModel.Source.Builds)
	}
	// A binary built from other evaluation code than the model measured
	// withholds the forecast as stale (#3620), and so does an unstamped
	// one, as this test binary is.
	dep := capacity.DefaultDeployment()
	for _, build := range []string{"", "other-evaluator"} {
		costs.BuildEvaluatorHash = build
		view, err := liveView(ctx, gw, costs, dep, slog.Default())
		if err != nil {
			t.Fatal(err)
		}
		for _, q := range toCapacityBody(view, nil, capacity.BasisInstall, time.Now()).Queues {
			if q.Queue == string(capacity.QueueEvaluation) && (q.ForecastWithheld != capacity.ForecastStale || q.ForecastUtilization != nil) {
				t.Errorf("build %q: the evaluation forecast was not withheld as stale: %+v", build, q)
			}
		}
	}

	// A binary stamped with the evaluator the model measured shows it.
	costs.BuildEvaluatorHash = measured
	snap, err := gw.CatalogStructure(ctx)
	if err != nil {
		t.Fatal(err)
	}
	r, err := capacity.PriceEvaluationRange(snap, costs.PhaseModel.RateBounds, *costs.PhaseModel, in.SystemsByStandard, dep.Speed.Ratio)
	if err != nil {
		t.Fatalf("range %+v, err %v", r, err)
	}
	for _, p := range r.Phases {
		if p.LowMs <= 0 || p.LowMs > p.HighMs {
			t.Errorf("%s: low %v ms, high %v ms", p.Phase, p.LowMs, p.HighMs)
		}
	}
	if r.LowBusy <= 0 || r.LowBusy > r.HighBusy {
		t.Errorf("busy low %v, high %v", r.LowBusy, r.HighBusy)
	}
	t.Logf("%d systems of %d standards: %.2f..%.2f ms a second, busy %.4f..%.4f", systems, len(in.SystemsByStandard), r.LowMs, r.HighMs, r.LowBusy, r.HighBusy)

	view, err := liveView(ctx, gw, costs, dep, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	var ev capacity.ViewQueue
	for _, q := range view.Queues {
		if q.Queue == capacity.QueueEvaluation {
			ev = q
		}
	}
	if !ev.HasRange || ev.ForecastLow != r.LowBusy || ev.ForecastHigh != r.HighBusy {
		t.Errorf("evaluation queue %+v, want the range %v..%v", ev, r.LowBusy, r.HighBusy)
	}
	t.Logf("shown: full at %d systems (at least %v), late at %d (at least %v), target %v, bottleneck %v", ev.FullAtSystems, ev.FullAtLeast, ev.LateAtSystems, ev.LateAtLeast, ev.Target, ev.Bottleneck)
	if ev.Withheld != "" || ev.Forecast != r.HighBusy {
		t.Errorf("the gate withheld a proven range, or the row reads another figure: %+v", ev)
	}
	body := toCapacityBody(view, nil, capacity.BasisInstall, time.Now())
	for _, q := range body.Queues {
		if q.Queue != string(capacity.QueueEvaluation) {
			continue
		}
		if q.ForecastLow == nil || q.ForecastHigh == nil || q.ForecastUtilization == nil || *q.ForecastUtilization != *q.ForecastHigh || q.ForecastWithheld != "" {
			t.Errorf("the evaluation row did not show its range: %+v", q)
		}
	}

	// The same table with its verdict unproven withholds the range.
	unproven := costs
	pm := *costs.PhaseModel
	pm.HeldOut.Verdict = capacity.VerdictUnproven
	unproven.PhaseModel = &pm
	view, err = liveView(ctx, gw, unproven, dep, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range toCapacityBody(view, nil, capacity.BasisInstall, time.Now()).Queues {
		if q.Queue == string(capacity.QueueEvaluation) && (q.ForecastWithheld != capacity.ForecastNotProven || q.ForecastLow != nil || q.ForecastHigh != nil || q.ForecastUtilization != nil) {
			t.Errorf("an unproven table showed the evaluation forecast: %+v", q)
		}
	}
}

// failingCatalog is a gateway with a fleet of 100 systems whose catalog read
// fails.
type failingCatalog struct{ storage.UnimplementedGateway }

func (failingCatalog) CapacityInputs(context.Context) (*storage.CapacityInputs, error) {
	return &storage.CapacityInputs{SystemsByType: map[string]int{"room": 100}, SystemsByStandard: map[string]int{"room": 100},
		Standards: 1, Drivers: 1, CalcRulesPerSystem: 1}, nil
}

func (failingCatalog) CatalogStructure(context.Context) (capacity.CatalogSnapshot, error) {
	return capacity.CatalogSnapshot{}, errors.New("catalog read failed")
}

// A catalog that cannot be read does not fail the page (#3621): the error is
// logged, the rest of the view still serves, and the evaluation row is
// withheld as not priced, even with a model the gate would pass.
func TestACatalogReadErrorWithholdsTheEvaluationRowAsNotPriced(t *testing.T) {
	t.Parallel()
	f, err := capacity.ParseUnitCosts(generated.UnitCostsJSON)
	if err != nil {
		t.Fatal(err)
	}
	costs := capacity.SizingFromFile(f)
	if costs.PhaseModel == nil {
		t.Fatal("the shipped cost table has no phase model")
	}
	pm := *costs.PhaseModel
	pm.HeldOut.Verdict = capacity.VerdictProven
	costs.PhaseModel = &pm
	costs.BuildEvaluatorHash = capacity.MeasuredEvaluatorHash(&pm)
	var logs bytes.Buffer
	view, err := liveView(context.Background(), failingCatalog{}, costs, capacity.DefaultDeployment(), slog.New(slog.NewTextHandler(&logs, nil)))
	if err != nil {
		t.Fatalf("a failed catalog read failed the view: %v", err)
	}
	found := false
	for _, q := range view.Queues {
		if q.Queue != capacity.QueueEvaluation {
			continue
		}
		found = true
		if q.Withheld != capacity.ForecastNotPriced || q.HasRange {
			t.Errorf("evaluation row = %+v, want withheld as not priced", q)
		}
	}
	if !found {
		t.Fatal("no evaluation row in the view")
	}
	if !strings.Contains(logs.String(), "catalog read failed") {
		t.Errorf("the catalog error was not logged: %q", logs.String())
	}
}
