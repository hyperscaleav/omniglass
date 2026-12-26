package collection

import (
	"net/netip"
	"testing"
)

// SimulatedIs has the package take p for the simulated block until t ends, so a
// test can use a name every host resolves. The test must not be parallel.
func SimulatedIs(t *testing.T, p string) {
	t.Helper()
	was := simulated
	simulated = netip.MustParsePrefix(p)
	t.Cleanup(func() { simulated = was })
}
