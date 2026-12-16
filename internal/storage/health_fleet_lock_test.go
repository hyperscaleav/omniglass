package storage_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// A write that moves the health of a whole fleet finishes on a Postgres with
// the settings it ships with (#3697). One lock for each component, system and
// location runs its lock table out somewhere between 9,000 and 15,000 of them,
// and the write fails each time it is tried.
func TestAFleetWideHealthWriteFitsAStockPostgres(t *testing.T) {
	t.Parallel()
	ctx, dsn := context.Background(), storagetest.NewStockDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	all := scope.Set{All: true}
	if err := gw.UpsertStandard(ctx, storage.Standard{Name: "classroom-std", Label: "Classroom"}); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateSeverityLevel(ctx, "", storage.SeverityLevel{Name: "note", Label: "Note", Color: "gray", Rank: 5, HealthEffect: "none"}, all); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	exec := func(sql string) {
		t.Helper()
		if _, err := conn.Exec(ctx, sql); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	one := func(sql string) (s string) {
		t.Helper()
		if err := conn.QueryRow(ctx, sql).Scan(&s); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return s
	}
	// 2,000 places, a system in each, and 16,000 components, eight to a
	// system.
	exec(`insert into location (name, location_type) select 'room-' || n, (select id from location_type where name = 'room') from generate_series(1, 2000) n`)
	exec(`insert into system (name, location_id, standard_id) select 'sys-' || substr(l.name, 6), l.id, (select id from standard where name = 'classroom-std') from location l where l.name like 'room-%'`)
	exec(`insert into component (name, product_id) select 'part-' || n, (select id from product where name = 'generic-device') from generate_series(1, 16000) n`)
	exec(`insert into system_member (system_id, component_id, is_primary)
		select s.id, c.id, true from component c join system s on s.name = 'sys-' || (1 + substr(c.name, 6)::int % 2000) where c.name like 'part-%'`)
	exec(`analyze`)
	exec(`insert into alarm (owner_kind, component_id, severity, message, dedup_key) select 'component', id, 'note', 'noted', 'note' from component where name like 'part-%'`)

	t.Run("the switch after an upgrade", func(t *testing.T) {
		exec(`insert into alarm (owner_kind, system_id, severity, message, dedup_key) select 'system', id, 'high', 'down', 'down' from system where name = 'sys-7'`)
		exec(`delete from system_event_rule_due`)
		exec(`insert into system_health_switch (mode, rules_bound_at) values ('slots', clock_timestamp())
			on conflict (id) do update set mode = 'slots', rules_bound_at = clock_timestamp(), switched_at = null`)
		gw.ExportForgetHealthSwitch()
		at := time.Now()
		if err := gw.SwitchHealthWhenDrained(ctx); err != nil {
			t.Fatalf("the switch over 20,000 owners: %v", err)
		}
		t.Logf("switched in %s", time.Since(at).Round(time.Millisecond))
		if got := one(`select mode from system_health_switch`); got != "alarms" {
			t.Fatalf("mode = %q, want alarms", got)
		}
		if got := one(`select string_agg(kind || ' ' || v || ' ' || n, ', ' order by kind, v) from (
			select owner_kind as kind, value #>> '{}' as v, count(*) as n from property
			where property_type_id = (select id from property_type where name = 'health')
			  and (component_id in (select id from component where name like 'part-%') or system_id in (select id from system where name like 'sys-%')
			    or location_id in (select id from location where name like 'room-%')) group by 1, 2) x`); got != "component healthy 16000, location healthy 1999, location outage 1, system healthy 1999, system outage 1" {
			t.Fatalf("health recorded = %q", got)
		}
	})

	t.Run("an edit of what a level means", func(t *testing.T) {
		effect := "degraded"
		if _, err := gw.UpdateSeverityLevel(ctx, "", "note", storage.SeverityLevelPatch{HealthEffect: &effect}, all); err != nil {
			t.Fatalf("a level with 16,000 open alarms: %v", err)
		}
		if got := one(`select count(distinct component_id)::text from property where value = '"degraded"'
			and property_type_id = (select id from property_type where name = 'health')`); got != "16000" {
			t.Fatalf("%s components read degraded, want 16000", got)
		}
	})

	t.Run("a standard's binding", func(t *testing.T) {
		var locks string
		gw.ExportSetBindingWriteHook(func(string) error {
			locks = one(`select count(*)::text from pg_locks where locktype = 'advisory'`)
			return nil
		})
		defer gw.ExportSetBindingWriteHook(nil)
		sev := "note"
		if _, err := gw.CreateSystemEventRuleBinding(ctx, "", "system-incomplete", storage.SystemEventRuleBindingSpec{Standard: "classroom-std",
			Overrides: storage.SystemEventRuleOverrides{Severity: &sev}}, all, all, all); err != nil {
			t.Fatal(err)
		}
		if len(locks) > 3 {
			t.Fatalf("a binding on a standard of 2,000 systems held %s locks, want it bounded", locks)
		}
	})
}

// The switch holds up no write for long, and never waits on one for long: with
// a write's health locks held it leaves the switch to a later tick.
func TestTheSwitchGivesWayToAWriteInProgress(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.sweep(t)
	f.slotsMode(t, `clock_timestamp()`)
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(f.ctx)
	tx, err := conn.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(f.ctx) }()
	if err := f.gw.ExportLockHealth(f.ctx, tx, "component", f.projector); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(f.ctx, 10*time.Second)
	defer cancel()
	if err := f.gw.SwitchHealthWhenDrained(ctx); err != nil {
		t.Fatalf("a switch that meets a write in progress = %v, want it left to the next tick", err)
	}
	if got := f.switchMode(t); got != "slots" {
		t.Fatalf("switch with a write in progress = %q, want slots", got)
	}
	if err := tx.Rollback(f.ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.gw.SwitchHealthWhenDrained(f.ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.switchMode(t); got != "alarms" {
		t.Fatalf("switch on the next tick = %q, want alarms", got)
	}
}
