package devseed_test

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/devseed"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// Every lab system keeps its health and cause word when an upgraded install
// switches to health from alarms alone (#3656), except the listed changes.
// The corporate lab at 20 systems is seeded on an install still counting
// slots, driven through the lab's outages (a PDU dark under the displays it
// feeds, the training room's routing fault, a hand-raised alarm, and a
// one-off system whose own slot's only member is down), then upgraded: the
// slot rules bound and every system marked. The switch waits for the marks,
// then flips, and the test compares every system and location before and
// after. A transition at the switch is allowed only as a listed change, and
// the test counts them by kind; no component's health row moves.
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
	// An install upgraded from slot math: health counts slots until the
	// switch flips. The gateway opens after, so it reads the switch fresh.
	if _, err := conn.Exec(ctx, `update system_health_switch set mode = 'slots', slot_rules_bound_at = null, switched_at = null`); err != nil {
		t.Fatal(err)
	}
	gw, err := storage.NewPG(ctx, dsn, devseed.SecretProvider())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	r := rootRigOn(t, ctx, gw, conn)

	room, train := "hq-divisible-conference-1", "hq-training-room-1"
	c := func(slot string) string { return room + "-" + slot + "-1" }
	pdu := c("power")
	fed := []string{c("video-bar"), c("codec"), c("main-display"), room + "-main-display-2", c("dsp"), c("control-system"), c("amplifier")}
	r.reach(t, "down", append([]string{pdu}, fed...)...)
	r.sweep(t)
	r.raise(t, c("codec"), "hand-check")
	r.routingFault(t, train)
	r.oneOff(t)
	r.tick(t)

	before := r.healths(t)
	components := r.count(t, `select count(*) from property p join property_type pt on pt.id = p.property_type_id where pt.name = 'health' and p.component_id is not null`)
	last := r.count(t, `select coalesce(max(id), 0) from property`)

	// The upgrade: the boot seed binds the slot rules, and the data step
	// marked every system with a slot that counts, before that.
	if _, err := conn.Exec(ctx, `
		insert into system_event_rule_due (system_id, marked_at)
		select s.id, clock_timestamp() from system s
		on conflict (system_id) do update set marked_at = excluded.marked_at`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `update system_health_switch set slot_rules_bound_at = clock_timestamp()`); err != nil {
		t.Fatal(err)
	}
	if err := gw.SwitchHealthWhenDrained(ctx); err != nil {
		t.Fatal(err)
	}
	if mode := r.mode(t); mode != "slots" {
		t.Fatalf("switch with every system still marked = %q, want slots: health stopped counting slots before the slot rules ran", mode)
	}
	r.tick(t)
	if mode := r.mode(t); mode != "alarms" {
		t.Fatalf("switch once the marks drained = %q, want alarms", mode)
	}
	after := r.healths(t)

	if got := r.count(t, `select count(*) from property p join property_type pt on pt.id = p.property_type_id where pt.name = 'health' and p.component_id is not null`); got != components {
		t.Errorf("component health rows %d before the switch, %d after: a component's row moved", components, got)
	}
	kinds := map[string]int{}
	for _, owner := range slices.Sorted(maps.Keys(before)) {
		b, a := before[owner], after[owner]
		kind, ok := listedChange(b, a)
		if !ok {
			t.Errorf("%s: %s before the switch, %s after: not a listed change", owner, b, a)
			continue
		}
		if kind != "" {
			kinds[strings.SplitN(owner, " ", 2)[0]+" "+kind]++
		}
	}
	// A system or location never recorded before records its first row at
	// the flip's recompute: the healthy it already read as, not a change.
	written := r.count(t, fmt.Sprintf(`select count(*) from property p join property_type pt on pt.id = p.property_type_id
		where pt.name = 'health' and p.component_id is null and p.id > %d
		  and exists (select 1 from property o where o.property_type_id = p.property_type_id and o.id <= %d
			and o.system_id is not distinct from p.system_id and o.location_id is not distinct from p.location_id and o.outpost_id is not distinct from p.outpost_id)`, last, last))
	if first := r.count(t, fmt.Sprintf(`select count(*) from property p join property_type pt on pt.id = p.property_type_id
		where pt.name = 'health' and p.component_id is null and p.id > %d and p.value #>> '{}' <> 'healthy'
		  and not exists (select 1 from property o where o.property_type_id = p.property_type_id and o.id <= %d
			and o.system_id is not distinct from p.system_id and o.location_id is not distinct from p.location_id and o.outpost_id is not distinct from p.outpost_id)`, last, last)); first != 0 {
		t.Errorf("%d owners never recorded before recorded a first row other than healthy at the switch", first)
	}
	moved := 0
	for _, n := range kinds {
		moved += n
	}
	t.Logf("transitions at the switch by kind: %v (%d rows written)", kinds, written)
	if written != moved {
		t.Errorf("the switch wrote %d system and location rows, want %d, one for each listed change", written, moved)
	}
	if kinds["system root named"] == 0 {
		t.Errorf("no system names a root it did not before: the lab's own failures should now name their members' alarms (listed change 5)")
	}
	if a := after["system one-off"]; a.value != "outage" || a.cause != "own" {
		t.Errorf("the one-off system with its own slot = %s, want outage own", a)
	}
}

// recorded is an owner's last recorded health.
type recorded struct{ value, cause, root string }

func (h recorded) String() string { return fmt.Sprintf("%s %s %q", h.value, h.cause, h.root) }

// listedChange is the listed change taking a system or location from b to a,
// "" for none, and false when the move is not a listed change: a value never
// moves, a cause moves only from impacted to own (a root inside the system,
// or on the system itself, listed changes 1 and 2) or from own to impacted
// (an outside root, listed change 3), and a root may be named where none was
// or another named (the earliest-opened holding alarm's root, listed changes
// 5 and 6).
func listedChange(b, a recorded) (string, bool) {
	switch {
	case b == a:
		return "", true
	case b.value != a.value:
		return "", false
	case b.cause == "impacted" && a.cause == "own":
		return "impacted to own", true
	case b.cause == "own" && a.cause == "impacted":
		return "own to impacted", true
	case b.cause == a.cause && b.root == "":
		return "root named", true
	case b.cause == a.cause:
		return "root moved", true
	}
	return "", false
}

// healths is every system's and location's last recorded health, by
// "<kind> <name>".
func (r *rootRig) healths(t *testing.T) map[string]recorded {
	t.Helper()
	rows, err := r.conn.Query(r.ctx, `
		select o.kind || ' ' || o.name, coalesce(l.value #>> '{}', 'healthy'), coalesce(l.cause, ''), coalesce(l.root_alarm_id::text, '')
		from (select 'system' as kind, id, name from system union all select 'location', id, name from location) o
		left join lateral (select p.value, p.cause, p.root_alarm_id from property p
			where (p.system_id = o.id or p.location_id = o.id) and p.property_type_id = (select id from property_type where name = 'health')
			order by p.id desc limit 1) l on true`)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]recorded{}
	for rows.Next() {
		var owner string
		var h recorded
		if err := rows.Scan(&owner, &h.value, &h.cause, &h.root); err != nil {
			t.Fatal(err)
		}
		out[owner] = h
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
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

// oneOff builds a system built to no standard with a slot of its own, its
// only member down.
func (r *rootRig) oneOff(t *testing.T) {
	t.Helper()
	if _, err := r.gw.CreateSystem(r.ctx, "", storage.SystemSpec{Name: "one-off"}, r.all, r.all, r.all); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.SetSystemSlot(r.ctx, "", "system", "one-off", storage.SystemSlotSpec{Name: "display", Label: "Display", Quorum: 1, Impact: "outage"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: "one-off-display"}, r.all, r.all, r.all, r.all, r.all); err != nil {
		t.Fatal(err)
	}
	if err := r.gw.AssignSlot(r.ctx, "", "one-off", "display", "one-off-display", r.all, r.all, r.all, r.all); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.RaiseAlarm(r.ctx, "", "one-off-display", storage.AlarmSpec{Severity: "high", Message: "no picture", DedupKey: "dead"}); err != nil {
		t.Fatal(err)
	}
}
