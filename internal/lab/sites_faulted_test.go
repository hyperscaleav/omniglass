package lab

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// A component the seed impairs on purpose (a scene's fault, #2932) counts as up
// once its site's simulator lists it: an unplugged one never reads up, and a
// scale lab's bring-up must not wait on it. Its reachability is not read.
func TestReadSitesCountsAFaultedComponentUp(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/outposts/edge-hq/simulation" {
			http.Error(w, "read no reachability of a faulted component", http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(`{"connected":true,"devices":[{"component_id":"c1","component":"hq-auditorium-1-dsp-1","address":"127.60.0.9","status":"running"}]}`))
	}))
	defer srv.Close()
	states, err := readSites(context.Background(), srv.Client(), srv.URL, []SiteOutpost{{Name: "edge-hq", Components: 1}},
		map[string]bool{}, map[string]bool{"hq-auditorium-1-dsp-1": true}, map[string]bool{})
	if err != nil {
		t.Fatal(err)
	}
	if len(states) != 1 || !states[0].Ready() {
		t.Fatalf("states %+v, want the site ready with its faulted component counted up", states)
	}
}
