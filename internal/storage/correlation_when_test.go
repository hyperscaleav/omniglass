package storage_test

import (
	"errors"
	"fmt"
	"math/rand"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/correlate"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// An operator's own correlation rules (#4197, ADR-4197): a when that narrows, a
// change that leaves the open alarms alone, and a preview that shows what one that
// does not would do.

// onBattery is the rule of the ticket: a camera stops answering because its outlet
// is off, but only when its battery was nearly empty. The shipped power rule knows
// nothing of batteries, so it is off.
const onBattery = `event.value["battery-charge"] < 0.1`

func powerRule(when string) storage.CorrelationRuleSpec {
	return storage.CorrelationRuleSpec{Name: "camera-lost-power", Event: []storage.CorrelationEvent{{SampleKey: correlate.ReachableKey}},
		Related:      []storage.CorrelationRelated{{CorrelationEvent: storage.CorrelationEvent{SampleKey: correlate.ReachableKey}, AlarmEffect: "outage"}},
		Relationship: storage.CorrelationRelationship{Side: "upstream", Protocols: []string{"ac_power"}},
		TimeLimit:    10 * time.Minute, When: when, Type: storage.CorrelationCausedBy}
}

// cameras adds a power strip and cameras on it, each with the battery charge given,
// a charge under 0 for one that reports none.
func (r *causeRig) cameras(t *testing.T, charge map[string]float64) {
	t.Helper()
	add := func(name string) {
		c, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: name}, r.all, r.all, r.all, r.all, r.all)
		if err != nil {
			t.Fatal(err)
		}
		r.comps[name] = c.ID
	}
	add("strip-1")
	for name, c := range charge {
		add(name)
		if _, err := storagetest.Connect(r.ctx, r.gw, "", name, storagetest.Link{Upstream: "strip-1", Kind: connection.KindPowerCord, Port: name}, r.all); err != nil {
			t.Fatal(err)
		}
		if c >= 0 {
			r.charge(t, name, "", c)
		}
	}
	r.enable(t, "upstream-power-lost", false)
	// The shipped outlet rules read battery-charge too, and these tests are
	// about what one rule of the operator's reads.
	r.enable(t, "outlet-switched-off", false)
	r.enable(t, "outlet-off-battery-empty", false)
	r.dropPastRules(t)
}

// dropPastRules drops the forms kept of rules just switched off, as the sweep
// does ten minutes later when no open alarm needs them, so that their whens are
// no longer saved for.
func (r *causeRig) dropPastRules(t *testing.T) {
	t.Helper()
	if _, err := r.conn.Exec(r.ctx, `delete from past_correlation_rule`); err != nil {
		t.Fatal(err)
	}
}

func (r *causeRig) charge(t *testing.T, comp, instance string, c float64) {
	t.Helper()
	if err := insertMetrics(r.ctx, r.gw, []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: comp, Key: "battery-charge", Instance: instance, Value: c, TS: time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
}

func (r *causeRig) facts(t *testing.T, a *storage.Alarm) string {
	t.Helper()
	var f string
	if err := r.conn.QueryRow(r.ctx, `select coalesce(correlation_facts::text, '') from alarm where id = $1::uuid`, a.ID).Scan(&f); err != nil {
		t.Fatal(err)
	}
	return f
}

// recheck asks every open alarm again, as the sweep does after a relationship
// moved, twice, so a mark's second check runs too.
func (r *causeRig) recheck(t *testing.T) {
	t.Helper()
	if _, err := r.conn.Exec(r.ctx, `insert into alarm_root_recheck_due (component_id) select distinct component_id from alarm where component_id is not null and cleared_at is null`); err != nil {
		t.Fatal(err)
	}
	r.sweep(t)
	r.sweep(t)
}

func (r *causeRig) preview(t *testing.T, change storage.CorrelationRuleChange, read scope.Set) *storage.CorrelationRulePreview {
	t.Helper()
	p, err := r.gw.PreviewCorrelationRule(r.ctx, change, read, &storage.RecipientView{All: true})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func turned(rule string, on bool) storage.CorrelationRuleChange {
	return storage.CorrelationRuleChange{Ref: rule, Patch: storage.CorrelationRulePatch{Enabled: &on}}
}

// A camera on a full battery that stops answering is not caused by its outlet, and
// people are told. One last read at 4% is. Its charge is saved as it went down: a
// reading that comes in later, and a check that comes after it, change nothing.
func TestACameraOnItsBatteryIsNotCausedByItsOutlet(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	r.cameras(t, map[string]float64{"full": 0.8, "empty": 0.04, "silent": -1, "receiver": -1})
	r.charge(t, "receiver", "1", 0.02)
	r.charge(t, "receiver", "2", 0.02)
	r.own(t, powerRule(onBattery))
	r.down(t, "strip-1")
	want := map[string]string{"full": "", "empty": "strip-1", "silent": "", "receiver": ""}
	alarms := map[string]*storage.Alarm{}
	for name := range want {
		alarms[name] = r.down(t, name)
	}
	check := func(when string) {
		t.Helper()
		for name, a := range alarms {
			if got := r.root(t, a); got != want[name] {
				t.Errorf("%s: %s is under %q, want %q", when, name, got, want[name])
			}
		}
	}
	check("as it opened")
	told := r.sent(t)
	for name, a := range alarms {
		if (told[a.ID] == 0) != (want[name] != "") {
			t.Errorf("%s was told %d times, want it told only when it stands alone", name, told[a.ID])
		}
	}
	if f := r.facts(t, alarms["full"]); !strings.Contains(f, `"battery-charge": "0.8"`) {
		t.Errorf("saved of the full camera: %s, want its charge", f)
	}
	r.charge(t, "full", "", 0.01)
	r.charge(t, "empty", "", 0.9)
	r.recheck(t)
	check("asked again after other readings")
	for name, miss := range map[string]correlate.Miss{"full": correlate.MissWhen, "silent": correlate.MissWhen, "receiver": correlate.MissWhen} {
		_, vs, err := r.gw.ExplainAlarm(r.ctx, r.comps[name], alarms[name].ID, r.all)
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range vs {
			if v.RuleName == "camera-lost-power" && (v.Failed != miss || v.UpstreamName != "strip-1") {
				t.Errorf("%s: the rule failed on %q at %q, want %q at strip-1", name, v.Failed, v.UpstreamName, miss)
			}
		}
	}
}

// Nothing is saved of an alarm while no rule reads anything, and then only what a
// rule that is on reads.
func TestOnlyWhatARuleReadsIsSaved(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	r.cameras(t, map[string]float64{"a": 0.5, "b": 0.5})
	if _, err := r.gw.CreateCorrelationRule(r.ctx, "", powerRule(onBattery), r.all, r.all); err != nil {
		t.Fatal(err)
	}
	if f := r.facts(t, r.down(t, "a")); f != "" {
		t.Errorf("with the rule off, %s is saved, want nothing", f)
	}
	r.enable(t, "camera-lost-power", true)
	r.reads(t, "b", correlate.SignalKey, "present")
	f := r.facts(t, r.down(t, "b"))
	if !strings.Contains(f, "battery-charge") || strings.Contains(f, correlate.SignalKey) || !strings.Contains(f, `"product": "generic-device"`) {
		t.Errorf("saved: %s, want the product and the charge alone", f)
	}
	if f := r.facts(t, r.wornLamp(t, "a")); f != "" {
		t.Errorf("an alarm no rule with a when can be asked about has %s saved, want nothing", f)
	}
}

// A change to a rule is for the alarms that open after it. Those already open stay
// as they are, also when they are asked again and by another server, through a rule
// switched on, a shorter time limit, a rule switched off and one deleted, one after
// the other.
func TestAChangedRuleLeavesOpenAlarmsAsTheyAre(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	r.cameras(t, map[string]float64{"c1": -1, "c2": -1, "c3": -1, "c4": -1, "c5": -1, "c6": -1})
	strip := r.down(t, "strip-1")
	r.opened(t, strip, 5*time.Minute)
	other, err := storage.NewPG(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(other.Close)
	want, alarms := map[string]string{}, map[string]*storage.Alarm{}
	step := func(change, camera, root string) {
		t.Helper()
		r.recheck(t)
		if err := other.SweepEventRules(r.ctx, time.Now()); err != nil {
			t.Fatal(err)
		}
		alarms[camera], want[camera] = r.down(t, camera), root
		r.recheck(t)
		for c, a := range alarms {
			if got := r.root(t, a); got != want[c] {
				t.Errorf("%s: %s is under %q, want %q", change, c, got, want[c])
			}
		}
	}
	const name = "camera-lost-power"
	patch := func(p storage.CorrelationRulePatch) {
		t.Helper()
		if _, err := r.gw.UpdateCorrelationRule(r.ctx, "", name, p, storage.CorrelationInclude{}, r.all); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.gw.CreateCorrelationRule(r.ctx, "", powerRule(""), r.all, r.all); err != nil {
		t.Fatal(err)
	}
	step("written, and off", "c1", "")
	r.enable(t, name, true)
	step("switched on", "c2", "strip-1")
	patch(storage.CorrelationRulePatch{TimeLimit: new(2 * time.Minute)})
	step("a shorter time limit", "c3", "")
	patch(storage.CorrelationRulePatch{TimeLimit: new(20 * time.Minute), When: new(`event.product == "generic-device"`)})
	step("a longer one, with a when", "c4", "strip-1")
	r.enable(t, name, false)
	step("switched off", "c5", "")
	r.enable(t, name, true)
	if err := r.gw.DeleteCorrelationRule(r.ctx, "", name, storage.CorrelationInclude{}, r.all); err != nil {
		t.Fatal(err)
	}
	step("deleted", "c6", "")
	// The earlier forms go once no open alarm opened under them.
	kept := func() (n int) {
		t.Helper()
		if err := r.conn.QueryRow(r.ctx, `select count(*) from past_correlation_rule`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := kept(); n == 0 {
		t.Fatal("no earlier form is kept for the alarms still open")
	}
	if _, err := r.conn.Exec(r.ctx, `update alarm set cleared_at = now() where cleared_at is null; update past_correlation_rule set replaced_at = now() - interval '1 hour'`); err != nil {
		t.Fatal(err)
	}
	// A look reads every open alarm, so this server looks every ten minutes, not at
	// every sweep.
	was := kept()
	r.sweep(t)
	if n := kept(); n != was {
		t.Errorf("a sweep moments after the last look left %d earlier forms of %d, want them all", n, was)
	}
	r.cleanedUp(t, r.conn)
}

// The open alarms are taken in only by somebody who has seen what would happen and
// may see every component, and then exactly that happens, both ways: people are no
// longer told of the ones grouped, and are told again of the ones that come apart.
func TestOpenAlarmsAreTakenInOnlyAfterAPreview(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	r.cameras(t, map[string]float64{"c1": -1, "c2": -1})
	strip := r.down(t, "strip-1")
	c1, c2 := r.down(t, "c1"), r.down(t, "c2")
	const name = "camera-lost-power"
	if _, err := r.gw.CreateCorrelationRule(r.ctx, "", powerRule(""), r.all, r.all); err != nil {
		t.Fatal(err)
	}
	state := func() string {
		t.Helper()
		var s string
		if err := r.conn.QueryRow(r.ctx, `select md5(string_agg(x, '' order by x)) from (
			select 'a' || a::text from alarm a union all select 'r' || r::text from correlation_rule r union all select 'p' || p::text from past_correlation_rule p
			union all select 'v' || v::text from correlation_rule_version v union all select 'n' || n::text from notification n
			union all select 'l' || count(*)::text from audit_log union all select 'm' || count(*)::text from alarm_root_recheck_due
			union all select 'h' || count(*)::text from health_recompute_due) t(x)`).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	was := state()
	p := r.preview(t, turned(name, true), r.all)
	if now := state(); now != was {
		t.Error("the preview changed something")
	}
	if p.Open.Total != 2 || p.Open.By[storage.CorrelationGrouped] != 2 || p.Mark == "" || p.WasOn || !p.On {
		t.Fatalf("the preview says %+v, want both cameras grouped and a mark", p)
	}
	for _, m := range p.Open.Moves {
		if m.To == nil || m.To.AlarmID != strip.ID || m.From != nil || len(m.Told) == 0 || m.Told[0].Target != "ops-chat" {
			t.Errorf("it says %+v of %s, want it under the strip and ops-chat not told", m, m.ComponentName)
		}
	}
	apply := func(on bool, inc storage.CorrelationInclude) error {
		_, err := r.gw.UpdateCorrelationRule(r.ctx, "", name, storage.CorrelationRulePatch{Enabled: &on}, inc, r.all)
		return err
	}
	if err := apply(true, storage.CorrelationInclude{OpenAlarms: true, Read: r.all}); !errors.Is(err, storage.ErrCorrelationRulePreview) {
		t.Errorf("with no preview = %v, want it refused", err)
	}
	if err := apply(true, storage.CorrelationInclude{OpenAlarms: true, Preview: p.Mark, Read: scope.Set{IDs: []string{r.comps["c1"], r.comps["strip-1"]}}}); !errors.Is(err, storage.ErrCorrelationRuleWholeFleet) {
		t.Errorf("by somebody who may see part of the fleet = %v, want it refused", err)
	}
	if err := r.gw.ClearAlarm(r.ctx, "", "c2", c2.ID); err != nil {
		t.Fatal(err)
	}
	if err := apply(true, storage.CorrelationInclude{OpenAlarms: true, Preview: p.Mark, Read: r.all}); !errors.Is(err, storage.ErrCorrelationRulePreview) {
		t.Errorf("after an alarm cleared = %v, want the old preview refused", err)
	}
	if got := r.root(t, c1); got != "" {
		t.Fatalf("after the refusals the camera is under %q, want it alone", got)
	}
	p = r.preview(t, turned(name, true), r.all)
	if err := apply(true, storage.CorrelationInclude{OpenAlarms: true, Preview: p.Mark, Read: r.all}); err != nil {
		t.Fatal(err)
	}
	if got := r.root(t, c1); got != "strip-1" {
		t.Fatalf("taken in, the camera is under %q, want strip-1", got)
	}
	r.recheck(t)
	if told := r.sent(t); told[c1.ID] != 0 || told[strip.ID] == 0 {
		t.Errorf("sent %v, want the strip alone told of", told)
	}
	p = r.preview(t, storage.CorrelationRuleChange{Ref: name, Delete: true}, r.all)
	if p.Open.Total != 1 || p.Open.Moves[0].Change != storage.CorrelationApart || p.Open.Moves[0].From.AlarmID != strip.ID || len(p.Open.Moves[0].Told) == 0 {
		t.Fatalf("a preview of the delete says %+v, want the camera apart and ops-chat told", p.Open)
	}
	if err := r.gw.DeleteCorrelationRule(r.ctx, "", name, storage.CorrelationInclude{OpenAlarms: true, Preview: p.Mark, Read: r.all}, r.all); err != nil {
		t.Fatal(err)
	}
	r.sweep(t)
	if got := r.root(t, c1); got != "" {
		t.Errorf("with the rule deleted for the open alarms too, the camera is under %q, want it alone", got)
	}
	if told := r.sent(t); told[c1.ID] == 0 {
		t.Error("nobody was told of the camera that came apart")
	}
}

// Over random fleets, what a preview lists is what happens, for a rule switched on,
// changed and switched off, and a check afterwards moves nothing.
func TestAPreviewListsWhatHappens(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	moved := 0
	for seed := range int64(4) {
		rng := rand.New(rand.NewSource(seed))
		pre := fmt.Sprintf("s%d-", seed)
		var names []string
		for i := range 10 {
			name := fmt.Sprintf("%sc%d", pre, i)
			c, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: name}, r.all, r.all, r.all, r.all, r.all)
			if err != nil {
				t.Fatal(err)
			}
			r.comps[name] = c.ID
			if i > 0 {
				kind := []string{connection.KindPowerCord, connection.KindPowerCord, connection.KindNetworkLink}[rng.Intn(3)]
				if _, err := storagetest.Connect(r.ctx, r.gw, "", name, storagetest.Link{Upstream: names[rng.Intn(i)], Kind: kind, Port: name}, r.all); err != nil {
					t.Fatal(err)
				}
			}
			names = append(names, name)
			r.charge(t, name, "", float64(rng.Intn(20))/100)
		}
		rule := powerRule(onBattery)
		rule.Name = pre + "rule"
		rule.Relationship.Protocols = []string{"ac_power", "network"}
		for _, shipped := range []string{"upstream-power-lost", "upstream-network-lost"} {
			r.enable(t, shipped, seed%2 == 0)
		}
		r.own(t, rule)
		for _, i := range rng.Perm(len(names)) {
			if rng.Intn(5) > 0 {
				r.opened(t, r.down(t, names[i]), time.Duration(rng.Intn(20))*time.Minute)
			}
		}
		r.recheck(t)
		for _, change := range []storage.CorrelationRulePatch{{Enabled: new(false)}, {Enabled: new(true)}, {TimeLimit: new(3 * time.Minute)}, {When: new(`event.value["battery-charge"] < 0.15`)}, {When: new("")}, {Enabled: new(false)}} {
			before := r.roots(t)
			p := r.preview(t, storage.CorrelationRuleChange{Ref: rule.Name, Patch: change}, r.all)
			for _, m := range p.Open.Moves {
				to := ""
				if m.To != nil {
					to = m.To.AlarmID
				}
				if from := before[m.AlarmID]; (from != "") != (m.From != nil) || m.From != nil && m.From.AlarmID != from {
					t.Errorf("seed %d: it says %s is under %+v, and it is under %q", seed, m.ComponentName, m.From, from)
				}
				before[m.AlarmID] = to
			}
			moved += p.Open.Total
			if _, err := r.gw.UpdateCorrelationRule(r.ctx, "", rule.Name, change, storage.CorrelationInclude{OpenAlarms: true, Preview: p.Mark, Read: r.all}, r.all); err != nil {
				t.Fatal(err)
			}
			if got := r.roots(t); !reflect.DeepEqual(got, before) {
				t.Errorf("seed %d, %+v: the roots are %v, and the preview said %v", seed, change, got, before)
			}
		}
		if _, err := r.conn.Exec(r.ctx, `update alarm set cleared_at = now() where cleared_at is null`); err != nil {
			t.Fatal(err)
		}
	}
	if moved < 8 {
		t.Errorf("%d alarms moved in all: too few to say anything", moved)
	}
}

// roots is the root each open alarm is grouped under now.
func (r *causeRig) roots(t *testing.T) map[string]string {
	t.Helper()
	rows, err := r.conn.Query(r.ctx, `select id::text, coalesce(root_alarm_id::text, '') from alarm where cleared_at is null and promoted_at is null`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, root string
		if err := rows.Scan(&id, &root); err != nil {
			t.Fatal(err)
		}
		out[id] = root
	}
	return out
}

// Somebody who may see part of the fleet gets the same preview whatever happens in
// the rest: no name, no count and no mark tells of it.
func TestAPreviewTellsNothingOfWhatItsReaderMayNotSee(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	r.cameras(t, map[string]float64{"mine": -1, "hidden-1": -1, "hidden-2": -1})
	r.down(t, "mine")
	if _, err := r.gw.CreateCorrelationRule(r.ctx, "", powerRule(onBattery), r.all, r.all); err != nil {
		t.Fatal(err)
	}
	part := scope.Set{IDs: []string{r.comps["mine"]}}
	look := func() storage.CorrelationRulePreview {
		p := *r.preview(t, storage.CorrelationRuleChange{Ref: "camera-lost-power", Patch: storage.CorrelationRulePatch{Enabled: new(true), When: new("")}}, part)
		p.ClosedFrom = time.Time{}
		return p
	}
	before := look()
	strip := r.down(t, "strip-1")
	gone := r.down(t, "hidden-1")
	r.down(t, "hidden-2")
	if err := r.gw.ClearAlarm(r.ctx, "", "hidden-1", gone.ID); err != nil {
		t.Fatal(err)
	}
	if after := look(); !reflect.DeepEqual(before, after) {
		t.Errorf("with alarms on components they may not see:\n%+v\nwithout:\n%+v", after, before)
	}
	if before.Mark != "" || before.Open.Evaluated != 1 || before.Open.Total != 0 {
		t.Errorf("they are told %+v, want their one alarm asked, nothing moved and no mark", before)
	}
	// Grouped under a root they may not open, it reads as alone.
	if p := r.preview(t, turned("camera-lost-power", true), r.all); p.Mark == "" {
		t.Fatal("no mark for a reader of the whole fleet")
	}
	if _, err := r.conn.Exec(r.ctx, `update alarm set root_alarm_id = $1::uuid where component_id = $2::uuid`, strip.ID, r.comps["mine"]); err != nil {
		t.Fatal(err)
	}
	if after := look(); !reflect.DeepEqual(before, after) {
		t.Errorf("under a root they may not open: %+v, want %+v", after, before)
	}
	// Nor does a refusal tell how a component they may not open reports a value.
	r.charge(t, "hidden-1", "left-cell", 0.5)
	r.charge(t, "hidden-1", "right-cell", 0.5)
	draft := powerRule(onBattery)
	if _, err := r.gw.PreviewCorrelationRule(r.ctx, storage.CorrelationRuleChange{New: &draft}, part, nil); err != nil {
		t.Errorf("a value only a hidden component reports by several parts = %v, want no word of it", err)
	}
	if _, err := r.gw.PreviewCorrelationRule(r.ctx, storage.CorrelationRuleChange{New: &draft}, r.all, nil); err == nil || strings.Contains(err.Error(), "cell\"") {
		t.Errorf("for a reader of the whole fleet = %v, want it refused, naming no component's part", err)
	}
}

// many adds n components, many-1 and on, each connected to upstream.
func (r *causeRig) many(t *testing.T, n int, upstream, protocol string) {
	t.Helper()
	if _, err := r.conn.Exec(r.ctx, `insert into component (name, product_id) select 'many-' || i, (select product_id from component where name = $2) from generate_series(1, $1) i`, n, upstream); err != nil {
		t.Fatal(err)
	}
	if _, err := r.conn.Exec(r.ctx, `with c as (
			insert into connection_relationship (from_component_id, to_component_id, kind, medium, reached_through, "by")
			select (select id from component where name = $1), id, 'power-cord', 'power-cord', false, 'hand' from component where name like 'many-%' returning id, from_component_id, to_component_id
		), p as (insert into connection_relationship_protocol (connection_id, protocol, direction, provider) select id, $2, 'forward', 'from' from c)
		insert into connection_edge (connection_id, protocol, provider_component_id, dependent_component_id, reached_through) select id, $2, from_component_id, to_component_id, false from c`, upstream, protocol); err != nil {
		t.Fatal(err)
	}
}

// A rule that would group half the fleet says so in its preview, before it changes
// anything: every alarm is counted, also past those it lists. Then it does so, since a
// rule of an operator's has no cap, as a shipped one has none. The architect ruled that
// on 2026-12-31 (ADR-4197).
func TestARuleThatWouldGroupHalfTheFleetSaysSoFirst(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	const n = 210
	r.cameras(t, map[string]float64{"later": -1})
	r.many(t, n, "strip-1", "ac_power")
	if _, err := r.gw.CreateCorrelationRule(r.ctx, "", powerRule(""), r.all, r.all); err != nil {
		t.Fatal(err)
	}
	r.down(t, "strip-1")
	for i := range n {
		r.down(t, fmt.Sprintf("many-%d", i+1))
	}
	grouped := func(want int) {
		t.Helper()
		var g int
		if err := r.conn.QueryRow(r.ctx, `select count(*) from alarm where root_alarm_id is not null and cleared_at is null`).Scan(&g); err != nil || g != want {
			t.Errorf("%d are grouped (%v), want %d", g, err, want)
		}
	}
	p := r.preview(t, turned("camera-lost-power", true), r.all)
	if p.Open.Total != n || p.Open.By[storage.CorrelationGrouped] != n {
		t.Errorf("the preview counts %d alarms, %d of them grouped, want all %d", p.Open.Total, p.Open.By[storage.CorrelationGrouped], n)
	}
	grouped(0)
	if _, err := r.gw.UpdateCorrelationRule(r.ctx, "", "camera-lost-power", storage.CorrelationRulePatch{Enabled: new(true)}, storage.CorrelationInclude{OpenAlarms: true, Preview: p.Mark, Read: r.all}, r.all); err != nil {
		t.Fatal(err)
	}
	grouped(n)
	r.down(t, "later")
	grouped(n + 1)
	r.recheck(t)
	grouped(n + 1)
}

// Any number of an operator's rules may be on, and the preview of one more says so.
func TestAnyNumberOfRulesOfYourOwnMayBeOn(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	for i := range 25 {
		s := powerRule("")
		s.Name = fmt.Sprintf("own-%d", i)
		if _, err := r.gw.CreateCorrelationRule(r.ctx, "", s, r.all, r.all); err != nil {
			t.Fatal(err)
		}
		if _, err := r.gw.PreviewCorrelationRule(r.ctx, turned(s.Name, true), r.all, nil); err != nil {
			t.Fatalf("the preview of rule %d = %v", i+1, err)
		}
		r.enable(t, s.Name, true)
	}
}

// A rule can be switched off and on any number of times while alarms are open: each
// earlier form is kept. A change that takes in the open alarms lets go of them, and
// they stop no server from starting.
func TestAnyNumberOfEarlierFormsIsKept(t *testing.T) {
	t.Parallel()
	const times = 60
	r := newCauseRig(t)
	r.own(t, powerRule(""))
	turn := func(on bool, include storage.CorrelationInclude) error {
		_, err := r.gw.UpdateCorrelationRule(r.ctx, "", "camera-lost-power", storage.CorrelationRulePatch{Enabled: &on}, include, r.all)
		return err
	}
	kept := func(want int) {
		t.Helper()
		var n int
		if err := r.conn.QueryRow(r.ctx, `select count(*) from past_correlation_rule where not included and rule_name = 'camera-lost-power'`).Scan(&n); err != nil || n != want {
			t.Errorf("%d earlier forms are kept (%v), want %d", n, err, want)
		}
	}
	for i := range times {
		if err := turn(false, storage.CorrelationInclude{}); err != nil {
			t.Fatalf("switching it off, time %d = %v", i+1, err)
		}
		if err := turn(true, storage.CorrelationInclude{}); err != nil {
			t.Fatalf("switching it on, time %d = %v", i+1, err)
		}
	}
	kept(times)
	if err := r.gw.UpsertCorrelationRules(r.ctx, []storage.CorrelationRuleSpec{{Name: "source-down", Event: []storage.CorrelationEvent{{SampleKey: "signal-state"}},
		Related:      []storage.CorrelationRelated{{CorrelationEvent: storage.CorrelationEvent{SampleKey: "endpoint-reachable"}}},
		Relationship: storage.CorrelationRelationship{Side: "upstream", Protocols: []string{"network"}}, TimeLimit: time.Hour, Type: storage.CorrelationCausedBy, Enabled: true}}); err != nil {
		t.Errorf("a release that changes a shipped rule = %v, want the server to start", err)
	}
	mark := r.preview(t, turned("camera-lost-power", true), r.all).Mark
	if err := turn(true, storage.CorrelationInclude{OpenAlarms: true, Preview: mark, Read: r.all}); err != nil {
		t.Errorf("with the open alarms taken in = %v", err)
	}
	kept(0)
}

// A when that could mean two things, or nothing, is refused as it is saved.
func TestAWhenIsCheckedAsItIsSaved(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	r.cameras(t, map[string]float64{"receiver": -1})
	save := func(when string) error {
		s := powerRule(when)
		s.Name = fmt.Sprintf("r%d", time.Now().UnixNano())
		_, err := r.gw.CreateCorrelationRule(r.ctx, "", s, r.all, r.all)
		return err
	}
	refused := func(when, says string) {
		t.Helper()
		if err := save(when); !errors.Is(err, storage.ErrCorrelationRuleInvalid) || !strings.Contains(err.Error(), says) {
			t.Errorf("%s = %v, want it refused with %q", when, err, says)
		}
	}
	refused(`event.value["no-such-key"] == "x"`, "is not a property or a metric")
	refused(`event.value["battery-charge"] < `, "line 1")
	refused(`event.value["link-state"] == "down"`, `name one`)
	if err := save(`related_event.value["link-state"]["Gi1"] == "down"`); err != nil {
		t.Errorf("one port named = %v", err)
	}
	if err := save(onBattery); err != nil {
		t.Errorf("a key nothing reports yet = %v", err)
	}
	r.charge(t, "receiver", "1", 0.5)
	r.charge(t, "receiver", "2", 0.5)
	refused(onBattery, `name one, for example event.value["battery-charge"]["1"]`)
	// Somebody who may not open the receiver learns nothing of it, by a save or by a
	// preview.
	part := powerRule(onBattery)
	part.Name = "by-somebody-who-sees-part"
	some := scope.Set{IDs: []string{r.comps["strip-1"]}}
	r.preview(t, storage.CorrelationRuleChange{New: &part}, some)
	if _, err := r.gw.CreateCorrelationRule(r.ctx, "", part, r.all, some); err != nil {
		t.Errorf("a save by somebody who may not open the receiver = %v, want it kept", err)
	}
	if _, err := r.gw.UpdateCorrelationRule(r.ctx, "", part.Name, storage.CorrelationRulePatch{When: new(onBattery + " ")}, storage.CorrelationInclude{Read: some}, r.all); err != nil {
		t.Errorf("a change by somebody who may not open the receiver = %v, want it kept", err)
	}
	// A camera reports one value of it, so a rule may read it whole again.
	r.charge(t, "strip-1", "", 0.5)
	if err := save(onBattery); err != nil {
		t.Errorf("a key one component reports whole = %v", err)
	}
}

// Over the alarms that have cleared, a preview goes by the connections there were
// then, not by those there are now, and says how many it could not ask.
func TestAPreviewOverClosedAlarmsGoesByTheConnectionsOfThen(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	r.cameras(t, map[string]float64{"moved-away": -1, "moved-here": -1})
	ago := func(a *storage.Alarm, opened, cleared time.Duration) {
		t.Helper()
		if _, err := r.conn.Exec(r.ctx, `update alarm set raised_at = now() - make_interval(secs => $2), cleared_at = now() - make_interval(secs => $3) where id = $1::uuid`, a.ID, opened.Seconds(), cleared.Seconds()); err != nil {
			t.Fatal(err)
		}
	}
	strip := r.down(t, "strip-1")
	away, here := r.down(t, "moved-away"), r.down(t, "moved-here")
	ago(strip, 5*time.Hour, 4*time.Hour)
	ago(away, 5*time.Hour-time.Minute, 4*time.Hour)
	ago(here, 5*time.Hour-time.Minute, 4*time.Hour)
	// One was unplugged two hours ago, and the other plugged in then.
	for _, sql := range []string{
		`update connection_relationship set created_at = now() - interval '9 hours'`,
		`update connection_relationship set ended_at = now() - interval '2 hours' where to_component_id = '` + r.comps["moved-away"] + `'`,
		`update connection_relationship set created_at = now() - interval '2 hours' where to_component_id = '` + r.comps["moved-here"] + `'`,
		`delete from connection_edge where dependent_component_id = '` + r.comps["moved-away"] + `'`,
	} {
		if _, err := r.conn.Exec(r.ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	spec := powerRule("")
	p := r.preview(t, storage.CorrelationRuleChange{New: &spec}, r.all)
	if p.Open.Total != 0 || p.Closed.Evaluated != 3 || p.Closed.Total != 1 || p.Closed.Moves[0].AlarmID != away.ID || p.Closed.Moves[0].To.AlarmID != strip.ID || p.HostLinksUnknown {
		t.Errorf("the preview says %+v of the closed alarms, want the one that was on the strip then grouped, of three", p.Closed)
	}
	// A reader of some of it is told what follows from that much, and no more.
	for _, c := range []struct {
		of           []string
		asked, moved int
	}{{[]string{"moved-away", "strip-1"}, 2, 1}, {[]string{"moved-away"}, 1, 0}} {
		var some scope.Set
		for _, name := range c.of {
			some.IDs = append(some.IDs, r.comps[name])
		}
		if p := r.preview(t, storage.CorrelationRuleChange{New: &spec}, some); p.Closed.Evaluated != c.asked || p.Closed.Total != c.moved {
			t.Errorf("a reader of %v is told %+v of the closed alarms, want %d asked and %d grouped", c.of, p.Closed, c.asked, c.moved)
		}
	}
	spec.When = onBattery
	if p = r.preview(t, storage.CorrelationRuleChange{New: &spec}, r.all); p.Closed.Total != 0 || p.Closed.NotSaved != 1 {
		t.Errorf("with a when they saved nothing for: %+v, want one that could not be asked", p.Closed)
	}
	spec.When, spec.Relationship.Protocols = "", []string{"host"}
	if p = r.preview(t, storage.CorrelationRuleChange{New: &spec}, r.all); !p.HostLinksUnknown {
		t.Error("the preview does not say that removed host links are missing")
	}
	// A reader of neither camera is told of no alarm.
	if p = r.preview(t, storage.CorrelationRuleChange{New: &spec}, scope.Set{IDs: []string{r.comps["switch-1"]}}); p.Closed.Evaluated != 0 || p.Closed.Total != 0 {
		t.Errorf("a reader of the switch alone is told %+v", p.Closed)
	}
}

// A when that fails, here for running too long, never groups and never keeps an
// alarm from opening. The preview says it failed.
func TestAWhenThatFailsGroupsNothing(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	r.cameras(t, map[string]float64{"camera": -1})
	long := `let x0 = event.product + "xxxxxxxx"; ` // and each let after it doubles the text
	for i := range 30 {
		long += fmt.Sprintf("let x%d = x%d + x%d; ", i+1, i, i)
	}
	long += `len(x30) > 0`
	r.own(t, powerRule(long))
	r.down(t, "strip-1")
	a := r.down(t, "camera")
	if got := r.root(t, a); got != "" || r.sent(t)[a.ID] == 0 {
		t.Errorf("the camera is under %q, want it alone and told of", got)
	}
	p := r.preview(t, storage.CorrelationRuleChange{Ref: "camera-lost-power", Patch: storage.CorrelationRulePatch{TimeLimit: new(20 * time.Minute)}}, r.all)
	if p.Failed == "" || p.Open.Total != 0 {
		t.Errorf("the preview says %+v, want nothing moved and why the rule failed", p)
	}
}

// A value is saved only for a rule that is on, so a new rule that reads one
// previews as grouping nothing. Without its when it shows the most it could group,
// as the guide says.
func TestAPreviewOfANewRuleThatReadsAValueNeedsItsWhenLeftOut(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	r.cameras(t, map[string]float64{"camera-1": 0.04})
	if _, err := r.gw.CreateCorrelationRule(r.ctx, "", powerRule(onBattery), r.all, r.all); err != nil {
		t.Fatal(err)
	}
	r.down(t, "strip-1")
	r.down(t, "camera-1")
	for when, c := range map[string]struct {
		patch *string
		total int
	}{"its own when": {nil, 0}, "no when": {new(""), 1}} {
		change := turned("camera-lost-power", true)
		change.Patch.When = c.patch
		p, err := r.gw.PreviewCorrelationRule(r.ctx, change, r.all, &storage.RecipientView{All: true})
		if err != nil || p.Open.Total != c.total {
			t.Errorf("with %s the preview = %+v, %v, want %d grouped", when, p, err, c.total)
		}
	}
}
