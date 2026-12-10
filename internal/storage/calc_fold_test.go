package storage_test

import (
	"errors"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/window"
)

// foldRig is an eval rig with a text property to fold (link-status) and a
// metric to write the share to (availability).
func newFoldRig(t *testing.T) *evalRig { return newFoldRigAt(t, time.Time{}) }

func newFoldRigAt(t *testing.T, at time.Time) *evalRig {
	r := newEvalRigAt(t, at)
	if _, err := r.gw.CreatePropertyType(r.ctx, "", storage.PropertyTypeSpec{Name: "link-status", DataType: "string"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.CreateMetricType(r.ctx, "", storage.MetricTypeSpec{Name: "availability", DataType: "float"}); err != nil {
		t.Fatal(err)
	}
	return r
}

// statusAt writes link-status on a component at ts, observed.
func (r *evalRig) statusAt(comp, v string, ts time.Time) {
	r.t.Helper()
	if err := r.gw.InsertPropertySamples(r.ctx, storage.PushWriter(), []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: comp,
		Key: "link-status", Value: v, Source: "test", TS: ts}}); err != nil {
		r.t.Fatal(err)
	}
}

func foldSpec(name, win, expr string) storage.CalcRuleSpec {
	return storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: name, OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "avail", Key: "link-status", WindowExpr: win, Fold: `time_in_state("healthy")`}},
		Reduce: rules.CalcReduce{Expr: expr}, OutputKey: "availability"}
}

// foldState is one owner's state of a rule, as stored.
type foldState struct {
	value                     float64
	hasValue                  bool
	missing                   string
	start, end, from, through *time.Time
	computedAt, due           time.Time
}

func (r *evalRig) foldState(rule, comp string) foldState {
	r.t.Helper()
	var s foldState
	var value *string
	var due *time.Time
	if err := r.conn.QueryRow(r.ctx, `select s.value::text, s.missing::text, s.window_start, s.window_end, s.covered_from, s.covered_through,
			s.computed_at, s.window_due_at
		from component_calc_rule_state s join component_calc_rule c on c.id = s.rule_id where c.name = $1 and s.component_id = $2`, rule, comp).
		Scan(&value, &s.missing, &s.start, &s.end, &s.from, &s.through, &s.computedAt, &due); err != nil {
		r.t.Fatal(err)
	}
	if value != nil {
		f, err := strconv.ParseFloat(*value, 64)
		if err != nil {
			r.t.Fatal(err)
		}
		s.value, s.hasValue = f, true
	}
	if due != nil {
		s.due = *due
	}
	return s
}

func nearShare(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

// TestCalcFoldTimeInStateExactShare proves time_in_state over a window is the
// exact share of the span the property held the value, over its transitions
// and the value carried into the span (#3168): over yesterday (UTC), down
// carried in from the day before, healthy 06:00 to 18:00 and 23:30 to
// midnight, is 12.5 of 24 hours. The state carries the resolved span, and
// the covered span is the whole of it (a value was carried in).
func TestCalcFoldTimeInStateExactShare(t *testing.T) {
	t.Parallel()
	r := newFoldRig(t)
	today := time.Now().UTC().Truncate(24 * time.Hour)
	yesterday := today.Add(-24 * time.Hour)
	r.statusAt(r.comp, "down", yesterday.Add(-time.Hour))
	r.statusAt(r.comp, "healthy", yesterday.Add(6*time.Hour))
	r.statusAt(r.comp, "down", yesterday.Add(18*time.Hour))
	r.statusAt(r.comp, "healthy", yesterday.Add(23*time.Hour+30*time.Minute))
	rule, err := r.create(foldSpec("avail-yesterday", "previous( day )", "avail * 100"))
	if err != nil {
		t.Fatal(err)
	}
	if in := rule.Inputs[0]; in.WindowExpr != "previous(day)" || in.Zone != "UTC" || in.Fold != `time_in_state("healthy")` {
		t.Fatalf("stored input %+v, want the canonical previous(day) in UTC", in)
	}
	r.drain()
	s := r.foldState("avail-yesterday", r.comp)
	if !s.hasValue || !nearShare(s.value, 12.5/24*100) {
		t.Fatalf("availability %v (%+v), want %v: 12.5 of 24 hours healthy", s.value, s, 12.5/24*100)
	}
	if got := r.calculated("availability"); len(got) != 1 {
		t.Fatalf("availability rows %v, want one", got)
	}
	if s.start == nil || !s.start.Equal(yesterday) || s.end == nil || !s.end.Equal(today) {
		t.Fatalf("window %v to %v, want %v to %v", s.start, s.end, yesterday, today)
	}
	if s.from == nil || !s.from.Equal(yesterday) || s.through == nil || !s.through.Equal(today) {
		t.Fatalf("covered %v to %v, want the whole span: a value was carried in", s.from, s.through)
	}

	// The state route returns the spans.
	live, err := r.gw.CalcRuleState(r.ctx, rules.OwnerComponent, "avail-yesterday", r.all, r.all, 0)
	if err != nil || len(live.Owners) != 1 {
		t.Fatalf("state %+v, %v", live, err)
	}
	if o := live.Owners[0]; o.WindowStart == nil || !o.WindowStart.Equal(yesterday) || o.CoveredThrough == nil || !o.CoveredThrough.Equal(today) {
		t.Fatalf("state owner %+v, want the span and its coverage", o)
	}
	// A reader outside the owner's scope gets no state for it.
	hidden, err := r.gw.CalcRuleState(r.ctx, rules.OwnerComponent, "avail-yesterday", scope.Set{}, scope.Set{}, 0)
	if err != nil || len(hidden.Owners) != 0 || hidden.Total != 0 {
		t.Fatalf("state out of scope %+v, %v; want no owner", hidden, err)
	}
}

// TestCalcFoldCoverage proves an owner created mid-window covers less
// (#3168): with no value carried in, coverage starts at its first
// transition, and the share is over the covered part alone. An owner with no
// value in or carried into the span is missing the input, and writes
// nothing, as an input with no current value is.
func TestCalcFoldCoverage(t *testing.T) {
	t.Parallel()
	r := newFoldRig(t)
	late, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: "fold-late"}, r.all, r.all, r.all, r.all, r.all)
	if err != nil {
		t.Fatal(err)
	}
	today := time.Now().UTC().Truncate(24 * time.Hour)
	yesterday := today.Add(-24 * time.Hour)
	r.statusAt(late.ID, "healthy", yesterday.Add(12*time.Hour))
	r.statusAt(late.ID, "down", yesterday.Add(21*time.Hour))
	// calc-target's only value is after the span: nothing in or carried in.
	r.statusAt(r.comp, "healthy", today.Add(time.Second))
	if _, err := r.create(foldSpec("avail-cover", "previous(day)", "avail")); err != nil {
		t.Fatal(err)
	}
	r.drain()
	s := r.foldState("avail-cover", late.ID)
	if !s.hasValue || !nearShare(s.value, 0.75) {
		t.Fatalf("share %v, want 0.75: 9 of the 12 covered hours healthy", s.value)
	}
	if s.from == nil || !s.from.Equal(yesterday.Add(12*time.Hour)) || !s.through.Equal(today) || !s.start.Equal(yesterday) {
		t.Fatalf("window %v, covered %v to %v; want coverage from the first transition at noon", s.start, s.from, s.through)
	}
	none := r.foldState("avail-cover", r.comp)
	if none.hasValue || none.missing != `["link-status"]` || none.from != nil || none.start == nil || none.due.IsZero() {
		t.Fatalf("an owner with no value in the span: %+v, want link-status missing, the span, no coverage, and due again (its value lands in a later span)", none)
	}
}

// TestCalcFoldRollsOver proves a windowed fold is due again with no new
// sample (#3168): due a minute on, or at a calendar window's boundary when
// that is sooner; the tick re-marks it, and the figure moves. Time passing is
// stood in for by moving the transitions back (the read is against the
// database clock's now), and the due time by moving it to now.
func TestCalcFoldRollsOver(t *testing.T) {
	t.Parallel()
	r := newFoldRig(t)
	roll, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: "fold-rolling"}, r.all, r.all, r.all, r.all, r.all)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	yesterday := now.Truncate(24 * time.Hour).Add(-24 * time.Hour)
	r.statusAt(r.comp, "down", yesterday.Add(-time.Hour))
	r.statusAt(r.comp, "healthy", yesterday.Add(6*time.Hour))
	r.statusAt(r.comp, "down", yesterday.Add(18*time.Hour))
	r.statusAt(roll.ID, "down", now.Add(-10*time.Hour))
	r.statusAt(roll.ID, "healthy", now.Add(-4*time.Hour))
	r.statusAt(roll.ID, "down", now.Add(-2*time.Hour))
	prevSpec := foldSpec("avail-prev", "previous(day)", "avail")
	if _, err := r.createAt(prevSpec, storage.CalcRulePoint{Component: r.comp}); err != nil {
		t.Fatal(err)
	}
	rollSpec := foldSpec("avail-rolling", "last_6h", "avail")
	rollSpec.OutputKey = "temp-twice"
	if _, err := r.createAt(rollSpec, storage.CalcRulePoint{Component: roll.ID}); err != nil {
		t.Fatal(err)
	}
	r.drain()
	prev, rolling := r.foldState("avail-prev", r.comp), r.foldState("avail-rolling", roll.ID)
	if !nearShare(prev.value, 0.5) {
		t.Fatalf("previous(day) share %v, want 0.5", prev.value)
	}
	if math.Abs(rolling.value-2.0/6) > 1e-3 {
		t.Fatalf("last_6h share %v, want 2 of 6 hours", rolling.value)
	}
	if d := rolling.due.Sub(rolling.computedAt); d <= 0 || d > time.Minute+time.Second {
		t.Fatalf("last_6h due %v after it computed, want within a minute", d)
	}
	// A closed span changes only when its window rolls over.
	if !prev.due.Equal(prev.end.Add(24 * time.Hour)) {
		t.Fatalf("previous(day) due %v, want the next midnight %v", prev.due, prev.end.Add(24*time.Hour))
	}
	if n := r.drain(); n != 0 {
		t.Fatalf("served %d before anything was due, want 0", n)
	}
	// Time passes: a day for the calendar window (yesterday's transitions are
	// the day before's), three hours for the rolling one. No new sample is
	// written; the due times arrive.
	for comp, by := range map[string]string{r.comp: "1 day", roll.ID: "3 hours"} {
		if _, err := r.conn.Exec(r.ctx, `update property set ts = ts - $2::interval
			where component_id = $1 and property_type_id = (select id from property_type where name = 'link-status')`, comp, by); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.conn.Exec(r.ctx, `update component_calc_rule_state set window_due_at = now() - interval '1 second', computed_at = now() - interval '2 seconds'`); err != nil {
		t.Fatal(err)
	}
	if n := r.drain(); n != 2 {
		t.Fatalf("served %d once due with no new sample, want both rules", n)
	}
	if s := r.foldState("avail-prev", r.comp); !s.hasValue || s.value != 0 {
		t.Fatalf("previous(day) after the boundary %v, want 0: down was carried through the new yesterday", s.value)
	}
	// Healthy now runs from seven to five hours ago: one hour of the last six.
	if s := r.foldState("avail-rolling", roll.ID); !s.hasValue || math.Abs(s.value-1.0/6) > 1e-3 {
		t.Fatalf("last_6h after three hours %v (was %v), want 1 of 6 hours", s.value, rolling.value)
	}
}

// TestFoldDue proves a calendar fold is due at its boundary when that comes
// before a minute on, and a minute on otherwise; a rolling one a minute on;
// a previous(...) calendar one, whose span is closed, at its boundary alone.
func TestFoldDue(t *testing.T) {
	t.Parallel()
	day, _ := window.Parse("day", "UTC")
	rolling, _ := window.Parse("last_7d", "")
	late := time.Date(2026, 12, 4, 23, 59, 30, 0, time.UTC)
	if got := storage.ExportFoldDue(day, late); !got.Equal(time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("day at 23:59:30 due %v, want midnight", got)
	}
	noon := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	if got := storage.ExportFoldDue(day, noon); !got.Equal(noon.Add(time.Minute)) {
		t.Errorf("day at noon due %v, want a minute on", got)
	}
	if got := storage.ExportFoldDue(rolling, late); !got.Equal(late.Add(time.Minute)) {
		t.Errorf("last_7d due %v, want a minute on", got)
	}
	// A previous(...) calendar span is closed: it changes only at the
	// boundary, however far off. A previous rolling span still moves.
	prevDay, _ := window.Parse("previous(day)", "UTC")
	if got := storage.ExportFoldDue(prevDay, noon); !got.Equal(time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("previous(day) at noon due %v, want midnight, not a minute on", got)
	}
	prevRolling, _ := window.Parse("previous(last_7d)", "")
	if got := storage.ExportFoldDue(prevRolling, noon); !got.Equal(noon.Add(time.Minute)) {
		t.Errorf("previous(last_7d) due %v, want a minute on", got)
	}
}

// TestCalcFoldTierRefusal proves a window that reaches past what its fold's
// tier keeps is refused at write on the input's window, naming the fold and
// the limit (#3168, #3169): time_in_state reads the hourly time-in-state
// rollup, kept retention.trend_days (730), so previous(quarter) and year are
// admitted where property transitions alone (90 days) would refuse them, and
// previous(year) is refused on create and on update; a property type keeping
// its own retention longer than the rollup's admits it, and a type keeping
// less than the rollup is not the limit.
func TestCalcFoldTierRefusal(t *testing.T) {
	t.Parallel()
	r := newFoldRig(t)
	quarter := foldSpec("avail-quarter", "previous(quarter)", "avail")
	quarter.Enabled = new(bool)
	if _, err := r.create(quarter); err != nil {
		t.Fatalf("previous(quarter): %v, want it admitted: the rollup reaches 730 days", err)
	}
	_, err := r.create(foldSpec("avail-2y", "previous(year)", "avail"))
	var ce *rules.CalcError
	if !errors.Is(err, storage.ErrCalcRuleInvalid) || !errors.As(err, &ce) || ce.Field != "inputs[0].window" ||
		!strings.Contains(err.Error(), "time_in_state over previous(year) reaches 733 days; property time-in-state hours are kept 730 days (retention.trend_days)") {
		t.Fatalf("previous(year): %v, want a refusal on inputs[0].window naming the fold and the rollup's limit", err)
	}
	year := foldSpec("avail-year", "year", "avail")
	year.Enabled = new(bool)
	if _, err := r.create(year); err != nil {
		t.Fatalf("year: %v, want it admitted", err)
	}
	long := []rules.CalcInput{{Alias: "avail", Key: "link-status", WindowExpr: "previous(year)", Fold: `time_in_state("healthy")`}}
	if _, err := r.gw.UpdateCalcRule(r.ctx, "", rules.OwnerComponent, "avail-year", storage.CalcRulePatch{ComponentRead: scope.Set{All: true}, Inputs: &long}, r.all); !errors.As(err, &ce) || ce.Field != "inputs[0].window" {
		t.Fatalf("update to previous(year): %v, want a refusal on inputs[0].window", err)
	}
	days := 400
	if _, err := r.gw.SetPropertyTypeRetention(r.ctx, "", "link-status", &days); err != nil {
		t.Fatal(err)
	}
	if _, err := r.create(foldSpec("avail-2y", "previous(year)", "avail")); err == nil || !strings.Contains(err.Error(), "(retention.trend_days)") {
		t.Fatalf("previous(year) with the type keeping 400 days: %v, want the rollup's 730 days still the limit", err)
	}
	if _, err := r.gw.UpsertSettingBinding(r.ctx, "", "platform", "retention", map[string]any{"trend_days": 100}, nil); err != nil {
		t.Fatal(err)
	}
	_, err = r.create(foldSpec("avail-2y", "previous(year)", "avail"))
	if !errors.As(err, &ce) || !strings.Contains(err.Error(), "property transitions are kept 400 days (the property type link-status's retention_days)") {
		t.Fatalf("previous(year) with the rollup kept 100 days: %v, want the type's own longer limit named", err)
	}
}

// TestCalcFoldRefusedAtWrite proves the pure refusals reach the write on
// their fields (#3168): a metric key under time_in_state, a component rule
// folding health (a system rule's alone, #3171).
func TestCalcFoldRefusedAtWrite(t *testing.T) {
	t.Parallel()
	r := newFoldRig(t)
	metric := foldSpec("on-metric", "month", "avail")
	metric.Inputs[0].Key = "room-temperature"
	health := foldSpec("on-health", "month", "avail")
	health.Inputs[0].Key = rules.HealthKey
	for name, tc := range map[string]struct {
		spec  storage.CalcRuleSpec
		field string
	}{
		"metric key": {metric, "inputs[0].fold"},
		"health":     {health, "inputs[0].fold"},
	} {
		_, err := r.create(tc.spec)
		var ce *rules.CalcError
		if !errors.Is(err, storage.ErrCalcRuleInvalid) || !errors.As(err, &ce) || ce.Field != tc.field {
			t.Errorf("%s: %v, want a refusal on %s", name, err, tc.field)
		}
	}
}

// TestCalcFoldSurvivesAPrune proves a retention pass keeps the value a fold
// carries into its span (#3168 review): healthy since 200 days ago, down 3
// days ago, a prune at 90 days keeps the healthy row (the newest at or before
// the cutoff in its series), so time_in_state("healthy") over last_7d is 4 of
// 7 days, covered from the span's start.
func TestCalcFoldSurvivesAPrune(t *testing.T) {
	t.Parallel()
	// The database clock is stopped at now: the fold's window is measured from
	// it, so a slow host cannot move the window off the planted rows.
	now := time.Now().UTC()
	r := newFoldRigAt(t, now)
	day := 24 * time.Hour
	r.statusAt(r.comp, "healthy", now.Add(-200*day))
	r.statusAt(r.comp, "down", now.Add(-3*day))
	if _, err := r.gw.PruneSamples(r.ctx, "property", now.Add(-90*day), 1000); err != nil {
		t.Fatal(err)
	}
	if n := count(t, r.conn, `select count(*) from property where component_id = '`+r.comp+`'
		and property_type_id = (select id from property_type where name = 'link-status')`); n != 2 {
		t.Fatalf("%d link-status rows after the prune, want both: the healthy row is the newest at the cutoff", n)
	}
	if _, err := r.create(foldSpec("avail-7d", "last_7d", "avail")); err != nil {
		t.Fatal(err)
	}
	// The mark carries the real clock's time, which is past the stopped
	// clock's now: move it to now so the drain finds it due.
	if _, err := r.conn.Exec(r.ctx, `update component_calc_rule_pending set marked_at = now()`); err != nil {
		t.Fatal(err)
	}
	r.drain()
	s := r.foldState("avail-7d", r.comp)
	if !s.hasValue || math.Abs(s.value-4.0/7) > 1e-6 {
		t.Fatalf("share %v, want 4/7: healthy carried in from before the cutoff", s.value)
	}
	if s.from == nil || !s.from.Equal(*s.start) {
		t.Fatalf("covered from %v, want the span's start %v", s.from, s.start)
	}
}

// TestCalcFoldTierCheckedAtCompute proves a fold whose window comes to reach
// past its tier after the rule was written (the rollup's and the property
// type's retention lowered under it) is refused where it computes (#3168 review): the owner's
// state carries the error naming the fold and the new limit, and nothing is
// written.
func TestCalcFoldTierCheckedAtCompute(t *testing.T) {
	t.Parallel()
	r := newFoldRig(t)
	r.statusAt(r.comp, "healthy", time.Now().Add(-time.Hour))
	if _, err := r.create(foldSpec("avail-month", "month", "avail")); err != nil {
		t.Fatal(err)
	}
	r.drain()
	if got := r.calculated("availability"); len(got) != 1 {
		t.Fatalf("availability rows %v, want one before retention is lowered", got)
	}
	days := 20
	if _, err := r.gw.SetPropertyTypeRetention(r.ctx, "", "link-status", &days); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.UpsertSettingBinding(r.ctx, "", "platform", "retention", map[string]any{"trend_days": 20}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := r.conn.Exec(r.ctx, `update component_calc_rule_state set window_due_at = now() - interval '1 second', computed_at = now() - interval '2 seconds'`); err != nil {
		t.Fatal(err)
	}
	r.drain()
	got := scalar(t, r.conn, `select error || ' | ' || (value is null)::text from component_calc_rule_state`)
	if !strings.Contains(got, "time_in_state over month reaches 32 days; property time-in-state hours are kept 20 days (retention.trend_days)") ||
		!strings.HasSuffix(got, "| true") {
		t.Fatalf("state %q, want the fold refused at compute naming the limit, and no value", got)
	}
	if got := r.calculated("availability"); len(got) != 1 {
		t.Fatalf("availability rows %v, want still one: a refused fold writes nothing", got)
	}
}

// TestCalcFoldRefusalStaysDue proves a fold refused where it computes keeps a
// due time (#3168, rollup review): with retention lowered under its reach the
// state is an error, and once retention is raised again the tick re-marks the
// owner a minute on, with no new sample and no rule write, and the figure
// comes back.
func TestCalcFoldRefusalStaysDue(t *testing.T) {
	t.Parallel()
	r := newFoldRig(t)
	r.statusAt(r.comp, "healthy", time.Now().Add(-time.Hour))
	if _, err := r.create(foldSpec("avail-month", "month", "avail")); err != nil {
		t.Fatal(err)
	}
	r.drain()
	low, high := 20, 400
	if _, err := r.gw.SetPropertyTypeRetention(r.ctx, "", "link-status", &low); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.UpsertSettingBinding(r.ctx, "", "platform", "retention", map[string]any{"trend_days": 20}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := r.conn.Exec(r.ctx, `update component_calc_rule_state set window_due_at = now() - interval '1 second', computed_at = now() - interval '2 seconds'`); err != nil {
		t.Fatal(err)
	}
	r.drain()
	if got := scalar(t, r.conn, `select (error <> '')::text || ' ' || (window_due_at is not null)::text from component_calc_rule_state`); got != "true true" {
		t.Fatalf("refused state error and due %q, want an error and a due time", got)
	}
	if _, err := r.gw.SetPropertyTypeRetention(r.ctx, "", "link-status", &high); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.UpsertSettingBinding(r.ctx, "", "platform", "retention", map[string]any{"trend_days": 730}, nil); err != nil {
		t.Fatal(err)
	}
	// The minute passes: the recorded times move back, a null due time stays
	// null, so only a recorded due time re-marks the owner.
	if _, err := r.conn.Exec(r.ctx, `update component_calc_rule_state set window_due_at = window_due_at - interval '2 minutes',
		computed_at = computed_at - interval '2 minutes'`); err != nil {
		t.Fatal(err)
	}
	if n := r.drain(); n != 1 {
		t.Fatalf("served %d once due, want the refused owner re-marked", n)
	}
	if got := scalar(t, r.conn, `select error || ' | ' || coalesce(value::text, 'null') from component_calc_rule_state`); got != " | 1" {
		t.Fatalf("state %q after retention was raised, want no error and the share 1", got)
	}
}
