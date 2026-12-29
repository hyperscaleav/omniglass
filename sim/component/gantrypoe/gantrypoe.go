// Package gantrypoe is the Gantry PoE line, a Go component family: a managed Power
// over Ethernet switch, the box an AV rack's networked components (the bar, the camera,
// the touch panels) are plugged into. An operator watches it for its own health and
// for each port: whether it has a link, at what speed, what it powers and how many
// frames came in bad. The 8-, 24- and 48-port models differ by their port count alone.
//
// Its face is SNMP, and it answers what a managed switch does:
//
//   - the MIB-II system group;
//   - the port table (#2892), one row a port indexed by its number, served as a table
//     read as each request arrives: IF-MIB's ifTable (ifIndex, ifDescr, ifSpeed, ifAdminStatus,
//     ifOperStatus, ifInErrors, ifOutErrors) and ifXTable (ifName, ifHighSpeed), and
//     the Gantry enterprise arc's port columns at 1.3.6.1.4.1.55570.2.1.<column>.<port>
//     (column 1 the PoE draw in milliwatts, 2 the frames in error, received and sent
//     together);
//   - RFC 3621's POWER-ETHERNET-MIB: each port's detection status (a table of its
//     own, indexed by group 1 and the port) and the main supply's nominal and
//     consumed watts;
//   - the rest of the Gantry arc: the chassis at .1 (cpu in percent, temperature, fan,
//     PoE milliwatts delivered, the budget used in thousandths) and identity at .5;
//   - each port's PoE setting (#4168), the arc's port column 3 (1 on, 2 off);
//   - what the switch knows of its neighbors: LLDP-MIB's lldpRemTable (the peer's
//     chassis MAC, port and system name per port) and Q-BRIDGE-MIB's dot1qTpFdbTable
//     (each learned MAC and the port it was seen on).
//
// It also has a web API on port 80 behind a login (#4168), the way a managed switch
// does beside its SNMP agent: a JSON document of the switch and its ports, and a
// call that turns one port's power on, off or on again after a delay (a cycle). The
// port's PoE setting is the input its power declaration (portsOf) reads, so
// turning it off darkens what the port powers, and a component with its own power
// keeps running.
//
// The ports are wired by a fixed rule, so a room's rack is the same every time: the
// first ports carry the rack's peers in Peers order, each a room peer, the component
// of that product in the switch's own room (an identity token in the port's defaults,
// {room-component:<product>} for its hostname and {room-component:mac:<product>} for
// the address it reports of itself). The last port is the uplink, and every port
// between them is empty. A room without a peer's product leaves its port empty, and
// an empty port is down.
//
// The neighbor tables are built from the state the component starts with, so an LLDP
// or forwarding row exists only for a port whose peer resolved. Each port
// declares its link and, where its peer draws PoE, its power, as expressions
// the engine works out each settle (#3831, portsOf): while the peer is dark or
// the cable is out the engine holds the port's link down, so the switch reports
// the port down (#2875), and while a port delivers no PoE its peer has no power.
package gantrypoe

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/sim/behave"
	"github.com/hyperscaleav/omniglass/sim/component/internal/bind"
	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/surface"
	"github.com/hyperscaleav/omniglass/sim/surface/httpapi"
	"github.com/hyperscaleav/omniglass/sim/surface/snmp"
	"github.com/hyperscaleav/omniglass/sim/wire"
)

// Name is the family's id, the profile name a component of no chosen model carries.
const Name = "gantry-poe"

// Row is one model of the line: its product and how many ports it has. Nothing
// else differs between the models.
type Row struct {
	// Product is the catalog product the row simulates.
	Product string
	// Ports is how many ports the model has, the last its uplink.
	Ports int
}

// ModelName is how the model names itself (sysDescr, the console).
func (r Row) ModelName() string { return fmt.Sprintf("PoE %d", r.Ports) }

// Summary describes the product where the console lists it.
func (r Row) Summary() string {
	return fmt.Sprintf("Gantry PoE %d, managed %d-port PoE switch", r.Ports, r.Ports)
}

// Rows is the model table: the PoE line, one row a port count.
var Rows = []Row{
	{Product: "gantry-poe-8", Ports: 8},
	{Product: "gantry-poe-24", Ports: 24},
	{Product: "gantry-poe-48", Ports: 48},
}

// The line's firmware and PoE budget, the same on every model.
const (
	firmware = "2.4.1"
	budgetMW = 125000
)

// The enterprise number of Gantry's (fictional) arc.
const enterprise = 55570

// Peer is a component the rack plugs into the switch.
type Peer struct {
	// Product is the catalog product of the peer, found in the switch's room.
	Product string
	// SpeedMbps is the rate the port negotiates with it, DrawMW what it draws in
	// milliwatts (zero for a peer that powers itself).
	SpeedMbps, DrawMW int
}

// Peers are the rack's peers in port order, from port 1: the rule that decides
// who is plugged in where on every model.
var Peers = []Peer{
	{Product: "kestrel-vroom", SpeedMbps: 1000, DrawMW: 25500},
	{Product: "kestrel-gaze-p2", SpeedMbps: 1000, DrawMW: 12000},
	{Product: "kestrel-relay-c1", SpeedMbps: 1000},
	{Product: "newtron-panel-7", SpeedMbps: 1000, DrawMW: 13000},
	{Product: "newtron-slate-5", SpeedMbps: 100, DrawMW: 8000},
	{Product: "tessellate-census-c1", SpeedMbps: 100, DrawMW: 4000},
	{Product: "newtron-core-3", SpeedMbps: 1000},
}

// Wire is one cable of the rack's rule: the port at one end and the product
// of the peer plugged into the other.
type Wire struct {
	Port    string
	Product string
}

// Wiring is the cables the rule plugs into a switch product's ports, in port
// order: the same peers portsFor puts on the ports, so a seed that reads it
// and a switch that reports its neighbors agree. The uplink and the ports past
// the rule have none. It is false for a product that is not a switch of the line.
func Wiring(product string) ([]Wire, bool) {
	for _, r := range Rows {
		if r.Product != product {
			continue
		}
		var out []Wire
		for i := range r.Ports - 1 {
			if p, ok := peerAt(i); ok {
				out = append(out, Wire{Port: portName(i), Product: p.Product})
			}
		}
		return out, true
	}
	return nil, false
}

// portName is the name of the port at index i.
func portName(i int) string { return fmt.Sprintf("ge%d", i+1) }

// uplinkMbps is the uplink's rate.
const uplinkMbps = 1000

// peerAt is the peer the rule plugs into the port at index i, none past them.
func peerAt(i int) (Peer, bool) {
	if i < 0 || i >= len(Peers) {
		return Peer{}, false
	}
	return Peers[i], true
}

// maxPorts is the most ports any model has: the paths a tick may write.
func maxPorts() int {
	n := 0
	for _, r := range Rows {
		n = max(n, r.Ports)
	}
	return n
}

// The state paths of the switch.
const (
	pathBootEpoch = "status.device.boot_epoch"
	pathUptime    = "status.device.uptime"
	pathCPU       = "status.chassis.cpu_percent"
	pathTemp      = "status.chassis.temperature_c"
	pathFan       = "status.chassis.fan_rpm"
	pathPorts     = "status.ports"
	pathModel     = "configuration.device.model"
	pathSerial    = "configuration.device.serial"
	pathFirmware  = "configuration.firmware.version"
	pathBudget    = "configuration.poe.budget_mw"
	// pathCycleDelay is how long a cycle holds a port's power off before it
	// comes back on by itself, in seconds, as a real switch declares it.
	pathCycleDelay = "configuration.poe.cycle_delay_s"
	pathHostname   = "configuration.network.hostname"
)

// cycleDelay is the switch's declared cycle delay as it starts.
const cycleDelay = 5

// portPath is a field of the port at index i (port i+1).
func portPath(i int, field string) string { return fmt.Sprintf("%s.%d.%s", pathPorts, i, field) }

// arc is an OID under the Gantry enterprise arc.
func arc(suffix string) string { return fmt.Sprintf("1.3.6.1.4.1.%d.%s", enterprise, suffix) }

// ifOID is a column of IF-MIB's ifTable at a port, ifXOID one of its ifXTable.
func ifOID(column, port int) string  { return ifColumn(column) + "." + strconv.Itoa(port) }
func ifXOID(column, port int) string { return ifXColumn(column) + "." + strconv.Itoa(port) }

// ifColumn and ifXColumn are the column OIDs of ifTable and ifXTable,
// arcColumn one of the Gantry port table's.
func ifColumn(column int) string  { return fmt.Sprintf("1.3.6.1.2.1.2.2.1.%d", column) }
func ifXColumn(column int) string { return fmt.Sprintf("1.3.6.1.2.1.31.1.1.1.%d", column) }
func arcColumn(column int) string { return arc(fmt.Sprintf("2.1.%d", column)) }

// lldp is a column of LLDP-MIB's lldpRemTable at a port: time mark 0, remote index 1.
func lldp(column, port int) string {
	return fmt.Sprintf("1.0.8802.1.1.2.1.4.1.1.%d.0.%d.1", column, port)
}

// fdb is a column of Q-BRIDGE-MIB's dot1qTpFdbTable in FDB 1, at a MAC written as
// the six decimal octets that index it.
func fdb(column int, octets string) string {
	return fmt.Sprintf("1.3.6.1.2.1.17.7.1.2.2.1.%d.1.%s", column, octets)
}

// portsFor is a model's ports as its defaults hold them: the peers' tokens on
// the first ports, the uplink last and the ports between them empty.
func portsFor(r Row) []any {
	ports := make([]any, r.Ports)
	for i := range ports {
		host, mac := "", ""
		if p, ok := peerAt(i); ok && i < r.Ports-1 {
			host, mac = "{room-component:"+p.Product+"}", "{room-component:mac:"+p.Product+"}"
		}
		ports[i] = map[string]any{
			"id": i + 1, "name": portName(i), "descr": fmt.Sprintf("Port %d", i+1),
			"admin": "up", "link": "up", "uplink": i == r.Ports-1,
			"poe_mw": 0, "in_errors": 0, "out_errors": 0,
			"neighbor_host": host, "neighbor_mac": mac,
			// "pulled" while a cable fault holds the cable out of the port
			// (#3807): the link drops and the peer goes dark.
			"cable": "in",
			// "off" while the port's power is cut: a PoE fault holds it (#3807),
			// the control call sets it, and a cycle sets it until the cycle
			// ends. poe_capable says whether the component on the port is powered by
			// the switch at all, by the same rule portsOf declares its power by.
			"poe": "on", "poe_capable": false,
			// when a cycle brings the port's power back on (unix seconds), 0
			// while none is under way.
			"poe_back_at": 0,
		}
		if p, ok := peerAt(i); ok && host != "" {
			ports[i].(map[string]any)["poe_mw"] = p.DrawMW
			ports[i].(map[string]any)["poe_capable"] = p.DrawMW > 0
		}
	}
	return ports
}

func stateFor(r Row) map[string]any {
	return map[string]any{
		"status": map[string]any{
			"device":  map[string]any{"boot_epoch": 0},
			"chassis": map[string]any{"cpu_percent": 9, "temperature_c": 41, "fan_rpm": 2800},
			"ports":   portsFor(r),
			"network": map[string]any{"ipv4": map[string]any{"address": "", "mac": ""}},
		},
		"configuration": map[string]any{
			"device":   map[string]any{"serial": "", "model": r.ModelName(), "manufacturer": "Gantry"},
			"firmware": map[string]any{"version": firmware},
			"poe":      map[string]any{"budget_mw": budgetMW, "cycle_delay_s": cycleDelay},
			"network":  map[string]any{"hostname": ""},
		},
	}
}

// Spec is the family.
func Spec() spec.Spec {
	return spec.Spec{
		Name: Name,
		Identity: spec.Identity{
			Manufacturer: "Gantry", Model: "PoE", ComponentType: "network-device",
			Summary: "Gantry PoE managed PoE switch",
		},
		// A model's state is its own ports list and the name it reports.
		Models: spec.Table(Rows, func(r Row) spec.Model {
			return spec.Model{Product: r.Product, Model: r.ModelName(), Summary: r.Summary(), State: map[string]any{
				"status":        map[string]any{"ports": portsFor(r)},
				"configuration": map[string]any{"device": map[string]any{"model": r.ModelName()}},
			}, Faults: append(cableFaults(r), poeFaults(r)...), Ports: new(portsOf(r))}
		}),
		Interfaces: []wire.Interface{
			{
				Name: "http-api", Protocol: "http", Port: 80, APISurface: "gantry-poe",
				Doc:  wire.Doc{Summary: "Gantry JSON status and port PoE control", Tags: []string{"management", "api"}},
				Auth: wire.Auth{Type: "basic", DefaultUser: "gantry", DefaultPassword: "gantry", Realm: "Gantry PoE", Enforce: true},
			},
			{
				Name: "snmp", Protocol: "snmp", Port: 161, APISurface: "gantry-poe",
				Doc:  wire.Doc{Summary: "SNMP monitoring: ports, PoE, LLDP neighbors and the forwarding table", Tags: []string{"monitoring"}},
				Auth: wire.Auth{Community: "public", RefusedCommunity: "revoked"},
			},
			{Name: "icmp", Protocol: "icmp", Doc: wire.Doc{Summary: "ICMP ping reachability", Tags: []string{"monitoring"}}},
		},
		State: stateFor(Rows[0]), // the 8, the model the line began as
		Ports: portsOf(Rows[0]),
		HTTP: []spec.HTTPRoute{
			{Match: "GET /switch.json", Summary: "Agent block and each port's PoE setting", Handle: statusRoute},
			{Match: "POST /api/ports/poe", Summary: "Turn a port's PoE on, off or cycle it, by its name", Example: "{\"port\": \"ge2\", \"state\": \"off\"}\n", Handle: switchRoute},
		},
		// Uptime is read-derived: now minus the boot anchor, never a timer.
		Elapsed: []spec.Elapsed{{Path: pathUptime, Since: pathBootEpoch}},
		Ticks:   ticks(),
		Surface: surfaceOf,
	}
}

// cableFaults are the faults that pull one port's cable, a fault for each port
// the model has (#3807): the port's cable input reads pulled, and the port's
// declarations (portsOf) take its link down and darken what is plugged into it.
func cableFaults(r Row) []spec.Fault {
	out := make([]spec.Fault, 0, r.Ports)
	for i := range r.Ports {
		out = append(out, spec.Fault{
			Name:    fmt.Sprintf("cable-pulled-ge%d", i+1),
			Summary: fmt.Sprintf("The cable is pulled out of port ge%d: the port has no link and whatever is plugged into it has no network", i+1),
			Pins:    []spec.FaultPin{{Path: portPath(i, "cable"), Value: "pulled"}},
		})
	}
	return out
}

// poeFaults are the faults that cut one port's PoE, a fault for each port the
// model has (#3807): the port's poe input reads off, and its declarations
// (portsOf) take its power to 0 and the component it powers dark, which takes
// the link down with it.
func poeFaults(r Row) []spec.Fault {
	out := make([]spec.Fault, 0, r.Ports)
	for i := range r.Ports {
		out = append(out, spec.Fault{
			Name:    fmt.Sprintf("poe-off-ge%d", i+1),
			Summary: fmt.Sprintf("Port ge%d stops powering what is plugged into it: its PoE power reads 0, the device goes dark and the link drops", i+1),
			Pins:    []spec.FaultPin{{Path: portPath(i, "poe"), Value: "off"}},
		})
	}
	return out
}

// What a port says (#3831). A port has a link while the switch has power, its
// cable is in and what is plugged into it answers. A port that powers its peer
// delivers while the switch has power, its cable is in and its PoE is on;
// powering the peer, it cannot ask whether the peer has power.
const (
	linkExpr  = `powered && input.cable == "in" && peer.answers`
	powerExpr = `powered && input.cable == "in" && input.poe == "on"`
)

// portsOf is a model's ports as the engine works them out: each an RJ45 port
// with a link, read down while it has none, and the ports whose peer draws
// PoE by the rack's rule (the same rule portsFor marks poe_capable by) also
// carrying PoE, read 0 while they deliver none. The switch's own power is the
// default: whatever outlet feeds it.
func portsOf(r Row) spec.Ports {
	out := spec.Ports{List: make([]spec.Port, r.Ports)}
	for i := range r.Ports {
		port := spec.Port{
			Name: portName(i), Type: "rj45", Protocols: []string{"network"}, Peer: portPath(i, "neighbor_host"),
			Inputs: map[string]string{"cable": portPath(i, "cable"), "poe": portPath(i, "poe")},
			Values: []spec.PortValue{{Name: "link", Expr: linkExpr, Holds: []spec.FaultPin{{Path: portPath(i, "link"), Value: "down"}}}},
		}
		if p, ok := peerAt(i); ok && i < r.Ports-1 && p.DrawMW > 0 {
			port.Protocols = append(port.Protocols, "poe")
			port.Values = append(port.Values, spec.PortValue{Name: "power", Expr: powerExpr, Holds: []spec.FaultPin{{Path: portPath(i, "poe_mw"), Value: "0"}}})
		}
		out.List[i] = port
	}
	return out
}

// port is one port as the component reads it now.
type port struct {
	index             int
	peer              Peer
	uplink            bool
	admin, link       string
	neighbor, mac     string
	drawMW            int
	inErrors, outErrs int64
}

// portCount is how many ports the state holds.
func portCount(d spec.Component) int {
	list, _ := d.Read(pathPorts).([]any)
	return len(list)
}

func portOf(d spec.Component, i int) port {
	peer, _ := peerAt(i)
	return port{
		index: i, peer: peer, uplink: spec.Bool(d, portPath(i, "uplink")), admin: spec.String(d, portPath(i, "admin")),
		link:     spec.String(d, portPath(i, "link")),
		neighbor: spec.String(d, portPath(i, "neighbor_host")), mac: spec.String(d, portPath(i, "neighbor_mac")),
		drawMW:   int(spec.Int64(d, portPath(i, "poe_mw"))),
		inErrors: spec.Int64(d, portPath(i, "in_errors")), outErrs: spec.Int64(d, portPath(i, "out_errors")),
	}
}

// resolved is a peer value that names someone: an identity token the room never
// filled in is left as the token's text or empty, and names no one.
func resolved(s string) bool { return s != "" && !strings.Contains(s, "{") }

// plugged is whether a peer is on the port: the uplink always, else a room peer.
func (p port) plugged() bool { return p.uplink || resolved(p.neighbor) }

// up is whether the port has a link: something plugged in, the port not taken
// down, and the far end answering. The engine holds link down while the port's
// declared link is false (portsOf: the switch dark, the cable out, the peer
// dark), as a switch loses the link when the component at the end of its cable
// dies.
func (p port) up() bool { return p.plugged() && p.admin == "up" && p.link != "down" }

// speedMbps is the negotiated rate, none without a link.
func (p port) speedMbps() int {
	switch {
	case !p.up():
		return 0
	case p.uplink:
		return uplinkMbps
	}
	return p.peer.SpeedMbps
}

// powerMW is what the port delivers: what its peer draws, with a link.
func (p port) powerMW() int {
	if !p.up() || p.uplink || p.peer.DrawMW == 0 {
		return 0
	}
	return p.drawMW
}

// totalMW is what the switch delivers over all its ports.
func totalMW(d spec.Component) int {
	var sum int
	for i := range portCount(d) {
		sum += portOf(d, i).powerMW()
	}
	return sum
}

// ticks are the switch's own behavior: the chassis wobbles in its bands, a port's PoE
// draw wanders around what its peer takes, and a port with a link now and then
// counts a frame in error. A tick declares the paths of every port the largest
// model has, and writes the ones its component holds.
func ticks() []spec.Tick {
	out := []spec.Tick{
		bind.DriftWhole("cpu_drift", bind.Seconds(30), pathCPU, behave.Band{Lo: 4, Hi: 28, Step: 3}),
		bind.DriftWhole("temperature_drift", bind.Seconds(60), pathTemp, behave.Band{Lo: 38, Hi: 52, Step: 1}),
		bind.DriftWhole("fan_drift", bind.Seconds(60), pathFan, behave.Band{Lo: 2400, Hi: 3600, Step: 120}),
	}
	for i, p := range Peers {
		if p.DrawMW > 0 {
			out = append(out, bind.DriftWhole(fmt.Sprintf("poe_drift_%d", i+1), bind.Seconds(30), portPath(i, "poe_mw"),
				behave.Band{Lo: float64(p.DrawMW) * 0.8, Hi: float64(p.DrawMW) * 1.1, Step: float64(p.DrawMW) * 0.04}))
		}
	}
	var writes []string
	for i := range maxPorts() {
		writes = append(writes, portPath(i, "in_errors"), portPath(i, "out_errors"))
	}
	out = append(out, bind.CycleBack("poe_cycle", maxPorts(), portCount,
		func(i int) string { return portPath(i, "poe") }, func(i int) string { return portPath(i, "poe_back_at") }, nil, nil))
	return append(out, spec.Tick{
		Name: "port_errors", Interval: bind.Seconds(30), Writes: writes,
		Run: func(d spec.Component, c spec.TickContext) []surface.Change {
			var changes []surface.Change
			for i := range portCount(d) {
				p := portOf(d, i)
				changes = append(changes,
					surface.Change{Path: portPath(i, "in_errors"), Value: behave.PortErrors(p.inErrors, p.up(), behave.DefaultPortErrors, c.Rand)},
					surface.Change{Path: portPath(i, "out_errors"), Value: behave.PortErrors(p.outErrs, p.up(), behave.DefaultPortErrors, c.Rand)})
			}
			return changes
		},
	})
}

// surfaceOf is the SNMP agent. The scalars are the same whatever the room holds;
// the port tables are read as each request arrives, and the LLDP and forwarding
// rows are the ones the component's peers resolved to when it started.
func surfaceOf(d spec.Component) spec.Surface {
	oids := snmp.System{
		Descr: func() string { return spec.String(d, pathModel) }, UptimeSeconds: func() int64 { return spec.Int64(d, pathUptime) },
		DescrPath: pathModel, UptimePath: pathUptime,
	}.OIDs()
	oids = append(oids, snmp.Identity{
		Enterprise: enterprise,
		Firmware:   func() string { return spec.String(d, pathFirmware) }, FirmwarePath: pathFirmware,
		Serial: func() string { return spec.String(d, pathSerial) }, SerialPath: pathSerial,
	}.OIDs()...)
	oids = append(oids, surface.Text("1.3.6.1.2.1.1.5.0", func() string { return spec.String(d, pathHostname) }).At(pathHostname))
	oids = append(oids, chassisOIDs(d)...)
	return spec.Surface{
		OIDs:     append(oids, neighborOIDs(d)...),
		Subtrees: []surface.Subtree{portTable(d), pethPortTable(d)},
	}
}

func chassisOIDs(d spec.Component) []surface.OID {
	budget := func() int { return int(spec.Int64(d, pathBudget)) }
	return []surface.OID{
		surface.Integer(arc("1.1.0"), func() int { return int(spec.Int64(d, pathCPU)) }).At(pathCPU),
		surface.Integer(arc("1.2.0"), func() int { return int(spec.Int64(d, pathTemp)) }).At(pathTemp),
		surface.Integer(arc("1.3.0"), func() int { return int(spec.Int64(d, pathFan)) }).At(pathFan),
		surface.Integer(arc("1.4.0"), func() int { return totalMW(d) }).At(pathPorts),
		// The share of the budget in thousandths, the way an agent reports a ratio.
		surface.Integer(arc("1.5.0"), func() int { return totalMW(d) * 1000 / max(budget(), 1) }).At(pathBudget),
		// RFC 3621 pethMainPseNominalPower and pethMainPseConsumptionPower, in watts.
		surface.Gauge("1.3.6.1.2.1.105.1.3.1.1.2.1", func() uint { return uint(budget() / 1000) }).At(pathBudget),
		surface.Gauge("1.3.6.1.2.1.105.1.3.1.1.4.1", func() uint { return uint(totalMW(d) / 1000) }).At(pathPorts),
	}
}

// portIndexes is the row index of each port the state holds, its number, with
// the port's position in the state.
func portIndexes(d spec.Component) map[string]int {
	out := map[string]int{}
	for i := range portCount(d) {
		out[spec.String(d, portPath(i, "id"))] = i
	}
	return out
}

// rowsOf is the table's rows, the ports the state holds, each by its number
// with the prefix its table's index carries ("" for the port table, "1." for
// RFC 3621's group 1).
func rowsOf(d spec.Component, prefix string) func() []string {
	return func() []string {
		out := make([]string, 0, portCount(d))
		for i := range portCount(d) {
			out = append(out, prefix+spec.String(d, portPath(i, "id")))
		}
		return out
	}
}

// at reads a port by its row index as a value of the cell's type; a row the
// state lost between the listing and the read is the zero port.
func at[T any](d spec.Component, prefix string, get func(port) T) func(index string) any {
	return func(index string) any {
		i, ok := portIndexes(d)[strings.TrimPrefix(index, prefix)]
		if !ok {
			var zero T
			return zero
		}
		return get(portOf(d, i))
	}
}

// portTable is the port table (#2892), one row a port indexed by its number:
// ifTable's and ifXTable's columns and the Gantry arc's.
func portTable(d spec.Component) surface.Subtree {
	field := func(name string) func(port) string {
		return func(p port) string { return spec.String(d, portPath(p.index, name)) }
	}
	status := func(up bool) int {
		if up {
			return 1
		}
		return 2
	}
	col := func(oid string, kind surface.Kind, get func(index string) any) snmp.Column {
		return snmp.Column{OID: oid, Kind: kind, Get: get}
	}
	return snmp.Table{
		Path: pathPorts,
		Rows: rowsOf(d, ""),
		Columns: []snmp.Column{
			// ifIndex, the port's number: what LLDP and the forwarding table
			// name it by.
			col(ifColumn(1), surface.KindInteger, at(d, "", func(p port) int { return int(spec.Int64(d, portPath(p.index, "id"))) })),
			col(ifColumn(2), surface.KindOctetString, at(d, "", field("descr"))),
			col(ifColumn(5), surface.KindGauge32, at(d, "", func(p port) uint { return uint(p.speedMbps()) * 1000000 })),
			col(ifColumn(7), surface.KindInteger, at(d, "", func(p port) int { return status(p.admin == "up") })),
			col(ifColumn(8), surface.KindInteger, at(d, "", func(p port) int { return status(p.up()) })),
			col(ifColumn(14), surface.KindCounter32, at(d, "", func(p port) uint { return uint(p.inErrors) })),
			col(ifColumn(20), surface.KindCounter32, at(d, "", func(p port) uint { return uint(p.outErrs) })),
			col(ifXColumn(1), surface.KindOctetString, at(d, "", field("name"))),
			col(ifXColumn(15), surface.KindGauge32, at(d, "", func(p port) uint { return uint(p.speedMbps()) })),
			col(arcColumn(1), surface.KindInteger, at(d, "", func(p port) int { return p.powerMW() })),
			col(arcColumn(2), surface.KindCounter32, at(d, "", func(p port) uint { return uint(p.inErrors + p.outErrs) })),
			// The port's PoE setting, 1 while it is set to give power and 2
			// while it is not (#4168), whether or not anything is plugged in.
			col(arcColumn(3), surface.KindInteger, at(d, "", func(p port) int { return status(spec.String(d, portPath(p.index, "poe")) == "on") })),
		},
	}.Subtree()
}

// pethPortTable is RFC 3621's pethPsePortDetectionStatus, indexed by the PSE
// group (1) and the port: 3 delivering power, 2 searching.
func pethPortTable(d spec.Component) surface.Subtree {
	return snmp.Table{
		Path: pathPorts,
		Rows: rowsOf(d, "1."),
		Columns: []snmp.Column{{OID: "1.3.6.1.2.1.105.1.1.1.6", Kind: surface.KindInteger, Get: at(d, "1.", func(p port) int {
			if p.powerMW() > 0 {
				return 3
			}
			return 2
		})}},
	}.Subtree()
}

// neighborOIDs are the rows of the LLDP neighbor table and the forwarding table, for
// each port whose peer resolved when the surface was built.
func neighborOIDs(d spec.Component) []surface.OID {
	var out []surface.OID
	for i := range portCount(d) {
		n := int(spec.Int64(d, portPath(i, "id")))
		host, mac := spec.String(d, portPath(i, "neighbor_host")), spec.String(d, portPath(i, "neighbor_mac"))
		if !resolved(host) {
			continue
		}
		hostPath, macPath := portPath(i, "neighbor_host"), portPath(i, "neighbor_mac")
		out = append(out,
			surface.Integer(lldp(4, n), func() int { return 4 }).At(macPath), // chassis id is a MAC address
			surface.Text(lldp(5, n), func() string { return spec.String(d, macPath) }).At(macPath),
			surface.Integer(lldp(6, n), func() int { return 5 }).At(hostPath), // port id is an interface name
			surface.Text(lldp(7, n), func() string { return "eth0" }).At(hostPath),
			surface.Text(lldp(9, n), func() string { return spec.String(d, hostPath) }).At(hostPath),
		)
		if hw, err := net.ParseMAC(mac); err == nil && len(hw) == 6 {
			octets := make([]string, len(hw))
			for k, b := range hw {
				octets[k] = strconv.Itoa(int(b))
			}
			idx := strings.Join(octets, ".")
			out = append(out,
				surface.Integer(fdb(2, idx), func() int { return n }).At(macPath),
				surface.Integer(fdb(3, idx), func() int { return 3 }).At(macPath), // learned
			)
		}
	}
	return out
}

// document is the JSON a switch publishes: an agent block and each port with
// whether its PoE is on. The keys are pinned by their tags.
type document struct {
	Agent struct {
		Model        string `json:"Model"`
		SerialNumber string `json:"SerialNumber"`
		Version      string `json:"Version"`
		Uptime       int64  `json:"Uptime"`
	} `json:"Agent"`
	Ports []documentPort `json:"Ports"`
}

type documentPort struct {
	Name string `json:"Name"`
	PoE  int    `json:"PoE"`
}

// statusRoute is the document the control face reads: the switch's identity
// and each port by its name with whether its power is on (1) or off (0).
func statusRoute(d spec.Component, _ spec.HTTPRequest) spec.HTTPResponse {
	var doc document
	doc.Agent.Model, doc.Agent.SerialNumber, doc.Agent.Version = spec.String(d, pathModel), spec.String(d, pathSerial), spec.String(d, pathFirmware)
	doc.Agent.Uptime = spec.Int64(d, pathUptime)
	doc.Ports = make([]documentPort, portCount(d))
	for i := range doc.Ports {
		on := 0
		if spec.String(d, portPath(i, "poe")) == "on" {
			on = 1
		}
		doc.Ports[i] = documentPort{Name: spec.String(d, portPath(i, "name")), PoE: on}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	_ = enc.Encode(doc)
	return spec.HTTPResponse{ContentType: "application/json", Body: buf.Bytes()}
}

// ack is the answer to a switch: the port and the state as the request
// named them.
type ack struct {
	OK    bool   `json:"ok"`
	Port  any    `json:"port"`
	State string `json:"state"`
}

// cycleWord is the state that cuts a port and brings it back by itself.
const cycleWord = "cycle"

// states are what a request may ask a port's PoE for.
var states = []string{"on", "off", cycleWord}

// switchRoute turns a port's PoE on or off, or cycles it, by the port's name. A
// name the switch does not have names no port and the write is refused, as is a
// state outside the list. A refused request changes nothing, and a body that is
// not a JSON object is refused as one. A cycle cuts the port now and marks when
// it comes back (the poe_cycle tick); an on or off ends any cycle under way.
func switchRoute(d spec.Component, r spec.HTTPRequest) spec.HTTPResponse {
	if r.Body == nil && len(bytes.TrimSpace(r.Raw)) > 0 {
		return httpapi.Unreadable()
	}
	index := ""
	if want, named := r.Body["port"]; named {
		for i := range portCount(d) {
			if spec.String(d, portPath(i, "name")) == fmt.Sprint(want) {
				index = strconv.Itoa(i)
				break
			}
		}
	}
	path := fmt.Sprintf("%s.%s.poe", pathPorts, index)
	state := httpapi.FieldText(r.Body["state"])
	if !slices.Contains(states, state) {
		return httpapi.Reject(httpapi.Invalid{Path: path, Value: state, Enum: states})
	}
	if index == "" {
		return httpapi.MutationFailed(httpapi.FailedMutation{Path: path, Error: fmt.Sprintf("setting %q: segment 2 (\"\"): \"\" is not an integer index", path)})
	}
	next, until := bind.CycleNext(state, cycleWord, d.Now(), time.Duration(spec.Int64(d, pathCycleDelay))*time.Second)
	field := func(f string) string { return fmt.Sprintf("%s.%s.%s", pathPorts, index, f) }
	if err := d.WriteMany(surface.Change{Path: path, Value: next}, surface.Change{Path: field("poe_back_at"), Value: until}); err != nil {
		return spec.Failure(500, err.Error())
	}
	return spec.HTTPResponse{ContentType: "application/json", Body: httpapi.Spaced(ack{true, r.Body["port"], state})}
}
