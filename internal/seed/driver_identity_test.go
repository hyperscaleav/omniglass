package seed

import (
	"slices"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/driver"
)

// TestShippedDriversSayWhatIdentifiesAComponent: a shipped or lab driver lists
// an identity only where it says something the default does not (#4039), and one
// that reads an account ID does, or its component's page never shows it.
func TestShippedDriversSayWhatIdentifiesAComponent(t *testing.T) {
	cat := loadShippedCatalog(t)
	for _, id := range shippedDriverIDs(t) {
		sp := shippedSpec(t, id)
		if err := sp.Validate(cat); err != nil {
			t.Errorf("shipped driver %s: %v", id, err)
		}
		if sp.ListsIdentity() && !slices.ContainsFunc(sp.Identity, func(k string) bool {
			return !slices.ContainsFunc(driver.DefaultIdentity, func(d driver.DefaultKey) bool { return d.Key == k })
		}) {
			t.Errorf("driver %s lists %v, which the default already says: drop it", id, sp.Identity)
		}
		for _, p := range sp.Polls {
			for _, em := range p.Emits {
				if em.Name == "account-id" && !slices.Contains(sp.Identity, em.Name) {
					t.Errorf("driver %s reads %s and does not list it under identity", id, em.Name)
				}
			}
		}
	}
}
