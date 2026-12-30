package storage_test

import (
	"math"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// A rule that folds a value over time reads the component a platform's link
// says the value is about, from the link's start to its end (#3839).

// foldRules gives codec-1 and codec-2 a calc rule on the time the power state
// was on and one on the middle participant count, over the last seven days, and
// returns a read of what each has said.
func (r *startRig) foldRules() (value func(rule, component string) (float64, bool)) {
	r.t.Helper()
	for _, c := range []struct {
		out, key, fold string
		typ            string
	}{
		{"on-share", "power-state", `time_in_state("on")`, "float"},
		{"middle-count", "participant-count", `p50`, "float"},
	} {
		_, err := r.gw.CreateMetricType(r.ctx, "", storage.MetricTypeSpec{Name: c.out, DataType: c.typ})
		r.must(err)
		rule, err := r.gw.CreateCalcRule(r.ctx, "", storage.CalcRuleSpec{ComponentRead: all, Name: c.out, OwnerKind: rules.OwnerComponent,
			Inputs: []rules.CalcInput{{Alias: "n", Key: c.key, WindowExpr: "last_7d", Fold: c.fold}}, Reduce: rules.CalcReduce{Expr: "n"}, OutputKey: c.out}, all)
		r.must(err)
		for _, on := range []string{"codec-1", "codec-2"} {
			_, err := r.gw.BindCalcRuleUnfit(r.ctx, "component", rule.Name, storage.CalcRulePoint{Component: on}, storage.CalcRuleOverrides{})
			r.must(err)
		}
	}
	return func(rule, component string) (float64, bool) {
		r.t.Helper()
		var v *float64
		r.must(r.conn.QueryRow(r.ctx, `select (select m.value from metric m where m.series_id = s.id order by m.ts desc limit 1)
			from (select 1) x left join metric_series s on s.provenance = 'calculated' and s.component_id = $1
			and s.metric_type_id = (select id from metric_type where name = $2)`, r.ids[component], rule).Scan(&v))
		if v == nil {
			return 0, false
		}
		return *v, true
	}
}

// codec-1 gets all it knows through the platform's link and nowhere else. The
// record said its state and its count before the link, while it was linked, and
// after it ended. Only what was said in the link counts.
func TestAFoldReadsAComponentThroughItsLinkAndNoFurther(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	read := r.foldRules()
	r.sends("cloud", sent{"d1", "off", 1000, r.hour(0)}, sent{"d1", "off", 1000, r.hour(0.5)})
	r.day(2)
	r.hand("d1", "codec-1")
	for _, s := range []sent{{"d1", "on", 10, r.hour(2.1)}, {"d1", "off", 20, r.hour(2.5)}, {"d1", "on", 30, r.hour(2.8)}} {
		r.clock(s.at)
		r.sends("cloud", s)
	}
	r.clock(r.hour(4))
	r.end("d1", "codec-1")
	r.clock(r.hour(4.2))
	r.sends("cloud", sent{"d1", "off", 2000, r.hour(4.2)})
	r.day(5)
	r.looks()
	// Seen from day 5, the state the link began with held from its start. It was on
	// from 2.1 to 2.5 and from 2.8 on, to the read's end: 2.6 of 3 days.
	if got, ok := read("on-share", "codec-1"); !ok || math.Abs(got-2.6/3) > 1e-6 {
		t.Errorf("time on is %v (%v), want %v", got, ok, 2.6/3)
	}
	if got, ok := read("middle-count", "codec-1"); !ok || got != 20 {
		t.Errorf("the middle count is %v (%v), want 20 of 10, 20 and 30", got, ok)
	}
	if got, ok := read("on-share", "codec-2"); ok {
		t.Errorf("codec-2, never linked, has time on %v", got)
	}
}

// clock stops the database's clock at a time.
func (r *startRig) clock(at time.Time) {
	r.t.Helper()
	storagetest.StopClock(r.t, r.dsn, at)
	r.stopped = at
}
