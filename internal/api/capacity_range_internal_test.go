package api

import (
	"bytes"
	"context"
	"encoding/json"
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
// above high, phase by phase and in all. The gate still withholds the
// evaluation forecast, so the answer carries neither end.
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
	r, ok, err := evaluationRange(ctx, gw, costs, in, capacity.Deployment{})
	if err != nil || !ok {
		t.Fatalf("range %+v, ok %v, err %v", r, ok, err)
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

	view, err := liveView(ctx, gw, costs, capacity.DefaultDeployment())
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
	if ev.Calibrated && ev.Withheld != capacity.ForecastNotProven {
		t.Errorf("the gate let the evaluation forecast through: %+v", ev)
	}
	body := toCapacityBody(view, nil, capacity.BasisInstall, time.Now())
	for _, q := range body.Queues {
		if q.Queue == string(capacity.QueueEvaluation) && (q.ForecastLow != nil || q.ForecastHigh != nil) {
			t.Errorf("a withheld evaluation forecast showed its range: %+v", q)
		}
	}
}
