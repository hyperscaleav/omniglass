package spec

import (
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/sim/wire"
)

// A route's path may name a segment ({id}), which matches any one segment and
// hands it to the handler by name (#2865): a cloud API addresses one room of
// many by its id in the path. A literal segment matches itself alone.
func TestMatchPathNamesItsSegments(t *testing.T) {
	cases := []struct {
		pattern, path string
		want          map[string]string
		ok            bool
	}{
		{"/api/rooms", "/api/rooms", map[string]string{}, true},
		{"/api/rooms", "/api/rooms/x", nil, false},
		{"/api/rooms/{id}/devices", "/api/rooms/hq-1/devices", map[string]string{"id": "hq-1"}, true},
		{"/api/rooms/{id}/devices", "/api/rooms//devices", nil, false},
		{"/api/rooms/{id}/devices", "/api/rooms/hq-1/devices/x", nil, false},
		{"/api/rooms/{id}/devices", "/api/rooms/hq-1/other", nil, false},
		{"/api/metrics/rooms/{id}", "/api/metrics/rooms/a%2Fb", map[string]string{"id": "a%2Fb"}, true},
		{"/a/{x}/{y}", "/a/1/2", map[string]string{"x": "1", "y": "2"}, true},
	}
	for _, c := range cases {
		got, ok := MatchPath(c.pattern, c.path)
		if ok != c.ok || len(got) != len(c.want) {
			t.Errorf("MatchPath(%q, %q) = %v %v, want %v %v", c.pattern, c.path, got, ok, c.want, c.ok)
			continue
		}
		for k, v := range c.want {
			if got[k] != v {
				t.Errorf("MatchPath(%q, %q)[%s] = %q, want %q", c.pattern, c.path, k, got[k], v)
			}
		}
	}
}

// A family declares a named segment whole, a lowercase name in braces; a
// malformed one is refused when the family is validated.
func TestARouteNamesItsSegmentsWhole(t *testing.T) {
	route := func(match string) Spec {
		return Spec{Name: "f", Models: []Model{{Product: "f"}}, Interfaces: []wire.Interface{{Name: "api", Protocol: "http", Port: 80}}, HTTP: []HTTPRoute{{Match: match, Handle: func(Component, HTTPRequest) HTTPResponse { return HTTPResponse{} }}}}
	}
	if err := route("GET /api/rooms/{id}/devices").validate(); err != nil {
		t.Fatalf("a named segment was refused: %v", err)
	}
	for _, bad := range []string{"GET /api/rooms/{id", "GET /api/rooms/x{id}", "GET /api/rooms/{}", "GET /api/rooms/{Id}", "GET /a/{id}/{id}"} {
		if err := route(bad).validate(); err == nil || !strings.Contains(err.Error(), "segment") {
			t.Errorf("%s: %v, want refused naming the segment", bad, err)
		}
	}
}
