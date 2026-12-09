//go:build linux && netadmin

package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"time"

	"github.com/google/nftables"
	"github.com/vishvananda/netlink"

	"github.com/hyperscaleav/omniglass/sim/impair"
)

// stopGently makes a cancelled context ask the process to stop with an
// interrupt, not kill it. The simulator removes its firewall table and qdisc
// when it is interrupted. A kill gives it no chance, and the next test in the
// same network namespace then finds the leftovers (#3381).
func stopGently(p *exec.Cmd) {
	p.Cancel = func() error { return p.Process.Signal(os.Interrupt) }
	p.WaitDelay = 15 * time.Second
}

// leftovers lists what the simulator applies and a test left in the network
// namespace: its firewall table and its qdisc on loopback.
func leftovers() ([]string, error) {
	var out []string
	c, err := nftables.New()
	if err != nil {
		return nil, err
	}
	tables, err := c.ListTables()
	if err != nil {
		return nil, err
	}
	for _, t := range tables {
		if t.Name == "omniglass_sim" {
			out = append(out, "nftables table omniglass_sim")
		}
	}
	lo, err := netlink.LinkByName("lo")
	if err != nil {
		return nil, err
	}
	qs, err := netlink.QdiscList(lo)
	if err != nil {
		return nil, err
	}
	for _, q := range qs {
		if q.Attrs().Parent == netlink.HANDLE_ROOT && q.Type() != "noqueue" {
			out = append(out, "root qdisc "+q.Type()+" on lo")
		}
	}
	return out, nil
}

// checkNamespaceClean runs after every test in the package. The NET_ADMIN
// packages share one network namespace, so a test that leaves the simulator's
// rules behind breaks whatever runs next. It clears them, so the run goes on,
// and reports them, so the leaking test gets fixed.
func checkNamespaceClean() int {
	left, err := leftovers()
	if err != nil {
		fmt.Fprintln(os.Stderr, "e2e: could not read the network state:", err)
		return 1
	}
	if len(left) == 0 {
		return 0
	}
	fmt.Fprintf(os.Stderr, "e2e: tests left network state behind: %v\n", left)
	_ = impair.NewNetlink().Clear()
	return 1
}
