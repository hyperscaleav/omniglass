package driver_test

import (
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/driver"
)

// Ports (#3808, the port model of #3804): a poll whose rows are ports says
// so with a port type and the protocols it carries, and a poll whose rows
// belong to a port says how to find it, by an expression over the row
// matched against a value the port reports. No driver lists a port by hand.

const (
	lldpRemSysName = "1.0.8802.1.1.2.1.4.1.1.9"
	ifIndex        = "1.3.6.1.2.1.2.2.1.1"
)

// portSpec is an snmp switch: a ports walk whose rows are RJ45 ports
// carrying network, each reporting its ifIndex, and a neighbors walk whose
// rows belong to the port whose ifIndex is the middle part of their index.
func portSpec() *driver.Spec {
	s := snmpSpec()
	s.Polls = []driver.Poll{{
		Name: "ports", Schedule: driver.Schedule{Every: "30s"},
		Request:  driver.Request{Walk: &driver.Walk{Columns: []string{ifName, ifOperStatus, ifIndex}}},
		Instance: &driver.Extract{OID: ifName}, Row: "port",
		Port: &driver.PortDecl{Type: "rj45", Protocols: []string{"network"}},
		Emits: []driver.Emit{
			{Name: "video-input", Extract: driver.Extract{OID: ifOperStatus}},
			{Name: "model-number", Extract: driver.Extract{OID: ifIndex}},
		},
	}, {
		Name: "neighbors", Schedule: driver.Schedule{Every: "5m"},
		Request: driver.Request{Walk: &driver.Walk{Columns: []string{lldpRemSysName}}},
		Row:     "neighbor",
		PortOf:  &driver.PortOfDecl{Lookup: "model-number", Key: "parts[1]"},
		Emits:   []driver.Emit{{Name: "uptime", Extract: driver.Extract{OID: lldpRemSysName}}},
	}}
	return s
}

func TestAPollDeclaresItsRowsArePortsAndAnotherMapsItsRowsToThem(t *testing.T) {
	if err := portSpec().Validate(catalog()); err != nil {
		t.Fatalf("a port table and a table mapped to it refused: %v", err)
	}
	raw := []byte(`{"version": 1, "transport": "snmp", "polls": [{"name": "outlets", "schedule": {"every": "30s"},
		"request": {"walk": {"columns": ["1.3.6.1.4.1.55560.2.1.2"]}}, "row": "outlet",
		"port": {"type": "iec-outlet", "protocols": ["ac_power"]},
		"emits": [{"name": "video-input", "extract": {"oid": "1.3.6.1.4.1.55560.2.1.2"}}]}]}`)
	s, err := driver.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if s.Polls[0].Port == nil || s.Polls[0].Port.Type != "iec-outlet" || s.Polls[0].Port.Protocols[0] != "ac_power" {
		t.Fatalf("parsed port = %+v", s.Polls[0].Port)
	}
}

func TestAPortDeclarationIsHeldToItsShape(t *testing.T) {
	for _, c := range []struct {
		name string
		mut  func(*driver.Spec)
		want string
	}{
		{"a type the catalog lacks", func(s *driver.Spec) { s.Polls[0].Port.Type = "usb-z" }, `port type "usb-z"`},
		{"no protocols", func(s *driver.Spec) { s.Polls[0].Port.Protocols = nil }, "carries no protocol"},
		{"a protocol that does not fit", func(s *driver.Spec) { s.Polls[0].Port.Protocols = []string{"ac_power"} }, "does not fit"},
		{"on a poll that reads no table", func(s *driver.Spec) {
			s.Polls[0].Request.Walk, s.Polls[0].Request.Get, s.Polls[0].Instance, s.Polls[0].Row = nil, []string{ifIndex}, nil, ""
			s.Polls[0].Emits = s.Polls[0].Emits[1:]
			s.Polls[0].Emits[0].Extract.OID = ifIndex
			s.Polls[1].PortOf = nil
		}, "reads no table"},
		{"both a port and mapped to one", func(s *driver.Spec) {
			s.Polls[1].Port = &driver.PortDecl{Type: "rj45", Protocols: []string{"network"}}
		}, "both"},
		{"mapped with no lookup", func(s *driver.Spec) { s.Polls[1].PortOf.Lookup = "" }, "lookup"},
		{"mapped with no key", func(s *driver.Spec) { s.Polls[1].PortOf.Key = "" }, "key"},
		{"a lookup no port reports", func(s *driver.Spec) { s.Polls[1].PortOf.Lookup = "uptime" }, `lookup "uptime"`},
		{"a key that does not compile", func(s *driver.Spec) { s.Polls[1].PortOf.Key = "parts[" }, "port_of key"},
		{"a key that reads what a row lacks", func(s *driver.Spec) { s.Polls[1].PortOf.Key = "component.name" }, "port_of key"},
		{"a key that is no text", func(s *driver.Spec) { s.Polls[1].PortOf.Key = "len(parts)" }, "port_of key"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := portSpec()
			c.mut(s)
			err := s.Validate(catalog())
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("Validate = %v, want a refusal naming %q", err, c.want)
			}
		})
	}
}

func TestAPortKeyReadsTheRowsInstancePartsAndValues(t *testing.T) {
	for _, c := range []struct {
		src, instance, want string
		values              map[string]string
	}{
		{"parts[1]", "0.3.1", "3", nil},
		{"instance", "ge2", "ge2", nil},
		{"values['fdb-port']", "1.2.0.0.0.0.0.1", "7", map[string]string{"fdb-port": "7"}},
		{"trimPrefix(instance, 'port-')", "port-4", "4", nil},
	} {
		k, err := driver.CompilePortKey(c.src)
		if err != nil {
			t.Fatalf("compile %q: %v", c.src, err)
		}
		got, err := k.Of(c.instance, c.values)
		if err != nil || got != c.want {
			t.Errorf("%q over %q = %q, %v; want %q", c.src, c.instance, got, err, c.want)
		}
	}
	k, err := driver.CompilePortKey("parts[1]")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := k.Of("nodots", nil); err == nil {
		t.Fatalf("parts[1] of a one-part instance = %q, want an error (no such part)", got)
	}
}

// Switch discovery (ADR-2875) reads a neighbor or forwarding row only on the
// port its poll's port_of finds. A poll that reports one of those keys with
// no port_of would feed discovery nothing, with no sign why, so the spec
// check refuses it, at save and at seed alike, and says what to declare.
func TestAPollReportingANeighborOrForwardingKeyMustDeclarePortOf(t *testing.T) {
	for _, key := range []string{"lldp-neighbor-name", "lldp-neighbor-chassis-id", "lldp-neighbor-port-id", "fdb-port"} {
		t.Run(key, func(t *testing.T) {
			cat := catalog()
			cat.lanes[key] = "property"
			s := portSpec()
			s.Polls[1].Emits = append(s.Polls[1].Emits, driver.Emit{Name: key, Extract: driver.Extract{OID: lldpRemSysName}})
			if err := s.Validate(cat); err != nil {
				t.Fatalf("a %s poll with port_of refused: %v", key, err)
			}
			s.Polls[1].PortOf = nil
			err := s.Validate(cat)
			if err == nil {
				t.Fatalf("a poll reporting %s with no port_of passed", key)
			}
			for _, want := range []string{`poll "neighbors"`, key, "declare port_of"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("Validate = %v, want it to name %q", err, want)
				}
			}
		})
	}
}
