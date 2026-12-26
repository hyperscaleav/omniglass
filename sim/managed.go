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
// another simulator serves (a lab runs one per site) is reached through that
// one, which the world names (#3984, SetRemoteManaged).

// RemoteManaged is the component of that name as the simulator beside the
// named outpost serves it, false when that simulator cannot be asked or does
// not serve it.
type RemoteManaged func(outpost, component string) (spec.Managed, bool)

// RemoteUnplugged says since when (unix seconds) the component of that name is
// held unplugged by the simulator beside the named outpost, false when it is
// not, when that simulator cannot be asked, or when it is too old to say
// (#4014).
type RemoteUnplugged func(outpost, component string) (int64, bool)

// SetRemoteManaged sets how the engine's platforms reach a component another
// simulator serves. Without one they reach only their own.
func (e *Engine) SetRemoteManaged(f RemoteManaged) {
	e.seamMu.Lock()
	e.remote = f
	e.seamMu.Unlock()
}

// SetRemoteUnplugged sets how the engine's platforms learn what another
// simulator holds unplugged. Without one they read only their own.
func (e *Engine) SetRemoteUnplugged(f RemoteUnplugged) {
	e.seamMu.Lock()
	e.remoteDown = f
	e.seamMu.Unlock()
}

// Managed is the component of that name this engine serves, as a platform can
// act on it: what a simulator answers another with.
func (e *Engine) Managed(hostname string) (spec.Managed, bool) {
	c := e.byHostname(hostname)
	if c == nil || c.managed == nil {
		return nil, false
	}
	return managedComponent{c}, true
}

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
		if peer == nil {
			if l.Outpost == "" || r.d.remoteSrc == nil {
				return nil, false
			}
			return r.d.remoteSrc(l.Outpost, l.Name)
		}
		if peer.managed == nil {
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
