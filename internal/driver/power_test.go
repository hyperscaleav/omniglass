package driver_test

import (
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/driver"
)

// pduSpec is a PDU whose own commands switch an outlet: it can power cycle a
// component an outlet feeds (#3634).
const pduSpec = `{"version": 1, "transport": "http",
	"polls": [{"name": "identity", "schedule": {"every": "5m"}, "request": {"path": "/pdu.json"},
		"emits": [{"name": "uptime", "extract": {"jsonpath": "Agent.Uptime"}}]}],
	"commands": [{"command_type": "set-outlet", "request": {"method": "POST", "path": "/api/outlets/state",
		"body": {"outlet": "${arg.outlet}", "state": "${arg.state}"}}}],
	"provides": [{"type": "power", "instances": "outlets", "values": ["outlet-state"],
		"state": {"key": "outlet-state", "off": ["off"]},
		"operations": {"power-cycle": {"command": "set-outlet", "outlet": "$instance", "state": "reboot"}}}]}`

func powerCatalog() fakeCatalog {
	c := catalog()
	c.lanes["outlet-state"] = "property"
	c.commands["set-outlet"], c.commands["power-cycle"] = true, true
	return c
}

// A power provides parses, validates, round-trips and fills the outlet in
// from the relationship's instance.
func TestAPowerProvidesNamesTheCommandItSendsForAnOutlet(t *testing.T) {
	t.Parallel()
	s, err := driver.Parse([]byte(pduSpec))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Validate(powerCatalog()); err != nil {
		t.Fatalf("validate: %v", err)
	}
	cycle, how := s.Routed("power", "", "power-cycle", "outlet-state")
	if cycle == nil || how == nil || how.CommandType != "set-outlet" {
		t.Fatalf("power-cycle = %+v by %+v", cycle, how)
	}
	args := cycle.ArgsFor("3")
	if len(args) != 2 || string(args["outlet"]) != `"3"` || string(args["state"]) != `"reboot"` {
		t.Errorf("power-cycle for outlet 3 = %s", args)
	}
	if p := s.RoutedProvide("power", ""); p == nil || p.State == nil || p.State.Key != "outlet-state" || p.Instances != "outlets" {
		t.Errorf("the provides entry = %+v", p)
	}
	for name, c := range map[string][3]string{
		"a management route":       {"management", "", "power-cycle"},
		"a command it cannot send": {"power", "", "set-input"},
	} {
		if m, b := s.Routed(c[0], c[1], c[2], ""); m != nil || b != nil {
			t.Errorf("%s = %+v by %+v, want nothing", name, m, b)
		}
	}
}

// What a power provides gets wrong is refused by name; reboot_drops_power is
// a power flag only.
func TestAPowerProvidesIsHeldToTheDriversCommands(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ from, to, want string }{
		"a command the driver lacks":         {`"command": "set-outlet", "outlet"`, `"command": "set-port", "outlet"`, `names command "set-port", which this driver does not have`},
		"an operation in no catalog":         {`"power-cycle": {`, `"no-such": {`, `operation "no-such" is not a command type`},
		"an outlet it is never told":         {`"outlet": "$instance", `, ``, "$instance"},
		"instances it does not allow":        {`"instances": "outlets"`, `"instances": "records"`, `instances "records"`},
		"a state key outside values":         {`"state": {"key": "outlet-state"`, `"state": {"key": "uptime"`, "is not one of its values"},
		"nothing to send":                    {`"operations": {"power-cycle": {"command": "set-outlet", "outlet": "$instance", "state": "reboot"}}`, `"operations": {}`, "no operations and no declared_value_writes"},
		"reboot_drops_power on a management": {`"type": "power", "instances": "outlets",`, `"type": "management", "instances": "records", "record_key": {"key": "ucc-room-id"}, "reboot_drops_power": true,`, "reboot_drops_power"},
	} {
		raw := strings.Replace(pduSpec, c.from, c.to, 1)
		if raw == pduSpec {
			t.Fatalf("%s changed nothing", name)
		}
		s, err := driver.Parse([]byte(raw))
		cat := powerCatalog()
		cat.lanes["ucc-room-id"] = "property"
		if err == nil {
			err = s.Validate(cat)
		}
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want one naming %q", name, err, c.want)
		}
	}
}

// A switch whose reboot drops the power of what its ports feed says so, and
// the flag round-trips.
func TestAPowerProvidesSaysWhetherARebootDropsPower(t *testing.T) {
	t.Parallel()
	raw := strings.Replace(pduSpec, `"type": "power",`, `"type": "power", "reboot_drops_power": true,`, 1)
	s, err := driver.Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Validate(powerCatalog()); err != nil {
		t.Fatalf("validate: %v", err)
	}
	if p := s.RoutedProvide("power", ""); p == nil || !p.RebootDropsPower {
		t.Errorf("provides = %+v, want reboot_drops_power", p)
	}
	if !s.RebootDropsPower() {
		t.Error("the spec does not say a reboot drops power")
	}
	plain, _ := driver.Parse([]byte(pduSpec))
	if plain.RebootDropsPower() {
		t.Error("a spec that does not say so drops power on a reboot")
	}
}
