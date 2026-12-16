package storage_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/health"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/jackc/pgx/v5"
)

// healthFixture is the fleet the health tests reason over: a location tree with
// a system in its deepest room, a standard that wants one table mic, and a room
// bar staffing it. Everything below asserts on how an alarm travels this chain.
type healthFixture struct {
	dsn  string
	gw   *storage.PG
	conn *pgx.Conn
	all  scope.Set
	bar  storage.Product // minted video-bar product staffing the table-mic slot
}

func newHealthFixture(t *testing.T) *healthFixture {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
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
	storagetest.CreateShippedStandards(t, gw)
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })

	f := &healthFixture{dsn: dsn, gw: gw, conn: conn, all: scope.Set{All: true}}

	// hq (campus) > hq-b1 (building) > hq-r1 (room), with the system in the room,
	// so the rollup has two ancestor hops to climb and a miss is visible.
	f.mustLocation(t, ctx, "hq", "campus", nil)
	f.mustLocation(t, ctx, "hq-b1", "building", ptrStr("hq"))
	f.mustLocation(t, ctx, "hq-r1", "room", ptrStr("hq-b1"))

	if err := gw.UpsertStandard(ctx, storage.Standard{Name: "health-huddle", Label: "Health Huddle"}); err != nil {
		t.Fatalf("create standard: %v", err)
	}
	std, room := "health-huddle", "hq-r1"
	if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{
		Name: "hq-huddle", StandardID: &std, LocationName: &room,
	}, f.all, f.all, all); err != nil {
		t.Fatalf("create system: %v", err)
	}
	// One table mic, quorum 1, so a dead one takes its system down.
	if _, err := gw.SetSystemSlot(ctx, "", "standard", "health-huddle", storage.SystemSlotSpec{
		Name: "table-mic", Label: "Table microphone", Quorum: new(1),
		AcceptedTypes: []string{"video-bar"},
	}); err != nil {
		t.Fatalf("declare slot: %v", err)
	}

	// A minted video-bar product satisfies the accepted type; tests that need
	// another video-bar occupant reuse f.bar.
	f.bar = storagetest.MintProduct(t, ctx, gw, "video-bar")
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "bar-1", ProductName: &f.bar.Name}, f.all, f.all, all, all, all); err != nil {
		t.Fatalf("create component: %v", err)
	}
	if err := gw.AssignSlot(ctx, "", "hq-huddle", "table-mic", "bar-1", f.all, f.all, f.all, f.all); err != nil {
		t.Fatalf("assign: %v", err)
	}
	// The shipped reachability rule reaches a component through the
	// transport of the endpoint a probe sample names (#3254); bar-1's
	// samples name endpoints it has no row for, so it is bound directly.
	bindComponents(t, gw, "reachability-lost", "bar-1")
	return f
}

func (f *healthFixture) mustLocation(t *testing.T, ctx context.Context, name, kind string, parent *string) {
	t.Helper()
	if _, err := f.gw.CreateLocation(ctx, "", storage.LocationSpec{
		Name: name, LocationType: kind, ParentName: parent,
	}, f.all, f.all); err != nil {
		t.Fatalf("create location %s: %v", name, err)
	}
}

// recorded counts the health rows for one owner and returns the latest value.
// The count is what proves the transition-only discipline: the verdict alone
// cannot tell a write that changed something from one that wrote a duplicate.
// settle runs the server's tick: the system rule round that turns alarms on a
// system's components into alarms on the system.
func (f *healthFixture) settle(t *testing.T, ctx context.Context) {
	t.Helper()
	if _, err := f.gw.CalcTick(ctx); err != nil {
		t.Fatalf("tick: %v", err)
	}
}

func (f *healthFixture) recorded(t *testing.T, ctx context.Context, ownerKind, ownerID string) (int, string) {
	t.Helper()
	// A component reaches its system's health through the shipped rules'
	// alarms (#3697), so the system tick runs before a recorded verdict is read.
	f.settle(t, ctx)
	col := map[string]string{"component": "component_id", "system": "system_id", "location": "location_id"}[ownerKind]
	if col == "" {
		t.Fatalf("unknown owner kind %q", ownerKind)
	}
	var n int
	var latest *string
	// The arc stores the owner's id; the tests speak names, so the id resolves here.
	//
	// "Latest" is the highest id, NOT the newest ts, matching every production read
	// of a recorded verdict (recordHealth's transition check, subtreeSystemHealth,
	// SystemHealth). A health row's ts is clock_timestamp() evaluated in the SELECT
	// list, while its id comes from the identity sequence applied when the row is
	// inserted, so the timestamp is taken BEFORE the id is assigned. Two concurrent
	// inserts can therefore land with ts inverted relative to id, and a reader
	// ordering by ts then disagrees with the writer about which row is current.
	// This helper used to order by ts, which is why it reported verdicts the
	// gateway never produced (#356).
	owner := `(select id from ` + ownerKind + ` where name = $1)`
	if err := f.conn.QueryRow(ctx, `
		select count(*), (select value #>> '{}' from property
			where `+col+` = `+owner+` and property_type_id = (select id from property_type where name = 'health') order by id desc limit 1)
		from property where `+col+` = `+owner+` and property_type_id = (select id from property_type where name = 'health')`, ownerID).Scan(&n, &latest); err != nil {
		t.Fatalf("read recorded health %s/%s: %v", ownerKind, ownerID, err)
	}
	if latest == nil {
		return n, ""
	}
	return n, *latest
}

func ptrStr(s string) *string { return &s }

// verdictSeq flattens a transition series to just its values, which is what the
// assertions are actually about.
func verdictSeq(ts []storage.HealthTransition) []string {
	out := make([]string, 0, len(ts))
	for _, t := range ts {
		out = append(out, t.Value)
	}
	return out
}

func sameSeq(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

// TestHealthTransitionsThroughTheChain is the slice's central proof. An alarm
// that takes a component down (its own verdict, no longer per-capability, #626)
// must move the component, its system, and every location above it, recording
// exactly one row each; a SECOND alarm that changes no verdict must record
// nothing at all; and clearing must move everything back. The second-alarm
// assertion is the transition-only property, which is what makes the history a
// record of transitions rather than of writes.
func TestHealthTransitionsThroughTheChain(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()

	// Baseline. Staffing the slot already recorded a healthy start for everything
	// in the chain, so the assertions below are on the DELTA an alarm causes.
	// The component is down, its slot has no spare, so everything above it is
	// down too.
	type owner struct {
		kind, id, downWant string
	}
	chain := []owner{
		{"component", "bar-1", "outage"}, {"system", "hq-huddle", "outage"},
		{"location", "hq-r1", "outage"}, {"location", "hq-b1", "outage"}, {"location", "hq", "outage"},
	}
	before := map[owner]int{}
	for _, o := range chain {
		n, v := f.recorded(t, ctx, o.kind, o.id)
		if v != "healthy" {
			t.Fatalf("baseline %s/%s = %q, want healthy (the first value is always recorded)", o.kind, o.id, v)
		}
		before[o] = n
	}

	// The high alarm takes bar-1 down, its only occupant, so the slot drops
	// below quorum.
	alarm, err := f.gw.RaiseAlarm(ctx, "", "bar-1", storage.AlarmSpec{
		Severity: "high", Message: "mic array not responding",
	})
	if err != nil {
		t.Fatalf("raise alarm: %v", err)
	}

	for _, o := range chain {
		n, v := f.recorded(t, ctx, o.kind, o.id)
		if v != o.downWant {
			t.Errorf("after the alarm %s/%s = %q, want %s", o.kind, o.id, v, o.downWant)
		}
		if got := n - before[o]; got != 1 {
			t.Errorf("%s/%s recorded %d rows for one transition, want exactly 1", o.kind, o.id, got)
		}
		before[o] = n
	}

	// A SECOND, lesser alarm that changes nothing: the component is already
	// outage from the first, worse wins so it stays outage, and the slot is
	// already below quorum, so no verdict in the chain moves. Nothing may be
	// written. This is the property the whole recording design exists for.
	second, err := f.gw.RaiseAlarm(ctx, "", "bar-1", storage.AlarmSpec{
		Severity: "warning", Message: "speaker distortion",
	})
	if err != nil {
		t.Fatalf("raise second alarm: %v", err)
	}
	for _, o := range chain {
		n, _ := f.recorded(t, ctx, o.kind, o.id)
		if n != before[o] {
			t.Errorf("%s/%s recorded %d rows for a no-op recompute, want %d (transition-only)",
				o.kind, o.id, n, before[o])
		}
	}

	// Clearing the second alarm still leaves the first one active, so still
	// nothing moves.
	if err := f.gw.ClearAlarm(ctx, "", "bar-1", second.ID); err != nil {
		t.Fatalf("clear second alarm: %v", err)
	}
	for _, o := range chain {
		n, v := f.recorded(t, ctx, o.kind, o.id)
		if n != before[o] || v != o.downWant {
			t.Errorf("%s/%s = %d rows / %q after clearing a non-deciding alarm, want %d / %s",
				o.kind, o.id, n, v, before[o], o.downWant)
		}
	}

	// Clearing the deciding alarm returns the whole chain to healthy, one row each.
	if err := f.gw.ClearAlarm(ctx, "", "bar-1", alarm.ID); err != nil {
		t.Fatalf("clear alarm: %v", err)
	}
	for _, o := range chain {
		n, v := f.recorded(t, ctx, o.kind, o.id)
		if v != "healthy" {
			t.Errorf("after the clear %s/%s = %q, want healthy", o.kind, o.id, v)
		}
		if got := n - before[o]; got != 1 {
			t.Errorf("%s/%s recorded %d rows for the recovery, want exactly 1", o.kind, o.id, got)
		}
	}

	// Clearing an already-cleared alarm is an explicit miss, not a silent success.
	if err := f.gw.ClearAlarm(ctx, "", "bar-1", alarm.ID); !errors.Is(err, storage.ErrAlarmNotFound) {
		t.Errorf("clear twice: err = %v, want ErrAlarmNotFound", err)
	}
}

// TestHealthReportNamesTheCause is the reconciliation UX in one assertion: a
// degraded system must say WHICH slot is impaired, WHICH assigned component is
// down, and WHICH alarm took it down. A verdict an operator cannot act on is not
// worth recording.
func TestHealthReportNamesTheCause(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()

	alarm, err := f.gw.RaiseAlarm(ctx, "", "bar-1", storage.AlarmSpec{
		Severity: "high", Message: "mic array not responding",
	})
	if err != nil {
		t.Fatalf("raise alarm: %v", err)
	}

	f.settle(t, ctx)
	rep, err := f.gw.SystemHealth(ctx, "hq-huddle", storage.HealthRange{}, f.all, f.all)
	if err != nil {
		t.Fatalf("system health: %v", err)
	}
	if rep.Verdict != "outage" {
		t.Fatalf("system verdict = %q, want outage", rep.Verdict)
	}
	if len(rep.Alarms) != 1 || rep.Alarms[0].RootAlarmID != alarm.ID || len(rep.Alarms[0].Slots) != 1 ||
		rep.Alarms[0].Slots[0].Slot != "table-mic" || rep.Alarms[0].Slots[0].ComponentName != "bar-1" {
		t.Fatalf("system alarms = %+v, want one naming bar-1 in table-mic, under its alarm %s", rep.Alarms, alarm.ID)
	}
	if len(rep.Slots) != 1 {
		t.Fatalf("slots = %+v, want the one table-mic", rep.Slots)
	}
	slot := rep.Slots[0]
	if slot.Name != "table-mic" || !slot.Impaired || slot.Satisfying != 0 || slot.Quorum != 1 {
		t.Fatalf("slot = %+v, want table-mic impaired with 0 of 1 satisfying", slot)
	}
	if slot.Healthy != 0 {
		t.Errorf("slot healthy = %d, want 0", slot.Healthy)
	}
	if !hasAll(slot.Down, "bar-1") || len(slot.Down) != 1 {
		t.Errorf("down = %v, want exactly the assigned component the alarm took down (bar-1)", slot.Down)
	}
	if len(slot.Alarms) != 1 || slot.Alarms[0].ID != alarm.ID {
		t.Fatalf("alarms = %+v, want the one that caused it (%s)", slot.Alarms, alarm.ID)
	}
	if slot.Alarms[0].Message != "mic array not responding" {
		t.Errorf("alarm message = %q, want the operator's own words back", slot.Alarms[0].Message)
	}
	// The transitions are the transitions, oldest first, and the series tells the whole
	// story of the fixture: healthy from the moment the system was created, the
	// short slot and then the assignment moving nothing (a short slot is a
	// Warning), and outage now.
	if got := verdictSeq(rep.Transitions); !sameSeq(got, []string{"healthy", "outage"}) {
		t.Fatalf("transitions = %v, want healthy (created), outage (alarm)", got)
	}

	// The location report is the drill-down: it names the system at fault rather
	// than repeating the slot detail, which the system read already answers.
	f.settle(t, ctx)
	loc, err := f.gw.LocationHealth(ctx, "hq", storage.HealthRange{}, f.all, f.all)
	if err != nil {
		t.Fatalf("location health: %v", err)
	}
	if loc.Verdict != "outage" {
		t.Errorf("location verdict = %q, want outage", loc.Verdict)
	}
	if len(loc.Systems) != 1 || loc.Systems[0].Name != "hq-huddle" || loc.Systems[0].Verdict != "outage" {
		t.Fatalf("location systems = %+v, want hq-huddle in outage", loc.Systems)
	}
}

// TestHealthFollowsTheSlotsQuorum proves a slot's quorum reaches health at the
// declaration write, with nothing else moving: 0 makes the slot optional, so
// the dead component in it moves nothing above itself, and 1 makes it needed
// again.
func TestHealthFollowsTheSlotsQuorum(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()

	if _, err := f.gw.RaiseAlarm(ctx, "", "bar-1", storage.AlarmSpec{Severity: "high", Message: "mic dead"}); err != nil {
		t.Fatalf("raise alarm: %v", err)
	}
	declare := func(quorum int) error {
		_, err := f.gw.SetSystemSlot(ctx, "", "standard", "health-huddle", storage.SystemSlotSpec{
			Name: "table-mic", Label: "Table microphone", Quorum: &quorum, AcceptedTypes: []string{"video-bar"}})
		return err
	}
	for _, c := range []struct {
		quorum int
		want   string
	}{{1, "outage"}, {0, "healthy"}, {1, "outage"}} {
		if err := declare(c.quorum); err != nil {
			t.Fatalf("declare the slot at quorum %d: %v", c.quorum, err)
		}
		for _, o := range []struct{ kind, id string }{{"system", "hq-huddle"}, {"location", "hq"}} {
			if _, v := f.recorded(t, ctx, o.kind, o.id); v != c.want {
				t.Errorf("%s %s at quorum %d = %q, want %s", o.kind, o.id, c.quorum, v, c.want)
			}
		}
		// The component is down whatever its system needs.
		if _, v := f.recorded(t, ctx, "component", "bar-1"); v != "outage" {
			t.Errorf("component at quorum %d = %q, want outage", c.quorum, v)
		}
		// So the slot names it as down, optional or not.
		rep, err := f.gw.SystemHealth(ctx, "hq-huddle", storage.HealthRange{}, f.all, f.all)
		if err != nil {
			t.Fatalf("system health at quorum %d: %v", c.quorum, err)
		}
		if len(rep.Slots) != 1 || !slices.Equal(rep.Slots[0].Down, []string{"bar-1"}) {
			t.Errorf("slots at quorum %d = %+v, want table-mic with bar-1 down", c.quorum, rep.Slots)
		}
	}
	// A negative quorum is a named refusal, not a constraint violation.
	if err := declare(-1); !errors.Is(err, storage.ErrSlotQuorum) {
		t.Errorf("a quorum of -1: err = %v, want ErrSlotQuorum", err)
	}
}

// openRules is the shipped rules with an open alarm on a system, by name.
func (f *healthFixture) openRules(t *testing.T, ctx context.Context, system string) string {
	t.Helper()
	f.settle(t, ctx)
	var got string
	if err := f.conn.QueryRow(ctx, `select coalesce(string_agg(r.name, ' ' order by r.name), '') from alarm a
		join system_event_rule r on r.id = a.system_event_rule_id join system s on s.id = a.system_id
		where s.name = $1 and a.cleared_at is null`, system).Scan(&got); err != nil {
		t.Fatalf("read %s's open rules: %v", system, err)
	}
	return got
}

// TestAShortSlotWarnsAndMovesNoHealth proves the writes that remove a link wake
// the system's rules: unassigning the only component opens the Warning that the
// slot is short, staffing it again clears it, and health moves with neither.
// The component going down, still assigned, is an outage.
func TestAShortSlotWarnsAndMovesNoHealth(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()

	expect := func(when, rules, verdict string) {
		t.Helper()
		if got := f.openRules(t, ctx, "hq-huddle"); got != rules {
			t.Fatalf("%s: open rules = %q, want %q", when, got, rules)
		}
		if _, v := f.recorded(t, ctx, "system", "hq-huddle"); v != verdict {
			t.Fatalf("%s: system = %q, want %s", when, v, verdict)
		}
	}
	expect("staffed", "", "healthy")
	if err := f.gw.UnassignSlot(ctx, "", "hq-huddle", "table-mic", "bar-1", f.all, f.all, f.all, f.all); err != nil {
		t.Fatalf("unassign: %v", err)
	}
	expect("after unassigning the only component", "system-incomplete", "healthy")
	if err := f.gw.AssignSlot(ctx, "", "hq-huddle", "table-mic", "bar-1", f.all, f.all, f.all, f.all); err != nil {
		t.Fatalf("re-assign: %v", err)
	}
	expect("after staffing it again", "", "healthy")
	alarm, err := f.gw.RaiseAlarm(ctx, "", "bar-1", storage.AlarmSpec{Severity: "high", Message: "mic dead"})
	if err != nil {
		t.Fatalf("raise alarm: %v", err)
	}
	expect("after the component went down", "component-outage", "outage")
	if err := f.gw.ClearAlarm(ctx, "", "bar-1", alarm.ID); err != nil {
		t.Fatalf("clear alarm: %v", err)
	}
	expect("after it recovered", "", "healthy")
}

// TestAlarmListingAndRefusals covers the alarm surface's own contract: the active
// set versus the history, and the request faults that must not read as server
// errors.
func TestAlarmListingAndRefusals(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()

	a1, err := f.gw.RaiseAlarm(ctx, "", "bar-1", storage.AlarmSpec{
		Severity: "warning", Message: "one",
	})
	if err != nil {
		t.Fatalf("raise: %v", err)
	}
	if _, err := f.gw.RaiseAlarm(ctx, "", "bar-1", storage.AlarmSpec{Severity: "info", Message: "two"}); err != nil {
		t.Fatalf("raise second: %v", err)
	}
	if got, _ := f.gw.ListAlarms(ctx, "bar-1", storage.AlarmFilter{}); len(got) != 2 {
		t.Fatalf("active alarms = %d, want 2", len(got))
	}
	if err := f.gw.ClearAlarm(ctx, "", "bar-1", a1.ID); err != nil {
		t.Fatalf("clear: %v", err)
	}
	active, _ := f.gw.ListAlarms(ctx, "bar-1", storage.AlarmFilter{})
	if len(active) != 1 || active[0].ClearedAt != nil {
		t.Fatalf("active after clearing one = %+v, want just the uncleared one", active)
	}
	all, _ := f.gw.ListAlarms(ctx, "bar-1", storage.AlarmFilter{IncludeCleared: true})
	if len(all) != 2 {
		t.Fatalf("history = %d, want 2: clearing keeps the row", len(all))
	}

	// Request faults, each its own named sentinel.
	if _, err := f.gw.RaiseAlarm(ctx, "", "no-such-component", storage.AlarmSpec{Severity: "info"}); !errors.Is(err, storage.ErrComponentNotFound) {
		t.Errorf("raise on unknown component: err = %v, want ErrComponentNotFound", err)
	}
	if _, err := f.gw.RaiseAlarm(ctx, "", "bar-1", storage.AlarmSpec{Severity: "apocalyptic"}); !errors.Is(err, storage.ErrAlarmSeverity) {
		t.Errorf("bad severity: err = %v, want ErrAlarmSeverity", err)
	}
	// A malformed id must not reach Postgres as a cast error.
	if err := f.gw.ClearAlarm(ctx, "", "bar-1", "not-a-uuid"); !errors.Is(err, storage.ErrAlarmNotFound) {
		t.Errorf("malformed alarm id: err = %v, want ErrAlarmNotFound", err)
	}
	if _, err := f.gw.ListAlarms(ctx, "no-such-component", storage.AlarmFilter{}); !errors.Is(err, storage.ErrComponentNotFound) {
		t.Errorf("list on unknown component: err = %v, want ErrComponentNotFound", err)
	}
}

// mustAgree is the invariant the report owes an operator: the headline health and
// the evidence printed beside it must be the same answer. A report that says
// healthy next to an outage alarm, or next to a slot whose dead component nothing
// covers for, is worse than no report, because it is believed.
func mustAgree(t *testing.T, rep *storage.HealthReport) {
	t.Helper()
	effects := map[string]health.Value{"average": health.Degraded, "high": health.Outage, "disaster": health.Outage}
	want := health.Healthy
	for _, a := range rep.Alarms {
		want = max(want, effects[a.Severity])
	}
	if rep.Verdict != want.String() {
		t.Fatalf("health %q contradicts its own alarms (the worst is %q): %+v", rep.Verdict, want, rep.Alarms)
	}
	for _, s := range rep.Slots {
		if s.Active && s.Satisfying < s.Quorum && len(s.Down) > 0 && rep.Verdict != "outage" {
			t.Fatalf("health %q beside slot %s, %d of %d working with %v down", rep.Verdict, s.Name, s.Satisfying, s.Quorum, s.Down)
		}
	}
}

// TestHealthReportOfAFreshSystem: a system created against a standard that
// already declares slots inherits them the instant it exists, with nobody
// assigned. Nothing in it is broken, so it reads healthy, with the Warning that
// its slot is short beside it (#3697).
func TestHealthReportOfAFreshSystem(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()

	// The standard and its slot exist BEFORE the system does, which is the ordering
	// that used to leave nothing recorded for the system at read time.
	if err := f.gw.UpsertStandard(ctx, storage.Standard{Name: "health-podium", Label: "Health Podium"}); err != nil {
		t.Fatalf("create standard: %v", err)
	}
	if _, err := f.gw.SetSystemSlot(ctx, "", "standard", "health-podium", storage.SystemSlotSpec{
		Name: "mic", Label: "Microphone", Quorum: new(1),
		AcceptedTypes: []string{"video-bar"},
	}); err != nil {
		t.Fatalf("declare slot: %v", err)
	}
	std, room := "health-podium", "hq-r1"
	if _, err := f.gw.CreateSystem(ctx, "", storage.SystemSpec{
		Name: "fresh", StandardID: &std, LocationName: &room,
	}, f.all, f.all, all); err != nil {
		t.Fatalf("create system: %v", err)
	}

	f.settle(t, ctx)
	rep, err := f.gw.SystemHealth(ctx, "fresh", storage.HealthRange{}, f.all, f.all)
	if err != nil {
		t.Fatalf("system health: %v", err)
	}
	if len(rep.Slots) != 1 || !rep.Slots[0].Impaired {
		t.Fatalf("slots = %+v, want the one inherited mic slot, short", rep.Slots)
	}
	if rep.Verdict != "healthy" || len(rep.Alarms) != 1 || *rep.Alarms[0].RaisedByRule != "system-incomplete" || rep.Alarms[0].Severity != "warning" {
		t.Fatalf("health = %q with alarms %+v, want healthy with the system-incomplete Warning", rep.Verdict, rep.Alarms)
	}
	mustAgree(t, rep)

	// Creating it recorded the opening transition, so the history has a defined start
	// rather than beginning at whatever later write happened to notice.
	n, v := f.recorded(t, ctx, "system", "fresh")
	if n != 1 || v != "healthy" {
		t.Fatalf("recorded = %d rows / %q, want exactly 1 / healthy (the opening value)", n, v)
	}
	if got := verdictSeq(rep.Transitions); !sameSeq(got, []string{"healthy"}) {
		t.Fatalf("transitions = %v, want the single opening transition", got)
	}
}

// TestHealthSurvivesARename is the consequence of recording an opening verdict:
// every system now has a history from the moment it exists, so the rename the
// console offers has to carry that history rather than trip over it. The record
// addresses its owner by name, and a name is renameable, so the reference moves
// with the entity.
func TestHealthSurvivesARename(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()

	room := "hq-r1"
	if _, err := f.gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "plain", LocationName: &room}, f.all, f.all, all); err != nil {
		t.Fatalf("create system: %v", err)
	}
	before, v := f.recorded(t, ctx, "system", "plain")
	if before != 1 || v != "healthy" {
		t.Fatalf("opening record = %d rows / %q, want 1 / healthy", before, v)
	}

	renamed := "plain-renamed"
	if _, err := f.gw.RenameSystem(ctx, "", "plain", renamed, f.all, f.all, false); err != nil {
		t.Fatalf("rename: %v", err)
	}
	if n, v := f.recorded(t, ctx, "system", renamed); n != before || v != "healthy" {
		t.Fatalf("history after the rename = %d rows / %q, want %d / healthy under the new name", n, v, before)
	}
	if n, _ := f.recorded(t, ctx, "system", "plain"); n != 0 {
		t.Errorf("old name still holds %d health rows, want none: the history moved, it was not copied", n)
	}
}

// TestHealthMovesOnStandardChange proves the standard swap is a trigger: the
// standard decides which rules are in force, so health can move with no alarm and
// no assignment involved.
func TestHealthMovesOnStandardChange(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()

	// health-plain turns component-outage off for its systems.
	if err := f.gw.UpsertStandard(ctx, storage.Standard{Name: "health-plain", Label: "Health Plain"}); err != nil {
		t.Fatalf("create plain standard: %v", err)
	}
	if _, err := f.gw.CreateSystemEventRuleBinding(ctx, "", "component-outage", storage.SystemEventRuleBindingSpec{Standard: "health-plain",
		Overrides: storage.SystemEventRuleOverrides{Enabled: new(false)}, VariableRead: f.all}, f.all, f.all, f.all); err != nil {
		t.Fatalf("turn component-outage off on health-plain: %v", err)
	}
	if err := f.gw.UpsertStandard(ctx, storage.Standard{Name: "health-podium", Label: "Health Podium"}); err != nil {
		t.Fatalf("create standard: %v", err)
	}
	std, room := "health-podium", "hq-r1"
	if _, err := f.gw.CreateSystem(ctx, "", storage.SystemSpec{
		Name: "fresh", StandardID: &std, LocationName: &room,
	}, f.all, f.all, all); err != nil {
		t.Fatalf("create system: %v", err)
	}
	if _, err := f.gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "fresh-amp", SystemName: new("fresh")}, f.all, f.all, all, all, all); err != nil {
		t.Fatalf("create component: %v", err)
	}
	if _, err := f.gw.RaiseAlarm(ctx, "", "fresh-amp", storage.AlarmSpec{Severity: "high", Message: "dead"}); err != nil {
		t.Fatalf("raise alarm: %v", err)
	}
	before, v := f.recorded(t, ctx, "system", "fresh")
	if v != "outage" {
		t.Fatalf("health with its amplifier down = %q, want outage", v)
	}

	plain := "health-plain"
	if _, err := f.gw.UpdateSystem(ctx, "", "fresh", storage.SystemPatch{StandardID: &plain}, f.all, f.all); err != nil {
		t.Fatalf("change standard: %v", err)
	}
	n, v := f.recorded(t, ctx, "system", "fresh")
	if v != "healthy" {
		t.Fatalf("health after conforming to a standard with the rule off = %q, want healthy", v)
	}
	if n-before != 1 {
		t.Fatalf("recorded %d rows for the standard change, want exactly 1", n-before)
	}

	// Clearing the standard entirely (the one-off conversion) is the same trigger:
	// the rule is in force again, so the outage counts again.
	clear := ""
	if _, err := f.gw.UpdateSystem(ctx, "", "fresh", storage.SystemPatch{StandardID: &clear}, f.all, f.all); err != nil {
		t.Fatalf("clear standard: %v", err)
	}
	if got, v := f.recorded(t, ctx, "system", "fresh"); got != n+1 || v != "outage" {
		t.Errorf("after a conversion to no standard: %d rows / %q, want %d / outage", got, v, n+1)
	}
}

// TestHealthIgnoresProductChange proves a product swap is NOT a health trigger
// any more (#626): a component's own verdict is purely its active alarms, so
// reclassifying it, even to a type no slot would accept, moves nothing already
// recorded. The typed-slot guard is enforced at the NEXT AssignSlot, not
// continuously against an existing assignment.
func TestHealthIgnoresProductChange(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()

	before, v := f.recorded(t, ctx, "system", "hq-huddle")
	if v != "healthy" {
		t.Fatalf("baseline system = %q, want healthy", v)
	}

	// A minted display product is not a video-bar, but bar-1 is already
	// assigned and stays assigned: reclassifying it must record nothing.
	panel := storagetest.MintProduct(t, ctx, f.gw, "display").Name
	if _, err := f.gw.UpdateComponent(ctx, "", "bar-1", storage.ComponentPatch{ProductName: &panel}, f.all, f.all); err != nil {
		t.Fatalf("change product: %v", err)
	}
	if n, v := f.recorded(t, ctx, "system", "hq-huddle"); v != "healthy" || n != before {
		t.Fatalf("system after a product swap = %d rows / %q, want %d / healthy (product no longer moves health)", n, v, before)
	}
	f.settle(t, ctx)
	rep, err := f.gw.SystemHealth(ctx, "hq-huddle", storage.HealthRange{}, f.all, f.all)
	if err != nil {
		t.Fatalf("system health: %v", err)
	}
	if len(rep.Slots) != 1 || rep.Slots[0].Impaired || rep.Slots[0].Satisfying != 1 {
		t.Fatalf("slot = %+v, want table-mic still satisfied by its unchanged assignment", rep.Slots)
	}
	mustAgree(t, rep)

	// Reclassifying back is the same no-op in the other direction.
	if _, err := f.gw.UpdateComponent(ctx, "", "bar-1", storage.ComponentPatch{ProductName: &f.bar.Name}, f.all, f.all); err != nil {
		t.Fatalf("restore product: %v", err)
	}
	if got, v := f.recorded(t, ctx, "system", "hq-huddle"); v != "healthy" || got != before {
		t.Fatalf("system after restoring the product = %d rows / %q, want %d / healthy", got, v, before)
	}

	// An unknown product is still a named refusal, not a constraint violation:
	// that guard lives in UpdateComponent itself, unrelated to health.
	ghost := "no-such-product"
	if _, err := f.gw.UpdateComponent(ctx, "", "bar-1", storage.ComponentPatch{ProductName: &ghost}, f.all, f.all); !errors.Is(err, storage.ErrProductNotFound) {
		t.Errorf("unknown product: err = %v, want ErrProductNotFound", err)
	}
}

// TestHealthMovesOnRelocation proves a system's move recomputes BOTH ends. The
// location it arrived at is reachable from its row; the one it LEFT is not, and
// that one has just improved, which is a transition as real as any failure.
func TestHealthMovesOnRelocation(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()

	// A second branch of the tree to move into, so the departure is visible at the
	// building level and not just the room.
	f.mustLocation(t, ctx, "hq-b2", "building", ptrStr("hq"))
	f.mustLocation(t, ctx, "hq-r2", "room", ptrStr("hq-b2"))

	if _, err := f.gw.RaiseAlarm(ctx, "", "bar-1", storage.AlarmSpec{
		Severity: "high", Message: "mic dead",
	}); err != nil {
		t.Fatalf("raise alarm: %v", err)
	}
	for _, name := range []string{"hq-r1", "hq-b1", "hq"} {
		if _, v := f.recorded(t, ctx, "location", name); v != "outage" {
			t.Fatalf("%s = %q, want outage before the move", name, v)
		}
	}
	campus, _ := f.recorded(t, ctx, "location", "hq")

	room := "hq-r2"
	if _, err := f.gw.MoveSystem(ctx, "", "hq-huddle", storage.SystemMove{LocationName: &room}, f.all, f.all, all); err != nil {
		t.Fatalf("relocate: %v", err)
	}

	// The branch it left recovers, all the way up to the building.
	for _, name := range []string{"hq-r1", "hq-b1"} {
		if _, v := f.recorded(t, ctx, "location", name); v != "healthy" {
			t.Errorf("%s = %q after the system left, want healthy: the old location must be recomputed too", name, v)
		}
	}
	// The branch it arrived in takes the verdict on.
	for _, name := range []string{"hq-r2", "hq-b2"} {
		if _, v := f.recorded(t, ctx, "location", name); v != "outage" {
			t.Errorf("%s = %q after the system arrived, want outage", name, v)
		}
	}
	// The campus is above both branches, so nothing about it changed and nothing may
	// be written for it.
	if n, v := f.recorded(t, ctx, "location", "hq"); n != campus || v != "outage" {
		t.Errorf("campus = %d rows / %q, want %d / outage: the move did not change it", n, v, campus)
	}
	// The reports agree with the systems they list, on both ends of the move.
	for _, tc := range []struct{ name, want string }{{"hq-r1", "healthy"}, {"hq-r2", "outage"}} {
		f.settle(t, ctx)
		rep, err := f.gw.LocationHealth(ctx, tc.name, storage.HealthRange{}, f.all, f.all)
		if err != nil {
			t.Fatalf("location health %s: %v", tc.name, err)
		}
		if rep.Verdict != tc.want {
			t.Errorf("%s verdict = %q, want %q", tc.name, rep.Verdict, tc.want)
		}
		if got := health.RollUp(reportedVerdicts(rep.Systems)).String(); got != rep.Verdict {
			t.Errorf("%s verdict %q contradicts the systems it lists (%+v)", tc.name, rep.Verdict, rep.Systems)
		}
	}
}

// TestHealthMovesOnLocationMove is the location-tier twin of the relocate proof
// above (#642). A location that moves carries every system in its own subtree
// from one ancestor chain to another, so BOTH chains have to be recomputed: the
// chain it left loses that contribution (an improvement, a transition as real as any
// failure) and the chain it joins takes it on.
//
// Both sides are asserted, and each is asserted TWO levels up, which is what
// makes the test load-bearing in both directions at once. Asserting only the
// arrival would pass an implementation that never names the location left
// behind, which is half the defect; asserting only the direct parent on each
// side would pass one that named the two parents and never walked above them.
// The two branches hang off DIFFERENT roots so nothing is shared above the
// move: a common ancestor would read the same verdict either way and prove
// nothing.
func TestHealthMovesOnLocationMove(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()

	// north-campus > north-b1 > mover-room (the room that moves, holding a
	// degraded system), and south-campus > south-b1 > anchor-room (a healthy
	// system, so the arrival branch has a RECORDED healthy verdict to move off
	// of rather than no history at all).
	f.mustLocation(t, ctx, "north-campus", "campus", nil)
	f.mustLocation(t, ctx, "north-b1", "building", ptrStr("north-campus"))
	f.mustLocation(t, ctx, "mover-room", "room", ptrStr("north-b1"))
	f.mustLocation(t, ctx, "south-campus", "campus", nil)
	f.mustLocation(t, ctx, "south-b1", "building", ptrStr("south-campus"))
	f.mustLocation(t, ctx, "anchor-room", "room", ptrStr("south-b1"))

	anchorRoom := "anchor-room"
	if _, err := f.gw.CreateSystem(ctx, "", storage.SystemSpec{
		Name: "anchor-sys", LocationName: &anchorRoom,
	}, f.all, f.all, all); err != nil {
		t.Fatalf("create anchor system: %v", err)
	}
	moverRoom := "mover-room"
	if _, err := f.gw.CreateSystem(ctx, "", storage.SystemSpec{
		Name: "mover-sys", LocationName: &moverRoom,
	}, f.all, f.all, all); err != nil {
		t.Fatalf("create mover system: %v", err)
	}
	// A component in it with an Average alarm is what makes it degraded.
	if _, err := f.gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "mover-amp", SystemName: new("mover-sys")}, f.all, f.all, all, all, all); err != nil {
		t.Fatalf("create mover component: %v", err)
	}
	if _, err := f.gw.RaiseAlarm(ctx, "", "mover-amp", storage.AlarmSpec{Severity: "average", Message: "running hot"}); err != nil {
		t.Fatalf("raise alarm: %v", err)
	}

	for _, tc := range []struct{ name, want string }{
		{"mover-room", "degraded"}, {"north-b1", "degraded"}, {"north-campus", "degraded"},
		{"anchor-room", "healthy"}, {"south-b1", "healthy"}, {"south-campus", "healthy"},
	} {
		if _, v := f.recorded(t, ctx, "location", tc.name); v != tc.want {
			t.Fatalf("%s = %q before the move, want %q", tc.name, v, tc.want)
		}
	}
	moverRows, _ := f.recorded(t, ctx, "location", "mover-room")
	anchorRows, _ := f.recorded(t, ctx, "location", "anchor-room")

	newParent := "south-b1"
	if _, err := f.gw.MoveLocation(ctx, "", "mover-room", storage.LocationMove{ParentName: &newParent}, f.all, f.all); err != nil {
		t.Fatalf("move location: %v", err)
	}

	// The chain it left recovers, the direct parent and the root above it.
	for _, name := range []string{"north-b1", "north-campus"} {
		if _, v := f.recorded(t, ctx, "location", name); v != "healthy" {
			t.Errorf("%s = %q after the room left, want healthy: the ancestors of the OLD parent must be recomputed too (series %v)",
				name, v, f.healthSeries(t, ctx, "location", name))
		}
	}
	// The chain it joined takes the verdict on, to the same depth.
	for _, name := range []string{"south-b1", "south-campus"} {
		if _, v := f.recorded(t, ctx, "location", name); v != "degraded" {
			t.Errorf("%s = %q after the room arrived, want degraded: the ancestors of the NEW parent must be recomputed too (series %v)",
				name, v, f.healthSeries(t, ctx, "location", name))
		}
	}
	// The moved room's own verdict folds its own subtree, which travelled with
	// it, so nothing about it changed and nothing may be written for it. Same
	// for the room that never moved.
	if n, v := f.recorded(t, ctx, "location", "mover-room"); n != moverRows || v != "degraded" {
		t.Errorf("mover-room = %d rows / %q, want %d / degraded: its own subtree did not change", n, v, moverRows)
	}
	if n, v := f.recorded(t, ctx, "location", "anchor-room"); n != anchorRows || v != "healthy" {
		t.Errorf("anchor-room = %d rows / %q, want %d / healthy: an unrelated room must not be rewritten", n, v, anchorRows)
	}

	// The record and the report agree on both ends: a location cannot read
	// healthy over a system it itself lists as degraded.
	for _, tc := range []struct{ name, want string }{
		{"north-b1", "healthy"}, {"north-campus", "healthy"},
		{"south-b1", "degraded"}, {"south-campus", "degraded"},
	} {
		f.settle(t, ctx)
		rep, err := f.gw.LocationHealth(ctx, tc.name, storage.HealthRange{}, f.all, f.all)
		if err != nil {
			t.Fatalf("location health %s: %v", tc.name, err)
		}
		if rep.Verdict != tc.want {
			t.Errorf("%s reported verdict = %q, want %q (systems %+v)", tc.name, rep.Verdict, tc.want, rep.Systems)
		}
		if _, recorded := f.recorded(t, ctx, "location", tc.name); recorded != rep.Verdict {
			t.Errorf("%s recorded %q disagrees with the reported %q: a real transition went unrecorded (series %v)",
				tc.name, recorded, rep.Verdict, f.healthSeries(t, ctx, "location", tc.name))
		}
	}
	f.assertTransitionOnly(t, ctx)
}

// reportedVerdicts reads the drill-down's verdicts back for the consistency check.
func reportedVerdicts(systems []storage.HealthSystem) []health.Value {
	out := make([]health.Value, 0, len(systems))
	for _, s := range systems {
		out = append(out, health.ParseValue(s.Verdict))
	}
	return out
}

// TestHealthReadScope proves the health reads are scope-injected like every other
// read: a system or location outside the caller's scope is a non-disclosing
// not-found, never a forbidden that confirms it exists.
func TestHealthReadScope(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()

	none := scope.Set{}
	if _, err := f.gw.SystemHealth(ctx, "hq-huddle", storage.HealthRange{}, none, none); !errors.Is(err, storage.ErrSystemNotFound) {
		t.Errorf("out-of-scope system health: err = %v, want ErrSystemNotFound", err)
	}
	if _, err := f.gw.LocationHealth(ctx, "hq", storage.HealthRange{}, none, none); !errors.Is(err, storage.ErrLocationNotFound) {
		t.Errorf("out-of-scope location health: err = %v, want ErrLocationNotFound", err)
	}
	// The drill-down is scoped on the system tier (#2487): a location read
	// with no system read names no system, and a set resolved for another tier
	// is a wiring error rather than a quietly empty drill-down.
	f.settle(t, ctx)
	rep, err := f.gw.LocationHealth(ctx, "hq", storage.HealthRange{}, f.all, none)
	if err != nil {
		t.Fatalf("location health with no system read: %v", err)
	}
	if len(rep.Systems) != 0 {
		t.Errorf("location health with no system read names %+v, want none", rep.Systems)
	}
	if _, err := f.gw.LocationHealth(ctx, "hq", storage.HealthRange{}, f.all, scope.Set{Resource: "component"}); !errors.Is(err, storage.ErrScopeWiring) {
		t.Errorf("location health with a component-tier system read: err = %v, want ErrScopeWiring", err)
	}
	if _, err := f.gw.SystemHealth(ctx, "no-such-system", storage.HealthRange{}, f.all, f.all); !errors.Is(err, storage.ErrSystemNotFound) {
		t.Errorf("unknown system health: err = %v, want ErrSystemNotFound", err)
	}
}

// TestAlarmImpairsComponentImpairsSlot is the chain end to end: an alarm takes
// a component down, its slot loses its only occupant, and the component-outage
// rule takes the system down.
func TestAlarmImpairsComponentImpairsSlot(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()

	if _, v := f.recorded(t, ctx, "system", "hq-huddle"); v != "healthy" {
		t.Fatalf("baseline system = %q, want healthy", v)
	}

	if _, err := f.gw.RaiseAlarm(ctx, "", "bar-1", storage.AlarmSpec{
		Severity: "high", Message: "mic array not responding",
	}); err != nil {
		t.Fatalf("raise alarm: %v", err)
	}

	if _, v := f.recorded(t, ctx, "component", "bar-1"); v != "outage" {
		t.Errorf("component = %q, want outage: only a critical alarm takes it down (a degraded component still occupies)", v)
	}

	f.settle(t, ctx)
	rep, err := f.gw.SystemHealth(ctx, "hq-huddle", storage.HealthRange{}, f.all, f.all)
	if err != nil {
		t.Fatalf("system health: %v", err)
	}
	if len(rep.Slots) != 1 || rep.Slots[0].Name != "table-mic" {
		t.Fatalf("slots = %+v, want the one table-mic", rep.Slots)
	}
	slot := rep.Slots[0]
	if slot.Satisfying != 0 {
		t.Errorf("satisfying = %d, want 0: the alarm impairs the component wholesale, not per capability", slot.Satisfying)
	}
	if !slot.Impaired {
		t.Errorf("slot impaired = %v, want true: quorum 1 with 0 satisfying", slot.Impaired)
	}
	if rep.Verdict != "outage" {
		t.Fatalf("system health = %q, want outage", rep.Verdict)
	}
	if _, v := f.recorded(t, ctx, "system", "hq-huddle"); v != "outage" {
		t.Errorf("recorded system = %q, want outage", v)
	}
}

// TestADegradedOccupantWorksButIsNotHealthy pins the two counts a slot keeps: a
// degraded component still works, so it satisfies its slot and the slot is not
// short, but it is not a healthy one, so with no spare its system is degraded.
func TestADegradedOccupantWorksButIsNotHealthy(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()

	if _, err := f.gw.RaiseAlarm(ctx, "", "bar-1", storage.AlarmSpec{
		Severity: "average", Message: "mic array a little quiet",
	}); err != nil {
		t.Fatalf("raise alarm: %v", err)
	}
	if _, v := f.recorded(t, ctx, "component", "bar-1"); v != "degraded" {
		t.Errorf("component = %q, want degraded (an Average alarm)", v)
	}
	if _, v := f.recorded(t, ctx, "system", "hq-huddle"); v != "degraded" {
		t.Errorf("recorded system = %q, want degraded", v)
	}
	rep, err := f.gw.SystemHealth(ctx, "hq-huddle", storage.HealthRange{}, f.all, f.all)
	if err != nil {
		t.Fatalf("system health: %v", err)
	}
	if len(rep.Slots) != 1 {
		t.Fatalf("slots = %+v, want the one table-mic", rep.Slots)
	}
	if s := rep.Slots[0]; s.Satisfying != 1 || s.Healthy != 0 || s.Impaired {
		t.Errorf("slot = %d working, %d healthy, impaired %v, want 1, 0 and false", s.Satisfying, s.Healthy, s.Impaired)
	}
	mustAgree(t, rep)
}

// TestAlarmOnSpareDoesNotShort proves the other half of the arithmetic: a slot
// staffed past its quorum absorbs one down occupant without moving. Two
// components fill a quorum-1 slot; an alarm on one of them takes it down, but
// the other still occupies the slot, so the slot, and the system above it,
// hold healthy.
func TestAlarmOnSpareDoesNotShort(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()

	if _, err := f.gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "bar-2", ProductName: &f.bar.Name}, f.all, f.all, all, all, all); err != nil {
		t.Fatalf("create second component: %v", err)
	}
	if err := f.gw.AssignSlot(ctx, "", "hq-huddle", "table-mic", "bar-2", f.all, f.all, f.all, f.all); err != nil {
		t.Fatalf("assign spare: %v", err)
	}
	if _, v := f.recorded(t, ctx, "system", "hq-huddle"); v != "healthy" {
		t.Fatalf("baseline system with two occupants = %q, want healthy", v)
	}

	if _, err := f.gw.RaiseAlarm(ctx, "", "bar-1", storage.AlarmSpec{
		Severity: "high", Message: "mic array not responding",
	}); err != nil {
		t.Fatalf("raise alarm: %v", err)
	}
	if _, v := f.recorded(t, ctx, "component", "bar-1"); v != "outage" {
		t.Errorf("component = %q, want outage (a critical alarm)", v)
	}

	f.settle(t, ctx)
	rep, err := f.gw.SystemHealth(ctx, "hq-huddle", storage.HealthRange{}, f.all, f.all)
	if err != nil {
		t.Fatalf("system health: %v", err)
	}
	slot := rep.Slots[0]
	if slot.Satisfying != 1 {
		t.Errorf("satisfying = %d, want 1: bar-2 still occupies the slot", slot.Satisfying)
	}
	if slot.Impaired {
		t.Errorf("slot impaired = %v, want false: quorum 1 is still met by the spare", slot.Impaired)
	}
	// The slot is fine, but the component is not, so the slot still names it.
	if !slices.Equal(slot.Down, []string{"bar-1"}) || len(slot.Alarms) != 1 {
		t.Errorf("down = %v with %d alarms, want bar-1 and its alarm though the spare covers it", slot.Down, len(slot.Alarms))
	}
	if rep.Verdict != "healthy" {
		t.Fatalf("system verdict = %q, want healthy: the down component is not the only occupant", rep.Verdict)
	}
	if _, v := f.recorded(t, ctx, "system", "hq-huddle"); v != "healthy" {
		t.Errorf("recorded system = %q, want healthy: nothing may be written for a no-op", v)
	}
}

// TestShortAndUnderstaffedDivergeOnCriticalAlarm pins the vocabulary split
// (#626): the slots read's understaffed (EffectiveSlot.Understaffed, quorum
// minus assignment rows) is health-blind assignment arithmetic, while the
// health read's short (HealthSlot.Short, quorum minus components whose own
// verdict is not outage) is occupancy-aware. An Average alarm degrades the
// assignee but it still occupies its slot (Occupies is Verdict != Outage),
// so the two figures agree; a critical alarm takes the assignee out of its
// slot without touching the assignment row, so understaffed stays 0 while
// short moves to 1. Both are correct under their own definition, which is
// exactly what makes the divergence a feature and not a bug to reconcile.
func TestShortAndUnderstaffedDivergeOnCriticalAlarm(t *testing.T) {
	t.Parallel()
	t.Run("an average alarm does not diverge them", func(t *testing.T) {
		f := newHealthFixture(t)
		ctx := context.Background()

		if _, err := f.gw.RaiseAlarm(ctx, "", "bar-1", storage.AlarmSpec{
			Severity: "average", Message: "mic array a little quiet",
		}); err != nil {
			t.Fatalf("raise alarm: %v", err)
		}

		slots, err := f.gw.EffectiveSlots(ctx, "hq-huddle", f.all, all)
		if err != nil {
			t.Fatalf("effective slots: %v", err)
		}
		if len(slots) != 1 || slots[0].Understaffed() != 0 {
			t.Fatalf("understaffed = %+v, want 0: the assignment row is untouched by an Average alarm", slots)
		}

		f.settle(t, ctx)
		rep, err := f.gw.SystemHealth(ctx, "hq-huddle", storage.HealthRange{}, f.all, f.all)
		if err != nil {
			t.Fatalf("system health: %v", err)
		}
		slot := rep.Slots[0]
		if slot.Short != 0 || slot.Impaired {
			t.Fatalf("short = %d impaired = %v, want 0/false: a degraded component still occupies its slot", slot.Short, slot.Impaired)
		}
		if slots[0].Understaffed() != slot.Short {
			t.Fatalf("understaffed (%d) and short (%d) must agree when nothing has stopped occupying its slot", slots[0].Understaffed(), slot.Short)
		}
	})

	t.Run("a critical alarm diverges them", func(t *testing.T) {
		f := newHealthFixture(t)
		ctx := context.Background()

		if _, err := f.gw.RaiseAlarm(ctx, "", "bar-1", storage.AlarmSpec{
			Severity: "high", Message: "mic array not responding",
		}); err != nil {
			t.Fatalf("raise alarm: %v", err)
		}

		slots, err := f.gw.EffectiveSlots(ctx, "hq-huddle", f.all, all)
		if err != nil {
			t.Fatalf("effective slots: %v", err)
		}
		if len(slots) != 1 || slots[0].Understaffed() != 0 {
			t.Fatalf("understaffed = %+v, want 0: the assignment row is untouched, understaffed is health-blind", slots)
		}

		f.settle(t, ctx)
		rep, err := f.gw.SystemHealth(ctx, "hq-huddle", storage.HealthRange{}, f.all, f.all)
		if err != nil {
			t.Fatalf("system health: %v", err)
		}
		slot := rep.Slots[0]
		if slot.Short != 1 || !slot.Impaired {
			t.Fatalf("short = %d impaired = %v, want 1/true: bar-1 no longer occupies its slot", slot.Short, slot.Impaired)
		}

		// Same slot, same instant, two answers that are each correct under their
		// own definition: understaffed says the slot is fully assigned, short
		// says it is not actually staffed. The divergence itself is the point.
		if slots[0].Understaffed() == slot.Short {
			t.Fatalf("understaffed (%d) and short (%d) must diverge on a critical alarm", slots[0].Understaffed(), slot.Short)
		}
	})
}

// TestRaiseAlarmWithoutCapabilities proves the alarm-raise spec round-trips
// with no capability concept at all: the field retired with the rest of the
// family (#626), so a raise names only severity, message, and a dedup key.
func TestRaiseAlarmWithoutCapabilities(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()

	alarm, err := f.gw.RaiseAlarm(ctx, "", "bar-1", storage.AlarmSpec{
		Severity: "warning", Message: "mic array not responding", DedupKey: "mic-fault",
	})
	if err != nil {
		t.Fatalf("raise alarm: %v", err)
	}
	if alarm.ComponentName != "bar-1" || alarm.Severity != "warning" ||
		alarm.Message != "mic array not responding" || alarm.DedupKey != "mic-fault" || !alarm.Active() {
		t.Fatalf("alarm = %+v, want it to round-trip exactly what was raised", alarm)
	}

	got, err := f.gw.ListAlarms(ctx, "bar-1", storage.AlarmFilter{})
	if err != nil {
		t.Fatalf("list alarms: %v", err)
	}
	if len(got) != 1 || got[0].ID != alarm.ID {
		t.Fatalf("listed alarms = %+v, want the one just raised", got)
	}
	// #557: the winning raise and every read agree on the component, its uuid
	// and its name, rather than the raise echoing the caller's reference.
	if got[0].ComponentID != alarm.ComponentID || got[0].ComponentName != "bar-1" || alarm.ComponentID == "bar-1" {
		t.Fatalf("raise said component %q (%q), the list %q (%q): want one uuid and one name", alarm.ComponentID, alarm.ComponentName, got[0].ComponentID, got[0].ComponentName)
	}
}

// TestLocationHealthSystemsAreAddressable pins #1775: two rooms each holding a
// system called "meeting" read as two entries that differ in an addressable
// field, and that field opens the system.
func TestLocationHealthSystemsAreAddressable(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()
	f.mustLocation(t, ctx, "hq-r2", "room", ptrStr("hq-b1"))
	for _, room := range []string{"hq-r1", "hq-r2"} {
		if _, err := f.gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "meeting", LocationName: ptrStr(room)}, f.all, f.all, f.all); err != nil {
			t.Fatalf("create meeting in %s: %v", room, err)
		}
	}
	f.settle(t, ctx)
	rep, err := f.gw.LocationHealth(ctx, "hq", storage.HealthRange{}, f.all, f.all)
	if err != nil {
		t.Fatalf("location health: %v", err)
	}
	seen := map[string]storage.HealthSystem{}
	for _, s := range rep.Systems {
		if s.Name != "meeting" {
			continue
		}
		if s.Path == "" || s.ID == "" {
			t.Fatalf("entry %+v carries no address", s)
		}
		if _, dup := seen[s.Path]; dup {
			t.Fatalf("two meeting entries share path %q", s.Path)
		}
		seen[s.Path] = s
		if s.Location != "hq.hq-b1.hq-r1" && s.Location != "hq.hq-b1.hq-r2" {
			t.Errorf("location = %q, want the room's dotted path", s.Location)
		}
		got, err := f.gw.GetSystem(ctx, s.Path, f.all)
		if err != nil || got.ID != s.ID {
			t.Errorf("GetSystem(%q) = %v, %v; want system %s", s.Path, got, err, s.ID)
		}
	}
	if len(seen) != 2 {
		t.Fatalf("meeting entries = %d, want 2 distinct", len(seen))
	}
}
