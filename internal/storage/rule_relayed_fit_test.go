package storage_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A platform that lists devices and sends each one a platform state.
const relayingSpec = `{"version": 1, "transport": "tcp",
	"inputs": [{"name": "host", "kind": "string", "required": true}, {"name": "port", "kind": "number", "default": "4998"}],
	"polls": [{"name": "devices", "schedule": {"every": "30s"}, "request": {"line": "DEVICES"}, "emits": [{"name": "platform-state", "extract": {"regex": "^(.*)$"}}]}],
	"provides": [{"type": "manages", "instances": "records", "for": "component", "values": ["platform-state"],
		"record_key": {"key": "ucc-room-id", "unique": true}}]}`

// The same platform, sending a number: a calc rule reads numbers.
const relayingMetricSpec = `{"version": 1, "transport": "tcp",
	"inputs": [{"name": "host", "kind": "string", "required": true}, {"name": "port", "kind": "number", "default": "4998"}],
	"polls": [{"name": "devices", "schedule": {"every": "30s"}, "request": {"line": "DEVICES"}, "emits": [{"name": "room-temperature", "extract": {"regex": "^(.*)$"}}]}],
	"provides": [{"type": "manages", "instances": "records", "for": "component", "values": ["room-temperature"],
		"record_key": {"key": "ucc-room-id", "unique": true}}]}`

// relayingHost gives ucc-cloud a driver built from spec, so it sends values to
// the components it manages.
func relayingHost(t *testing.T, f relFixture, spec string) {
	t.Helper()
	all := scope.Set{All: true}
	if _, err := f.gw.CreateDriver(f.ctx, "", storage.Driver{Name: "relaying", Label: "Relaying", Version: "1.0.0", Spec: []byte(spec)}); err != nil {
		t.Fatal(err)
	}
	name := "relaying"
	host := "ucc-cloud"
	if _, err := f.gw.CreateEndpoint(f.ctx, "", storage.EndpointSpec{Driver: &name, Component: &host, Inputs: map[string]string{"host": "10.20.9.60"}}, all); err != nil {
		t.Fatal(err)
	}
}

// A rule can watch a value a component gets from another component (#3766): a
// component is fit for a key its manager's driver sends to it, while the
// manager is live, and for no other key.
func TestARuleBindsToAValueARelationshipBrings(t *testing.T) {
	t.Parallel()
	f := managedFixture(t, "codec-a", "codec-b")
	all := scope.Set{All: true}
	if _, err := f.gw.CreateDriver(f.ctx, "", storage.Driver{Name: "relaying", Label: "Relaying", Version: "1.0.0", Spec: []byte(relayingSpec)}); err != nil {
		t.Fatal(err)
	}
	name := "relaying"
	host := "ucc-cloud"
	if _, err := f.gw.CreateEndpoint(f.ctx, "", storage.EndpointSpec{Driver: &name, Component: &host, Inputs: map[string]string{"host": "10.20.9.60"}}, all); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"platform-state", "lamp-state"} {
		if _, err := f.gw.CreateEventRule(f.ctx, "", storage.EventRuleSpec{Name: "rule-" + key, SampleKey: key,
			Fire: criteria("eq", "failed"), FireEventType: "rule-fired"}, all); err != nil {
			t.Fatalf("create rule %s: %v", key, err)
		}
	}
	// A second rule on the same key, bound to the same component only after the
	// relationship ends, so that bind is decided by the end alone.
	if _, err := f.gw.CreateEventRule(f.ctx, "", storage.EventRuleSpec{Name: "rule-later-platform-state", SampleKey: "platform-state",
		Fire: criteria("eq", "failed"), FireEventType: "rule-fired"}, all); err != nil {
		t.Fatal(err)
	}
	bind := func(rule, comp string) error {
		_, err := f.gw.CreateEventRuleBinding(f.ctx, "", rule, storage.EventRuleBindingSpec{Component: comp}, all, all)
		return err
	}
	// Nothing joins them yet: refused, naming the key.
	if err := bind("rule-platform-state", "codec-a"); !errors.Is(err, storage.ErrEventRuleBindingUnfit) || !strings.Contains(err.Error(), `"platform-state"`) {
		t.Fatalf("before any relationship: %v, want ErrEventRuleBindingUnfit naming platform-state", err)
	}
	rel, err := f.gw.CreateRelationship(f.ctx, f.actor, manage("ucc-cloud", "D-1", "codec-a"), allRelScopes())
	if err != nil {
		t.Fatal(err)
	}
	if err := bind("rule-platform-state", "codec-a"); err != nil {
		t.Errorf("a key its manager sends: %v, want it bound", err)
	}
	if err := bind("rule-platform-state", "codec-b"); !errors.Is(err, storage.ErrEventRuleBindingUnfit) {
		t.Errorf("a component nothing manages: %v, want ErrEventRuleBindingUnfit", err)
	}
	if err := bind("rule-lamp-state", "codec-a"); !errors.Is(err, storage.ErrEventRuleBindingUnfit) || !strings.Contains(err.Error(), `"lamp-state"`) {
		t.Errorf("a key its manager does not send: %v, want ErrEventRuleBindingUnfit naming lamp-state", err)
	}
	// Once the relationship ends the key is no longer one it gets.
	if err := f.gw.EndRelationship(f.ctx, f.actor, rel.ID, allRelScopes()); err != nil {
		t.Fatal(err)
	}
	if err := bind("rule-later-platform-state", "codec-a"); !errors.Is(err, storage.ErrEventRuleBindingUnfit) {
		t.Errorf("after the relationship ended: %v, want ErrEventRuleBindingUnfit", err)
	}
}

// A calc rule reads a value a component gets from its manager by the same
// check (#3766): it binds to the managed component, not to one nothing manages.
func TestACalcRuleBindsToAValueARelationshipBrings(t *testing.T) {
	t.Parallel()
	f := managedFixture(t, "codec-a", "codec-b")
	all := scope.Set{All: true}
	relayingHost(t, f, relayingMetricSpec)
	if _, err := f.gw.CreateMetricType(f.ctx, "", storage.MetricTypeSpec{Name: "avg-temp", DataType: "float"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.CreateCalcRule(f.ctx, "", storage.CalcRuleSpec{Name: "relayed-mean", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "t", Key: "room-temperature"}}, Reduce: rules.CalcReduce{Expr: "avg(t)"}, OutputKey: "avg-temp"}, all); err != nil {
		t.Fatal(err)
	}
	bind := func(comp string) error {
		_, err := f.gw.CreateCalcRuleBinding(f.ctx, "", "component", "relayed-mean",
			storage.CalcRuleBindingSpec{CalcRulePoint: storage.CalcRulePoint{Component: comp}}, all, all, all)
		return err
	}
	if err := bind("codec-a"); !errors.Is(err, storage.ErrCalcRuleBindingUnfit) || !strings.Contains(err.Error(), "room-temperature") {
		t.Fatalf("before any relationship: %v, want ErrCalcRuleBindingUnfit naming room-temperature", err)
	}
	if _, err := f.gw.CreateRelationship(f.ctx, f.actor, manage("ucc-cloud", "D-1", "codec-a"), allRelScopes()); err != nil {
		t.Fatal(err)
	}
	if err := bind("codec-a"); err != nil {
		t.Errorf("a key its manager sends: %v, want it bound", err)
	}
	if err := bind("codec-b"); !errors.Is(err, storage.ErrCalcRuleBindingUnfit) {
		t.Errorf("a component nothing manages: %v, want ErrCalcRuleBindingUnfit", err)
	}
}

// The bound rule does its work: the value the manager sends lands on the
// managed component, and the rule opens an alarm there when it crosses the line.
func TestABoundRuleRaisesAnAlarmOnAValueARelationshipBrings(t *testing.T) {
	t.Parallel()
	f := managedFixture(t, "codec-a")
	all := scope.Set{All: true}
	relayingHost(t, f, relayingSpec)
	if _, err := f.gw.CreateRelationship(f.ctx, f.actor, manage("ucc-cloud", "D-1", "codec-a"), allRelScopes()); err != nil {
		t.Fatal(err)
	}
	rule, err := f.gw.CreateEventRule(f.ctx, "", storage.EventRuleSpec{Name: "platform-failed", SampleKey: "platform-state",
		Fire: criteria("eq", "failed"), FireEventType: "rule-fired", Severity: "warning", Message: "Platform failed"}, all)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.CreateEventRuleBinding(f.ctx, "", rule.Name, storage.EventRuleBindingSpec{Component: "codec-a"}, all, all); err != nil {
		t.Fatal(err)
	}
	f.gw.EventKicks() // the server drives: a landing evaluates nothing itself
	manager, err := f.gw.GetComponent(f.ctx, "ucc-cloud", all)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.gw.InsertPropertySamples(f.ctx, storage.FanoutWriter(manager.ID), []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: "codec-a",
		Key: "platform-state", Value: "failed", TS: time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
	if err := f.gw.EventTick(f.ctx); err != nil {
		t.Fatal(err)
	}
	alarms, err := f.gw.ListAlarms(f.ctx, "codec-a", storage.AlarmFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(alarms) != 1 {
		t.Fatalf("%d alarms on codec-a after the platform sent failed, want the rule's one", len(alarms))
	}
	if alarms[0].RaisedByRuleID == nil || *alarms[0].RaisedByRuleID != rule.ID {
		t.Errorf("the alarm was raised by rule %v, want %s", alarms[0].RaisedByRuleID, rule.ID)
	}
}
