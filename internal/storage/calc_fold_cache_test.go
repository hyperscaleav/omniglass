package storage_test

import (
	"context"
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/window"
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
	rule, err := r.create(storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: name, OwnerKind: rules.OwnerComponent,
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
	return count(r.t, r.conn, `select count(*) from component_calc_rule_fold_hour where rule_id = '`+rule+`'`)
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
	for _, at := range keptHoursInstants {
		t.Run(at.Format("15h04m05s"), func(t *testing.T) {
			t.Parallel()
			testCalcFoldKeptHoursEqualTheWholeMetric(t, at)
		})
	}
}

// keptHoursInstants are the clock instants the kept-hours proof runs at: just
// after UTC midnight, early, mid-day, mid-afternoon, and just before the next
// midnight (#3299).
var keptHoursInstants = []time.Time{
	time.Date(2026, 11, 8, 0, 0, 30, 0, time.UTC),
	time.Date(2026, 11, 8, 0, 3, 0, 0, time.UTC),
	time.Date(2026, 11, 8, 2, 30, 0, 0, time.UTC),
	time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC),
	time.Date(2026, 11, 8, 14, 10, 0, 0, time.UTC),
	time.Date(2026, 11, 8, 23, 56, 0, 0, time.UTC),
	time.Date(2026, 11, 8, 23, 59, 30, 0, time.UTC),
}

func testCalcFoldKeptHoursEqualTheWholeMetric(t *testing.T, now time.Time) {
	r := newMetricFoldRigAt(t, now)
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
	// Warm, a read is the kept rows (a day each before the compacted mark's
	// day, an hour each after it) and the open tail's samples (one every 7
	// minutes here): no trend row, no raw sample of a closed hour. (Each read
	// drops the kept rows outside its own span, so the span is read once to
	// keep its periods, then again.)
	cold, _ := r.foldBoth("warming", rule, "avg", base, end)
	kr, wr := r.foldBoth("warm read", rule, "avg", base, end)
	var closed time.Time
	if err := r.conn.QueryRow(r.ctx, `select fold_closed_through from metric_trend_mark`).Scan(&closed); err != nil {
		t.Fatal(err)
	}
	// The first kept day starts at the first midnight at or after base: base
	// itself when it is a midnight (an instant within the hour after UTC
	// midnight puts it there), else the next one (#3299).
	ds, kd := base.Add(24*time.Hour-time.Nanosecond).Truncate(24*time.Hour), mark.Truncate(24*time.Hour)
	days := int64(kd.Sub(ds) / (24 * time.Hour))
	hours := int64(ds.Sub(base)/time.Hour) + int64(closed.Sub(kd)/time.Hour)
	if kr >= wr || kr > days+hours+10 {
		t.Errorf("a warm read read %d rows, the whole %d: want the %d kept days, %d kept hours and the tail", kr, wr, days, hours)
	}
	if n := int64(r.keptRows(rule)); n != days+hours {
		t.Errorf("%d kept rows, want %d days and %d hours", n, days, hours)
	}
	// Cold, a read is the trend rows and samples the whole read takes, and
	// no more: each run read once, never an hour at a time.
	trendRows := int64(count(t, r.conn, `select count(*) from metric_trend where hour >= '`+base.Format(time.RFC3339)+`'`))
	rawRows := int64(count(t, r.conn, `select count(*) from metric where ts >= '`+mark.Format(time.RFC3339)+`'`))
	t.Logf("10 days: warm %d rows (%d days, %d hours kept), cold %d, whole %d; %d trend rows, %d samples past the mark", kr, days, hours, cold, wr, trendRows, rawRows)
	if cold > trendRows+rawRows+10 {
		t.Errorf("a cold read read %d rows, want at most the %d trend rows and %d samples past the mark", cold, trendRows, rawRows)
	}
	check("warm")

	// Two late samples, each in a kept hour: one before the compacted mark
	// (the trend dirties it too), one after it (only the folds' mark does).
	early := foldSample{base.Add(2*24*time.Hour + 30*time.Minute + time.Second), 1000}
	recent := foldSample{now.Truncate(time.Hour).Add(-3*time.Hour + 20*time.Minute + time.Second), -777}
	if !recent.ts.After(mark) {
		t.Fatalf("the recent late sample %v is not past the compacted mark %v", recent.ts, mark)
	}
	// Every period kept first, so the early sample lands in a kept day and
	// the recent one in a kept hour.
	r.foldBoth("before the late samples", rule, "avg", base, end)
	if n := count(t, r.conn, `select count(*) from component_calc_rule_fold_hour where rule_id = '`+rule+`' and span_hours = 24
		and hour = '`+early.ts.Truncate(24*time.Hour).Format(time.RFC3339)+`'`); n != 1 {
		t.Fatalf("the early sample's day is not kept whole (%d rows)", n)
	}
	if n := count(t, r.conn, `select count(*) from component_calc_rule_fold_hour where rule_id = '`+rule+`' and span_hours = 1
		and hour = '`+recent.ts.Truncate(time.Hour).Format(time.RFC3339)+`'`); n != 1 {
		t.Fatalf("the recent sample's hour is not kept (%d rows)", n)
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
	// its span's whole days, the hours before its first midnight and the
	// hours past the compacted mark's day, and equals the whole.
	for k := 0; k < 6; k++ {
		from := base.Add(time.Duration(k)*97*time.Minute + 13*time.Minute)
		r.foldBoth("sliding", rule, "avg", from, end)
		if n, most := r.keptRows(rule), int(kd.Sub(from)/(24*time.Hour))+23+int(closed.Sub(kd)/time.Hour); n > most {
			t.Errorf("sliding from %v: %d kept rows, want at most %d", from, n, most)
		}
	}
	// A calendar window rolls over a day: the hours before it go.
	day := base.Add(3 * 24 * time.Hour)
	r.foldBoth("before the rollover", rule, "sum", day, end)
	r.foldBoth("after the rollover", rule, "sum", day.Add(24*time.Hour), end)
	if n := count(t, r.conn, `select count(*) from component_calc_rule_fold_hour where rule_id = '`+rule+`' and hour < '`+day.Add(24*time.Hour).Format(time.RFC3339)+`'`); n != 0 {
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
	// The busy day's 48 rollup rows are not read: the read takes the span's
	// rollup rows and the one carried in, not every row the series kept.
	if kr > 30 {
		t.Errorf("a six-day read of a steady series read %d rows, want the span's changes (at most 30): not its 144 hours, nor the busy day's rows", kr)
	}
	// The rollup read reports exactly the rows it took: the span's, and the
	// newest before it (the carry), none of the busy day's.
	var typeID string
	if err := r.conn.QueryRow(r.ctx, `select id::text from property_type where name = 'link-status'`).Scan(&typeID); err != nil {
		t.Fatal(err)
	}
	held, err := r.gw.PropertyStateHeld(r.ctx, "component", r.comp, typeID, "", window.Span{Start: base, End: end})
	if err != nil {
		t.Fatal(err)
	}
	want := count(t, r.conn, `select count(*) from property_state_trend t where t.component_id = '`+r.comp+`'
		and t.hour < '`+held.Through.Format(time.RFC3339)+`' and t.hour >= (select max(hour) from property_state_trend
			where component_id = '`+r.comp+`' and hour < '`+held.From.Format(time.RFC3339)+`')`)
	if want == 0 || held.Rows != int64(want) {
		t.Errorf("the rollup read over [%v, %v) reported %d rows, want the %d it took", held.From, held.Through, held.Rows, want)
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

	// The retention prune past every hour takes the hours; the generation,
	// needed by no kept hour now, goes once it is an hour old.
	if n, err := r.gw.PruneCalcFoldHours(r.ctx, time.Now().Add(time.Hour), 100000); err != nil || n == 0 {
		t.Fatalf("prune %d, %v", n, err)
	}
	if r.keptRows(rule) != 0 || count(t, r.conn, gens) != 1 {
		t.Fatalf("%d kept rows and %d generations after the prune, want none and the fresh one", r.keptRows(rule), count(t, r.conn, gens))
	}
	mustExec(t, r.conn, `update calc_fold_dirty set dirtied_at = now() - interval '2 hours'`)
	if _, err := r.gw.PruneCalcFoldHours(r.ctx, time.Now().Add(time.Hour), 100000); err != nil {
		t.Fatal(err)
	}
	if n := count(t, r.conn, gens); n != 0 {
		t.Fatalf("%d generations after the prune, want the old one gone", n)
	}

	// A rule write drops what the rule kept.
	r.refold()
	if r.keptRows(rule) == 0 {
		t.Fatal("no hour kept again")
	}
	in := []rules.CalcInput{{Alias: "x", Key: "fold-rtt", Lane: rules.LaneMetric, WindowExpr: "last_30d", Fold: "max"}}
	if _, err := r.gw.UpdateCalcRule(r.ctx, "", rules.OwnerComponent, "rtt-tick", storage.CalcRulePatch{ComponentRead: scope.Set{All: true}, Inputs: &in}, r.all); err != nil {
		t.Fatal(err)
	}
	if n := r.keptRows(rule); n != 0 {
		t.Fatalf("%d kept rows after the rule's write, want none", n)
	}
}

// keptRig is a metric fold rig with ten days of fold-rtt compacted, a rule
// folding it, the folds' marks moved, and every closed hour of [base, end)
// kept.
func keptRig(t *testing.T) (r *evalRig, rule string, base, end time.Time) {
	r = newMetricFoldRig(t)
	now := time.Now().UTC()
	base = now.Truncate(time.Hour).Add(-10 * 24 * time.Hour)
	var ss []foldSample
	for ts := base.Add(3 * time.Minute); ts.Before(now.Add(-2 * time.Hour)); ts = ts.Add(20 * time.Minute) {
		ss = append(ss, foldSample{ts, float64(ts.Minute()%11) - 3})
	}
	r.rtt(ss...)
	if _, err := r.gw.CompactMetricTrends(r.ctx, 1000, 30); err != nil {
		t.Fatal(err)
	}
	rule = r.keptRule("rtt-kept", "fold-rtt", rules.LaneMetric, "avg")
	r.advanceFoldMarks()
	end = now.Add(time.Minute)
	r.foldBoth("kept", rule, "sum", base, end)
	if r.keptRows(rule) == 0 {
		t.Fatal("no hour kept")
	}
	return r, rule, base, end
}

// TestCalcFoldKeptHourSeesALateSampleCommittedAfterASeriesDelete proves the
// hour's generation and the series' are compared apart: a late sample takes
// its generation and stays uncommitted while another instance's series is
// deleted whole (a newer generation, committed) and a fold keeps the hour
// without the sample. Once the sample commits, its generation, though older
// than the series', differs from what the fold kept, and the next fold reads
// it.
func TestCalcFoldKeptHourSeesALateSampleCommittedAfterASeriesDelete(t *testing.T) {
	t.Parallel()
	r, rule, base, end := keptRig(t)
	if err := r.gw.InsertMetricSamples(r.ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.comp,
		Key: "fold-rtt", Instance: "b", Value: 1, Source: "test", TS: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	late := base.Add(4*24*time.Hour + 30*time.Minute)
	err := r.gw.WriteMetricHeld(r.ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.comp,
		Key: "fold-rtt", Value: 5000, Source: "test", TS: late}}, func() {
		mustExec(t, r.conn, `delete from metric_series where instance = 'b'`)
		r.foldBoth("the late sample uncommitted", rule, "sum", base, end)
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, fold := range combinableFolds {
		r.foldBoth("the late sample committed", rule, fold, base, end)
	}
}

// TestCalcFoldKeptHourFollowsATrendRecompute proves a dirty trend hour the
// compaction takes without folding its samples again (its samples past raw
// retention: it keeps the trend it had) writes a fold generation, so a kept
// hour folded from the samples while the hour was dirty is folded again from
// the trend, as the whole read now reads it.
func TestCalcFoldKeptHourFollowsATrendRecompute(t *testing.T) {
	t.Parallel()
	r, rule, base, end := keptRig(t)
	r.rtt(foldSample{base.Add(2*24*time.Hour + 30*time.Minute), 5000})
	r.foldBoth("dirty, read from its samples", rule, "sum", base, end)
	if _, err := r.gw.CompactMetricTrends(r.ctx, 1000, 5); err != nil {
		t.Fatal(err)
	}
	if n := count(t, r.conn, `select count(*) from metric_trend_dirty`); n != 0 {
		t.Fatalf("%d dirty trend hours left, want the compaction to take them", n)
	}
	for _, fold := range combinableFolds {
		r.foldBoth("the dirty hour taken", rule, fold, base, end)
	}
}

// TestCalcFoldGenerationsGoWithTheirKeptHours proves a generation stays while
// a kept hour of its hour is left, however old, and goes once the span has
// moved past the hour: the generations are bounded by the kept hours, not by
// the retention window.
func TestCalcFoldGenerationsGoWithTheirKeptHours(t *testing.T) {
	t.Parallel()
	r, rule, base, end := keptRig(t)
	late := base.Add(2*24*time.Hour + 30*time.Minute)
	r.rtt(foldSample{late, 5000})
	r.foldBoth("the late hour kept again", rule, "sum", base, end)
	gens := `select count(*) from calc_fold_dirty`
	mustExec(t, r.conn, `update calc_fold_dirty set dirtied_at = now() - interval '2 hours'`)
	if _, err := r.gw.PruneCalcFoldHours(r.ctx, base.Add(-24*time.Hour), 100000); err != nil {
		t.Fatal(err)
	}
	if n := count(t, r.conn, gens); n != 1 {
		t.Fatalf("%d generations, want the one a kept hour still needs", n)
	}
	r.foldBoth("the span moved past the late hour", rule, "sum", late.Add(24*time.Hour), end)
	if _, err := r.gw.PruneCalcFoldHours(r.ctx, base.Add(-24*time.Hour), 100000); err != nil {
		t.Fatal(err)
	}
	if n := count(t, r.conn, gens); n != 0 {
		t.Fatalf("%d generations, want none once no kept hour needs it", n)
	}
}

// TestCalcFoldMarksWaitOutTheGrace proves the folds announce an hour closed
// only foldCloseGrace (5 minutes) after it ends, so a sample of the hour that
// just ended landing a few minutes late is on time and writes no generation.
func TestCalcFoldMarksWaitOutTheGrace(t *testing.T) {
	t.Parallel()
	r, _, _, _ := keptRig(t)
	// Moved again just before the check, so the hour the check computes is
	// the one the move saw, whichever side of an hh:05 boundary the rig ran.
	r.advanceFoldMarks()
	var ok bool
	if err := r.conn.QueryRow(r.ctx, `select fold_announced_through = date_bin('1 hour', now() - interval '5 minutes', timestamptz '2000-01-01 00:00:00+00')
		and fold_closed_through = fold_announced_through from metric_trend_mark`).Scan(&ok); err != nil || !ok {
		t.Fatalf("fold marks not at the last hour ended 5 minutes ago (%v)", err)
	}
	r.rtt(foldSample{time.Now().UTC().Add(-4 * time.Minute), 1})
	if n := count(t, r.conn, `select count(*) from calc_fold_dirty`); n != 0 {
		t.Fatalf("%d generations after a sample 4 minutes old, want none", n)
	}
}

// TestCalcFoldMarkBacksOffAfterADrainTimeout proves a fold mark move whose
// drain times out on a long metric insert is not tried again on the next
// tick: the first pass waits out the drain's bound and serves on, the second
// does not queue behind the insert again, and the closed mark stays.
func TestCalcFoldMarkBacksOffAfterADrainTimeout(t *testing.T) {
	t.Parallel()
	r := newMetricFoldRig(t)
	r.rtt(foldSample{time.Now().UTC().Add(-3 * time.Hour), 1})
	if _, err := r.gw.CompactMetricTrends(r.ctx, 1000, 30); err != nil {
		t.Fatal(err)
	}
	var second time.Duration
	err := r.gw.WriteMetricHeld(r.ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.comp,
		Key: "fold-rtt", Value: 2, Source: "test", TS: time.Now()}}, func() {
		r.drain()
		began := time.Now()
		r.drain()
		second = time.Since(began)
	})
	if err != nil {
		t.Fatal(err)
	}
	if second > 2*time.Second {
		t.Errorf("the pass after a timed-out drain took %v, want it not to wait on the insert again", second)
	}
	var moved bool
	if err := r.conn.QueryRow(r.ctx, `select fold_closed_through > '-infinity' from metric_trend_mark`).Scan(&moved); err != nil || moved {
		t.Fatalf("closed mark moved %v (%v), want it held while the drain could not finish", moved, err)
	}
}

// planNodes walks an EXPLAIN (FORMAT JSON) plan, calling visit on each node.
func planNodes(t *testing.T, raw []byte, visit func(n map[string]any)) {
	t.Helper()
	var plans []struct{ Plan map[string]any }
	if err := json.Unmarshal(raw, &plans); err != nil {
		t.Fatal(err)
	}
	var walk func(n map[string]any)
	walk = func(n map[string]any) {
		visit(n)
		kids, _ := n["Plans"].([]any)
		for _, k := range kids {
			if m, ok := k.(map[string]any); ok {
				walk(m)
			}
		}
	}
	walk(plans[0].Plan)
}

// foldWriteBuffers bounds what keeping one period costs the fill statement
// in buffers: its row, its key's and indexes' entries and its foreign key
// checks.
const foldWriteBuffers = 20

// TestCalcFoldColdFillReadsEachRunOnce proves a cold fold fills its kept
// periods with one read of each run of them (the run's trend rows and one
// grouped read of its samples): the fill's read is at most twice the whole
// read of the same hours, and the whole fill statement adds no more than its
// writes. Its plan reads the trends once a run and meets the periods to
// their hours on an equality, never a range test of every hour against
// every period. Read an hour at a time, the read is many times the whole.
func TestCalcFoldColdFillReadsEachRunOnce(t *testing.T) {
	t.Parallel()
	r, rule, base, end := keptRig(t)
	c, err := r.gw.ExplainColdFold(r.ctx, rule, 0, "component", r.comp, base, end, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("cold: read %v buffers, fill %v, whole %v; %d periods in %d runs", c.Read, c.Fill, c.Whole, c.Written, c.Runs)
	if c.Whole == 0 || c.Read > 2*c.Whole {
		t.Errorf("a cold fill read %v buffers, the whole read %v: want at most twice", c.Read, c.Whole)
	}
	if most := c.Read + float64(foldWriteBuffers*c.Written); c.Fill > most {
		t.Errorf("the fill statement took %v buffers, want at most its read and %d a period kept (%v)", c.Fill, foldWriteBuffers, most)
	}
	planNodes(t, c.Plan, func(n map[string]any) {
		if f, _ := n["Join Filter"].(string); strings.Contains(f, ".hr >=") {
			t.Errorf("the fill meets its periods by a join filter: %s", f)
		}
		if n["Relation Name"] == "metric_trend" {
			if loops, _ := n["Actual Loops"].(float64); int(loops) > c.Runs {
				t.Errorf("the fill read the trends %v times, want once a run (%d)", loops, c.Runs)
			}
		}
	})
	h, err := r.gw.ExplainColdFold(r.ctx, rule, 0, "component", r.comp, base, end, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("an hour at a time: read %v buffers", h.Read)
	if h.Read <= 2*c.Whole {
		t.Errorf("an hour at a time read %v buffers, the whole read %v: the check no longer tells the shapes apart", h.Read, c.Whole)
	}
}

// TestCalcFoldDirtyHourReadsItsOwnSamples proves a dirty trend hour pending
// its recompute sends that hour alone to the samples: a cold fill reads the
// run's trend rows, the dirty hour's samples and the samples past the
// compacted mark, not every sample after the dirty hour, and the kept rows
// equal the whole read.
func TestCalcFoldDirtyHourReadsItsOwnSamples(t *testing.T) {
	t.Parallel()
	r, rule, base, end := keptRig(t)
	dirty := base.Add(2*24*time.Hour + 30*time.Minute)
	r.rtt(foldSample{dirty, 5000})
	_, mark, _, err := r.gw.MetricTrendMarks(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, r.conn, `delete from component_calc_rule_fold_hour`)
	got, _ := r.foldBoth("a dirty hour pending, cold", rule, "sum", base, end)
	at := func(t time.Time) string { return "'" + t.Format(time.RFC3339) + "'" }
	trendRows := count(t, r.conn, `select count(*) from metric_trend where hour >= `+at(base))
	inDirty := count(t, r.conn, `select count(*) from metric where ts >= `+at(dirty.Truncate(time.Hour))+` and ts < `+at(dirty.Truncate(time.Hour).Add(time.Hour)))
	pastMark := count(t, r.conn, `select count(*) from metric where ts >= `+at(mark))
	if most := int64(trendRows + inDirty + pastMark + 10); got > most {
		t.Errorf("a cold fill with a dirty hour pending read %d rows, want at most %d: the trend rows, the dirty hour's %d samples and the %d past the mark",
			got, most, inDirty, pastMark)
	}
	for _, fold := range combinableFolds {
		r.foldBoth("a dirty hour pending, warm", rule, fold, base, end)
	}
}

// TestCalcDrainReportsItsFoldsWhenItEndsEarly proves a drain that ends on an
// error (its pass's deadline, here a cancel after the first mark) reports
// the folds it computed before it ended.
func TestCalcDrainReportsItsFoldsWhenItEndsEarly(t *testing.T) {
	t.Parallel()
	r := newMetricFoldRig(t)
	r.rtt(foldSample{time.Now().UTC().Add(-3 * time.Hour), 1})
	second, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: "second"}, r.all, r.all, r.all, r.all, r.all)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.gw.InsertMetricSamples(r.ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "component",
		OwnerID: second.ID, Key: "fold-rtt", Value: 2, Source: "test", TS: time.Now().Add(-time.Hour)}}); err != nil {
		t.Fatal(err)
	}
	r.keptRule("rtt-two", "fold-rtt", rules.LaneMetric, "sum")
	ctx, cancel := context.WithCancel(r.ctx)
	defer cancel()
	taken := 0
	r.gw.SetCalcServeHook(func(stage string) error {
		if stage == "taken" {
			if taken++; taken == 2 {
				cancel()
			}
		}
		return nil
	})
	defer r.gw.SetCalcServeHook(nil)
	d, err := r.gw.DrainCalcPending(ctx, 100)
	if err == nil {
		t.Fatal("the drain ended cleanly, want it cut short")
	}
	if d.Folds.Folds < 1 {
		t.Fatalf("a drain cut short reported %+v, want the fold it computed", d.Folds)
	}
}
