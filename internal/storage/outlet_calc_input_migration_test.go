package storage_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/migrate"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// #2905: the #2891 backfill moved the PDU's outlet-N-state series onto
// outlet-state instances but could not carry a calc rule reading one (its
// input had no instance to hold), so such a rule kept the retired type alive
// and read nothing new. A calc rule input now names an instance, and a second
// backfill rewrites each input on a retired type to outlet-state at its
// outlet's instance and retires the types it was keeping.

const outletCalcInputFile = "migrations/20261202200100_outlet_calc_inputs_move_to_outlet_state.sql"

// TestOutletCalcRulesSurviveTheBackfill is the round trip on a database that
// predates both backfills: a calc rule on outlet-3-state, and one on two
// outlets, compute their values; after the migrations each reads
// outlet-state at its outlet's instance, its version bumped and the rewrite
// audited, the retired types gone; the next tick computes the same values;
// a reading of another outlet changes nothing and a new reading of its own
// outlet moves it; and a re-run changes nothing.
func TestOutletCalcRulesSurviveTheBackfill(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	d := newOutletStateDB(t)
	for _, name := range []string{"amp-state", "pair-state", "rack-amp-state", "idle-state"} {
		if _, err := d.gw.CreatePropertyType(ctx, "", storage.PropertyTypeSpec{Name: name, DataType: "string"}); err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
	}
	at := time.Now().UTC().Add(-5 * time.Minute)
	prop := func(key, value string, ts time.Time) {
		t.Helper()
		mustExec(t, d.conn, `insert into property (ts, owner_kind, component_id, property_type_id, instance, value, provenance, source)
			values ($1, 'component', $2::uuid, (select id from property_type where namespace = 'builtin' and name = $3), '', to_jsonb($4::text), 'observed', 'snmp')`,
			ts, d.comp.ID, key, value)
	}
	prop("outlet-1-state", "on", at)
	prop("outlet-2-state", "on", at)
	prop("outlet-3-state", "off", at)
	all := scope.Set{All: true}
	// amp[0] is the one value of outlet 3: read unheld at outlet-state it
	// would be outlet 1's (the lowest instance), so the value tells whether
	// the instance is held.
	amp, err := d.gw.CreateCalcRule(ctx, "", storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "amp-power", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "amp", Key: "outlet-3-state"}}, Reduce: rules.CalcReduce{Expr: `amp[0]`}, OutputKey: "amp-state"}, all)
	if err != nil {
		t.Fatalf("create amp-power: %v", err)
	}
	pair, err := d.gw.CreateCalcRule(ctx, "", storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "pair-power", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "video", Key: "outlet-1-state"}, {Alias: "amp", Key: "outlet-3-state"}},
		Reduce: rules.CalcReduce{Expr: `video[0] + "/" + amp[0]`}, OutputKey: "pair-state"}, all)
	if err != nil {
		t.Fatalf("create pair-power: %v", err)
	}
	// A system rule reads its members' outlet 3: the PDU staffs rack-1.
	stem := "rack"
	if _, err := d.gw.CreateSystemType(ctx, "", storage.SystemType{Name: "rack", Label: "Rack", Stem: &stem}); err != nil {
		t.Fatalf("create system type: %v", err)
	}
	rackType := "rack"
	if _, err := d.gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "rack-1", SystemTypeID: &rackType}, all, all, all); err != nil {
		t.Fatalf("create system: %v", err)
	}
	if _, err := d.gw.SetSystemSlot(ctx, "", "system", "rack-1", storage.SystemSlotSpec{Name: "power", Label: "Power", Quorum: 1, Impact: "none"}); err != nil {
		t.Fatalf("declare slot: %v", err)
	}
	if err := d.gw.AssignSlot(ctx, "", "rack-1", "power", "pdu-1", all, all, all, all); err != nil {
		t.Fatalf("assign the PDU: %v", err)
	}
	rack, err := d.gw.CreateCalcRule(ctx, "", storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "rack-amp", OwnerKind: rules.OwnerSystem,
		Inputs: []rules.CalcInput{{Alias: "amp", Key: "outlet-3-state"}}, Reduce: rules.CalcReduce{Expr: `amp[0]`}, OutputKey: "rack-amp-state"}, all)
	if err != nil {
		t.Fatalf("create rack-amp: %v", err)
	}
	if _, err := d.gw.BindCalcRuleUnfit(ctx, rules.OwnerSystem, "rack-amp", storage.CalcRulePoint{System: "rack-1"}, storage.CalcRuleOverrides{}); err != nil {
		t.Fatalf("bind rack-amp: %v", err)
	}
	// A disabled rule is carried too, and stays unmarked.
	off := false
	idle, err := d.gw.CreateCalcRule(ctx, "", storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "idle-amp", OwnerKind: rules.OwnerComponent, Enabled: &off,
		Inputs: []rules.CalcInput{{Alias: "amp", Key: "outlet-3-state"}}, Reduce: rules.CalcReduce{Expr: `amp[0]`}, OutputKey: "idle-state"}, all)
	if err != nil {
		t.Fatalf("create idle-amp: %v", err)
	}
	// The component rules compute on the PDU, bound at it (a rule computes only
	// where a binding reaches, #3256).
	for _, name := range []string{"amp-power", "pair-power", "idle-amp"} {
		if _, err := d.gw.BindCalcRuleUnfit(ctx, rules.OwnerComponent, name, storage.CalcRulePoint{Component: "pdu-1"}, storage.CalcRuleOverrides{}); err != nil {
			t.Fatalf("bind %s: %v", name, err)
		}
	}
	drain := func() {
		t.Helper()
		if _, err := d.gw.DrainCalcPending(ctx, 100); err != nil {
			t.Fatalf("drain: %v", err)
		}
	}
	// state is what each rule last computed on each owner (the PDU, or
	// rack-1): its value, version and the inputs it found missing.
	state := func() []string {
		t.Helper()
		return sortedCopy(snapshotRows(t, d.conn, `select r.name, s.owner_kind, coalesce(s.value #>> '{}', '-'), s.rule_version, coalesce(s.missing::text, '[]')
			from (select rule_id, 'component' as owner_kind, value, rule_version, missing from component_calc_rule_state
				union all select rule_id, 'system', value, rule_version, missing from system_calc_rule_state) s
			join (select id, name from component_calc_rule union all select id, name from system_calc_rule) r on r.id = s.rule_id`, true))
	}
	drain()
	before := []string{"amp-power|component|off|1|[]", "pair-power|component|on/off|1|[]", "rack-amp|system|off|1|[]"}
	if got := state(); !slices.Equal(got, before) {
		t.Fatalf("calc state before the backfills: %v, want %v", got, before)
	}

	d.rollBack(t)
	if err := migrate.Run(d.dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}
	if err := seed.Run(ctx, d.gw); err != nil {
		t.Fatalf("seed after the backfills: %v", err)
	}

	// Each input reads outlet-state at its outlet's instance (read through
	// to_jsonb so a database with no instance column says so, not errors).
	inputSQL := `select r.name || ' ' || i.alias || '=' || t.name || '[' || coalesce(to_jsonb(i)->>'instance', 'no instance') || '] v' || r.version
		from (select * from component_calc_rule_input union all select * from system_calc_rule_input) i
		join (select id, name, version from component_calc_rule union all select id, name, version from system_calc_rule) r on r.id = i.rule_id join property_type t on t.id = i.property_type_id`
	if got, want := sortedCopy(snapshotRows(t, d.conn, inputSQL, true)), []string{
		"amp-power amp=outlet-state[3] v" + itoa(int64(amp.Version+1)),
		"idle-amp amp=outlet-state[3] v" + itoa(int64(idle.Version+1)),
		"pair-power amp=outlet-state[3] v" + itoa(int64(pair.Version+1)),
		"pair-power video=outlet-state[1] v" + itoa(int64(pair.Version+1)),
		"rack-amp amp=outlet-state[3] v" + itoa(int64(rack.Version+1)),
	}; !slices.Equal(got, want) {
		t.Errorf("calc inputs after the backfills:\n got %v\nwant %v", got, want)
	}
	if got := sortedCopy(snapshotRows(t, d.conn, `select namespace || '/' || name from property_type where name like 'outlet-%'`, true)); !slices.Equal(got, []string{"builtin/outlet-state"}) {
		t.Errorf("outlet types after the backfills: %v, want only builtin/outlet-state (the retired types deleted)", got)
	}
	if n := count(t, d.conn, `select count(*) from audit_log where resource = 'calc_rule' and verb = 'update' and actor_user_id is null
		and resource_id in ('`+amp.ID+`', '`+pair.ID+`', '`+rack.ID+`', '`+idle.ID+`')
		and new->>'reason' = 'outlet-N-state became outlet-state at instance N (#2905)'`); n != 4 {
		t.Errorf("audit rows for the rewritten rules: %d, want 4", n)
	}
	if n := count(t, d.conn, `select (select count(*) from component_calc_rule_pending where rule_id = '`+idle.ID+`') + (select count(*) from system_calc_rule_pending where rule_id = '`+idle.ID+`')`); n != 0 {
		t.Errorf("%d marks for the disabled rule, want none", n)
	}
	// The rules' state is rebuilt at their new version: the backfill marks
	// them, and the tick computes the same values from outlet-state.
	drain()
	after := []string{"amp-power|component|off|" + itoa(int64(amp.Version+1)) + "|[]", "pair-power|component|on/off|" + itoa(int64(pair.Version+1)) + "|[]",
		"rack-amp|system|off|" + itoa(int64(rack.Version+1)) + "|[]"}
	if got := state(); !slices.Equal(got, after) {
		t.Fatalf("calc state after the backfills: %v, want %v (the same values, at the new version)", got, after)
	}

	// Another outlet's reading is not the rule's; its own outlet's moves it.
	land := func(instance, v string) {
		t.Helper()
		if err := d.gw.InsertPropertySamples(ctx, storage.PushWriter(), []storage.PropertySampleWrite{{OwnerKind: "component",
			OwnerID: d.comp.ID, Key: "outlet-state", Instance: instance, Value: v, Source: "snmp", TS: time.Now().UTC()}}); err != nil {
			t.Fatalf("land outlet-state[%s]: %v", instance, err)
		}
	}
	land("2", "off")
	drain()
	if got := state(); !slices.Equal(got, after) {
		t.Errorf("calc state after outlet 2 reads off: %v, want %v", got, after)
	}
	land("3", "on")
	drain()
	moved := []string{"amp-power|component|on|" + itoa(int64(amp.Version+1)) + "|[]", "pair-power|component|on/on|" + itoa(int64(pair.Version+1)) + "|[]",
		"rack-amp|system|on|" + itoa(int64(rack.Version+1)) + "|[]"}
	if got := state(); !slices.Equal(got, moved) {
		t.Errorf("calc state after outlet 3 reads on: %v, want %v", got, moved)
	}

	// A re-run changes nothing.
	snapshot := `select 'i' || i.rule_id || i.position || coalesce(i.property_type_id::text, '') || coalesce(to_jsonb(i)->>'instance', '')
			from (select * from component_calc_rule_input union all select * from system_calc_rule_input) i
		union all select 'r' || r.id || r.version from (select id, version from component_calc_rule union all select id, version from system_calc_rule) r
		union all select 't' || t.id || t.name from property_type t
		union all select 'p' || (select count(*) from component_calc_rule_pending) + (select count(*) from system_calc_rule_pending)
		union all select 's' || (select count(*) from component_calc_rule_state) + (select count(*) from system_calc_rule_state)
		union all select 'l' || count(*) from audit_log`
	// The backfill names calc_rule, which the tier split renamed: it runs again
	// at the schema it was written for, so the database goes below the split
	// and migrates forward again. A trip with no re-run is the baseline, so the
	// split's own round trip is not mistaken for the backfill's change.
	trip := func(rerun bool) {
		t.Helper()
		if err := migrate.RollbackBelow(d.dsn, calcTierSplitVersion); err != nil {
			t.Fatalf("roll back below the calc tier split: %v", err)
		}
		if rerun {
			rerunUp(t, d.conn, outletCalcInputFile)
		}
		if err := migrate.Run(d.dsn); err != nil {
			t.Fatalf("migrate forward past the calc tier split: %v", err)
		}
	}
	trip(false)
	was := sortedCopy(snapshotRows(t, d.conn, snapshot, true))
	trip(true)
	if got := sortedCopy(snapshotRows(t, d.conn, snapshot, true)); !slices.Equal(was, got) {
		t.Errorf("a re-run of the backfill changed the rows:\nbefore %v\n after %v", was, got)
	}
}
