// Package fleet holds the helper the simulator shares when it identifies
// simulated things: Enrich, which gives a component its per-instance identity. The
// fleet itself is not defined here: a simulated system is built to a standard
// from the platform's template catalog (internal/lab/scenario resolves one), and
// a room's name is the scenario's (internal/lab/scenario, room names).
package fleet

import (
	"fmt"
	"hash/fnv"
	"net"
	"strings"
)

// Enrich writes a component's per-instance identity into its state in place,
// under a blank-leaf rule (a field is written only where the profile declares it blank): the hostname, a serial and
// MAC derived from hostID, and the address. The simulator calls it for a
// component the server assigns, so a component's serial is the same function of
// its id however it was listed.
func Enrich(state map[string]any, hostname, hostID string, ip net.IP) {
	setBlankLeaf(state, "configuration.network.hostname", hostname)
	setBlankLeaf(state, "configuration.device.serial", generateSerial(hostID))
	if ip != nil {
		setBlankLeaf(state, "status.network.ipv4.address", ip.String())
	}
	setBlankLeaf(state, "status.network.ipv4.mac", generateMAC(hostID))
}

// setBlankLeaf walks the dotted path through nested map[string]any and
// sets the leaf to value, but only when the leaf key already exists and
// currently holds an empty string. Missing intermediate keys, non-map
// intermediates, and non-blank or non-string leaves are all left
// untouched, so the profile schema stays the single source of which
// fields a component actually has.
func setBlankLeaf(m map[string]any, dotted, value string) {
	keys := strings.Split(dotted, ".")
	cur := m
	for i, k := range keys {
		if i == len(keys)-1 {
			if existing, ok := cur[k].(string); ok && existing == "" {
				cur[k] = value
			}
			return
		}
		next, ok := cur[k].(map[string]any)
		if !ok {
			return
		}
		cur = next
	}
}

// Serial is the serial number derived from a component's id, the one it reports
// of itself where its family declares a blank one, so a platform that lists it
// says the same (#3760).
func Serial(hostID string) string { return generateSerial(hostID) }

// generateSerial produces a stable, realistic-looking serial number from
// the component's HostID. 10 uppercase hex digits behind an "SN-" prefix.
func generateSerial(hostID string) string {
	h := fnv.New64a()
	h.Write([]byte("serial/" + hostID))
	return fmt.Sprintf("SN-%010X", h.Sum64()&0xFFFFFFFFFF)
}

// MAC is the address derived from a component's id, the one it reports of
// itself where its family declares status.network.ipv4.mac, so a peer that
// learns it names the same one.
func MAC(hostID string) string { return generateMAC(hostID) }

// generateMAC produces a stable locally-administered unicast MAC from the
// component's HostID. First octet 0x02 sets the locally-administered bit and
// clears the multicast bit; the remaining five octets come from the hash.
// MACs are cosmetic here (everything talks to localhost), so collisions
// across the fleet are harmless.
func generateMAC(hostID string) string {
	h := fnv.New64a()
	h.Write([]byte("mac/" + hostID))
	sum := h.Sum64()
	return fmt.Sprintf("02:%02x:%02x:%02x:%02x:%02x",
		byte(sum>>32), byte(sum>>24), byte(sum>>16), byte(sum>>8), byte(sum))
}
