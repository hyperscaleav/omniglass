package storage_test

import (
	"math"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// time_in_state over the hourly time-in-state rollup (#3169): a window's
// whole compacted hours are read from the rollup, the rest from transitions,
// so a window runs past the transitions' retention.

// compactStates closes every hour past the horizon into the rollup.
func (r *evalRig) compactStates() {
	r.t.Helper()
	if _, err := r.gw.CompactPropertyStateTrends(r.ctx, 10000, 90); err != nil {
		r.t.Fatal(err)
	}
}

// pruneTransitions prunes the property lane as far as it may go: to the
// rollup's compacted mark, keeping each series' newest row at or before it.
func (r *evalRig) pruneTransitions() {
	r.t.Helper()
	if _, err := r.gw.PruneSamples(r.ctx, "property", time.Now(), 100000); err != nil {
		r.t.Fatal(err)
	}
}

// refold makes every fold due now and serves it.
func (r *evalRig) refold() {
	r.t.Helper()
	for _, tbl := range []string{"component_calc_rule_state", "system_calc_rule_state"} {
		if _, err := r.conn.Exec(r.ctx, `update `+tbl+` set window_due_at = now() - interval '1 second', computed_at = now() - interval '2 seconds'`); err != nil {
			r.t.Fatal(err)
		}
	}
	r.drain()
}

// linkRows counts calc-target's link-status transitions.
func (r *evalRig) linkRows() int {
	r.t.Helper()
	return count(r.t, r.conn, `select count(*) from property where component_id = '`+r.comp+`'
		and property_type_id = (select id from property_type where name = 'link-status')`)
}

// TestCalcFoldReadsTheRollupPastPurgedTransitions proves time_in_state over
// a window whose older part has only rollup rows, its transitions pruned,
// equals the share computed from the transitions before the prune, to the
// microsecond, a sub-hour flap included, covered from the span's start.
func TestCalcFoldReadsTheRollupPastPurgedTransitions(t *testing.T) {
	t.Parallel()
	r := newFoldRig(t)
	today := time.Now().UTC().Truncate(24 * time.Hour)
	monday := today.AddDate(0, 0, -((int(today.Weekday()) + 6) % 7))
	week := monday.AddDate(0, 0, -7)
	r.statusAt(r.comp, "down", week.Add(-time.Hour))
	r.statusAt(r.comp, "healthy", week.Add(30*time.Hour))
	r.statusAt(r.comp, "down", week.Add(48*time.Hour+10*time.Minute+250*time.Millisecond))
	r.statusAt(r.comp, "healthy", week.Add(48*time.Hour+40*time.Minute))
	r.statusAt(r.comp, "down", week.Add(100*time.Hour))
	r.statusAt(r.comp, "healthy", week.Add(150*time.Hour+30*time.Minute))
	if _, err := r.create(foldSpec("avail-week", "previous(week)", "avail")); err != nil {
		t.Fatal(err)
	}
	r.drain()
	before := r.foldState("avail-week", r.comp)
	if !before.hasValue {
		t.Fatalf("no share before the prune: %+v", before)
	}

	r.compactStates()
	rows := r.linkRows()
	r.pruneTransitions()
	if after := r.linkRows(); after >= rows {
		t.Fatalf("%d link-status rows after the prune, from %d: want the compacted ones gone", after, rows)
	}
	r.refold()
	s := r.foldState("avail-week", r.comp)
	if !s.hasValue || math.Abs(s.value-before.value) > 1e-9 {
		t.Fatalf("share after the prune %v, want %v as before it", s.value, before.value)
	}
	if s.from == nil || !s.from.Equal(week) {
		t.Fatalf("covered from %v, want the span's start %v", s.from, week)
	}
}

// TestCalcFoldReadsAPrunedEdgeHourWhole proves a rolling window's start,
// mid-hour, is read exactly from transitions while they cover it; once they
// are pruned and only the rollup holds that hour, the hour is read from the
// rollup whole and coverage starts at the hour's start, so the state says
// exactly what was read.
func TestCalcFoldReadsAPrunedEdgeHourWhole(t *testing.T) {
	t.Parallel()
	r := newFoldRig(t)
	now := time.Now().UTC()
	down := now.Add(-2 * 24 * time.Hour)
	r.statusAt(r.comp, "healthy", now.Add(-5*24*time.Hour))
	r.statusAt(r.comp, "down", down)
	r.compactStates()
	if _, err := r.create(foldSpec("avail-3d", "last_3d", "avail")); err != nil {
		t.Fatal(err)
	}
	r.drain()
	exact := r.foldState("avail-3d", r.comp)
	if exact.from == nil || !exact.from.Equal(*exact.start) {
		t.Fatalf("covered from %v, want the span's start %v: the transitions cover it", exact.from, exact.start)
	}
	if want := down.Sub(*exact.from).Seconds() / exact.through.Sub(*exact.from).Seconds(); math.Abs(exact.value-want) > 1e-9 {
		t.Fatalf("share %v, want %v", exact.value, want)
	}

	r.pruneTransitions()
	if n := r.linkRows(); n != 1 {
		t.Fatalf("%d link-status rows after the prune, want only down, the newest at the mark", n)
	}
	r.refold()
	s := r.foldState("avail-3d", r.comp)
	hour := s.start.UTC().Truncate(time.Hour)
	if s.from == nil || !s.from.Equal(hour) {
		t.Fatalf("covered from %v, want the start's hour %v, read whole from the rollup", s.from, hour)
	}
	if want := down.Sub(hour).Seconds() / s.through.Sub(hour).Seconds(); !s.hasValue || math.Abs(s.value-want) > 1e-9 {
		t.Fatalf("share %v, want %v over the hour-aligned coverage", s.value, want)
	}
}

// TestCalcSystemFoldReadsTheRollup proves a system rule folding its own
// health over a long window reads the time-in-state rollup too (#3169,
// #3171): last week's availability, the transitions before the rollup's mark
// pruned, equals the share before the prune.
func TestCalcSystemFoldReadsTheRollup(t *testing.T) {
	t.Parallel()
	r := newSystemFoldRig(t)
	r.clearHealth("system_id", r.ids["sys-1"])
	today := time.Now().UTC().Truncate(24 * time.Hour)
	monday := today.AddDate(0, 0, -((int(today.Weekday()) + 6) % 7))
	week := monday.AddDate(0, 0, -7)
	r.healthAt("sys-1", "down", week.Add(-time.Hour))
	r.healthAt("sys-1", "healthy", week.Add(30*time.Hour))
	r.healthAt("sys-1", "down", week.Add(100*time.Hour+15*time.Minute))
	r.healthAt("sys-1", "healthy", week.Add(150*time.Hour+30*time.Minute))
	spec := storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "sys-avail-week", OwnerKind: rules.OwnerSystem,
		Inputs: []rules.CalcInput{healthFold("previous(week)")}, Reduce: rules.CalcReduce{Expr: "avail"}, OutputKey: "availability"}
	if _, err := r.createAt(spec, storage.CalcRulePoint{System: "sys-1"}); err != nil {
		t.Fatal(err)
	}
	r.drain()
	before, ok, _, _, _ := r.systemFoldState("sys-avail-week", "sys-1")
	if !ok {
		t.Fatal("no share before the prune")
	}

	if _, err := r.gw.CompactPropertyStateTrends(r.ctx, 10000, 90); err != nil {
		t.Fatal(err)
	}
	rows := func() int {
		return count(t, r.conn, `select count(*) from property where system_id = '`+r.ids["sys-1"]+`'
			and property_type_id = (select id from property_type where name = 'health')`)
	}
	n := rows()
	if _, err := r.gw.PruneSamples(r.ctx, "property", time.Now(), 100000); err != nil {
		t.Fatal(err)
	}
	if rows() >= n {
		t.Fatalf("%d health rows after the prune, from %d: want the compacted ones gone", rows(), n)
	}
	if _, err := r.conn.Exec(r.ctx, `update system_calc_rule_state set window_due_at = now() - interval '1 second', computed_at = now() - interval '2 seconds'`); err != nil {
		t.Fatal(err)
	}
	r.drain()
	after, ok, _, from, _ := r.systemFoldState("sys-avail-week", "sys-1")
	if !ok || math.Abs(after-before) > 1e-9 || from == nil || !from.Equal(week) {
		t.Fatalf("share after the prune %v (covered from %v), want %v from %v as before it", after, from, before, week)
	}
}
