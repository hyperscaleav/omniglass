package collection

import "net/netip"

// SimulatedIs has the package take what f holds for the simulated block, until
// restore is called. A test that uses it must not be parallel.
func SimulatedIs(f func(netip.Addr) bool) (restore func()) {
	was := isSimulated
	isSimulated = f
	return func() { isSimulated = was }
}
