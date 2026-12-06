package storage_test

import (
	"errors"
	"math"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// Metric folds over a window (#3170, epic #3103): the combinable folds read
// the hourly trends for the span's whole compacted hours and the samples for
// the rest, and equal the same fold over the samples; the percentiles and
// time_above read the samples alone.

// foldSample is one planted sample of fold-rtt, in the order it landed.
type foldSample struct {
	ts time.Time
	v  float64
}

// newMetricFoldRig is a fold rig with a float metric to fold (fold-rtt).
func newMetricFoldRig(t *testing.T) *evalRig { return newMetricFoldRigAt(t, time.Time{}) }

func newMetricFoldRigAt(t *testing.T, at time.Time) *evalRig {
	r := newFoldRigAt(t, at)
	if _, err := r.gw.CreateMetricType(r.ctx, "", storage.MetricTypeSpec{Name: "fold-rtt", DataType: "float"}); err != nil {
		t.Fatal(err)
	}
	return r
}

// rtt lands samples of fold-rtt on the component through the ingest, in
// order, one batch each so two at one instant land in the order given.
func (r *evalRig) rtt(ss ...foldSample) {
	r.t.Helper()
	for _, s := range ss {
		if err := r.gw.InsertMetricSamples(r.ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.comp,
			Key: "fold-rtt", Value: s.v, Source: "test", TS: s.ts}}); err != nil {
			r.t.Fatal(err)
		}
	}
}

// rawFold is a fold over the samples in [from, to): the answer a fold read
// must give. Samples are in landing order; one instant's first is the one
// that landed first, its last the one that landed last. ok false for no
// sample (or, for rate, one instant).
func rawFold(ss []foldSample, fold string, from, to time.Time) (float64, bool) {
	var in []foldSample
	for _, s := range ss {
		if !s.ts.Before(from) && s.ts.Before(to) {
			in = append(in, s)
		}
	}
	sort.SliceStable(in, func(i, j int) bool { return in[i].ts.Before(in[j].ts) })
	if len(in) == 0 {
		return 0, false
	}
	first, last := in[0], in[len(in)-1]
	var sum float64
	lo, hi := math.Inf(1), math.Inf(-1)
	for _, s := range in {
		sum += s.v
		lo, hi = math.Min(lo, s.v), math.Max(hi, s.v)
	}
	switch fold {
	case "avg":
		return sum / float64(len(in)), true
	case "sum":
		return sum, true
	case "count":
		return float64(len(in)), true
	case "min":
		return lo, true
	case "max":
		return hi, true
	case "first":
		return first.v, true
	case "last":
		return last.v, true
	case "rate":
		secs := last.ts.Sub(first.ts).Seconds()
		if secs <= 0 {
			return 0, false
		}
		return (last.v - first.v) / secs, true
	}
	panic(fold)
}

var combinableFolds = []string{"avg", "sum", "count", "min", "max", "first", "last", "rate"}

// sameFold is whether a fold's number equals the raw samples', exactly for
// what picks a sample or counts them, and to the order sums were added in for
// what sums them.
func sameFold(fold string, got, want float64) bool {
	switch fold {
	case "avg", "sum", "rate":
		return got == want || math.Abs(got-want) <= 1e-9*math.Max(math.Abs(got), math.Abs(want))
	}
	return got == want
}

// checkFolds fails the test where a combinable fold over [from, to) differs
// from the same fold over the samples.
func (r *evalRig) checkFolds(when string, ss []foldSample, from, to time.Time) {
	r.t.Helper()
	r.checkFoldsReadFrom(when, ss, from, from, to)
}

// checkFoldsReadFrom is checkFolds over a span whose read starts at readFrom
// (the old edge's hour, read whole from its trend once its samples are past
// raw retention): each fold equals the fold over the samples in
// [readFrom, to), and the coverage starts no earlier than readFrom.
func (r *evalRig) checkFoldsReadFrom(when string, ss []foldSample, from, readFrom, to time.Time) {
	r.t.Helper()
	for _, fold := range combinableFolds {
		got, ok, covered, err := r.gw.FoldMetricOver(r.ctx, r.comp, "fold-rtt", "", fold, from, to)
		if err != nil {
			r.t.Fatalf("%s: %s: %v", when, fold, err)
		}
		if readFrom.Before(from) && ok && !covered.Equal(readFrom) {
			r.t.Errorf("%s: %s covered from %v, want the edge hour's start %v", when, fold, covered, readFrom)
		}
		from := readFrom
		want, wantOK := rawFold(ss, fold, from, to)
		if ok != wantOK || (ok && !sameFold(fold, got, want)) {
			r.t.Errorf("%s: %s over [%s, %s) = %v (ok %v), want %v (ok %v) as over the samples", when, fold,
				from.Format(time.RFC3339), to.Format(time.RFC3339), got, ok, want, wantOK)
		}
		if ok && covered.Before(from) {
			r.t.Errorf("%s: %s covered from %v, before the span's start %v", when, fold, covered, from)
		}
	}
}

// TestCalcFoldMetricCombinableEqualsTheSamples proves every combinable fold
// over a span of compacted and raw hours equals the same fold over the raw
// samples (#3170): spans with partial edge hours, whole compacted hours, the
// hours past the compacted mark, a late sample in a closed hour (read from
// the samples until its hour is recomputed), and, with the raw rows of every
// compacted hour purged after compaction (a window past raw retention), the
// trends alone. Two samples at one instant at each end: the first landed is
// the first, the last landed the last. A rule folding avg over last_30d on
// the calc tick then reads the trends too.
func TestCalcFoldMetricCombinableEqualsTheSamples(t *testing.T) {
	t.Parallel()
	r := newMetricFoldRig(t)
	now := time.Now().UTC()
	base := now.Truncate(time.Hour).Add(-10 * 24 * time.Hour)
	var ss []foldSample
	ss = append(ss, foldSample{base.Add(2 * time.Minute), 7})
	for i := 0; ; i++ {
		ts := base.Add(2*time.Minute + time.Duration(i)*7*time.Minute + time.Duration(i%5)*11*time.Second)
		if !ts.Before(now.Add(-2 * time.Minute)) {
			break
		}
		ss = append(ss, foldSample{ts, float64((i*37)%101) - 50 + 0.25*float64(i%4)})
	}
	lastTS := ss[len(ss)-1].ts
	ss = append(ss, foldSample{lastTS, 333})
	r.rtt(ss...)
	if c, err := r.gw.CompactMetricTrends(r.ctx, 1000, 30); err != nil || c.Hours == 0 {
		t.Fatalf("compaction %+v, %v; want hours closed", c, err)
	}
	_, mark, _, err := r.gw.MetricTrendMarks(r.ctx)
	if err != nil || !mark.After(base.Add(8*24*time.Hour)) {
		t.Fatalf("compacted through %v (%v), want past the eighth day", mark, err)
	}
	end := now.Add(time.Minute)
	edges := map[string][2]time.Time{
		"a mid-hour start to now":        {base.Add(3*time.Hour + 17*time.Minute + 5*time.Second), end},
		"both edges mid-hour, compacted": {base.Add(26*time.Hour + 3*time.Minute), base.Add(5*24*time.Hour + 7*time.Hour + 41*time.Minute)},
		"whole hours to now":             {base, end},
		"inside one hour":                {base.Add(30*time.Hour + 5*time.Minute), base.Add(30*time.Hour + 50*time.Minute)},
		"past the mark only":             {mark.Add(10 * time.Minute), end},
		"before any sample":              {base.Add(-5 * time.Hour), base},
	}
	for name, s := range edges {
		r.checkFolds("compacted, raw kept: "+name, ss, s[0], s[1])
	}

	// A late sample in a closed hour: that hour alone reads from the samples
	// until the recompute folds it again; the hours around it read their
	// trends.
	late := foldSample{base.Add(2*24*time.Hour + 30*time.Minute + 1*time.Second), 1000}
	r.rtt(late)
	ss = append(ss, late)
	for name, s := range edges {
		r.checkFolds("a late sample, not yet recomputed: "+name, ss, s[0], s[1])
	}
	if c, err := r.gw.CompactMetricTrends(r.ctx, 1000, 30); err != nil || c.Recomputed != 1 {
		t.Fatalf("second compaction %+v, %v; want the late hour recomputed", c, err)
	}

	// Past raw retention: the raw rows of every compacted hour are gone, and
	// whole-hour spans fold from the trends alone, exactly.
	mustExec(t, r.conn, `delete from metric where ts < $1 and series_id in (select id from metric_series
		where metric_type_id = (select id from metric_type where name = 'fold-rtt'))`, mark)
	for name, s := range map[string][2]time.Time{
		"whole hours to now":       {base, end},
		"whole compacted hours":    {base.Add(48 * time.Hour), base.Add(5 * 24 * time.Hour)},
		"the late hour alone":      {late.ts.Truncate(time.Hour), late.ts.Truncate(time.Hour).Add(time.Hour)},
		"from a whole hour to now": {mark.Add(-6 * time.Hour), end},
	} {
		r.checkFolds("raw purged: "+name, ss, s[0], s[1])
	}

	// A late sample (a spool replay) lands in an hour whose other samples are
	// purged, and its hour then falls past raw retention before the recompute
	// folds it: the recompute will keep the hour's trend (its samples are not
	// all there), so the read takes the trend too, not the lone sample, and
	// the fold is the samples' without the replayed one.
	stray := foldSample{base.Add(3*24*time.Hour + 30*time.Minute + time.Second), 9000}
	r.rtt(stray)

	// The old edge past raw retention: a span starting inside an hour whose
	// samples are past it reads that hour whole from its trend, so the fold
	// is the samples' from that hour's start, and the coverage says so.
	if _, err := r.gw.UpsertSettingBinding(r.ctx, "", "platform", "retention", map[string]any{"metric_days": 5}, nil); err != nil {
		t.Fatal(err)
	}
	for name, s := range map[string][2]time.Time{
		"a mid-hour start to now":             {base.Add(3*time.Hour + 17*time.Minute + 5*time.Second), end},
		"a mid-hour start, compacted":         {base.Add(26*time.Hour + 3*time.Minute), base.Add(5 * 24 * time.Hour)},
		"a start just after the first sample": {base.Add(2*time.Minute + time.Second), end},
	} {
		r.checkFoldsReadFrom("raw past retention: "+name, ss, s[0], s[0].Truncate(time.Hour), s[1])
	}
	for name, s := range map[string][2]time.Time{
		"whole hours to now":     {base, end},
		"the stray's hour alone": {stray.ts.Truncate(time.Hour), stray.ts.Truncate(time.Hour).Add(time.Hour)},
	} {
		r.checkFolds("a dirty hour past raw retention, not yet recomputed: "+name, ss, s[0], s[1])
	}

	// On the calc tick: avg over last_30d, from the trends and the recent
	// samples, its coverage from the first sample.
	spec := storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "rtt-month-avg", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "rtt", Key: "fold-rtt", WindowExpr: "last_30d", Fold: "avg"}},
		Reduce: rules.CalcReduce{Expr: "rtt"}, OutputKey: "availability"}
	rule, err := r.create(spec)
	if err != nil {
		t.Fatal(err)
	}
	if in := rule.Inputs[0]; in.WindowExpr != "last_30d" || in.Fold != "avg" {
		t.Fatalf("stored input %+v, want last_30d and avg", in)
	}
	r.drain()
	st := r.foldState("rtt-month-avg", r.comp)
	want, _ := rawFold(ss, "avg", base.Add(-time.Hour), end)
	if !st.hasValue || !sameFold("avg", st.value, want) {
		t.Fatalf("avg over last_30d %v (%+v), want %v", st.value, st, want)
	}
	if st.from == nil || !st.from.Equal(ss[0].ts) || st.start == nil || st.through == nil {
		t.Fatalf("span %+v, want coverage from the first sample %v", st, ss[0].ts)
	}
}

// TestCalcFoldMetricRawOnly proves the percentiles and time_above over fixed
// samples (#3170): p50, p95 and p99 interpolate between the two nearest of
// the span's samples (percentile_cont); time_above counts each sample's
// value until the next, the last until the span's end, and the value carried
// in from before the span from its start, so coverage starts there. A span
// with no sample in or carried into it is missing.
func TestCalcFoldMetricRawOnly(t *testing.T) {
	t.Parallel()
	r := newMetricFoldRig(t)
	base := time.Now().UTC().Truncate(time.Hour).Add(-5 * time.Hour)
	m := func(d time.Duration) time.Time { return base.Add(d * time.Minute) }
	r.rtt(foldSample{m(-30), 90}, foldSample{m(10), 50}, foldSample{m(40), 85}, foldSample{m(70), 85},
		foldSample{m(100), 20}, foldSample{m(130), 95})
	from, to := base, m(150)
	for fold, want := range map[string]float64{
		"p50":            85,
		"p95":            93,
		"p99":            94.6,
		"time_above(80)": 600 + 3600 + 1200,
		"time_above(90)": 1200,
		"time_above(99)": 0,
	} {
		got, ok, covered, err := r.gw.FoldMetricOver(r.ctx, r.comp, "fold-rtt", "", fold, from, to)
		if err != nil || !ok || math.Abs(got-want) > 1e-9 {
			t.Errorf("%s = %v (ok %v, %v), want %v", fold, got, ok, err, want)
		}
		wantFrom := m(10)
		if strings.HasPrefix(fold, "time_above") {
			wantFrom = base // the carried 90
		}
		if ok && !covered.Equal(wantFrom) {
			t.Errorf("%s covered from %v, want %v", fold, covered, wantFrom)
		}
	}
	// No sample in the span or in the day before it.
	for _, fold := range []string{"p95", "time_above(80)"} {
		if _, ok, _, err := r.gw.FoldMetricOver(r.ctx, r.comp, "fold-rtt", "", fold, base.Add(-72*time.Hour), base.Add(-48*time.Hour)); err != nil || ok {
			t.Errorf("%s over an empty span: ok %v, %v; want missing", fold, ok, err)
		}
	}
	// A span starting on a sample takes it, not the one before, from the start.
	if got, ok, covered, err := r.gw.FoldMetricOver(r.ctx, r.comp, "fold-rtt", "", "time_above(80)", m(40), m(100)); err != nil || !ok ||
		got != 3600 || !covered.Equal(m(40)) {
		t.Errorf("time_above(80) from a sample: %v from %v (%v), want 3600 from %v", got, covered, err, m(40))
	}
}

// TestCalcFoldMetricTierRefusal proves a metric fold is refused at write only
// when its window reaches past its tier (#3170), naming the fold and the
// limit: a percentile or time_above reaches as far as the samples are kept
// (retention.metric_days, or the type's own retention_days); a combinable
// fold as far as the hourly trends (retention.trend_days), unless its key is
// a calc rule's output, whose calculated series has no trends.
func TestCalcFoldMetricTierRefusal(t *testing.T) {
	t.Parallel()
	r := newMetricFoldRig(t)
	off := new(bool)
	spec := func(name, win, fold, key string) storage.CalcRuleSpec {
		return storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: name, OwnerKind: rules.OwnerComponent, Enabled: off,
			Inputs: []rules.CalcInput{{Alias: "x", Key: key, WindowExpr: win, Fold: fold}},
			Reduce: rules.CalcReduce{Expr: "x"}, OutputKey: "availability"}
	}
	refused := func(s storage.CalcRuleSpec, says string) {
		t.Helper()
		_, err := r.create(s)
		var ce *rules.CalcError
		if !errors.Is(err, storage.ErrCalcRuleInvalid) || !errors.As(err, &ce) || ce.Field != "inputs[0].window" || !strings.Contains(err.Error(), says) {
			t.Errorf("%s: %v, want a refusal on inputs[0].window saying %q", s.Name, err, says)
		}
	}
	admitted := func(s storage.CalcRuleSpec) {
		t.Helper()
		if _, err := r.create(s); err != nil {
			t.Errorf("%s: %v, want it admitted", s.Name, err)
		}
	}
	refused(spec("p95-month", "last_30d", "p95", "fold-rtt"), "p95 over last_30d reaches 30 days; metric samples are kept 14 days (retention.metric_days)")
	refused(spec("above-month", "month", "time_above(80)", "fold-rtt"), "time_above over month reaches 32 days; metric samples are kept 14 days (retention.metric_days)")
	admitted(spec("p95-fortnight", "last_14d", "p95", "fold-rtt"))
	admitted(spec("avg-month", "last_30d", "avg", "fold-rtt"))
	admitted(spec("max-year", "year", "max", "fold-rtt"))
	refused(spec("avg-2y", "previous(year)", "avg", "fold-rtt"), "avg over previous(year) reaches 733 days; hourly metric trends are kept 730 days (retention.trend_days)")

	days := 60
	if _, err := r.gw.SetMetricTypeRetention(r.ctx, "", "fold-rtt", &days); err != nil {
		t.Fatal(err)
	}
	admitted(spec("p95-month-kept", "last_30d", "p95", "fold-rtt"))
	refused(spec("p95-quarter", "quarter", "p95", "fold-rtt"), "kept 60 days (the metric type fold-rtt's retention_days)")

	// availability is a calc rule's output: calculated, no trends.
	refused(spec("avg-calculated", "last_30d", "avg", "availability"), "kept 14 days (retention.metric_days)")
	admitted(spec("avg-calculated-week", "last_7d", "avg", "availability"))
}

// TestCalcFoldMetricRefusedOnTheWrongLane proves a metric fold on a property
// key is refused on its fold field (#3170), as time_in_state on a metric is.
func TestCalcFoldMetricRefusedOnTheWrongLane(t *testing.T) {
	t.Parallel()
	r := newMetricFoldRig(t)
	for _, fold := range []string{"avg", "p95", "time_above(1)"} {
		s := foldSpec("on-property", "month", "avail")
		s.Inputs[0].Fold = fold
		_, err := r.create(s)
		var ce *rules.CalcError
		if !errors.Is(err, storage.ErrCalcRuleInvalid) || !errors.As(err, &ce) || ce.Field != "inputs[0].fold" ||
			!strings.Contains(err.Error(), "folds a metric key, not a property key") {
			t.Errorf("%s on a property: %v, want a refusal on inputs[0].fold", fold, err)
		}
	}
	s := foldSpec("tis-on-metric", "month", "avail")
	s.Inputs[0].Key = "fold-rtt"
	if _, err := r.create(s); err == nil || !strings.Contains(err.Error(), "time_in_state folds a property key, not a metric key") {
		t.Errorf("time_in_state on a metric: %v, want a refusal", err)
	}
}

// TestCalcFoldMetricTierCheckedAtCompute proves a metric fold whose window
// comes to reach past its tier after the rule was written is refused where it
// computes (#3170): with retention.metric_days lowered under p95 over
// last_14d, and retention.trend_days under avg over last_30d, each owner's
// state carries the error naming the fold and the new limit.
func TestCalcFoldMetricTierCheckedAtCompute(t *testing.T) {
	t.Parallel()
	r := newMetricFoldRig(t)
	r.rtt(foldSample{time.Now().Add(-time.Hour), 5}, foldSample{time.Now().Add(-time.Minute), 7})
	p95 := storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "rtt-p95", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "x", Key: "fold-rtt", WindowExpr: "last_14d", Fold: "p95"}},
		Reduce: rules.CalcReduce{Expr: "x"}, OutputKey: "availability"}
	avg := p95
	avg.Name, avg.OutputKey = "rtt-avg", "temp-twice"
	avg.Inputs = []rules.CalcInput{{Alias: "x", Key: "fold-rtt", WindowExpr: "last_30d", Fold: "avg"}}
	for _, s := range []storage.CalcRuleSpec{p95, avg} {
		if _, err := r.create(s); err != nil {
			t.Fatalf("%s: %v", s.Name, err)
		}
	}
	r.drain()
	if got := r.calculated("availability"); len(got) != 1 {
		t.Fatalf("availability rows %v, want one before retention is lowered", got)
	}
	if _, err := r.gw.UpsertSettingBinding(r.ctx, "", "platform", "retention", map[string]any{"metric_days": 7, "trend_days": 20}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := r.conn.Exec(r.ctx, `update component_calc_rule_state set window_due_at = now() - interval '1 second', computed_at = now() - interval '2 seconds'`); err != nil {
		t.Fatal(err)
	}
	r.drain()
	for rule, says := range map[string]string{
		"rtt-p95": "p95 over last_14d reaches 14 days; metric samples are kept 7 days (retention.metric_days)",
		"rtt-avg": "avg over last_30d reaches 30 days; hourly metric trends are kept 20 days (retention.trend_days)",
	} {
		got := scalar(t, r.conn, `select s.error || ' | ' || (s.value is null)::text from component_calc_rule_state s join component_calc_rule c on c.id = s.rule_id
			where c.name = '`+rule+`'`)
		if !strings.Contains(got, says) || !strings.HasSuffix(got, "| true") {
			t.Errorf("%s state %q, want the fold refused at compute saying %q, and no value", rule, got, says)
		}
	}
	if got := r.calculated("availability"); len(got) != 1 {
		t.Fatalf("availability rows %v, want still one: a refused fold writes nothing", got)
	}
}
