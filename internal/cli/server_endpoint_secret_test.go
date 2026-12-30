package cli

import (
	"fmt"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The start-up warning about endpoints that hold a secret by name (#820) is one
// line, however many there are.
func TestFirstNamedSecretsIsOneShortLine(t *testing.T) {
	var many []storage.EndpointSecretByName
	for i := range 2000 {
		many = append(many, storage.EndpointSecretByName{Endpoint: fmt.Sprintf("amp-%d/snmp", i), Input: "community", Name: "comm"})
	}
	if got, want := firstNamedSecrets(many[:2]), "amp-0/snmp community=comm, amp-1/snmp community=comm"; got != want {
		t.Errorf("two endpoints: %q, want %q", got, want)
	}
	got := firstNamedSecrets(many)
	if !strings.HasSuffix(got, "amp-4/snmp community=comm, and 1995 more") || strings.Contains(got, "amp-5/") {
		t.Errorf("2000 endpoints: %q, want the first five and the count of the rest", got)
	}
}
