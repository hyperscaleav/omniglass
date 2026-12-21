package storage

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/driver"
)

// The pure half of the ports read (#3808): a component's instance read
// regrouped by port, with nothing stored. A port poll's rows are ports, every
// value under a port's instance belongs to it, and a mapped poll's rows go to
// the port their key finds.

func portInst(instance, value, presence string) KeyInstance {
	return KeyInstance{Instance: instance, Value: json.RawMessage(value), TS: time.Unix(1700000000, 0).UTC(), Presence: presence}
}

func onPoll(endpoint, poll, row string) []KeyPoll {
	return []KeyPoll{{Endpoint: endpoint, Poll: poll, Row: row}}
}

func switchDecls() []portPoll {
	return []portPoll{
		{endpoint: "snmp", poll: driver.Poll{Name: "ports", Row: "port", Port: &driver.PortDecl{Type: "rj45", Protocols: []string{"network", "poe"}}}},
		{endpoint: "snmp", poll: driver.Poll{Name: "neighbors", Row: "neighbor", PortOf: &driver.PortOfDecl{Lookup: "port-index", Key: "parts[1]"}}},
		{endpoint: "snmp", poll: driver.Poll{Name: "forwarding", Row: "address", PortOf: &driver.PortOfDecl{Lookup: "port-index", Key: "values['fdb-port']"}}},
	}
}

func TestEveryValueUnderAPortsInstanceAndEveryRowMappedToItIsThePorts(t *testing.T) {
	t.Parallel()
	keys := []KeyInstances{
		{Key: "link-state", Lane: "property", Label: "Link state", Polls: onPoll("snmp", "ports", "port"),
			Instances: []KeyInstance{portInst("ge2", `"up"`, PresenceLive), portInst("ge10", `"down"`, PresenceLive), portInst("ge3", `"up"`, PresenceMissing)}},
		{Key: "port-poe-power", Lane: "metric", Unit: "W", Polls: onPoll("snmp", "ports", "port"),
			Instances: []KeyInstance{portInst("ge2", `11.6`, PresenceLive), portInst("ge10", `0`, PresenceLive), portInst("ge3", `0`, PresenceMissing)}},
		{Key: "port-index", Lane: "property", Polls: onPoll("snmp", "ports", "port"),
			Instances: []KeyInstance{portInst("ge2", `"2"`, PresenceLive), portInst("ge10", `"10"`, PresenceLive), portInst("ge3", `"3"`, PresenceMissing)}},
		{Key: "lldp-neighbor-name", Lane: "property", Polls: onPoll("snmp", "neighbors", "neighbor"),
			Instances: []KeyInstance{portInst("0.2.1", `"cam-1"`, PresenceLive), portInst("0.10.1", `"core"`, PresenceLive),
				portInst("0.9.1", `"lost"`, PresenceLive), portInst("0.2.2", `"gone"`, PresenceMissing), portInst("junk", `"x"`, PresenceLive)}},
		{Key: "fdb-port", Lane: "property", Polls: onPoll("snmp", "forwarding", "address"),
			Instances: []KeyInstance{portInst("1.2.0.0.0.0.0.1", `"2"`, PresenceLive)}},
		// A static key reported under a port's name belongs to it too.
		{Key: "port-label", Lane: "property", Static: true, Polls: onPoll("snmp", "labels", ""),
			Instances: []KeyInstance{portInst("ge2", `"Camera drop"`, PresenceLive)}},
	}
	ports, err := GroupPorts(keys, switchDecls())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, p := range ports {
		names = append(names, p.Name+":"+p.Presence)
	}
	if want := []string{"ge2:live", "ge3:missing", "ge10:live"}; !slices.Equal(names, want) {
		t.Fatalf("ports = %v, want %v (natural order, the port row's presence)", names, want)
	}
	ge2 := ports[0]
	if ge2.Type != "rj45" || ge2.TypeLabel != "RJ45" || len(ge2.Protocols) != 2 || ge2.Protocols[1].Label != "PoE" {
		t.Fatalf("ge2 type and protocols = %+v", ge2)
	}
	if ge2.StateKey != "link-state" {
		t.Fatalf("ge2 state key = %q, want link-state (network's link fact)", ge2.StateKey)
	}
	var vals []string
	for _, v := range ge2.Values {
		vals = append(vals, v.Key+"="+string(v.Value))
	}
	if want := []string{`link-state="up"`, "port-poe-power=11.6", `port-index="2"`, `port-label="Camera drop"`}; !slices.Equal(vals, want) {
		t.Fatalf("ge2 values = %v, want %v", vals, want)
	}
	// port-index is the key the driver's port_of looks up: kept, and marked
	// so the console can leave it out of the card.
	var lookups []string
	for _, v := range ge2.Values {
		if v.Lookup {
			lookups = append(lookups, v.Key)
		}
	}
	if want := []string{"port-index"}; !slices.Equal(lookups, want) {
		t.Fatalf("ge2 lookup values = %v, want %v", lookups, want)
	}
	var rows []string
	for _, r := range ge2.Rows {
		rows = append(rows, fmt.Sprintf("%s %s %d", r.Row, r.Instance, len(r.Values)))
	}
	if want := []string{"neighbor 0.2.1 1", "address 1.2.0.0.0.0.0.1 1"}; !slices.Equal(rows, want) {
		t.Fatalf("ge2 rows = %v, want %v (a missing neighbor left out)", rows, want)
	}
	if len(ports[2].Rows) != 1 || ports[2].Rows[0].Instance != "0.10.1" {
		t.Fatalf("ge10 rows = %+v, want its neighbor 0.10.1 (not ge1's)", ports[2].Rows)
	}
}

func TestAPortReportedByTwoEndpointsIsOnePort(t *testing.T) {
	t.Parallel()
	keys := []KeyInstances{
		{Key: "outlet-state", Lane: "property", Polls: append(onPoll("api", "outlets", "outlet"), onPoll("snmp", "outlets", "outlet")...),
			Instances: []KeyInstance{portInst("1", `"on"`, PresenceLive), portInst("2", `"off"`, PresenceLive)}},
	}
	decls := []portPoll{
		{endpoint: "api", poll: driver.Poll{Name: "outlets", Row: "outlet", Port: &driver.PortDecl{Type: "iec-outlet", Protocols: []string{"ac_power"}}}},
		{endpoint: "snmp", poll: driver.Poll{Name: "outlets", Row: "outlet", Port: &driver.PortDecl{Type: "iec-outlet", Protocols: []string{"ac_power"}}}},
	}
	ports, err := GroupPorts(keys, decls)
	if err != nil {
		t.Fatal(err)
	}
	if len(ports) != 2 || ports[0].Name != "1" || len(ports[0].Values) != 1 || ports[0].StateKey != "outlet-state" || ports[0].Row != "outlet" {
		t.Fatalf("ports = %+v, want outlets 1 and 2, once each", ports)
	}
}

func TestAComponentWithNoPortPollHasNoPorts(t *testing.T) {
	t.Parallel()
	keys := []KeyInstances{{Key: "fan-speed", Lane: "metric", Static: true, Polls: onPoll("http", "fans", "fan"),
		Instances: []KeyInstance{portInst("intake", `1200`, PresenceLive)}}}
	ports, err := GroupPorts(keys, nil)
	if err != nil || len(ports) != 0 {
		t.Fatalf("ports = %+v, %v; want none", ports, err)
	}
}

func TestAMappedRowsPortIsFoundThroughItsDriversLookup(t *testing.T) {
	t.Parallel()
	keys := []KeyInstances{
		{Key: "port-index", Lane: "property", Polls: onPoll("snmp", "ports", "port"),
			Instances: []KeyInstance{portInst("ge1", `"1"`, PresenceLive), portInst("ge12", `12`, PresenceLive)}},
		{Key: "lldp-neighbor-name", Lane: "property", Polls: onPoll("snmp", "neighbors", "neighbor"),
			Instances: []KeyInstance{portInst("0.12.1", `"core"`, PresenceLive), portInst("0.5.1", `"far"`, PresenceLive)}},
	}
	rows, err := MappedPortRows(keys, switchDecls())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range rows {
		got = append(got, r.Instance+"->"+r.Port+"/"+r.Key)
	}
	// A row no port carries the key of keeps the key it read, and no port.
	if want := []string{"0.5.1->/5", "0.12.1->ge12/12"}; !slices.Equal(got, want) {
		t.Fatalf("mapped rows = %v, want %v", got, want)
	}
}
