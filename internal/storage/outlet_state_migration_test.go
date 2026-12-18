package storage_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/db"
	"github.com/hyperscaleav/omniglass/internal/migrate"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/jackc/pgx/v5"
)

// ADR-2877 point 10 and the architect's ruling of 2026-11-29 (#2891): the
// PDU's four outlet-N-state types are backfilled onto outlet-state, outlet N
// its instance "N", their history carried and their source kept; rules naming
// them read outlet-state at that instance; an alarm open on them closes with
// the re-key reason and raises afresh; the retired types go. These tests stand
// a database at the head, plant the retired types as the old boot seed held
// them, roll the backfill back (its down is a no-op), plant, and migrate
// forward.

const outletStateVersion = "20261129154749"

const outletStateFile = "migrations/20261129154749_outlet_series_move_to_outlet_state_instances.sql"

// outletStateDB is a database at the head as an install that predates the
// backfill holds it: the four retired types seeded, no outlet-state yet, and
// the backfill not applied. It returns the gateway, a connection and a
// component with rules created against the retired types.
type outletStateDB struct {
	gw   *storage.PG
	dsn  string
	conn *pgx.Conn
	comp *storage.Component
}

func newOutletStateDB(t *testing.T) *outletStateDB {
	t.Helper()
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	t.Cleanup(gw.Close)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	for n := 1; n <= 4; n++ {
		if err := gw.UpsertPropertyType(ctx, storage.PropertyType{Name: outletKey(n), Label: "Outlet State", DataType: "string",
			Validation: []byte(`{"enum": ["on", "off"]}`), Description: "the retired per-outlet type", Official: true}); err != nil {
			t.Fatalf("plant %s: %v", outletKey(n), err)
		}
	}
	all := scope.Set{All: true}
	comp, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "pdu-1"}, all, all, all, all, all)
	if err != nil {
		t.Fatalf("create component: %v", err)
	}
	return &outletStateDB{gw: gw, dsn: dsn, conn: connectDSN(t, dsn), comp: comp}
}

// rollBack takes the database below the backfill, and drops outlet-state and
// set-outlet and power-cycle, which the old boot seed never shipped.
func (d *outletStateDB) rollBack(t *testing.T) {
	t.Helper()
	if err := migrate.RollbackBelow(d.dsn, outletStateVersion); err != nil {
		t.Fatalf("roll back below the backfill: %v", err)
	}
	// set-outlet (#2891) came with outlet-state and targets it, so it goes too.
	// So does the power cycle (#3634), which targets it the same way.
	mustExec(t, d.conn, `delete from command_type where namespace = 'og' and name in ('set-outlet', 'power-cycle')`)
	mustExec(t, d.conn, `delete from property_type where namespace = 'og' and name = 'outlet-state'`)
}

func outletKey(n int) string { return "outlet-" + string(rune('0'+n)) + "-state" }

// TestOutletSeriesMoveToOutletStateInstances is the backfill's round trip:
// each outlet's series reads back as outlet-state at its outlet's instance,
// every row kept with its source and time; a rule on an outlet reads
// outlet-state at that instance, its open alarm closed with the reason and its
// firing and streak gone, a closed alarm kept; a rule on another key and an
// operator's own outlet type stay; the retired types go; the next boot
// seeds over it; and a re-run changes nothing.
func TestOutletSeriesMoveToOutletStateInstances(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	d := newOutletStateDB(t)
	all := scope.Set{All: true}
	exprRule, err := d.gw.CreateEventRule(ctx, "", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "amp-off",
		SampleKey: "outlet-3-state", Fire: rules.Criteria{Expr: `value == "off"`}, Clear: &rules.Criteria{Expr: `value == "on"`},
		Severity: "high"}, all)
	if err != nil {
		t.Fatalf("create the expression rule: %v", err)
	}
	bindEverywhere(t, d.gw, "amp-off")
	shortRule, err := d.gw.CreateEventRule(ctx, "", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "video-off",
		SampleKey: "outlet-1-state", Fire: criteria("eq", "off"), Severity: "high"}, all)
	if err != nil {
		t.Fatalf("create the short-form rule: %v", err)
	}
	bindEverywhere(t, d.gw, "video-off")
	shadowed, err := d.gw.CreateEventRule(ctx, "", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "dsp-off",
		SampleKey: "outlet-2-state", Fire: rules.Criteria{Expr: `value == "off"`}, Severity: "high"}, all)
	if err != nil {
		t.Fatalf("create the rule an operator's own type comes to shadow: %v", err)
	}
	bindEverywhere(t, d.gw, "dsp-off")
	// A criterion that does not lower (a short form on a non-string value)
	// is left as it is, never replaced by {"expr": null}.
	odd, err := d.gw.CreateEventRule(ctx, "", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "pump-odd",
		SampleKey: "outlet-4-state", Fire: rules.Criteria{Expr: `value == "off"`}, Severity: "high"}, all)
	if err != nil {
		t.Fatalf("create the rule whose criterion will not lower: %v", err)
	}
	bindEverywhere(t, d.gw, "pump-odd")
	other, err := d.gw.CreateEventRule(ctx, "", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "hot",
		SampleKey: "temperature", Fire: rules.Criteria{Expr: `value > 50`}, Severity: "high"}, all)
	if err != nil {
		t.Fatalf("create the other rule: %v", err)
	}
	bindEverywhere(t, d.gw, "hot")
	d.rollBack(t)
	conn := d.conn
	mustExec(t, conn, `update event_rule set fire_criteria = '{"op": "eq", "value": 1}'::jsonb where id = $1::uuid`, odd.ID)
	at := func(h int) time.Time { return time.Date(2026, 11, 28, h, 0, 0, 0, time.UTC) }
	prop := func(key, instance, provenance, source, value string, ts time.Time) {
		t.Helper()
		mustExec(t, conn, `insert into property (ts, owner_kind, component_id, property_type_id, instance, value, provenance, source)
			values ($1, 'component', $2::uuid, (select id from property_type where namespace = 'og' and name = $3), $4, to_jsonb($5::text), $6, $7)`,
			ts, d.comp.ID, key, instance, value, provenance, source)
	}
	prop("outlet-1-state", "", "observed", "snmp", "on", at(1))
	prop("outlet-1-state", "", "observed", "snmp", "off", at(2))
	prop("outlet-2-state", "", "observed", "snmp", "on", at(1))
	prop("outlet-3-state", "", "observed", "snmp", "on", at(1))
	prop("outlet-3-state", "", "observed", "snmp", "off", at(3))
	prop("outlet-4-state", "", "observed", "snmp", "off", at(1))
	prop("outlet-4-state", "", "declared", "", "off", at(0)) // an operator's want: carried with the rest
	// A row ADR-0456 stamped with an endpoint whose name is no transport's
	// (#2885 moved only transport-named ones): the endpoint is its observer,
	// so it is carried with the endpoint in source, never dropped with the
	// type; one naming its observer already keeps it.
	prop("outlet-2-state", "pdu-snmp", "observed", "", "off", at(4))
	prop("outlet-2-state", "pdu-feed", "observed", "webex-cloud", "on", at(5))
	// An operator's own event type outlet-2-state shadows the shipped one
	// (the three catalogs are one name space): a rule on that name reads it.
	mustExec(t, conn, `insert into event_type (namespace, name) values ('local', 'outlet-2-state')`)
	// An operator's own outlet type in the local namespace is theirs.
	mustExec(t, conn, `insert into property_type (namespace, name, data_type, description) values ('local', 'outlet-9-state', 'string', 'mine')`)
	// The expression rule fired on outlet 3: its open alarm, firing and
	// streak on the old key, and one it raised and cleared before.
	mustExec(t, conn, `insert into alarm (severity, message, component_id, dedup_key, raised_by_rule_id)
		values ('high', 'amp off', $1::uuid, 'rule:' || $2, $2::uuid)`, d.comp.ID, exprRule.ID)
	mustExec(t, conn, `insert into alarm (severity, message, component_id, dedup_key, raised_by_rule_id, raised_at, cleared_at)
		values ('high', 'amp off', $1::uuid, 'rule:' || $2, $2::uuid, $3, $4)`, d.comp.ID, exprRule.ID, at(1), at(2))
	mustExec(t, conn, `insert into event_rule_firing (rule_id, component_id, instance, since) values ($1::uuid, $2::uuid, '', $3)`, exprRule.ID, d.comp.ID, at(3))
	mustExec(t, conn, `insert into event_rule_state (rule_id, component_id, instance, pending, since) values ($1::uuid, $2::uuid, '', 'clear', $3)`, exprRule.ID, d.comp.ID, at(4))
	// The other rule's open alarm is not the backfill's.
	mustExec(t, conn, `insert into alarm (severity, message, component_id, dedup_key, raised_by_rule_id)
		values ('high', 'hot', $1::uuid, 'rule:' || $2, $2::uuid)`, d.comp.ID, other.ID)

	if err := migrate.Run(d.dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}

	// Each row in place at its new key, its time and source kept.
	rowsSQL := `select t.name || '[' || p.instance || ']' || p.provenance || '@' || p.source || '=' || (p.value #>> '{}') || ' ' || to_char(p.ts at time zone 'UTC', 'HH24')
		from property p join property_type t on t.id = p.property_type_id where p.component_id = '` + d.comp.ID + `'`
	if got, want := sortedCopy(snapshotRows(t, conn, rowsSQL, true)), []string{
		"outlet-state[1]observed@snmp=off 02",
		"outlet-state[1]observed@snmp=on 01",
		"outlet-state[2]observed@pdu-snmp=off 04",
		"outlet-state[2]observed@snmp=on 01",
		"outlet-state[2]observed@webex-cloud=on 05",
		"outlet-state[3]observed@snmp=off 03",
		"outlet-state[3]observed@snmp=on 01",
		"outlet-state[4]declared@=off 00",
		"outlet-state[4]observed@snmp=off 01",
	}; !slices.Equal(got, want) {
		t.Errorf("property rows after the backfill:\n got %v\nwant %v", got, want)
	}
	// The retired types are gone, outlet-state is the shipped shape, and an
	// operator's own type stays.
	if got := sortedCopy(snapshotRows(t, conn, `select namespace || '/' || name || ' ' || data_type || ' ' || coalesce(validation::text, '') || ' ' || official
		from property_type where name like 'outlet-%'`, true)); !slices.Equal(got, []string{
		`builtin/outlet-state string {"enum": ["on", "off"]} true`, `local/outlet-9-state string  false`}) {
		t.Errorf("outlet types after the backfill: %v", got)
	}
	// The rules read outlet-state at their outlet's instance.
	ruleSQL := `select name || ' ' || sample_key || ' ' || coalesce(fire_criteria->>'expr', fire_criteria::text) || ' | ' ||
		coalesce(clear_criteria->>'expr', '') || ' v' || version from component_event_rule where name in ('amp-off', 'video-off', 'dsp-off', 'hot', 'pump-odd')`
	if got, want := sortedCopy(snapshotRows(t, conn, ruleSQL, true)), []string{
		`amp-off outlet-state instance == "3" && (value == "off") | instance == "3" && (value == "on") v` + itoa(int64(exprRule.Version+1)),
		`dsp-off outlet-2-state value == "off" |  v` + itoa(int64(shadowed.Version)),
		`hot temperature value > 50 |  v` + itoa(int64(other.Version)),
		`pump-odd outlet-state {"op": "eq", "value": 1} |  v` + itoa(int64(odd.Version+1)),
		`video-off outlet-state instance == "1" && (value == "off") |  v` + itoa(int64(shortRule.Version+1)),
	}; !slices.Equal(got, want) {
		t.Errorf("rules after the backfill:\n got %v\nwant %v", got, want)
	}
	if got := sortedCopy(snapshotRows(t, conn, `select r.name || ' cleared=' || (a.cleared_at is not null) from alarm a join component_event_rule r on r.id = a.raised_by_rule_id
		where a.component_id = '`+d.comp.ID+`'`, true)); !slices.Equal(got, []string{"amp-off cleared=true", "amp-off cleared=true", "hot cleared=false"}) {
		t.Errorf("alarms after the backfill: %v, want amp-off's both closed and hot's open", got)
	}
	var reasons int
	if err := conn.QueryRow(ctx, `select count(*) from audit_log l join alarm a on a.id::text = l.resource_id
		where l.resource = 'alarm' and l.verb = 'update' and l.actor_user_id is null and a.raised_by_rule_id = $1::uuid
		  and l.new->>'reason' = $2`, exprRule.ID, storage.RekeyedReason).Scan(&reasons); err != nil || reasons != 1 {
		t.Errorf("audit rows closing amp-off's alarm with the reason: %d (%v), want 1", reasons, err)
	}
	var firings, streaks int
	if err := conn.QueryRow(ctx, `select (select count(*) from component_event_rule_firing where rule_id = $1::uuid),
		(select count(*) from component_event_rule_state where rule_id = $1::uuid)`, exprRule.ID).Scan(&firings, &streaks); err != nil || firings != 0 || streaks != 0 {
		t.Errorf("amp-off's firings and streaks on the old key: %d and %d (%v), want none", firings, streaks, err)
	}

	// The next boot seeds over the backfill, keeping the type its rows name.
	var typeID string
	if err := conn.QueryRow(ctx, `select id::text from property_type where namespace = 'builtin' and name = 'outlet-state'`).Scan(&typeID); err != nil {
		t.Fatal(err)
	}
	if err := seed.Run(ctx, d.gw); err != nil {
		t.Fatalf("seed after the backfill: %v", err)
	}
	var after, label string
	if err := conn.QueryRow(ctx, `select id::text, label from property_type where namespace = 'builtin' and name = 'outlet-state'`).Scan(&after, &label); err != nil || after != typeID || label != "Outlet State" {
		t.Errorf("outlet-state after the boot seed: %s %q (%v), want the backfill's row %s, seeded", after, label, err, typeID)
	}

	// A re-run changes nothing.
	// The backfill names the rule tables as they were, below the tier split (#3251).
	if err := migrate.RollbackBelow(d.dsn, ruleCatalogTierVersion); err != nil {
		t.Fatalf("roll back below the tier split: %v", err)
	}
	state := `select 'p' || p.id || p.property_type_id || p.instance || p.source from property p
		union all select 't' || t.id || t.name from property_type t
		union all select 'a' || a.id || coalesce(a.cleared_at::text, '') from alarm a
		union all select 'l' || count(*) from audit_log
		union all select 'r' || r.id || r.version || r.sample_key || r.fire_criteria::text || coalesce(r.clear_criteria::text, '') from event_rule r`
	before := sortedCopy(snapshotRows(t, conn, state, true))
	rerunUp(t, conn, outletStateFile)
	if got := sortedCopy(snapshotRows(t, conn, state, true)); !slices.Equal(before, got) {
		t.Errorf("a re-run of the backfill changed the rows:\nbefore %v\n after %v", before, got)
	}
}

// TestAFreshDatabaseTakesTheBackfillAsNothing: a database that never held the
// retired types gains nothing from the backfill, not even outlet-state, which
// is the boot seed's to write.
func TestAFreshDatabaseTakesTheBackfillAsNothing(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	dsn := storagetest.NewDSN(t)
	conn := connectDSN(t, dsn)
	var n int
	if err := conn.QueryRow(context.Background(), `select count(*) from property_type where name like 'outlet-%'`).Scan(&n); err != nil || n != 0 {
		t.Errorf("outlet types on a fresh database after every migration: %d (%v), want none", n, err)
	}
}

// TestARuleOnAnOutletFiresOnItsInstanceAfterTheBackfill: a rule written on
// outlet-3-state before the backfill fires on outlet-state[3] after it, at
// its instance's key, and no other outlet's reading fires it.
func TestARuleOnAnOutletFiresOnItsInstanceAfterTheBackfill(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	d := newOutletStateDB(t)
	all := scope.Set{All: true}
	rule, err := d.gw.CreateEventRule(ctx, "", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "amp-off",
		SampleKey: "outlet-3-state", Fire: criteria("eq", "off"), Severity: "high"}, all)
	if err != nil {
		t.Fatalf("create rule: %v", err)
	}
	d.rollBack(t)
	if err := migrate.Run(d.dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}
	if err := seed.Run(ctx, d.gw); err != nil {
		t.Fatalf("seed after the backfill: %v", err)
	}
	// pdu-1's product reports no outlet-state and pdu-1 holds no sample of it
	// yet, so the binding migration (#3252) bound the rule to the products
	// that do; it is bound to pdu-1 as an operator would.
	bindComponents(t, d.gw, "amp-off", "pdu-1")
	if _, err := d.gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "edge"}, all, all); err != nil {
		t.Fatalf("create outpost: %v", err)
	}
	mustExec(t, d.conn, `insert into endpoint (name, transport, component, outpost_id, params) values
		('snmp', 'snmp', $1::uuid, (select user_id from outpost where name = 'edge'), '{"target":"10.0.0.1:161"}'::jsonb)`, d.comp.ID)
	base := time.Now().UTC().Truncate(time.Second).Add(-10 * time.Minute)
	land := func(id, instance, v string, at time.Duration) {
		t.Helper()
		if _, err := d.gw.LandBatch(ctx, storage.IngestBatch{BatchID: id, Writer: storage.OutpostWriter(d.comp.ID, "snmp"),
			Properties: []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: d.comp.ID, Key: "outlet-state",
				Instance: instance, Source: "snmp", Value: v, TS: base.Add(at)}}}); err != nil {
			t.Fatalf("land %s: %v", id, err)
		}
	}
	open := func() []string {
		t.Helper()
		got, err := d.gw.ListAlarms(ctx, "pdu-1", storage.AlarmFilter{})
		if err != nil {
			t.Fatalf("list alarms: %v", err)
		}
		var keys []string
		for _, a := range got {
			keys = append(keys, a.DedupKey)
		}
		return keys
	}
	land("two-off", "2", "off", 0)
	if got := open(); len(got) != 0 {
		t.Fatalf("after outlet 2 reads off: open alarms %v, want none (the rule reads outlet 3)", got)
	}
	land("three-off", "3", "off", time.Minute)
	if got := open(); !slices.Equal(got, []string{"rule:" + rule.ID + ":3"}) {
		t.Fatalf("after outlet 3 reads off: open alarms %v, want one at outlet 3's key", got)
	}
}

// rerunUp runs a migration's up section again in one transaction.
func rerunUp(t *testing.T, conn *pgx.Conn, file string) {
	t.Helper()
	ctx := context.Background()
	raw, err := db.FS.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(raw), "-- migrate:down")
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, up); err != nil {
		t.Fatalf("re-run %s: %v", file, err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
}
