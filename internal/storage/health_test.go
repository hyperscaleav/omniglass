package storage_test

import (
	"context"
	"errors"
	"fmt"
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
	// One table mic, quorum 1, an impaired one degrades its system.
	if _, err := gw.SetSystemSlot(ctx, "", "standard", "health-huddle", storage.SystemSlotSpec{
		Name: "table-mic", Label: "Table microphone", Quorum: 1,
		AcceptedTypes: []string{"video-bar"}, Impact: "degraded",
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
// settle runs the server's tick: the system rule round that turns a slot's
// members into alarms on its system.
func (f *healthFixture) settle(t *testing.T, ctx context.Context) {
	t.Helper()
	if _, err := f.gw.CalcTick(ctx); err != nil {
		t.Fatalf("tick: %v", err)
	}
}

func (f *healthFixture) recorded(t *testing.T, ctx context.Context, ownerKind, ownerID string) (int, string) {
	t.Helper()
	// A slot reaches its system's health through the slot rules' alarms
	// (#3656), so the system tick runs before a recorded verdict is read.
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
	// The component's own arc reads the alarm severity directly (outage, once
	// the deciding alarm is critical); everything above it reads the slot's
	// declared impact (degraded), a different axis entirely.
	type owner struct {
		kind, id, downWant string
	}
	chain := []owner{
		{"component", "bar-1", "outage"}, {"system", "hq-huddle", "degraded"},
		{"location", "hq-r1", "degraded"}, {"location", "hq-b1", "degraded"}, {"location", "hq", "degraded"},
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
	if rep.Verdict != "degraded" {
		t.Fatalf("system verdict = %q, want degraded (the slot's impact, not the alarm's severity)", rep.Verdict)
	}
	if len(rep.Slots) != 1 {
		t.Fatalf("slots = %+v, want the one table-mic", rep.Slots)
	}
	slot := rep.Slots[0]
	if slot.Name != "table-mic" || !slot.Impaired || slot.Satisfying != 0 || slot.Quorum != 1 {
		t.Fatalf("slot = %+v, want table-mic impaired with 0 of 1 satisfying", slot)
	}
	if slot.Impact != "degraded" {
		t.Errorf("slot impact = %q, want degraded", slot.Impact)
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
	// story of the fixture: healthy the moment the system was created (its standard
	// wanted nothing yet), degraded when the slot was declared with nobody filling
	// it, healthy once the bar was assigned, degraded again now. Four writes, four
	// transitions, no samples in between.
	if got := verdictSeq(rep.Transitions); !sameSeq(got, []string{"healthy", "incomplete", "healthy", "degraded"}) {
		t.Fatalf("transitions = %v, want healthy (created), incomplete (slot declared unstaffed), healthy (staffed), degraded (alarm)", got)
	}

	// The location report is the drill-down: it names the system at fault rather
	// than repeating the slot detail, which the system read already answers.
	f.settle(t, ctx)
	loc, err := f.gw.LocationHealth(ctx, "hq", storage.HealthRange{}, f.all, f.all)
	if err != nil {
		t.Fatalf("location health: %v", err)
	}
	if loc.Verdict != "degraded" {
		t.Errorf("location verdict = %q, want degraded", loc.Verdict)
	}
	if len(loc.Systems) != 1 || loc.Systems[0].Name != "hq-huddle" || loc.Systems[0].Verdict != "degraded" {
		t.Fatalf("location systems = %+v, want hq-huddle degraded", loc.Systems)
	}
}

// TestHealthImpactAndQuorum proves the two declaration-side levers actually reach
// the verdict: a slot whose impact is outage escalates its system past degraded,
// and one whose impact is none never escalates it at all. Both are recomputed at
// the declaration write, so changing impact alone moves recorded health.
func TestHealthImpactAndQuorum(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()

	if _, err := f.gw.RaiseAlarm(ctx, "", "bar-1", storage.AlarmSpec{
		Severity: "high", Message: "mic dead",
	}); err != nil {
		t.Fatalf("raise alarm: %v", err)
	}
	if _, v := f.recorded(t, ctx, "system", "hq-huddle"); v != "degraded" {
		t.Fatalf("system = %q, want degraded", v)
	}

	// Re-declaring the slot with impact outage escalates the same broken component:
	// the slot it was filling is what decides, not the component.
	if _, err := f.gw.SetSystemSlot(ctx, "", "standard", "health-huddle", storage.SystemSlotSpec{
		Name: "table-mic", Label: "Table microphone", Quorum: 1,
		AcceptedTypes: []string{"video-bar"}, Impact: "outage",
	}); err != nil {
		t.Fatalf("re-declare slot as outage: %v", err)
	}
	if _, v := f.recorded(t, ctx, "system", "hq-huddle"); v != "outage" {
		t.Fatalf("system after impact=outage = %q, want outage", v)
	}
	if _, v := f.recorded(t, ctx, "location", "hq"); v != "outage" {
		t.Errorf("location after impact=outage = %q, want outage (worst-wins climbs)", v)
	}

	// impact none: the slot is still impaired, but its failure is declared not to
	// matter, so the system reads healthy again.
	if _, err := f.gw.SetSystemSlot(ctx, "", "standard", "health-huddle", storage.SystemSlotSpec{
		Name: "table-mic", Label: "Table microphone", Quorum: 1,
		AcceptedTypes: []string{"video-bar"}, Impact: "none",
	}); err != nil {
		t.Fatalf("re-declare slot as none: %v", err)
	}
	if _, v := f.recorded(t, ctx, "system", "hq-huddle"); v != "healthy" {
		t.Fatalf("system after impact=none = %q, want healthy", v)
	}
	// The component itself is still alarmed: impact governs the system, never the
	// component's own condition.
	if _, v := f.recorded(t, ctx, "component", "bar-1"); v != "outage" {
		t.Errorf("component = %q, want outage regardless of the slot's impact", v)
	}

	// An unknown impact is a named refusal, not a constraint violation.
	if _, err := f.gw.SetSystemSlot(ctx, "", "standard", "health-huddle", storage.SystemSlotSpec{
		Name: "table-mic", Quorum: 1, Impact: "catastrophic",
	}); !errors.Is(err, storage.ErrSlotImpact) {
		t.Errorf("bad impact: err = %v, want ErrSlotImpact", err)
	}
}

// TestHealthMovesOnUnassign proves the trigger set covers the writes that REMOVE
// a link. Unassigning the last satisfying component impairs the slot, and the
// assignment row is already gone by then, so a recompute that walked the
// component's assignments would silently miss the system it just left.
func TestHealthMovesOnUnassign(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()

	if _, v := f.recorded(t, ctx, "system", "hq-huddle"); v != "healthy" {
		t.Fatalf("baseline system = %q, want healthy", v)
	}
	if err := f.gw.UnassignSlot(ctx, "", "hq-huddle", "table-mic", "bar-1", f.all, f.all, f.all, f.all); err != nil {
		t.Fatalf("unassign: %v", err)
	}
	if _, v := f.recorded(t, ctx, "system", "hq-huddle"); v != "incomplete" {
		t.Fatalf("system after unassigning the only component = %q, want incomplete (unstaffed, not broken)", v)
	}
	// Staffing it again recovers, which is the same trigger in the other direction.
	if err := f.gw.AssignSlot(ctx, "", "hq-huddle", "table-mic", "bar-1", f.all, f.all, f.all, f.all); err != nil {
		t.Fatalf("re-assign: %v", err)
	}
	if _, v := f.recorded(t, ctx, "system", "hq-huddle"); v != "healthy" {
		t.Fatalf("system after re-staffing = %q, want healthy", v)
	}

	// An alarm is the other removal shape: the component stays assigned, but a
	// critical one stops it occupying the slot because its own verdict went to
	// outage.
	alarm, err := f.gw.RaiseAlarm(ctx, "", "bar-1", storage.AlarmSpec{
		Severity: "high", Message: "mic dead",
	})
	if err != nil {
		t.Fatalf("raise alarm: %v", err)
	}
	if _, v := f.recorded(t, ctx, "system", "hq-huddle"); v != "degraded" {
		t.Fatalf("system after the assignee went down = %q, want degraded", v)
	}
	if err := f.gw.ClearAlarm(ctx, "", "bar-1", alarm.ID); err != nil {
		t.Fatalf("clear alarm: %v", err)
	}
	if _, v := f.recorded(t, ctx, "system", "hq-huddle"); v != "healthy" {
		t.Fatalf("system after the assignee recovered = %q, want healthy", v)
	}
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

// pureSlots projects a report's slot rows back onto the pure rollup's input,
// synthesizing one satisfying component for each the report counts as satisfying.
// It is how the consistency assertions below judge the served verdict with the
// same function the recompute uses, against the evidence the report itself shows.
func pureSlots(rows []storage.HealthSlot) []health.Slot {
	out := make([]health.Slot, 0, len(rows))
	for _, r := range rows {
		slot := health.Slot{Name: r.Name, Quorum: r.Quorum, Impact: r.Impact}
		for i := 0; i < r.Satisfying; i++ {
			slot.Assigned = append(slot.Assigned, health.Component{
				Name: fmt.Sprintf("%s-%d", r.Name, i), Value: health.Healthy,
			})
		}
		// The down ones are assigned too, out of quorum: without them a slot
		// short because its occupant failed would read as one never installed.
		for _, d := range r.Down {
			slot.Assigned = append(slot.Assigned, health.Component{Name: d, Value: health.Outage})
		}
		out = append(out, slot)
	}
	return out
}

// mustAgree is the invariant the report owes an operator: the headline verdict and
// the evidence printed beside it must be the same judgement. A report that says
// healthy next to an impaired outage slot is worse than no report, because it is
// believed.
func mustAgree(t *testing.T, rep *storage.HealthReport) {
	t.Helper()
	want := health.SystemValue(pureSlots(rep.Slots)).String()
	if rep.Verdict != want {
		t.Fatalf("verdict %q contradicts its own slots (which roll up to %q): %+v", rep.Verdict, want, rep.Slots)
	}
}

// TestHealthReportOfAFreshSystem is the regression. A system created against a
// standard that already declares slots inherits them the instant it exists, and
// nobody is assigned, so it is broken before anyone touches it. Reading it must
// say so, and must not say healthy beside the impaired slot it is printing.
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
		Name: "mic", Label: "Microphone", Quorum: 1,
		AcceptedTypes: []string{"video-bar"}, Impact: "outage",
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
	if len(rep.Slots) != 1 || !rep.Slots[0].Impaired || rep.Slots[0].Impact != "outage" {
		t.Fatalf("slots = %+v, want the one inherited mic slot, impaired at impact outage", rep.Slots)
	}
	if rep.Verdict != "incomplete" {
		t.Fatalf("verdict = %q, want incomplete: an unstaffed outage-impact slot is not healthy, and not broken either (#631)", rep.Verdict)
	}
	mustAgree(t, rep)

	// Creating it recorded the opening transition, so the history has a defined start
	// rather than beginning at whatever later write happened to notice.
	n, v := f.recorded(t, ctx, "system", "fresh")
	if n != 1 || v != "incomplete" {
		t.Fatalf("recorded = %d rows / %q, want exactly 1 / incomplete (the opening verdict)", n, v)
	}
	if got := verdictSeq(rep.Transitions); !sameSeq(got, []string{"incomplete"}) {
		t.Fatalf("transitions = %v, want the single opening transition", got)
	}
	// The opening verdict climbed to the room the system was created in, and the
	// location report agrees with the systems it lists.
	f.settle(t, ctx)
	loc, err := f.gw.LocationHealth(ctx, "hq-r1", storage.HealthRange{}, f.all, f.all)
	if err != nil {
		t.Fatalf("location health: %v", err)
	}
	if loc.Verdict != "incomplete" {
		t.Fatalf("location verdict = %q, want incomplete", loc.Verdict)
	}
	if _, v := f.recorded(t, ctx, "location", "hq"); v != "incomplete" {
		t.Errorf("campus = %q, want incomplete: the opening verdict rolls up like any other", v)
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

// TestHealthMovesOnStandardChange proves the standard swap is a trigger: it
// replaces the whole inherited slot set, so the verdict can flip with no alarm and
// no assignment involved.
func TestHealthMovesOnStandardChange(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()

	if err := f.gw.UpsertStandard(ctx, storage.Standard{Name: "health-podium", Label: "Health Podium"}); err != nil {
		t.Fatalf("create standard: %v", err)
	}
	if _, err := f.gw.SetSystemSlot(ctx, "", "standard", "health-podium", storage.SystemSlotSpec{
		Name: "mic", Quorum: 1, AcceptedTypes: []string{"video-bar"}, Impact: "outage",
	}); err != nil {
		t.Fatalf("declare slot: %v", err)
	}
	// A second standard that claims nothing at all: conforming to it is what makes
	// the system healthy again.
	if err := f.gw.UpsertStandard(ctx, storage.Standard{Name: "health-plain", Label: "Health Plain"}); err != nil {
		t.Fatalf("create plain standard: %v", err)
	}
	std, room := "health-podium", "hq-r1"
	if _, err := f.gw.CreateSystem(ctx, "", storage.SystemSpec{
		Name: "fresh", StandardID: &std, LocationName: &room,
	}, f.all, f.all, all); err != nil {
		t.Fatalf("create system: %v", err)
	}
	before, v := f.recorded(t, ctx, "system", "fresh")
	if v != "incomplete" {
		t.Fatalf("opening verdict = %q, want incomplete", v)
	}

	plain := "health-plain"
	if _, err := f.gw.UpdateSystem(ctx, "", "fresh", storage.SystemPatch{StandardID: &plain}, f.all, f.all); err != nil {
		t.Fatalf("change standard: %v", err)
	}
	n, v := f.recorded(t, ctx, "system", "fresh")
	if v != "healthy" {
		t.Fatalf("verdict after conforming to a standard that wants nothing = %q, want healthy", v)
	}
	if n-before != 1 {
		t.Fatalf("recorded %d rows for the standard change, want exactly 1", n-before)
	}
	f.settle(t, ctx)
	rep, err := f.gw.SystemHealth(ctx, "fresh", storage.HealthRange{}, f.all, f.all)
	if err != nil {
		t.Fatalf("system health: %v", err)
	}
	if len(rep.Slots) != 0 {
		t.Fatalf("slots = %+v, want none: the old standard's slots left with it", rep.Slots)
	}
	mustAgree(t, rep)

	// Clearing the standard entirely (the one-off conversion) is the same trigger,
	// and it changes no verdict here, so it must record nothing.
	clear := ""
	if _, err := f.gw.UpdateSystem(ctx, "", "fresh", storage.SystemPatch{StandardID: &clear}, f.all, f.all); err != nil {
		t.Fatalf("clear standard: %v", err)
	}
	if got, _ := f.recorded(t, ctx, "system", "fresh"); got != n {
		t.Errorf("recorded %d rows after a conversion that changed no verdict, want %d (transition-only)", got, n)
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
		if _, v := f.recorded(t, ctx, "location", name); v != "degraded" {
			t.Fatalf("%s = %q, want degraded before the move", name, v)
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
		if _, v := f.recorded(t, ctx, "location", name); v != "degraded" {
			t.Errorf("%s = %q after the system arrived, want degraded", name, v)
		}
	}
	// The campus is above both branches, so nothing about it changed and nothing may
	// be written for it.
	if n, v := f.recorded(t, ctx, "location", "hq"); n != campus || v != "degraded" {
		t.Errorf("campus = %d rows / %q, want %d / degraded: the move did not change it", n, v, campus)
	}
	// The reports agree with the systems they list, on both ends of the move.
	for _, tc := range []struct{ name, want string }{{"hq-r1", "healthy"}, {"hq-r2", "degraded"}} {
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
	// incomplete system), and south-campus > south-b1 > anchor-room (a healthy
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
	// Conforming to the fixture's standard with nobody staffing its slot is
	// what makes this system incomplete, with no alarm needed.
	std, moverRoom := "health-huddle", "mover-room"
	if _, err := f.gw.CreateSystem(ctx, "", storage.SystemSpec{
		Name: "mover-sys", StandardID: &std, LocationName: &moverRoom,
	}, f.all, f.all, all); err != nil {
		t.Fatalf("create mover system: %v", err)
	}

	for _, tc := range []struct{ name, want string }{
		{"mover-room", "incomplete"}, {"north-b1", "incomplete"}, {"north-campus", "incomplete"},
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
		if _, v := f.recorded(t, ctx, "location", name); v != "incomplete" {
			t.Errorf("%s = %q after the room arrived, want incomplete: the ancestors of the NEW parent must be recomputed too (series %v)",
				name, v, f.healthSeries(t, ctx, "location", name))
		}
	}
	// The moved room's own verdict folds its own subtree, which travelled with
	// it, so nothing about it changed and nothing may be written for it. Same
	// for the room that never moved.
	if n, v := f.recorded(t, ctx, "location", "mover-room"); n != moverRows || v != "incomplete" {
		t.Errorf("mover-room = %d rows / %q, want %d / incomplete: its own subtree did not change", n, v, moverRows)
	}
	if n, v := f.recorded(t, ctx, "location", "anchor-room"); n != anchorRows || v != "healthy" {
		t.Errorf("anchor-room = %d rows / %q, want %d / healthy: an unrelated room must not be rewritten", n, v, anchorRows)
	}

	// The record and the report agree on both ends: a location cannot read
	// healthy over a system it itself lists as incomplete.
	for _, tc := range []struct{ name, want string }{
		{"north-b1", "healthy"}, {"north-campus", "healthy"},
		{"south-b1", "incomplete"}, {"south-campus", "incomplete"},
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

// TestAlarmImpairsComponentImpairsSlot is the new chain end to end: alarm ->
// component verdict -> occupied slot -> impact. table-mic wants quorum 1 and
// bar-1 is its only occupant, so an alarm on bar-1 (naming no capability: the
// concept is retired) takes the component down, the slot loses its only
// occupant, and the system's verdict moves to the slot's declared impact.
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
	if rep.Verdict != "degraded" {
		t.Fatalf("system verdict = %q, want degraded (the slot's declared impact)", rep.Verdict)
	}
	if _, v := f.recorded(t, ctx, "system", "hq-huddle"); v != "degraded" {
		t.Errorf("recorded system = %q, want degraded", v)
	}
}

// TestDegradedOccupantStillSatisfies pins the boundary #626 and the epic both
// state verbatim: "an occupant satisfies its slot when its component verdict
// is not down". Down means outage; a merely degraded component (an info or
// warning alarm) still occupies the slot it fills, so the slot stays
// satisfied and the system's verdict does not move.
func TestDegradedOccupantStillSatisfies(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()

	if _, err := f.gw.RaiseAlarm(ctx, "", "bar-1", storage.AlarmSpec{
		Severity: "warning", Message: "mic array a little quiet",
	}); err != nil {
		t.Fatalf("raise alarm: %v", err)
	}
	if _, v := f.recorded(t, ctx, "component", "bar-1"); v != "degraded" {
		t.Errorf("component = %q, want degraded (a warning alarm)", v)
	}

	f.settle(t, ctx)
	rep, err := f.gw.SystemHealth(ctx, "hq-huddle", storage.HealthRange{}, f.all, f.all)
	if err != nil {
		t.Fatalf("system health: %v", err)
	}
	if len(rep.Slots) != 1 {
		t.Fatalf("slots = %+v, want the one table-mic", rep.Slots)
	}
	slot := rep.Slots[0]
	if slot.Satisfying != 1 {
		t.Errorf("satisfying = %d, want 1: a degraded occupant still occupies its slot", slot.Satisfying)
	}
	if slot.Impaired {
		t.Errorf("slot impaired = %v, want false: quorum 1 is still met by the degraded occupant", slot.Impaired)
	}
	if rep.Verdict != "healthy" {
		t.Fatalf("system verdict = %q, want healthy: the slot never lost its occupant", rep.Verdict)
	}
	// A component's own verdict is recorded regardless of whether it fills a
	// slot, but nothing about the system's own recorded arc should move: no
	// slot went from satisfied to impaired, so no new transition is due.
	if _, v := f.recorded(t, ctx, "system", "hq-huddle"); v != "healthy" {
		t.Errorf("recorded system = %q, want healthy: nothing may be written for a no-op", v)
	}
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
// verdict is not outage) is occupancy-aware. A warning alarm degrades the
// assignee but it still occupies its slot (Occupies is Verdict != Outage),
// so the two figures agree; a critical alarm takes the assignee out of its
// slot without touching the assignment row, so understaffed stays 0 while
// short moves to 1. Both are correct under their own definition, which is
// exactly what makes the divergence a feature and not a bug to reconcile.
func TestShortAndUnderstaffedDivergeOnCriticalAlarm(t *testing.T) {
	t.Parallel()
	t.Run("a warning alarm does not diverge them", func(t *testing.T) {
		f := newHealthFixture(t)
		ctx := context.Background()

		if _, err := f.gw.RaiseAlarm(ctx, "", "bar-1", storage.AlarmSpec{
			Severity: "warning", Message: "mic array a little quiet",
		}); err != nil {
			t.Fatalf("raise alarm: %v", err)
		}

		slots, err := f.gw.EffectiveSlots(ctx, "hq-huddle", f.all, all)
		if err != nil {
			t.Fatalf("effective slots: %v", err)
		}
		if len(slots) != 1 || slots[0].Understaffed() != 0 {
			t.Fatalf("understaffed = %+v, want 0: the assignment row is untouched by a warning", slots)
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
