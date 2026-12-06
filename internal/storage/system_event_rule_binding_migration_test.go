package storage_test

import (
	"context"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/migrate"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// A system event rule is a catalog entry bound to standards (#3253): the
// migration turns each standard's rule into a local catalog rule bound to
// that standard, keeping every id and link. A name two standards' rules
// share becomes <standard>-<rule> for each, and an explains list follows the
// rename; a name one standard holds is kept. Every rule writes the generic
// pair, rule-fired and rule-cleared, its severity kept, and an open alarm
// becomes the rule's firing on its system.

const systemRuleBindingVersion = "20261206184107"

func TestStandardRulesBecomeBoundCatalogRules(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	if err := migrate.RollbackBelow(dsn, systemRuleBindingVersion); err != nil {
		t.Fatalf("roll back below the bindings: %v", err)
	}
	conn := connectDSN(t, dsn)

	mustExec(t, conn, `insert into severity_level (name, rank, health_effect) values ('sm-high', 9001, 'outage') on conflict do nothing`)
	mustExec(t, conn, `insert into standard (name) values ('sm-a'), ('sm-b')`)
	mustExec(t, conn, `insert into system (name, standard_id) values ('sm-room', (select id from standard where name = 'sm-a'))`)
	rule := func(std, name string, explains string) {
		t.Helper()
		mustExec(t, conn, `insert into system_event_rule (standard_id, name, fire_criteria, severity, explains)
			values ((select id from standard where name = $1), $2, 'slot.p["k"] == "x"', 'sm-high', $3::text[])`, std, name, explains)
	}
	rule("sm-a", "no-picture", "{}")
	rule("sm-b", "no-picture", "{}")
	// sm-b already holds the name sm-a's rename derives: sm-a's takes -2.
	rule("sm-b", "sm-a-no-picture", "{}")
	rule("sm-a", "routing", "{no-picture}")
	rule("sm-b", "lonely", "{}")
	idOf := func(name string) string {
		t.Helper()
		var id string
		if err := conn.QueryRow(ctx, `select id::text from system_event_rule where name = $1 and standard_id = (select id from standard where name = 'sm-a')`, name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	noPicture := idOf("no-picture")
	mustExec(t, conn, `insert into system_event_rule_read (rule_id, standard_id, slot_name, key)
		values ($1::uuid, (select id from standard where name = 'sm-a'), 'p', 'k')`, noPicture)
	mustExec(t, conn, `insert into alarm (owner_kind, system_id, severity, dedup_key, system_event_rule_id)
		values ('system', (select id from system where name = 'sm-room'), 'sm-high', 'standard-rule:' || $1 || ':p=m1', $1::uuid)`, noPicture)

	if err := migrate.Run(dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}
	got := strings.Join(snapshotRows(t, conn, `select r.name || ' ' || r.namespace || ' ' || coalesce(s.name, '-') || ' ' || ft.name
			|| ' ' || coalesce(ct.name, '-') || ' ' || coalesce(r.severity, '-') || ' [' || array_to_string(r.explains, ',') || ']'
		from system_event_rule r join event_type ft on ft.id = r.fire_event_type_id left join event_type ct on ct.id = r.clear_event_type_id
		left join system_event_rule_binding b on b.rule_id = r.id left join standard s on s.id = b.standard_id`, true), "\n")
	want := strings.Join([]string{
		"lonely local sm-b rule-fired rule-cleared sm-high []",
		"routing local sm-a rule-fired rule-cleared sm-high [sm-a-no-picture-2]",
		"sm-a-no-picture-2 local sm-a rule-fired rule-cleared sm-high []",
		"sm-a-no-picture local sm-b rule-fired rule-cleared sm-high []",
		"sm-b-no-picture local sm-b rule-fired rule-cleared sm-high []",
	}, "\n")
	if got != want {
		t.Errorf("rules after the migration:\n%s\nwant:\n%s", got, want)
	}
	var alarmRule, firing, reads string
	if err := conn.QueryRow(ctx, `select (select r.name from alarm a join system_event_rule r on r.id = a.system_event_rule_id),
		(select r.name || ' ' || f.identity || case when f.from_alarm then ' from-alarm' else '' end from system_event_rule_firing f join system_event_rule r on r.id = f.rule_id),
		(select r.name || ' ' || x.slot_name || '/' || x.key || ' ' || (x.binding_id is null)::text from system_event_rule_read x join system_event_rule r on r.id = x.rule_id)`).
		Scan(&alarmRule, &firing, &reads); err != nil {
		t.Fatal(err)
	}
	if alarmRule != "sm-a-no-picture-2" || firing != "sm-a-no-picture-2 p=m1 from-alarm" || reads != "sm-a-no-picture-2 p/k true" {
		t.Errorf("the alarm names %q, the firing is %q and the read %q; want the renamed rule, its firing p=m1 marked from the alarm, and its own read", alarmRule, firing, reads)
	}
	var bound bool
	if err := conn.QueryRow(ctx, `select exists (select 1 from information_schema.columns where table_name = 'system_event_rule' and column_name = 'standard_id')`).Scan(&bound); err != nil || bound {
		t.Errorf("the rule still names its standard (%v)", err)
	}
	if _, err := conn.Exec(ctx, `insert into system_event_rule (name, fire_criteria, fire_event_type_id)
		values ('routing', 'true', (select id from event_type where name = 'rule-fired'))`); err == nil {
		t.Error("a second local rule named routing was accepted")
	}

	// Rolled back, each rule is its standard's again.
	if err := migrate.RollbackBelow(dsn, systemRuleBindingVersion); err != nil {
		t.Fatalf("roll back: %v", err)
	}
	var owner string
	if err := conn.QueryRow(ctx, `select s.name from system_event_rule r join standard s on s.id = r.standard_id where r.name = 'routing'`).Scan(&owner); err != nil || owner != "sm-a" {
		t.Errorf("rolled back, routing belongs to %q (%v), want sm-a", owner, err)
	}
}
