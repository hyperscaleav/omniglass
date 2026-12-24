package driver_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/driver"
)

// A driver lists the keys that say which component one is (#4039), under the
// rules its stars follow: a whole key the spec emits, a metric or a property,
// once. A key sits in one of the two lists, never both.

func TestValidateAcceptsIdentityBesideStars(t *testing.T) {
	s := starSpec()
	s.Stars = []string{"video-input"}
	s.Identity = []string{"model-number", "uptime"}
	if err := s.Validate(starCatalog()); err != nil {
		t.Fatalf("identity on emitted metric and property keys refused: %v", err)
	}
}

func TestValidateRefusesBadIdentity(t *testing.T) {
	cases := []struct {
		name            string
		stars, identity []string
		want            []string
	}{
		{"a key the spec never emits", nil, []string{"serial"}, []string{`identity key "serial"`, "never emits"}},
		{"an event key", nil, []string{"fan-failed"}, []string{`identity key "fan-failed"`, "event"}},
		{"the same key twice", nil, []string{"uptime", "uptime"}, []string{`identity key "uptime"`, "twice"}},
		{"one instance of a key", nil, []string{"model-number[main]"}, []string{`"model-number[main]"`, "whole key"}},
		{"an empty key", nil, []string{""}, []string{"identity key", "empty"}},
		{"a key that is also a star", []string{"video-input", "uptime"}, []string{"model-number", "uptime"}, []string{`"uptime"`, "stars", "identity"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := starSpec()
			s.Stars, s.Identity = tc.stars, tc.identity
			cat := starCatalog()
			cat.lanes["serial"] = "property"
			err := s.Validate(cat)
			if err == nil {
				t.Fatalf("identity %v beside stars %v validated; want a refusal", tc.identity, tc.stars)
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Fatalf("refusal %q does not say %q", err, w)
				}
			}
		})
	}
}

// Nothing it could name is emitted, so the refusal says the field, as stars do.
func TestValidateRefusesIdentityOnAPushedOnlyDriver(t *testing.T) {
	s := &driver.Spec{Version: 1, Identity: []string{"serial-number"}, Provides: []driver.Provide{{Type: "manages"}}}
	if err := s.Validate(starCatalog()); err == nil || !strings.Contains(err.Error(), "identity") {
		t.Fatalf("identity on a driver with no transport = %v; want a refusal naming it", err)
	}
}

func TestResolveIdentityKeepsTheOrderAndLeavesOutAKeyGone(t *testing.T) {
	s := starSpec()
	s.Identity = []string{"model-number", "gone", "uptime"}
	got := s.ResolveIdentity(fakeResolver{"uptime": {"metric", "builtin"}, "model-number": {"property", "local"}})
	want := []driver.ListedKey{{Key: "model-number", Lane: "property", Namespace: "local"}, {Key: "uptime", Lane: "metric", Namespace: "builtin"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ResolveIdentity = %+v, want %+v", got, want)
	}
	if got := validSpec().ResolveIdentity(fakeResolver{}); got == nil || len(got) != 0 {
		t.Fatalf("a spec with no identity = %#v, want an empty, non-nil list", got)
	}
}

// A key two polls apart must not make a clean poll read as broken, and a bad
// one is a fault of the spec itself.
func TestFindingsReadIdentityAsAWholeSpecRule(t *testing.T) {
	s := starSpec()
	s.Identity = []string{"video-input", "uptime"}
	s.Polls[1].Schedule.Every = "soon"
	if got := driver.Findings(specJSON(t, s), starCatalog()); len(got) != 1 || got[0].Function != "health" {
		t.Fatalf("findings = %+v, want one, on the health poll", got)
	}
	s = starSpec()
	s.Identity = []string{"serial"}
	if got := driver.Findings(specJSON(t, s), starCatalog()); len(got) != 1 || got[0].Kind != "spec" || !strings.Contains(got[0].Message, `"serial"`) {
		t.Fatalf("findings = %+v, want one spec finding naming serial", got)
	}
}
