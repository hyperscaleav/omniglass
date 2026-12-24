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
	lists := map[string][]string{}
	for _, id := range shippedDriverIDs(t) {
		sp := shippedSpec(t, id)
		if err := sp.Validate(cat); err != nil {
			t.Errorf("shipped driver %s: %v", id, err)
		}
		lists[id] = sp.Identity
		for _, p := range sp.Polls {
			for _, em := range p.Emits {
				if slices.Contains(identifying, em.Name) && !slices.Contains(sp.Identity, em.Name) {
					t.Errorf("driver %s reads %s and does not list it under identity", id, em.Name)
				}
			}
		}
	}
	for id, want := range map[string][]string{
		"kestrel-api":            {"serial-number", "mac-address"},
		"ucc-rooms":              {"account-id", "serial-number", "mac-address"},
		"scheduling-service-api": {"account-id"},
		"recording-service-api":  {"account-id"},
		"support-desk-api":       {"account-id"},
	} {
		if !slices.Equal(lists[id], want) {
			t.Errorf("driver %s identity = %v, want %v", id, lists[id], want)
		}
	}
}
