package lab

import (
	"slices"
	"strconv"
	"strings"

	"github.com/hyperscaleav/omniglass/sim/component"
	"github.com/hyperscaleav/omniglass/sim/spec"
)

const (
	pingGroupSysctl     = "net.ipv4.ping_group_range"
	reservedPortsSysctl = "net.ipv4.ip_local_reserved_ports"
	// firstPickedPort is the lowest port the kernel ever picks by itself.
	firstPickedPort = 1024
)

// OutpostSysctls are the kernel settings an outpost's container runs with when
// a simulator shares its network.
//
// The outpost opens a socket for each udp endpoint on a port the kernel picks,
// on every address, and holds it for as long as it runs. Picked before the
// simulator starts, a port a simulated component serves would keep every such
// component from ever starting (#3414), so the kernel is told not to pick one.
func OutpostSysctls() (map[string]string, error) {
	cat, err := component.Catalog()
	if err != nil {
		return nil, err
	}
	return map[string]string{pingGroupSysctl: pingGroupRange, reservedPortsSysctl: reservedPorts(cat)}, nil
}

// reservedPorts lists every port a simulated component serves that the kernel
// could pick, in the kernel's own comma-separated form.
func reservedPorts(cat *spec.Catalog) string {
	var ports []int
	for _, d := range cat.Definitions() {
		for _, f := range d.Surfaces() {
			if f.Port >= firstPickedPort {
				ports = append(ports, f.Port)
			}
		}
	}
	slices.Sort(ports)
	var list []string
	for _, p := range slices.Compact(ports) {
		list = append(list, strconv.Itoa(p))
	}
	return strings.Join(list, ",")
}
