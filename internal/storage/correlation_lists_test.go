package storage_test

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/correlate"
	"github.com/hyperscaleav/omniglass/internal/migrate"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// A correlation rule lists the events on each side (#4591, ADR-4591): any event
// of one side pairs with any of the other, and what it grouped names the pair.

func reachEvent() storage.CorrelationEvent {
	return storage.CorrelationEvent{SampleKey: correlate.ReachableKey}
}

func signalEvent() storage.CorrelationEvent {
	return storage.CorrelationEvent{SampleKey: correlate.SignalKey}
}

func related(events ...storage.CorrelationEvent) []storage.CorrelationRelated {
	out := make([]storage.CorrelationRelated, len(events))
	for i, e := range events {
		out[i] = storage.CorrelationRelated{CorrelationEvent: e}
	}
	return out
}

// twoByTwo is a rule with two events on each side, over the network.
func twoByTwo() storage.CorrelationRuleSpec {
	return storage.CorrelationRuleSpec{
		Name:         "two-by-two",
		Event:        []storage.CorrelationEvent{signalEvent(), reachEvent()},
		Related:      related(signalEvent(), reachEvent()),
		Relationship: storage.CorrelationRelationship{Side: "upstream", Protocols: []string{"network"}},
		TimeLimit:    10 * time.Minute,
		Type:         storage.CorrelationCausedBy,
	}
}

func (r *causeRig) noShippedRules(t *testing.T) {
	t.Helper()
	if _, err := r.conn.Exec(r.ctx, `update correlation_rule set enabled = false`); err != nil {
		t.Fatal(err)
	}
}

// failsWith opens the alarm of one of the two events on comp.
func (r *causeRig) failsWith(t *testing.T, comp, key string) *storage.Alarm {
	t.Helper()
	if key == correlate.SignalKey {
		return r.noSignal(t, comp)
	}
	return r.down(t, comp)
}

func TestTwoEventsOnEachSideGroupAllFourPairs(t *testing.T) {
	t.Parallel()
	keys := []string{correlate.ReachableKey, correlate.SignalKey}
	for _, up := range keys {
		for _, down := range keys {
			t.Run(down+" under "+up, func(t *testing.T) {
				t.Parallel()
				r := newCauseRig(t)
				r.noShippedRules(t)
				r.own(t, twoByTwo())
				cause := r.failsWith(t, "switch-1", up)
				got := r.alarm(t, "display-1", r.failsWith(t, "display-1", down).ID)
				if got.Cause == nil || got.Cause.AlarmID != cause.ID || got.Cause.RuleName != "two-by-two" {
					t.Fatalf("cause = %+v, want the switch's alarm by two-by-two", got.Cause)
				}
				if got.Cause.EventKey != down || got.Cause.RelatedKey != up {
					t.Errorf("the pair named is %s under %s, want %s under %s", got.Cause.EventKey, got.Cause.RelatedKey, down, up)
				}
			})
		}
	}
}

// An event neither list names is grouped by nothing and explains nothing.
func TestAnEventOnNeitherListIsNotGrouped(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	r.noShippedRules(t)
	r.own(t, twoByTwo())
	r.wornLamp(t, "switch-1")
	early := r.down(t, "display-1")
	if got := r.root(t, early); got != "" {
		t.Errorf("under a worn lamp alone, the display's outage is under %q, want none", got)
	}
	r.down(t, "switch-1")
	if got := r.root(t, r.wornLamp(t, "display-1")); got != "" {
		t.Errorf("the display's worn lamp is under %q, want none: no list names its value", got)
	}
}

func TestARefusalNamesTheEntry(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	for _, c := range []struct {
		name   string
		change func(*storage.CorrelationRuleSpec)
		want   string
	}{
		{"no event", func(s *storage.CorrelationRuleSpec) { s.Event = nil }, "event: name at least one"},
		{"no related event", func(s *storage.CorrelationRuleSpec) { s.Related = nil }, "related_event: name at least one"},
		{"an entry with nothing", func(s *storage.CorrelationRuleSpec) { s.Related[1] = storage.CorrelationRelated{} }, "related_event 2"},
		{"a related event that opens no alarm", func(s *storage.CorrelationRuleSpec) {
			s.Related[1].CorrelationEvent = storage.CorrelationEvent{EventType: "rule-fired"}
		}, "related_event 2: event_type"},
		{"a value nobody registered", func(s *storage.CorrelationRuleSpec) { s.Event[1].SampleKey = "no-such-value" }, "event 2: sample_key"},
		{"an event listed twice", func(s *storage.CorrelationRuleSpec) { s.Event[1] = s.Event[0] }, "event 2: the same event as event 1"},
		{"a related event listed twice with another setting", func(s *storage.CorrelationRuleSpec) {
			s.Related[1] = s.Related[0]
			s.Related[1].AlarmEffect = "outage"
		}, "related_event 2: the same event as related_event 1"},
		{"same_port off the depended-on side", func(s *storage.CorrelationRuleSpec) { s.Event[1].SamePort = true }, "event 2: same_port"},
		{"same_port on a value of no port", func(s *storage.CorrelationRuleSpec) { s.Related[1].SamePort = true }, "related_event 2: same_port"},
	} {
		s := twoByTwo()
		c.change(&s)
		_, err := r.gw.CreateCorrelationRule(r.ctx, "", s, r.all, r.all)
		if !errors.Is(err, storage.ErrCorrelationRuleInvalid) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want a refusal with %q", c.name, err, c.want)
		}
	}
}

// A preview and the answer to why an alarm stands alone name the pair.
func TestAPreviewAndAnExplanationNameThePair(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	r.noShippedRules(t)
	r.own(t, twoByTwo())
	r.enable(t, "two-by-two", false)
	cause := r.noSignal(t, "switch-1")
	child := r.down(t, "display-1")

	on := true
	p := r.preview(t, storage.CorrelationRuleChange{Ref: "two-by-two", Patch: storage.CorrelationRulePatch{Enabled: &on}}, r.all)
	var moves []storage.CorrelationMove
	for _, m := range p.Open.Moves {
		if m.AlarmID == child.ID {
			moves = append(moves, m)
		}
	}
	if len(moves) != 1 || moves[0].EventKey != correlate.ReachableKey || moves[0].RelatedKey != correlate.SignalKey {
		t.Errorf("the preview's move = %+v, want the pair reachable under signal", moves)
	}

	// Switched on for new alarms alone, and the cause is older than the limit:
	// the explanation names the alarm the rule looked at, and by which pair.
	r.enable(t, "two-by-two", true)
	r.opened(t, cause, time.Hour)
	late := r.down(t, "display-2")
	_, verdicts, err := r.gw.ExplainAlarm(r.ctx, r.comps["display-2"], late.ID, r.all)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(verdicts, func(v storage.CorrelationVerdict) bool { return v.RuleName == "two-by-two" })
	if i < 0 {
		t.Fatalf("no verdict for two-by-two in %+v", verdicts)
	}
	if v := verdicts[i]; v.AlarmID != cause.ID || v.EventKey != correlate.ReachableKey || v.RelatedKey != correlate.SignalKey {
		t.Errorf("the verdict = %+v, want the switch's alarm by reachable under signal", v)
	}
}

// A related_to rule links an event of either list to one of the other.
func TestARelatedRuleReadsEveryEntry(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	spec := storage.CorrelationRuleSpec{
		Name:      "either",
		Event:     []storage.CorrelationEvent{noSignalEvent, {EventType: "test-button-pressed"}},
		Related:   related(storage.CorrelationEvent{EventType: "test-firmware-changed"}, reachEvent()),
		TimeLimit: 10 * time.Minute,
		Type:      storage.CorrelationRelatedTo,
	}
	if _, err := f.gw.CreateCorrelationRule(f.ctx, "", spec, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	f.enable(t, "either", true)
	f.event(t, "display-1", "test-firmware-changed", "updated", time.Minute)
	f.event(t, "display-1", "test-button-pressed", "pressed", 0)
	f.event(t, "display-2", "test-button-pressed", "pressed elsewhere", 0)
	f.link(t)
	wantRelated(t, "the press", f.related(t, "pressed"), "updated")
	wantRelated(t, "the press with no related event on its component", f.related(t, "pressed elsewhere"))
	gone := f.down(t, "display-2")
	quiet := f.noSignal(t, "display-2")
	f.link(t)
	if got := f.ofAlarm(t, quiet.ID, f.all); len(got) != 1 || got[0].AlarmID != gone.ID {
		t.Errorf("the signal alarm is related to %+v, want the outage of its component", got)
	}
}

// The first of the two migrations that carry rules into lists.
const listsVersion = "20270101194401"

// Saved rules, their earlier forms and the alarms they grouped are carried into
// the lists.
func TestTheUpgradeCarriesRulesIntoLists(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	dsn := storagetest.NewDSN(t)
	// Seeded first: an alarm names a severity and a component a product.
	gw, err := storage.NewPG(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	if err := seed.Run(t.Context(), gw); err != nil {
		t.Fatal(err)
	}
	// No shipped alarm rule reads a signal.
	if _, err := gw.CreateEventRule(t.Context(), "", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "no-signal", SampleKey: correlate.SignalKey,
		Fire: criteria("eq", "absent"), Clear: ptrCriteria(criteria("eq", "present")), Severity: "high"}, scope.Set{All: true}); err != nil {
		t.Fatal(err)
	}
	if err := migrate.RollbackBelow(dsn, listsVersion); err != nil {
		t.Fatalf("roll back below the lists: %v", err)
	}
	conn := connectDSN(t, dsn)
	exec := func(sql string) {
		t.Helper()
		if _, err := conn.Exec(t.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}
	exec(`insert into correlation_rule (id, namespace, name, event_sample_key, related_sample_key, related_alarm_effect, related_caused, side, protocols, same_port, time_limit, type, enabled) values
		('00000000-0000-0000-0000-000000000001', 'local', 'port-up', 'endpoint-reachable', 'link-state', '', null, 'upstream', '{network}', true, interval '1 minute', 'caused_by', true),
		('00000000-0000-0000-0000-000000000002', 'local', 'port-down', 'link-state', 'endpoint-reachable', 'outage', true, 'downstream', '{network}', true, interval '1 minute', 'caused_by', false)`)
	exec(`insert into past_correlation_rule (rule_id, rule_name, event_sample_key, related_sample_key, related_alarm_effect, related_caused, side, protocols, same_port, time_limit, "when", rule_official, since, until, replaced_at) values
		('00000000-0000-0000-0000-000000000001', 'port-up', 'signal-state', 'link-state', '', null, 'upstream', '{network}', true, interval '1 minute', '', false, 0, 2, now())`)
	exec(`insert into component (name, product_id) values ('c', (select id from product limit 1))`)
	// Alarms of each value, each opened by an event rule that reads it.
	// earlier: grouped under the rule's earlier form. current: by the rule as it
	// is. changed and moved: by a form nothing keeps any more, about another value
	// than the rule now names, on their own side and on the cause's. done: grouped
	// by the rule as it is, and cleared.
	exec(`insert into alarm (id, owner_kind, component_id, severity, message, dedup_key, raised_by_rule_id)
		select v.id::uuid, 'component', c.id, 'high', v.m, v.m, (select r.id from component_event_rule r where r.sample_key = v.key order by r.name limit 1)
		from component c, (values
			('00000000-0000-0000-0000-00000000000a', 'cause-link', 'link-state'),
			('00000000-0000-0000-0000-00000000000b', 'cause-reach', 'endpoint-reachable')) v(id, m, key)`)
	exec(`insert into alarm (owner_kind, component_id, severity, message, dedup_key, raised_by_rule_id, cause_alarm_id, cause_component_id, correlation_rule_id, correlation_version)
		select 'component', c.id, 'high', v.m, v.m, (select r.id from component_event_rule r where r.sample_key = v.key order by r.name limit 1),
			v.cause::uuid, c.id, '00000000-0000-0000-0000-000000000001', v.n
		from component c, (values
			('earlier', 'signal-state', '00000000-0000-0000-0000-00000000000a', 1),
			('current', 'endpoint-reachable', '00000000-0000-0000-0000-00000000000a', 5),
			('changed', 'signal-state', '00000000-0000-0000-0000-00000000000a', 5),
			('moved', 'endpoint-reachable', '00000000-0000-0000-0000-00000000000b', 5)) v(m, key, cause, n)`)
	exec(`insert into alarm (owner_kind, component_id, severity, message, dedup_key, raised_by_rule_id, cause_alarm_id, cause_component_id, correlation_rule_id, correlation_version, cleared_at)
		select 'component', c.id, 'high', 'done', 'done', (select r.id from component_event_rule r where r.sample_key = 'endpoint-reachable' order by r.name limit 1),
			'00000000-0000-0000-0000-00000000000a', c.id, '00000000-0000-0000-0000-000000000001', 5, now()
		from component c`)
	exec(`insert into audit_log (verb, resource, resource_id, new) values ('create', 'correlation_rule', 'x',
		'{"event": {"sample_key": "link-state"}, "related_event": {"sample_key": "endpoint-reachable", "caused": true}, "relationship": {"side": "downstream", "protocols": ["network"], "same_port": true}}')`)

	const images = `select coalesce(old::text, '') || coalesce(new::text, '') from audit_log where resource = 'correlation_rule'`
	written := textRows(t, conn, images)
	for range 2 {
		if err := migrate.Run(dsn); err != nil {
			t.Fatal(err)
		}
	}
	same(t, "rules", textRows(t, conn, `select name || ' ' || events::text || ' ' || related_events::text from correlation_rule where namespace = 'local' order by name desc`),
		`port-up [{"sample_key": "endpoint-reachable"}] [{"same_port": true, "sample_key": "link-state"}]`,
		`port-down [{"same_port": true, "sample_key": "link-state"}] [{"caused": true, "sample_key": "endpoint-reachable", "alarm_effect": "outage"}]`)
	same(t, "earlier forms", textRows(t, conn, `select events::text || ' ' || related_events::text from past_correlation_rule`),
		`[{"sample_key": "signal-state"}] [{"same_port": true, "sample_key": "link-state"}]`)
	same(t, "alarms", textRows(t, conn, `select message || ' ' || coalesce(cause_event_key || ' ' || cause_related_key, 'no pair') from alarm where cause_alarm_id is not null order by message`),
		"changed no pair", "current endpoint-reachable link-state", "done no pair", "earlier signal-state link-state", "moved no pair")
	// The audit history is a record of what was written: the upgrade leaves it.
	same(t, "audit history", textRows(t, conn, images), written...)
	// A cleared alarm still names its rule, with no pair, as one kept before.
	after, err := storage.NewPG(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(after.Close)
	alarms, err := after.ListAlarms(t.Context(), "c", storage.AlarmFilter{IncludeCleared: true})
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(alarms, func(a storage.Alarm) bool { return a.Message == "done" })
	if i < 0 || alarms[i].Cause == nil || alarms[i].Cause.RuleName != "port-up" || alarms[i].Cause.EventKey != "" || alarms[i].Cause.RelatedKey != "" {
		t.Errorf("the cleared alarm = %+v, want its cause by port-up with no pair", alarms)
	}
}
