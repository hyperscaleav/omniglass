package seed

import (
	"slices"
	"testing"
)

// identifying is what tells one component from every other of its kind.
// A hostname is one too, but a codec's or a processor's is only its own name again,
// so listing it is the driver author's choice.
var identifying = []string{"serial-number", "account-id", "mac-address"}

// TestShippedDriversSayWhatIdentifiesAComponent: a shipped or lab driver that
// reads one of the identifying keys lists it (#4039), or its component's page
// opens without the serial number a vendor asks for.
func TestShippedDriversSayWhatIdentifiesAComponent(t *testing.T) {
	cat := loadShippedCatalog(t)
	for _, id := range shippedDriverIDs(t) {
		sp := shippedSpec(t, id)
		if err := sp.Validate(cat); err != nil {
			t.Errorf("shipped driver %s: %v", id, err)
		}
		for _, p := range sp.Polls {
			for _, em := range p.Emits {
				if slices.Contains(identifying, em.Name) && !slices.Contains(sp.Identity, em.Name) {
					t.Errorf("driver %s reads %s and does not list it under identity", id, em.Name)
				}
			}
		}
	}
}
