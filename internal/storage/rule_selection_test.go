package storage_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// reselectRig is bar-1 (a video bar) reading down on a transition-only
// input an hour ago, and four rules on that input by type: one on video
// bars, one on display devices (with a sustain), one on both, and one on
// cameras. Moving bar-1 to an interactive-display product takes it out of
// the first, into the second, and leaves it in the third.
func newReselectRig(t *testing.T) *healthFixture {
	t.Helper()
	f := newHealthFixture(t)
	ctx := context.Background()
	if err := insertProperties(ctx, f.gw, []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: "bar-1",
		Key: "endpoint-reachable", Instance: "tcp", Value: "down", TS: time.Now().UTC().Add(-time.Hour)}}); err != nil {
		t.Fatal(err)
	}
	for _, r := range []struct {
		name    string
		types   []string
		sustain time.Duration
	}{
		{"on-bars", []string{"video-bar"}, 0},
		{"on-displays", []string{"display-device"}, 10 * time.Second},
		{"on-both", []string{"collaboration-device", "display"}, 0},
		{"on-cameras", []string{"camera"}, 0},
	} {
		if _, err := f.gw.CreateEventRule(ctx, "", storage.EventRuleSpec{FireEventType: "rule-fired", Name: r.name,
			SampleKey: "endpoint-reachable", Selector: storage.EventRuleSelector{ComponentTypes: r.types},
			Fire: criteria("eq", "down"), FireSustain: r.sustain, Clear: ptrCriteria(criteria("eq", "up")),
			Severity: "high"}, f.all); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func (f *healthFixture) moveBarTo(t *testing.T, componentType string) {
	t.Helper()
	ctx := context.Background()
	p := storagetest.MintProduct(t, ctx, f.gw, componentType)
	if err := storage.ExportReselectComponentRules(ctx, f.gw, "bar-1",
		`update component set product_id = (select id from product where name = $1) where name = 'bar-1'`, p.Name); err != nil {
		t.Fatal(err)
	}
}

// ruleEpisode is a rule's fire events and firing rows on bar-1, and when its
// firing there began ("" for none).
func ruleEpisode(t *testing.T, f *healthFixture, rule string) (fires, firings int, since string) {
	t.Helper()
	return ruleEpisodeOn(t, f, "bar-1", rule)
}

// ruleEpisodeOn is ruleEpisode on any component.
func ruleEpisodeOn(t *testing.T, f *healthFixture, component, rule string) (fires, firings int, since string) {
	t.Helper()
	if err := f.conn.QueryRow(context.Background(), `select
			(select count(*) from event e join component_event_rule r on r.id = e.derived_by_rule_id
				join event_type et on et.id = e.event_type_id
				where r.name = $1 and et.name = 'rule-fired' and e.component_id = c.id),
			(select count(*) from component_event_rule_firing x join component_event_rule r on r.id = x.rule_id where r.name = $1 and x.component_id = c.id),
			coalesce((select x.since::text from component_event_rule_firing x join component_event_rule r on r.id = x.rule_id
				where r.name = $1 and x.component_id = c.id), '')
		from component c where c.name = $2`, rule, component).Scan(&fires, &firings, &since); err != nil {
		t.Fatal(err)
	}
	return fires, firings, since
}

// A component whose type changes is re-judged by the rules whose selection
// of it changed (#2475): a rule it came into judges its newest sample, so a
// transition-only input already down opens the condition once the sustain
// holds; a rule it left ends its condition there; a rule that held it before
// and after is left as it was.
func TestReselectComponentRules(t *testing.T) {
	t.Parallel()
	f := newReselectRig(t)
	ctx := context.Background()
	for rule, want := range map[string]int{"on-bars": 1, "on-displays": 0, "on-both": 1, "on-cameras": 0} {
		if n := openRuleAlarms(t, f, rule); n != want {
			t.Fatalf("before the move, %s holds %d alarms on bar-1, want %d", rule, n, want)
		}
	}
	_, _, bothSince := ruleEpisode(t, f, "on-both")

	f.moveBarTo(t, "interactive-display")

	if n := openRuleAlarms(t, f, "on-bars"); n != 0 {
		t.Errorf("bar-1 left on-bars, which still holds %d alarms on it", n)
	}
	if _, firings, _ := ruleEpisode(t, f, "on-bars"); firings != 0 {
		t.Errorf("bar-1 left on-bars, which still holds %d firings on it", firings)
	}
	if n := openRuleAlarms(t, f, "on-displays"); n != 0 {
		t.Fatalf("bar-1 came into on-displays inside its sustain: %d alarms, want 0 yet", n)
	}
	if err := f.gw.SweepEventRules(ctx, time.Now().Add(11*time.Second)); err != nil {
		t.Fatal(err)
	}
	if n := openRuleAlarms(t, f, "on-displays"); n != 1 {
		t.Errorf("bar-1 came into on-displays, down an hour, past the sustain: %d alarms, want 1", n)
	}
	fires, firings, since := ruleEpisode(t, f, "on-both")
	if n := openRuleAlarms(t, f, "on-both"); n != 1 || fires != 1 || firings != 1 || since != bothSince {
		t.Errorf("on-both held bar-1 before and after: %d alarms, %d fire events, %d firings since %q (was %q), want one of each unchanged",
			n, fires, firings, since, bothSince)
	}
	if n := openRuleAlarms(t, f, "on-cameras"); n != 0 {
		t.Errorf("on-cameras selects bar-1 neither before nor after, yet holds %d alarms", n)
	}
}

// Moving back reverses it: the rule the component returns to opens again
// with no sustain, and the one it leaves ends.
func TestReselectComponentRulesBack(t *testing.T) {
	t.Parallel()
	f := newReselectRig(t)
	f.moveBarTo(t, "interactive-display")
	f.moveBarTo(t, "video-bar")
	if n := openRuleAlarms(t, f, "on-bars"); n != 1 {
		t.Errorf("bar-1 returned to on-bars, down: %d alarms, want 1 at once", n)
	}
	if fires, _, _ := ruleEpisode(t, f, "on-bars"); fires != 2 {
		t.Errorf("bar-1 returned to on-bars: %d fire events, want 2 (one each episode)", fires)
	}
	if _, firings, _ := ruleEpisode(t, f, "on-displays"); firings != 0 {
		t.Errorf("bar-1 left on-displays: %d firings, want 0", firings)
	}
	var streaks int
	if err := f.conn.QueryRow(context.Background(), `select count(*) from component_event_rule_state s join component_event_rule r on r.id = s.rule_id
		where r.name = 'on-displays'`).Scan(&streaks); err != nil {
		t.Fatal(err)
	}
	if streaks != 0 {
		t.Errorf("bar-1 left on-displays inside its sustain, which still keeps %d streaks on it", streaks)
	}
}

// The rules a reselect considers are bounded to those naming a type in the
// old or new lineage: a rule naming neither (on-cameras), and one selecting
// every component, are never read, so a type change never re-primes every
// rule.
func TestReselectCandidatesBounded(t *testing.T) {
	t.Parallel()
	f := newReselectRig(t)
	got, err := storage.ExportReselectCandidates(context.Background(), f.gw,
		[]string{"collaboration-device", "video-bar"}, []string{"display", "display-device", "interactive-display"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"on-bars", "on-displays", "on-both"} {
		if !slices.Contains(got, want) {
			t.Errorf("candidates %v miss %s, which names a type in a lineage", got, want)
		}
	}
	if slices.Contains(got, "on-cameras") {
		t.Errorf("candidates %v include on-cameras, which names neither lineage", got)
	}
	rules, err := f.gw.ListEventRules(context.Background(), f.all)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rules {
		if len(r.Selector.ComponentTypes) == 0 && slices.Contains(got, r.Name) {
			t.Errorf("candidates include %s, which names no type", r.Name)
		}
	}
}

// A reselect serializes with an ingest judging by the same rule, as a rule
// narrowing does: an ingest holds its rules FOR SHARE for its batch, so a
// reselect that only shared them could release a component while a batch
// that read the old type was still opening a firing there, stranding it on
// a rule that no longer selects the component. The reselect waits for the
// batch instead, then sees what it wrote.
func TestReselectWaitsForAnIngestHoldingTheRule(t *testing.T) {
	t.Parallel()
	f := newReselectRig(t)
	ctx := context.Background()
	batch, err := f.conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = batch.Rollback(ctx) }()
	if _, err := batch.Exec(ctx, `select 1 from component_event_rule where name = 'on-bars' for share`); err != nil {
		t.Fatal(err)
	}
	p := storagetest.MintProduct(t, ctx, f.gw, "interactive-display")
	done := make(chan error, 1)
	go func() {
		done <- storage.ExportReselectComponentRules(ctx, f.gw, "bar-1",
			`update component set product_id = (select id from product where name = $1) where name = 'bar-1'`, p.Name)
	}()
	select {
	case err := <-done:
		t.Fatalf("the reselect finished (err %v) while an ingest still held on-bars", err)
	case <-time.After(500 * time.Millisecond):
	}
	if err := batch.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the reselect never finished after the ingest committed")
	}
	if n := openRuleAlarms(t, f, "on-bars"); n != 0 {
		t.Errorf("bar-1 left on-bars, which still holds %d alarms on it", n)
	}
}

// retypeBar moves bar-1 to a fresh product of componentType through the write
// an operator makes, UpdateComponent with a product.
func (f *healthFixture) retypeBar(t *testing.T, componentType string) {
	t.Helper()
	ctx := context.Background()
	p := storagetest.MintProduct(t, ctx, f.gw, componentType)
	if _, err := f.gw.UpdateComponent(ctx, "", "bar-1", storage.ComponentPatch{ProductName: &p.Name}, f.all, f.all); err != nil {
		t.Fatal(err)
	}
}

// A component's product change re-judges its event rules in the same write
// (#941): a rule it comes into judges its newest sample with no new sample
// arriving, so a transition-only input already down opens the condition
// once the sustain holds; a rule it leaves ends its condition and clears the
// alarm; a rule that selects it before and after, including every rule
// across a swap between two products of one type, is not primed again.
func TestUpdateComponentRetypeJudgesRules(t *testing.T) {
	t.Parallel()
	f := newReselectRig(t)
	ctx := context.Background()
	_, _, barsSince := ruleEpisode(t, f, "on-bars")
	_, _, bothSince := ruleEpisode(t, f, "on-both")

	f.retypeBar(t, "video-bar")
	if fires, firings, since := ruleEpisode(t, f, "on-bars"); fires != 1 || firings != 1 || since != barsSince {
		t.Fatalf("a swap to another video bar re-judged on-bars: %d fire events, %d firings since %q (was %q), want one of each unchanged",
			fires, firings, since, barsSince)
	}

	f.retypeBar(t, "interactive-display")
	if n := openRuleAlarms(t, f, "on-bars"); n != 0 {
		t.Errorf("bar-1 left on-bars, which still holds %d alarms on it", n)
	}
	if _, firings, _ := ruleEpisode(t, f, "on-bars"); firings != 0 {
		t.Errorf("bar-1 left on-bars, which still holds %d firings on it", firings)
	}
	if n := openRuleAlarms(t, f, "on-displays"); n != 0 {
		t.Fatalf("bar-1 came into on-displays inside its sustain: %d alarms, want 0 yet", n)
	}
	if err := f.gw.SweepEventRules(ctx, time.Now().Add(11*time.Second)); err != nil {
		t.Fatal(err)
	}
	if n := openRuleAlarms(t, f, "on-displays"); n != 1 {
		t.Errorf("bar-1 came into on-displays, down an hour, past the sustain: %d alarms, want 1", n)
	}
	fires, firings, since := ruleEpisode(t, f, "on-both")
	if n := openRuleAlarms(t, f, "on-both"); n != 1 || fires != 1 || firings != 1 || since != bothSince {
		t.Errorf("on-both held bar-1 before and after: %d alarms, %d fire events, %d firings since %q (was %q), want one of each unchanged",
			n, fires, firings, since, bothSince)
	}
	if n := openRuleAlarms(t, f, "on-cameras"); n != 0 {
		t.Errorf("on-cameras selects bar-1 neither before nor after, yet holds %d alarms", n)
	}

	f.retypeBar(t, "video-bar")
	if n := openRuleAlarms(t, f, "on-bars"); n != 1 {
		t.Errorf("bar-1 returned to on-bars, down: %d alarms, want 1 at once", n)
	}
	if fires, _, _ := ruleEpisode(t, f, "on-bars"); fires != 2 {
		t.Errorf("bar-1 returned to on-bars: %d fire events, want 2 (one each episode)", fires)
	}
	if n := openRuleAlarms(t, f, "on-displays"); n != 0 {
		t.Errorf("bar-1 left on-displays, which still holds %d alarms on it", n)
	}
	if _, firings, _ := ruleEpisode(t, f, "on-displays"); firings != 0 {
		t.Errorf("bar-1 left on-displays: %d firings, want 0", firings)
	}
}

// A retype through UpdateComponent waits for an ingest judging by a rule it
// re-judges, and the two do not deadlock: the retype has already written the
// component row when it asks for the rule, and the ingest, holding the rule,
// still takes the key-share lock its sample's foreign key needs on that row,
// which a write that changes no key column does not block.
func TestUpdateComponentRetypeWaitsForAnIngest(t *testing.T) {
	t.Parallel()
	f := newReselectRig(t)
	ctx := context.Background()
	batch, err := f.conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = batch.Rollback(ctx) }()
	if _, err := batch.Exec(ctx, `select 1 from component_event_rule where name = 'on-bars' for share`); err != nil {
		t.Fatal(err)
	}
	p := storagetest.MintProduct(t, ctx, f.gw, "interactive-display")
	done := make(chan error, 1)
	go func() {
		_, err := f.gw.UpdateComponent(ctx, "", "bar-1", storage.ComponentPatch{ProductName: &p.Name}, f.all, f.all)
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("the retype finished (err %v) while an ingest still held on-bars", err)
	case <-time.After(500 * time.Millisecond):
	}
	if _, err := batch.Exec(ctx, `select 1 from component where name = 'bar-1' for key share`); err != nil {
		t.Fatalf("the ingest's sample could not take bar-1 while the retype waited: %v", err)
	}
	if err := batch.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the retype never finished after the ingest committed")
	}
	if n := openRuleAlarms(t, f, "on-bars"); n != 0 {
		t.Errorf("bar-1 left on-bars, which still holds %d alarms on it", n)
	}
}

// A retype marks the component's calc rules before it judges any event rule,
// keeping a sample write's lock order (rule rows, then calc marks, then the
// series and health locks the judging takes). An ingest holding bar-1's calc
// mark is about to take bar-1's health lock for an alarm of its own; a retype
// that had already cleared on-bars there (taking that health lock) and only
// then waited on the mark would deadlock with it.
func TestUpdateComponentRetypeMarksBeforeItJudges(t *testing.T) {
	t.Parallel()
	f := newReselectRig(t)
	ctx := context.Background()
	if _, err := f.gw.CreateMetricType(ctx, "", storage.MetricTypeSpec{Name: "avg-temp", DataType: "float"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.CreateCalcRule(ctx, "", storage.CalcRuleSpec{Name: "bar-mean", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "t", Key: "room-temperature"}}, Reduce: rules.CalcReduce{Expr: "avg(t)"},
		OutputKey: "avg-temp"}, f.all); err != nil {
		t.Fatal(err)
	}
	if err := f.gw.InsertMetricSamples(ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "component",
		OwnerID: "bar-1", Key: "room-temperature", Value: 21, Source: "test", TS: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	var compID string
	if err := f.conn.QueryRow(ctx, `select id::text from component where name = 'bar-1'`).Scan(&compID); err != nil {
		t.Fatal(err)
	}
	ingest, err := f.conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ingest.Rollback(ctx) }()
	if _, err := ingest.Exec(ctx, `insert into calc_pending (rule_id, owner_kind, component_id)
		select r.id, 'component', $1::uuid from calc_rule r where r.name = 'bar-mean'
		on conflict on constraint calc_pending_key do update set marked_at = calc_pending.marked_at`, compID); err != nil {
		t.Fatal(err)
	}
	p := storagetest.MintProduct(t, ctx, f.gw, "interactive-display")
	done := make(chan error, 1)
	go func() {
		_, err := f.gw.UpdateComponent(ctx, "", "bar-1", storage.ComponentPatch{ProductName: &p.Name}, f.all, f.all)
		done <- err
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var waiting int
		if err := ingest.QueryRow(ctx, `select count(*) from pg_stat_activity where datname = current_database()
			and wait_event_type = 'Lock' and pid <> pg_backend_pid()`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the retype never waited on the calc mark the ingest holds")
		}
		time.Sleep(20 * time.Millisecond)
	}
	var free bool
	if err := ingest.QueryRow(ctx, `select pg_try_advisory_xact_lock(hashtextextended($1, 0))`,
		storage.ExportHealthLockKey("component", compID)).Scan(&free); err != nil {
		t.Fatal(err)
	}
	if !free {
		t.Error("the retype held bar-1's health lock while it waited on a calc mark: an ingest wanting that lock next would deadlock with it")
	}
	if err := ingest.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the retype never finished after the ingest let go")
	}
	if n := openRuleAlarms(t, f, "on-bars"); n != 0 {
		t.Errorf("bar-1 left on-bars, which still holds %d alarms on it", n)
	}
}

// A product's type change re-judges the event rules of every component of
// the product in the same write (#1920), as a component's own product change
// does: bar-1 and bar-2 share a video-bar product, both down, and moving the
// product to interactive-display ends on-bars on both, opens on-displays on
// both once its sustain holds, and leaves on-both as it was; moving it back
// reverses that.
func TestUpdateProductRetypeJudgesRules(t *testing.T) {
	t.Parallel()
	f := newReselectRig(t)
	ctx := context.Background()
	if _, err := f.gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "bar-2", ProductName: &f.bar.Name}, f.all, f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	if err := insertProperties(ctx, f.gw, []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: "bar-2",
		Key: "endpoint-reachable", Instance: "tcp", Value: "down", TS: time.Now().UTC().Add(-time.Hour)}}); err != nil {
		t.Fatal(err)
	}
	bars := []string{"bar-1", "bar-2"}
	bothSince := map[string]string{}
	for _, c := range bars {
		if n := openRuleAlarmsOn(t, f, c, "on-bars"); n != 1 {
			t.Fatalf("before the retype, on-bars holds %d alarms on %s, want 1", n, c)
		}
		_, _, bothSince[c] = ruleEpisodeOn(t, f, c, "on-both")
	}
	retype := func(componentType string) {
		t.Helper()
		if _, err := f.gw.UpdateProduct(ctx, "", f.bar.Name, storage.ProductPatch{ComponentType: &componentType}); err != nil {
			t.Fatal(err)
		}
	}

	retype("interactive-display")
	for _, c := range bars {
		if n := openRuleAlarmsOn(t, f, c, "on-bars"); n != 0 {
			t.Errorf("%s left on-bars, which still holds %d alarms on it", c, n)
		}
		if _, firings, _ := ruleEpisodeOn(t, f, c, "on-bars"); firings != 0 {
			t.Errorf("%s left on-bars, which still holds %d firings on it", c, firings)
		}
		if n := openRuleAlarmsOn(t, f, c, "on-displays"); n != 0 {
			t.Fatalf("%s came into on-displays inside its sustain: %d alarms, want 0 yet", c, n)
		}
	}
	if err := f.gw.SweepEventRules(ctx, time.Now().Add(11*time.Second)); err != nil {
		t.Fatal(err)
	}
	for _, c := range bars {
		if n := openRuleAlarmsOn(t, f, c, "on-displays"); n != 1 {
			t.Errorf("%s came into on-displays, down an hour, past the sustain: %d alarms, want 1", c, n)
		}
		fires, firings, since := ruleEpisodeOn(t, f, c, "on-both")
		if n := openRuleAlarmsOn(t, f, c, "on-both"); n != 1 || fires != 1 || firings != 1 || since != bothSince[c] {
			t.Errorf("on-both held %s before and after: %d alarms, %d fire events, %d firings since %q (was %q), want one of each unchanged",
				c, n, fires, firings, since, bothSince[c])
		}
	}

	retype("video-bar")
	for _, c := range bars {
		if n := openRuleAlarmsOn(t, f, c, "on-bars"); n != 1 {
			t.Errorf("%s returned to on-bars, down: %d alarms, want 1 at once", c, n)
		}
		if fires, _, _ := ruleEpisodeOn(t, f, c, "on-bars"); fires != 2 {
			t.Errorf("%s returned to on-bars: %d fire events, want 2 (one each episode)", c, fires)
		}
		if n := openRuleAlarmsOn(t, f, c, "on-displays"); n != 0 {
			t.Errorf("%s left on-displays, which still holds %d alarms on it", c, n)
		}
	}
}
