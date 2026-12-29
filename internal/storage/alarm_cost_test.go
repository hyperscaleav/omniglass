package storage_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/querycount"
)

// The round-trip cost of the alarm WRITE path (#674), the one hot path with a
// two-digit statement count and, until this file, no instrument on it.
//
// Why counting and not timing. A benchmark of this chain was written during
// #651, measured at roughly 21.7 to 23.4 ms over its round trips, and
// deliberately dropped: against the measured 262 us round-trip floor it is about
// three-quarters transport, so doubling every query plan inside it would move the
// number by ~25%, barely above its own 14-18% spread. A benchmark whose signal is
// buried under transport is a number nobody can act on. Counting is deterministic
// and does not care that transport dominates. ADR-0094 is the entry; bench_test.go
// carries the tombstone where the benchmark would have been.
//
// # What the count actually grows along, measured rather than guessed
//
// #674 named two candidates, the number of alarms and the number of slots the
// component fills, and asked which. Measured over seven fixtures, two of them
// held back as out-of-sample predictions:
//
//	systems staffed (S) | distinct ancestor locations (L) | prior alarms | raise | clear
//	         1          |               3                 |       0      |   29  |   29
//	         1          |               3                 |      20      |   29  |   29
//	         3          |               3                 |       0      |   39  |   39
//	         6          |               3                 |       0      |   54  |   54
//	         3          |               5                 |       0      |   47  |   47
//	         6          |               5                 |       0      |   62  |   62   (predicted)
//	         2          |               4                 |       5      |   38  |   38   (predicted)
//
// One closed form fits all seven, and predicted the last two before they were
// run:
//
//	raise = clear = 12 + 5*S + 4*L
//
// Amended (#618): every raise and clear now runs its notification queue under
// a savepoint (the savepoint, the read of the enabled action rules on its
// transition, the release), three statements whatever the fleet's shape (a
// rule that fires costs its notification's writes on top), so the constant
// is 15 and the table's counts are three higher each. The savepoint is what
// keeps a notification from ever failing the transition.
//
// So the first candidate is FALSE and the second is TRUE. The count is flat in
// the number of alarms, because activeAlarmSeverities folds a component's open
// alarms with one array_agg; it grows at five statements per SLOT the component
// fills (each staffed system takes its advisory lock, resolves its slots, and
// records a verdict, which re-takes the lock) and at four per distinct ancestor
// LOCATION above those systems (lock, verdict, record, which locks again).
//
// The 58 in the issue is this fixture's minimum, S=1 and L=3, counted as the
// raise and the clear together: 29 + 29.
//
// That growth is PINNED here rather than papered over with a comfortable ceiling,
// exactly as #671's defect was pinned before it was fixed, and reducing it is
// explicitly out of scope: a reduction with no measurement in front of it cannot
// be shown to have worked. This file is that measurement.
//
// Amended (#3366): the ancestor locations are now one batch. Their health
// locks are taken in one statement, the recorded health of every child of
// every location is read in one, the rollup between levels is folded in Go,
// and the new verdicts are recorded in one. So the L term is gone: a raise or
// a clear costs 23 statements however many rooms, buildings and campuses sit
// above the systems it moves, and the pin below holds that constant.
//
// Amended (#4196): 24. A person's raise and clear each write their event
// (alarm-raised, alarm-cleared), one insert.

// alarmProbe is a fleet whose two growth dimensions are set independently:
// `staffs` systems, spread across `roomsN` rooms under one building under one
// campus, with ONE component staffed into the single slot each system inherits
// from the shared standard. So the slots the component fills is exactly staffs,
// and the distinct ancestor locations above those systems is roomsN + 2.
func alarmProbe(t *testing.T, staffs, roomsN int) (storage.Gateway, *querycount.Counter) {
	t.Helper()
	gw, counter := storagetest.NewCountingDB(t)
	ctx := context.Background()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	sc := scope.Set{All: true}
	if _, err := gw.CreateLocation(ctx, "", storage.LocationSpec{Name: "hq", LocationType: "campus"}, sc, sc); err != nil {
		t.Fatalf("create campus: %v", err)
	}
	if _, err := gw.CreateLocation(ctx, "", storage.LocationSpec{Name: "hq-b1", LocationType: "building", ParentName: strptr("hq")}, sc, sc); err != nil {
		t.Fatalf("create building: %v", err)
	}
	roomNames := make([]string, 0, roomsN)
	for i := range roomsN {
		n := fmt.Sprintf("hq-r%d", i)
		if _, err := gw.CreateLocation(ctx, "", storage.LocationSpec{Name: n, LocationType: "room", ParentName: strptr("hq-b1")}, sc, sc); err != nil {
			t.Fatalf("create %s: %v", n, err)
		}
		roomNames = append(roomNames, n)
	}
	if err := gw.UpsertStandard(ctx, storage.Standard{Name: "probe-std", Label: "Probe"}); err != nil {
		t.Fatalf("upsert standard: %v", err)
	}
	if _, err := gw.SetSystemSlot(ctx, "", "standard", "probe-std", storage.SystemSlotSpec{
		Name: "table-mic", Label: "Table microphone", Quorum: new(1),
		AcceptedTypes: []string{"video-bar"},
	}); err != nil {
		t.Fatalf("declare slot: %v", err)
	}
	bar := storagetest.MintProduct(t, ctx, gw, "video-bar").Name
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "bar-1", ProductName: &bar}, sc, sc, sc, sc, sc); err != nil {
		t.Fatalf("create component: %v", err)
	}
	// A gateway's first raise reads the correlation rules, which it then keeps
	// (#4174): no raise measured is the first.
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "first-1"}, sc, sc, sc, sc, sc); err != nil {
		t.Fatalf("create component: %v", err)
	}
	if _, err := gw.RaiseAlarm(ctx, "", "first-1", storage.AlarmSpec{Severity: "high", DedupKey: "first"}); err != nil {
		t.Fatalf("first raise: %v", err)
	}
	std := "probe-std"
	for i := range staffs {
		name := fmt.Sprintf("sys-%d", i)
		if _, err := gw.CreateSystem(ctx, "",
			storage.SystemSpec{Name: name, StandardID: &std, LocationName: strptr(roomNames[i%len(roomNames)])}, sc, sc, sc); err != nil {
			t.Fatalf("create system %d: %v", i, err)
		}
		if err := gw.AssignSlot(ctx, "", name, "table-mic", "bar-1", sc, sc, sc, sc); err != nil {
			t.Fatalf("assign slot %d: %v", i, err)
		}
	}
	counter.Reset()
	return gw, counter
}

// measureRaiseClear opens `prior` alarms on the component, then counts the raise
// and the clear of one more. The fixture writes are excluded: the counter is
// reset immediately before each of the two measured calls, so a growing pile of
// prior alarms cannot inflate the number it is supposed to leave alone.
func measureRaiseClear(t *testing.T, gw storage.Gateway, c *querycount.Counter, prior int) (raise, clear int, open int) {
	t.Helper()
	ctx := context.Background()
	for i := range prior {
		if _, err := gw.RaiseAlarm(ctx, "", "bar-1", storage.AlarmSpec{
			Severity: "warning", Message: "prior", DedupKey: fmt.Sprintf("prior-%d", i),
		}); err != nil {
			t.Fatalf("raise prior alarm %d: %v", i, err)
		}
	}
	c.Reset()
	a, err := gw.RaiseAlarm(ctx, "", "bar-1", storage.AlarmSpec{
		Severity: "high", Message: "measured", DedupKey: "measured",
	})
	if err != nil {
		t.Fatalf("raise: %v", err)
	}
	raise = c.N()
	raiseStmts := c.Summary()

	// Read the open set BEFORE clearing, and outside the measured window, so the
	// flatness case can prove the dimension it claims flatness in actually varied.
	alarms, err := gw.ListAlarms(ctx, "bar-1", storage.AlarmFilter{})
	if err != nil {
		t.Fatalf("list alarms: %v", err)
	}
	open = len(alarms)

	c.Reset()
	if err := gw.ClearAlarm(ctx, "", "bar-1", a.ID); err != nil {
		t.Fatalf("clear: %v", err)
	}
	clear = c.N()
	if raise <= 1 || clear <= 1 {
		t.Fatalf("raise cost %d statements and clear %d: a write path that begins and commits a transaction cannot cost this little, so the counter is not on the seam these calls use\n  %q",
			raise, clear, raiseStmts)
	}
	return raise, clear, open
}

// TestAlarmRecomputeCostIsFlatInAlarmCount holds the property that DOES hold: a
// component's open alarms are folded by one array_agg, so piling more of them on
// costs the recompute nothing.
//
// This is the half of #674 that could most easily have been flat by accident, and
// the guard against that is explicit: the two measurements are required to have
// been taken over genuinely different open-alarm sets before either count is
// compared, because a fixture that quietly deduplicated its alarms would report a
// beautifully flat number while varying nothing at all.
func TestAlarmRecomputeCostIsFlatInAlarmCount(t *testing.T) {
	t.Parallel()
	// 29 in #674, plus #618's savepointed read of the action rules, plus the
	// platform flag read first (#1987): a fleet transition skips the shipped
	// platform rule on it, rather than reading the facts its when is judged on.
	// A raise pays one statement to choose its root (#3632): one read of the
	// round's inputs (its upstream edges, whether it explains others, the open
	// alarms it may adopt), which balances the component lookup its recompute
	// no longer makes (#3102). The root and adoption writes run only when there
	// is something to write. Before #3632 correlation read three times, a net
	// two (#3100). A clear pays none. Each system recomputed reads its own open
	// alarms (#3204), one statement per staffed system.
	// Health from the system's alarms alone reads neither its slots nor its
	// members' alarms, two fewer (#3697).
	// The ancestor locations are one batch of statements (#3366), so the
	// ceiling is the cost at every shape, not the cost at the smallest one.
	// A person's raise and clear each write their event, one insert (#4196).
	const ceiling = 24
	// The round's read sits inside a savepoint, its start and its end (#4174).
	const correlation = 2

	quiet, qc := alarmProbe(t, 1, 1)
	lonelyRaise, lonelyClear, lonelyOpen := measureRaiseClear(t, quiet, qc, 0)

	noisy, nc := alarmProbe(t, 1, 1)
	loudRaise, loudClear, loudOpen := measureRaiseClear(t, noisy, nc, 20)

	if loudOpen <= lonelyOpen {
		t.Fatalf("the noisy component held %d open alarms and the quiet one %d: the dimension this claims flatness in never varied, so nothing was measured",
			loudOpen, lonelyOpen)
	}
	if lonelyRaise != loudRaise || lonelyClear != loudClear {
		t.Errorf("the recompute cost %d/%d statements (raise/clear) over %d open alarms and %d/%d over %d: the alarm write path does per-alarm work",
			lonelyRaise, lonelyClear, lonelyOpen, loudRaise, loudClear, loudOpen)
	}
	if loudRaise > ceiling+correlation || loudClear > ceiling {
		t.Errorf("the recompute cost %d/%d statements (raise/clear) at this fleet's smallest shape, want at most %d/%d",
			loudRaise, loudClear, ceiling+correlation, ceiling)
	}
}

// TestAlarmRecomputeCostIsFlatInTheOwnersItTouches holds what
// TestAlarmRecomputeCostGrowsWithTheOwnersItTouches used to pin as a defect
// (#674): the alarm write path cost 19 + 4*L statements per raise and the
// same per clear for the system's own actor (a person's pays one more, its
// audit row, #3357), where L is the number of distinct locations above the
// systems the component's slots are in. Every ancestor location paid a lock,
// a health read and a record.
//
// It is now a constant. The staffed systems were already one batch (#3447:
// their locks, their own open alarms, #3204, and their recorded health are a
// statement each whatever their number). The locations are one batch too
// (#3366): their locks in one statement, their children's recorded health in
// one, and their records in one, with the rollup between levels folded in Go,
// so a deep chain costs no more than a shallow one. The four statements the
// batch costs are the same at one room and at three, over one slot and over six.
//
// The number is held as one value, the way the equation it replaced was, so a
// change is reported as a term that moved. If a term grows back (a per-owner
// read, a lock taken one at a time), this fails and names the shape that did it.
func TestAlarmRecomputeCostIsFlatInTheOwnersItTouches(t *testing.T) {
	t.Parallel()
	// A room's ancestors are the building and the campus above it, so L is the
	// room count plus two.
	for _, tc := range []struct{ staffs, rooms int }{
		{1, 1}, {3, 1}, {6, 1}, {3, 3},
	} {
		t.Run(fmt.Sprintf("%d-slots-%d-rooms", tc.staffs, tc.rooms), func(t *testing.T) {
			gw, counter := alarmProbe(t, tc.staffs, tc.rooms)
			raise, clear, _ := measureRaiseClear(t, gw, counter, 0)
			// The constant carries #1987's platform flag, read once per
			// transition so a fleet component skips the shipped rule's facts.
			// A raise's root choosing nets zero (#3632): its one read balances
			// the component lookup its recompute no longer makes (#3102).
			// The ancestor locations add four statements in all, whatever their
			// number (#3366): their locks, their children's recorded health,
			// the records' own lock (taken again, free since it is held) and
			// the records. A person's raise and clear each write their event
			// (#4196).
			const want = 19 + 4 + 1
			// A raise's root choosing is read inside a savepoint, so a rule that
			// cannot be asked never loses the alarm (#4174): its start and its
			// end. The rules themselves are read once and kept (alarmProbe).
			const guarded = 2
			if raise != want+guarded || clear != want {
				t.Errorf("the alarm recompute cost %d statements to raise and %d to clear with %d slots filled over %d ancestor locations, want %d to raise and %d to clear whatever the slots and locations (19, #674, #3447's batched systems, #3204's system alarm read, #618's savepointed action rule read and #1987's platform flag, the four #3366's batched locations cost, and #4196's event; a raise's root choosing nets zero, #3632, but for #4174's savepoint).\n"+
					"If a term grew with the owners, the write path got worse in a dimension nothing else measures: a lock, a read or a record is being made one owner at a time again.",
					raise, clear, tc.staffs, tc.rooms+2, want+guarded, want)
			}
		})
	}
}
