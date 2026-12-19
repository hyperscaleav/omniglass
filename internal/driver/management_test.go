package driver_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/driver"
)

// managesSpec is a UCC platform that manages the codecs it lists: its own
// commands reboot a device and set its volume, named by the record.
const managesSpec = `{"version": 1, "transport": "tcp",
	"polls": [{"name": "status", "schedule": {"every": "30s"}, "request": {"line": "GET"},
		"emits": [{"name": "uptime", "extract": {"regex": "^(\\d+)"}}]}],
	"commands": [
		{"command_type": "device-reboot", "request": {"line": "REBOOT ${arg.record}"}},
		{"command_type": "set-device-volume", "request": {"line": "VOL ${arg.record} ${value}"}}],
	"provides": [{"type": "manages", "instances": "records", "for": "component",
		"operations": {"reboot": {"command": "device-reboot", "record": "$instance", "mode": "soft"}},
		"declared_value_writes": {"volume": {"command": "set-device-volume", "record": "$instance"}},
		"record_key": {"key": "ucc-room-id", "unique": true}}]}`

func managesCatalog() fakeCatalog {
	c := relCatalog()
	c.lanes["volume"] = "metric"
	c.commands["device-reboot"], c.commands["set-device-volume"] = true, true
	c.commandTargets["set-device-volume"] = "volume"
	return c
}

// A manages provides parses, validates, round-trips through JSON and fills
// each command's record in from the relationship's instance (#3633).
func TestAManagesProvidesNamesTheCommandsItSends(t *testing.T) {
	t.Parallel()
	s, err := driver.Parse([]byte(managesSpec))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Validate(managesCatalog()); err != nil {
		t.Fatalf("validate: %v", err)
	}
	if f := driver.Findings([]byte(managesSpec), managesCatalog()); len(f) != 0 {
		t.Fatalf("findings on a valid spec = %+v", f)
	}
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	again, err := driver.Parse(raw)
	if err != nil {
		t.Fatalf("its own JSON does not parse: %v", err)
	}
	reboot, how := again.Managed("ucc-room-id", "reboot", "")
	if reboot == nil || how == nil || how.CommandType != "device-reboot" {
		t.Fatalf("reboot = %+v by %+v", reboot, how)
	}
	args := reboot.ArgsFor("D-88")
	if reboot.Command != "device-reboot" || len(args) != 2 || string(args["record"]) != `"D-88"` || string(args["mode"]) != `"soft"` {
		t.Errorf("reboot for D-88 = %s with %s", reboot.Command, args)
	}
	if w, _ := again.Managed("ucc-room-id", "set-volume", "volume"); w == nil || w.Command != "set-device-volume" || string(w.ArgsFor("D-88")["record"]) != `"D-88"` {
		t.Errorf("volume for D-88 = %+v", w)
	}
	for name, c := range map[string][3]string{
		"another record key":       {"serial-number", "reboot", ""},
		"a port":                   {"", "reboot", ""},
		"a command it cannot send": {"ucc-room-id", "set-input", "video-input"},
	} {
		if m, b := again.Managed(c[0], c[1], c[2]); m != nil || b != nil {
			t.Errorf("%s = %+v by %+v, want nothing", name, m, b)
		}
	}
}

// What a manages provides gets wrong is refused by name.
func TestAManagesProvidesIsHeldToTheDriversCommands(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ from, to, want string }{
		"a command the driver lacks":    {`"command": "device-reboot"`, `"command": "reboot"`, `names command "reboot", which this driver does not have`},
		"no command":                    {`"command": "device-reboot", `, ``, "names no command"},
		"an operation in no catalog":    {`{"reboot": {`, `{"no-such": {`, `operation "no-such" is not a command type`},
		"a write to no key":             {`{"volume": {`, `{"no-such": {`, `declared_value_writes "no-such" is in no catalog`},
		"a write that sets another key": {`{"volume": {`, `{"uptime": {`, `sets "volume"`},
		"an unknown placeholder":        {`"mode": "soft"`, `"mode": "$mode"`, `"$mode"`},
		"a command not told the record": {`"record": "$instance", "mode"`, `"mode"`, "$instance"},
		"a list for an argument":        {`"mode": "soft"`, `"mode": ["soft"]`, "one value"},
		"operations for a system":       {`"for": "component"`, `"for": "system"`, "only a component takes a command"},
		"a manages with no record id": {`,
		"record_key": {"key": "ucc-room-id", "unique": true}`, ``, "record_key"},
	} {
		raw := strings.Replace(managesSpec, c.from, c.to, 1)
		if raw == managesSpec {
			t.Fatalf("%s changed nothing", name)
		}
		s, err := driver.Parse([]byte(raw))
		if err == nil {
			err = s.Validate(managesCatalog())
		}
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want one naming %q", name, err, c.want)
		}
	}
}

// A fault in one command is reported once, not again as a manages entry
// whose other command is missing from the isolated spec.
func TestFindingsDoNotBlameAManagementEntryForAnotherFault(t *testing.T) {
	t.Parallel()
	raw := strings.Replace(managesSpec, `VOL ${arg.record} ${value}`, `VOL ${nope}`, 1)
	f := driver.Findings([]byte(raw), managesCatalog())
	if len(f) != 1 || f[0].Function != "set-device-volume" {
		t.Errorf("findings = %+v, want the one on set-device-volume", f)
	}
}

// A manages that sends nothing is still a manages: it routes the values the
// record carries, and its commands are a choice, not a duty.
func TestAManagesProvidesNeedNotSendCommands(t *testing.T) {
	t.Parallel()
	raw := managesSpec[:strings.Index(managesSpec, `"operations"`)] + managesSpec[strings.Index(managesSpec, `"record_key": {"key": "ucc-room-id"`):]
	s, err := driver.Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Validate(managesCatalog()); err != nil {
		t.Fatalf("a manages with no commands: %v", err)
	}
}
