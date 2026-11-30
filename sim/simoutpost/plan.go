// Package simoutpost is the simulator run mode (omniglass sim run): it runs
// beside an outpost with that outpost's credential, pulls the components placed on the
// outpost, serves the ones it can through sim, and reports their hits.
package simoutpost

import (
	"bufio"
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/sim"
	"github.com/hyperscaleav/omniglass/sim/world"
)

// Skip is a listed component the simulator does not serve, and why.
type Skip struct {
	Name   string
	Reason string
}

// plan turns the server's component list into the snapshots to serve. A component
// is served when a simulator profile serves its product (the profile of that
// name, or a family profile that lists it) and its address is a loopback IP,
// the addresses a simulator sharing the outpost's network can own. Snapshots
// carry no state: each component starts from its profile's defaults, with its
// product's overlay and an identity derived from its component id.
//
// The server's list says which components to serve and nothing of where they sit;
// the simulator holds the world it simulates, and places each component in it by
// the component's name, which the world gave it and the lab's seed onboarded
// it under, so the join is an exact lookup. A component the world does not name
// keeps empty room fields. A nil world places nothing.
func plan(components []collection.SimComponent, profileFor func(string) (string, bool), w *world.World) ([]sim.ComponentSnapshot, []Skip) {
	var snaps []sim.ComponentSnapshot
	var skips []Skip
	for _, d := range components {
		reason := ""
		ip := net.ParseIP(d.Address)
		profileName, served := profileFor(d.Product)
		switch {
		case !served:
			reason = fmt.Sprintf("no simulator profile for product %q", d.Product)
		case d.Address == "":
			reason = "no address: no endpoint targets a host"
		case ip == nil:
			reason = fmt.Sprintf("%q is not an IP address", d.Address)
		case !ip.IsLoopback():
			reason = fmt.Sprintf("%s is not a loopback address", d.Address)
		}
		if reason != "" {
			skips = append(skips, Skip{Name: d.Name, Reason: reason})
			continue
		}
		snap := sim.ComponentSnapshot{
			ComponentID: d.ComponentID, Hostname: d.Name, LoopbackIP: ip.String(),
			ProfileName: profileName, Product: d.Product, Version: 1,
		}
		for _, f := range d.PoweredBy {
			snap.PoweredBy = append(snap.PoweredBy, sim.Feed{Source: f.Source, Outlet: f.Outlet})
		}
		if at, ok := w.PlaceComponent(d.Name); ok {
			snap.SiteCode, snap.Building, snap.Room = at.Site, at.Building, at.Room
		}
		snaps = append(snaps, snap)
	}
	return snaps, skips
}

// Linux capability bits (linux/capability.h).
const (
	capNetBindService = 10
	capNetAdmin       = 12
)

// parseCapEff reads the effective capability set from /proc/self/status.
func parseCapEff(status string) (uint64, error) {
	sc := bufio.NewScanner(strings.NewReader(status))
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), "CapEff:"); ok {
			return strconv.ParseUint(strings.TrimSpace(v), 16, 64)
		}
	}
	return 0, fmt.Errorf("no CapEff line")
}

// capabilitiesFrom states what the simulator can do: bind ports below 1024
// (the bind capability, or the unprivileged-port sysctl lowered to 0, as a
// container runtime does), hold NET_ADMIN, and the lift on ports below 1024.
func capabilitiesFrom(capEff uint64, unprivPortStart, portOffset int) collection.SimCapabilities {
	return collection.SimCapabilities{
		LowPorts:   capEff&(1<<capNetBindService) != 0 || unprivPortStart == 0,
		NetAdmin:   capEff&(1<<capNetAdmin) != 0,
		PortOffset: portOffset,
	}
}
