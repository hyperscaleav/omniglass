package storage_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/accesspath"
	"github.com/hyperscaleav/omniglass/internal/window"
)

// The property time-in-state rollup (#3169): the seconds each property series
// held each value in each closed UTC hour, written by a compaction that
// mirrors the metric trend's (ADR-1276), kept for retention.trend_days.

// stateClock is where the rollup tests pin the database's clock: ten minutes
// past an hour, so the hour the compaction closes through is exact.
var stateClock = time.Date(2026, 6, 10, 12, 10, 0, 0, time.UTC)

// stateBase is the hour the tests' transitions sit around, three days back.
var stateBase = time.Date(2026, 6, 7, 12, 0, 0, 0, time.UTC)

// stateTarget is the hour the compaction closes through on stateClock: the
// hour that ended a horizon (a day) ago.
var stateTarget = time.Date(2026, 6, 9, 12, 0, 0, 0, time.UTC)

// stateLaneDays is the property window the tests compact with: it seeds the
// first pass five days back, so the tests fold a few hundred hours.
const stateLaneDays = 5

// state lands one transition of prune-power on prune-c1 at ts.
func (f *pruneFixture) state(ts time.Time, provenance, value string) {
	f.t.Helper()
	mustExec(f.t, f.conn, `insert into property (ts, owner_kind, component_id, property_type_id, instance, provenance, value, source_rule)
		values ($1, 'component', (select id from component where name = 'prune-c1'), (select id from property_type where name = 'prune-power'), '',
			$2, to_jsonb($3::text), case when $2 = 'calculated' then 'rule' end)`, ts, provenance, value)
}

func (f *pruneFixture) componentID(name string) string {
	f.t.Helper()
	return scalar(f.t, f.conn, `select id::text from component where name = '`+name+`'`)
}

func (f *pruneFixture) typeID(name string) string {
	f.t.Helper()
	return scalar(f.t, f.conn, `select id::text from property_type where name = '`+name+`'`)
}

func (f *pruneFixture) compactStates() storage.TrendCompaction {
	f.t.Helper()
	c, err := f.gw.CompactPropertyStateTrends(f.ctx, 10000, stateLaneDays)
	if err != nil {
		f.t.Fatalf("compact the property states: %v", err)
	}
	return c
}

// stateHour reads prune-c1's prune-power rollup for the hour from h as
// "value=seconds" pairs in value order, the value held at the hour's end
// starred, or "" for none.
func (f *pruneFixture) stateHour(h time.Time) string {
	f.t.Helper()
	return scalar(f.t, f.conn, `select coalesce(string_agg(value || '=' || trim_scale(seconds)::text || case when held_at_end then '*' else '' end, ' ' order by value), '')
		from property_state_trend
		where component_id = (select id from component where name = 'prune-c1') and hour = '`+h.Format(time.RFC3339)+`'`)
}

// heldOver reads prune-c1's prune-power over span through the gateway read,
// failing the test on an error.
func (f *pruneFixture) heldOver(from, to time.Time) storage.PropertyStateHeld {
	f.t.Helper()
	held, err := f.gw.PropertyStateHeld(f.ctx, "component", f.componentID("prune-c1"), f.typeID("prune-power"), "",
		window.Span{Start: from, End: to})
	if err != nil {
		f.t.Fatal(err)
	}
	return held
}

// TestTheStateRollupFoldsTheSecondsHeldPerValueAndHour: each closed hour
// something happened in holds, per value, the seconds the series held it, to
// the microsecond, the value carried in from an earlier transition counting
// from the hour's start; an hour with no transition has no row and reads as
// the carried value whole. Calculated transitions count beside observed ones
// while a declared value does not. No hour inside the horizon is closed, and
// a second pass closes nothing twice.
func TestTheStateRollupFoldsTheSecondsHeldPerValueAndHour(t *testing.T) {
	t.Parallel()
	f := newPruneFixtureAt(t, stateClock)
	f.state(stateBase.Add(-30*time.Minute), "observed", "on")
	f.state(stateBase.Add(15*time.Minute), "observed", "off")
	f.state(stateBase.Add(20*time.Minute), "declared", "standby")
	f.state(stateBase.Add(45*time.Minute+500*time.Millisecond), "observed", "on")
	f.state(stateBase.Add(2*time.Hour+30*time.Minute), "calculated", "off")
	f.state(stateClock.Add(-time.Hour), "observed", "on") // inside the horizon

	c := f.compactStates()
	if c.Behind || !c.Through.Equal(stateTarget) || c.Hours == 0 {
		t.Fatalf("compaction %+v, want it through %v and not behind", c, stateTarget)
	}
	for h, want := range map[time.Duration]string{
		-2 * time.Hour: "",
		-1 * time.Hour: "on=1800*",
		0:              "off=1800.5 on=1799.5*",
		time.Hour:      "", // nothing happened: the carried on holds
		2 * time.Hour:  "off=1800* on=1800",
		3 * time.Hour:  "",
		48 * time.Hour: "", // the horizon's hour stays open
	} {
		if got := f.stateHour(stateBase.Add(h)); got != want {
			t.Errorf("hour %v: %q, want %q", stateBase.Add(h).Format(time.RFC3339), got, want)
		}
	}
	held := f.heldOver(stateBase, stateTarget)
	if held.Held["on"] != 1799500*time.Millisecond+time.Hour+30*time.Minute || held.Held["off"] != 1800500*time.Millisecond+30*time.Minute+45*time.Hour {
		t.Errorf("held over the closed hours %v, want the transition-free hours counted whole for the value carried in", held.Held)
	}
	if again := f.compactStates(); again.Hours != 0 || again.Recomputed != 0 {
		t.Errorf("a second pass %+v, want nothing closed or recomputed", again)
	}
}

// TestALateTransitionRefoldsItsHourThroughTheNextTransition: a transition
// that lands in a closed hour changes the held value from its instant to the
// series' next transition, so the compaction folds again its hour and every
// closed hour up to and including the one the next transition lands in, and
// leaves the hours after alone; a late transition after the series' last
// changes every closed hour from it on.
func TestALateTransitionRefoldsItsHourThroughTheNextTransition(t *testing.T) {
	t.Parallel()
	f := newPruneFixtureAt(t, stateClock)
	f.state(stateBase.Add(-30*time.Minute), "observed", "on")
	f.state(stateBase.Add(3*time.Hour+30*time.Minute), "observed", "off")
	f.compactStates()

	f.state(stateBase.Add(time.Hour+30*time.Minute), "observed", "standby")
	c := f.compactStates()
	if c.Recomputed == 0 {
		t.Errorf("compaction %+v, want the late transition's hours recomputed", c)
	}
	for h, want := range map[time.Duration]string{
		0:             "",
		time.Hour:     "on=1800 standby=1800*",
		2 * time.Hour: "",
		3 * time.Hour: "off=1800* standby=1800",
		4 * time.Hour: "",
	} {
		if got := f.stateHour(stateBase.Add(h)); got != want {
			t.Errorf("after a late transition, hour %v: %q, want %q", stateBase.Add(h).Format(time.RFC3339), got, want)
		}
	}
	held := f.heldOver(stateBase, stateBase.Add(5*time.Hour))
	if held.Held["on"] != 90*time.Minute || held.Held["standby"] != 2*time.Hour || held.Held["off"] != 90*time.Minute {
		t.Errorf("after a late transition, held %v, want on 1h30m, standby 2h, off 1h30m", held.Held)
	}

	f.state(stateBase.Add(5*time.Hour+15*time.Minute), "observed", "on")
	f.compactStates()
	if got := f.stateHour(stateBase.Add(5 * time.Hour)); got != "off=900 on=2700*" {
		t.Errorf("after a late last transition, its hour %q", got)
	}
	held = f.heldOver(stateBase.Add(4*time.Hour), stateTarget)
	if held.Held["off"] != 75*time.Minute || held.Held["on"] != stateTarget.Sub(stateBase.Add(5*time.Hour+15*time.Minute)) {
		t.Errorf("after a late last transition, held %v, want on from it to the mark", held.Held)
	}
}

// TestTheStateRollupLeavesWithTheTrendWindow: the trend window's prune takes
// every rollup hour before its cutoff but each series' newest one before it,
// the value carried into the first hour kept, so the read answers from the
// first whole hour past the cutoff, the hours carried included.
func TestTheStateRollupLeavesWithTheTrendWindow(t *testing.T) {
	t.Parallel()
	f := newPruneFixtureAt(t, stateClock)
	f.state(stateBase.Add(-30*time.Minute), "observed", "on")
	f.state(stateBase.Add(15*time.Minute), "observed", "off")
	f.state(stateBase.Add(2*time.Hour+30*time.Minute), "observed", "on")
	f.state(stateBase.Add(5*time.Hour+30*time.Minute), "observed", "off")
	f.compactStates()

	n, err := f.gw.PrunePropertyStateTrends(f.ctx, stateBase.Add(3*time.Hour+30*time.Minute), 100000)
	if err != nil || n != 3 {
		t.Fatalf("prune: %d rows, %v; want the 3 rows of the hours before the newest before the cutoff", n, err)
	}
	if got := scalar(t, f.conn, `select string_agg(distinct to_char(hour at time zone 'UTC', 'HH24'), ',') from property_state_trend`); got != "14,17" {
		t.Errorf("the hours kept are %s, want 14 (the carry floor) and 17", got)
	}
	held := f.heldOver(stateBase, stateBase.Add(8*time.Hour))
	if !held.From.Equal(stateBase.Add(4*time.Hour)) || held.Held["on"] != 90*time.Minute || held.Held["off"] != 150*time.Minute {
		t.Errorf("read after the prune %+v, want on 1h30m and off 2h30m from the first hour kept", held)
	}
}

// TestASeriesThatLosesItsTransitionsStopsCarrying: a series whose every
// observed and calculated transition is deleted (an ended table instance's
// rows pruned) holds nothing from then: the hour it ended in counts its value
// up to the end and carries nothing past it.
func TestASeriesThatLosesItsTransitionsStopsCarrying(t *testing.T) {
	t.Parallel()
	f := newPruneFixtureAt(t, stateClock)
	f.state(stateBase.Add(-30*time.Minute), "observed", "on")
	f.compactStates()
	mustExec(t, f.conn, `delete from property where component_id = (select id from component where name = 'prune-c1')`)
	ended := scalar(t, f.conn, `select count(*)::text from property_state_trend_end`)
	if ended != "1" {
		t.Fatalf("%s ends recorded, want the series'", ended)
	}

	later := stateClock.Add(48 * time.Hour)
	storagetest.PinClock(t, f.dsn, later)
	gw, err := storage.NewPG(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	if _, err := gw.CompactPropertyStateTrends(f.ctx, 10000, stateLaneDays); err != nil {
		t.Fatal(err)
	}
	endHour := stateClock.Truncate(time.Hour)
	row := f.stateHour(endHour)
	if !strings.HasPrefix(row, "on=") || strings.HasSuffix(row, "*") {
		t.Errorf("the end's hour %q, want on up to the end and held at no end", row)
	}
	read := func(from, to time.Time) map[string]time.Duration {
		h, err := gw.PropertyStateHeld(f.ctx, "component", f.componentID("prune-c1"), f.typeID("prune-power"), "", window.Span{Start: from, End: to})
		if err != nil {
			t.Fatal(err)
		}
		return h.Held
	}
	if got := read(endHour.Add(time.Hour), endHour.Add(10*time.Hour)); len(got) != 0 {
		t.Errorf("after the end the series held %v, want nothing", got)
	}
	if got := read(stateBase, endHour); got["on"] != endHour.Sub(stateBase) {
		t.Errorf("before the end the series held %v, want on throughout", got)
	}
}

// TestTheStateCompactionWaitsForTheWritesInFlight: a property insert that
// read the announced mark before the compaction moved it, and so dirtied
// nothing, is waited for and folded into the hour it lands in, even while it
// has written nothing yet.
func TestTheStateCompactionWaitsForTheWritesInFlight(t *testing.T) {
	t.Parallel()
	f := newPruneFixtureAt(t, stateClock)
	f.state(stateBase.Add(-30*time.Minute), "observed", "on")
	if err := f.gw.SetPropertyStateMark(f.ctx, stateBase); err != nil {
		t.Fatal(err)
	}
	writer := connectDSN(t, f.dsn)
	tx, err := writer.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	if _, err := tx.Exec(f.ctx, `select property_state_trend_announced()`); err != nil {
		t.Fatal(err)
	}
	done := make(chan storage.TrendCompaction, 1)
	go func() {
		c, err := f.gw.CompactPropertyStateTrends(context.Background(), 1, stateLaneDays)
		if err != nil {
			t.Error(err)
		}
		done <- c
	}()
	select {
	case c := <-done:
		t.Fatalf("the compaction did not wait for the insert in flight: %+v", c)
	case <-time.After(500 * time.Millisecond):
	}
	if _, err := tx.Exec(f.ctx, `insert into property (ts, owner_kind, component_id, property_type_id, instance, provenance, value)
		values ($1, 'component', (select id from component where name = 'prune-c1'), (select id from property_type where name = 'prune-power'), '',
			'observed', to_jsonb('off'::text))`, stateBase.Add(20*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(f.ctx); err != nil {
		t.Fatal(err)
	}
	<-done
	if got := f.stateHour(stateBase); got != "off=2400* on=1200" {
		t.Errorf("the hour %q, want the insert in flight folded", got)
	}
}

// TestALateTransitionAfterTheDrainDirtiesItsHour: an insert into a hour the
// compaction has announced, once the drain is past, marks the hour, and the
// next pass folds it again.
func TestALateTransitionAfterTheDrainDirtiesItsHour(t *testing.T) {
	t.Parallel()
	f := newPruneFixtureAt(t, stateClock)
	f.state(stateBase.Add(-30*time.Minute), "observed", "on")
	f.compactStates()
	f.state(stateBase.Add(20*time.Minute), "observed", "off")
	if got := scalar(t, f.conn, `select count(*)::text from property_state_trend_dirty`); got != "1" {
		t.Fatalf("%s hours marked, want the closed hour the transition landed in", got)
	}
	f.compactStates()
	if got := f.stateHour(stateBase); got != "off=2400* on=1200" {
		t.Errorf("the hour %q, want it folded again", got)
	}
	if got := scalar(t, f.conn, `select count(*)::text from property_state_trend_dirty`); got != "0" {
		t.Errorf("%s marks left, want the folded one cleared", got)
	}
}

// TestTheStateReadSumsTheSpansWholeCompactedHours: the read answers, per
// value, the held seconds over the span's whole hours the rollup holds, and
// says which part it answered, so the caller reads transitions only for the
// partial hour at the start and everything from the compacted mark on.
func TestTheStateReadSumsTheSpansWholeCompactedHours(t *testing.T) {
	t.Parallel()
	f := newPruneFixtureAt(t, stateClock)
	f.state(stateBase.Add(-30*time.Minute), "observed", "on")
	f.state(stateBase.Add(15*time.Minute), "observed", "off")
	f.state(stateBase.Add(45*time.Minute+500*time.Millisecond), "observed", "on")
	comp, typ := f.componentID("prune-c1"), f.typeID("prune-power")

	before, err := f.gw.PropertyStateHeld(f.ctx, "component", comp, typ, "", window.Span{Start: stateBase, End: stateBase.Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if len(before.Held) != 0 || !before.From.Equal(stateBase) || !before.Through.Equal(stateBase) {
		t.Errorf("read before any compaction %+v, want nothing answered", before)
	}

	f.compactStates()
	held, err := f.gw.PropertyStateHeld(f.ctx, "component", comp, typ, "",
		window.Span{Start: stateBase.Add(-10 * time.Minute), End: stateBase.Add(2*time.Hour + 20*time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	if !held.From.Equal(stateBase) || !held.Through.Equal(stateBase.Add(2*time.Hour)) {
		t.Errorf("answered [%v, %v), want the whole hours [%v, %v)", held.From, held.Through, stateBase, stateBase.Add(2*time.Hour))
	}
	if held.Held["on"] != 5399500*time.Millisecond || held.Held["off"] != 1800500*time.Millisecond || len(held.Held) != 2 {
		t.Errorf("held %v, want on 1h29m59.5s and off 30m0.5s", held.Held)
	}

	tail, err := f.gw.PropertyStateHeld(f.ctx, "component", comp, typ, "", window.Span{Start: stateTarget.Add(-2 * time.Hour), End: stateClock})
	if err != nil {
		t.Fatal(err)
	}
	if !tail.Through.Equal(stateTarget) || tail.Held["on"] != 2*time.Hour {
		t.Errorf("read past the mark %+v, want 2h of on through %v", tail, stateTarget)
	}

	if _, err := f.gw.PropertyStateHeld(f.ctx, "widget", comp, typ, "", window.Span{Start: stateBase, End: stateClock}); err == nil {
		t.Error("an unknown owner kind was read, want it refused")
	}
}

// TestThePropertyPruneWaitsForTheStateRollup: once the rollup has a mark, the
// property lane's prune never removes a transition of an hour it has not
// closed, so a short window cannot cost an hour its fold: it prunes as if its
// cutoff were the mark, keeping the newest transition at or before it.
func TestThePropertyPruneWaitsForTheStateRollup(t *testing.T) {
	t.Parallel()
	f := newPruneFixtureAt(t, stateClock)
	f.compactStates()
	f.state(stateTarget.Add(-3*time.Hour), "observed", "standby")
	f.state(stateTarget.Add(-2*time.Hour), "observed", "on")
	f.state(stateTarget.Add(2*time.Hour), "observed", "off")
	f.state(stateTarget.Add(3*time.Hour), "observed", "on")
	f.state(stateClock.Add(-time.Minute), "observed", "off")
	if _, err := f.gw.PruneSamples(f.ctx, "property", stateClock, 1000); err != nil {
		t.Fatal(err)
	}
	if got := scalar(t, f.conn, `select string_agg(value #>> '{}', ',' order by ts) from property`); got != "on,off,on,off" {
		t.Errorf("after the prune the transitions are %s, want only the closed hours' older than the newest before the mark gone", got)
	}
}

// TestALongValueFoldsAndRetentionProceeds: a property value far longer than
// a btree key may hold (#3169 review) folds like any other, keyed by its
// digest, so the compacted mark moves on and the property prune behind it
// proceeds.
func TestALongValueFoldsAndRetentionProceeds(t *testing.T) {
	t.Parallel()
	f := newPruneFixtureAt(t, stateClock)
	// Hex of random bytes: a value that does not compress, as a btree entry
	// would otherwise squeeze a repeated one under its limit.
	raw := make([]byte, 3500)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	long := hex.EncodeToString(raw)
	f.state(stateBase.Add(-30*time.Minute), "observed", long)
	f.state(stateBase.Add(time.Hour), "observed", "on")
	c := f.compactStates()
	if !c.Through.Equal(stateTarget) {
		t.Fatalf("compaction %+v, want it through %v past the long value", c, stateTarget)
	}
	if held := f.heldOver(stateBase, stateBase.Add(2*time.Hour)); held.Held[long] != time.Hour || held.Held["on"] != time.Hour {
		t.Errorf("held %d values, want the long value's hour and on's", len(held.Held))
	}
	if _, err := f.gw.PruneSamples(f.ctx, "property", stateClock, 1000); err != nil {
		t.Fatal(err)
	}
	if got := scalar(t, f.conn, `select count(*)::text from property where length(value #>> '{}') > 3000`); got != "0" {
		t.Errorf("%s long transitions left, want the prune past them", got)
	}
}

// TestTheRollupHoldsThePropertyPruneBackOnlySoFar: a rollup whose mark has
// fallen behind (a failing hour) holds the property prune back by at most
// PropertyStateHoldMax, so property retention never stalls for good.
func TestTheRollupHoldsThePropertyPruneBackOnlySoFar(t *testing.T) {
	t.Parallel()
	f := newPruneFixtureAt(t, stateClock)
	stuck := stateClock.Add(-30 * 24 * time.Hour).Truncate(time.Hour)
	if err := f.gw.SetPropertyStateMark(f.ctx, stuck); err != nil {
		t.Fatal(err)
	}
	f.state(stateClock.Add(-20*24*time.Hour), "observed", "on")
	f.state(stateClock.Add(-10*24*time.Hour), "observed", "off")
	f.state(stateClock.Add(-time.Hour), "observed", "on")
	if _, err := f.gw.PruneSamples(f.ctx, "property", stateClock, 1000); err != nil {
		t.Fatal(err)
	}
	if got := scalar(t, f.conn, `select string_agg(value #>> '{}', ',' order by ts) from property`); got != "off,on" {
		t.Errorf("after the prune the transitions are %s, want the one older than the hold's floor gone", got)
	}
	if storage.PropertyStateHoldMax > 10*24*time.Hour {
		t.Fatalf("the hold is %v, past what this test proves", storage.PropertyStateHoldMax)
	}
}

// TestABackdatedTransitionOnALongSteadySeries: a transition backdated into a
// closed hour of a series steady for over a year folds again that hour alone
// (the hours after it read whole for the new value), so the refold's cost is
// its event hours, not the year of hours it carries into.
func TestABackdatedTransitionOnALongSteadySeries(t *testing.T) {
	t.Parallel()
	f := newPruneFixtureAt(t, stateClock)
	start := stateClock.Add(-400 * 24 * time.Hour).Truncate(time.Hour)
	f.state(start, "observed", "on")
	mustExec(t, f.conn, `insert into property_state_trend (component_id, property_type_id, instance, hour, value, value_hash, seconds, held_at_end)
		values ((select id from component where name = 'prune-c1'), (select id from property_type where name = 'prune-power'), '', $1,
			'on', sha256(convert_to('on', 'UTF8')), 3600, true)`, start)
	if err := f.gw.SetPropertyStateMarks(f.ctx, start, stateTarget); err != nil {
		t.Fatal(err)
	}
	f.state(start.Add(20*time.Minute), "observed", "off")
	c := f.compactStates()
	if c.Recomputed != 2 {
		t.Errorf("recomputed %d rows, want the backdated hour's two", c.Recomputed)
	}
	if got := f.stateHour(start); got != "off=2400* on=1200" {
		t.Errorf("the backdated hour %q", got)
	}
	if got := scalar(t, f.conn, `select count(*)::text from property_state_trend`); got != "2" {
		t.Errorf("%s rollup rows, want the backdated hour's two alone", got)
	}
	held := f.heldOver(start.Add(time.Hour), stateTarget)
	if held.Held["off"] != stateTarget.Sub(start.Add(time.Hour)) || len(held.Held) != 1 {
		t.Errorf("after the backdated hour held %v, want off throughout", held.Held)
	}
}

// TestTheStateRollupPruneProbesItsSeriesKey: the rollup prune's newer-hour
// probe is a per-row search of the rollup's primary key bound to the
// candidate's series, not a scan of the table (#3169 review).
func TestTheStateRollupPruneProbesItsSeriesKey(t *testing.T) {
	t.Parallel()
	f := newPruneFixtureAt(t, stateClock)
	plan, err := accesspath.Explain(f.ctx, f.conn, storage.PruneStateTrendsSQL, 10)
	if err != nil {
		t.Fatal(err)
	}
	var probe []accesspath.Scan
	for _, s := range plan.Scans("property_state_trend") {
		if s.Alias == "n" {
			probe = append(probe, s)
		}
	}
	if len(probe) != 1 || probe[0].Index != "property_state_trend_pkey" || probe[0].Disabled || !strings.Contains(probe[0].Cond, "r.owner_id") {
		t.Errorf("the newer-hour probe is not a per-row search of the series key:\n\t%s", plan)
	}
}
