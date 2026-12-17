package storage_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// healthSeries reads one owner's recorded health values oldest-first, the same
// order and tie-break the recompute reads them back in.
func (f *healthFixture) healthSeries(t *testing.T, ctx context.Context, ownerKind, ownerID string) []string {
	t.Helper()
	col := map[string]string{"component": "component_id", "system": "system_id", "location": "location_id"}[ownerKind]
	if col == "" {
		t.Fatalf("unknown owner kind %q", ownerKind)
	}
	rows, err := f.conn.Query(ctx, `select value #>> '{}' from property
		where `+col+` = (select id from `+ownerKind+` where name = $1)
		  and property_type_id = (select id from property_type where name = 'health') order by ts asc, id asc`, ownerID)
	if err != nil {
		t.Fatalf("read health series %s/%s: %v", ownerKind, ownerID, err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			t.Fatalf("scan health series %s/%s: %v", ownerKind, ownerID, err)
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate health series %s/%s: %v", ownerKind, ownerID, err)
	}
	return out
}

// assertTransitionOnly is the invariant of the whole recording design, checked
// over EVERY owner in the database rather than the one a test happens to be
// about: two consecutive rows with the same value are impossible, because a row
// is a change and a change that changes nothing is not one. It runs on the raw
// rows, so it holds no matter which trigger wrote them or how many recomputes
// one transaction ran.
func (f *healthFixture) assertTransitionOnly(t *testing.T, ctx context.Context) {
	t.Helper()
	// A row is a transition when its value, cause or root moved: the root an
	// alarm-held system names moves with its failing members (#3656).
	type row struct{ owner, kind, value, cause, root string }
	// The three fleet arcs store ids and the outpost arc still stores a name, so the
	// owner resolves back to a NAME here: the invariant groups by owner, and a
	// failure message naming the entity is worth more than one printing a uuid.
	rows, err := f.conn.Query(ctx, `
		select coalesce(c.name, s.name, l.name, n.name) as owner, sd.owner_kind, sd.value #>> '{}',
			coalesce(sd.cause, ''), coalesce(sd.root_alarm_id::text, '')
		from property sd
		left join component c on c.id = sd.component_id
		left join system    s on s.id = sd.system_id
		left join location  l on l.id = sd.location_id
		left join outpost      n on n.user_id = sd.outpost_id
		where sd.property_type_id = (select id from property_type where name = 'health')
		order by owner, sd.id asc`)
	if err != nil {
		t.Fatalf("read all health rows: %v", err)
	}
	var all []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.owner, &r.kind, &r.value, &r.cause, &r.root); err != nil {
			rows.Close()
			t.Fatalf("scan health row: %v", err)
		}
		all = append(all, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate health rows: %v", err)
	}

	for i := 1; i < len(all); i++ {
		if all[i] == all[i-1] {
			t.Errorf("%s/%s recorded %q with the same cause and root twice in a row: health is transition-only, "+
				"a second identical value is a sample, not a transition (series %v)",
				all[i].kind, all[i].owner, all[i].value, f.healthSeries(t, ctx, all[i].kind, all[i].owner))
		}
	}
}

// TestHealthRecordsOneRowPerChange replays a system being put together: it
// conforms to the meeting-room standard, with its slots filled one at a time.
// Every step reads healthy, the Warning that slots are short standing until the
// last one is filled, so the record holds exactly one row.
func TestHealthRecordsOneRowPerChange(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()

	std := "meeting-room"
	if _, err := f.gw.CreateSystem(ctx, "", storage.SystemSpec{
		Name: "hq-boardroom", StandardID: &std,
	}, f.all, f.all, all); err != nil {
		t.Fatalf("create system: %v", err)
	}
	if got := f.healthSeries(t, ctx, "system", "hq-boardroom"); !sameSeq(got, []string{"healthy"}) {
		t.Fatalf("after create = %v, want the one opening healthy", got)
	}

	bar := f.bar.Name
	panel := storagetest.MintProduct(t, ctx, f.gw, "display").Name
	touch := storagetest.MintProduct(t, ctx, f.gw, "touch-panel").Name
	sched := storagetest.MintProduct(t, ctx, f.gw, "scheduling-panel").Name
	for _, c := range []struct{ name, product string }{
		{"bar-a", bar}, {"panel-a", panel}, {"touch-a", touch}, {"sched-a", sched},
	} {
		product := c.product
		if _, err := f.gw.CreateComponent(ctx, "", storage.ComponentSpec{
			Name: c.name, ProductName: &product,
		}, f.all, f.all, all, all, all); err != nil {
			t.Fatalf("create component %s: %v", c.name, err)
		}
	}

	steps := []struct{ slot, component, open string }{
		{"video-bar", "bar-a", "system-incomplete"},
		{"main-display", "panel-a", "system-incomplete"},
		{"touch-control", "touch-a", "system-incomplete"},
		{"scheduling-panel", "sched-a", ""},
	}
	for _, s := range steps {
		if err := f.gw.AssignSlot(ctx, "", "hq-boardroom", s.slot, s.component, f.all, f.all, f.all, f.all); err != nil {
			t.Fatalf("assign %s to %s: %v", s.component, s.slot, err)
		}
		if got := f.openRules(t, ctx, "hq-boardroom"); got != s.open {
			t.Errorf("after assigning %s to %s the open rules are %q, want %q", s.component, s.slot, got, s.open)
		}
	}

	if got := f.healthSeries(t, ctx, "system", "hq-boardroom"); !sameSeq(got, []string{"healthy"}) {
		t.Errorf("series = %v, want [healthy]: staffing a slot moves no health, so it records nothing", got)
	}
	f.assertTransitionOnly(t, ctx)
}

// TestUnbuiltAlternateDoesNotImpair: the slots of the alternate a system did not
// take are not checked, so an all-in-one system with its video bar in is whole,
// however many slots the other way of building it leaves empty (#626).
func TestUnbuiltAlternateDoesNotImpair(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()

	std := "choice-huddle"
	alts := plantChoice(t, ctx, f.gw, std, storage.SlotChoiceSpec{
		Name: "conferencing", Label: "Conferencing",
		Alternates: []storage.AlternateSpec{
			{Name: "all-in-one", Label: "All-in-one"},
			{Name: "component-system", Label: "Component System"},
		},
	})

	// All-in-one: one slot, a video bar.
	if _, err := f.gw.SetSystemSlot(ctx, "", "standard", std, storage.SystemSlotSpec{
		Name: "conf-bar", Label: "Conferencing Bar", Quorum: new(1),
		AcceptedTypes: []string{"video-bar"}, AlternateID: strp(alts["all-in-one"]),
	}); err != nil {
		t.Fatalf("declare all-in-one slot: %v", err)
	}
	// Component-system: five slots, none of them ever staffed in this test,
	// the same shape the memo's worked example carries (codec, camera, dsp,
	// amp, mic).
	for _, name := range []string{"conf-codec", "conf-camera", "conf-dsp", "conf-amp", "conf-mic"} {
		if _, err := f.gw.SetSystemSlot(ctx, "", "standard", std, storage.SystemSlotSpec{
			Name: name, Label: name, Quorum: new(1),
			AlternateID: strp(alts["component-system"]),
		}); err != nil {
			t.Fatalf("declare component-system slot %s: %v", name, err)
		}
	}

	room := "hq-r1"
	if _, err := f.gw.CreateSystem(ctx, "", storage.SystemSpec{
		Name: "choice-room", StandardID: &std, LocationName: &room,
	}, f.all, f.all, all); err != nil {
		t.Fatalf("create system: %v", err)
	}
	// Before anything is staffed, both alternates are at zero: the first one
	// declared is in use, and its one slot is short.
	f.mustAgreeWithRecord(t, ctx, "choice-room", "healthy")
	if got := f.openRules(t, ctx, "choice-room"); got != "system-incomplete" {
		t.Fatalf("open rules with nothing staffed = %q, want system-incomplete", got)
	}

	bar := f.bar.Name
	if _, err := f.gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "choice-bar-1", ProductName: &bar}, f.all, f.all, all, all, all); err != nil {
		t.Fatalf("create component: %v", err)
	}
	if err := f.gw.AssignSlot(ctx, "", "choice-room", "conf-bar", "choice-bar-1", f.all, f.all, f.all, f.all); err != nil {
		t.Fatalf("assign: %v", err)
	}

	// The all-in-one alternate is now whole, and the five empty slots of the
	// other one open nothing.
	f.mustAgreeWithRecord(t, ctx, "choice-room", "healthy")
	if got := f.openRules(t, ctx, "choice-room"); got != "" {
		t.Fatalf("open rules with the video bar in = %q, want none", got)
	}
	f.assertTransitionOnly(t, ctx)
}

// TestAlternateTieBreaksByPosition pins that choice_alternate.position decides a
// tie, and not the order Go's map iteration inside activeAlternates happens to
// produce: health.Choice.Active takes the first of equals, so only the sort by
// position makes a live read steady. Both alternates here are empty (the state
// every system with a choice starts in). b-alt is declared first (position 1, the
// one that must win) and a-alt second, but their names sort the other way, so an
// order by name is caught too.
func TestAlternateTieBreaksByPosition(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()

	std := "tie-break-huddle"
	alts := plantChoice(t, ctx, f.gw, std, storage.SlotChoiceSpec{
		Name: "conferencing", Label: "Conferencing",
		Alternates: []storage.AlternateSpec{
			{Name: "b-alt", Label: "B Alt"}, // position 1: must win the tie
			{Name: "a-alt", Label: "A Alt"}, // position 2: sorts first alphabetically, must NOT win
		},
	})
	if _, err := f.gw.SetSystemSlot(ctx, "", "standard", std, storage.SystemSlotSpec{
		Name: "b-slot", Label: "B Slot", Quorum: new(1), AlternateID: strp(alts["b-alt"]),
	}); err != nil {
		t.Fatalf("declare b-slot: %v", err)
	}
	if _, err := f.gw.SetSystemSlot(ctx, "", "standard", std, storage.SystemSlotSpec{
		Name: "a-slot", Label: "A Slot", Quorum: new(1), AlternateID: strp(alts["a-alt"]),
	}); err != nil {
		t.Fatalf("declare a-slot: %v", err)
	}

	room := "hq-r1"
	if _, err := f.gw.CreateSystem(ctx, "", storage.SystemSpec{
		Name: "tie-room", StandardID: &std, LocationName: &room,
	}, f.all, f.all, all); err != nil {
		t.Fatalf("create system: %v", err)
	}

	// Neither slot is ever staffed: both alternates sit at fraction 0,
	// tied. Position 1 (b-alt) must win, not position 2 (a-alt), and it must
	// stay that way across repeated reads: a removed sort would make this
	// flip depending on Go's map iteration, which varies from call to call,
	// not just from process to process.
	//
	// Health does not show the winner, since an empty slot is a Warning either
	// way, so it is read from the slots' own active flags.
	for i := 0; i < 8; i++ {
		f.settle(t, ctx)
		rep, err := f.gw.SystemHealth(ctx, "tie-room", storage.HealthRange{}, f.all, f.all)
		if err != nil {
			t.Fatalf("system health read %d: %v", i, err)
		}
		active := map[string]bool{}
		for _, r := range rep.Slots {
			active[r.Name] = r.Active
		}
		if !active["b-slot"] || active["a-slot"] {
			t.Fatalf("read %d: active = %v, want b-slot active and a-slot not (position-1 b-alt must win the tie)",
				i, active)
		}
	}
	f.mustAgreeWithRecord(t, ctx, "tie-room", "healthy")
}

// TestHealthRecordsEveryRealChange is the mirror of the duplicate: a verdict that
// really moves must always land a row. The two failure modes share a mechanism, a
// recorded value that does not match what the slots say, so they are asserted
// against each other here: after every write the recorded health and the one the
// report serves with the open alarms must be the same string.
func TestHealthRecordsEveryRealChange(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()

	std := "meeting-room"
	if _, err := f.gw.CreateSystem(ctx, "", storage.SystemSpec{
		Name: "hq-boardroom", StandardID: &std,
	}, f.all, f.all, all); err != nil {
		t.Fatalf("create system: %v", err)
	}
	bar := f.bar.Name
	panel := storagetest.MintProduct(t, ctx, f.gw, "display").Name
	touch := storagetest.MintProduct(t, ctx, f.gw, "touch-panel").Name
	sched := storagetest.MintProduct(t, ctx, f.gw, "scheduling-panel").Name
	for _, c := range []struct{ name, product string }{
		{"bar-a", bar}, {"panel-a", panel}, {"touch-a", touch}, {"sched-a", sched},
	} {
		product := c.product
		if _, err := f.gw.CreateComponent(ctx, "", storage.ComponentSpec{
			Name: c.name, ProductName: &product,
		}, f.all, f.all, all, all, all); err != nil {
			t.Fatalf("create component %s: %v", c.name, err)
		}
	}
	for _, s := range []struct{ slot, component string }{
		{"video-bar", "bar-a"}, {"main-display", "panel-a"}, {"touch-control", "touch-a"}, {"scheduling-panel", "sched-a"},
	} {
		if err := f.gw.AssignSlot(ctx, "", "hq-boardroom", s.slot, s.component, f.all, f.all, f.all, f.all); err != nil {
			t.Fatalf("assign %s to %s: %v", s.component, s.slot, err)
		}
	}
	f.mustAgreeWithRecord(t, ctx, "hq-boardroom", "healthy")

	// A critical alarm takes the bar down, emptying the video-bar slot: a
	// real change, so a real row.
	alarm, err := f.gw.RaiseAlarm(ctx, "", "bar-a", storage.AlarmSpec{
		Severity: "high", Message: "bar not responding",
	})
	if err != nil {
		t.Fatalf("raise alarm: %v", err)
	}
	f.mustAgreeWithRecord(t, ctx, "hq-boardroom", "outage")

	// Clearing it puts the system back, and the whole series is still transitions only.
	if err := f.gw.ClearAlarm(ctx, "", "bar-a", alarm.ID); err != nil {
		t.Fatalf("clear alarm: %v", err)
	}
	f.mustAgreeWithRecord(t, ctx, "hq-boardroom", "healthy")

	if got := f.healthSeries(t, ctx, "system", "hq-boardroom"); !sameSeq(got,
		[]string{"healthy", "outage", "healthy"}) {
		t.Errorf("series = %v, want [healthy outage healthy]", got)
	}
	f.assertTransitionOnly(t, ctx)
}

// concurrentRooms is how many rooms the race proofs drive at once. Two writes
// only collide while they overlap in time, and pgxpool opens its connections
// lazily, so a single pair launched together mostly takes turns while the second
// goroutine is still dialing. A handful of rooms firing together fills the pool
// and makes the overlap the point of the test rather than a coin toss.
const concurrentRooms = 8

// staffPair builds one room of the fleet the race proofs need: a system
// conforming to a shared standard whose single slot sits at quorum 2, staffed by
// two room bars, so the system reads healthy and EITHER bar failing drops the
// slot below quorum. Two writes that move the same system are what the record has
// to survive.
func (f *healthFixture) staffPair(t *testing.T, ctx context.Context, standard, system string, components ...string) {
	t.Helper()
	room := "hq-r1"
	if _, err := f.gw.CreateSystem(ctx, "", storage.SystemSpec{
		Name: system, StandardID: &standard, LocationName: &room,
	}, f.all, f.all, all); err != nil {
		t.Fatalf("create system %s: %v", system, err)
	}
	bar := f.bar.Name
	for _, c := range components {
		product := bar
		if _, err := f.gw.CreateComponent(ctx, "", storage.ComponentSpec{
			Name: c, ProductName: &product,
		}, f.all, f.all, all, all, all); err != nil {
			t.Fatalf("create component %s: %v", c, err)
		}
		if err := f.gw.AssignSlot(ctx, "", system, "pair", c, f.all, f.all, f.all, f.all); err != nil {
			t.Fatalf("assign %s: %v", c, err)
		}
	}
	if _, v := f.recorded(t, ctx, "system", system); v != "healthy" {
		t.Fatalf("staffed system %s = %q, want healthy", system, v)
	}
}

// pairStandard declares the shared quorum-2 standard the race rooms conform to.
func (f *healthFixture) pairStandard(t *testing.T, ctx context.Context, id string) string {
	t.Helper()
	if err := f.gw.UpsertStandard(ctx, storage.Standard{Name: id, Label: "Pair"}); err != nil {
		t.Fatalf("create standard: %v", err)
	}
	if _, err := f.gw.SetSystemSlot(ctx, "", "standard", id, storage.SystemSlotSpec{
		Name: "pair", Label: "Pair", Quorum: new(2),
	}); err != nil {
		t.Fatalf("declare slot: %v", err)
	}
	return id
}

// runTogether releases every one of these writes at the same instant and fails on
// the first error. The barrier is the whole point: the defects below are only
// reachable while two transactions are open at once.
func runTogether(t *testing.T, writes ...func() error) {
	t.Helper()
	start := make(chan struct{})
	errs := make([]error, len(writes))
	var wg sync.WaitGroup
	for i, w := range writes {
		wg.Add(1)
		go func(i int, w func() error) {
			defer wg.Done()
			<-start
			errs[i] = w()
		}(i, w)
	}
	close(start)
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent write %d: %v", i, err)
		}
	}
}

// TestHealthConcurrentWritesRecordOneEdge is the live duplicate's mechanism. Two
// writes that each move the same system to the same verdict overlap in time, so
// each reads the system's last recorded value before the other has committed,
// each sees the OLD one, and each concludes it is recording a change. One
// transition, two rows, which is exactly the pair of consecutive rows of one value
// the live database holds.
//
// Nothing about the sequence is exotic: two alarms on two components in one room
// is a normal minute in a fleet, and a console that saves a panel fires its
// writes together. The locations above the rooms make the same point harder,
// since every one of these writes rolls up through the same three of them.
func TestHealthConcurrentWritesRecordOneEdge(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()
	std := f.pairStandard(t, ctx, "pair-standard")

	rooms := make([]string, 0, concurrentRooms)
	writes := make([]func() error, 0, 2*concurrentRooms)
	for i := 0; i < concurrentRooms; i++ {
		system := fmt.Sprintf("pair-sys-%d", i)
		a, b := system+"-a", system+"-b"
		f.staffPair(t, ctx, std, system, a, b)
		rooms = append(rooms, system)
		// Both alarms are critical and take their component down, so each on its
		// own already drops the slot below its quorum of 2: one transition per
		// room, whichever lands first, and nothing left for the second to
		// record.
		for _, c := range []string{a, b} {
			component := c
			writes = append(writes, func() error {
				_, err := f.gw.RaiseAlarm(ctx, "", component, storage.AlarmSpec{
					Severity: "high", Message: "bar not responding",
				})
				return err
			})
		}
	}

	before := map[string]int{}
	for _, s := range rooms {
		before[s], _ = f.recorded(t, ctx, "system", s)
	}
	runTogether(t, writes...)

	for _, s := range rooms {
		n, v := f.recorded(t, ctx, "system", s)
		if v != "outage" {
			t.Errorf("%s = %q, want outage", s, v)
		}
		if n-before[s] != 1 {
			t.Errorf("%s: two overlapping writes recorded %d rows for one transition, want exactly 1 (series %v)",
				s, n-before[s], f.healthSeries(t, ctx, "system", s))
		}
	}
	f.assertTransitionOnly(t, ctx)
}

// TestHealthConcurrentOppositeWritesLeaveNoStaleRecord is the second live
// symptom, and the proof it is the same defect. When one write moves the system
// and another moves it back at the same moment, the loser's verdict was computed
// from a snapshot taken before the winner committed, so the record can settle on
// a value the slots no longer support. Once it does, the next write that really
// changes the verdict finds the record already holding it and writes nothing: a
// real transition, silently missing, exactly as observed.
func TestHealthConcurrentOppositeWritesLeaveNoStaleRecord(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()
	std := f.pairStandard(t, ctx, "race-standard")

	rooms := make([]string, 0, concurrentRooms)
	writes := make([]func() error, 0, 2*concurrentRooms)
	for i := 0; i < concurrentRooms; i++ {
		system := fmt.Sprintf("race-sys-%d", i)
		a, b := system+"-a", system+"-b"
		f.staffPair(t, ctx, std, system, a, b)
		rooms = append(rooms, system)

		// A standing critical alarm on one bar takes the room down. Clearing it
		// is the write that says healthy, and a critical alarm on the other bar is
		// the write that says outage: run together, they disagree about what
		// the fleet is.
		standing, err := f.gw.RaiseAlarm(ctx, "", a, storage.AlarmSpec{
			Severity: "high", Message: "bar not responding",
		})
		if err != nil {
			t.Fatalf("raise standing alarm: %v", err)
		}
		if _, v := f.recorded(t, ctx, "system", system); v != "outage" {
			t.Fatalf("%s = %q, want outage", system, v)
		}
		alarmed, healed, id := b, a, standing.ID
		writes = append(writes,
			func() error { return f.gw.ClearAlarm(ctx, "", healed, id) },
			func() error {
				_, err := f.gw.RaiseAlarm(ctx, "", alarmed, storage.AlarmSpec{
					Severity: "high", Message: "speaker dead",
				})
				return err
			})
	}
	runTogether(t, writes...)

	// Whatever order they landed in, every room now has exactly one alarmed bar, so
	// its slot is below quorum and the system is down. The record has to say so:
	// a record that has drifted from the slots swallows the NEXT real transition.
	for _, s := range rooms {
		f.mustAgreeWithRecord(t, ctx, s, "outage")
	}
	f.assertTransitionOnly(t, ctx)
}

// TestHealthInvariantAcrossEveryTrigger is the standing guard rather than a
// proof about one defect. It drives every write in the trigger set, in an order
// nobody would plan, and asserts the one thing that must be true of the record
// afterwards no matter which triggers ran, how many entities a single write
// touched, or how many recomputes happened inside one transaction: no owner ever
// holds the same value in two consecutive rows.
//
// The trigger set is the part of this slice that grows. A future trigger that
// recomputes a fifth kind of thing, or an existing one taught to recompute two,
// belongs in the list below and inherits the assertion for free.
func TestHealthInvariantAcrossEveryTrigger(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()

	std := f.pairStandard(t, ctx, "sweep-standard")
	f.staffPair(t, ctx, std, "sweep-sys", "sweep-a", "sweep-b")
	room2 := "hq-r2"
	empty := ""
	f.mustLocation(t, ctx, "hq-r2", "room", ptrStr("hq-b1"))

	var alarm, spareAlarm *storage.Alarm
	for _, step := range []struct {
		what string
		do   func() error
	}{
		{"raise a critical alarm that takes an occupant down", func() error {
			a, err := f.gw.RaiseAlarm(ctx, "", "sweep-a", storage.AlarmSpec{
				Severity: "high", Message: "mic dead"})
			alarm = a
			return err
		}},
		{"raise a second critical alarm that decides nothing (worse-wins over the first)", func() error {
			_, err := f.gw.RaiseAlarm(ctx, "", "sweep-a", storage.AlarmSpec{
				Severity: "high", Message: "fan noise"})
			return err
		}},
		{"clear the first alarm, leaving the second one still holding it down", func() error {
			return f.gw.ClearAlarm(ctx, "", "sweep-a", alarm.ID)
		}},
		{"take the spare down too, critically", func() error {
			a, err := f.gw.RaiseAlarm(ctx, "", "sweep-b", storage.AlarmSpec{
				Severity: "high", Message: "spare dead"})
			spareAlarm = a
			return err
		}},
		{"restore it", func() error { return f.gw.ClearAlarm(ctx, "", "sweep-b", spareAlarm.ID) }},
		{"unstaff the slot", func() error {
			return f.gw.UnassignSlot(ctx, "", "sweep-sys", "pair", "sweep-b", f.all, f.all, f.all, f.all)
		}},
		{"staff it again", func() error {
			return f.gw.AssignSlot(ctx, "", "sweep-sys", "pair", "sweep-b", f.all, f.all, f.all, f.all)
		}},
		{"raise the quorum on the standard, moving every conforming system", func() error {
			_, err := f.gw.SetSystemSlot(ctx, "", "standard", std, storage.SystemSlotSpec{
				Name: "pair", Label: "Pair", Quorum: new(3)})
			return err
		}},
		{"lower it back", func() error {
			_, err := f.gw.SetSystemSlot(ctx, "", "standard", std, storage.SystemSlotSpec{
				Name: "pair", Label: "Pair", Quorum: new(2)})
			return err
		}},
		{"declare a second slot on the system itself", func() error {
			_, err := f.gw.SetSystemSlot(ctx, "", "system", "sweep-sys", storage.SystemSlotSpec{
				Name: "screen", Label: "Screen", Quorum: new(1),
				AcceptedTypes: []string{"display"}})
			return err
		}},
		{"withdraw it", func() error { return f.gw.DeleteSystemSlot(ctx, "", "system", "sweep-sys", "screen") }},
		{"relocate the system, which recomputes both ends", func() error {
			_, err := f.gw.MoveSystem(ctx, "", "sweep-sys", storage.SystemMove{LocationName: &room2}, f.all, f.all, all)
			return err
		}},
		{"convert it to a one-off, dropping the inherited slot", func() error {
			_, err := f.gw.UpdateSystem(ctx, "", "sweep-sys", storage.SystemPatch{StandardID: &empty}, f.all, f.all)
			return err
		}},
		{"classify it again", func() error {
			_, err := f.gw.UpdateSystem(ctx, "", "sweep-sys", storage.SystemPatch{StandardID: &std}, f.all, f.all)
			return err
		}},
		// Becoming a one-off released the inherited staffing (ADR-0506), and
		// classifying it again reactivates none of it, so the slot is staffed anew.
		{"staff the reclassified slot again", func() error {
			for _, c := range []string{"sweep-a", "sweep-b"} {
				if err := f.gw.AssignSlot(ctx, "", "sweep-sys", "pair", c, f.all, f.all, f.all, f.all); err != nil {
					return err
				}
			}
			return nil
		}},
		{"create a second conforming system in the same room", func() error {
			_, err := f.gw.CreateSystem(ctx, "", storage.SystemSpec{
				Name: "sweep-sys-2", StandardID: &std, LocationName: &room2}, f.all, f.all, all)
			return err
		}},
		{"open a second building for the room to move into", func() error {
			_, err := f.gw.CreateLocation(ctx, "", storage.LocationSpec{
				Name: "hq-b2", LocationType: "building", ParentName: ptrStr("hq")}, f.all, f.all)
			return err
		}},
		{"move the room holding both systems, which recomputes both ancestor chains", func() error {
			_, err := f.gw.MoveLocation(ctx, "", room2, storage.LocationMove{ParentName: ptrStr("hq-b2")}, f.all, f.all)
			return err
		}},
	} {
		if err := step.do(); err != nil {
			t.Fatalf("%s: %v", step.what, err)
		}
		f.assertTransitionOnly(t, ctx)
	}

	// The record still tracks the slots at the end of all that: the never-cleared
	// second alarm still holds sweep-a down, so the slot is one occupant short of
	// its quorum, and the system created at the end has nobody in it at all.
	f.mustAgreeWithRecord(t, ctx, "sweep-sys", "outage")
	f.mustAgreeWithRecord(t, ctx, "sweep-sys-2", "healthy")
	if got := f.openRules(t, ctx, "sweep-sys-2"); got != "system-incomplete" {
		t.Errorf("sweep-sys-2's open rules = %q, want system-incomplete", got)
	}
}

// A delete is a health event for everything upstream of the deleted row, and the
// record has to show it. Removing the system that was dragging a location down
// improves that location, which is a transition exactly as real as the failure that
// caused it: an operator reading the location's history has to see the recovery,
// not a verdict frozen at the moment its worst system was deleted.
func TestHealthRecordsDeleteRipple(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()

	// hq-r1 already holds hq-huddle from the fixture. Add a second system and break
	// it, so the room is down because of THIS system and nothing else.
	std := f.pairStandard(t, ctx, "ripple-standard")
	f.staffPair(t, ctx, std, "ripple-sys", "ripple-a", "ripple-b")
	if _, err := f.gw.RaiseAlarm(ctx, "", "ripple-a", storage.AlarmSpec{
		Severity: "high", Message: "mic dead"}); err != nil {
		t.Fatalf("raise: %v", err)
	}
	if _, v := f.recorded(t, ctx, "location", "hq-r1"); v != "outage" {
		t.Fatalf("room with a broken system = %q, want outage", v)
	}

	// Deleting the broken system is the room's recovery.
	if err := f.gw.DeleteSystem(ctx, "", "ripple-sys", f.all, f.all); err != nil {
		t.Fatalf("delete system: %v", err)
	}
	if _, v := f.recorded(t, ctx, "location", "hq-r1"); v != "healthy" {
		t.Errorf("room after its broken system was deleted = %q, want healthy: "+
			"the delete improved the location and that transition went unrecorded (series %v)",
			v, f.healthSeries(t, ctx, "location", "hq-r1"))
	}
	f.assertTransitionOnly(t, ctx)
}

// mustAgreeWithRecord holds the record and the report to the same answer. A read
// that serves outage over a record that still says healthy means a real
// transition went unwritten, which is the same defect as writing one twice: the
// recorded value stopped tracking the verdict.
func (f *healthFixture) mustAgreeWithRecord(t *testing.T, ctx context.Context, systemName, want string) {
	t.Helper()
	f.settle(t, ctx)
	rep, err := f.gw.SystemHealth(ctx, systemName, storage.HealthRange{}, f.all, f.all)
	if err != nil {
		t.Fatalf("system health %s: %v", systemName, err)
	}
	if rep.Verdict != want {
		t.Fatalf("reported verdict = %q, want %q (slots %+v)", rep.Verdict, want, rep.Slots)
	}
	_, recorded := f.recorded(t, ctx, "system", systemName)
	if recorded != rep.Verdict {
		t.Errorf("recorded verdict %q disagrees with the reported %q: a real transition went unrecorded (series %v)",
			recorded, rep.Verdict, strings.Join(f.healthSeries(t, ctx, "system", systemName), " -> "))
	}
}
