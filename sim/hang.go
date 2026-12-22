package sim

// A component can lock up (#3633): a named fault holds a state path, the
// family's Hung says that path means it has stopped, and until it is
// rebooted the component answers nothing on the network, as a real one that
// has hung does. A hung component is held off (#3831, declared.go): it has no
// power and answers nothing, wanted of the impairment arbiter under
// DeclaredSource and applied like an operator's unplug, so it needs what every
// unplug needs (NET_ADMIN, --impairments). A reboot clears it by making Hung
// read false again; nothing here undoes the fault itself, which an operator
// clears as any other.

// Hung says whether the component has locked up and not been rebooted.
func (d *Component) Hung() bool {
	return d.hung != nil && d.hung(goComponent{d})
}

// CanHang says whether any component the engine serves can lock up, so a
// runner knows to settle the arbiter on a beat of its own.
func (e *Engine) CanHang() bool {
	for _, d := range e.Components() {
		if d.hung != nil {
			return true
		}
	}
	return false
}
