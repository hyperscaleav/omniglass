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
// systems its service manages, never on the service's own page.
func TestShippedDriversStar(t *testing.T) {
	cat := loadShippedCatalog(t)
	for _, id := range shippedDriverIDs(t) {
		sp := shippedSpec(t, id)
		if len(sp.Stars) == 0 && !sp.PushedOnly() {
			t.Errorf("shipped driver %s stars no key; star the values an operator reads at a glance", id)
			continue
		}
		if err := sp.Validate(cat); err != nil {
			t.Errorf("shipped driver %s: %v", id, err)
		}
	}
}

// shippedDriverIDs is every shipped and lab driver that carries a spec.
func shippedDriverIDs(t *testing.T) []string {
	t.Helper()
	var doc driversDoc
	if err := yaml.Unmarshal(driversYAML, &doc); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, d := range doc.Drivers {
		if len(d.Spec) > 0 {
			ids = append(ids, d.ID)
		}
	}
	for _, d := range labcatalog.Drivers() {
		if len(d.Spec) > 0 {
			ids = append(ids, d.Name)
		}
	}
	if len(ids) == 0 {
		t.Fatal("no shipped driver carries a spec; the seed did not parse")
	}
	return ids
}
