package devseed_test

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/devseed"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// Every lab system, component and location keeps its health and cause when an
// upgraded install switches to health from alarms alone (#3697), except the
// changes #3645 lists. The corporate lab at 20 systems is seeded on an install
// with none of the shipped system rules, driven through the lab's outages and
// one case for each listed change, and left with the health the release before
// would have recorded (oldHealths). Then it is upgraded: the boot seed binds
// the rules, every system marked due before that. Health holds until the
// marks drain, then flips once, and the test compares every owner before and
// after and counts the moves by kind.
func TestTheLabKeepsItsHealthAcrossTheSwitch(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("seeds the lab fleet and drives its outages")
	}
	ctx := context.Background()
	dsn := devseed.BootSeededDSN(t)
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })
	// An install of the release before: no shipped system rule, and the
	// switch where the upgrade's migration leaves it. The gateway opens
	// after, so it reads the switch fresh.
	for _, sql := range []string{
		`delete from system_event_rule where official`,
		`insert into system_health_switch (mode) values ('slots')
			on conflict (id) do update set mode = 'slots', rules_bound_at = null, switched_at = null`,
	} {
		if _, err := conn.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	gw, err := storage.NewPG(ctx, dsn, devseed.SecretProvider())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	r := rootRigOn(t, ctx, gw, conn)

	// The lab's own outages: a PDU dark under what it feeds in one room, and
	// the training room's routing fault, whose rule explains its no-picture.
	room, train := "hq-divisible-conference-1", "hq-training-room-1"
	c := func(slot string) string { return room + "-" + slot + "-1" }
	r.reach(t, "down", c("power"), c("video-bar"), c("codec"), c("main-display"), room+"-main-display-2", c("dsp"), c("control-system"), c("amplifier"))
	r.sweep(t)
	r.raise(t, c("codec"), "hand-check")
	r.routingFault(t, train)
	cases := r.listedChanges(t)
	r.tick(t)

	old := r.oldHealths(t)
	r.recordOld(t, old)
	before := r.healths(t)
	for o, h := range old {
		if before[o] != h {
			t.Fatalf("%s reads %s before the upgrade, want the %s the release before recorded", r.label(t, o), before[o], h)
		}
	}
	incomplete := r.count(t, `select count(*) from property p join property_type pt on pt.id = p.property_type_id where pt.name = 'health' and p.value #>> '{}' = 'incomplete'`)
	last := r.count(t, `select coalesce(max(id), 0) from property`)

	// The upgrade: the migration marks every system, then the boot seed
	// binds the shipped rules.
	if _, err := conn.Exec(ctx, `insert into system_event_rule_due (system_id, marked_at) select id, clock_timestamp() from system`); err != nil {
		t.Fatal(err)
	}
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	if err := gw.SwitchHealthWhenDrained(ctx); err != nil {
		t.Fatal(err)
	}
	if mode := r.mode(t); mode != "slots" {
		t.Fatalf("switch with every system still marked = %q, want slots: health moved before the rules ran on every system", mode)
	}
	if held := r.healths(t); !maps.Equal(held, before) {
		t.Fatal("a health moved before the switch, want every one held")
	}
	r.tick(t)
	if mode := r.mode(t); mode != "alarms" {
		t.Fatalf("switch once the marks drained = %q, want alarms", mode)
	}
	after := r.healths(t)

	// Each case by name, then every owner by the listed change it is.
	for _, cs := range cases {
		b, a := before["system "+cs.id], after["system "+cs.id]
		if got := b.value + " " + b.cause + " to " + a.value + " " + a.cause; got != cs.want {
			t.Errorf("%s: %s, want %s", cs.name, got, cs.want)
		}
	}
	kinds := map[string]int{}
	moved := 0
	for _, o := range slices.Sorted(maps.Keys(before)) {
		b, a := before[o], after[o]
		if b == a {
			continue
		}
		moved++
		kind := r.change(t, o, b, a)
		if kind == "" {
			t.Errorf("%s: %s before the switch, %s after: not a listed change", r.label(t, o), b, a)
			continue
		}
		kinds[kind]++
	}
	t.Logf("%d of %d owners moved at the switch, by kind: %v", moved, len(before), kinds)
	// The lab's own two faults move one system (its PDU is inside it), its room
	// and its building; the rest are the cases.
	want := map[string]int{
		"component: 5 warning":             1,
		"system: 1 high":                   2, // high-fault and inside-root
		"system: 2 impact none":            1,
		"system: 3 component in no slot":   1,
		"system: 4 average":                1,
		"system: 5 warning":                1,
		"system: 6 incomplete":             1,
		"system: 7 root inside":            1,
		"system: 8 root outside":           1,
		"system: 9 root named":             1,
		"location: 10 follows its systems": 3,
	}
	if !maps.Equal(kinds, want) {
		t.Errorf("moves by kind = %v, want %v", kinds, want)
	}

	// One row for each move and no more, so nothing read healthy in between,
	// and the old incomplete history stands.
	if n := r.count(t, fmt.Sprintf(`select count(*) from property p join property_type pt on pt.id = p.property_type_id
		where pt.name = 'health' and p.owner_kind in ('component', 'system', 'location') and p.id > %d`, last)); n != moved {
		t.Errorf("the switch wrote %d health rows, want %d, one for each move", n, moved)
	}
	if n := r.count(t, `select count(*) from property p join property_type pt on pt.id = p.property_type_id where pt.name = 'health' and p.value #>> '{}' = 'incomplete'`); n != incomplete || n == 0 {
		t.Errorf("%d incomplete rows in the history, want the %d it had", n, incomplete)
	}
	// Change 11: a system alarm opens at its newest input change, here the
	// component alarm behind it, which opened before the upgrade.
	if n := r.count(t, `select count(*) from alarm a join system s on s.id = a.system_id join alarm m on m.id = a.root_alarm_id
		where s.name = 'high-fault' and a.raised_at = m.raised_at`); n != 1 {
		t.Error("high-fault's alarm does not open when its component's did")
	}
	// Changes 8 and 9: the hand-written rule's alarm is caused by its
	// component's root.
	for _, s := range []string{"outside-root", "hand-written"} {
		if n := r.count(t, `select count(*) from alarm a join system s on s.id = a.system_id join system_event_rule x on x.id = a.system_event_rule_id
			where s.name = '`+s+`' and not x.official and a.cleared_at is null and a.root_alarm_id is not null`); n != 1 {
			t.Errorf("%s's own rule's alarm stands under no root, want it a caused alarm", s)
		}
	}
}

// listedCase is a system built for one listed change, and the health and
// cause it moves between.
type listedCase struct{ id, name, want string }

// listedChanges builds a system for each change #3645 lists, all at one
// place of their own.
func (r *rootRig) listedChanges(t *testing.T) []listedCase {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	all := r.all
	_, err := r.gw.CreateLocation(r.ctx, "", storage.LocationSpec{Name: "upgrade-cases", LocationType: "campus"}, all, all)
	must(err)
	component := func(name, system string) {
		t.Helper()
		spec := storage.ComponentSpec{Name: name}
		if system != "" {
			spec.SystemName = &system
		}
		_, err := r.gw.CreateComponent(r.ctx, "", spec, all, all, all, all, all)
		must(err)
	}
	alarm := func(comp, severity string) {
		t.Helper()
		_, err := r.gw.RaiseAlarm(r.ctx, "", comp, storage.AlarmSpec{Severity: severity, Message: "fault", DedupKey: "fault"})
		must(err)
	}
	upstream := func(comp, up string) {
		t.Helper()
		_, err := storagetest.Connect(r.ctx, r.gw, "", comp, storagetest.Link{Upstream: up, Kind: connection.KindNetworkLink}, all)
		must(err)
	}
	var out []listedCase
	// build makes a system with one slot, filled by "<name>-part" unless
	// the slot is "empty".
	build := func(name, slot, want string) {
		t.Helper()
		place := "upgrade-cases"
		s, err := r.gw.CreateSystem(r.ctx, "", storage.SystemSpec{Name: name, LocationName: &place}, all, all, all)
		must(err)
		out = append(out, listedCase{s.ID, name, want})
		_, err = r.gw.SetSystemSlot(r.ctx, "", "system", name, storage.SystemSlotSpec{Name: slot})
		must(err)
		if slot == "empty" {
			return
		}
		component(name+"-part", name)
		must(r.gw.AssignSlot(r.ctx, "", name, slot, name+"-part", all, all, all, all))
	}
	// rule gives a system a hand-written rule on its part's signal-state.
	rule := func(system, severity string) {
		t.Helper()
		_, err := r.gw.CreateSystemEventRule(r.ctx, "", storage.SystemEventRuleSpec{ComponentRead: all, SystemRead: all, SystemUpdate: all, VariableRead: all,
			Name: system + "-dark", FireCriteria: new(`slot.part["signal-state"] == "absent"`), Severity: &severity, FireEventType: new("rule-fired"), BindSystem: system}, all)
		must(err)
		must(r.gw.InsertPropertySamples(r.ctx, storage.PushWriter(), []storage.PropertySampleWrite{{OwnerKind: "component",
			OwnerID: r.idOf(t, system+"-part"), Key: "signal-state", Value: "absent", TS: later(r.clock)}}))
	}

	// 1. A dead component reads by its alarm, not by its slot's impact. A
	// spare still covers one.
	build("high-fault", "part", "degraded own to outage own")
	alarm("high-fault-part", "high")
	build("spare", "part", "healthy  to healthy ")
	component("spare-two", "spare")
	must(r.gw.AssignSlot(r.ctx, "", "spare", "part", "spare-two", all, all, all, all))
	alarm("spare-two", "high")
	// 2. A slot of impact none no longer hides a fault.
	build("no-impact", "optional", "healthy  to outage own")
	alarm("no-impact-part", "high")
	// 3. A component in no slot counts.
	build("no-slot", "part", "healthy  to outage own")
	component("no-slot-loose", "no-slot")
	alarm("no-slot-loose", "high")
	// 4. An Average alarm degrades its system.
	build("average-fault", "part", "healthy  to degraded own")
	alarm("average-fault-part", "average")
	// 5. A Warning degrades neither a component nor a system.
	build("warning", "part", "degraded own to healthy ")
	alarm("warning-part", "warning")
	rule("warning", "warning")
	// 6. An empty slot is a Warning.
	build("unbuilt", "empty", "incomplete own to healthy ")
	// 7. A root inside the system is its own.
	build("inside-root", "part", "degraded impacted to outage own")
	component("inside-switch", "inside-root")
	upstream("inside-root-part", "inside-switch")
	r.outage(t, "inside-switch", "inside-root-part")
	// 8. An outside root makes a system's own alarm a caused alarm too.
	component("outside-switch", "")
	build("outside-root", "part", "outage own to outage impacted")
	upstream("outside-root-part", "outside-switch")
	r.outage(t, "outside-switch", "outside-root-part")
	rule("outside-root", "high")
	// 9. A hand-written rule's alarm stands under its failing component's.
	build("hand-written", "part", "outage own to outage own")
	alarm("hand-written-part", "high")
	rule("hand-written", "high")
	return out
}

func (r *rootRig) idOf(t *testing.T, component string) string {
	t.Helper()
	var id string
	if err := r.conn.QueryRow(r.ctx, `select id::text from component where name = $1`, component).Scan(&id); err != nil {
		t.Fatalf("id of %s: %v", component, err)
	}
	return id
}

// change names the listed change that takes an owner from b to a, "" when
// none does.
func (r *rootRig) change(t *testing.T, owner string, b, a recorded) string {
	t.Helper()
	kind, id := splitOwner(owner)
	switch kind {
	case "component":
		// Only a Warning's effect moved.
		if b.value == "degraded" && a.value == "healthy" {
			return "component: 5 warning"
		}
		return ""
	case "location":
		return "location: 10 follows its systems"
	}
	switch {
	case a.value == "healthy" && b.value == "incomplete":
		return "system: 6 incomplete"
	case a.value == "healthy" && b.value == "degraded":
		return "system: 5 warning"
	case oldRank[a.value] > oldRank[b.value]:
		// Why it reads worse is where the faults behind it are.
		slots := r.column(t, `select distinct x.slot_name from alarm a join severity_level l on l.name = a.severity join alarm_slot x on x.alarm_id = a.id
			where a.system_id = '`+id+`' and a.cleared_at is null and l.health_effect = '`+a.value+`' order by 1 desc`)
		switch {
		case len(slots) == 0:
			return ""
		case slots[0] == "":
			return "system: 3 component in no slot"
		case slots[0] == "optional":
			return "system: 2 impact none"
		case a.value == "degraded":
			return "system: 4 average"
		}
		return "system: 1 high"
	case a.value != b.value:
		return ""
	case b.cause == "impacted" && a.cause == "own":
		return "system: 7 root inside"
	case b.cause == "own" && a.cause == "impacted":
		return "system: 8 root outside"
	case b.cause == a.cause:
		return "system: 9 root named"
	}
	return ""
}

// label is an owner by its name, for a failure's message.
func (r *rootRig) label(t *testing.T, owner string) string {
	t.Helper()
	kind, id := splitOwner(owner)
	return kind + " " + r.column(t, `select name from `+kind+` where id = '`+id+`'`)[0]
}

func (r *rootRig) count(t *testing.T, sql string) int {
	t.Helper()
	var n int
	if err := r.conn.QueryRow(r.ctx, sql).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func (r *rootRig) mode(t *testing.T) string {
	t.Helper()
	var m string
	if err := r.conn.QueryRow(r.ctx, `select mode from system_health_switch`).Scan(&m); err != nil {
		t.Fatal(err)
	}
	return m
}

// tick runs the server's tick twice: the system rules, then what they
// marked.
func (r *rootRig) tick(t *testing.T) {
	t.Helper()
	for range 2 {
		if _, err := r.gw.CalcTick(r.ctx); err != nil {
			t.Fatal(err)
		}
	}
}
