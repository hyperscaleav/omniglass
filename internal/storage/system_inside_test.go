package storage_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/querycount"
)

// What is inside a system (#4544): the systems it is the parent of and the
// systems that are its members, in a slot or not, and theirs, at any depth. A
// cause in there reads as the outer system's own, and one loop check covers both
// ways of being inside.

// system makes a system, under parent when one is named, and returns its id.
func (f *sysAlarmFixture) system(t *testing.T, name, parent string) string {
	t.Helper()
	spec := storage.SystemSpec{Name: name}
	if parent != "" {
		spec.ParentName = &parent
	}
	s, err := f.gw.CreateSystem(f.ctx, "", spec, f.all, f.all, f.all)
	if err != nil {
		t.Fatal(err)
	}
	return s.ID
}

// systemsSlot declares a slot for systems on a system.
func (f *sysAlarmFixture) systemsSlot(t *testing.T, system, slot string) {
	t.Helper()
	s, err := f.gw.GetSystem(f.ctx, system, f.all)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.SetSystemSlot(f.ctx, "", "system", s.ID, storage.SystemSlotSpec{Name: slot, Quorum: new(1), Holds: "systems"}); err != nil {
		t.Fatal(err)
	}
}

// hold puts inner in a slot of outer, which makes it a member of outer.
func (f *sysAlarmFixture) hold(t *testing.T, outer, slot, inner string) {
	t.Helper()
	if err := f.gw.AssignChildSystem(f.ctx, "", outer, slot, inner, f.all, f.all); err != nil {
		t.Fatal(err)
	}
}

// part makes a component and puts it in a new slot of a system.
func (f *sysAlarmFixture) part(t *testing.T, system, slot, component string) {
	t.Helper()
	s, err := f.gw.GetSystem(f.ctx, system, f.all)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.SetSystemSlot(f.ctx, "", "system", s.ID, storage.SystemSlotSpec{Name: slot, Quorum: new(1)}); err != nil {
		t.Fatal(err)
	}
	f.component(t, component)
	if err := f.gw.AssignSlot(f.ctx, "", system, slot, component, f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
}

// rounds gives the rules a few rounds: a fault climbs one system a round.
func (f *sysAlarmFixture) rounds(t *testing.T) {
	t.Helper()
	for range 4 {
		f.sweep(t)
	}
}

// An audio system that fills a slot on a system it is not a child of is part of
// it: its failed amplifier is the outer system's own trouble.
func TestAFaultInASystemThatFillsASlotReadsOwn(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.system(t, "audio", "")
	f.systemsSlot(t, "room-101", "sound")
	f.part(t, "audio", "amps", "amp-1")
	f.hold(t, "room-101", "sound", "audio")
	f.sweep(t)
	root := f.down(t, "amp-1")
	f.rounds(t)
	if got := f.healthOf(t, "room-101"); got != "outage own" {
		t.Fatalf("room-101 with the amplifier in its audio system down = %q, want outage own", got)
	}
	if rep := f.healthReport(t, f.all); rep.RootAlarmID != root.ID || rep.Transitions[len(rep.Transitions)-1].Cause != "own" {
		t.Errorf("room-101's root and last recorded change = %q %+v, want the amplifier's alarm, own", rep.RootAlarmID, rep.Transitions[len(rep.Transitions)-1])
	}
}

// Inside reaches any depth, through a parent and a membership in either order.
// The cause is in the deepest system and what it takes down is the outer
// system's own projector, so only the walk decides the word.
func TestInsideReachesThroughParentsAndMembershipsAtAnyDepth(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		build func(t *testing.T, f *sysAlarmFixture)
	}{
		{"two memberships", func(t *testing.T, f *sysAlarmFixture) {
			f.system(t, "mid", "")
			f.system(t, "deep", "")
			f.systemsSlot(t, "room-101", "sound")
			f.systemsSlot(t, "mid", "sound")
			f.hold(t, "room-101", "sound", "mid")
			f.hold(t, "mid", "sound", "deep")
		}},
		{"a parent and then a membership", func(t *testing.T, f *sysAlarmFixture) {
			f.system(t, "mid", "room-101")
			f.system(t, "deep", "")
			f.systemsSlot(t, "mid", "sound")
			f.hold(t, "mid", "sound", "deep")
		}},
		{"a membership and then a parent", func(t *testing.T, f *sysAlarmFixture) {
			f.system(t, "mid", "")
			f.system(t, "deep", "mid")
			f.systemsSlot(t, "room-101", "sound")
			f.hold(t, "room-101", "sound", "mid")
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := newSysAlarmFixture(t)
			c.build(t, f)
			f.part(t, "deep", "amps", "amp-1")
			f.powers(t, "amp-1", f.projectorN, 1)
			f.sweep(t)
			root := f.down(t, "amp-1")
			f.down(t, f.projectorN)
			f.rounds(t)
			if got := f.healthOf(t, "room-101"); got != "outage own" {
				t.Fatalf("room-101 = %q, want outage own", got)
			}
			if rep := f.healthReport(t, f.all); rep.RootAlarmID != root.ID {
				t.Errorf("room-101's root alarm = %q, want the amplifier's", rep.RootAlarmID)
			}
		})
	}
}

// A cause outside the system is still outside it, however much is inside.
func TestACauseOutsideEverythingInsideASystemStillReadsImpacted(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.system(t, "audio", "")
	f.system(t, "elsewhere", "")
	f.systemsSlot(t, "room-101", "sound")
	f.part(t, "audio", "amps", "amp-1")
	f.hold(t, "room-101", "sound", "audio")
	f.part(t, "elsewhere", "power", "pdu-1")
	f.powers(t, "pdu-1", "amp-1", 1)
	f.sweep(t)
	f.down(t, "pdu-1")
	f.down(t, "amp-1")
	f.rounds(t)
	if got := f.healthOf(t, "room-101"); got != "outage impacted" {
		t.Fatalf("room-101 with a power unit outside it down = %q, want outage impacted", got)
	}
}

// A system that is inside another and fills no slot there counts for nothing in
// the outer one's health, and is not in its unslotted list, which holds
// components only. Such a membership is not made by any write yet, so the row is
// stored by hand.
func TestASystemInNoSlotChangesNoHealthOfTheOneItIsIn(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	member := f.system(t, "signage", "")
	child := f.system(t, "lectern", "room-101")
	f.part(t, "signage", "screens", "screen-1")
	f.part(t, "lectern", "mics", "mic-1")
	f.rows(t, `insert into membership_relationship (downstream_system_id, upstream_system_id, by)
		values ($1::uuid, $2::uuid, 'hand') returning id::text`, f.sysID, member)
	f.rule(t, "loose", `any(unslotted, #.name in ["signage", "lectern", "fan-1"])`, "")
	f.sweep(t)
	f.down(t, "screen-1")
	f.down(t, "mic-1")
	f.downSystem(t, member)
	f.downSystem(t, child)
	f.rounds(t)
	if got := f.healthOf(t, "room-101"); got != "healthy " {
		t.Fatalf("room-101 with systems in no slot down = %q, want healthy", got)
	}
	if got := f.open(t); len(got) != 0 {
		t.Fatalf("room-101's rules raised %+v on systems in no slot, want nothing", got)
	}
	// A component in no slot is in the list, so the rule does read it.
	f.component(t, "fan-1")
	if err := f.gw.AddMember(f.ctx, "", "room-101", "fan-1", f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	f.rounds(t)
	if got := f.open(t); len(got) != 1 || got[0].Message != "loose" {
		t.Fatalf("with a component in no slot, room-101's rules raised %+v, want the one that names it", got)
	}
}

// One loop check follows parents and memberships together, so a write of either
// kind that would close a loop through the other is refused. The refusal names
// the system that already holds the other.
func TestAWriteThatWouldCloseALoopThroughTheOtherKindIsRefused(t *testing.T) {
	t.Parallel()
	move := func(f *sysAlarmFixture, system, under string) error {
		_, err := f.gw.MoveSystem(f.ctx, "", system, storage.SystemMove{ParentName: &under}, f.all, f.all, f.all)
		return err
	}
	refused := func(t *testing.T, err error, inner, outer string) {
		t.Helper()
		var loop *storage.SystemLoopError
		want := inner + " cannot go inside " + outer + ": " + inner + " already holds " + outer
		if !errors.As(err, &loop) || err.Error() != want {
			t.Fatalf("got %v, want refused: %s", err, want)
		}
	}
	t.Run("a parent after a membership", func(t *testing.T) {
		t.Parallel()
		f := newSysAlarmFixture(t)
		f.system(t, "audio", "")
		f.systemsSlot(t, "room-101", "sound")
		f.hold(t, "room-101", "sound", "audio")
		err := move(f, "room-101", "audio")
		refused(t, err, "room-101", "audio")
		if !errors.Is(err, storage.ErrSystemCycle) {
			t.Errorf("a refused move = %v, want ErrSystemCycle", err)
		}
	})
	t.Run("a membership after a parent", func(t *testing.T) {
		t.Parallel()
		f := newSysAlarmFixture(t)
		f.system(t, "audio", "room-101")
		f.systemsSlot(t, "audio", "sound")
		refused(t, f.gw.AssignChildSystem(f.ctx, "", "audio", "sound", "room-101", f.all, f.all), "room-101", "audio")
	})
	// room-101 is the parent of b, and c is a member of b: neither write may put
	// room-101 inside c, the one made last included.
	t.Run("through both, and under a system made after", func(t *testing.T) {
		t.Parallel()
		f := newSysAlarmFixture(t)
		f.system(t, "b", "room-101")
		f.system(t, "c", "")
		f.systemsSlot(t, "b", "sound")
		f.hold(t, "b", "sound", "c")
		refused(t, move(f, "room-101", "c"), "room-101", "c")
		f.system(t, "d", "c")
		f.systemsSlot(t, "d", "sound")
		refused(t, f.gw.AssignChildSystem(f.ctx, "", "d", "sound", "room-101", f.all, f.all), "room-101", "d")
	})
}

// A move and a fill that would close a loop together take one lock, so the
// second sees the first and is refused.
func TestTwoWritesThatWouldCloseALoopTogetherCannotBothLand(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.system(t, "audio", "")
	f.systemsSlot(t, "room-101", "sound")
	gw := patientGateway(t, f.ctx, f.dsn)
	ctx, cancel := context.WithTimeout(f.ctx, 60*time.Second)
	defer cancel()
	blocker, watch := connectDSN(t, f.dsn), connectDSN(t, f.dsn)
	tx, err := blocker.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := tx.Exec(ctx, `select pg_advisory_xact_lock(hashtextextended('relationship:membership', 0))`); err != nil {
		t.Fatal(err)
	}
	fill, move := make(chan error, 1), make(chan error, 1)
	go func() { fill <- gw.AssignChildSystem(ctx, "", "room-101", "sound", "audio", f.all, f.all) }()
	waitersReach(t, ctx, watch, 1)
	go func() {
		_, err := gw.MoveSystem(ctx, "", "room-101", storage.SystemMove{ParentName: strptr("audio")}, f.all, f.all, f.all)
		move <- err
	}()
	waitersReach(t, ctx, watch, 2)
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	var refused []error
	for _, done := range []chan error{fill, move} {
		select {
		case err := <-done:
			if err != nil {
				refused = append(refused, err)
			}
		case <-ctx.Done():
			t.Fatal("a write never finished: the two wait on each other")
		}
	}
	var loop *storage.SystemLoopError
	if len(refused) != 1 || !errors.As(refused[0], &loop) {
		t.Fatalf("refused %v, want exactly one, for the loop", refused)
	}
}

// An install that already holds a loop across a parent and a membership keeps
// working: it evaluates and reads, nothing runs forever, the rows stay, and only
// a new write is refused.
func TestAStoredLoopStillEvaluatesAndReads(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.system(t, "audio", "")
	f.system(t, "other", "")
	f.systemsSlot(t, "room-101", "sound")
	f.systemsSlot(t, "audio", "sound")
	f.hold(t, "room-101", "sound", "audio")
	f.part(t, "audio", "amps", "amp-1")
	// audio is in a slot on room-101 and, by hand, its parent too.
	f.rows(t, `update system set parent_id = (select id from system where name = 'audio') where id = $1::uuid returning id::text`, f.sysID)
	f.powers(t, "amp-1", f.projectorN, 1)
	ctx, cancel := context.WithTimeout(f.ctx, 60*time.Second)
	defer cancel()
	f.ctx = ctx
	f.sweep(t)
	f.down(t, "amp-1")
	f.down(t, f.projectorN)
	f.rounds(t)
	for _, s := range []string{"room-101", "audio"} {
		if got := f.healthOf(t, s); got != "outage own" {
			t.Errorf("%s in a stored loop = %q, want outage own", s, got)
		}
	}
	// Saying again where a system already is adds nothing and is not refused.
	if _, err := f.gw.MoveSystem(ctx, "", "room-101", storage.SystemMove{ParentName: strptr("audio")}, f.all, f.all, f.all); err != nil {
		t.Errorf("restating a stored parent = %v, want accepted", err)
	}
	f.hold(t, "room-101", "sound", "audio")
	var loop *storage.SystemLoopError
	if _, err := f.gw.MoveSystem(ctx, "", "audio", storage.SystemMove{ParentName: strptr("room-101")}, f.all, f.all, f.all); !errors.As(err, &loop) {
		t.Errorf("a new parent inside a stored loop = %v, want refused", err)
	}
	if err := f.gw.AssignChildSystem(ctx, "", "audio", "sound", "room-101", f.all, f.all); !errors.As(err, &loop) {
		t.Errorf("a new membership inside a stored loop = %v, want refused", err)
	}
	// A system outside the loop is still placed in it and filled from it.
	if _, err := f.gw.MoveSystem(ctx, "", "other", storage.SystemMove{ParentName: strptr("room-101")}, f.all, f.all, f.all); err != nil {
		t.Errorf("a system outside the loop moved into it = %v, want accepted", err)
	}
}

// A move under a parent and a system filled into a slot take the loop lock where
// Locking says, with every other lock they take.
func TestTheWritesThatPutASystemInsideAnotherTakeTheirLocksInOrder(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.system(t, "audio", "")
	f.system(t, "booth", "")
	f.systemsSlot(t, "room-101", "sound")
	// The moved system has a down component, so the move has due marks and
	// rule rows to take locks for.
	f.part(t, "booth", "amps", "amp-1")
	f.sweep(t)
	f.down(t, "amp-1")
	f.rounds(t)
	counter := querycount.New()
	gw, err := storage.NewPG(f.ctx, f.dsn, storage.WithQueryTracer(counter))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	for _, w := range []lockWriter{
		{"system put in a slot", []int{2, 6, 13}, func() error {
			return gw.AssignChildSystem(f.ctx, "", "room-101", "sound", "audio", f.all, f.all)
		}},
		{"system given a parent", []int{3, 6, 8, 9, 11}, func() error {
			_, err := gw.MoveSystem(f.ctx, "", "booth", storage.SystemMove{ParentName: strptr("room-101")}, f.all, f.all, f.all)
			return err
		}},
	} {
		counter.Reset()
		w.holdToOrder(t, counter, gw)
	}
}
