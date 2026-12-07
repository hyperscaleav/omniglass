package storage_test

import (
	"context"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/migrate"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// A component event rule applies where it is bound (#3252, #3254): the
// migration turns every selector into bindings and retires it. A component
// list binds each component; a type binds each product of that type or one
// beneath it; an empty selector binds each transport whose probe lands the
// key for a rule on a probe key, official or not (#3258: a transport is a
// binding point like any other), else each product reporting the key (its
// contract, its driver's emits). Rolled back, the selector returns, rebuilt
// from the component bindings.

const ruleBindingVersion = "20261206184105"

func TestEventRuleSelectorsBecomeBindings(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	if err := migrate.RollbackBelow(dsn, ruleBindingVersion); err != nil {
		t.Fatalf("roll back below the bindings: %v", err)
	}
	conn := connectDSN(t, dsn)

	mustExec(t, conn, `insert into event_type (name) values ('bm-up')`)
	mustExec(t, conn, `insert into component_type (name) values ('bm-display')`)
	mustExec(t, conn, `insert into component_type (name, parent_id) values ('bm-projector', (select id from component_type where name = 'bm-display'))`)
	mustExec(t, conn, `insert into component_type (name) values ('bm-other')`)
	mustExec(t, conn, `insert into property_type (name, data_type) values ('bm-lamp', 'string')`)
	mustExec(t, conn, `insert into metric_type (name, data_type) values ('bm-metric', 'float'), ('bm-sampled', 'float')`)
	mustExec(t, conn, `insert into driver (name, spec) values ('bm-drv', '{"polls":[{"name":"p","emits":[{"name":"bm-metric"}]}]}')`)
	mustExec(t, conn, `insert into product (name, kind, component_type_id) values
		('bm-proj', 'device', (select id from component_type where name = 'bm-projector')),
		('bm-contract', 'device', (select id from component_type where name = 'bm-other')),
		('bm-sampler', 'device', (select id from component_type where name = 'bm-other'))`)
	mustExec(t, conn, `insert into product (name, kind, component_type_id, driver_id) values
		('bm-driven', 'device', (select id from component_type where name = 'bm-other'), (select id from driver where name = 'bm-drv'))`)
	mustExec(t, conn, `insert into product_property (product_id, property_type_id) values
		((select id from product where name = 'bm-contract'), (select id from property_type where name = 'bm-lamp'))`)
	mustExec(t, conn, `insert into component (name, product_id) values ('bm-c1', (select id from product where name = 'bm-contract')),
		('bm-c2', (select id from product where name = 'bm-sampler'))`)
	mustExec(t, conn, `insert into metric_series (owner_kind, component_id, metric_type_id, instance, source, provenance)
		values ('component', (select id from component where name = 'bm-c2'), (select id from metric_type where name = 'bm-sampled'), '', 'x', 'observed')`)

	rule := func(name, key, lane, selector string, official bool) {
		t.Helper()
		mustExec(t, conn, `insert into component_event_rule (namespace, name, sample_key, sample_lane, fire_criteria, fire_event_type_id, selector, official)
			values (case when $5 then 'builtin' else 'local' end, $1, $2, $3, '{"expr":"true"}', (select id from event_type where name = 'bm-up'),
				replace($4, 'C1', (select id::text from component where name = 'bm-c1'))::jsonb, $5)`, name, key, lane, selector, official)
	}
	rule("bm-list", "bm-lamp", "property", `{"components":["C1"]}`, false)
	rule("bm-type", "bm-lamp", "property", `{"component_types":["bm-display"]}`, false)
	rule("bm-contracted", "bm-lamp", "property", `{}`, false)
	rule("bm-emitted", "bm-metric", "metric", `{"components":[],"component_types":[]}`, false)
	rule("bm-held", "bm-sampled", "metric", `{}`, false)
	rule("bm-probe-shipped", "endpoint-reachable", "property", `{}`, true)
	rule("bm-probe-local", "tcp-open", "property", `{}`, false)
	// A key only some transports' probes land: an operator's rule on
	// tcp-connect-time binds the transports that probe it, whatever products
	// answer on them.
	mustExec(t, conn, `insert into product (name, kind, component_type_id) values
		('bm-tcp', 'device', (select id from component_type where name = 'bm-other')),
		('bm-snmp', 'device', (select id from component_type where name = 'bm-other'))`)
	mustExec(t, conn, `insert into component (name, product_id) values ('bm-tcp-c', (select id from product where name = 'bm-tcp')),
		('bm-snmp-c', (select id from product where name = 'bm-snmp'))`)
	mustExec(t, conn, `insert into endpoint (name, transport, component, params) values
		('tcp', 'tcp', (select id from component where name = 'bm-tcp-c'), '{}'::jsonb),
		('snmp', 'snmp', (select id from component where name = 'bm-snmp-c'), '{}'::jsonb)`)
	rule("bm-probe-tcp", "tcp-connect-time", "metric", `{}`, false)

	if err := migrate.Run(dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}
	points := func(name string) []string {
		t.Helper()
		return snapshotRows(t, conn, `select coalesce('product:' || p.name, 'component:' || c.name, 'transport:' || b.transport)
				|| case when b.official then ' (official)' else '' end
			from component_event_rule_binding b join component_event_rule r on r.id = b.rule_id
			left join product p on p.id = b.product_id left join component c on c.id = b.component_id
			where r.name = '`+name+`' order by 1`, true)
	}
	expect := func(name string, want ...string) {
		t.Helper()
		got := points(name)
		if len(got) != len(want) {
			t.Errorf("%s binds %v, want %v", name, got, want)
			return
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("%s binds %v, want %v", name, got, want)
				return
			}
		}
	}
	expect("bm-list", "component:bm-c1")
	expect("bm-type", "product:bm-proj")
	expect("bm-contracted", "product:bm-contract")
	expect("bm-emitted", "product:bm-driven")
	expect("bm-held", "product:bm-sampler")
	expect("bm-probe-shipped", "transport:http (official)", "transport:https (official)", "transport:icmp (official)",
		"transport:snmp (official)", "transport:ssh (official)", "transport:tcp (official)", "transport:telnet (official)",
		"transport:tls (official)", "transport:udp (official)", "transport:websocket (official)", "transport:wss (official)")
	tcpProbed := []string{"transport:http", "transport:https", "transport:ssh", "transport:tcp", "transport:telnet",
		"transport:tls", "transport:websocket", "transport:wss"}
	expect("bm-probe-local", tcpProbed...)
	expect("bm-probe-tcp", tcpProbed...)
	var selector bool
	if err := conn.QueryRow(ctx, `select exists (select 1 from information_schema.columns where table_name = 'component_event_rule' and column_name = 'selector')`).Scan(&selector); err != nil || selector {
		t.Errorf("the selector column is still there (%v)", err)
	}
	for what, sql := range map[string]string{
		"a binding naming a product and a transport": `insert into component_event_rule_binding (rule_id, product_id, transport)
			values ((select id from component_event_rule where name = 'bm-list'), (select id from product where name = 'bm-proj'), 'tcp')`,
		"a second binding to one transport": `insert into component_event_rule_binding (rule_id, transport)
			values ((select id from component_event_rule where name = 'bm-probe-shipped'), 'tcp')`,
	} {
		if _, err := conn.Exec(ctx, sql); err == nil {
			t.Errorf("%s was accepted", what)
		}
	}

	// Rolled back, the selector returns: the component list as it was, and
	// every other rule watching every component.
	if err := migrate.RollbackBelow(dsn, ruleBindingVersion); err != nil {
		t.Fatalf("roll back: %v", err)
	}
	var listed bool
	var typed string
	if err := conn.QueryRow(ctx, `select (select selector->'components'->>0 from component_event_rule where name = 'bm-list') = (select id::text from component where name = 'bm-c1'),
		(select selector::text from component_event_rule where name = 'bm-type')`).Scan(&listed, &typed); err != nil {
		t.Fatal(err)
	}
	if !listed || typed != "{}" {
		t.Errorf("rolled back, the list rule's selector names its component %v and the type rule's is %s; want true and {}", listed, typed)
	}
	var transports int
	if err := conn.QueryRow(ctx, `select count(*) from component_event_rule_binding b join component_event_rule r on r.id = b.rule_id
		where r.name = 'bm-probe-shipped'`).Scan(&transports); err != nil || transports != 0 {
		t.Errorf("rolled back, the probe rule keeps %d bindings (%v), want its transports gone", transports, err)
	}
}

// An official rule that watched every component binds officially only the
// shipped (builtin) products reporting its key on upgrade: an operator's
// local product reporting it is bound too, so it keeps judging, but as an
// ordinary binding the operator may lift (#3329).
func TestAnOfficialRuleBindsAnOperatorsProductUnofficiallyOnUpgrade(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	if err := migrate.RollbackBelow(dsn, ruleBindingVersion); err != nil {
		t.Fatalf("roll back below the bindings: %v", err)
	}
	conn := connectDSN(t, dsn)
	mustExec(t, conn, `insert into event_type (name) values ('bo-up')`)
	mustExec(t, conn, `insert into component_type (name) values ('bo-type')`)
	mustExec(t, conn, `insert into property_type (name, data_type) values ('bo-lamp', 'string')`)
	mustExec(t, conn, `insert into product (namespace, name, kind, component_type_id, official) values
		('builtin', 'bo-shipped', 'device', (select id from component_type where name = 'bo-type'), true),
		('local', 'bo-mine', 'device', (select id from component_type where name = 'bo-type'), false)`)
	mustExec(t, conn, `insert into product_property (product_id, property_type_id)
		select p.id, t.id from product p, property_type t where p.name in ('bo-shipped', 'bo-mine') and t.name = 'bo-lamp'`)
	mustExec(t, conn, `insert into component_event_rule (namespace, name, sample_key, sample_lane, fire_criteria, fire_event_type_id, selector, official)
		values ('builtin', 'bo-rule', 'bo-lamp', 'property', '{"expr":"true"}', (select id from event_type where name = 'bo-up'), '{}'::jsonb, true)`)
	if err := migrate.Run(dsn); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	for product, want := range map[string]bool{"bo-shipped": true, "bo-mine": false} {
		var official bool
		if err := conn.QueryRow(ctx, `select b.official from component_event_rule_binding b join product p on p.id = b.product_id
			where p.name = $1 and b.rule_id = (select id from component_event_rule where name = 'bo-rule')`, product).Scan(&official); err != nil {
			t.Fatalf("%s: %v", product, err)
		}
		if official != want {
			t.Errorf("%s's binding official = %v, want %v", product, official, want)
		}
	}
}
