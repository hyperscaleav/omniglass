package storage_test

import (
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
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

// TestTheStateRollupFoldsTheSecondsHeldPerValueAndHour: each closed hour
// holds, per value, the seconds the series held it, to the microsecond: the
// value carried in from an earlier transition counts from the hour's start, an
// hour with no transition holds the carried value whole, and calculated
// transitions count beside observed ones while a declared value does not. No
// hour inside the horizon is closed, and a second pass closes nothing twice.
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
		time.Hour:      "on=3600*",
		2 * time.Hour:  "off=1800* on=1800",
		3 * time.Hour:  "off=3600*",
		47 * time.Hour: "off=3600*", // the last hour closed: the state holds until it changes
		48 * time.Hour: "",          // the horizon's hour stays open
	} {
		if got := f.stateHour(stateBase.Add(h)); got != want {
			t.Errorf("hour %v: %q, want %q", stateBase.Add(h).Format(time.RFC3339), got, want)
		}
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
		0:             "on=3600*",
		time.Hour:     "on=1800 standby=1800*",
		2 * time.Hour: "standby=3600*",
		3 * time.Hour: "off=1800* standby=1800",
		4 * time.Hour: "off=3600*",
	} {
		if got := f.stateHour(stateBase.Add(h)); got != want {
			t.Errorf("after a late transition, hour %v: %q, want %q", stateBase.Add(h).Format(time.RFC3339), got, want)
		}
	}

	f.state(stateBase.Add(5*time.Hour+15*time.Minute), "observed", "on")
	f.compactStates()
	for h, want := range map[time.Duration]string{
		4 * time.Hour:  "off=3600*",
		5 * time.Hour:  "off=900 on=2700*",
		6 * time.Hour:  "on=3600*",
		47 * time.Hour: "on=3600*",
	} {
		if got := f.stateHour(stateBase.Add(h)); got != want {
			t.Errorf("after a late last transition, hour %v: %q, want %q", stateBase.Add(h).Format(time.RFC3339), got, want)
		}
	}
}

// TestTheStateRollupLeavesWithTheTrendWindow: the trend window's prune takes
// every rollup hour before its cutoff, and the read then answers only from
// the first hour it still holds.
func TestTheStateRollupLeavesWithTheTrendWindow(t *testing.T) {
	t.Parallel()
	f := newPruneFixtureAt(t, stateClock)
	f.state(stateBase.Add(-30*time.Minute), "observed", "on")
	f.compactStates()

	cut := stateBase.Add(time.Hour + 30*time.Minute)
	n, err := f.gw.PrunePropertyStateTrends(f.ctx, cut, 100000)
	if err != nil || n == 0 {
		t.Fatalf("prune: %d rows, %v; want rows removed", n, err)
	}
	if got := scalar(t, f.conn, `select (min(hour) = timestamptz '2026-06-07 14:00:00Z')::text from property_state_trend`); got != "true" {
		t.Errorf("the oldest hour kept is 14:00 (the first whole hour past the cutoff): %s, want true", got)
	}
	held, err := f.gw.PropertyStateHeld(f.ctx, "component", f.componentID("prune-c1"), f.typeID("prune-power"), "",
		window.Span{Start: stateBase, End: stateBase.Add(4 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if !held.From.Equal(stateBase.Add(2*time.Hour)) || held.Held["on"] != 2*time.Hour {
		t.Errorf("read after the prune %+v, want 2h of on from the first hour kept", held)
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
// closed, so a short window cannot cost an hour its fold.
func TestThePropertyPruneWaitsForTheStateRollup(t *testing.T) {
	t.Parallel()
	f := newPruneFixtureAt(t, stateClock)
	f.compactStates()
	f.state(stateTarget.Add(-2*time.Hour), "observed", "on")
	f.state(stateTarget.Add(2*time.Hour), "observed", "off")
	f.state(stateTarget.Add(3*time.Hour), "observed", "on")
	f.state(stateClock.Add(-time.Minute), "observed", "off")
	if _, err := f.gw.PruneSamples(f.ctx, "property", stateClock, 1000); err != nil {
		t.Fatal(err)
	}
	if got := scalar(t, f.conn, `select string_agg(value #>> '{}', ',' order by ts) from property`); got != "off,on,off" {
		t.Errorf("after the prune the transitions are %s, want only the closed hour's gone", got)
	}
}
