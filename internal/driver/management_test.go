package driver_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/driver"
)

// managementSpec is a UCC platform that manages the codecs it lists: its own
// commands reboot a device and set its volume, named by the record.
const managementSpec = `{"version": 1, "transport": "tcp",
	"polls": [{"name": "status", "schedule": {"every": "30s"}, "request": {"line": "GET"},
		"emits": [{"name": "uptime", "extract": {"regex": "^(\\d+)"}}]}],
	"commands": [
		{"command_type": "device-reboot", "request": {"line": "REBOOT ${arg.record}"}},
		{"command_type": "set-device-volume", "request": {"line": "VOL ${arg.record} ${value}"}}],
	"provides": [{"type": "management", "instances": "records",
		"operations": {"reboot": {"command": "device-reboot", "record": "$instance", "mode": "soft"}},
		"declared_value_writes": {"volume": {"command": "set-device-volume", "record": "$instance"}},
		"record_key": {"key": "ucc-room-id", "unique": true}}]}`

func managementCatalog() fakeCatalog {
	c := relCatalog()
	c.lanes["volume"] = "metric"
	c.commands["device-reboot"], c.commands["set-device-volume"] = true, true
	c.commandTargets["set-device-volume"] = "volume"
	return c
}

// A management provides parses, validates, round-trips through JSON and fills
// each command's record in from the relationship's instance (#3633).
func TestAManagementProvidesNamesTheCommandsItSends(t *testing.T) {
	t.Parallel()
	s, err := driver.Parse([]byte(managementSpec))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Validate(managementCatalog()); err != nil {
		t.Fatalf("validate: %v", err)
	}
	if f := driver.Findings([]byte(managementSpec), managementCatalog()); len(f) != 0 {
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
	p := again.Provide("management")
	if p == nil {
		t.Fatal("no management entry")
	}
	args := p.Operations["reboot"].ArgsFor("D-88")
	if p.Operations["reboot"].Command != "device-reboot" || len(args) != 2 || string(args["record"]) != `"D-88"` || string(args["mode"]) != `"soft"` {
		t.Errorf("reboot for D-88 = %s with %s", p.Operations["reboot"].Command, args)
	}
	if w := p.DeclaredValueWrites["volume"]; w.Command != "set-device-volume" || string(w.ArgsFor("D-88")["record"]) != `"D-88"` {
		t.Errorf("volume for D-88 = %+v", w)
	}
}

// What a management provides gets wrong is refused by name.
func TestAManagementProvidesIsHeldToTheDriversCommands(t *testing.T) {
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
		"nothing to send":               {managementSpec[strings.Index(managementSpec, `"operations"`):strings.Index(managementSpec, `"record_key": {"key": "ucc-room-id"`)], "", "no operations and no declared_value_writes"},
		"operations on an observation":  {`"type": "management", "instances": "records",`, `"type": "observation", "instances": "records", "for": "system",`, "passes no commands on"},
		"a management with no record id": {`,
		"record_key": {"key": "ucc-room-id", "unique": true}`, ``, "record_key"},
	} {
		raw := strings.Replace(managementSpec, c.from, c.to, 1)
		if raw == managementSpec {
			t.Fatalf("%s changed nothing", name)
		}
		s, err := driver.Parse([]byte(raw))
		if err == nil {
			err = s.Validate(managementCatalog())
		}
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want one naming %q", name, err, c.want)
		}
	}
}

// A fault in one command is reported once, not again as a management entry
// whose other command is missing from the isolated spec.
func TestFindingsDoNotBlameAManagementEntryForAnotherFault(t *testing.T) {
	t.Parallel()
	raw := strings.Replace(managementSpec, `VOL ${arg.record} ${value}`, `VOL ${nope}`, 1)
	f := driver.Findings([]byte(raw), managementCatalog())
	if len(f) != 1 || f[0].Function != "set-device-volume" {
		t.Errorf("findings = %+v, want the one on set-device-volume", f)
	}
}
