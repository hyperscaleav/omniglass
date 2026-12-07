package api

import (
	"net/http"
	"testing"
)

// guestAdmits is the read-only rule the authn choke point applies to a
// guest-only user (#3226): a request that reads is admitted (a GET or a
// HEAD, or a request gated by a <resource>:read permission whose query rides
// in a body, such as /views:run), and every other request is refused, the
// self-service lanes no permission gates included. A body-carrying request
// against the caller's own /auth/me state is a write even when its gate is a
// read (marking the inbox read writes the read marks and an audit row).
func TestGuestAdmitsReadsOnly(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, method, path, perm string
		want                     bool
	}{
		{"a list", http.MethodGet, "/locations", "location:read", true},
		{"a probe", http.MethodHead, "/webhooks/{token}", "", true},
		{"its own user", http.MethodGet, "/auth/me", "", true},
		{"views run", http.MethodPost, "/views:run", "view:read", true},
		{"a preview", http.MethodPost, "/calc-rules:preview", "rule:read", true},
		{"a system preview", http.MethodPost, "/system-calc-rules:preview", "rule:read", true},
		{"a calc binding", http.MethodPost, "/calc-rules/{namespace}/{name}/bindings", "component:update", false},
		{"a create", http.MethodPost, "/locations", "location:create", false},
		{"an acknowledge", http.MethodPost, "/alarms/{id}:acknowledge", "alarm:acknowledge", false},
		{"a subscribe", http.MethodPost, "/auth/me/action-rules", "notification:subscribe", false},
		{"its profile", http.MethodPatch, "/auth/me", "", false},
		{"its password", http.MethodPost, "/auth/me:changePassword", "", false},
		{"a token", http.MethodPost, "/auth/me/tokens", "", false},
		{"an oauth authorize", http.MethodPost, "/auth/oauth-clients/{id}:authorize", "", false},
		{"mark all read", http.MethodPost, "/auth/me/notifications:markAllRead", "notification:read", false},
		{"a delete", http.MethodDelete, "/locations/{location}", "location:delete", false},
		{"a put", http.MethodPut, "/x", "x:read", false},
	}
	for _, c := range cases {
		if got := guestAdmits(c.method, c.path, c.perm); got != c.want {
			t.Errorf("%s: guestAdmits(%s %s, %q) = %v, want %v", c.name, c.method, c.path, c.perm, got, c.want)
		}
	}
}
