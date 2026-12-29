package driver_test

import (
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/driver"
)

// relCatalog is the spec catalog with the keys a UCC platform's provides
// name: its record key and the values its records carry.
func relCatalog() fakeCatalog {
	c := catalog()
	c.lanes["ucc-room-id"] = "property"
	c.lanes["call-state"] = "property"
	c.lanes["participant-count"] = "metric"
	return c
}

// A UCC platform's provides, as the design writes it (#3624 section 5),
// parses from the spec's JSON and validates against the catalog.
func TestAUCCPlatformsProvidesParsesAndValidates(t *testing.T) {
	t.Parallel()
	raw := `{"version": 1, "transport": "tcp",
		"polls": [{"name": "status", "schedule": {"every": "30s"}, "request": {"line": "GET"},
			"emits": [{"name": "uptime", "extract": {"regex": "^(\\d+)"}}]}],
		"provides": [{"type": "manages", "instances": "records", "for": "system",
			"values": ["call-state", "participant-count"], "record_key": {"key": "ucc-room-id", "unique": true},
			"expect_every": "5m", "record_every": "10m"}],
		"uses": [{"type": "manages"}]}`
	s, err := driver.Parse([]byte(raw))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(s.Provides) != 1 || s.Provides[0].RecordKey == nil || s.Provides[0].RecordKey.Key != "ucc-room-id" || !s.Provides[0].RecordKey.Unique ||
		s.Provides[0].For != "system" || len(s.Uses) != 1 {
		t.Fatalf("parsed %+v", s)
	}
	if err := s.Validate(relCatalog()); err != nil {
		t.Fatalf("validate: %v", err)
	}
	if _, err := driver.Parse([]byte(strings.Replace(raw, `"expect_every"`, `"expect_evry"`, 1))); err == nil {
		t.Fatal("a misspelled provides field parsed")
	}
	// What kind of service it is comes from its product's component type
	// (#3756), so a driver no longer says it, and the refusal names the field.
	if _, err := driver.Parse([]byte(strings.Replace(raw, `"instances"`, `"serves": "meeting", "instances"`, 1))); err == nil || !strings.Contains(err.Error(), "serves") {
		t.Fatalf("a spec with serves: err = %v, want a refusal naming serves", err)
	}
}

// Each field of provides and uses is held to the relationship type's
// catalog row, and refused naming the fault.
func TestProvidesAndUsesAreHeldToTheCatalog(t *testing.T) {
	t.Parallel()
	good := func() *driver.Spec {
		s := validSpec()
		s.Provides = []driver.Provide{{Type: "manages", Instances: "records", For: "system",
			Values: []string{"call-state"}, RecordKey: &driver.RecordKey{Key: "ucc-room-id", Unique: true}, ExpectEvery: "2m"}}
		s.Uses = []driver.Use{{Type: "manages"}}
		return s
	}
	if err := good().Validate(relCatalog()); err != nil {
		t.Fatalf("the baseline: %v", err)
	}
	one := 1
	for name, c := range map[string]struct {
		mut  func(*driver.Spec)
		want string
	}{
		"a type not built":               {func(s *driver.Spec) { s.Provides[0].Type = "power" }, "does not build"},
		"no instances":                   {func(s *driver.Spec) { s.Provides[0].Instances = "" }, "names no instances"},
		"an instance the type lacks":     {func(s *driver.Spec) { s.Provides[0].Instances = "outlets" }, `instances "outlets"`},
		"no for":                         {func(s *driver.Spec) { s.Provides[0].For = "" }, "names no for"},
		"a location downstream":          {func(s *driver.Spec) { s.Provides[0].For = "location" }, `for "location"`},
		"a value in no catalog":          {func(s *driver.Spec) { s.Provides[0].Values = []string{"no-such"} }, "in no catalog"},
		"a value twice":                  {func(s *driver.Spec) { s.Provides[0].Values = []string{"call-state", "call-state"} }, "twice"},
		"a state not among the values":   {func(s *driver.Spec) { s.Provides[0].State = &driver.ProvideState{Key: "uptime", Off: []string{"0"}} }, "not one of its values"},
		"a state with no off":            {func(s *driver.Spec) { s.Provides[0].State = &driver.ProvideState{Key: "call-state"} }, "means off"},
		"records with no record_key":     {func(s *driver.Spec) { s.Provides[0].RecordKey = nil }, "names no record_key"},
		"a record_key no property":       {func(s *driver.Spec) { s.Provides[0].RecordKey.Key = "uptime" }, "not a registered property type"},
		"an expect_every not a time":     {func(s *driver.Spec) { s.Provides[0].ExpectEvery = "soon" }, "expect_every"},
		"a record_every of zero":         {func(s *driver.Spec) { s.Provides[0].RecordEvery = "0s" }, "record_every"},
		"the same provides twice":        {func(s *driver.Spec) { s.Provides = append(s.Provides, s.Provides[0]) }, "declared twice"},
		"a use of a type not built":      {func(s *driver.Spec) { s.Uses[0].Type = "signal" }, "does not build"},
		"a quorum on manages":            {func(s *driver.Spec) { s.Uses[0].Quorum = &one }, "takes no quorum"},
		"a redundancy rule, no quorum":   {func(s *driver.Spec) { s.Uses[0].RedundancyRule = "psu-lost" }, "no quorum"},
		"a downstream instance it lacks": {func(s *driver.Spec) { s.Uses[0].DownstreamInstances = "supplies" }, "downstream_instances"},
		"a use key in no catalog":        {func(s *driver.Spec) { s.Uses[0].State = "no-such" }, "in no catalog"},
		"a connection it provides":       {func(s *driver.Spec) { s.Provides[0].Type = "connection" }, "declare the ports on their poll"},
		"a connection it uses":           {func(s *driver.Spec) { s.Uses[0].Type = "connection" }, "declare the ports on their poll"},
		"the same use twice":             {func(s *driver.Spec) { s.Uses = append(s.Uses, s.Uses[0]) }, "declared twice"},
	} {
		s := good()
		c.mut(s)
		err := s.Validate(relCatalog())
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want one naming %q", name, err, c.want)
		}
	}
}

// matchSpec is a platform that lists devices and rooms, each read by a poll
// with its own record key, and says how to match both (#3760).
func matchSpec() *driver.Spec {
	js := func(p string) driver.Extract { return driver.Extract{JSONPath: p} }
	poll := func(name, key string, emits ...string) driver.Poll {
		p := driver.Poll{Name: name, Schedule: driver.Schedule{Every: "30s"}, Records: "items",
			Request: driver.Request{Path: "/" + name}, RecordKey: &driver.RecordKeySpec{Key: key, Extract: js("id")}}
		for _, e := range emits {
			p.Emits = append(p.Emits, driver.Emit{Name: e, Extract: js(e)})
		}
		return p
	}
	return &driver.Spec{Version: 1, Transport: "http",
		Polls: []driver.Poll{poll("devices", "ucc-device-id", "serial-number", "ucc-room-id"), poll("rooms", "ucc-room-id", "call-state")},
		Provides: []driver.Provide{
			{Type: "manages", Instances: "records", For: "component", RecordKey: &driver.RecordKey{Key: "ucc-device-id"},
				Match: []string{`record["serial-number"] == component["serial-number"]`}},
			{Type: "manages", Instances: "records", For: "system", RecordKey: &driver.RecordKey{Key: "ucc-room-id"},
				Match: []string{`record["ucc-room-id"] == system["ucc-room-id"]`, `any(members, #["ucc-room-id"] == record["ucc-room-id"])`}},
		}}
}

func matchCatalog() fakeCatalog {
	c := relCatalog()
	for _, k := range []string{"ucc-device-id", "serial-number", "mac-address"} {
		c.lanes[k] = "property"
	}
	return c
}

// A driver says how each record is matched, and each line is held to what
// the driver reads and to the catalog when the driver is saved.
func TestMatchLinesAreCheckedAtSave(t *testing.T) {
	t.Parallel()
	if err := matchSpec().Validate(matchCatalog()); err != nil {
		t.Fatalf("the baseline: %v", err)
	}
	for name, c := range map[string]struct {
		mut  func(*driver.Spec)
		want string
	}{
		"no equals":     {func(s *driver.Spec) { s.Provides[0].Match[0] = `record["serial-number"] != component["serial-number"]` }, `needs one "equals"`},
		"compares name": {func(s *driver.Spec) { s.Provides[0].Match[0] = `record["display-name"] == component["display-name"]` }, "never matched by name"},
		"a record field no poll reads for it": {func(s *driver.Spec) { s.Provides[0].Match[0] = `record["mac-address"] == component["mac-address"]` },
			`reads record["mac-address"], which no poll or listener on ucc-device-id emits`},
		"a field another record's poll reads": {func(s *driver.Spec) { s.Provides[1].Match[0] = `record["serial-number"] == system["serial-number"]` },
			`reads record["serial-number"], which no poll or listener on ucc-room-id emits`},
		"a candidate field in no catalog": {func(s *driver.Spec) { s.Provides[0].Match[0] = `record["serial-number"] == component["serail"]` }, `"serail", which is not a property type`},
		"a metric":                        {func(s *driver.Spec) { s.Provides[0].Match[0] = `record["serial-number"] == component["uptime"]` }, `"uptime", which is not a property type`},
		"the wrong kind":                  {func(s *driver.Spec) { s.Provides[0].Match[0] = `record["serial-number"] == system["serial-number"]` }, "unknown name system"},
		"a line twice":                    {func(s *driver.Spec) { s.Provides[0].Match = append(s.Provides[0].Match, s.Provides[0].Match[0]) }, "twice"},
		"on a schedules entry": {func(s *driver.Spec) {
			s.Provides[1] = driver.Provide{Type: "schedules", Instances: "records", For: "system",
				RecordKey: &driver.RecordKey{Key: "ucc-room-id"}, Match: s.Provides[1].Match}
		}, "a match proposes only a manages relationship"},
	} {
		s := matchSpec()
		c.mut(s)
		err := s.Validate(matchCatalog())
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want one naming %q", name, err, c.want)
		}
	}
}

// The matching pass asks the driver for the lines of one record key, in the
// order they are tried, and for every field any line compares.
func TestADriverSaysItsMatchLinesByRecordKey(t *testing.T) {
	t.Parallel()
	s := matchSpec()
	lines, err := s.MatchLines("ucc-room-id")
	if err != nil || len(lines) != 2 || lines[0].Members || !lines[1].Members || lines[1].Kind != "system" {
		t.Fatalf("lines %+v, %v", lines, err)
	}
	if lines, _ = s.MatchLines("serial-number"); len(lines) != 0 {
		t.Fatalf("a key with no lines has %d", len(lines))
	}
	keys, err := s.MatchKeys()
	if err != nil || strings.Join(keys, ",") != "serial-number,ucc-room-id" {
		t.Fatalf("keys %v, %v", keys, err)
	}
}
