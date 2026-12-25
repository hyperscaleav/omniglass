package driver_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/driver"
)

// starSpec is validSpec plus a second poll emitting a metric, an instanced
// property and an event, so a star can name each lane.
func starSpec() *driver.Spec {
	s := validSpec()
	s.Polls = append(s.Polls, driver.Poll{
		Name:     "health",
		Schedule: driver.Schedule{Every: "30s"},
		Request:  driver.Request{Line: "GET HEALTH"},
		Emits: []driver.Emit{
			{Name: "uptime", Extract: driver.Extract{Regex: `^UP (\d+)`}},
			{Name: "model-number[main]", Extract: driver.Extract{Regex: `^MODEL (\S+)`}},
			{Name: "fan-failed", Message: &driver.Field{Value: "fan failed"}},
		},
	})
	return s
}

func starCatalog() fakeCatalog {
	c := catalog()
	c.lanes["fan-failed"] = "event"
	return c
}

func TestValidateAcceptsStars(t *testing.T) {
	s := starSpec()
	s.Stars = []string{"video-input", "uptime", "model-number"}
	if err := s.Validate(starCatalog()); err != nil {
		t.Fatalf("stars on emitted metric and property keys refused: %v", err)
	}
}

// TestValidateRefusesBadStars: a star names a whole key the spec emits on the
// metric or property lane, once (#3159). Each refusal names the key and why.
func TestValidateRefusesBadStars(t *testing.T) {
	cases := []struct {
		name  string
		stars []string
		want  []string
	}{
		{"a key the spec never emits", []string{"warp-factor"}, []string{`"warp-factor"`, "never emits"}},
		{"a key in the catalog the spec never emits", []string{"video-input", "model-number", "uptime", "serial"}, []string{`"serial"`, "never emits"}},
		{"an event key", []string{"fan-failed"}, []string{`"fan-failed"`, "event"}},
		{"the same key twice", []string{"uptime", "video-input", "uptime"}, []string{`"uptime"`, "twice"}},
		{"one instance of a key", []string{"model-number[main]"}, []string{`"model-number[main]"`, "whole key"}},
		{"an empty key", []string{""}, []string{"empty"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := starSpec()
			s.Stars = tc.stars
			cat := starCatalog()
			cat.lanes["serial"] = "property"
			err := s.Validate(cat)
			if err == nil {
				t.Fatalf("stars %v validated; want a refusal", tc.stars)
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Fatalf("refusal %q does not name %q", err, w)
				}
			}
		})
	}
}

// TestValidateStarsWithoutCatalog: the structure-only floor still refuses a
// star the spec never emits, and leaves the lane to the catalog.
func TestValidateStarsWithoutCatalog(t *testing.T) {
	s := starSpec()
	s.Stars = []string{"uptime", "fan-failed"}
	if err := s.Validate(nil); err != nil {
		t.Fatalf("structure-only validation refused emitted stars: %v", err)
	}
	s.Stars = []string{"warp-factor"}
	if err := s.Validate(nil); err == nil || !strings.Contains(err.Error(), "warp-factor") {
		t.Fatalf("structure-only validation = %v; want a refusal naming warp-factor", err)
	}
}

type fakeResolver map[string][2]string // key -> {lane, namespace}

func (f fakeResolver) ResolveKey(name string) (string, string, bool) {
	r, ok := f[name]
	return r[0], r[1], ok
}

// TestResolveStars: the read lists the stars in declared order, each with the
// lane and namespace the search path resolves its key to; a key the catalog no
// longer resolves is left out rather than guessed.
func TestResolveStars(t *testing.T) {
	s := starSpec()
	s.Stars = []string{"uptime", "video-input", "model-number", "gone"}
	got := s.ResolveStars(fakeResolver{
		"uptime":       {"metric", "builtin"},
		"video-input":  {"property", "local"},
		"model-number": {"property", "builtin"},
	})
	want := []driver.ListedKey{
		{Key: "uptime", Lane: "metric", Namespace: "builtin"},
		{Key: "video-input", Lane: "property", Namespace: "local"},
		{Key: "model-number", Lane: "property", Namespace: "builtin"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ResolveStars = %+v, want %+v", got, want)
	}
}

func TestResolveStarsNoneIsEmpty(t *testing.T) {
	got := validSpec().ResolveStars(fakeResolver{})
	if got == nil || len(got) != 0 {
		t.Fatalf("ResolveStars on a spec with no stars = %#v, want an empty, non-nil list", got)
	}
}

func TestParseReadsStars(t *testing.T) {
	s, err := driver.Parse([]byte(`{"version":1,"transport":"tcp","stars":["video-input"],"polls":[{"name":"p","schedule":{"every":"30s"},"request":{"line":"X"},"emits":[{"name":"video-input","extract":{"regex":"(.*)"}}]}]}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !reflect.DeepEqual(s.Stars, []string{"video-input"}) {
		t.Fatalf("Stars = %v", s.Stars)
	}
}

// TestFindingsIsolateAFunctionWithoutItsStars: the findings check each
// function on its own, and a star emitted by a sibling must not make a clean
// function read as broken. Stars across both polls, one broken poll: one
// finding, the broken poll's, and none on the clean one.
func TestFindingsIsolateAFunctionWithoutItsStars(t *testing.T) {
	s := starSpec()
	s.Stars = []string{"video-input", "uptime"}
	s.Polls[1].Schedule.Every = "soon"
	got := driver.Findings(specJSON(t, s), starCatalog())
	if len(got) != 1 || got[0].Function != "health" {
		t.Fatalf("findings = %+v, want one, on the health poll", got)
	}
}

// TestFindingsNameABadStar: a bad star is a fault of the spec itself.
func TestFindingsNameABadStar(t *testing.T) {
	s := starSpec()
	s.Stars = []string{"serial"}
	got := driver.Findings(specJSON(t, s), starCatalog())
	if len(got) != 1 || got[0].Kind != "spec" || !strings.Contains(got[0].Message, `"serial"`) {
		t.Fatalf("findings = %+v, want one spec finding naming serial", got)
	}
}

// TestFindingsKeepACommandFaultBesideStars: on a held-session transport a
// command is checked beside the clean polls and listeners; a star emitted by
// a sibling must not strip them, or the command's own fault is lost behind
// "needs a poll or a listener".
func TestFindingsKeepACommandFaultBesideStars(t *testing.T) {
	s := starSpec()
	s.Transport = "telnet"
	s.Stars = []string{"video-input", "uptime"}
	s.Polls[1].Schedule.Every = "soon"
	s.Commands[0].CommandType = "self-destruct"
	got := driver.Findings(specJSON(t, s), starCatalog())
	var fns []string
	for _, f := range got {
		fns = append(fns, f.Function)
	}
	if len(got) != 2 || !strings.Contains(strings.Join(fns, ","), "self-destruct") {
		t.Fatalf("findings = %+v, want two: the health poll and the self-destruct command", got)
	}
}
