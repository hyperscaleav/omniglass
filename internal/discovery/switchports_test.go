package discovery

import (
	"reflect"
	"testing"
)

// The rack every case starts from: a switch with ports ge1 to ge4, and three
// known components. Each neighbor and forwarding row names the port the
// driver's lookup found it on (the storage read resolves it, #3808).
func rack() (SwitchTables, []Known) {
	tables := SwitchTables{
		Switch: "sw",
		Ports:  []string{"ge1", "ge2", "ge3", "ge4"},
	}
	known := []Known{
		{ID: "bar", Name: "boi-17c-300-bar", MACs: []string{"02:00:00:00:00:01"}},
		{ID: "cam", Name: "boi-17c-300-cam", Hostnames: []string{"cam-300.example.com"}},
		{ID: "tp", Name: "boi-17c-300-tp", MACs: []string{"02:00:00:00:00:03"}},
		{ID: "sw", Name: "boi-17c-300-sw", MACs: []string{"02:00:00:00:00:ff"}},
	}
	return tables, known
}

func TestAnLLDPNeighborNamedByItsSystemNameIsProposedOnItsPort(t *testing.T) {
	tables, known := rack()
	tables.Neighbors = []LLDPRow{{Row: "0.2.1", Port: "ge2", ChassisID: "02:00:00:00:00:09", PortID: "eth0", SystemName: "BOI-17C-300-CAM"}}
	got := MatchSwitchPorts(tables, known)
	want := []PortProposal{{Component: "cam", Port: "ge2", Neighbors: 1, Evidence: []Evidence{
		{Table: TableLLDP, Row: "0.2.1", Field: FieldSystemName, Value: "BOI-17C-300-CAM", Port: "ge2"},
	}}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}

func TestAHostnameMatchesBySystemNameOrItsFirstLabel(t *testing.T) {
	tables, known := rack()
	tables.Neighbors = []LLDPRow{{Row: "0.3.1", Port: "ge3", SystemName: "cam-300"}}
	got := MatchSwitchPorts(tables, known)
	if len(got) != 1 || got[0].Component != "cam" || got[0].Port != "ge3" {
		t.Fatalf("a system name that is the hostname's first label: want cam on ge3, got %+v", got)
	}
}

func TestTheChassisMACAndTheForwardingTableAgreeAsEvidence(t *testing.T) {
	tables, known := rack()
	tables.Neighbors = []LLDPRow{{Row: "0.1.1", Port: "ge1", ChassisID: "02:00:00:00:00:01", SystemName: "boi-17c-300-bar"}}
	tables.Forwarding = []FDBRow{{Row: "1.2.0.0.0.0.1", Port: "ge1"}}
	got := MatchSwitchPorts(tables, known)
	want := []PortProposal{{Component: "bar", Port: "ge1", Neighbors: 1, Evidence: []Evidence{
		{Table: TableLLDP, Row: "0.1.1", Field: FieldChassisID, Value: "02:00:00:00:00:01", Port: "ge1"},
		{Table: TableLLDP, Row: "0.1.1", Field: FieldSystemName, Value: "boi-17c-300-bar", Port: "ge1"},
		{Table: TableFDB, Row: "1.2.0.0.0.0.1", Field: FieldFDBAddress, Value: "02:00:00:00:00:01", Port: "ge1"},
	}}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}

// A device may announce itself in two rows of the neighbor table, under two
// names. It is one device by its chassis ID, and two chassis IDs are two.
func TestAProposalSaysHowManyDevicesTheSwitchSeesOnThePort(t *testing.T) {
	for name, tc := range map[string]struct {
		neighbors []LLDPRow
		want      int
	}{
		"one device under two names": {[]LLDPRow{{Row: "0.2.1", Port: "ge2", ChassisID: "02:00:00:00:00:09", SystemName: "boi-17c-300-cam"}, {Row: "0.2.2", Port: "ge2", ChassisID: "02:00:00:00:00:09", SystemName: "other"}}, 1},
		"two devices":                {[]LLDPRow{{Row: "0.2.1", Port: "ge2", ChassisID: "02:00:00:00:00:09", SystemName: "boi-17c-300-cam"}, {Row: "0.2.2", Port: "ge2", ChassisID: "02:00:00:00:00:0a", SystemName: "other"}}, 2},
	} {
		tables, known := rack()
		tables.Neighbors = tc.neighbors
		got := MatchSwitchPorts(tables, known)
		if len(got) != 1 || got[0].Neighbors != tc.want {
			t.Errorf("%s: want the camera and %d on the port, got %+v", name, tc.want, got)
		}
	}
	tables, known := rack()
	tables.Forwarding = []FDBRow{{Row: "1.2.0.0.0.0.3", Port: "ge4"}}
	if got := MatchSwitchPorts(tables, known); len(got) != 1 || got[0].Neighbors != 0 {
		t.Errorf("no neighbor named: want 0 on the port, got %+v", got)
	}
}

func TestTheForwardingTableAloneProposesAPortCarryingOneKnownComponent(t *testing.T) {
	tables, known := rack()
	tables.Forwarding = []FDBRow{{Row: "1.2.0.0.0.0.3", Port: "ge4"}}
	got := MatchSwitchPorts(tables, known)
	if len(got) != 1 || got[0].Component != "tp" || got[0].Port != "ge4" || got[0].Evidence[0].Table != TableFDB {
		t.Fatalf("one known MAC on ge4: want tp on ge4 from the forwarding table, got %+v", got)
	}
}

// An uplink carries the MACs of everything beyond it: a port where more than
// one known component is learned proposes none of them.
func TestAPortCarryingSeveralKnownComponentsIsAnUplinkAndProposesNone(t *testing.T) {
	tables, known := rack()
	tables.Forwarding = []FDBRow{{Row: "1.2.0.0.0.0.1", Port: "ge4"}, {Row: "1.2.0.0.0.0.3", Port: "ge4"}}
	if got := MatchSwitchPorts(tables, known); len(got) != 0 {
		t.Fatalf("two known components learned on ge4: want no proposal, got %+v", got)
	}
}

func TestAForwardingEntryOnAPortWhoseLLDPNeighborIsSomeoneElseProposesNothing(t *testing.T) {
	tables, known := rack()
	tables.Neighbors = []LLDPRow{{Row: "0.4.1", Port: "ge4", SystemName: "boi-17c-300-cam"}}
	tables.Forwarding = []FDBRow{{Row: "1.2.0.0.0.0.3", Port: "ge4"}}
	got := MatchSwitchPorts(tables, known)
	if len(got) != 1 || got[0].Component != "cam" {
		t.Fatalf("ge4's neighbor is the camera: want the camera alone, got %+v", got)
	}
}

// LLDP is the neighbor's own word, the forwarding table a learned address:
// where they disagree the LLDP port is proposed and the forwarding entry
// stays in the evidence with its own port, for the operator to see.
func TestWhereLLDPAndTheForwardingTableDisagreeLLDPNamesThePort(t *testing.T) {
	tables, known := rack()
	tables.Neighbors = []LLDPRow{{Row: "0.1.1", Port: "ge1", SystemName: "boi-17c-300-bar"}}
	tables.Forwarding = []FDBRow{{Row: "1.2.0.0.0.0.1", Port: "ge3"}}
	got := MatchSwitchPorts(tables, known)
	if len(got) != 1 || got[0].Port != "ge1" || len(got[0].Evidence) != 2 || got[0].Evidence[1].Port != "ge3" {
		t.Fatalf("LLDP says ge1, the forwarding table ge3: want ge1 with both entries, got %+v", got)
	}
}

func TestAComponentSeenOnTwoPortsIsAmbiguousAndNotProposed(t *testing.T) {
	tables, known := rack()
	tables.Neighbors = []LLDPRow{{Row: "0.1.1", Port: "ge1", SystemName: "boi-17c-300-bar"}, {Row: "0.2.1", Port: "ge2", SystemName: "boi-17c-300-bar"}}
	if got := MatchSwitchPorts(tables, known); len(got) != 0 {
		t.Fatalf("the bar on ge1 and ge2: want no proposal, got %+v", got)
	}
	tables.Neighbors = nil
	tables.Forwarding = []FDBRow{{Row: "1.2.0.0.0.0.1", Port: "ge1"}, {Row: "2.2.0.0.0.0.1", Port: "ge2"}}
	if got := MatchSwitchPorts(tables, known); len(got) != 0 {
		t.Fatalf("the bar learned on ge1 and ge2: want no proposal, got %+v", got)
	}
}

func TestANeighborMatchingTwoComponentsIsAmbiguousAndNotProposed(t *testing.T) {
	tables, known := rack()
	// The system name is the bar's, the chassis MAC the panel's.
	tables.Neighbors = []LLDPRow{{Row: "0.1.1", Port: "ge1", ChassisID: "02:00:00:00:00:03", SystemName: "boi-17c-300-bar"}}
	if got := MatchSwitchPorts(tables, known); len(got) != 0 {
		t.Fatalf("one neighbor naming two components: want no proposal, got %+v", got)
	}
}

func TestTheSwitchItselfAndUnknownNeighborsAreNeverProposed(t *testing.T) {
	tables, known := rack()
	tables.Neighbors = []LLDPRow{{Row: "0.1.1", Port: "ge1", SystemName: "boi-17c-300-sw"}, {Row: "0.2.1", Port: "ge2", SystemName: "printer-4"}}
	tables.Forwarding = []FDBRow{{Row: "1.2.0.0.0.0.255", Port: "ge3"}, {Row: "1.2.0.0.0.0.77", Port: "ge4"}}
	if got := MatchSwitchPorts(tables, known); len(got) != 0 {
		t.Fatalf("the switch's own name and MAC and an unknown printer: want no proposal, got %+v", got)
	}
}

func TestAPortTheSwitchDoesNotListKeepsItsOwnName(t *testing.T) {
	tables, known := rack()
	tables.Ports = nil
	tables.Neighbors = []LLDPRow{{Row: "0.7.1", Port: "7", SystemName: "boi-17c-300-cam"}}
	got := MatchSwitchPorts(tables, known)
	if len(got) != 1 || got[0].Port != "7" {
		t.Fatalf("no port table: want port 7 by its number, got %+v", got)
	}
}

func TestMalformedRowsAreSkipped(t *testing.T) {
	tables, known := rack()
	tables.Neighbors = []LLDPRow{{Row: "7", SystemName: "boi-17c-300-cam"}} // its driver's lookup found no port
	tables.Forwarding = []FDBRow{{Row: "1.2.3", Port: "1"}, {Row: "1.2.0.0.0.0.1", Port: ""}}
	if got := MatchSwitchPorts(tables, known); len(got) != 0 {
		t.Fatalf("rows whose index names no port or MAC: want nothing, got %+v", got)
	}
}

func TestProposalsAreOrderedByPortThenComponent(t *testing.T) {
	tables, known := rack()
	tables.Neighbors = []LLDPRow{{Row: "0.3.1", Port: "ge3", SystemName: "boi-17c-300-cam"}, {Row: "0.1.1", Port: "ge1", SystemName: "boi-17c-300-bar"}}
	got := MatchSwitchPorts(tables, known)
	if len(got) != 2 || got[0].Port != "ge1" || got[1].Port != "ge3" {
		t.Fatalf("want ge1 then ge3, got %+v", got)
	}
}

func TestNormalizeMAC(t *testing.T) {
	for in, want := range map[string]string{
		"02:00:00:00:00:0A":  "02:00:00:00:00:0a",
		"02-00-00-00-00-0a":  "02:00:00:00:00:0a",
		"0200.0000.000a":     "02:00:00:00:00:0a",
		"02000000000a":       "02:00:00:00:00:0a",
		"0x02000000000a":     "02:00:00:00:00:0a",
		"2:0:0:0:0:a":        "02:00:00:00:00:0a",
		"not a mac":          "",
		"02:00:00:00:00":     "",
		"02:00:00:00:00:0a:": "",
	} {
		if got := NormalizeMAC(in); got != want {
			t.Errorf("NormalizeMAC(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRowIndexes(t *testing.T) {
	if m, ok := FDBAddress("1.2.0.0.0.0.10"); !ok || m != "02:00:00:00:00:0a" {
		t.Errorf("fdb 1.2.0.0.0.0.10: want 02:00:00:00:00:0a, got %q %v", m, ok)
	}
	if _, ok := FDBAddress("1.2.0.0.0.0.300"); ok {
		t.Error("fdb octet 300: want no address")
	}
}

// An LLDP neighbor that names no known component (a factory system name, a
// chassis ID an agent rendered as raw octets) does not silence the
// forwarding table on its port: the address still names the component.
func TestAnUnknownLLDPNeighborLeavesTheForwardingTableItsSay(t *testing.T) {
	tables, known := rack()
	tables.Neighbors = []LLDPRow{{Row: "0.4.1", Port: "ge4", SystemName: "AXIS-ACCC8E000003"}}
	tables.Forwarding = []FDBRow{{Row: "1.2.0.0.0.0.3", Port: "ge4"}}
	got := MatchSwitchPorts(tables, known)
	if len(got) != 1 || got[0].Component != "tp" || got[0].Port != "ge4" {
		t.Fatalf("an unknown neighbor on ge4 with the panel's MAC learned there: want tp on ge4, got %+v", got)
	}
}
