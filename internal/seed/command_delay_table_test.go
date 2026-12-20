package seed

import (
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/hyperscaleav/omniglass/internal/labcatalog"
)

// A shipped command type that delays its settlement does so on a target some
// driver reads as a table (#2891): the delay waits for a complete read of the
// instance, so a target nothing reads as one could never settle. The boot
// seed checked its own drivers while it shipped the one that reads outlet
// state; that driver is the lab's now (ADR-3250), so the check holds the
// shipped command types against every driver the binary carries, the shipped
// and the lab's.
func TestShippedDelayedCommandTypesTargetATableRead(t *testing.T) {
	var cmds struct {
		CommandTypes []struct {
			Name               string         `yaml:"name"`
			TargetPropertyType string         `yaml:"target_property_type"`
			TargetMetricType   string         `yaml:"target_metric_type"`
			SettleAfterSeconds *int           `yaml:"settle_after_seconds"`
			ValueMap           map[string]any `yaml:"value_map"`
		} `yaml:"command_types"`
	}
	if err := yaml.Unmarshal(commandTypesYAML, &cmds); err != nil {
		t.Fatal(err)
	}
	var shipped driversDoc
	if err := yaml.Unmarshal(driversYAML, &shipped); err != nil {
		t.Fatal(err)
	}
	specs := []map[string]any{}
	for _, d := range shipped.Drivers {
		specs = append(specs, d.Spec)
	}
	for _, d := range labcatalog.Drivers() {
		specs = append(specs, d.Spec)
	}
	tables := tableKeys(specs)
	delayed := 0
	for _, c := range cmds.CommandTypes {
		if c.SettleAfterSeconds == nil && !valueMapWaits(c.ValueMap) {
			continue
		}
		delayed++
		if target := c.TargetPropertyType + c.TargetMetricType; !tables[target] {
			t.Errorf("command type %q delays its settlement on %q, which no driver reads as a table", c.Name, target)
		}
	}
	if delayed == 0 {
		t.Fatal("no shipped command type delays its settlement; the check checked nothing")
	}
}

// tableKeys is every key a driver reads as a table: an snmp walk, or a
// records poll with no identity.
func tableKeys(specs []map[string]any) map[string]bool {
	keys := map[string]bool{}
	for _, spec := range specs {
		polls, _ := spec["polls"].([]any)
		for _, p := range polls {
			poll, _ := p.(map[string]any)
			req, _ := poll["request"].(map[string]any)
			_, walk := req["walk"]
			_, records := poll["records"]
			_, identity := poll["record_key"]
			if !(walk || records) || identity {
				continue
			}
			emits, _ := poll["emits"].([]any)
			for _, e := range emits {
				if em, ok := e.(map[string]any); ok {
					if name, ok := em["name"].(string); ok {
						keys[name] = true
					}
				}
			}
		}
	}
	return keys
}

// valueMapWaits reports whether a value map delays any value.
func valueMapWaits(m map[string]any) bool {
	for _, v := range m {
		if e, ok := v.(map[string]any); ok && e["settle_after_seconds"] != nil {
			return true
		}
	}
	return false
}
