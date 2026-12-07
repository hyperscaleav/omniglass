package storage_test

import (
	"context"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/migrate"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// Calc rules split by tier and bound (#3256): the migration keeps every
// component rule in component_calc_rule and moves every system rule, its id
// and satellites (inputs, marks, state) with it, to system_calc_rule, so an
// output naming its producer by id still names it. Each selector becomes
// bindings: a component list component bindings, a type its products, an
// empty selector each point it fits by the fit a bind checks (a product
// reporting every input; a standard declaring slots, or a system no standard
// binding reaches with slots of its own) or whose owners already hold its
// output, else nothing; a system list system bindings, a system type that
// type's systems.

const calcRuleBindingVersion = "20261206184110"

func TestCalcRulesSplitByTierAndBound(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	if err := migrate.RollbackBelow(dsn, calcRuleBindingVersion); err != nil {
		t.Fatalf("roll back below the split: %v", err)
	}
	conn := connectDSN(t, dsn)

	mustExec(t, conn, `insert into component_type (name) values ('cm-display'), ('cm-panel')`)
	mustExec(t, conn, `update component_type set parent_id = (select id from component_type where name = 'cm-display') where name = 'cm-panel'`)
	mustExec(t, conn, `insert into metric_type (name, data_type) values ('cm-temp', 'float'), ('cm-out-a', 'float'), ('cm-out-b', 'float'),
		('cm-out-c', 'float'), ('cm-out-d', 'float'), ('cm-out-e', 'float'), ('cm-out-f', 'float'), ('cm-quiet', 'float')`)
	mustExec(t, conn, `insert into product (name, kind, component_type_id) values
		('cm-display-p', 'device', (select id from component_type where name = 'cm-display')),
		('cm-panel-p', 'device', (select id from component_type where name = 'cm-panel')),
		('cm-thermo-p', 'device', (select id from component_type where name = 'cm-display')),
		('cm-other-p', 'device', (select id from component_type where name = 'cm-display'))`)
	mustExec(t, conn, `update product set component_type_id = (select id from component_type where name = 'cm-panel') where name = 'cm-other-p'`)
	mustExec(t, conn, `insert into product_metric (product_id, metric_type_id)
		select p.id, m.id from product p, metric_type m where p.name = 'cm-thermo-p' and m.name = 'cm-temp'`)
	mustExec(t, conn, `insert into component (name, product_id) values ('cm-one', (select id from product where name = 'cm-display-p')),
		('cm-two', (select id from product where name = 'cm-other-p'))`)
	mustExec(t, conn, `insert into system_type (name) values ('cm-room'), ('cm-huddle')`)
	mustExec(t, conn, `update system_type set parent_id = (select id from system_type where name = 'cm-room') where name = 'cm-huddle'`)
	mustExec(t, conn, `insert into standard (name) values ('cm-std'), ('cm-bare')`)
	mustExec(t, conn, `insert into system_slot (owner_kind, name, standard_id) values ('standard', 'cm-seat', (select id from standard where name = 'cm-std'))`)
	mustExec(t, conn, `insert into system (name, system_type_id, standard_id) values
		('cm-sys-a', (select id from system_type where name = 'cm-huddle'), (select id from standard where name = 'cm-std')),
		('cm-sys-b', null, null)`)

	rule := func(name, kind, out, selector string) string {
		t.Helper()
		var id string
		if err := conn.QueryRow(ctx, `insert into calc_rule (name, owner_kind, selector, reduce, output_lane, output_metric_type_id)
			values ($1, $2, $3::jsonb, '{"expr": "avg(t)"}', 'metric', (select id from metric_type where name = $4)) returning id::text`,
			name, kind, selector, out).Scan(&id); err != nil {
			t.Fatal(err)
		}
		mustExec(t, conn, `insert into calc_rule_input (rule_id, position, alias, lane, metric_type_id)
			values ($1::uuid, 0, 't', 'metric', (select id from metric_type where name = 'cm-temp'))`, id)
		return id
	}
	one := scalar(t, conn, `select id::text from component where name = 'cm-one'`)
	sysA := scalar(t, conn, `select id::text from system where name = 'cm-sys-a'`)
	listed := rule("cm-listed", "component", "cm-out-a", `{"components": ["`+one+`"]}`)
	typed := rule("cm-typed", "component", "cm-out-b", `{"component_types": ["cm-display"]}`)
	every := rule("cm-every", "component", "cm-out-c", `{}`)
	sysListed := rule("cm-sys-listed", "system", "cm-out-d", `{"systems": ["`+sysA+`"]}`)
	sysTyped := rule("cm-sys-typed", "system", "cm-out-e", `{"system_types": ["cm-room"]}`)
	sysEvery := rule("cm-sys-every", "system", "cm-out-f", `{}`)
	// Empty-selector rules on a key no product reports fit nowhere: one whose
	// output a component already holds keeps that component's product, one
	// with no output anywhere stays unbound.
	mustExec(t, conn, `insert into metric_type (name, data_type) values ('cm-pushed', 'float'), ('cm-held-out', 'float')`)
	mustExec(t, conn, `insert into property_type (name, data_type) values ('cm-held-flag', 'bool')`)
	quiet := rule("cm-quiet", "component", "cm-quiet", `{}`)
	mustExec(t, conn, `update calc_rule_input set metric_type_id = (select id from metric_type where name = 'cm-pushed') where rule_id = $1::uuid`, quiet)
	var held string
	if err := conn.QueryRow(ctx, `insert into calc_rule (name, owner_kind, selector, reduce, output_lane, output_property_type_id)
		values ('cm-held', 'component', '{}', '{"expr": "max(t) > 0"}', 'property', (select id from property_type where name = 'cm-held-flag'))
		returning id::text`).Scan(&held); err != nil {
		t.Fatal(err)
	}
	mustExec(t, conn, `insert into calc_rule_input (rule_id, position, alias, lane, metric_type_id)
		values ($1::uuid, 0, 't', 'metric', (select id from metric_type where name = 'cm-pushed'))`, held)
	mustExec(t, conn, `insert into property (owner_kind, component_id, property_type_id, value, provenance, source_rule, ts)
		values ('component', (select id from component where name = 'cm-two'), (select id from property_type where name = 'cm-held-flag'), 'true', 'calculated', 'cm-held', now())`)
	// A rule that fits one product and already computed on another's
	// component (its key reaching that one through a push, which no contract
	// declares) is bound at both: fit or evidence, per point.
	mustExec(t, conn, `insert into product (name, kind, component_type_id) values
		('rv-fits', 'device', (select id from component_type where name = 'cm-display')),
		('rv-other', 'device', (select id from component_type where name = 'cm-display'))`)
	mustExec(t, conn, `insert into product_metric (product_id, metric_type_id)
		select p.id, m.id from product p, metric_type m where p.name = 'rv-fits' and m.name = 'cm-temp'`)
	mustExec(t, conn, `insert into component (name, product_id) values ('rv-c', (select id from product where name = 'rv-other'))`)
	mustExec(t, conn, `insert into property_type (name, data_type) values ('rv-flag', 'bool')`)
	var rv string
	if err := conn.QueryRow(ctx, `insert into calc_rule (name, owner_kind, selector, reduce, output_lane, output_property_type_id)
		values ('rv-rule', 'component', '{}', '{"expr": "max(t) > 0"}', 'property', (select id from property_type where name = 'rv-flag'))
		returning id::text`).Scan(&rv); err != nil {
		t.Fatal(err)
	}
	mustExec(t, conn, `insert into calc_rule_input (rule_id, position, alias, lane, metric_type_id)
		values ($1::uuid, 0, 't', 'metric', (select id from metric_type where name = 'cm-temp'))`, rv)
	mustExec(t, conn, `insert into property (owner_kind, component_id, property_type_id, value, provenance, source_rule, ts)
		values ('component', (select id from component where name = 'rv-c'), (select id from property_type where name = 'rv-flag'), 'true', 'calculated', 'rv-rule', now())`)
	// A system built to a slotless standard with slots of its own fits an
	// empty-selector system rule by its own slots, though the rule binds
	// other standards.
	mustExec(t, conn, `insert into system (name, standard_id) values ('cm-sys-c', (select id from standard where name = 'cm-bare'))`)
	mustExec(t, conn, `insert into system_slot (owner_kind, name, system_id) values ('system', 'cm-own', (select id from system where name = 'cm-sys-c'))`)
	// A rule on a key only some transports' probes land fits only the
	// products whose components have an endpoint on such a transport
	// (#3257): tcp-connect-time binds where a component answers tcp, never
	// an snmp-only product.
	mustExec(t, conn, `insert into metric_type (name, data_type) select 'tcp-connect-time', 'float'
		where not exists (select 1 from metric_type where name = 'tcp-connect-time')`)
	mustExec(t, conn, `insert into metric_type (name, data_type) values ('pk-out', 'float')`)
	mustExec(t, conn, `insert into component_type (name) values ('pk-type')`)
	mustExec(t, conn, `insert into product (name, kind, component_type_id) values
		('pk-tcp', 'device', (select id from component_type where name = 'pk-type')),
		('pk-snmp', 'device', (select id from component_type where name = 'pk-type'))`)
	mustExec(t, conn, `insert into component (name, product_id) values ('pk-tcp-c', (select id from product where name = 'pk-tcp')),
		('pk-snmp-c', (select id from product where name = 'pk-snmp'))`)
	mustExec(t, conn, `insert into endpoint (name, transport, component, params) values
		('tcp', 'tcp', (select id from component where name = 'pk-tcp-c'), '{}'::jsonb),
		('snmp', 'snmp', (select id from component where name = 'pk-snmp-c'), '{}'::jsonb)`)
	var pk string
	if err := conn.QueryRow(ctx, `insert into calc_rule (name, owner_kind, selector, reduce, output_lane, output_metric_type_id)
		values ('pk-rule', 'component', '{}', '{"expr": "max(t)"}', 'metric', (select id from metric_type where name = 'pk-out'))
		returning id::text`).Scan(&pk); err != nil {
		t.Fatal(err)
	}
	mustExec(t, conn, `insert into calc_rule_input (rule_id, position, alias, lane, metric_type_id)
		values ($1::uuid, 0, 't', 'metric', (select id from metric_type where name = 'tcp-connect-time'))`, pk)
	// Live work on each tier, which the split carries.
	mustExec(t, conn, `insert into calc_rule_state (rule_id, owner_kind, component_id, computed_at, rule_version, value)
		values ($1::uuid, 'component', $2::uuid, now(), 1, '21')`, listed, one)
	mustExec(t, conn, `insert into calc_rule_state (rule_id, owner_kind, system_id, computed_at, rule_version, value)
		values ($1::uuid, 'system', $2::uuid, now(), 1, '22')`, sysListed, sysA)
	mustExec(t, conn, `insert into calc_pending (rule_id, owner_kind, system_id) values ($1::uuid, 'system', $2::uuid)`, sysEvery, sysA)

	if err := migrate.Run(dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}
	rows := func(sql string) string {
		t.Helper()
		return strings.Join(snapshotRows(t, conn, sql, true), "\n")
	}
	if got := rows(`select p.name from component_calc_rule_binding b join component_calc_rule r on r.id = b.rule_id
			join product p on p.id = b.product_id where r.name = 'pk-rule' and p.name like 'pk-%'`); got != "pk-tcp" {
		t.Errorf("the tcp-connect-time rule binds %q, want only the product answering tcp", got)
	}
	if got, want := rows(`select r.name || ' ' || coalesce(p.name, c.name) from component_calc_rule r
			join component_calc_rule_binding b on b.rule_id = r.id
			left join product p on p.id = b.product_id left join component c on c.id = b.component_id
			where r.name like 'cm-%' or r.name like 'rv-%'`), strings.Join([]string{
		"cm-every cm-thermo-p",
		"cm-every rv-fits",
		"cm-held cm-other-p",
		"cm-listed cm-one",
		"cm-typed cm-display-p",
		"cm-typed cm-other-p",
		"cm-typed cm-panel-p",
		"cm-typed cm-thermo-p",
		"cm-typed rv-fits",
		"cm-typed rv-other",
		"rv-rule cm-thermo-p",
		"rv-rule rv-fits",
		"rv-rule rv-other",
	}, "\n"); got != want {
		t.Errorf("component bindings after the migration:\n%s\nwant:\n%s", got, want)
	}
	if got, want := rows(`select r.name || ' ' || coalesce(st.name, s.name) from system_calc_rule r
			join system_calc_rule_binding b on b.rule_id = r.id
			left join standard st on st.id = b.standard_id left join system s on s.id = b.system_id
			where r.name like 'cm-%' and coalesce(st.name, s.name) like 'cm-%'`), strings.Join([]string{
		"cm-sys-every cm-std",
		"cm-sys-every cm-sys-c",
		"cm-sys-listed cm-sys-a",
		"cm-sys-typed cm-sys-a",
	}, "\n"); got != want {
		t.Errorf("system bindings after the migration:\n%s\nwant:\n%s", got, want)
	}
	// The ids, the inputs, the state and the mark moved with their tier.
	for _, c := range []struct{ table, id string }{{"component_calc_rule", listed}, {"component_calc_rule", typed}, {"component_calc_rule", every},
		{"system_calc_rule", sysListed}, {"system_calc_rule", sysTyped}, {"system_calc_rule", sysEvery}} {
		if n := count(t, conn, `select count(*) from `+c.table+` where id = '`+c.id+`'`); n != 1 {
			t.Errorf("rule %s is not in %s with its id", c.id, c.table)
		}
	}
	if n := count(t, conn, `select count(*) from system_calc_rule_input where rule_id = '`+sysListed+`'`); n != 1 {
		t.Error("a system rule's input did not move with it")
	}
	if got := scalar(t, conn, `select value::text from system_calc_rule_state where rule_id = '`+sysListed+`'`); got != "22" {
		t.Errorf("a system rule's state %q, want 22 carried", got)
	}
	if got := scalar(t, conn, `select value::text from component_calc_rule_state where rule_id = '`+listed+`'`); got != "21" {
		t.Errorf("a component rule's state %q, want 21 kept", got)
	}
	if n := count(t, conn, `select count(*) from system_calc_rule_pending where rule_id = '`+sysEvery+`'`); n != 1 {
		t.Error("a system rule's mark did not move with it")
	}
	if n := count(t, conn, `select count(*) from component_calc_rule where id in ('`+sysListed+`', '`+sysTyped+`', '`+sysEvery+`')`); n != 0 {
		t.Error("a system rule stayed in the component catalog")
	}

	// Rolled back, one table again, each rule with a selector it can say.
	if err := migrate.RollbackBelow(dsn, calcRuleBindingVersion); err != nil {
		t.Fatalf("roll back: %v", err)
	}
	if got := scalar(t, conn, `select owner_kind || ' ' || selector::text from calc_rule where id = '`+sysListed+`'`); got != `system {"systems": ["`+sysA+`"]}` {
		t.Errorf("rolled back, the system rule reads %q", got)
	}
	if got := scalar(t, conn, `select owner_kind || ' ' || selector::text from calc_rule where id = '`+listed+`'`); got != `component {"components": ["`+one+`"]}` {
		t.Errorf("rolled back, the listed rule reads %q", got)
	}
}

// The split's fit reads the server's keys as main's writer registry holds
// them (#3329): a rule on ingest-busy-reply-count, which the server reports,
// binds the server's product; one on bus-consumer-pending, a key the server
// no longer reports, does not.
func TestCalcRulesSplitFitTheServersCurrentKeys(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	if err := migrate.RollbackBelow(dsn, calcRuleBindingVersion); err != nil {
		t.Fatalf("roll back below the split: %v", err)
	}
	conn := connectDSN(t, dsn)
	mustExec(t, conn, `insert into metric_type (name, data_type) values ('ingest-busy-reply-count', 'float'), ('bus-consumer-pending', 'float'),
		('cs-out-a', 'float'), ('cs-out-b', 'float') on conflict do nothing`)
	mustExec(t, conn, `insert into component_type (name) values ('cs-type') on conflict do nothing`)
	mustExec(t, conn, `insert into product (namespace, name, kind, component_type_id, official)
		values ('builtin', $1, 'device', (select id from component_type where name = 'cs-type'), true)
		on conflict do nothing`, storage.ServerProductName)
	for _, r := range []struct{ name, in, out string }{{"cs-busy", "ingest-busy-reply-count", "cs-out-a"}, {"cs-pending", "bus-consumer-pending", "cs-out-b"}} {
		var id string
		if err := conn.QueryRow(ctx, `insert into calc_rule (name, owner_kind, selector, reduce, output_lane, output_metric_type_id)
			values ($1, 'component', '{}', '{"expr": "avg(t)"}', 'metric', (select id from metric_type where name = $2)) returning id::text`,
			r.name, r.out).Scan(&id); err != nil {
			t.Fatal(err)
		}
		mustExec(t, conn, `insert into calc_rule_input (rule_id, position, alias, lane, metric_type_id)
			values ($1::uuid, 0, 't', 'metric', (select id from metric_type where name = $2))`, id, r.in)
	}
	if err := migrate.Run(dsn); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	for rule, want := range map[string]int{"cs-busy": 1, "cs-pending": 0} {
		var n int
		if err := conn.QueryRow(ctx, `select count(*) from component_calc_rule_binding b join component_calc_rule r on r.id = b.rule_id
			join product p on p.id = b.product_id where r.name = $1 and p.namespace = 'builtin' and p.name = $2`, rule, storage.ServerProductName).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != want {
			t.Errorf("%s: %d bindings on the server's product, want %d", rule, n, want)
		}
	}
}

// A calc tier's table says what its owner is (#3329): neither tier's pending
// marks nor its states carry an owner_kind column.
func TestCalcTierSatellitesCarryNoOwnerKind(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	dsn := storagetest.NewDSN(t)
	conn := connectDSN(t, dsn)
	if got := scalar(t, conn, `select coalesce(string_agg(table_name, ',' order by table_name), '') from information_schema.columns
		where table_schema = 'public' and column_name = 'owner_kind' and table_name ~ '^(component|system)_calc_rule_(pending|state)$'`); got != "" {
		t.Errorf("owner_kind is still on %s", got)
	}
}
