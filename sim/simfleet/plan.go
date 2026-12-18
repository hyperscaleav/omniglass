// Package simfleet decides where a simulated component lives and how the
// collector reaches it: a loopback address from the simulated block, and an
// endpoint (a driver attach where the seed knows the driver's inputs, else a
// reachability probe on a port the component serves). The dev seed plans the
// seeded fleet with it, and the console's add-a-component route plans one more.
// Pure: the catalog and the addresses in use come in, the plan goes out.
package simfleet

import (
	"fmt"
	"sort"
	"strconv"

	"github.com/hyperscaleav/omniglass/sim"
	"github.com/hyperscaleav/omniglass/sim/spec"
)

// CommunitySecret is the platform secret an SNMP attach references for its
// community string.
const CommunitySecret = "sim-community"

// The platform secrets the http attaches reference (#902): the simulated
// Kestrel bar's basic-auth login (admin / kestrel) and the simulated
// Tessellate sensor's api key, each what the simulator's face demands.
const (
	KestrelLoginSecret = "sim-kestrel-login"
	CensusKeySecret    = "sim-census-key"
	// UCCTokenSecret is the simulated UCC platform's api token (#1282), the
	// one its http api's X-UCC-Token header demands.
	UCCTokenSecret = "sim-ucc-token"
	// SchedTokenSecret is the simulated scheduling service's api token
	// (#2765), the one its http api's X-Sched-Token header demands.
	SchedTokenSecret = "sim-sched-token"
	// CastKeySecret is the simulated Boreal Cast media player's api key
	// (#893), sent in the header its API demands.
	CastKeySecret = "sim-cast-key"
	// RecordingKeySecret is the simulated recording service's api key
	// (#1363), sent in the header its API demands.
	RecordingKeySecret = "sim-recording-key"
	// SupportKeySecret is the simulated support desk's api key (#3633), sent
	// in the header its API demands.
	SupportKeySecret = "sim-support-key"
	// BorealLoginSecret is the simulated Boreal display's web admin login
	// (admin / boreal), the digest its control face demands (#2649).
	BorealLoginSecret = "sim-boreal-login"
	// FerriteLoginSecret is the simulated Ferrite PDU's control login
	// (ferrite / ferrite), the basic auth its switching face demands (#2915).
	FerriteLoginSecret = "sim-ferrite-login"
	// GantryLoginSecret is the simulated Gantry PoE switch's control login
	// (gantry / gantry), the basic auth its PoE face demands (#3634).
	GantryLoginSecret = "sim-gantry-login"
	// CaptureKeySecret is the simulated Shinra Capture appliance's key
	// (#3176), sent in the header its API demands.
	CaptureKeySecret = "sim-capture-key"
	// BasaltAgentKeySecret is the simulated Basalt lectern computer's agent
	// key (#3176), sent in the header its agent's API demands.
	BasaltAgentKeySecret = "sim-basalt-agent-key"
	// LyraLoginSecret is the simulated Lyra Assist transmitter's control
	// login (lyra / lyra), the basic auth its API demands (#3176).
	LyraLoginSecret = "sim-lyra-login"
)

// AttachSecret is the platform secret each driver's simulated attach
// references, keyed by driver: an attach is offered only to a caller who can
// read it.
var AttachSecret = map[string]string{
	"snmp-generic":     CommunitySecret,
	"boreal-beam-snmp": CommunitySecret,
	"boreal-edge-snmp": CommunitySecret,
	"polaris-amp-snmp": CommunitySecret,
	"polaris-dsp-snmp": CommunitySecret,
	"kestrel-api":      KestrelLoginSecret,
	// The Relay codec and the Gaze camera answer behind the same login the
	// VRoom does (#897).
	"kestrel-relay-api":      KestrelLoginSecret,
	"kestrel-gaze-api":       KestrelLoginSecret,
	"tessellate-census-http": CensusKeySecret,
	// Its raw-TCP band is the same sensor, offered to whoever may read the
	// sensor's key (#2757).
	"tessellate-census-feed": CensusKeySecret,
	"ucc-rooms":              UCCTokenSecret,
	"scheduling-service-api": SchedTokenSecret,
	"boreal-cast-api":        CastKeySecret,
	"recording-service-api":  RecordingKeySecret,
	"support-desk-api":       SupportKeySecret,
	"lyra-arc-snmp":          CommunitySecret,
	"lyra-hx-snmp":           CommunitySecret,
	"ferrite-pdu-snmp":       CommunitySecret,
	"gantry-poe-snmp":        CommunitySecret,
	"meridian-mx-snmp":       CommunitySecret,
	"meridian-xl-snmp":       CommunitySecret,
	"boreal-edge-web":        BorealLoginSecret,
	"ferrite-pdu-api":        FerriteLoginSecret,
	"gantry-poe-api":         GantryLoginSecret,
	// The teaching-space products (#3176): the document camera answers
	// behind the login Kestrel's cameras share.
	"kestrel-folio-api":  KestrelLoginSecret,
	"shinra-capture-api": CaptureKeySecret,
	"basalt-agent-api":   BasaltAgentKeySecret,
	"lyra-assist-api":    LyraLoginSecret,
	// The bar's control socket answers behind the login its https API does
	// (#2754).
	"kestrel-ws": KestrelLoginSecret,
}

// Control is the driver of a component's second face, keyed by the driver its
// product names, for a component a standard asks it of (Component.Control):
// the face that answers on another port of the same component, another
// protocol beside the one its product's driver speaks. The Boreal display's
// SNMP agent only reads it, and its web admin switches it (#2649); the
// Kestrel bar's https API is joined by the control socket its touch panel
// drives, a held websocket (#2754). Planned only where it is asked for, never
// fleet wide.
var Control = map[string]string{
	"boreal-edge-snmp": "boreal-edge-web",
	"kestrel-api":      "kestrel-ws",
	// The Tessellate sensor's http API reads whether the room is vacant; its
	// raw-TCP control band is the one that answers the head-count (#2757).
	"tessellate-census-http": "tessellate-census-feed",
	// The Ferrite PDU's SNMP agent reads its outlets; its http API switches
	// them (#2915), so a console can reboot what an outlet feeds.
	"ferrite-pdu-snmp": "ferrite-pdu-api",
	// The Gantry switch's SNMP agent reads its ports; its http API cycles
	// their PoE power (#3634), so a console can power cycle what a port feeds.
	"gantry-poe-snmp": "gantry-poe-api",
}

// AddressCap is how many addresses the simulated block holds: 256 third
// octets of 250 hosts each.
const AddressCap = 256 * 250

// Address is the i-th address of the simulated block, 127.60.0.1 onward.
func Address(i int) string {
	return fmt.Sprintf("127.60.%d.%d", i/250, i%250+1)
}

// FreeAddress is the lowest address of the block not in used.
func FreeAddress(used map[string]bool) (string, bool) {
	for i := 0; i < AddressCap; i++ {
		if a := Address(i); !used[a] {
			return a, true
		}
	}
	return "", false
}

// Component is a component that may become a simulated component.
type Component struct {
	ID      string
	Product string
	// Control asks for the component's control face as well, where its driver
	// has one (Control).
	Control bool
}

// Endpoint is one endpoint to create: a driver attach (Driver and Inputs) or
// a bare reachability probe (Transport and Target).
type Endpoint struct {
	Driver    string
	Inputs    map[string]string
	Transport string
	Target    string
}

// PlannedComponent is a planned simulated component.
type PlannedComponent struct {
	ComponentID string
	Address     string
	Endpoints   []Endpoint
}

// Catalog is what the plan consults: the profile that simulates a product,
// the driver a product is on, which drivers may be attached here (an SNMP
// attach needs its community secret to exist), and the lift the simulator
// applies to ports below 1024.
type Catalog struct {
	ProfileFor func(product string) (spec.Definition, bool)
	DriverOf   func(product string) string
	Attachable func(driver string) bool
	PortOffset int
}

// Plan decides the address and endpoints of each component, taken in id
// order; a component whose product no profile simulates, or whose profile
// answers on nothing (it only pushes), is skipped. An
// address in used (one an existing endpoint already targets) is never handed
// out: each component takes the lowest free one, so a deletion or a
// component gaining a product later cannot put two components on one address.
func Plan(comps []Component, used map[string]bool, cat Catalog) ([]PlannedComponent, error) {
	sorted := append([]Component(nil), comps...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })
	shift := sim.PrivilegedPortShift(cat.PortOffset)
	if shift == nil {
		shift = func(p int) int { return p } // the simulator binds the profiles' own ports
	}
	taken := make(map[string]bool, len(used))
	for a := range used {
		taken[a] = true
	}
	next := 0
	var out []PlannedComponent
	for _, c := range sorted {
		prof, ok := cat.ProfileFor(c.Product)
		if !ok || len(prof.Surfaces()) == 0 {
			continue // a service that only pushes answers on no address
		}
		for next < AddressCap && taken[Address(next)] {
			next++
		}
		if next == AddressCap {
			return nil, fmt.Errorf("simfleet: the simulated block 127.60.0.0/16 is full (%d addresses)", AddressCap)
		}
		addr := Address(next)
		taken[addr] = true
		dev := PlannedComponent{ComponentID: c.ID, Address: addr}
		driver := cat.DriverOf(c.Product)
		inputs, known := Attach[driver]
		if known && (cat.Attachable == nil || cat.Attachable(driver)) {
			dev.Endpoints = append(dev.Endpoints, Endpoint{Driver: driver, Inputs: inputs(addr, shift)})
		} else if e, ok := probeFor(prof, addr, shift); ok {
			dev.Endpoints = append(dev.Endpoints, e)
		}
		if ctl, ok := Control[driver]; ok && c.Control && (cat.Attachable == nil || cat.Attachable(ctl)) {
			dev.Endpoints = append(dev.Endpoints, Endpoint{Driver: ctl, Inputs: Attach[ctl](addr, shift)})
		}
		out = append(out, dev)
	}
	return out, nil
}

// Attach is the inputs supplied for each driver attached to a simulated
// component, keyed by driver name. A driver that gains a spec joins here; until
// then its products get a probe (the dev seed's test fails for a spec'd
// driver with simulated products that is missing).
var Attach = map[string]func(addr string, shift func(int) int) map[string]string{
	"snmp-generic":      snmpAttach,
	"boreal-beam-snmp":  snmpAttach,
	"boreal-edge-snmp":  snmpAttach,
	"polaris-amp-snmp":  snmpAttach,
	"polaris-dsp-snmp":  snmpAttach,
	"lyra-arc-snmp":     snmpAttach,
	"lyra-hx-snmp":      snmpAttach,
	"ferrite-pdu-snmp":  snmpAttach,
	"gantry-poe-snmp":   snmpAttach,
	"meridian-mx-snmp":  snmpAttach,
	"meridian-xl-snmp":  snmpAttach,
	"newtron-panel-nvp": nvpAttach,
	"newtron-core-nvp":  nvpAttach,
	"newtron-slate-nvp": nvpAttach,
	// The Kestrel bar's https API on 443, its key pinned on first use (the
	// spec's default mode), and the Tessellate sensor's http API on 80.
	"kestrel-api": kestrelAttach,
	// The Relay C1 codec and the Gaze P2 camera speak the same https API
	// on 443 behind the same login (#897).
	"kestrel-relay-api": kestrelAttach,
	"kestrel-gaze-api":  kestrelAttach,
	"tessellate-census-http": func(addr string, shift func(int) int) map[string]string {
		return map[string]string{"host": addr, "port": strconv.Itoa(shift(80)), "key": CensusKeySecret}
	},
	// The Boreal Cast media player's http API on 80, its key in a header.
	"boreal-cast-api": func(addr string, shift func(int) int) map[string]string {
		return map[string]string{"host": addr, "port": strconv.Itoa(shift(80)), "key": CastKeySecret}
	},
	// The recording service's https API on 443 (#1363), its key pinned on
	// first use, its key in the header the service demands.
	"recording-service-api": func(addr string, shift func(int) int) map[string]string {
		return map[string]string{"host": addr, "port": strconv.Itoa(shift(443)), "key": RecordingKeySecret}
	},
	// The support desk's https API on 443 (#3633), its key pinned on first
	// use: the health check that shows a quiet desk is still up.
	"support-desk-api": func(addr string, shift func(int) int) map[string]string {
		return map[string]string{"host": addr, "port": strconv.Itoa(shift(443)), "key": SupportKeySecret}
	},
	// The scheduling service's https API on 443 (#2765), its key pinned on
	// first use, its token in the header the service demands.
	"scheduling-service-api": func(addr string, shift func(int) int) map[string]string {
		return map[string]string{"host": addr, "port": strconv.Itoa(shift(443)), "token": SchedTokenSecret}
	},
	// The UCC platform's https API on 443 (#1282), its key pinned on first
	// use, its token in the header the platform demands.
	"ucc-rooms": func(addr string, shift func(int) int) map[string]string {
		return map[string]string{"host": addr, "port": strconv.Itoa(shift(443)), "token": UCCTokenSecret}
	},
	// The Kestrel bar's control socket on 9443 (#2754), wss with its key
	// pinned on first use, the upgrade behind the bar's login: its second
	// face (Control), never a product's own driver. 9443 needs no lift.
	"kestrel-ws": func(addr string, shift func(int) int) map[string]string {
		return map[string]string{"host": addr, "port": strconv.Itoa(shift(9443)), "login": KestrelLoginSecret}
	},
	// The Tessellate sensor's raw-TCP control band on 5000 (#2757), its
	// second face (Control): the band that answers COUNT?. 5000 needs no lift.
	"tessellate-census-feed": func(addr string, shift func(int) int) map[string]string {
		return map[string]string{"host": addr, "port": strconv.Itoa(shift(5000))}
	},
	// The Kestrel Folio document camera's http API on 80, behind the Kestrel
	// login (#3176).
	"kestrel-folio-api": func(addr string, shift func(int) int) map[string]string {
		return map[string]string{"host": addr, "port": strconv.Itoa(shift(80)), "login": KestrelLoginSecret}
	},
	// The Shinra Capture appliance's https API on 443, its key pinned on
	// first use, its key in the header it demands (#3176).
	"shinra-capture-api": func(addr string, shift func(int) int) map[string]string {
		return map[string]string{"host": addr, "port": strconv.Itoa(shift(443)), "key": CaptureKeySecret}
	},
	// The Basalt lectern computer's agent API on 8085, its key in a header
	// (#3176).
	"basalt-agent-api": func(addr string, shift func(int) int) map[string]string {
		return map[string]string{"host": addr, "port": strconv.Itoa(shift(8085)), "key": BasaltAgentKeySecret}
	},
	// The Lyra Assist transmitter's control API on 80, behind its basic
	// login (#3176).
	"lyra-assist-api": func(addr string, shift func(int) int) map[string]string {
		return map[string]string{"host": addr, "port": strconv.Itoa(shift(80)), "login": LyraLoginSecret}
	},
	// The Ferrite PDU's switching API on 80, behind its basic login: its
	// control face (Control, #2915), never a product's own driver.
	"ferrite-pdu-api": func(addr string, shift func(int) int) map[string]string {
		return map[string]string{"host": addr, "port": strconv.Itoa(shift(80)), "login": FerriteLoginSecret}
	},
	// The Gantry switch's PoE API on 80, behind its basic login: its control
	// face (Control, #3634), never a product's own driver.
	"gantry-poe-api": func(addr string, shift func(int) int) map[string]string {
		return map[string]string{"host": addr, "port": strconv.Itoa(shift(80)), "login": GantryLoginSecret}
	},
	// The Boreal display's web admin on 80, behind its digest login: its
	// control face (Control), never a product's own driver.
	"boreal-edge-web": func(addr string, shift func(int) int) map[string]string {
		return map[string]string{"host": addr, "port": strconv.Itoa(shift(80)), "login": BorealLoginSecret}
	},
}

// kestrelAttach is a Kestrel https driver's inputs: the component's API on 443
// (shifted where the simulator lifts it), its key pinned on first use, and
// the simulated login.
func kestrelAttach(addr string, shift func(int) int) map[string]string {
	return map[string]string{"host": addr, "port": strconv.Itoa(shift(443)), "login": KestrelLoginSecret}
}

// nvpAttach is a Newtron NVP driver's inputs: the component's line protocol on
// 51325, the spec's default, which needs no privilege and no secret.
func nvpAttach(addr string, _ func(int) int) map[string]string {
	return map[string]string{"host": addr}
}

// snmpAttach is an snmp driver's inputs: the component's agent on 161 (shifted
// where the simulator lifts it) and the community secret.
func snmpAttach(addr string, shift func(int) int) map[string]string {
	return map[string]string{"host": addr, "port": strconv.Itoa(shift(161)), "community": CommunitySecret}
}

// probeFor picks a reachability probe from what the profile serves: HTTP
// where it serves plain HTTP, else a TCP port check (a TLS-only API, a line
// protocol).
func probeFor(prof spec.Definition, addr string, shift func(int) int) (Endpoint, bool) {
	target := func(port int) string { return fmt.Sprintf("%s:%d", addr, shift(port)) }
	for _, iface := range prof.Surfaces() {
		if iface.Protocol == "http" && !iface.TLS {
			return Endpoint{Transport: "http", Target: target(iface.Port)}, true
		}
	}
	for _, iface := range prof.Surfaces() {
		if iface.Protocol == "http" || iface.Protocol == "tcp" {
			return Endpoint{Transport: "tcp", Target: target(iface.Port)}, true
		}
	}
	return Endpoint{}, false
}
