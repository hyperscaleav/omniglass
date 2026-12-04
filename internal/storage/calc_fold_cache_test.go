package storage_test

import (
	"math"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// Incremental folds (#3103): a fold keeps each closed hour's partial, and
// every computation through the kept hours equals the full recompute over
// the same data (FoldInputOver without keep, the oracle): cold and warm, after
// a late sample or a late transition dirties a kept hour (before and after
// the compaction's mark, the second an hour the trend's dirty marks never
// see), after the retention prune takes the raw rows or the transitions,
// after a series is deleted whole, and as a window slides past hours or a
// calendar window rolls over.

// keptRule makes a rule whose one input folds key by fold over last_30d, and
// returns its id.
func (r *evalRig) keptRule(name, key string, lane rules.Lane, fold string) string {
	r.t.Helper()
	rule, err := r.create(storage.CalcRuleSpec{Name: name, OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "x", Key: key, Lane: lane, WindowExpr: "last_30d", Fold: fold}},
		Reduce: rules.CalcReduce{Expr: "x"}, OutputKey: "availability"})
	if err != nil {
		r.t.Fatal(err)
	}
	return rule.ID
}

func (r *evalRig) advanceFoldMarks() {
	r.t.Helper()
	if err := r.gw.AdvanceFoldMarks(r.ctx); err != nil {
		r.t.Fatal(err)
	}
}

// keptRows counts a rule's kept hour partials.
func (r *evalRig) keptRows(rule string) int {
	r.t.Helper()
	return count(r.t, r.conn, `select count(*) from calc_fold_hour where rule_id = '`+rule+`'`)
}

// foldBoth folds the rule's input over [from, to) kept and whole, and fails
// the test where they differ; it returns the rows each read.
func (r *evalRig) foldBoth(when, rule, fold string, from, to time.Time) (keptRows, wholeRows int64) {
	r.t.Helper()
	got, ok, gotFrom, kr, err := r.gw.FoldInputOver(r.ctx, rule, 0, "component", r.comp, fold, from, to, true)
	if err != nil {
		r.t.Fatalf("%s: %s kept: %v", when, fold, err)
	}
	want, wantOK, wantFrom, wr, err := r.gw.FoldInputOver(r.ctx, rule, 0, "component", r.comp, fold, from, to, false)
	if err != nil {
		r.t.Fatalf("%s: %s whole: %v", when, fold, err)
	}
	same := got == want || math.Abs(got-want) <= 1e-9*math.Max(1, math.Max(math.Abs(got), math.Abs(want)))
	if ok != wantOK || (ok && (!same || !gotFrom.Equal(wantFrom))) {
		r.t.Errorf("%s: %s over [%s, %s) kept = %v (ok %v, from %v), whole = %v (ok %v, from %v)", when, fold,
			from.Format(time.RFC3339), to.Format(time.RFC3339), got, ok, gotFrom, want, wantOK, wantFrom)
	}
	return kr, wr
}

// TestCalcFoldKeptHoursEqualTheWholeMetric proves every combinable metric
// fold through the kept hours equals the full recompute: cold (every hour
// folded and kept), warm (read from the kept rows, far fewer rows), after
// late samples in two kept hours (one before the trend's compacted mark, one
// after it, which only the folds' own mark covers), after the compaction
// recomputes, after the raw rows are purged, after the series is deleted
// whole, and over a rolling window sliding past hours and a calendar
// rollover, each keeping no more rows than its span's whole hours.
func TestCalcFoldKeptHoursEqualTheWholeMetric(t *testing.T) {
	t.Parallel()
	r := newMetricFoldRig(t)
	now := time.Now().UTC()
	base := now.Truncate(time.Hour).Add(-10 * 24 * time.Hour)
	var ss []foldSample
	for i := 0; ; i++ {
		ts := base.Add(2*time.Minute + time.Duration(i)*7*time.Minute + time.Duration(i%5)*11*time.Second)
		if !ts.Before(now.Add(-2 * time.Minute)) {
			break
		}
		ss = append(ss, foldSample{ts, float64((i*37)%101) - 50 + 0.25*float64(i%4)})
	}
	r.rtt(ss...)
	if _, err := r.gw.CompactMetricTrends(r.ctx, 1000, 30); err != nil {
		t.Fatal(err)
	}
	_, mark, _, err := r.gw.MetricTrendMarks(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	rule := r.keptRule("rtt-kept", "fold-rtt", rules.LaneMetric, "avg")
	r.advanceFoldMarks()
	end := now.Add(time.Minute)
	spans := map[string][2]time.Time{
		"a mid-hour start to now":        {base.Add(3*time.Hour + 17*time.Minute + 5*time.Second), end},
		"both edges mid-hour, compacted": {base.Add(26*time.Hour + 3*time.Minute), base.Add(5*24*time.Hour + 7*time.Hour + 41*time.Minute)},
		"whole hours to now":             {base, end},
		"past the mark only":             {mark.Add(10 * time.Minute), end},
	}
	check := func(when string) {
		t.Helper()
		for name, s := range spans {
			for _, fold := range combinableFolds {
				r.foldBoth(when+": "+name, rule, fold, s[0], s[1])
			}
		}
	}
	check("cold")
	if n := r.keptRows(rule); n == 0 {
		t.Fatal("no hour kept after a cold read")
	}
	// Warm, a read is the kept rows (one an hour) and the open tail's samples
	// (one every 7 minutes here): no trend row, no raw sample of a closed hour.
	// (Each read drops the kept hours outside its own span, so the span is
	// read once to keep its hours, then again.)
	r.foldBoth("warming", rule, "avg", base, end)
	kr, wr := r.foldBoth("warm read", rule, "avg", base, end)
	if hours := int64(now.Truncate(time.Hour).Sub(base) / time.Hour); kr >= wr || kr > hours+10 {
		t.Errorf("a warm read of %d hours read %d rows, the whole %d: want the kept hours and the tail", hours, kr, wr)
	}
	check("warm")

	// Two late samples, each in a kept hour: one before the compacted mark
	// (the trend dirties it too), one after it (only the folds' mark does).
	early := foldSample{base.Add(2*24*time.Hour + 30*time.Minute + time.Second), 1000}
	recent := foldSample{now.Truncate(time.Hour).Add(-3*time.Hour + 20*time.Minute + time.Second), -777}
	if !recent.ts.After(mark) {
		t.Fatalf("the recent late sample %v is not past the compacted mark %v", recent.ts, mark)
	}
	// Every closed hour kept first, so both late hours are kept ones.
	r.foldBoth("before the late samples", rule, "avg", base, end)
	if n, hours := r.keptRows(rule), int(now.Truncate(time.Hour).Sub(base)/time.Hour); n != hours {
		t.Fatalf("%d kept rows, want every one of the %d closed hours", n, hours)
	}
	r.rtt(early, recent)
	ss = append(ss, early, recent)
	for _, fold := range combinableFolds {
		r.foldBoth("late samples, the kept span", rule, fold, base, end)
	}
	check("late samples")
	for _, fold := range combinableFolds {
		got, ok, _, _, err := r.gw.FoldInputOver(r.ctx, rule, 0, "component", r.comp, fold, base, end, true)
		want, wantOK := rawFold(ss, fold, base, end)
		if err != nil || ok != wantOK || !sameFold(fold, got, want) {
			t.Errorf("late samples: %s kept %v (%v, %v), want %v over the samples", fold, got, ok, err, want)
		}
	}
	if _, err := r.gw.CompactMetricTrends(r.ctx, 1000, 30); err != nil {
		t.Fatal(err)
	}
	check("recomputed")

	// Past raw retention: the compacted hours' raw rows are gone.
	mustExec(t, r.conn, `delete from metric where ts < $1 and series_id in (select id from metric_series
		where metric_type_id = (select id from metric_type where name = 'fold-rtt'))`, mark)
	check("raw purged")

	// A rolling window slides past hours: each start keeps no more rows than
	// its span's whole closed hours, and equals the whole.
	closed := now.Truncate(time.Hour)
	for k := 0; k < 6; k++ {
		from := base.Add(time.Duration(k)*97*time.Minute + 13*time.Minute)
		r.foldBoth("sliding", rule, "avg", from, end)
		if n, most := r.keptRows(rule), int(closed.Sub(from.Truncate(time.Hour).Add(time.Hour))/time.Hour); n > most {
			t.Errorf("sliding from %v: %d kept rows, want at most %d", from, n, most)
		}
	}
	// A calendar window rolls over a day: the hours before it go.
	day := base.Add(3 * 24 * time.Hour)
	r.foldBoth("before the rollover", rule, "sum", day, end)
	r.foldBoth("after the rollover", rule, "sum", day.Add(24*time.Hour), end)
	if n := count(t, r.conn, `select count(*) from calc_fold_hour where rule_id = '`+rule+`' and hour < '`+day.Add(24*time.Hour).Format(time.RFC3339)+`'`); n != 0 {
		t.Errorf("%d kept rows before the rolled-over span, want none", n)
	}

	// The series deleted whole: every kept hour is out of date.
	mustExec(t, r.conn, `delete from metric_series where metric_type_id = (select id from metric_type where name = 'fold-rtt')`)
	check("series deleted")
}

// TestCalcFoldTimeInStateReadsItsChanges proves time_in_state keeps no hour
// and needs none: over a steady series (a flap a day for six days), its read
// is the sparse rollup's rows in the span and the transitions since the
// rollup's mark, far fewer than the span's hours, and none of the rollup's
// rows before the span (a busy day two weeks earlier).
func TestCalcFoldTimeInStateReadsItsChanges(t *testing.T) {
	t.Parallel()
	r := newFoldRig(t)
	now := time.Now().UTC()
	base := now.Truncate(time.Hour).Add(-6 * 24 * time.Hour)
	busy := base.Add(-14 * 24 * time.Hour)
	for h := 0; h < 24; h++ {
		r.statusAt(r.comp, "down", busy.Add(time.Duration(h)*time.Hour+10*time.Minute))
		r.statusAt(r.comp, "healthy", busy.Add(time.Duration(h)*time.Hour+20*time.Minute))
	}
	for at := base.Add(5 * time.Hour); at.Before(now.Add(-time.Hour)); at = at.Add(24 * time.Hour) {
		r.statusAt(r.comp, "down", at)
		r.statusAt(r.comp, "healthy", at.Add(13*time.Minute))
	}
	r.compactStates()
	fold := `time_in_state("healthy")`
	rule := r.keptRule("avail-steady", "link-status", rules.LaneProperty, fold)
	r.advanceFoldMarks()
	end := now.Add(time.Minute)
	kr, _ := r.foldBoth("steady", rule, fold, base.Add(17*time.Minute), end)
	if n := r.keptRows(rule); n != 0 {
		t.Errorf("%d kept rows for time_in_state, want none", n)
	}
	if kr > 30 {
		t.Errorf("a six-day read of a steady series read %d rows, want its changes' (at most 30), not its 144 hours", kr)
	}
}

// TestCalcFoldTickKeepsHours proves the calc tick folds through the kept
// hours: the state equals the samples' fold, a late sample in a kept hour is
// in the next computation, a rule write drops its kept hours, the pass
// reports its folds' cost (the scale lab's per-owner figure), and the
// retention prune takes the hours and then the generations.
func TestCalcFoldTickKeepsHours(t *testing.T) {
	t.Parallel()
	r := newMetricFoldRig(t)
	now := time.Now().UTC()
	base := now.Truncate(time.Hour).Add(-3 * 24 * time.Hour)
	var ss []foldSample
	for ts := base.Add(time.Minute); ts.Before(now.Add(-time.Minute)); ts = ts.Add(10 * time.Minute) {
		ss = append(ss, foldSample{ts, float64(ts.Minute()%7) + 0.5})
	}
	r.rtt(ss...)
	if _, err := r.gw.CompactMetricTrends(r.ctx, 1000, 30); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.CompactPropertyStateTrends(r.ctx, 1000, 30); err != nil {
		t.Fatal(err)
	}
	rule := r.keptRule("rtt-tick", "fold-rtt", rules.LaneMetric, "sum")
	d, err := r.gw.DrainCalcPending(r.ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	if d.Folds.Folds != 1 || d.Folds.Rows == 0 || d.Folds.Time <= 0 {
		t.Errorf("the pass's fold cost %+v, want one fold with its rows and time", d.Folds)
	}
	want, _ := rawFold(ss, "sum", base.Add(-time.Hour), now.Add(time.Minute))
	if st := r.foldState("rtt-tick", r.comp); !st.hasValue || !sameFold("sum", st.value, want) {
		t.Fatalf("sum %v (%+v), want %v", st.value, st, want)
	}
	if r.keptRows(rule) == 0 {
		t.Fatal("the tick kept no hour")
	}

	// An on-time sample dirties nothing; a late one in a kept hour does, and
	// the next computation folds it in.
	gens := `select count(*) from calc_fold_dirty`
	r.rtt(foldSample{time.Now().UTC(), 1})
	ss = append(ss, foldSample{time.Now().UTC(), 1})
	if n := count(t, r.conn, gens); n != 0 {
		t.Fatalf("%d fold generations after an on-time sample, want none", n)
	}
	late := foldSample{base.Add(30*time.Hour + 5*time.Minute), 100}
	r.rtt(late)
	ss = append(ss, late)
	if n := count(t, r.conn, gens); n != 1 {
		t.Fatalf("%d fold generations after a late sample, want one", n)
	}
	r.refold()
	want, _ = rawFold(ss, "sum", base.Add(-time.Hour), time.Now().Add(time.Minute))
	if st := r.foldState("rtt-tick", r.comp); !st.hasValue || !sameFold("sum", st.value, want) {
		t.Fatalf("sum after a late sample %v, want %v", st.value, want)
	}

	// The retention prune past every hour takes the hours, then the
	// generations.
	if n, err := r.gw.PruneCalcFoldHours(r.ctx, time.Now().Add(time.Hour), 100000); err != nil || n == 0 {
		t.Fatalf("prune %d, %v", n, err)
	}
	if r.keptRows(rule) != 0 || count(t, r.conn, gens) != 0 {
		t.Fatalf("%d kept rows and %d generations after the prune, want none", r.keptRows(rule), count(t, r.conn, gens))
	}

	// A rule write drops what the rule kept.
	r.refold()
	if r.keptRows(rule) == 0 {
		t.Fatal("no hour kept again")
	}
	in := []rules.CalcInput{{Alias: "x", Key: "fold-rtt", Lane: rules.LaneMetric, WindowExpr: "last_30d", Fold: "max"}}
	if _, err := r.gw.UpdateCalcRule(r.ctx, "", "rtt-tick", storage.CalcRulePatch{Inputs: &in}, r.all); err != nil {
		t.Fatal(err)
	}
	if n := r.keptRows(rule); n != 0 {
		t.Fatalf("%d kept rows after the rule's write, want none", n)
	}
}
