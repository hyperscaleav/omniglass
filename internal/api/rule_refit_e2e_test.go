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
	if _, err := conn.Exec(ctx, `insert into role (name, official, permissions, inherits) values ('rule-author', false, $1, '{}'),
		('member-reader', false, $2, '{}')`, []string{"rule:read,update"}, []string{"component:read"}); err != nil {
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
	if _, err := gw.SetSystemSlot(ctx, "", "standard", "refit-std", storage.SystemSlotSpec{Name: "projection", Quorum: new(1)}); err != nil {
		t.Fatal(err)
	}
	std := "refit-std"
	if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "w-room", StandardID: &std, LocationName: &west}, all, all, all); err != nil {
		t.Fatal(err)
	}
	sfire, fired := `slot.projection["power-state"] == "on"`, "rule-fired"
	if _, err := gw.CreateSystemEventRule(ctx, "", storage.SystemEventRuleSpec{Name: "room-check", FireCriteria: &sfire, FireEventType: &fired,
		ComponentRead: all, SystemRead: all}, all); err != nil {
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
	// A system rule's criteria take an all-scope component read and system
	// read to write at all (#3657), so this author, who reads every component
	// and only the east's systems, is refused before any binding is checked.
	sysAuthor := userWithGrants(t, ctx, dsn, "east-system-author", []grant{{role: "rule-author", scopeKind: "all"},
		{role: "member-reader", scopeKind: "all"}, {role: "viewer", scopeKind: "location", scopeID: east}})

	for _, e := range []struct {
		tier, path, named string
		body              map[string]any
		system            bool
	}{
		// A string key: the override's number comparison no longer compiles.
		{"event", "/event-rules/local/rtt-check", "component w-1",
			map[string]any{"sample_key": "endpoint-responsive-reason", "fire_criteria": map[string]any{"expr": `value == "timeout"`}}, false},
		// The alias renamed: the override's r is unbound.
		{"calc", "/calc-rules/local/rtt-doubled", "component w-1",
			map[string]any{"inputs": []map[string]any{{"alias": "t", "key": "icmp-rtt-avg"}}, "reduce": map[string]any{"expr": "avg(t) * 2"}}, false},
		// A slot the room's standard does not declare.
		{"system", "/system-event-rules/local/room-check", "system w-room",
			map[string]any{"clear_criteria": map[string]any{"expr": `slot.audio["power-state"] == "off"`}}, true},
	} {
		who, status, why := author, http.StatusUnprocessableEntity, "no longer fits"
		if e.system {
			who, status, why = sysAuthor, http.StatusForbidden, "system:read"
		}
		raw := string(c.do(who, http.MethodPatch, e.path, e.body, status))
		if strings.Contains(raw, "w-1") || strings.Contains(raw, "w-room") || !strings.Contains(raw, why) {
			t.Errorf("%s tier, the east author's %d = %s, want a refusal naming no binding", e.tier, status, raw)
		}
		raw = string(c.do(ownerTok, http.MethodPatch, e.path, e.body, http.StatusUnprocessableEntity))
		if !strings.Contains(raw, e.named) {
			t.Errorf("%s tier, the owner's 422 = %s, want it naming %s", e.tier, raw, e.named)
		}
	}
}

// A system rule's own criteria, and a system calc rule's own reduce, evaluate
// over the members of every system the rule is bound to, now and later, so
// writing one takes an all-scope component read, as an override on a standard
// binding does (#3329: one member-read guard for both). A rule author reading
// only the east campus may write a component rule, and a system rule's label,
// but neither a system rule's criteria nor a system calc rule's reduce.
func TestARulesOwnCriteriaTakeTheMembersRead(t *testing.T) {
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
	if _, err := conn.Exec(ctx, `insert into role (name, official, permissions, inherits) values ('rule-writer', false, $1, '{}')`,
		[]string{"rule:read,create,update"}); err != nil {
		t.Fatal(err)
	}
	conn.Close(ctx)
	east, err := gw.CreateLocation(ctx, "", storage.LocationSpec{Name: "east", LocationType: "campus"}, all, all)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{"member-mean", "own-mean"} {
		if _, err := gw.CreateMetricType(ctx, "", storage.MetricTypeSpec{Name: m, DataType: "float"}); err != nil {
			t.Fatal(err)
		}
	}
	ownerTok := bootstrapOwnerTok(t, ctx, gw)
	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}
	author := userWithGrants(t, ctx, dsn, "east-writer", []grant{{role: "rule-writer", scopeKind: "all"}, {role: "viewer", scopeKind: "location", scopeID: east.ID}})

	sys := map[string]any{"name": "lamp-old", "fire_criteria": map[string]any{"expr": `slot.projection["light-source-hours"] > 20000`}, "fire_event_type": "rule-fired"}
	c.do(author, http.MethodPost, "/system-event-rules", sys, http.StatusForbidden)
	c.do(ownerTok, http.MethodPost, "/system-event-rules", sys, http.StatusCreated)
	c.do(author, http.MethodPatch, "/system-event-rules/local/lamp-old", map[string]any{"fire_criteria": map[string]any{"expr": `slot.projection["light-source-hours"] > 30000`}},
		http.StatusForbidden)
	c.do(author, http.MethodPatch, "/system-event-rules/local/lamp-old", map[string]any{"label": "Lamp old"}, http.StatusOK)

	calc := func(name, output string) map[string]any {
		return map[string]any{"name": name, "inputs": []map[string]any{{"alias": "r", "key": "icmp-rtt-avg"}},
			"reduce": map[string]any{"expr": "avg(r)"}, "output_key": output}
	}
	c.do(author, http.MethodPost, "/system-calc-rules", calc("member-mean", "member-mean"), http.StatusForbidden)
	c.do(ownerTok, http.MethodPost, "/system-calc-rules", calc("member-mean", "member-mean"), http.StatusCreated)
	c.do(author, http.MethodPatch, "/system-calc-rules/local/member-mean", map[string]any{"reduce": map[string]any{"expr": "max(r)"}}, http.StatusForbidden)
	c.do(author, http.MethodPatch, "/system-calc-rules/local/member-mean", map[string]any{"label": "Member mean"}, http.StatusOK)
	// A component rule reads its own component's keys, wherever it is bound.
	c.do(author, http.MethodPost, "/calc-rules", calc("own-mean", "own-mean"), http.StatusCreated)
}
