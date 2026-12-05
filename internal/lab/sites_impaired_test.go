package lab

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// impairedSimServer is one site's simulator listing three running components:
// c1 unplugged (an impairment on the server's record), c2 held down by the
// simulator's own applied impairment (a derived unplug), and c3 healthy. Each
// component's reachability reads from reach (component id to verdict); the
// impaired two read none, as an unplugged component never does.
func impairedSimServer(t *testing.T, reach map[string]string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/outposts/edge-hq/simulation":
			_, _ = w.Write([]byte(`{"connected":true,"devices":[
{"component_id":"c1","component":"cam-1","address":"127.60.0.1","status":"running","impairment":{"unplugged":true}},
{"component_id":"c2","component":"cam-2","address":"127.60.0.2","status":"running","impaired":true},
{"component_id":"c3","component":"dsp-1","address":"127.60.0.3","status":"running"}]}`))
		case strings.HasPrefix(r.URL.Path, "/api/v1/components/"):
			id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/components/"), "/reachability")
			v, ok := reach[id]
			if !ok {
				http.Error(w, "read no reachability of an impaired component", http.StatusInternalServerError)
				return
			}
			_, _ = w.Write([]byte(`{"endpoints":[{"label":"api","reachability":{"value":"` + v + `"}}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func readImpairedSite(t *testing.T, srv *httptest.Server) SiteState {
	t.Helper()
	states, err := readSites(context.Background(), srv.Client(), srv.URL, []SiteOutpost{{Name: "edge-hq", Components: 3}},
		map[string]bool{}, map[string]bool{}, map[string]bool{})
	if err != nil {
		t.Fatal(err)
	}
	return states[0]
}

// A component the simulator reports impaired (an unplugged camera a presenter
// left, or an impairment the simulator applies on its own) is accounted for:
// the site is ready once every other component is up, and the readiness line
// says how many are down by an injected fault (#3074).
func TestReadSitesAccountsForAnImpairedComponent(t *testing.T) {
	srv := impairedSimServer(t, map[string]string{"c3": "up"})
	s := readImpairedSite(t, srv)
	if !s.Ready() {
		t.Fatalf("site %+v, want ready with its two impaired components accounted for", s)
	}
	if s.Up != 1 || s.Impaired != 2 || len(s.NotUp) != 0 {
		t.Fatalf("site %+v, want 1 up, 2 down by injected fault, none not up", s)
	}
	want := "1 of 1 sites up; 1 of 3 simulated components up, 2 down by an injected fault"
	if got := SitesSummary([]SiteState{s}); got != want {
		t.Fatalf("summary %q, want %q", got, want)
	}
}

// A component down for any other reason still holds readiness, named beside
// the ones down by an injected fault.
func TestReadSitesStillHoldsOnAComponentDownForAnotherReason(t *testing.T) {
	srv := impairedSimServer(t, map[string]string{"c3": "down"})
	s := readImpairedSite(t, srv)
	if s.Ready() {
		t.Fatalf("site %+v, want it held by the component that is down with no injected fault", s)
	}
	out := FormatSitesNotUp([]SiteState{s})
	if !strings.Contains(out, "dsp-1 at 127.60.0.3") || !strings.Contains(out, "2 down by an injected fault") ||
		strings.Contains(out, "cam-1") {
		t.Fatalf("timeout names %q, want dsp-1 as not up and the two impaired counted apart", out)
	}
}

// A component with only faults inside it (#3175) answers on every protocol,
// so readiness reads its reachability like any other's and never counts it
// down by an injected fault.
func TestReadSitesReadsAComponentWithFaultsInsideAsAnyOther(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/outposts/edge-hq/simulation":
			_, _ = w.Write([]byte(`{"connected":true,"devices":[
{"component_id":"p1","component":"projector-1","address":"127.60.0.1","status":"running","impairment":{"unplugged":false,"latency_ms":0,"faults":[{"name":"lamp-near-end"}]}}]}`))
		case r.URL.Path == "/api/v1/components/p1/reachability":
			_, _ = w.Write([]byte(`{"endpoints":[{"label":"snmp","reachability":{"value":"up"}}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	states, err := readSites(context.Background(), srv.Client(), srv.URL, []SiteOutpost{{Name: "edge-hq", Components: 1}},
		map[string]bool{}, map[string]bool{}, map[string]bool{})
	if err != nil {
		t.Fatal(err)
	}
	if s := states[0]; s.Impaired != 0 || s.Up != 1 || !s.Ready() {
		t.Fatalf("site %+v, want the projector up and nothing down by an injected fault", s)
	}
}
