package sim

import (
	"fmt"

	"github.com/hyperscaleav/omniglass/sim/spec"
)

// A UCC platform manages the components it lists (#3633): it reads a
// component's volume, sets it, and reboots it, as the management agent on a
// real one lets it, whatever the component's own network does. The platform
// reaches a component through the world it lists (Rooms.Manage), and the
// component's family says what each request does to its state
// (spec.ManagedFace), so neither knows the other's state paths. A component
// this simulator does not serve cannot be reached: the world may list it,
// but another simulator holds it.

// Manage is the listed component with this id, as the platform that lists it
// can act on it.
func (r goRooms) Manage(id string) (spec.Managed, bool) {
	if r.d.peerSrc == nil {
		return nil, false
	}
	for _, l := range r.d.world().Listed(r.d.Hostname) {
		if l.ID != id {
			continue
		}
		peer := r.d.peerSrc(l.Name)
		if peer == nil || peer.managed == nil {
			return nil, false
		}
		return managedComponent{peer}, true
	}
	return nil, false
}

type managedComponent struct{ d *Component }

func (m managedComponent) Volume() (float64, bool) {
	if m.d.managed.Volume == nil {
		return 0, false
	}
	return m.d.managed.Volume(goComponent{m.d})
}

func (m managedComponent) SetVolume(ratio float64) error {
	if m.d.managed.SetVolume == nil {
		return fmt.Errorf("%s has no volume to set", m.d.Hostname)
	}
	return goComponent{m.d}.WriteMany(m.d.managed.SetVolume(goComponent{m.d}, ratio)...)
}

func (m managedComponent) Reboot() error {
	if m.d.managed.Reboot == nil {
		return fmt.Errorf("%s cannot be rebooted", m.d.Hostname)
	}
	return goComponent{m.d}.WriteMany(m.d.managed.Reboot(goComponent{m.d})...)
}
