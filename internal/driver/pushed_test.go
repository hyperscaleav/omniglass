package driver_test

import (
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/driver"
)

const pushedOnly = `{"version": 1, "provides": [{"type": "observation", "serves": "booking", "instances": "records", "for": "system",
	"values": ["call-state"], "record_key": {"key": "ucc-room-id", "unique": true}, "expect_every": "2m", "record_every": "10m"}]}`

// A driver for a service that only pushes names no transport and no poll,
// listener or command (#3633): its provides says what its records are and how
// often something must arrive.
func TestAPushedOnlyDriverParsesAndValidates(t *testing.T) {
	t.Parallel()
	s, err := driver.Parse([]byte(pushedOnly))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if err := s.Validate(relCatalog()); err != nil {
		t.Fatalf("validate: %v", err)
	}
	if !s.PushedOnly() {
		t.Error("the spec does not read as pushed-only")
	}
	if got := s.ExpectEvery(); got != 2*time.Minute {
		t.Errorf("expect every %v, want 2m", got)
	}
	if s.Provides[0].Serves != "booking" || s.Provides[0].RecordEvery != "10m" {
		t.Errorf("provides = %+v", s.Provides[0])
	}
	if validSpec().PushedOnly() {
		t.Error("a polled driver reads as pushed-only")
	}
}

// With two provides, something must arrive as often as the more demanding one
// says, whichever comes first; a driver naming none expects nothing.
func TestExpectEveryIsTheShortestDeclared(t *testing.T) {
	t.Parallel()
	s := &driver.Spec{Version: 1, Provides: []driver.Provide{
		{Type: "observation", ExpectEvery: "10m"}, {Type: "observation", ExpectEvery: "90s"}, {Type: "observation"}}}
	if got := s.ExpectEvery(); got != 90*time.Second {
		t.Errorf("expect every %v, want 90s", got)
	}
	if got := (&driver.Spec{Version: 1}).ExpectEvery(); got != 0 {
		t.Errorf("a spec that declares none expects %v", got)
	}
}

// The shortest time a driver may declare is taken; only expect_every has one,
// since nothing times a record_every yet.
func TestTheShortestExpectEveryIsTaken(t *testing.T) {
	t.Parallel()
	s, err := driver.Parse([]byte(pushedOnly))
	if err != nil {
		t.Fatal(err)
	}
	s.Provides[0].ExpectEvery, s.Provides[0].RecordEvery = "30s", "5s"
	if err := s.Validate(relCatalog()); err != nil {
		t.Errorf("30s is refused: %v", err)
	}
}

// A pushed-only driver holds nothing that needs an endpoint, and each refusal
// says what to change.
func TestAPushedOnlyDriverIsRefusedWhatNeedsAnEndpoint(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		mut  func(*driver.Spec)
		want string
	}{
		"no provides":      {func(s *driver.Spec) { s.Provides = nil }, "names no transport"},
		"a poll":           {func(s *driver.Spec) { s.Polls = validSpec().Polls }, "names no transport"},
		"a command":        {func(s *driver.Spec) { s.Commands = []driver.CommandBinding{{CommandType: "set-power"}} }, "names no transport"},
		"an input":         {func(s *driver.Spec) { s.Inputs = []driver.Input{{Name: "host", Kind: "string"}} }, "inputs"},
		"a session":        {func(s *driver.Spec) { s.Session = &driver.SessionSpec{} }, "session"},
		"a ladder":         {func(s *driver.Spec) { s.Ladder = &driver.Ladder{} }, "ladder"},
		"a collector":      {func(s *driver.Spec) { s.Collector = "server" }, "collector"},
		"unmatched":        {func(s *driver.Spec) { s.Unmatched = "log" }, "unmatched"},
		"a health check":   {func(s *driver.Spec) { s.HealthCheck = &driver.HealthCheck{Poll: "api-health", Every: "5m"} }, "health_check"},
		"a bad serves":     {func(s *driver.Spec) { s.Provides[0].Serves = "lunch" }, `serves "lunch"`},
		"too short a time": {func(s *driver.Spec) { s.Provides[0].ExpectEvery = "29s" }, `expect_every "29s" is under 30s`},
		"no expect time":   {func(s *driver.Spec) { s.Provides[0].ExpectEvery = "often" }, "expect_every"},
	} {
		s, err := driver.Parse([]byte(pushedOnly))
		if err != nil {
			t.Fatal(err)
		}
		c.mut(s)
		if err := s.Validate(relCatalog()); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want one naming %q", name, err, c.want)
		}
	}
}

// A service that pushes only on change names the poll that shows it is still
// up (#3633). The poll is one the driver declares, and the time between
// checks is said the same in both places.
func TestAHealthCheckNamesADeclaredPoll(t *testing.T) {
	t.Parallel()
	raw := `{"version": 1, "transport": "tcp",
		"polls": [{"name": "api-health", "schedule": {"every": "5m"}, "request": {"line": "GET"},
			"emits": [{"name": "uptime", "extract": {"regex": "^(\\d+)"}}]}],
		"health_check": {"poll": "api-health", "every": "5m"},
		"provides": [{"type": "observation", "instances": "records", "for": "system", "record_key": {"key": "ucc-room-id"}}]}`
	s, err := driver.Parse([]byte(raw))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if err := s.Validate(relCatalog()); err != nil {
		t.Fatalf("validate: %v", err)
	}
	if s.PushedOnly() {
		t.Error("a driver with a health check reads as pushed-only, but it has an endpoint")
	}
	for name, c := range map[string]struct{ old, new, want string }{
		"a poll it lacks":  {`{"poll": "api-health"`, `{"poll": "health"`, `poll "health"`},
		"no poll":          {`{"poll": "api-health", "every"`, `{"every"`, "names no poll"},
		"no every":         {`"poll": "api-health", "every": "5m"`, `"poll": "api-health"`, "every"},
		"another schedule": {`"poll": "api-health", "every": "5m"`, `"poll": "api-health", "every": "1m"`, "5m"},
	} {
		bad, err := driver.Parse([]byte(strings.Replace(raw, c.old, c.new, 1)))
		if err != nil {
			t.Fatalf("%s: parse: %v", name, err)
		}
		if err := bad.Validate(relCatalog()); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want one naming %q", name, err, c.want)
		}
	}
	if got := driver.Findings([]byte(raw), relCatalog()); len(got) != 0 {
		t.Errorf("findings on a valid spec: %+v", got)
	}
	broken := strings.Replace(raw, `"line": "GET"`, `"line": ""`, 1)
	if got := driver.Findings([]byte(broken), relCatalog()); len(got) != 1 || got[0].Kind != driver.FindingPoll {
		t.Errorf("findings on a broken poll = %+v, want the poll's alone", got)
	}
}
