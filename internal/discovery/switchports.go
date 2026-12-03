// Package discovery finds dependency edges in what the fleet already reports
// and says which it found, with the evidence, for an operator to accept or
// dismiss (#2875, ADR-2875). It decides nothing on its own: every function here
// is pure, and what it returns is a proposal, never an edge.
package discovery

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
)

// A switch's port dependencies (#2875): what a switch knows is plugged into
// each of its ports, read from two tables it serves. LLDP-MIB's lldpRemTable
// is each port's neighbor in the neighbor's own words (its system name and
// chassis id); Q-BRIDGE-MIB's dot1qTpFdbTable is each MAC address the switch
// learned and the port it learned it on. A neighbor or an address that names
// exactly one known component on exactly one port proposes "that component
// depends on this switch, at this port".
//
// The two tables differ in what they prove. An LLDP row is the neighbor
// itself, one hop away. A learned address only says frames from it arrive on
// the port, which on an uplink is true of everything beyond it, so an address
// proposes only on a port where no more than one known component is learned
// and whose LLDP neighbor, if it names a known component, is that component. Where the two
// disagree, LLDP names the port and the forwarding entry stays in the
// evidence with its own port.

// The tables and the fields a piece of evidence names, in the MIBs' words.
const (
	TableLLDP       = "lldpRemTable"
	TableFDB        = "dot1qTpFdbTable"
	FieldSystemName = "lldpRemSysName"
	FieldChassisID  = "lldpRemChassisId"
	FieldFDBAddress = "dot1qTpFdbAddress"
)

// SwitchTables is one switch's tables as its latest complete reads saw them.
type SwitchTables struct {
	// Switch is the switch's component id: it never depends on itself.
	Switch string
	// Ports are the switch's ports, each named as its port table names it
	// (ifName) with its index (ifIndex). LLDP's local port and the forwarding
	// table's port are read as that ifIndex, true of the Gantry line and many
	// switches (ADR-2875 point 4); a number no port carries names the port by
	// itself.
	Ports      []Port
	Neighbors  []LLDPRow
	Forwarding []FDBRow
}

// Port is a port of the switch: its name (the port table's row) and its index.
type Port struct{ Name, Index string }

// LLDPRow is one row of lldpRemTable: its index (time mark, local port,
// remote index) and the neighbor's chassis id, port id and system name.
type LLDPRow struct{ Row, ChassisID, PortID, SystemName string }

// FDBRow is one row of dot1qTpFdbTable: its index (the filtering database and
// the address's six octets) and the port the address was learned on.
type FDBRow struct{ Row, Port string }

// Known is a component a neighbor may be: its id and name, and the hostnames
// and MAC addresses it reports of itself.
type Known struct {
	ID, Name        string
	Hostnames, MACs []string
}

// Evidence is one table entry behind a proposal: the table, the row, the field
// that matched and its value, and the port that entry puts the component on.
type Evidence struct {
	Table string `json:"table"`
	Row   string `json:"row"`
	Field string `json:"field"`
	Value string `json:"value"`
	Port  string `json:"port"`
}

// PortProposal is "Component depends on the switch, at Port", with the entries
// that say so.
type PortProposal struct {
	Component string
	Port      string
	Evidence  []Evidence
}

// finding is what the tables say of one component: the ports each table
// puts it on and the entries that do.
type finding struct {
	lldpPorts, fdbPorts []string
	evidence            []Evidence
}

// MatchSwitchPorts pairs a switch's neighbor and forwarding entries with the
// known components and proposes each component it finds on exactly one port,
// ordered by port (the port table's order, else naturally) then component.
// Pure.
func MatchSwitchPorts(t SwitchTables, known []Known) []PortProposal {
	ix := newIndex(known, t.Switch)
	portName := map[string]string{}
	portOrder := map[string]int{}
	for i, p := range t.Ports {
		if p.Index != "" {
			portName[p.Index] = p.Name
		}
		portOrder[p.Name] = i
	}
	name := func(number string) string {
		if n, ok := portName[number]; ok {
			return n
		}
		return number
	}
	found := map[string]*finding{}
	get := func(id string) *finding {
		f, ok := found[id]
		if !ok {
			f = &finding{}
			found[id] = f
		}
		return f
	}

	// LLDP: the neighbor names itself. A row naming two components (its name
	// one's, its chassis another's) is ambiguous and proposes neither.
	neighbor := map[string]map[string]bool{} // the known components a port's neighbors are
	for _, r := range t.Neighbors {
		local, ok := LLDPLocalPort(r.Row)
		if !ok {
			continue
		}
		port := name(local)
		var ev []Evidence
		ids := map[string]bool{}
		if mac := NormalizeMAC(r.ChassisID); mac != "" {
			if id, ok := ix.byMAC[mac]; ok {
				ids[id] = true
				ev = append(ev, Evidence{Table: TableLLDP, Row: r.Row, Field: FieldChassisID, Value: r.ChassisID, Port: port})
			}
		}
		if id, ok := ix.byName(r.SystemName); ok {
			ids[id] = true
			ev = append(ev, Evidence{Table: TableLLDP, Row: r.Row, Field: FieldSystemName, Value: r.SystemName, Port: port})
		}
		if len(ids) != 1 {
			continue
		}
		for id := range ids {
			if neighbor[port] == nil {
				neighbor[port] = map[string]bool{}
			}
			neighbor[port][id] = true
			f := get(id)
			if !slices.Contains(f.lldpPorts, port) {
				f.lldpPorts = append(f.lldpPorts, port)
			}
			f.evidence = append(f.evidence, ev...)
		}
	}

	// The forwarding table: a learned address. A port carrying more than one
	// known component is an uplink, and one whose LLDP neighbor is another
	// known component carries the address from beyond that neighbor. A
	// neighbor that names no known component (a factory system name, a
	// chassis ID rendered as raw octets) leaves the address its say.
	type learned struct{ id, mac, row, port string }
	var hits []learned
	perPort := map[string]map[string]bool{}
	for _, r := range t.Forwarding {
		mac, ok := FDBAddress(r.Row)
		if !ok || r.Port == "" {
			continue
		}
		id, ok := ix.byMAC[mac]
		if !ok {
			continue
		}
		port := name(r.Port)
		hits = append(hits, learned{id: id, mac: mac, row: r.Row, port: port})
		if perPort[port] == nil {
			perPort[port] = map[string]bool{}
		}
		perPort[port][id] = true
	}
	for _, h := range hits {
		if len(perPort[h.port]) > 1 || (len(neighbor[h.port]) > 0 && !neighbor[h.port][h.id]) {
			continue
		}
		f := get(h.id)
		if !slices.Contains(f.fdbPorts, h.port) {
			f.fdbPorts = append(f.fdbPorts, h.port)
		}
		f.evidence = append(f.evidence, Evidence{Table: TableFDB, Row: h.row, Field: FieldFDBAddress, Value: h.mac, Port: h.port})
	}

	var out []PortProposal
	for id, f := range found {
		var port string
		switch {
		case len(f.lldpPorts) == 1:
			port = f.lldpPorts[0]
		case len(f.lldpPorts) == 0 && len(f.fdbPorts) == 1:
			port = f.fdbPorts[0]
		default:
			continue // on several ports: a LAG or a loop, not this cut's to guess
		}
		out = append(out, PortProposal{Component: id, Port: port, Evidence: f.evidence})
	}
	slices.SortFunc(out, func(a, b PortProposal) int {
		oa, aok := portOrder[a.Port]
		ob, bok := portOrder[b.Port]
		switch {
		case aok && bok && oa != ob:
			return cmp.Compare(oa, ob)
		case aok != bok:
			if aok {
				return -1
			}
			return 1
		}
		return cmp.Or(NaturalCompare(a.Port, b.Port), cmp.Compare(a.Component, b.Component))
	})
	return out
}

// index finds a known component by a MAC address or a name, leaving out the
// switch itself and any value two components share.
type index struct {
	byMAC map[string]string
	names map[string]string
}

func newIndex(known []Known, self string) index {
	ix := index{byMAC: map[string]string{}, names: map[string]string{}}
	shared := map[string]bool{}
	put := func(m map[string]string, key, id string) {
		if key == "" {
			return
		}
		if prev, ok := m[key]; ok && prev != id {
			shared[key] = true
			return
		}
		m[key] = id
	}
	for _, k := range known {
		if k.ID == self {
			continue
		}
		for _, m := range k.MACs {
			put(ix.byMAC, NormalizeMAC(m), k.ID)
		}
		put(ix.names, strings.ToLower(k.Name), k.ID)
		for _, h := range k.Hostnames {
			h = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(h), "."))
			put(ix.names, h, k.ID)
			if first, _, ok := strings.Cut(h, "."); ok {
				put(ix.names, first, k.ID)
			}
		}
	}
	for key := range shared {
		delete(ix.byMAC, key)
		delete(ix.names, key)
	}
	return ix
}

// byName finds the component a system name names: the whole name, else its
// first label (a fully qualified name for a component known by its short one).
func (ix index) byName(sysName string) (string, bool) {
	s := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(sysName), "."))
	if s == "" {
		return "", false
	}
	if id, ok := ix.names[s]; ok {
		return id, true
	}
	if first, _, ok := strings.Cut(s, "."); ok {
		id, ok := ix.names[first]
		return id, ok
	}
	return "", false
}

// LLDPLocalPort reads the local port number out of an lldpRemTable row index
// (lldpRemTimeMark.lldpRemLocalPortNum.lldpRemIndex).
func LLDPLocalPort(row string) (string, bool) {
	arcs := strings.Split(row, ".")
	if len(arcs) != 3 || !isNumber(arcs[1]) {
		return "", false
	}
	return arcs[1], true
}

// FDBAddress reads the MAC address out of a dot1qTpFdbTable row index
// (dot1qFdbId, then the address's six octets in decimal), lower case and
// colon separated.
func FDBAddress(row string) (string, bool) {
	arcs := strings.Split(row, ".")
	if len(arcs) < 7 {
		return "", false
	}
	parts := make([]string, 6)
	for i, o := range arcs[len(arcs)-6:] {
		n, err := strconv.ParseUint(o, 10, 8)
		if err != nil {
			return "", false
		}
		parts[i] = hexOctet(n)
	}
	return strings.Join(parts, ":"), true
}

// NormalizeMAC writes a MAC address in any of the forms agents and devices
// print it (colons or dashes, dotted triples, bare or 0x-prefixed hex, octets
// without their leading zero) lower case and colon separated; anything else
// is "".
func NormalizeMAC(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var octets []string
	switch {
	case strings.ContainsAny(s, ":-"):
		if strings.HasSuffix(s, ":") || strings.HasSuffix(s, "-") {
			return ""
		}
		octets = strings.FieldsFunc(s, func(r rune) bool { return r == ':' || r == '-' })
	case strings.Count(s, ".") == 2:
		octets = pairs(strings.ReplaceAll(s, ".", ""))
	default:
		octets = pairs(strings.TrimPrefix(s, "0x"))
	}
	if len(octets) != 6 {
		return ""
	}
	out := make([]string, 6)
	for i, o := range octets {
		if len(o) == 0 || len(o) > 2 {
			return ""
		}
		n, err := strconv.ParseUint(o, 16, 8)
		if err != nil {
			return ""
		}
		out[i] = hexOctet(n)
	}
	return strings.Join(out, ":")
}

func hexOctet(n uint64) string { return strconv.FormatUint(n+0x100, 16)[1:] }

// pairs splits twelve hex digits into six octets, and anything else into none.
func pairs(hex string) []string {
	if len(hex) != 12 {
		return nil
	}
	out := make([]string, 0, 6)
	for i := 0; i < 12; i += 2 {
		out = append(out, hex[i:i+2])
	}
	return out
}

func isNumber(s string) bool {
	_, err := strconv.ParseUint(s, 10, 32)
	return err == nil
}

// NaturalCompare orders port names as people count them: ge2 before ge10.
func NaturalCompare(a, b string) int {
	for a != "" && b != "" {
		ra, rb := leadingRun(a), leadingRun(b)
		if isNumber(ra) && isNumber(rb) {
			na, _ := strconv.ParseUint(ra, 10, 32)
			nb, _ := strconv.ParseUint(rb, 10, 32)
			if na != nb {
				return cmp.Compare(na, nb)
			}
		} else if c := strings.Compare(ra, rb); c != 0 {
			return c
		}
		a, b = a[len(ra):], b[len(rb):]
	}
	return cmp.Compare(len(a), len(b))
}

// leadingRun is s's leading run of digits, or of anything else.
func leadingRun(s string) string {
	digit := s[0] >= '0' && s[0] <= '9'
	i := 1
	for i < len(s) && (s[i] >= '0' && s[i] <= '9') == digit {
		i++
	}
	return s[:i]
}
