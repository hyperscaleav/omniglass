package api_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A rule edit refused because a binding no longer fits names the binding only
// to a caller who may read the component or system it is on, in all three
// tiers (refusal-names-unreadable-row, #3329): a rule author reading only the
// east campus is told a binding no longer fits and never which, nor how many;
// the owner is told it is on w-1, or w-room.
func TestARuleEditRefusalNamesOnlyReadableBindings(t *testing.T) {
	t.Parallel()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	all := scope.Set{All: true}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `insert into role (name, official, permissions, inherits) values ('rule-author', false, $1, '{}')`,
		[]string{"rule:read,update"}); err != nil {
		t.Fatal(err)
	}
	conn.Close(ctx)
	var east string
	for _, l := range []string{"east", "west"} {
		loc, err := gw.CreateLocation(ctx, "", storage.LocationSpec{Name: l, LocationType: "campus"}, all, all)
		if err != nil {
			t.Fatal(err)
		}
		if l == "east" {
			east = loc.ID
		}
	}
	west, generic := "west", "generic-device"
	w1, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "w-1", ProductName: &generic, LocationName: &west}, all, all, all, all, all)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Transport: "icmp", Component: &w1.ID, Params: []byte(`{"target":"127.0.0.1"}`)}, all); err != nil {
		t.Fatal(err)
	}

	// The component event tier: an override comparing a number.
	if _, err := gw.CreateEventRule(ctx, "", storage.EventRuleSpec{Name: "rtt-check", SampleKey: "icmp-rtt-avg",
		Fire: rules.Criteria{Expr: `value > 100.0`}, FireEventType: "rule-fired"}, all); err != nil {
		t.Fatal(err)
	}
	fire := rules.Criteria{Expr: `value > 50.0`}
	if _, err := gw.CreateEventRuleBinding(ctx, "", "rtt-check", storage.EventRuleBindingSpec{Component: "w-1",
		Overrides: storage.EventRuleOverrides{Fire: &fire}}, all, all); err != nil {
		t.Fatal(err)
	}

	// The component calc tier: an override reading the alias r.
	if _, err := gw.CreateMetricType(ctx, "", storage.MetricTypeSpec{Name: "rtt-doubled", DataType: "float"}); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateCalcRule(ctx, "", storage.CalcRuleSpec{Name: "rtt-doubled", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "r", Key: "icmp-rtt-avg"}}, Reduce: rules.CalcReduce{Expr: "avg(r) * 2"}, OutputKey: "rtt-doubled"}, all); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateCalcRuleBinding(ctx, "", rules.OwnerComponent, "rtt-doubled", storage.CalcRuleBindingSpec{
		CalcRulePoint: storage.CalcRulePoint{Component: "w-1"}, Overrides: storage.CalcRuleOverrides{Reduce: &rules.CalcReduce{Expr: "max(r) * 2"}}},
		all, all, all); err != nil {
		t.Fatal(err)
	}

	// The system event tier: a system in the west built to a standard
	// declaring one slot, the rule bound to it.
	if err := gw.UpsertStandard(ctx, storage.Standard{Name: "refit-std"}); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.SetSystemSlot(ctx, "", "standard", "refit-std", storage.SystemSlotSpec{Name: "projection", Quorum: 1}); err != nil {
		t.Fatal(err)
	}
	std := "refit-std"
	if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "w-room", StandardID: &std, LocationName: &west}, all, all, all); err != nil {
		t.Fatal(err)
	}
	sfire, fired := `slot.projection["power-state"] == "on"`, "rule-fired"
	if _, err := gw.CreateSystemEventRule(ctx, "", storage.SystemEventRuleSpec{Name: "room-check", FireCriteria: &sfire, FireEventType: &fired}, all); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateSystemEventRuleBinding(ctx, "", "room-check", storage.SystemEventRuleBindingSpec{System: "w-room"}, all, all, all); err != nil {
		t.Fatal(err)
	}

	ownerTok := bootstrapOwnerTok(t, ctx, gw)
	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}
	author := userWithGrants(t, ctx, dsn, "east-author", []grant{{role: "rule-author", scopeKind: "all"}, {role: "viewer", scopeKind: "location", scopeID: east}})

	for _, e := range []struct {
		tier, path, named string
		body              map[string]any
	}{
		// A string key: the override's number comparison no longer compiles.
		{"event", "/event-rules/local/rtt-check", "component w-1",
			map[string]any{"sample_key": "endpoint-responsive-reason", "fire_criteria": map[string]any{"expr": `value == "timeout"`}}},
		// The alias renamed: the override's r is unbound.
		{"calc", "/calc-rules/local/rtt-doubled", "component w-1",
			map[string]any{"inputs": []map[string]any{{"alias": "t", "key": "icmp-rtt-avg"}}, "reduce": map[string]any{"expr": "avg(t) * 2"}}},
		// A slot the room's standard does not declare.
		{"system", "/system-event-rules/local/room-check", "system w-room",
			map[string]any{"clear_criteria": `slot.audio["power-state"] == "off"`}},
	} {
		raw := string(c.do(author, http.MethodPatch, e.path, e.body, http.StatusUnprocessableEntity))
		if strings.Contains(raw, "w-1") || strings.Contains(raw, "w-room") || !strings.Contains(raw, "no longer fits") {
			t.Errorf("%s tier, the east author's 422 = %s, want a refusal naming no binding", e.tier, raw)
		}
		raw = string(c.do(ownerTok, http.MethodPatch, e.path, e.body, http.StatusUnprocessableEntity))
		if !strings.Contains(raw, e.named) {
			t.Errorf("%s tier, the owner's 422 = %s, want it naming %s", e.tier, raw, e.named)
		}
	}
}
