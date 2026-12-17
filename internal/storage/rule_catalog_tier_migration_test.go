package storage_test

import (
	"context"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/migrate"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// The rule catalogs split by the tier they evaluate (#3224, #3251): the
// component event rule is component_event_rule and the system event rule
// (#3248's standard rule) is system_event_rule, each with its satellites,
// constraints and indexes, and each gains a binding table a rule is bound
// through (revision-ready, with override columns). History rides along:
// every rule, streak, firing, read, due mark and alarm keeps its row and its
// links.

const ruleCatalogTierVersion = "20261206184103"

// schemaOldRuleNames lists every table, column, constraint or index still
// spelling a retired rule catalog name.
const schemaOldRuleNames = `
	select relname::text from pg_class c join pg_namespace n on n.oid = c.relnamespace
	 where n.nspname = 'public' and (relname ~ '^event_rule' or relname ~ 'standard_rule')
	union all
	select conname::text from pg_constraint con join pg_namespace n on n.oid = con.connamespace
	 where n.nspname = 'public' and (conname ~ '^event_rule' or conname ~ 'standard_rule')
	union all
	select table_name || '.' || column_name from information_schema.columns
	 where table_schema = 'public' and column_name ~ 'standard_rule'
	order by 1`

func TestRuleCatalogsSplitByTierCarryEveryRow(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	if err := migrate.RollbackBelow(dsn, ruleCatalogTierVersion); err != nil {
		t.Fatalf("roll back below the split: %v", err)
	}
	conn := connectDSN(t, dsn)

	// Severity levels are the boot seed's, absent on a bare migrated database.
	mustExec(t, conn, `insert into severity_level (name, rank, health_effect) values ('high', 40, 'outage'), ('warning', 20, 'degraded')`)
	// A component event rule with a streak, a firing, its live row and the
	// alarm it raised.
	mustExec(t, conn, `insert into event_type (name) values ('tier-up'), ('tier-down')`)
	// Its selector names no type, so the later binding migration (#3252)
	// binds it nowhere and the bindings below are the only ones it holds.
	mustExec(t, conn, `insert into event_rule (name, sample_key, sample_lane, fire_criteria, fire_event_type_id, clear_event_type_id, selector)
		values ('tier-rule', 'endpoint-reachable', 'property', '{"op":"eq","value":"down"}',
		        (select id from event_type where name = 'tier-up'), (select id from event_type where name = 'tier-down'), '{"component_types":["tier-none"]}')`)
	mustExec(t, conn, `insert into component (name, product_id) values ('tier-c', (select id from product where name = 'generic-device'))`)
	mustExec(t, conn, `insert into event_rule_state (rule_id, component_id, pending, since)
		values ((select id from event_rule where name = 'tier-rule'), (select id from component where name = 'tier-c'), 'fire', '2026-12-05T00:00:00Z')`)
	mustExec(t, conn, `insert into event_rule_firing (rule_id, component_id, instance, since)
		values ((select id from event_rule where name = 'tier-rule'), (select id from component where name = 'tier-c'), 'tcp', '2026-12-05T00:00:00Z')`)
	mustExec(t, conn, `insert into event_rule_live (rule_id, last_judged_at) values ((select id from event_rule where name = 'tier-rule'), now())`)
	mustExec(t, conn, `insert into alarm (component_id, severity, message, dedup_key, raised_by_rule_id)
		values ((select id from component where name = 'tier-c'), 'high', 'down', 'tier-comp', (select id from event_rule where name = 'tier-rule'))`)

	// A system event rule (a standard rule today) with a read, a streak, a
	// due mark and the system alarm it raised.
	mustExec(t, conn, `insert into standard (name) values ('tier-std')`)
	mustExec(t, conn, `insert into system (name, standard_id) values ('tier-room', (select id from standard where name = 'tier-std'))`)
	mustExec(t, conn, `insert into standard_rule (standard_id, name, fire_criteria, severity)
		values ((select id from standard where name = 'tier-std'), 'tier-sys-rule', 'true', 'high')`)
	mustExec(t, conn, `insert into standard_rule_read (rule_id, standard_id, slot_name, key)
		values ((select id from standard_rule where name = 'tier-sys-rule'), (select id from standard where name = 'tier-std'), 'display', 'signal-state')`)
	mustExec(t, conn, `insert into standard_rule_state (rule_id, system_id, identity, pending, since)
		values ((select id from standard_rule where name = 'tier-sys-rule'), (select id from system where name = 'tier-room'), 'display=x', 'fire', '2026-12-05T00:00:00Z')`)
	mustExec(t, conn, `insert into standard_rule_due (system_id) values ((select id from system where name = 'tier-room'))`)
	mustExec(t, conn, `insert into alarm (owner_kind, system_id, severity, message, dedup_key, standard_rule_id)
		values ('system', (select id from system where name = 'tier-room'), 'high', 'no picture', 'tier-sys', (select id from standard_rule where name = 'tier-sys-rule'))`)

	if err := migrate.Run(dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}
	if left := snapshotRows(t, conn, schemaOldRuleNames, true); len(left) > 0 {
		t.Errorf("after the split the schema still spells a retired rule catalog: %v", left)
	}
	count := func(what, sql string, want int) {
		t.Helper()
		var n int
		if err := conn.QueryRow(ctx, sql).Scan(&n); err != nil || n != want {
			t.Errorf("%s: %d (%v), want %d", what, n, err, want)
		}
	}
	count("the component rule's streak", `select count(*) from component_event_rule_state s join component_event_rule r on r.id = s.rule_id where r.name = 'tier-rule'`, 1)
	count("its firing", `select count(*) from component_event_rule_firing f join component_event_rule r on r.id = f.rule_id where r.name = 'tier-rule' and f.instance = 'tcp'`, 1)
	count("its live row", `select count(*) from component_event_rule_live l join component_event_rule r on r.id = l.rule_id where r.name = 'tier-rule'`, 1)
	count("the alarm it raised", `select count(*) from alarm a join component_event_rule r on r.id = a.raised_by_rule_id where a.dedup_key = 'tier-comp'`, 1)
	count("the system rule's read", `select count(*) from system_event_rule_read x join system_event_rule r on r.id = x.rule_id where r.name = 'tier-sys-rule'`, 1)
	count("its streak", `select count(*) from system_event_rule_state s join system_event_rule r on r.id = s.rule_id where r.name = 'tier-sys-rule'`, 1)
	// Its own mark, and the one the move to health from alarms gives every
	// system (#3697).
	count("the system's due marks", `select count(*) from system_event_rule_due d join system s on s.id = d.system_id where s.name = 'tier-room'`, 2)
	count("the system alarm it raised", `select count(*) from alarm a join system_event_rule r on r.id = a.system_event_rule_id where a.dedup_key = 'tier-sys'`, 1)

	// The binding tables: a rule binds to exactly one point of its tier,
	// once per point, revision-ready (NULL follows the current rule).
	mustExec(t, conn, `insert into component_event_rule_binding (rule_id, product_id)
		values ((select id from component_event_rule where name = 'tier-rule'), (select id from product where name = 'generic-device'))`)
	mustExec(t, conn, `insert into component_event_rule_binding (rule_id, component_id, enabled, severity)
		values ((select id from component_event_rule where name = 'tier-rule'), (select id from component where name = 'tier-c'), false, 'warning')`)
	// The standard rule's own binding to its standard is the later move's
	// (#3253), so the migration to head already holds it.
	mustExec(t, conn, `insert into system_event_rule_binding (rule_id, standard_id)
		select (select id from system_event_rule where name = 'tier-sys-rule'), (select id from standard where name = 'tier-std')
		where not exists (select 1 from system_event_rule_binding b join system_event_rule r on r.id = b.rule_id
			where r.name = 'tier-sys-rule' and b.standard_id is not null)`)
	mustExec(t, conn, `insert into system_event_rule_binding (rule_id, system_id, fire_sustain)
		values ((select id from system_event_rule where name = 'tier-sys-rule'), (select id from system where name = 'tier-room'), '30s')`)
	count("bindings following the current rule", `select (select count(*) from component_event_rule_binding where rule_revision_id is null)
		+ (select count(*) from system_event_rule_binding where rule_revision_id is null)`, 4)
	for what, sql := range map[string]string{
		"a binding naming two points": `insert into component_event_rule_binding (rule_id, product_id, component_id)
			values ((select id from component_event_rule where name = 'tier-rule'), (select id from product where name = 'generic-device'), (select id from component where name = 'tier-c'))`,
		"a binding naming no point": `insert into system_event_rule_binding (rule_id) values ((select id from system_event_rule where name = 'tier-sys-rule'))`,
		"a second binding to one product": `insert into component_event_rule_binding (rule_id, product_id)
			values ((select id from component_event_rule where name = 'tier-rule'), (select id from product where name = 'generic-device'))`,
		"a second binding to one system": `insert into system_event_rule_binding (rule_id, system_id)
			values ((select id from system_event_rule where name = 'tier-sys-rule'), (select id from system where name = 'tier-room'))`,
		"an override at an unknown severity": `insert into component_event_rule_binding (rule_id, component_id, severity)
			values ((select id from component_event_rule where name = 'tier-rule'), (select id from component where name = 'tier-c'), 'nope')`,
	} {
		if _, err := conn.Exec(ctx, sql); err == nil {
			t.Errorf("%s was accepted", what)
		}
	}

	// Rolled back, the rows sit under the old names again.
	if err := migrate.RollbackBelow(dsn, ruleCatalogTierVersion); err != nil {
		t.Fatalf("roll back: %v", err)
	}
	count("the component rule under its old name", `select count(*) from event_rule_state s join event_rule r on r.id = s.rule_id where r.name = 'tier-rule'`, 1)
	count("the system alarm's rule under its old name", `select count(*) from alarm a join standard_rule r on r.id = a.standard_rule_id where a.dedup_key = 'tier-sys'`, 1)
}
