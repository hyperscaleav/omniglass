package storage_test

import (
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// TestStandardFactsEstimateAnOperatorsStandard: a standard an operator
// writes, two slots pinned to a product of their own driver (one filled
// twice), a component event rule bound to the product and a system event
// rule bound to the standard, reads back as the facts the pure function
// estimates: the same load as the facts written down by hand.
func TestStandardFactsEstimateAnOperatorsStandard(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	gw, ctx, _ := platformGatewayDSN(t)
	all := scope.Set{All: true}
	spec := []byte(`{"version": 1, "transport": "snmp",
		"inputs": [{"name": "host", "kind": "string", "required": true}, {"name": "community", "kind": "secret", "secret_type": "snmp-community", "required": true}],
		"polls": [{"name": "scalars", "schedule": {"every": "30s"}, "request": {"get": ["1.3.6.1.2.1.1.1.0", "1.3.6.1.2.1.1.3.0"]},
			"emits": [{"name": "model-number", "extract": {"oid": "1.3.6.1.2.1.1.1.0"}}, {"name": "uptime", "extract": {"oid": "1.3.6.1.2.1.1.3.0"}}]}]}`)
	drv, err := gw.CreateDriver(ctx, "", storage.Driver{Name: "facts-driver", Label: "Facts driver", Version: "1.0.0", Spec: spec})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateProduct(ctx, "", storage.Product{Name: "facts-box", Label: "Facts box", DriverID: &drv.ID, Kind: "device"}); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateStandard(ctx, "", storage.Standard{Name: "own-two-slot", Label: "Own two slot"}); err != nil {
		t.Fatal(err)
	}
	for _, s := range []storage.SystemSlotSpec{{Name: "head", Quorum: 1, PinnedProducts: []string{"facts-box"}}, {Name: "tail", Quorum: 2, PinnedProducts: []string{"facts-box"}}} {
		if _, err := gw.SetSystemSlot(ctx, "", "standard", "own-two-slot", s); err != nil {
			t.Fatalf("slot %s: %v", s.Name, err)
		}
	}
	if _, err := gw.CreateEventRule(ctx, "", storage.EventRuleSpec{Name: "facts-uptime-low", Label: "Uptime low", SampleKey: "uptime",
		Fire: rules.Criteria{Expr: "value < 60"}, FireEventType: "rule-fired", VariableRead: all,
		Bind: &storage.EventRuleBindingSpec{Product: "facts-box", VariableRead: all}, BindRead: all, BindAction: all}, all); err != nil {
		t.Fatal(err)
	}
	fire, sustain := `slot["head"]["uptime"] < 60`, time.Duration(0)
	if _, err := gw.CreateSystemEventRule(ctx, "", storage.SystemEventRuleSpec{Name: "facts-head-restarted", FireCriteria: &fire, FireSustain: &sustain,
		FireEventType: ptr("rule-fired"), BindStandard: "own-two-slot",
		VariableRead: all, ComponentRead: all, SystemRead: all, SystemUpdate: all}, all); err != nil {
		t.Fatal(err)
	}
	got, err := gw.StandardFacts(ctx, []string{"own-two-slot", "no-such-standard"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got["no-such-standard"]; ok || len(got) != 1 {
		t.Fatalf("facts for %d standards, want the one that exists", len(got))
	}
	box := capacity.ProductFacts{Product: "facts-box", Polls: []capacity.PollFacts{{EverySeconds: 30, Keys: []string{"model-number", "uptime"}}}}
	want := capacity.StandardFacts{Name: "own-two-slot",
		Slots: []capacity.SlotFacts{{Slot: "head", Product: box, Count: 1, Rules: []capacity.KeyRule{{Key: "uptime"}}},
			{Slot: "tail", Product: box, Count: 2, Rules: []capacity.KeyRule{{Key: "uptime"}}}},
		SystemRules: []capacity.SystemRule{{Name: "facts-head-restarted", Reads: []capacity.SlotRead{{Slot: "head", Key: "uptime"}}}}}
	gotShape, wantShape := capacity.ShapeOf(got["own-two-slot"]), capacity.ShapeOf(want)
	if g, w := capacity.EstimateStandard(gotShape), capacity.EstimateStandard(wantShape); g != w || g.DatapointsPerS == 0 || g.EventRuleEvalsPerS == 0 {
		t.Fatalf("estimate from the database %+v, from the facts written down %+v (facts read %+v)", g, w, got["own-two-slot"])
	}
	if !gotShape.ChangesUpperBound {
		t.Error("a product with no known change rate did not mark its changes an upper bound")
	}
}

