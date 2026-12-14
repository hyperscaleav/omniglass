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
		"provides": [{"type": "observation", "serves": "meeting", "instances": "records", "for": "system",
			"values": ["call-state", "participant-count"], "record_key": {"key": "ucc-room-id", "unique": true},
			"expect_every": "5m", "record_every": "10m"}],
		"uses": [{"type": "observation"}]}`
	s, err := driver.Parse([]byte(raw))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(s.Provides) != 1 || s.Provides[0].RecordKey == nil || s.Provides[0].RecordKey.Key != "ucc-room-id" || !s.Provides[0].RecordKey.Unique ||
		s.Provides[0].For != "system" || s.Provides[0].Serves != "meeting" || len(s.Uses) != 1 {
		t.Fatalf("parsed %+v", s)
	}
	if err := s.Validate(relCatalog()); err != nil {
		t.Fatalf("validate: %v", err)
	}
	if _, err := driver.Parse([]byte(strings.Replace(raw, `"expect_every"`, `"expect_evry"`, 1))); err == nil {
		t.Fatal("a misspelled provides field parsed")
	}
}

// Each field of provides and uses is held to the relationship type's
// catalog row, and refused naming the fault.
func TestProvidesAndUsesAreHeldToTheCatalog(t *testing.T) {
	t.Parallel()
	good := func() *driver.Spec {
		s := validSpec()
		s.Provides = []driver.Provide{{Type: "observation", Instances: "records", For: "system", Serves: "booking",
			Values: []string{"call-state"}, RecordKey: &driver.RecordKey{Key: "ucc-room-id", Unique: true}, ExpectEvery: "2m"}}
		s.Uses = []driver.Use{{Type: "observation"}}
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
		"a type not built":             {func(s *driver.Spec) { s.Provides[0].Type = "power" }, "does not build"},
		"no instances":                 {func(s *driver.Spec) { s.Provides[0].Instances = "" }, "names no instances"},
		"an instance the type lacks":   {func(s *driver.Spec) { s.Provides[0].Instances = "outlets" }, `instances "outlets"`},
		"no for":                       {func(s *driver.Spec) { s.Provides[0].For = "" }, "names no for"},
		"a location downstream":        {func(s *driver.Spec) { s.Provides[0].For = "location" }, `for "location"`},
		"an unknown serves":            {func(s *driver.Spec) { s.Provides[0].Serves = "lunch" }, `serves "lunch"`},
		"a value in no catalog":        {func(s *driver.Spec) { s.Provides[0].Values = []string{"no-such"} }, "in no catalog"},
		"a value twice":                {func(s *driver.Spec) { s.Provides[0].Values = []string{"call-state", "call-state"} }, "twice"},
		"a state not among the values": {func(s *driver.Spec) { s.Provides[0].State = &driver.ProvideState{Key: "uptime", Off: []string{"0"}} }, "not one of its values"},
		"a state with no off":          {func(s *driver.Spec) { s.Provides[0].State = &driver.ProvideState{Key: "call-state"} }, "means off"},
		"records with no record_key":   {func(s *driver.Spec) { s.Provides[0].RecordKey = nil }, "names no record_key"},
		"a record_key on card slots": {func(s *driver.Spec) {
			s.Provides[0].Instances, s.Provides[0].Serves, s.Provides[0].ExpectEvery = "card-slots", "", ""
		}, "not records"},
		"a record_key no property":       {func(s *driver.Spec) { s.Provides[0].RecordKey.Key = "uptime" }, "not a registered property type"},
		"an expect_every not a time":     {func(s *driver.Spec) { s.Provides[0].ExpectEvery = "soon" }, "expect_every"},
		"a record_every of zero":         {func(s *driver.Spec) { s.Provides[0].RecordEvery = "0s" }, "record_every"},
		"the same provides twice":        {func(s *driver.Spec) { s.Provides = append(s.Provides, s.Provides[0]) }, "declared twice"},
		"a use of a type not built":      {func(s *driver.Spec) { s.Uses[0].Type = "signal" }, "does not build"},
		"a quorum on observation":        {func(s *driver.Spec) { s.Uses[0].Quorum = &one }, "takes no quorum"},
		"a redundancy rule, no quorum":   {func(s *driver.Spec) { s.Uses[0].RedundancyRule = "psu-lost" }, "no quorum"},
		"a downstream instance it lacks": {func(s *driver.Spec) { s.Uses[0].DownstreamInstances = "supplies" }, "downstream_instances"},
		"a use key in no catalog":        {func(s *driver.Spec) { s.Uses[0].State = "no-such" }, "in no catalog"},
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
