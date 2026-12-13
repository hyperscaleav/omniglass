package storage_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// eventBindRig is the health fixture with two more products, each with
// components, the shipped reachability rule disabled so only the rule under
// test acts on endpoint-reachable: products a (a-1, a-2) and b (b-1), and
// bar-1 on the fixture's own product, which nothing binds.
type eventBindRig struct {
	f    *healthFixture
	ctx  context.Context
	t    *testing.T
	a, b storage.Product
}

func newEventBindRig(t *testing.T) *eventBindRig {
	t.Helper()
	f := newHealthFixture(t)
	r := &eventBindRig{f: f, ctx: context.Background(), t: t}
	mustExec(t, f.conn, `update component_event_rule set enabled = false where name = 'reachability-lost'`)
	r.a = storagetest.MintProduct(t, r.ctx, f.gw, "display")
	r.b = storagetest.MintProduct(t, r.ctx, f.gw, "display")
	for name, p := range map[string]string{"a-1": r.a.Name, "a-2": r.a.Name, "b-1": r.b.Name} {
		p := p
		if _, err := f.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: name, ProductName: &p}, f.all, f.all, f.all, f.all, f.all); err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
	}
	return r
}

// rule creates an operator rule on endpoint-reachable, down fires and up
// clears, raising a high alarm.
func (r *eventBindRig) rule(name string, sustain time.Duration) {
	r.t.Helper()
	if _, err := r.f.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: name, SampleKey: "endpoint-reachable",
		Fire: criteria("eq", "down"), Clear: ptrCriteria(criteria("eq", "up")), FireSustain: sustain,
		Severity: "high", FireEventType: "rule-fired", ClearEventType: "rule-cleared"}, r.f.all); err != nil {
		r.t.Fatal(err)
	}
}

func (r *eventBindRig) bind(rule string, spec storage.EventRuleBindingSpec) *storage.EventRuleBinding {
	r.t.Helper()
	b, err := r.f.gw.CreateEventRuleBinding(r.ctx, "", rule, spec, r.f.all, r.f.all)
	if err != nil {
		r.t.Fatalf("bind %s: %v", rule, err)
	}
	return b
}

func (r *eventBindRig) observe(component, instance, v string) {
	r.t.Helper()
	if err := insertProperties(r.ctx, r.f.gw, []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: component,
		Key: "endpoint-reachable", Instance: instance, Value: v, TS: time.Now()}}); err != nil {
		r.t.Fatal(err)
	}
}

// alarms is the severities of the rule's open alarms on a component.
func (r *eventBindRig) alarms(component, rule string) []string {
	r.t.Helper()
	alarms, err := r.f.gw.ListAlarms(r.ctx, component, storage.AlarmFilter{})
	if err != nil {
		r.t.Fatal(err)
	}
	var out []string
	for _, a := range alarms {
		if a.RaisedByRule != nil && *a.RaisedByRule == rule {
			out = append(out, a.Severity)
		}
	}
	return out
}

func (r *eventBindRig) expectAlarms(component, rule string, want ...string) {
	r.t.Helper()
	got := r.alarms(component, rule)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		r.t.Errorf("%s on %s: open alarms at %v, want %v", rule, component, got, want)
	}
}

// One rule bound to two products evaluates on every component of both,
// without a copy; a component no binding reaches is never judged by it.
func TestRuleBoundToTwoProductsEvaluatesOnBoth(t *testing.T) {
	t.Parallel()
	r := newEventBindRig(t)
	r.rule("two-products", 0)
	r.bind("two-products", storage.EventRuleBindingSpec{Product: r.a.Name})
	r.bind("two-products", storage.EventRuleBindingSpec{Product: r.b.Name})
	for _, c := range []string{"a-1", "a-2", "b-1", "bar-1"} {
		r.observe(c, "tcp", "down")
	}
	r.expectAlarms("a-1", "two-products", "high")
	r.expectAlarms("a-2", "two-products", "high")
	r.expectAlarms("b-1", "two-products", "high")
	r.expectAlarms("bar-1", "two-products")
	if n := count(t, r.f.conn, `select count(*) from component_event_rule where name = 'two-products'`); n != 1 {
		t.Errorf("the rule is %d rows, want one", n)
	}
	if n := count(t, r.f.conn, `select count(*) from component_event_rule_state s join component_event_rule e on e.id = s.rule_id
		join component c on c.id = s.component_id where e.name = 'two-products' and c.name = 'bar-1'`); n != 0 {
		t.Errorf("the unbound bar-1 holds %d streaks of the rule", n)
	}
}

// A component's override changes only that component: its severity, its
// criteria, or the rule disabled there; the product's other components
// evaluate by the rule as it is.
func TestComponentOverrideChangesOnlyThatComponent(t *testing.T) {
	t.Parallel()
	r := newEventBindRig(t)
	r.rule("overridden", 0)
	r.bind("overridden", storage.EventRuleBindingSpec{Product: r.a.Name})
	r.bind("overridden", storage.EventRuleBindingSpec{Product: r.b.Name})
	warning, off := "warning", false
	r.bind("overridden", storage.EventRuleBindingSpec{Component: "a-1", Overrides: storage.EventRuleOverrides{Severity: &warning}})
	r.bind("overridden", storage.EventRuleBindingSpec{Component: "a-2", Overrides: storage.EventRuleOverrides{Enabled: &off}})
	degraded := rules.Criteria{Expr: `value == "degraded"`}
	r.bind("overridden", storage.EventRuleBindingSpec{Component: "b-1", Overrides: storage.EventRuleOverrides{Fire: &degraded}})
	for _, c := range []string{"a-1", "a-2", "b-1"} {
		r.observe(c, "tcp", "down")
	}
	r.expectAlarms("a-1", "overridden", "warning")
	r.expectAlarms("a-2", "overridden")
	r.expectAlarms("b-1", "overridden")
	r.observe("b-1", "tcp", "degraded")
	r.expectAlarms("b-1", "overridden", "high")

	// Lifting a-2's override (back to inheriting) evaluates it again at once.
	if _, err := r.f.gw.UpdateEventRuleBinding(r.ctx, "", "overridden", "component:a-2",
		storage.EventRuleBindingPatch{Enabled: storage.PatchField[bool]{Set: true}}, r.f.all, r.f.all); err != nil {
		t.Fatal(err)
	}
	r.expectAlarms("a-2", "overridden", "high")
}

// A component bound through its product and directly holds one evaluation:
// one firing, one alarm.
func TestBoundTwiceRaisesOneAlarm(t *testing.T) {
	t.Parallel()
	r := newEventBindRig(t)
	r.rule("twice", 0)
	r.bind("twice", storage.EventRuleBindingSpec{Product: r.a.Name})
	r.bind("twice", storage.EventRuleBindingSpec{Component: "a-1"})
	r.observe("a-1", "tcp", "down")
	r.expectAlarms("a-1", "twice", "high")
	if n := count(t, r.f.conn, `select count(*) from component_event_rule_firing f join component_event_rule e on e.id = f.rule_id
		where e.name = 'twice'`); n != 1 {
		t.Errorf("a component bound twice holds %d firings, want 1", n)
	}
}

// An official rule refuses an edit and accepts an override; its shipped
// binding refuses a delete and takes an override that disables it.
func TestOfficialRuleOverrideYesEditNever(t *testing.T) {
	t.Parallel()
	r := newEventBindRig(t)
	label := "renamed"
	if _, err := r.f.gw.UpdateEventRule(r.ctx, "", "reachability-lost", storage.EventRulePatch{Label: &label}, r.f.all); !errors.Is(err, storage.ErrEventRuleOfficial) {
		t.Errorf("editing an official rule: %v, want ErrEventRuleOfficial", err)
	}
	warning := "warning"
	if _, err := r.f.gw.CreateEventRuleBinding(r.ctx, "", "reachability-lost", storage.EventRuleBindingSpec{Component: "a-1",
		Overrides: storage.EventRuleOverrides{Severity: &warning}}, r.f.all, r.f.all); err != nil {
		t.Errorf("overriding an official rule on a component: %v", err)
	}
	if err := r.f.gw.DeleteEventRuleBinding(r.ctx, "", "reachability-lost", "transport:tcp", r.f.all, r.f.all); !errors.Is(err, storage.ErrEventRuleBindingOfficial) {
		t.Errorf("deleting a shipped binding: %v, want ErrEventRuleBindingOfficial", err)
	}
	off := false
	b, err := r.f.gw.UpdateEventRuleBinding(r.ctx, "", "reachability-lost", "transport:tcp",
		storage.EventRuleBindingPatch{Enabled: storage.PatchField[bool]{Set: true, Value: &off}}, r.f.all, r.f.all)
	if err != nil || b.Overrides.Enabled == nil || *b.Overrides.Enabled || !b.Official {
		t.Errorf("disabling a shipped binding: %+v, %v", b, err)
	}
	// An operator's own binding of the official rule is theirs to delete.
	if err := r.f.gw.DeleteEventRuleBinding(r.ctx, "", "reachability-lost", "component:a-1", r.f.all, r.f.all); err != nil {
		t.Errorf("deleting the operator's binding of an official rule: %v", err)
	}
}

// A binding must fit: a product that neither declares nor emits the rule's
// key is refused, naming the key, and so is a component of one.
func TestBindingThatDoesNotFitIsRefused(t *testing.T) {
	t.Parallel()
	r := newEventBindRig(t)
	if _, err := r.f.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "lamp-rule", SampleKey: "lamp-state",
		Fire: criteria("eq", "failed"), FireEventType: "rule-fired"}, r.f.all); err != nil {
		t.Fatal(err)
	}
	for what, spec := range map[string]storage.EventRuleBindingSpec{
		"a product": {Product: r.a.Name}, "a component": {Component: "a-1"},
	} {
		_, err := r.f.gw.CreateEventRuleBinding(r.ctx, "", "lamp-rule", spec, r.f.all, r.f.all)
		if !errors.Is(err, storage.ErrEventRuleBindingUnfit) || !strings.Contains(err.Error(), `"lamp-state"`) {
			t.Errorf("binding to %s not reporting the key: %v, want ErrEventRuleBindingUnfit naming lamp-state", what, err)
		}
	}
	r.rule("operator-probe", 0)
	r.bind("operator-probe", storage.EventRuleBindingSpec{Product: r.a.Name})
	if _, err := r.f.gw.CreateEventRuleBinding(r.ctx, "", "operator-probe", storage.EventRuleBindingSpec{Product: r.a.Name}, r.f.all, r.f.all); !errors.Is(err, storage.ErrEventRuleBindingExists) {
		t.Errorf("a second binding to one product: %v, want ErrEventRuleBindingExists", err)
	}
	// A component binding takes the caller's update scope on the component.
	if _, err := r.f.gw.CreateEventRuleBinding(r.ctx, "", "operator-probe", storage.EventRuleBindingSpec{Component: "a-1"}, r.f.all, scope.Set{}); !errors.Is(err, storage.ErrComponentForbidden) {
		t.Errorf("a component binding with no update scope: %v, want ErrComponentForbidden", err)
	}
}

// A component moving product primes the rules it gains (its newest sample
// judged with no new sample arriving) and releases those it loses.
func TestComponentMovingProductPrimesAndReleases(t *testing.T) {
	t.Parallel()
	r := newEventBindRig(t)
	r.rule("on-a", 0)
	r.bind("on-a", storage.EventRuleBindingSpec{Product: r.a.Name})
	r.observe("b-1", "tcp", "down")
	r.expectAlarms("b-1", "on-a")
	move := func(product string) {
		t.Helper()
		if _, err := r.f.gw.UpdateComponent(r.ctx, "", "b-1", storage.ComponentPatch{ProductName: &product}, r.f.all, r.f.all); err != nil {
			t.Fatal(err)
		}
	}
	move(r.a.Name)
	r.expectAlarms("b-1", "on-a", "high")
	move(r.b.Name)
	r.expectAlarms("b-1", "on-a")
}

// A binding's delete releases what the rule held through it: the alarm
// clears; a binding created primes the components it reaches.
func TestBindingDeleteReleases(t *testing.T) {
	t.Parallel()
	r := newEventBindRig(t)
	r.rule("released", 0)
	r.observe("a-1", "tcp", "down")
	r.bind("released", storage.EventRuleBindingSpec{Product: r.a.Name})
	r.expectAlarms("a-1", "released", "high")
	if err := r.f.gw.DeleteEventRuleBinding(r.ctx, "", "released", "product:"+r.a.Name, r.f.all, r.f.all); err != nil {
		t.Fatal(err)
	}
	r.expectAlarms("a-1", "released")
	if n := count(t, r.f.conn, `select count(*) from audit_log where resource = 'component_event_rule_binding'
		and coalesce(new, old)->>'Rule' = 'released'`); n != 2 {
		t.Errorf("%d binding audit rows, want the create and the delete", n)
	}
}

// An override's sustain holds that component to its own: the sweep reads
// the effective sustain.
func TestOverrideSustainHoldsTheSweep(t *testing.T) {
	t.Parallel()
	r := newEventBindRig(t)
	r.rule("sustained", 0)
	r.bind("sustained", storage.EventRuleBindingSpec{Product: r.a.Name})
	minute := time.Minute
	r.bind("sustained", storage.EventRuleBindingSpec{Component: "a-2", Overrides: storage.EventRuleOverrides{FireSustain: &minute}})
	r.observe("a-1", "tcp", "down")
	r.observe("a-2", "tcp", "down")
	r.expectAlarms("a-1", "sustained", "high")
	r.expectAlarms("a-2", "sustained")
	if err := r.f.gw.SweepEventRules(r.ctx, time.Now().Add(30*time.Second)); err != nil {
		t.Fatal(err)
	}
	r.expectAlarms("a-2", "sustained")
	if err := r.f.gw.SweepEventRules(r.ctx, time.Now().Add(61*time.Second)); err != nil {
		t.Fatal(err)
	}
	r.expectAlarms("a-2", "sustained", "high")
}

// A component with no driver gets reachability alarms from its endpoint's
// transport binding (#3254), and a per-component override disables the
// probe rule on that component only.
func TestProbeRuleBindsThroughTheTransport(t *testing.T) {
	t.Parallel()
	r := newEventBindRig(t)
	mustExec(t, r.f.conn, `update component_event_rule set enabled = true where name = 'reachability-lost'`)
	if _, err := r.f.gw.CreateOutpost(r.ctx, "", storage.OutpostSpec{Name: "edge"}, r.f.all, r.f.all); err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{"a-1", "a-2"} {
		mustExec(t, r.f.conn, `insert into endpoint (name, transport, component, outpost_id, params) values
			('tcp', 'tcp', (select id from component where name = $1), (select user_id from outpost where name = 'edge'), '{"target":"10.0.0.1:23"}'::jsonb)`, c)
	}
	off := false
	r.bind("reachability-lost", storage.EventRuleBindingSpec{Component: "a-2", Overrides: storage.EventRuleOverrides{Enabled: &off}})
	for _, c := range []string{"a-1", "a-2", "b-1"} {
		r.observe(c, "tcp", "down")
	}
	if err := r.f.gw.SweepEventRules(r.ctx, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := r.alarms("a-1", "reachability-lost"); len(got) != 1 {
		t.Errorf("a-1's tcp endpoint is down: %v reachability alarms, want one", got)
	}
	r.expectAlarms("a-2", "reachability-lost")
	r.expectAlarms("b-1", "reachability-lost")
}

// The effective reads say where each field came from: the rule, or the
// binding that overrides it.
func TestEffectiveRulesMarkTheirSources(t *testing.T) {
	t.Parallel()
	r := newEventBindRig(t)
	r.rule("effective", 0)
	warning := "warning"
	minute := time.Minute
	r.bind("effective", storage.EventRuleBindingSpec{Product: r.a.Name, Overrides: storage.EventRuleOverrides{FireSustain: &minute}})
	r.bind("effective", storage.EventRuleBindingSpec{Component: "a-1", Overrides: storage.EventRuleOverrides{Severity: &warning}})
	find := func(es []storage.EffectiveEventRule) *storage.EffectiveEventRule {
		for i := range es {
			if es[i].Rule.Name == "effective" {
				return &es[i]
			}
		}
		t.Fatal("the rule is not among the effective rules")
		return nil
	}
	ps, err := r.f.gw.EffectiveEventRulesForProduct(r.ctx, r.a.Name)
	if err != nil {
		t.Fatal(err)
	}
	p := find(ps)
	if p.Rule.FireSustain != time.Minute || p.Fields["fire_sustain"].From != "product" || p.Fields["severity"].From != "rule" || p.Rule.Severity != "high" {
		t.Errorf("the product's effective rule: %+v %+v", p.Rule, p.Fields)
	}
	cs, err := r.f.gw.EffectiveEventRulesForComponent(r.ctx, "a-1", r.f.all)
	if err != nil {
		t.Fatal(err)
	}
	c := find(cs)
	if c.Rule.Severity != "warning" || c.Fields["severity"].From != "component" || c.Fields["fire_sustain"].From != "product" ||
		strings.Join(c.BoundVia, ",") != "component,product" || c.Rule.CriteriaError != nil {
		t.Errorf("a-1's effective rule: severity %s, %+v, via %v", c.Rule.Severity, c.Fields, c.BoundVia)
	}
	if cs, err := r.f.gw.EffectiveEventRulesForComponent(r.ctx, "bar-1", r.f.all); err != nil {
		t.Fatal(err)
	} else {
		for _, e := range cs {
			if e.Rule.Name == "effective" {
				t.Errorf("bar-1, which nothing binds, lists the rule")
			}
		}
	}
}

// bindComponents binds a rule to each component with no fit check (a test's
// key may be one no contract declares): what a selector listing them was
// before bindings (#3252).
func bindComponents(t testing.TB, gw *storage.PG, rule string, components ...string) {
	t.Helper()
	for _, c := range components {
		if err := storage.ExportBindRule(context.Background(), gw, rule, storage.EventRuleBindingSpec{Component: c}); err != nil {
			t.Fatalf("bind %s to %s: %v", rule, c, err)
		}
	}
}

// bindEverywhere binds a rule to every product: what an empty selector
// (every component) was before bindings.
func bindEverywhere(t testing.TB, gw *storage.PG, rule string) {
	t.Helper()
	if err := storage.ExportBindEveryProduct(context.Background(), gw, rule); err != nil {
		t.Fatalf("bind %s everywhere: %v", rule, err)
	}
}

// bindOfficialRules binds every official rule but the probe rules (which
// reach a component through its endpoints' transports) to a product, with no
// fit check: what the seed does for a shipped product whose contract or
// driver reports their keys.
func bindOfficialRules(t testing.TB, gw *storage.PG, product string) {
	t.Helper()
	rs, err := gw.ListEventRules(context.Background(), scope.Set{All: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rs {
		if !r.Official || r.SampleKey == "endpoint-reachable" {
			continue
		}
		if err := storage.ExportBindRule(context.Background(), gw, r.Name, storage.EventRuleBindingSpec{Product: product}); err != nil && !errors.Is(err, storage.ErrEventRuleBindingExists) {
			// A rule the seed already bound to the product (its driver stars a value) stays bound.
			t.Fatalf("bind %s to %s: %v", r.Name, product, err)
		}
	}
}

// A product or transport binding reaches components past any one scope, so
// a caller whose component update scope is one component may neither make,
// override nor delete one (ErrEventRuleForbidden), as it may write no rule;
// it overrides a component binding inside its scope and not one outside.
func TestScopedCallerWritesOnlyItsOwnComponentsBindings(t *testing.T) {
	t.Parallel()
	r := newEventBindRig(t)
	r.rule("scoped", 0)
	a1 := scalar(t, r.f.conn, `select id::text from component where name = 'a-1'`)
	one := scope.Set{Resource: "component", IDs: []string{a1}}
	warning := "warning"
	patch := storage.EventRuleBindingPatch{Severity: storage.PatchField[string]{Set: true, Value: &warning}}
	if _, err := r.f.gw.CreateEventRuleBinding(r.ctx, "", "scoped", storage.EventRuleBindingSpec{Product: r.a.Name}, r.f.all, one); !errors.Is(err, storage.ErrEventRuleForbidden) {
		t.Errorf("a scoped product binding: %v, want ErrEventRuleForbidden", err)
	}
	if _, err := r.f.gw.CreateEventRuleBinding(r.ctx, "", "reachability-lost", storage.EventRuleBindingSpec{Transport: "telnet"}, r.f.all, one); !errors.Is(err, storage.ErrEventRuleForbidden) {
		t.Errorf("a scoped transport binding: %v, want ErrEventRuleForbidden", err)
	}
	r.bind("scoped", storage.EventRuleBindingSpec{Product: r.a.Name})
	if _, err := r.f.gw.UpdateEventRuleBinding(r.ctx, "", "scoped", "product:"+r.a.Name, patch, r.f.all, one); !errors.Is(err, storage.ErrEventRuleForbidden) {
		t.Errorf("a scoped override of a product binding: %v, want ErrEventRuleForbidden", err)
	}
	if _, err := r.f.gw.UpdateEventRuleBinding(r.ctx, "", "reachability-lost", "transport:tcp", patch, r.f.all, one); !errors.Is(err, storage.ErrEventRuleForbidden) {
		t.Errorf("a scoped override of a transport binding: %v, want ErrEventRuleForbidden", err)
	}
	if err := r.f.gw.DeleteEventRuleBinding(r.ctx, "", "scoped", "product:"+r.a.Name, r.f.all, one); !errors.Is(err, storage.ErrEventRuleForbidden) {
		t.Errorf("a scoped delete of a product binding: %v, want ErrEventRuleForbidden", err)
	}
	r.bind("scoped", storage.EventRuleBindingSpec{Component: "a-1"})
	r.bind("scoped", storage.EventRuleBindingSpec{Component: "a-2"})
	if _, err := r.f.gw.UpdateEventRuleBinding(r.ctx, "", "scoped", "component:a-1", patch, r.f.all, one); err != nil {
		t.Errorf("a scoped override of its own component's binding: %v", err)
	}
	if _, err := r.f.gw.UpdateEventRuleBinding(r.ctx, "", "scoped", "component:a-2", patch, r.f.all, one); !errors.Is(err, storage.ErrComponentForbidden) {
		t.Errorf("a scoped override of another component's binding: %v, want ErrComponentForbidden", err)
	}
}

// A udp endpoint's probe reports endpoint-reachable though udp is not
// dialed, so the shipped reachability rule reaches a udp-only device
// through its transport and raises when it goes down.
func TestProbeRuleReachesAUdpEndpoint(t *testing.T) {
	t.Parallel()
	r := newEventBindRig(t)
	mustExec(t, r.f.conn, `update component_event_rule set enabled = true where name = 'reachability-lost'`)
	if _, err := r.f.gw.CreateOutpost(r.ctx, "", storage.OutpostSpec{Name: "edge"}, r.f.all, r.f.all); err != nil {
		t.Fatal(err)
	}
	mustExec(t, r.f.conn, `insert into endpoint (name, transport, component, outpost_id, params) values
		('udp', 'udp', (select id from component where name = 'a-1'), (select user_id from outpost where name = 'edge'), '{"target":"10.0.0.1:5000"}'::jsonb)`)
	r.observe("a-1", "udp", "down")
	if err := r.f.gw.SweepEventRules(r.ctx, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := r.alarms("a-1", "reachability-lost"); len(got) != 1 {
		t.Errorf("a-1's udp endpoint is down: %v reachability alarms, want one", got)
	}
}

// waits reports whether run is still blocked after a moment, then lets the
// holder go and waits for run to finish.
func waitsOn(t *testing.T, conn *pgx.Conn, holdSQL string, args []any, run func() error) bool {
	t.Helper()
	ctx := context.Background()
	hold, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = hold.Rollback(ctx) }()
	if _, err := hold.Exec(ctx, holdSQL, args...); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- run() }()
	waited := false
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
		return false
	case <-time.After(500 * time.Millisecond):
		waited = true
	}
	if err := hold.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the write never finished once the row was let go")
	}
	return waited
}

// A component's product change and a product binding's write serialize on
// the product row (#3252), so neither judges by bindings the other is
// changing: a move takes its old and new products' rows FOR SHARE before it
// reads their bindings, and a product binding's write takes its product's
// row FOR UPDATE before its rule's. Without it, a component moving off a
// product while a binding of it lands could be primed by the binding and
// never released by the move, its firing stranded.
func TestAProductMoveAndAProductBindingSerializeOnTheProduct(t *testing.T) {
	t.Parallel()
	r := newEventBindRig(t)
	r.rule("raced", 0)
	if !waitsOn(t, r.f.conn, `select 1 from product where name = $1 for update`, []any{r.b.Name}, func() error {
		_, err := r.f.gw.UpdateComponent(r.ctx, "", "a-1", storage.ComponentPatch{ProductName: &r.b.Name}, r.f.all, r.f.all)
		return err
	}) {
		t.Error("a component moving onto a product did not wait for a write holding the product")
	}
	if !waitsOn(t, r.f.conn, `select 1 from product where name = $1 for share`, []any{r.a.Name}, func() error {
		_, err := r.f.gw.CreateEventRuleBinding(r.ctx, "", "raced", storage.EventRuleBindingSpec{Product: r.a.Name}, r.f.all, r.f.all)
		return err
	}) {
		t.Error("a product binding did not wait for a component move holding its product")
	}
	if !waitsOn(t, r.f.conn, `select 1 from component where name = 'a-2' for no key update`, nil, func() error {
		_, err := r.f.gw.CreateEventRuleBinding(r.ctx, "", "raced", storage.EventRuleBindingSpec{Component: "a-2"}, r.f.all, r.f.all)
		return err
	}) {
		t.Error("a component binding did not wait for a write holding its component")
	}
}

// A rule edit that moves its key, lane or criteria is held to every
// binding's override criteria too (#3252): one that would no longer compile
// on the new key is refused, naming the binding, rather than left to hold
// that component silently forever.
func TestARuleEditRechecksItsOverrides(t *testing.T) {
	t.Parallel()
	r := newEventBindRig(t)
	if _, err := r.f.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "temp", SampleKey: "room-temperature",
		Fire: criteria("gt", 30), Severity: "high", FireEventType: "rule-fired"}, r.f.all); err != nil {
		t.Fatal(err)
	}
	hotter := rules.Criteria{Expr: "value > 40.0"}
	bindComponents(t, r.f.gw, "temp", "a-2")
	if _, err := r.f.gw.UpdateEventRuleBinding(r.ctx, "", "temp", "component:a-2",
		storage.EventRuleBindingPatch{Fire: storage.PatchField[rules.Criteria]{Set: true, Value: &hotter}}, r.f.all, r.f.all); err != nil {
		t.Fatal(err)
	}
	key, fire := "endpoint-reachable", criteria("eq", "down")
	_, err := r.f.gw.UpdateEventRule(r.ctx, "", "temp", storage.EventRulePatch{SampleKey: &key, Fire: &fire}, r.f.all)
	if !errors.Is(err, storage.ErrEventRuleInvalid) || !strings.Contains(err.Error(), "a-2") {
		t.Fatalf("moving the key under a number override: %v, want ErrEventRuleInvalid naming a-2's binding", err)
	}
	// Lifting the override lets the edit through.
	if _, err := r.f.gw.UpdateEventRuleBinding(r.ctx, "", "temp", "component:a-2",
		storage.EventRuleBindingPatch{Fire: storage.PatchField[rules.Criteria]{Set: true}}, r.f.all, r.f.all); err != nil {
		t.Fatal(err)
	}
	if _, err := r.f.gw.UpdateEventRule(r.ctx, "", "temp", storage.EventRulePatch{SampleKey: &key, Fire: &fire}, r.f.all); err != nil {
		t.Errorf("the edit with the override lifted: %v", err)
	}
}

// A key only some transports' probes land fits only where an endpoint is on
// such a transport (#3257): a rule on tcp-connect-time binds to a product one
// of whose components answers tcp, and to that component, never to a product
// or a component that answers only snmp.
func TestAProbeKeyFitsOnlyWhereItsTransportProbes(t *testing.T) {
	t.Parallel()
	r := newEventBindRig(t)
	mustExec(t, r.f.conn, `insert into endpoint (name, transport, component, params) select 'tcp', 'tcp', id, '{}'::jsonb from component where name = 'a-1'`)
	mustExec(t, r.f.conn, `insert into endpoint (name, transport, component, params) select 'snmp', 'snmp', id, '{}'::jsonb from component where name = 'b-1'`)
	if _, err := r.f.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "slow-connect", SampleKey: "tcp-connect-time",
		Fire: criteria("gt", 1), FireEventType: "rule-fired"}, r.f.all); err != nil {
		t.Fatal(err)
	}
	for what, spec := range map[string]storage.EventRuleBindingSpec{"product b": {Product: r.b.Name}, "component b-1": {Component: "b-1"}, "component a-2": {Component: "a-2"}} {
		_, err := r.f.gw.CreateEventRuleBinding(r.ctx, "", "slow-connect", spec, r.f.all, r.f.all)
		if !errors.Is(err, storage.ErrEventRuleBindingUnfit) || !strings.Contains(err.Error(), `"tcp-connect-time"`) {
			t.Errorf("binding to %s, no tcp endpoint: %v, want ErrEventRuleBindingUnfit naming tcp-connect-time", what, err)
		}
	}
	r.bind("slow-connect", storage.EventRuleBindingSpec{Product: r.a.Name})
	r.bind("slow-connect", storage.EventRuleBindingSpec{Component: "a-1"})
}

// A transport is a binding point like any other (#3258): an operator's rule
// bound to a transport evaluates on every endpoint on it, here a component
// whose only endpoint answers tcp, and on no component without one. A
// transport whose probe does not land the rule's key is refused, naming it.
func TestAnOperatorRuleBindsToATransport(t *testing.T) {
	t.Parallel()
	r := newEventBindRig(t)
	if _, err := r.f.gw.CreateOutpost(r.ctx, "", storage.OutpostSpec{Name: "edge"}, r.f.all, r.f.all); err != nil {
		t.Fatal(err)
	}
	mustExec(t, r.f.conn, `insert into endpoint (name, transport, component, outpost_id, params) values
		('tcp', 'tcp', (select id from component where name = 'b-1'), (select user_id from outpost where name = 'edge'), '{"target":"10.0.0.2:23"}'::jsonb)`)
	r.rule("local-reach", 0)
	b := r.bind("local-reach", storage.EventRuleBindingSpec{Transport: "tcp"})
	if b.Official {
		t.Errorf("an operator's transport binding came back official: %+v", b)
	}
	r.observe("b-1", "tcp", "down")
	r.observe("a-1", "tcp", "down")
	r.expectAlarms("b-1", "local-reach", "high")
	r.expectAlarms("a-1", "local-reach")

	if _, err := r.f.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "slow-snmp", SampleKey: "snmp-response-time",
		Fire: criteria("gt", 1), FireEventType: "rule-fired"}, r.f.all); err != nil {
		t.Fatal(err)
	}
	_, err := r.f.gw.CreateEventRuleBinding(r.ctx, "", "slow-snmp", storage.EventRuleBindingSpec{Transport: "tcp"}, r.f.all, r.f.all)
	if !errors.Is(err, storage.ErrEventRuleBindingUnfit) || !strings.Contains(err.Error(), `"snmp-response-time"`) {
		t.Errorf("binding to a transport whose probe does not land the key: %v, want ErrEventRuleBindingUnfit naming snmp-response-time", err)
	}
	// The binding is the operator's to delete, as any binding they made.
	if err := r.f.gw.DeleteEventRuleBinding(r.ctx, "", "local-reach", "transport:tcp", r.f.all, r.f.all); err != nil {
		t.Errorf("deleting an operator's transport binding: %v", err)
	}
	r.expectAlarms("b-1", "local-reach")
}

// A saved rule previewed with no point evaluates only the series its
// bindings reach, as ingest does (#3333 review): bound at transport tcp, a
// component's telnet series of the key is not evaluated, though the
// component is reached through its tcp endpoint.
func TestAPreviewOfASavedRuleEvaluatesOnlyTheSeriesItsBindingsReach(t *testing.T) {
	t.Parallel()
	r := newEventBindRig(t)
	mustExec(t, r.f.conn, `insert into endpoint (name, transport, component, params) select n, n, id, '{}'::jsonb
		from component, unnest(array['tcp', 'telnet']) n where name = 'b-1'`)
	r.rule("local-reach", 0)
	r.bind("local-reach", storage.EventRuleBindingSpec{Transport: "tcp"})
	r.observe("b-1", "tcp", "down")
	r.observe("b-1", "telnet", "down")
	rule, err := r.f.gw.GetEventRule(r.ctx, "local-reach", r.f.all)
	if err != nil {
		t.Fatal(err)
	}
	p, err := r.f.gw.PreviewEventRule(r.ctx, storage.RulePreviewSpec{RuleID: rule.ID, SampleKey: "endpoint-reachable",
		Fire: criteria("eq", "down"), Clear: ptrCriteria(criteria("eq", "up"))}, r.f.all)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range p.InForce {
		got = append(got, s.ComponentName+"/"+s.Instance)
	}
	if strings.Join(got, ",") != "b-1/tcp" {
		t.Fatalf("in force %v, want only b-1/tcp, the series the binding reaches", got)
	}
}
