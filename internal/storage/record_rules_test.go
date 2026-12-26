package storage_test

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// What the rules do while a link's values change hands, and at its end.

// month is a record that said 10 participants every three hours for 30 days and
// was on all of it, proposed for codec-1 on day 20. Its samples since then have
// to be carried one by one: most are from before.
func (r *startRig) month() {
	r.t.Helper()
	r.sends("cloud", sent{"d1", "on", 10, r.hour(0)})
	for d := range 31 {
		r.day(d)
		_, err := r.gw.EnsureMetricPartitions(r.ctx)
		r.must(err)
	}
	_, err := r.conn.Exec(r.ctx, `insert into metric (series_id, ts, value) select s.id, $1::timestamptz + n * interval '3 hours', 10
		from metric_series s cross join generate_series(1, 239) n where s.record_id is not null`, r.day0)
	r.must(err)
	for _, at := range []float64{29.97, 29.98, 29.99} {
		r.sends("cloud", sent{"d1", "on", 10, r.hour(at)})
	}
	r.proposedSince(r.hour(20))
}

// proposedSince has every record proposed for codec-1 since then.
func (r *startRig) proposedSince(at time.Time) {
	r.t.Helper()
	_, err := r.conn.Exec(r.ctx, `update service_record set proposed_since = array[$1::timestamptz], candidate_ids = array[$2::uuid], outcome = 'matched', first_match = true`,
		at, r.ids["codec-1"])
	r.must(err)
}

// lookBackRules gives codec-1 a rule on the current value, one on whether most of
// the last three days were over 50, one on the value's age, and calc rules over
// a window and a time in state.
func (r *startRig) lookBackRules() {
	r.t.Helper()
	for _, spec := range []storage.EventRuleSpec{
		{Name: "many-now", Fire: exprCriteria(`value > 50`)},
		{Name: "many-lately", Fire: exprCriteria(`count(window, .value > 50) * 2 > len(window)`), SampleWindow: 72 * time.Hour},
		{Name: "young", Fire: exprCriteria(`age < 86400`)},
	} {
		spec.SampleKey, spec.Severity, spec.FireEventType = "participant-count", "warning", "rule-fired"
		_, err := r.gw.CreateEventRule(r.ctx, "", spec, all)
		r.must(err)
		bindComponents(r.t, r.gw, spec.Name, "codec-1", "codec-2")
	}
	for _, c := range []struct {
		out string
		in  rules.CalcInput
		red string
	}{
		{"count-lately", rules.CalcInput{Alias: "n", Key: "participant-count", Window: 3600}, "avg(n)"},
		{"on-share", rules.CalcInput{Alias: "n", Key: "power-state", WindowExpr: "last_7d", Fold: `time_in_state("on")`}, "n"},
	} {
		_, err := r.gw.CreateMetricType(r.ctx, "", storage.MetricTypeSpec{Name: c.out, DataType: "float"})
		r.must(err)
		rule, err := r.gw.CreateCalcRule(r.ctx, "", storage.CalcRuleSpec{ComponentRead: all, Name: c.out, OwnerKind: rules.OwnerComponent,
			Inputs: []rules.CalcInput{c.in}, Reduce: rules.CalcReduce{Expr: c.red}, OutputKey: c.out}, all)
		r.must(err)
		for _, on := range []string{"codec-1", "codec-2"} {
			_, err := r.gw.BindCalcRuleUnfit(r.ctx, "component", rule.Name, storage.CalcRulePoint{Component: on}, storage.CalcRuleOverrides{})
			r.must(err)
		}
	}
}

// ticks runs every evaluation once, with whatever is being filled in left as it
// is: the wakes, the calc rules, the sweep and the drift check.
func (r *startRig) ticks() {
	r.t.Helper()
	r.must(r.gw.EventTick(r.ctx))
	_, err := r.gw.CalcTick(r.ctx)
	r.must(err)
	r.must(r.gw.EventTick(r.ctx))
	r.must(r.gw.SweepEventRules(r.ctx, time.Now()))
	r.must(r.gw.ReconcileEventRules(r.ctx, &storage.RuleReconcileState{}))
}

// open is the names of the rules with an open alarm on the component.
func (r *startRig) open(component string) string {
	r.t.Helper()
	rows, err := r.conn.Query(r.ctx, `select r.name from alarm a join component_event_rule r on r.id = a.raised_by_rule_id
		where a.cleared_at is null and a.component_id = $1 order by 1`, r.ids[component])
	r.must(err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		r.must(rows.Scan(&n))
		out = append(out, n)
	}
	return strings.Join(out, " ")
}

// calculated is every value a calc rule has written on the component.
func (r *startRig) calculated(component string) string {
	r.t.Helper()
	rows, err := r.conn.Query(r.ctx, `select t.name || ' ' || round(m.value::numeric, 1) from metric m join metric_series s on s.id = m.series_id
		join metric_type t on t.id = s.metric_type_id where s.provenance = 'calculated' and s.component_id = $1 order by 1`, r.ids[component])
	r.must(err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		r.must(rows.Scan(&n))
		out = append(out, n)
	}
	return strings.Join(out, ", ")
}

// A link approved on a record with 30 days of values, and a value landed before
// they are filled in: no rule that looks back over time evaluates the component
// on part of its history, by a wake, the sweep or the drift check. The rule on
// the current value does not wait. The server that was filling dies, another
// one finishes, and then every rule evaluates once on the whole.
func TestARuleThatLooksBackWaitsForTheValues(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	r.lookBackRules()
	r.month()
	r.ticks()
	release := storage.ExportHoldRecordValues(r.gw)
	defer release()
	r.hand("d1", "codec-1")
	r.sends("cloud", sent{"d1", "on", 100, r.hour(29.995)})
	r.ticks()
	r.ticks()
	if got := r.open("codec-1"); got != "many-now" {
		t.Errorf("while the values are filled in codec-1 has open alarms %q, want many-now alone", got)
	}
	if got := r.calculated("codec-1"); got != "" {
		t.Errorf("while the values are filled in codec-1 has calculated values %q, want none", got)
	}
	other, err := storage.NewPG(r.ctx, r.dsn)
	r.must(err)
	defer other.Close()
	r.must(other.SettleRecordValues(r.ctx))
	r.ticks()
	if got := r.open("codec-1"); got != "many-now" {
		t.Errorf("once the values are in codec-1 has open alarms %q, want many-now alone: its mean is about 10 and it is ten days old", got)
	}
	if got, want := r.calculated("codec-1"), "count-lately 32.5, on-share 1.0"; got != want {
		t.Errorf("once the values are in codec-1 has calculated values %q, want %q", got, want)
	}
}

// A streak of a rule that looks back, run out while the component's values are
// filled in, is neither acted on nor dropped: it is due once they are in.
func TestAStreakRunOutDuringTheFillIsKept(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	_, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "long-many", SampleKey: "participant-count", Fire: exprCriteria(`count(window, .value > 50) * 2 > len(window)`),
		SampleWindow: 72 * time.Hour, FireSustain: 24 * time.Hour, Severity: "warning", FireEventType: "rule-fired"}, all)
	r.must(err)
	bindComponents(t, r.gw, "long-many", "codec-1")
	r.must(r.gw.InsertMetricSamples(r.ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.ids["codec-1"], Key: "participant-count", Value: 90, Source: "feed", TS: r.hour(0)}}))
	r.ticks()
	streaks := func() int { return r.matchRig.count(`select count(*) from component_event_rule_state`) }
	if n := streaks(); n != 1 {
		t.Fatalf("%d streaks, want the one its own value started", n)
	}
	r.day(2)
	r.sends("cloud", sent{"d1", "on", 80, r.hour(0.5)}, sent{"d1", "off", 80, r.hour(1.5)})
	r.proposedSince(r.hour(1))
	release := storage.ExportHoldRecordValues(r.gw)
	r.hand("d1", "codec-1")
	r.must(r.gw.SweepEventRules(r.ctx, r.hour(2)))
	if got, n := r.open("codec-1"), streaks(); got != "" || n != 1 {
		t.Errorf("a sweep during the fill left alarms %q and %d streaks, want none and the streak", got, n)
	}
	release()
	r.must(r.gw.SettleRecordValues(r.ctx))
	r.must(r.gw.SweepEventRules(r.ctx, r.hour(2)))
	if got := r.open("codec-1"); got != "long-many" {
		t.Errorf("the sweep after the fill opened %q, want long-many", got)
	}
}

// offRule gives codec-1 a rule on "off", sustained for as long as is given.
func (r *startRig) offRule(name string, sustain time.Duration) {
	r.t.Helper()
	_, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: name, SampleKey: "power-state", Fire: exprCriteria(`value == "off"`),
		FireSustain: sustain, Severity: "warning", FireEventType: "rule-fired"}, all)
	r.must(err)
	bindComponents(r.t, r.gw, name, "codec-1", "codec-2")
}

// nothingHeld fails unless the component has no open alarm, no firing and no
// streak.
func (r *startRig) nothingHeld(component, when string) {
	r.t.Helper()
	if got := r.open(component); got != "" {
		r.t.Errorf("%s: %s has open alarms %q, want none", when, component, got)
	}
	if n := r.count(`select (select count(*) from component_event_rule_firing where component_id = $1) + (select count(*) from component_event_rule_state where component_id = $1)`, r.ids[component]); n != 0 {
		r.t.Errorf("%s: %s holds %d firings and streaks, want none", when, component, n)
	}
}

// An evaluation reads a value before it takes any lock. A link that ends
// between that read and the evaluation is let go of by the end, and the value
// then raises nothing: its alarm would stand on a record that is no longer
// about the component.
func TestAValueReadJustBeforeItsLinkEndedRaisesNothing(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	r.offRule("off", 0)
	r.sends("cloud", sent{"d1", "on", 1, r.hour(0)})
	r.hand("d1", "codec-1")
	r.ticks()
	// What the new link left to do in the background evaluates too. It is done before
	// the hook is set, or it could end the link under the batch still landing.
	storage.ExportWaitRecordValues(r.gw)
	var once sync.Once
	ended := false
	r.gw.ExportSetBatchHook(func(stage string) error {
		if stage == "read" {
			once.Do(func() { r.end("d1", "codec-1"); ended = true })
		}
		return nil
	})
	r.gw.EventKicks() // evaluated by the tick, not as it lands
	r.sends("cloud", sent{"d1", "off", 2, r.hour(0).Add(time.Minute)})
	r.must(r.gw.EventTick(r.ctx))
	r.gw.ExportSetBatchHook(nil)
	if !ended {
		t.Fatal("no evaluation read the value: the test proves nothing")
	}
	r.looks()
	r.nothingHeld("codec-1", "after the end")
}

// An evaluation that raised but has not committed when a link ends is waited
// for: the end lets go of what it raised.
func TestAnEndWaitsForTheEvaluationInFlight(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	r.offRule("off", 0)
	r.sends("cloud", sent{"d1", "off", 1, r.hour(0)})
	r.hand("d1", "codec-1")
	tx, err := r.conn.Begin(r.ctx)
	r.must(err)
	// What an evaluation holds from its first statement on.
	_, err = tx.Exec(r.ctx, `select 1 from component_event_rule for share`)
	r.must(err)
	id := r.relationship("manages_relationship", "cloud", "d1")
	// Far past the second the test holds the evaluation for, however slow the
	// host: only a wrong end answers while it is held.
	storage.ExportEvaluationWait(r.gw, time.Minute)
	done := make(chan error, 1)
	go func() { done <- r.gw.EndRelationship(r.ctx, "", id, allRelScopes()) }()
	select {
	case err := <-done:
		t.Fatalf("the end answered (%v) with an evaluation in flight, want it to wait", err)
	case <-time.After(time.Second):
	}
	r.must(tx.Commit(r.ctx))
	r.must(<-done)
	r.looks()
	r.nothingHeld("codec-1", "after the end")
}

// Two records of one service say what a component is doing. A rule reads the newer,
// and once that one's link ends, the older one's last word, which stands.
func TestARuleReadsTheRecordStillLinked(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	r.hand("d1", "codec-1")
	r.hand("d2", "codec-1")
	want := func(when, value string) {
		t.Helper()
		got, err := storage.ExportPropertyNow(r.ctx, r.gw, "power-state", r.ids["codec-1"])
		if err != nil || got != value {
			t.Errorf("%s: a rule reads %q (%v), want %q", when, got, err, value)
		}
	}
	r.sends("cloud", sent{"d1", "off", 1, r.hour(0)})
	want("one record", "off")
	r.sends("cloud", sent{"d2", "on", 1, r.hour(0).Add(time.Minute)})
	want("a second, newer", "on")
	r.end("d2", "codec-1")
	want("the newer one's link ended", "off")
	r.end("d1", "codec-1")
	want("both ended", "")
}

// Ending a link waits for the evaluations in flight, and holds up none that
// start after it.
func TestAnEndThatWaitsHoldsUpNoEvaluation(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	r.offRule("off", 0)
	r.sends("cloud", sent{"d1", "off", 1, r.hour(0)})
	r.hand("d1", "codec-1")
	tx, err := r.conn.Begin(r.ctx)
	r.must(err)
	_, err = tx.Exec(r.ctx, `select 1 from component_event_rule for share`)
	r.must(err)
	id := r.relationship("manages_relationship", "cloud", "d1")
	// Far past the second the test holds the evaluation for, however slow the
	// host: only a wrong end answers while it is held.
	storage.ExportEvaluationWait(r.gw, time.Minute)
	done := make(chan error, 1)
	go func() { done <- r.gw.EndRelationship(r.ctx, "", id, allRelScopes()) }()
	other := connectDSN(t, r.dsn)
	mustExec(t, other, `set lock_timeout = '300ms'`)
	for range 10 {
		time.Sleep(100 * time.Millisecond)
		mustExec(t, other, `select 1 from component_event_rule for share`)
	}
	select {
	case err := <-done:
		t.Fatalf("the end answered (%v) with an evaluation in flight: the test proves nothing", err)
	default:
	}
	r.must(tx.Commit(r.ctx))
	r.must(<-done)
	r.looks()
	r.nothingHeld("codec-1", "after the end")
}

// An alarm that could not be let go of when its link ended, since another write
// held its series, is let go of by the next pass.
func TestAnEndThatCouldNotLetGoTriesAgain(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	r.offRule("off", 0)
	r.sends("cloud", sent{"d1", "off", 1, r.hour(0)})
	r.hand("d1", "codec-1")
	r.looks()
	r.ticks()
	if n := r.alarms("codec-1", "cleared_at is null"); n != 1 {
		t.Fatalf("codec-1 has %d open alarms, want the one the end is to clear", n)
	}
	var rule string
	r.must(r.conn.QueryRow(r.ctx, `select id::text from component_event_rule where name = 'off'`).Scan(&rule))
	tx, err := r.conn.Begin(r.ctx)
	r.must(err)
	defer func() { _ = tx.Rollback(r.ctx) }()
	r.must(storage.ExportLockRuleSeries(r.ctx, tx, rule, r.ids["codec-1"], ""))
	r.must(r.gw.EndRelationship(r.ctx, "", r.relationship("manages_relationship", "cloud", "d1"), allRelScopes()))
	storage.ExportWaitRecordValues(r.gw)
	r.must(tx.Rollback(r.ctx))
	if n := r.alarms("codec-1", "cleared_at is null"); n != 1 {
		t.Fatal("the alarm cleared while its series was held: the test proves nothing")
	}
	r.must(r.gw.SettleRecordValues(r.ctx))
	r.nothingHeld("codec-1", "after the next pass")
}

// A streak that ran out just before an end raises its alarm, as the sweep would
// have, and the end then clears it with its reason. One not yet run out raises
// nothing.
func TestAnEndRaisesWhatWasAlreadyOwed(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	r.offRule("off-an-hour", time.Hour)
	r.offRule("off-a-week", 7*24*time.Hour)
	r.sends("cloud", sent{"d1", "off", 1, r.hour(0)})
	r.hand("d1", "codec-1")
	r.looks()
	if n := r.count(`select count(*) from component_event_rule_state`); n != 2 {
		t.Fatalf("%d streaks, want one of each rule", n)
	}
	r.day(1)
	r.end("d1", "codec-1")
	if got := r.count(`select count(*) from alarm a join component_event_rule r on r.id = a.raised_by_rule_id where a.component_id = $1
		and r.name = 'off-an-hour' and a.cleared_reason = 'link_ended'`, r.ids["codec-1"]); got != 1 {
		t.Errorf("%d alarms of off-an-hour cleared with the link, want 1", got)
	}
	if n := r.alarms("codec-1", "true"); n != 1 {
		t.Errorf("codec-1 has had %d alarms, want the owed one alone", n)
	}
	r.nothingHeld("codec-1", "after the end")
}

// An outpost's platform component can be a service. Its delete goes as a
// service's does: an alarm its record alone held clears.
func TestDeletingAnOutpostClearsWhatItsRecordsHeld(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	o, err := r.gw.CreateOutpost(r.ctx, "", storage.OutpostSpec{Name: "edge-1"}, all, all)
	r.must(err)
	r.ids["edge-1"] = *o.PlatformComponentID
	r.offRule("off", 0)
	r.sends("edge-1", sent{"d1", "off", 1, r.hour(0)})
	_, err = r.gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: "manages", Upstream: "edge-1", DownstreamKind: "component", Downstream: "codec-1", Key: "ucc-device-id", Value: "d1"}, allRelScopes())
	r.must(err)
	r.sends("edge-1", sent{"d1", "off", 2, r.hour(0)})
	r.looks()
	if got := r.open("codec-1"); got != "off" {
		t.Fatalf("codec-1 has open alarms %q while linked, want off", got)
	}
	r.must(r.gw.DeleteOutpost(r.ctx, "", "edge-1", all, all, allEdits, allSecrets))
	r.looks()
	r.nothingHeld("codec-1", "after the delete")
	if n := r.count(`select count(*) from alarm where component_id = $1 and cleared_reason = 'link_ended'`, r.ids["codec-1"]); n != 1 {
		t.Errorf("%d alarms cleared with the link, want 1", n)
	}
}

// Two records of one service are about one component. The newer value is the
// first one's. Once its link ends, the second one's is what the component says
// now, to every read that keeps to what is still reported, and to the rules.
func TestOneRecordEndingLeavesTheOthersValueCurrent(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	r.sends("cloud", sent{"d2", "off", 2, r.hour(0)}, sent{"d1", "off", 9, r.hour(0)})
	r.hand("d1", "codec-1")
	r.hand("d2", "codec-1")
	at := time.Now().UTC().Add(2 * time.Second)
	r.day0 = at
	r.day(0)
	// The same state from both, so each must be kept as its own, then the
	// first one's moves on.
	r.sends("cloud", sent{"d2", "off", 2, at.Add(-3 * time.Second)}, sent{"d1", "off", 9, at.Add(-2 * time.Second)})
	r.sends("cloud", sent{"d1", "on", 9, at.Add(-time.Second)})
	r.offRule("off", 0)
	_, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "few", SampleKey: "participant-count", Fire: exprCriteria(`value < 5`), Severity: "warning", FireEventType: "rule-fired"}, all)
	r.must(err)
	bindComponents(t, r.gw, "few", "codec-1")
	r.end("d1", "codec-1")
	r.looks()
	if got := r.open("codec-1"); got != "few off" {
		t.Errorf("codec-1 has open alarms %q, want few and off from the record still linked", got)
	}
	if p, err := r.gw.LatestProperty(r.ctx, "codec-1", "power-state", ""); err != nil || p == nil || p.Value != "off" {
		t.Errorf("codec-1's power-state is %v (%v), want off from the record still linked", p, err)
	}
	ms, err := r.gw.EffectiveMetrics(r.ctx, "component", r.ids["codec-1"], all)
	r.must(err)
	for _, m := range ms {
		if m.MetricTypeName == "participant-count" && string(m.Value) != "2" {
			t.Errorf("codec-1's participant-count is %s, want 2 from the record still linked", m.Value)
		}
	}
	r.end("d2", "codec-1")
	r.looks()
	r.nothingHeld("codec-1", "with neither linked")
}

// A link that ends while its values are still filled in gives the component
// those up to the end, and nothing the record says later.
func TestAnEndDuringTheFillStopsIt(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	r.month()
	release := storage.ExportHoldRecordValues(r.gw)
	r.hand("d1", "codec-1")
	r.day(31)
	r.end("d1", "codec-1")
	r.sends("cloud", sent{"d1", "off", 77, r.hour(31)})
	release()
	r.must(r.gw.SettleRecordValues(r.ctx))
	if n := r.count(`select count(*) from metric m join metric_series s on s.id = m.series_id where s.component_id = $1 and m.value = 77`, r.ids["codec-1"]); n != 0 {
		t.Errorf("codec-1 has %d samples the record sent after the end", n)
	}
	if n := r.count(`select count(*) from metric m join metric_series s on s.id = m.series_id where s.component_id = $1 and m.ts >= $2`, r.ids["codec-1"], r.hour(20)); n != 83 {
		t.Errorf("codec-1 has %d samples since the proposal, want 83", n)
	}
	if n := r.count(`select count(*) from property where component_id = $1 and value = '"off"'`, r.ids["codec-1"]); n != 0 {
		t.Errorf("codec-1 has %d properties the record sent after the end", n)
	}
}

// A link taken back while its values are still filled in: the fill finishes
// first, so no value is left behind on the wrong component.
func TestAWrongLinkTakenBackDuringTheFill(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	r.month()
	release := storage.ExportHoldRecordValues(r.gw)
	r.hand("d1", "codec-1")
	id := r.relationship("manages_relationship", "cloud", "d1")
	r.end("d1", "codec-1")
	r.must(r.gw.PurgeRelationship(r.ctx, "", id, allRelScopes()))
	r.hand("d1", "codec-2")
	release()
	r.must(r.gw.SettleRecordValues(r.ctx))
	if n := r.count(`select count(*) from metric m join metric_series s on s.id = m.series_id where s.component_id = $1`, r.ids["codec-1"]); n != 0 {
		t.Errorf("codec-1 keeps %d samples of the link taken back", n)
	}
	if n := r.count(`select count(*) from metric m join metric_series s on s.id = m.series_id where s.component_id = $1 and m.ts >= $2`, r.ids["codec-2"], r.hour(20)); n != 83 {
		t.Errorf("codec-2 has %d samples since the first proposal, want 83", n)
	}
}
