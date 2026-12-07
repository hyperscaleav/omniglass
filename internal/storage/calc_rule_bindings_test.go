package storage_test

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// bindRig is a calc rig with a product reporting room-temperature and two
// components built from it.
type bindRig struct {
	*calcRig
	product    string
	comps      [2]string
	compsNames [2]string
}

func newBindRig(t *testing.T) *bindRig {
	r := &bindRig{calcRig: newCalcRig(t)}
	p, err := r.gw.CreateProduct(r.ctx, "", storage.Product{Name: "thermo", Label: "Thermo"})
	if err != nil {
		t.Fatal(err)
	}
	r.product = p.Name
	mustExec(t, r.conn, `insert into product_metric (product_id, metric_type_id)
		select p.id, m.id from product p, metric_type m where p.name = 'thermo' and m.name = 'room-temperature'`)
	for i, name := range []string{"thermo-a", "thermo-b"} {
		c, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: name, ProductName: &r.product}, r.all, r.all, r.all, r.all, r.all)
		if err != nil {
			t.Fatal(err)
		}
		r.comps[i], r.compsNames[i] = c.ID, c.Name
	}
	return r
}

// createUnbound creates a rule and binds it nowhere.
func (r *bindRig) createUnbound(spec storage.CalcRuleSpec) (*storage.CalcRule, error) {
	return r.gw.CreateCalcRule(r.ctx, "", spec, r.all)
}

func (r *bindRig) temp(comp string, v float64) {
	r.t.Helper()
	if err := r.gw.InsertMetricSamples(r.ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: comp,
		Key: "room-temperature", Value: v, Source: "test", TS: time.Now()}}); err != nil {
		r.t.Fatal(err)
	}
}

func (r *bindRig) drain() {
	r.t.Helper()
	if _, err := r.gw.DrainCalcPending(r.ctx, 100); err != nil {
		r.t.Fatal(err)
	}
}

// latest is a component's newest calculated value of a metric, "" for none.
func (r *bindRig) latest(comp, key string) string {
	r.t.Helper()
	return scalar(r.t, r.conn, `select coalesce((select value::text from `+storagetest.MetricRows+` metric
		where component_id = '`+comp+`' and metric_type_id = (select id from metric_type where name = '`+key+`')
		and provenance = 'calculated' order by id desc limit 1), '')`)
}

// A calc rule computes where its bindings reach (#3256): bound to a product
// it computes on every component built from it, the same as an event rule;
// a binding must fit (the product reports every input key); an override on
// one component changes that component's computation only; and the last
// binding reaching an owner leaving ends the rule's work there.
func TestCalcRuleBindings(t *testing.T) {
	t.Parallel()
	r := newBindRig(t)
	rule, err := r.createUnbound(avgSpec("temp-mean"))
	if err != nil {
		t.Fatal(err)
	}
	if n := count(t, r.conn, `select count(*) from component_calc_rule where id = '`+rule.ID+`'`); n != 1 {
		t.Fatal("a component rule is not in the component calc rule catalog")
	}
	r.temp(r.comps[0], 20)
	r.temp(r.comps[1], 30)
	r.drain()
	if got := r.latest(r.comps[0], "avg-temp"); got != "" {
		t.Fatalf("an unbound rule computed %s", got)
	}

	// A product that does not report the input is refused, naming the key.
	_, err = r.gw.CreateCalcRuleBinding(r.ctx, "", "component", "temp-mean",
		storage.CalcRuleBindingSpec{CalcRulePoint: storage.CalcRulePoint{Product: "generic-device"}}, r.all, r.all, r.all)
	if !errors.Is(err, storage.ErrCalcRuleBindingUnfit) || !strings.Contains(err.Error(), "room-temperature") {
		t.Fatalf("an unfit product: %v, want ErrCalcRuleBindingUnfit naming room-temperature", err)
	}
	// A product binding takes an all-scope grant.
	_, err = r.gw.CreateCalcRuleBinding(r.ctx, "", "component", "temp-mean",
		storage.CalcRuleBindingSpec{CalcRulePoint: storage.CalcRulePoint{Product: r.product}}, r.all, scope.Set{}, r.all)
	if !errors.Is(err, storage.ErrCalcRuleForbidden) {
		t.Fatalf("a scoped product binding: %v, want ErrCalcRuleForbidden", err)
	}
	b, err := r.gw.CreateCalcRuleBinding(r.ctx, "", "component", "temp-mean",
		storage.CalcRuleBindingSpec{CalcRulePoint: storage.CalcRulePoint{Product: r.product}}, r.all, r.all, r.all)
	if err != nil {
		t.Fatal(err)
	}
	if b.Point != "product" || b.PointName != "thermo" {
		t.Fatalf("binding %+v, want one on product thermo", b)
	}
	if n := count(t, r.conn, `select count(*) from audit_log where resource = 'component_calc_rule_binding' and verb = 'create' and resource_id = '`+b.ID+`'`); n != 1 {
		t.Fatalf("%d create audit rows for the binding, want 1", n)
	}
	// The binding marks the components holding the input; no sample needed.
	r.drain()
	if a, bb := r.latest(r.comps[0], "avg-temp"), r.latest(r.comps[1], "avg-temp"); a != "20" || bb != "30" {
		t.Fatalf("after binding the product: %q and %q, want 20 and 30 on its two components", a, bb)
	}

	// One component overrides the reduce: it alone computes differently.
	ov, err := r.gw.CreateCalcRuleBinding(r.ctx, "", "component", "temp-mean",
		storage.CalcRuleBindingSpec{CalcRulePoint: storage.CalcRulePoint{Component: r.compsNames[1]},
			Overrides: storage.CalcRuleOverrides{Reduce: &rules.CalcReduce{Expr: "avg(t) * 2"}}}, r.all, r.all, r.all)
	if err != nil {
		t.Fatal(err)
	}
	r.drain()
	if a, bb := r.latest(r.comps[0], "avg-temp"), r.latest(r.comps[1], "avg-temp"); a != "20" || bb != "60" {
		t.Fatalf("after one component's override: %q and %q, want 20 and 60", a, bb)
	}
	eff, err := r.gw.EffectiveCalcRulesForOwner(r.ctx, "component", r.compsNames[1], r.all)
	if err != nil || len(eff) != 1 || eff[0].Fields["reduce"].From != "component" || eff[0].Fields["enabled"].From != "rule" ||
		eff[0].Rule.Reduce.Expr != "avg(t) * 2" || strings.Join(eff[0].BoundVia, ",") != "component,product" {
		t.Fatalf("effective on the overriding component: %+v (%v)", eff, err)
	}
	// An override that does not compile against the rule is refused.
	bad := rules.CalcReduce{Expr: `"text"`}
	if _, err := r.gw.UpdateCalcRuleBinding(r.ctx, "", "component", "temp-mean", ov.ID,
		storage.CalcRuleBindingPatch{Reduce: storage.PatchField[rules.CalcReduce]{Set: true, Value: &bad}}, r.all, r.all, r.all); !errors.Is(err, storage.ErrCalcRuleBindingInvalid) {
		t.Fatalf("a text reduce for a metric output: %v, want ErrCalcRuleBindingInvalid", err)
	}
	// A rule edit that would leave that override failing is refused, naming it.
	if _, err := r.gw.UpdateCalcRule(r.ctx, "", "component", "temp-mean", storage.CalcRulePatch{ComponentRead: scope.Set{All: true},
		Inputs: &[]rules.CalcInput{{Alias: "u", Key: "room-temperature"}}, Reduce: &rules.CalcReduce{Expr: "avg(u)"}}, r.all); !errors.Is(err, storage.ErrCalcRuleInvalid) ||
		!strings.Contains(err.Error(), r.compsNames[1]) {
		t.Fatalf("an edit breaking an override: %v, want ErrCalcRuleInvalid naming the component", err)
	}

	// Disabling it on that component through its override ends its work there.
	off := false
	if _, err := r.gw.UpdateCalcRuleBinding(r.ctx, "", "component", "temp-mean", ov.ID,
		storage.CalcRuleBindingPatch{Enabled: storage.PatchField[bool]{Set: true, Value: &off}}, r.all, r.all, r.all); err != nil {
		t.Fatal(err)
	}
	r.drain()
	if n := count(t, r.conn, `select count(*) from component_calc_rule_state where component_id = '`+r.comps[1]+`'`); n != 0 {
		t.Fatalf("%d state rows on a component an override turned the rule off on, want 0", n)
	}
	if n := count(t, r.conn, `select count(*) from component_calc_rule_state where component_id = '`+r.comps[0]+`'`); n != 1 {
		t.Fatalf("%d state rows on the other component, want 1", n)
	}

	// Deleting the product binding ends the rule's work on the components it
	// alone reached.
	if err := r.gw.DeleteCalcRuleBinding(r.ctx, "", "component", "temp-mean", "product:thermo", r.all, r.all); err != nil {
		t.Fatal(err)
	}
	if n := count(t, r.conn, `select count(*) from component_calc_rule_state where rule_id = '`+rule.ID+`'`); n != 0 {
		t.Fatalf("%d state rows after the product binding went, want 0", n)
	}
}

// One enabled rule writes a key on an owner, judged by binding reach
// (#3256): two rules writing one key may split it by product, but one bound
// to a component and the other to a product could meet on a component that
// moves, so that binding is refused, naming the other rule.
func TestCalcRuleWritersSplitByReach(t *testing.T) {
	t.Parallel()
	r := newBindRig(t)
	if _, err := r.createUnbound(avgSpec("mean-a")); err != nil {
		t.Fatal(err)
	}
	spec := avgSpec("mean-b")
	spec.Reduce.Expr = "max(t)"
	if _, err := r.createUnbound(spec); err != nil {
		t.Fatalf("a second rule writing the key, bound nowhere yet: %v", err)
	}
	if _, err := r.gw.CreateCalcRuleBinding(r.ctx, "", "component", "mean-a",
		storage.CalcRuleBindingSpec{CalcRulePoint: storage.CalcRulePoint{Product: r.product}}, r.all, r.all, r.all); err != nil {
		t.Fatal(err)
	}
	_, err := r.gw.CreateCalcRuleBinding(r.ctx, "", "component", "mean-b",
		storage.CalcRuleBindingSpec{CalcRulePoint: storage.CalcRulePoint{Component: r.compsNames[0]}}, r.all, r.all, r.all)
	if !errors.Is(err, storage.ErrCalcRuleInvalid) || !strings.Contains(err.Error(), "mean-a") {
		t.Fatalf("a component binding meeting another writer's product: %v, want ErrCalcRuleInvalid naming mean-a", err)
	}
	_, err = r.gw.CreateCalcRuleBinding(r.ctx, "", "component", "mean-b",
		storage.CalcRuleBindingSpec{CalcRulePoint: storage.CalcRulePoint{Product: r.product}}, r.all, r.all, r.all)
	if !errors.Is(err, storage.ErrCalcRuleInvalid) {
		t.Fatalf("both on one product: %v, want ErrCalcRuleInvalid", err)
	}
}

// A calc reduce reads cascaded variables (#3256, through #3255's machinery):
// checked at save against the catalog, recorded in the read index, and a
// variable write marks the rule again on the owners it reaches.
func TestCalcReduceReadsVariables(t *testing.T) {
	t.Parallel()
	r := newBindRig(t)
	spec := avgSpec("temp-offset")
	spec.Reduce.Expr = `avg(t) + var["offset"]`
	spec.VariableRead = r.all
	if _, err := r.createUnbound(spec); !errors.Is(err, storage.ErrCalcRuleInvalid) || !strings.Contains(err.Error(), "offset") {
		t.Fatalf("a reduce reading a variable nothing defines: %v, want ErrCalcRuleInvalid naming it", err)
	}
	v, err := r.gw.CreateVariable(r.ctx, "", storage.VariableSpec{Name: "offset", ValueType: "float", OwnerKind: "platform", Value: []byte("1")}, r.all)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.createUnbound(spec); err != nil {
		t.Fatal(err)
	}
	if n := count(t, r.conn, `select count(*) from component_calc_rule_variable_read where variable_name = 'offset' and binding_id is null`); n != 1 {
		t.Fatalf("%d read index rows, want 1", n)
	}
	if _, err := r.gw.CreateCalcRuleBinding(r.ctx, "", "component", "temp-offset",
		storage.CalcRuleBindingSpec{CalcRulePoint: storage.CalcRulePoint{Product: r.product}}, r.all, r.all, r.all); err != nil {
		t.Fatal(err)
	}
	r.temp(r.comps[0], 20)
	r.drain()
	if got := r.latest(r.comps[0], "avg-temp"); got != "21" {
		t.Fatalf("with offset 1: %q, want 21", got)
	}
	if _, err := r.gw.UpdateVariable(r.ctx, "", v.ID, storage.VariablePatch{Value: []byte("5")}, r.all, r.all, true); err != nil {
		t.Fatal(err)
	}
	r.drain()
	if got := r.latest(r.comps[0], "avg-temp"); got != "25" {
		t.Fatalf("after the variable moved to 5: %q, want 25 with no new sample", got)
	}
}

// A calc rule reading a key only some transports' probes land fits the same
// way an event rule does (#3257): only where an endpoint is on such a
// transport.
func TestACalcRuleOnAProbeKeyFitsOnlyWhereItsTransportProbes(t *testing.T) {
	t.Parallel()
	r := newBindRig(t)
	mustExec(t, r.conn, `insert into endpoint (name, transport, component, params) values ('snmp', 'snmp', $1::uuid, '{}'::jsonb)`, r.comps[0])
	spec := storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "worst-connect", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "tcp", Key: "tcp-connect-time"}}, Reduce: rules.CalcReduce{Expr: "max(tcp)"}, OutputKey: "avg-temp"}
	if _, err := r.createUnbound(spec); err != nil {
		t.Fatal(err)
	}
	bind := func(p storage.CalcRulePoint) error {
		_, err := r.gw.CreateCalcRuleBinding(r.ctx, "", "component", "worst-connect", storage.CalcRuleBindingSpec{CalcRulePoint: p}, r.all, r.all, r.all)
		return err
	}
	if err := bind(storage.CalcRulePoint{Product: r.product}); !errors.Is(err, storage.ErrCalcRuleBindingUnfit) || !strings.Contains(err.Error(), "tcp-connect-time") {
		t.Fatalf("an snmp-only product: %v, want ErrCalcRuleBindingUnfit naming tcp-connect-time", err)
	}
	mustExec(t, r.conn, `insert into endpoint (name, transport, component, params) values ('tcp', 'tcp', $1::uuid, '{}'::jsonb)`, r.comps[1])
	if err := bind(storage.CalcRulePoint{Component: r.compsNames[0]}); !errors.Is(err, storage.ErrCalcRuleBindingUnfit) {
		t.Fatalf("the snmp-only component: %v, want ErrCalcRuleBindingUnfit", err)
	}
	if err := bind(storage.CalcRulePoint{Product: r.product}); err != nil {
		t.Fatalf("a product one of whose components answers tcp: %v", err)
	}
}

// The points a bind may be offered are the points the rule fits, by the fit
// the bind itself takes (#3257): a rule on tcp-connect-time is offered no
// snmp-only product or component, and the product once one of its
// components answers tcp, with that component alone.
func TestARulesBindOptionsAreThePointsItFits(t *testing.T) {
	t.Parallel()
	r := newBindRig(t)
	mustExec(t, r.conn, `insert into endpoint (name, transport, component, params) values ('snmp', 'snmp', $1::uuid, '{}'::jsonb)`, r.comps[0])
	if _, err := r.createUnbound(storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "worst-connect", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "tcp", Key: "tcp-connect-time"}}, Reduce: rules.CalcReduce{Expr: "max(tcp)"}, OutputKey: "avg-temp"}); err != nil {
		t.Fatal(err)
	}
	var product string
	if err := r.conn.QueryRow(r.ctx, `select id::text from product where name = 'thermo'`).Scan(&product); err != nil {
		t.Fatal(err)
	}
	options := func(point string) []string {
		t.Helper()
		ids, err := r.gw.RuleBindOptions(r.ctx, "component-calc", "worst-connect", point, r.all)
		if err != nil {
			t.Fatal(err)
		}
		return ids
	}
	if got := options("product"); slices.Contains(got, product) {
		t.Errorf("an snmp-only product is offered: %v", got)
	}
	if got := options("component"); len(got) != 0 {
		t.Errorf("components answering no tcp are offered: %v", got)
	}
	mustExec(t, r.conn, `insert into endpoint (name, transport, component, params) values ('tcp', 'tcp', $1::uuid, '{}'::jsonb)`, r.comps[1])
	if got := options("product"); !slices.Contains(got, product) {
		t.Errorf("the product one of whose components answers tcp is not offered: %v", got)
	}
	if got := options("component"); !slices.Equal(got, []string{r.comps[1]}) {
		t.Errorf("components offered %v, want only the one answering tcp (%s)", got, r.comps[1])
	}
}

// A create that binds in the same write takes the point's rows before the key
// graph's lock, the order a bind route takes them (#3333): a writer holding
// the product's row while it waits on the graph lock is waited for at the
// row, so the two never close a cycle (the create took the graph first).
func TestACreateThatBindsTakesThePointBeforeTheGraph(t *testing.T) {
	t.Parallel()
	r := newBindRig(t)
	conn, err := pgx.Connect(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(r.ctx)
	deadlocks := func() int64 {
		var n int64
		if err := r.conn.QueryRow(r.ctx, `select deadlocks from pg_stat_database where datname = current_database()`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := deadlocks()
	holder, err := conn.Begin(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback(r.ctx) }()
	if _, err := holder.Exec(r.ctx, `select 1 from product where name = $1 for update`, r.product); err != nil {
		t.Fatal(err)
	}
	waitFor := lockWaiters(t, r.ctx, r.dsn)
	spec := avgSpec("temp-mean")
	spec.Bind = &storage.CalcRuleBindingSpec{CalcRulePoint: storage.CalcRulePoint{Product: r.product}}
	spec.BindRead, spec.BindAction = r.all, r.all
	created := make(chan error, 1)
	go func() {
		_, err := r.gw.CreateCalcRule(r.ctx, "", spec, r.all)
		created <- err
	}()
	waitFor(1, "the create")
	_, herr := holder.Exec(r.ctx, `select pg_advisory_xact_lock(hashtextextended('calc_rule/graph', 0))`)
	if herr == nil {
		herr = holder.Commit(r.ctx)
	}
	select {
	case err := <-created:
		if err != nil {
			t.Fatalf("the create failed: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the create never finished")
	}
	if herr != nil {
		t.Fatalf("the holder failed: %v", herr)
	}
	if n := deadlocks() - before; n != 0 {
		t.Fatalf("the database counted %d deadlocks", n)
	}
}
