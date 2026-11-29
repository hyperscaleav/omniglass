// Package gantrypoe is the Gantry PoE 8, a Go component family of one: a managed
// eight-port Power over Ethernet switch, the box an AV rack's networked components (the
// bar, the camera, the touch panels) are plugged into. An operator watches it for
// its own health and for each port: whether it has a link, at what speed, what it
// powers and how many frames came in bad.
//
// Its face is SNMP, and it answers what a managed switch does:
//
//   - the MIB-II system group and IF-MIB's ifTable (ifDescr, ifSpeed, ifAdminStatus,
//     ifOperStatus, ifInErrors, ifOutErrors) and ifHighSpeed, one row a port;
//   - RFC 3621's POWER-ETHERNET-MIB: each port's detection status and the main
//     supply's nominal and consumed watts;
//   - the Gantry enterprise arc (1.3.6.1.4.1.55570): the chassis at .1 (cpu in
//     percent, temperature, fan, PoE milliwatts delivered, the budget used in
//     thousandths), a port table at .2.1.<column>.<port> (column 1 the PoE draw in
//     milliwatts, 2 the frames in error, received and sent together) and identity at .5;
//   - what the switch knows of its neighbors: LLDP-MIB's lldpRemTable (the peer's
//     chassis MAC, port and system name per port) and Q-BRIDGE-MIB's dot1qTpFdbTable
//     (each learned MAC and the port it was seen on).
//
// The ports are wired by a fixed rule, so a room's rack is the same every time: the
// peer a port names is a room peer, the component of that product in the switch's own
// room (an identity token in the port's defaults, {room-component:<product>} for its
// hostname and {room-component:mac:<product>} for the address it reports of itself).
// A room without that product leaves the port empty, and an empty port is down. Port 8
// is the uplink and has no peer in the room.
//
// The table is built from the state the component starts with, so an LLDP or
// forwarding row exists only for a port whose peer resolved.
package gantrypoe

import (
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/hyperscaleav/omniglass/sim/behave"
	"github.com/hyperscaleav/omniglass/sim/component/internal/bind"
	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/surface"
	"github.com/hyperscaleav/omniglass/sim/surface/snmp"
	"github.com/hyperscaleav/omniglass/sim/wire"
)

// Name is the family's id, the profile name its components carry: the product it is
// a family of one for.
const Name = "gantry-poe-8"

// Row is one model of the line.
type Row struct {
	// Product is the catalog product the row simulates, Model how it names itself.
	Product, Model string
	Firmware       string
	// BudgetMW is the PoE budget the supply can deliver, in milliwatts.
	BudgetMW int
}

// Rows is the model table: the PoE 8, one model.
var Rows = []Row{{Product: Name, Model: "PoE 8", Firmware: "2.4.1", BudgetMW: 125000}}

// The enterprise number of Gantry's (fictional) arc.
const enterprise = 55570

// Port is one port as the rack wires it.
type Port struct {
	// Peer is the product plugged into it in the room, empty for the uplink.
	Peer string
	// SpeedMbps is the rate it negotiates with a link, DrawMW what its peer
	// draws in milliwatts (zero for a peer that powers itself).
	SpeedMbps, DrawMW int
	// Uplink is a port that has a link whatever the room holds.
	Uplink bool
}

// Ports are the eight of the switch, in port order: the rule that decides who is
// plugged in where.
var Ports = []Port{
	{Peer: "kestrel-vroom", SpeedMbps: 1000, DrawMW: 25500},
	{Peer: "kestrel-gaze-p2", SpeedMbps: 1000, DrawMW: 12000},
	{Peer: "kestrel-relay-c1", SpeedMbps: 1000},
	{Peer: "newtron-panel-7", SpeedMbps: 1000, DrawMW: 13000},
	{Peer: "newtron-slate-5", SpeedMbps: 100, DrawMW: 8000},
	{Peer: "tessellate-census-c1", SpeedMbps: 100, DrawMW: 4000},
	{Peer: "newtron-core-3", SpeedMbps: 1000},
	{Uplink: true, SpeedMbps: 1000},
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
	pathHostname  = "configuration.network.hostname"
)

// portPath is a field of the port at index i (port i+1).
func portPath(i int, field string) string { return fmt.Sprintf("%s.%d.%s", pathPorts, i, field) }

// arc is an OID under the Gantry enterprise arc.
func arc(suffix string) string { return fmt.Sprintf("1.3.6.1.4.1.%d.%s", enterprise, suffix) }

// ifOID is a column of IF-MIB's ifTable at a port.
func ifOID(column, port int) string { return fmt.Sprintf("1.3.6.1.2.1.2.2.1.%d.%d", column, port) }

// lldp is a column of LLDP-MIB's lldpRemTable at a port: time mark 0, remote index 1.
func lldp(column, port int) string {
	return fmt.Sprintf("1.0.8802.1.1.2.1.4.1.1.%d.0.%d.1", column, port)
}

// fdb is a column of Q-BRIDGE-MIB's dot1qTpFdbTable in FDB 1, at a MAC written as
// the six decimal octets that index it.
func fdb(column int, octets string) string {
	return fmt.Sprintf("1.3.6.1.2.1.17.7.1.2.2.1.%d.1.%s", column, octets)
}

func stateFor(r Row) map[string]any {
	ports := make([]any, len(Ports))
	for i, p := range Ports {
		host, mac := "", ""
		if p.Peer != "" {
			host, mac = "{room-component:"+p.Peer+"}", "{room-component:mac:"+p.Peer+"}"
		}
		ports[i] = map[string]any{
			"id": i + 1, "name": fmt.Sprintf("Port %d", i+1), "admin": "up",
			"poe_mw": p.DrawMW, "in_errors": 0, "out_errors": 0,
			"neighbor_host": host, "neighbor_mac": mac,
		}
	}
	return map[string]any{
		"status": map[string]any{
			"device":  map[string]any{"boot_epoch": 0},
			"chassis": map[string]any{"cpu_percent": 9, "temperature_c": 41, "fan_rpm": 2800},
			"ports":   ports,
			"network": map[string]any{"ipv4": map[string]any{"address": "", "mac": ""}},
		},
		"configuration": map[string]any{
			"device":   map[string]any{"serial": "", "model": r.Model, "manufacturer": "Gantry"},
			"firmware": map[string]any{"version": r.Firmware},
			"poe":      map[string]any{"budget_mw": r.BudgetMW},
			"network":  map[string]any{"hostname": ""},
		},
	}
}

// Spec is the family.
func Spec() spec.Spec {
	return spec.Spec{
		Name: Name,
		Identity: spec.Identity{
			Manufacturer: "Gantry", Model: "PoE 8", ComponentType: "network-device",
			Summary: "Gantry PoE 8, managed eight-port PoE switch",
		},
		Models: spec.Table(Rows, func(r Row) spec.Model {
			return spec.Model{Product: r.Product, Model: r.Model}
		}),
		Interfaces: []wire.Interface{
			{
				Name: "snmp", Protocol: "snmp", Port: 161, APISurface: "gantry-poe",
				Doc:  wire.Doc{Summary: "SNMP monitoring: ports, PoE, LLDP neighbors and the forwarding table", Tags: []string{"monitoring"}},
				Auth: wire.Auth{Community: "public", RefusedCommunity: "revoked"},
			},
			{Name: "icmp", Protocol: "icmp", Doc: wire.Doc{Summary: "ICMP ping reachability", Tags: []string{"monitoring"}}},
		},
		State: stateFor(Rows[0]),
		// Uptime is read-derived: now minus the boot anchor, never a timer.
		Elapsed: []spec.Elapsed{{Path: pathUptime, Since: pathBootEpoch}},
		Ticks:   ticks(),
		Surface: surfaceOf,
	}
}

// port is one port as the component reads it now.
type port struct {
	index             int
	plan              Port
	admin             string
	neighbor, mac     string
	drawMW            int
	inErrors, outErrs int64
}

func portOf(d spec.Component, i int) port {
	return port{
		index: i, plan: Ports[i], admin: spec.String(d, portPath(i, "admin")),
		neighbor: spec.String(d, portPath(i, "neighbor_host")), mac: spec.String(d, portPath(i, "neighbor_mac")),
		drawMW:   int(spec.Int64(d, portPath(i, "poe_mw"))),
		inErrors: spec.Int64(d, portPath(i, "in_errors")), outErrs: spec.Int64(d, portPath(i, "out_errors")),
	}
}

// resolved is a peer value that names someone: an identity token the room never
// filled in is left as the token's text or empty, and names no one.
func resolved(s string) bool { return s != "" && !strings.Contains(s, "{") }

// plugged is whether a peer is on the port: the uplink always, else a room peer.
func (p port) plugged() bool { return p.plan.Uplink || resolved(p.neighbor) }

// up is whether the port has a link: something plugged in and the port not taken down.
func (p port) up() bool { return p.plugged() && p.admin == "up" }

// speedMbps is the negotiated rate, none without a link.
func (p port) speedMbps() int {
	if !p.up() {
		return 0
	}
	return p.plan.SpeedMbps
}

// powerMW is what the port delivers: what its peer draws, with a link.
func (p port) powerMW() int {
	if !p.up() || p.plan.DrawMW == 0 {
		return 0
	}
	return p.drawMW
}

// totalMW is what the switch delivers over all its ports.
func totalMW(d spec.Component) int {
	var sum int
	for i := range Ports {
		sum += portOf(d, i).powerMW()
	}
	return sum
}

// ticks are the switch's own behavior: the chassis wobbles in its bands, a port's PoE
// draw wanders around what its peer takes, and a port with a link now and then
// counts a frame in error.
func ticks() []spec.Tick {
	out := []spec.Tick{
		bind.DriftWhole("cpu_drift", bind.Seconds(30), pathCPU, behave.Band{Lo: 4, Hi: 28, Step: 3}),
		bind.DriftWhole("temperature_drift", bind.Seconds(60), pathTemp, behave.Band{Lo: 38, Hi: 52, Step: 1}),
		bind.DriftWhole("fan_drift", bind.Seconds(60), pathFan, behave.Band{Lo: 2400, Hi: 3600, Step: 120}),
	}
	for i, p := range Ports {
		if p.DrawMW > 0 {
			out = append(out, bind.DriftWhole(fmt.Sprintf("poe_drift_%d", i+1), bind.Seconds(30), portPath(i, "poe_mw"),
				behave.Band{Lo: float64(p.DrawMW) * 0.8, Hi: float64(p.DrawMW) * 1.1, Step: float64(p.DrawMW) * 0.04}))
		}
	}
	var writes []string
	for i := range Ports {
		writes = append(writes, portPath(i, "in_errors"), portPath(i, "out_errors"))
	}
	return append(out, spec.Tick{
		Name: "port_errors", Interval: bind.Seconds(30), Writes: writes,
		Run: func(d spec.Component, c spec.TickContext) []surface.Change {
			var changes []surface.Change
			for i := range Ports {
				p := portOf(d, i)
				changes = append(changes,
					surface.Change{Path: portPath(i, "in_errors"), Value: behave.PortErrors(p.inErrors, p.up(), behave.DefaultPortErrors, c.Rand)},
					surface.Change{Path: portPath(i, "out_errors"), Value: behave.PortErrors(p.outErrs, p.up(), behave.DefaultPortErrors, c.Rand)})
			}
			return changes
		},
	})
}

// surfaceOf is the SNMP agent. The scalars and the port rows are the same whatever
// the room holds; the LLDP and forwarding rows are the ones the component's peers
// resolved to when it started.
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
	for i := range Ports {
		oids = append(oids, portOIDs(d, i)...)
	}
	return spec.Surface{OIDs: append(oids, neighborOIDs(d)...)}
}

func chassisOIDs(d spec.Component) []surface.OID {
	budget := func() int { return int(spec.Int64(d, pathBudget)) }
	return []surface.OID{
		surface.Integer(arc("1.1.0"), func() int { return int(spec.Int64(d, pathCPU)) }).At(pathCPU),
		surface.Integer(arc("1.2.0"), func() int { return int(spec.Int64(d, pathTemp)) }).At(pathTemp),
		surface.Integer(arc("1.3.0"), func() int { return int(spec.Int64(d, pathFan)) }).At(pathFan),
		surface.Integer(arc("1.4.0"), func() int { return totalMW(d) }).At(portPath(0, "poe_mw")),
		// The share of the budget in thousandths, the way an agent reports a ratio.
		surface.Integer(arc("1.5.0"), func() int { return totalMW(d) * 1000 / max(budget(), 1) }).At(pathBudget),
		// RFC 3621 pethMainPseNominalPower and pethMainPseConsumptionPower, in watts.
		surface.Gauge("1.3.6.1.2.1.105.1.3.1.1.2.1", func() uint { return uint(budget() / 1000) }).At(pathBudget),
		surface.Gauge("1.3.6.1.2.1.105.1.3.1.1.4.1", func() uint { return uint(totalMW(d) / 1000) }).At(portPath(0, "poe_mw")),
	}
}

// portOIDs are a port's rows in ifTable, RFC 3621's port table and the Gantry arc.
func portOIDs(d spec.Component, i int) []surface.OID {
	n := i + 1
	p := func() port { return portOf(d, i) }
	status := func() int {
		if p().up() {
			return 1
		}
		return 2
	}
	return []surface.OID{
		surface.Text(ifOID(2, n), func() string { return spec.String(d, portPath(i, "name")) }).At(portPath(i, "name")),
		surface.Gauge(ifOID(5, n), func() uint { return uint(p().speedMbps()) * 1000000 }).At(portPath(i, "admin")),
		surface.Integer(ifOID(7, n), func() int {
			if p().admin == "up" {
				return 1
			}
			return 2
		}).At(portPath(i, "admin")),
		surface.Integer(ifOID(8, n), status).At(portPath(i, "neighbor_host")),
		surface.Counter(ifOID(14, n), func() uint { return uint(p().inErrors) }).At(portPath(i, "in_errors")),
		surface.Counter(ifOID(20, n), func() uint { return uint(p().outErrs) }).At(portPath(i, "out_errors")),
		surface.Gauge(fmt.Sprintf("1.3.6.1.2.1.31.1.1.1.15.%d", n), func() uint { return uint(p().speedMbps()) }).At(portPath(i, "admin")),
		// pethPsePortDetectionStatus: 3 delivering power, 2 searching.
		surface.Integer(fmt.Sprintf("1.3.6.1.2.1.105.1.1.1.6.1.%d", n), func() int {
			if p().powerMW() > 0 {
				return 3
			}
			return 2
		}).At(portPath(i, "poe_mw")),
		surface.Integer(arc(fmt.Sprintf("2.1.1.%d", n)), func() int { return p().powerMW() }).At(portPath(i, "poe_mw")),
		surface.Counter(arc(fmt.Sprintf("2.1.2.%d", n)), func() uint { return uint(p().inErrors + p().outErrs) }).At(portPath(i, "in_errors")),
	}
}

// neighborOIDs are the rows of the LLDP neighbor table and the forwarding table, for
// each port whose peer resolved when the surface was built.
func neighborOIDs(d spec.Component) []surface.OID {
	var out []surface.OID
	for i := range Ports {
		n := i + 1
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
