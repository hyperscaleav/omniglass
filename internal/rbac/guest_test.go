package rbac_test

import (
	"testing"

	"github.com/hyperscaleav/omniglass/internal/rbac"
)

// A principal is guest-only when it holds grants and every one of them is the
// guest role (#3226): the read-only principal the authn choke point refuses
// every write to. No grant at all is not guest-only (it reads nothing either,
// and the permission check already refuses it), and one grant of any other
// role is enough to make it an ordinary principal again.
func TestGuestOnly(t *testing.T) {
	cases := []struct {
		name  string
		roles []string
		want  bool
	}{
		{"no grant", nil, false},
		{"one guest grant", []string{rbac.GuestRole}, true},
		{"two guest grants", []string{rbac.GuestRole, rbac.GuestRole}, true},
		{"guest and viewer", []string{rbac.GuestRole, "viewer"}, false},
		{"viewer alone", []string{"viewer"}, false},
		{"owner", []string{"owner"}, false},
	}
	for _, c := range cases {
		if got := rbac.GuestOnly(c.roles); got != c.want {
			t.Errorf("%s: GuestOnly(%v) = %v, want %v", c.name, c.roles, got, c.want)
		}
	}
	if rbac.GuestRole != "guest" {
		t.Errorf("GuestRole = %q, want the seeded role id guest", rbac.GuestRole)
	}
}
