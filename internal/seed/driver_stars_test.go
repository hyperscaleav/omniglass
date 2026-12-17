package seed

import (
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/hyperscaleav/omniglass/internal/labcatalog"
)

// TestShippedDriversStar: every shipped and lab driver with a spec stars at
// least one key, and its stars hold to the write's rules against the shipped
// catalog (#3160), so a lab's pages open on headline values from first boot. A
// driver that only receives pushes stars none (#3633): its records land on the
// systems its service observes, never on the service's own page.
func TestShippedDriversStar(t *testing.T) {
	var doc driversDoc
	if err := yaml.Unmarshal(driversYAML, &doc); err != nil {
		t.Fatal(err)
	}
	for _, d := range labcatalog.Drivers() {
		doc.Drivers = append(doc.Drivers, struct {
			ID      string         `yaml:"id"`
			Label   string         `yaml:"label"`
			Version string         `yaml:"version"`
			Spec    map[string]any `yaml:"spec"`
		}{ID: d.Name, Label: d.Label, Version: d.Version, Spec: d.Spec})
	}
	cat := loadShippedCatalog(t)
	specs := 0
	for _, d := range doc.Drivers {
		if len(d.Spec) == 0 {
			continue
		}
		specs++
		sp := shippedSpec(t, d.ID)
		if len(sp.Stars) == 0 && !sp.PushedOnly() {
			t.Errorf("shipped driver %s stars no key; star the values an operator reads at a glance", d.ID)
			continue
		}
		if err := sp.Validate(cat); err != nil {
			t.Errorf("shipped driver %s: %v", d.ID, err)
		}
	}
	if specs == 0 {
		t.Fatal("no shipped driver carries a spec; the seed did not parse")
	}
}
