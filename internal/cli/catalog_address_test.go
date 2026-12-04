package cli

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

// A catalog positional takes ns/key or a bare name (#1434, ADR-0318): ns/key
// goes straight to its two-segment route; a bare name follows the search
// path, local first and builtin when local holds no such key, by one lookup before
// the qualified call; a child key on a qualified parent resolves the same way.
func TestACatalogPositionalTakesNamespaceKeyOrABareName(t *testing.T) {
	local := map[string]bool{"/api/v1/metric-types/local/mine": true}
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.Path)
		if r.Method == http.MethodGet && len(r.URL.Path) > len("/api/v1/metric-types/local/") &&
			r.URL.Path[:len("/api/v1/metric-types/local/")] == "/api/v1/metric-types/local/" && !local[r.URL.Path] {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	for _, tc := range []struct {
		args []string
		want []string
	}{
		{[]string{"metric-type", "get", "builtin/icmp-rtt-avg"}, []string{"GET /api/v1/metric-types/builtin/icmp-rtt-avg"}},
		{[]string{"metric-type", "get", "mine"}, []string{"GET /api/v1/metric-types/local/mine", "GET /api/v1/metric-types/local/mine"}},
		{[]string{"metric-type", "get", "icmp-rtt-avg"}, []string{"GET /api/v1/metric-types/local/icmp-rtt-avg", "GET /api/v1/metric-types/builtin/icmp-rtt-avg"}},
		{[]string{"product", "metric", "delete", "local/panel", "room-temperature"}, []string{
			"GET /api/v1/metric-types/local/room-temperature", "DELETE /api/v1/products/local/panel/metrics/builtin/room-temperature"}},
	} {
		seen = nil
		out, err := runCLI(t, append(tc.args, "--server", srv.URL)...)
		if err != nil {
			t.Fatalf("%v: %v (%s)", tc.args, err, out)
		}
		if !slices.Equal(seen, tc.want) {
			t.Errorf("%v sent %v, want %v", tc.args, seen, tc.want)
		}
	}
	if _, err := runCLI(t, "metric-type", "get", "builtin/..", "--server", srv.URL); err == nil {
		t.Error("builtin/.. was accepted; a dot segment addresses no resource")
	}
}

// A collection with no GET item route (component, system and location types)
// reads a bare name along the search path through its list instead: a GET on
// the item answers 405, which says nothing about which namespace holds the
// key, so it is never read as local (#1434).
func TestABareNameOnACollectionWithNoItemReadFollowsTheSearchPath(t *testing.T) {
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.Path)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/component-types":
			_, _ = w.Write([]byte(`{"component_types":[{"namespace":"builtin","name":"display"},{"namespace":"local","name":"kiosk"}]}`))
		case r.Method == http.MethodGet:
			w.WriteHeader(http.StatusMethodNotAllowed)
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer srv.Close()
	for _, tc := range []struct {
		name, want string
	}{
		{"display", "POST /api/v1/component-types/builtin/display:restoreDefaults"},
		{"kiosk", "POST /api/v1/component-types/local/kiosk:restoreDefaults"},
	} {
		seen = nil
		out, err := runCLI(t, "component-type", "restoreDefaults", tc.name, "--server", srv.URL)
		if err != nil {
			t.Fatalf("%s: %v (%s)", tc.name, err, out)
		}
		if len(seen) == 0 || seen[len(seen)-1] != tc.want {
			t.Errorf("restoreDefaults %s sent %v, want it to end %q", tc.name, seen, tc.want)
		}
	}
}

// A bare name the caller may not read (a lookup answering 401 or 403) cannot
// be resolved along the search path: guessing builtin could bind the shipped
// row an operator's local row of the name shadows, so the CLI sends nothing
// and names the two addresses to choose between. A write with its own
// permission still goes through by the qualified name.
func TestABareNameTheCallerMayNotReadAsksForItsNamespace(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		var seen []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			seen = append(seen, r.Method+" "+r.URL.Path)
			if r.Method == http.MethodGet {
				w.WriteHeader(status)
				return
			}
			_, _ = w.Write([]byte(`{}`))
		}))
		out, err := runCLI(t, "product", "metric", "delete", "local/panel", "room-temperature", "--server", srv.URL)
		if err == nil || !strings.Contains(err.Error(), "local/room-temperature or builtin/room-temperature") {
			t.Errorf("lookup %d: err = %v (%s), want it to name local/room-temperature or builtin/room-temperature", status, err, out)
		}
		if !slices.Equal(seen, []string{"GET /api/v1/metric-types/local/room-temperature"}) {
			t.Errorf("lookup %d sent %v, want the lookup alone", status, seen)
		}
		seen = nil
		if out, err := runCLI(t, "product", "metric", "delete", "local/panel", "local/room-temperature", "--server", srv.URL); err != nil {
			t.Errorf("lookup %d: the qualified write failed: %v (%s)", status, err, out)
		}
		if !slices.Equal(seen, []string{"DELETE /api/v1/products/local/panel/metrics/local/room-temperature"}) {
			t.Errorf("lookup %d: the qualified write sent %v", status, seen)
		}
		srv.Close()
	}
	// The same on a collection read through its list.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/component-types":
			w.WriteHeader(http.StatusForbidden)
		case r.Method == http.MethodGet:
			w.WriteHeader(http.StatusMethodNotAllowed)
		default:
			t.Errorf("sent %s %s after a forbidden lookup", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()
	if out, err := runCLI(t, "component-type", "restoreDefaults", "display", "--server", srv.URL); err == nil ||
		!strings.Contains(err.Error(), "local/display or builtin/display") {
		t.Errorf("a forbidden list: err = %v (%s), want it to name local/display or builtin/display", err, out)
	}
}
