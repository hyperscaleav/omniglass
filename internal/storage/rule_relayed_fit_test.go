package storage_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A platform that lists devices and sends each one a platform state.
const relayingSpec = `{"version": 1, "transport": "tcp",
	"inputs": [{"name": "host", "kind": "string", "required": true}, {"name": "port", "kind": "number", "default": "4998"}],
	"polls": [{"name": "devices", "schedule": {"every": "30s"}, "request": {"line": "DEVICES"}, "emits": [{"name": "platform-state", "extract": {"regex": "^(.*)$"}}]}],
	"provides": [{"type": "manages", "instances": "records", "for": "component", "values": ["platform-state"],
		"record_key": {"key": "ucc-room-id", "unique": true}}]}`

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
