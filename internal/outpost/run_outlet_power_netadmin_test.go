//go:build linux && netadmin

package outpost_test

import (
	"net"
	"net/netip"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/sim/impair"
)

// netlinkSink applies what the arbiter resolves through the kernel's own
// netlink, as the simulator run mode's impairer does: the plan is applied
// when it changes.
type netlinkSink struct {
	mu   sync.Mutex
	ap   *impair.Netlink
	last *impair.Plan
	t    *testing.T
}

func (n *netlinkSink) Reconcile(served map[string]netip.Addr, wants map[string]impair.Impairment) {
	n.mu.Lock()
	defer n.mu.Unlock()
	devs := make([]impair.Component, 0, len(served))
	for id, addr := range served {
		devs = append(devs, impair.Component{Addr: addr, Impairment: wants[id]})
	}
	p := impair.PlanFor(devs)
	if n.last != nil && n.last.Equal(p) {
		return
	}
	if err := n.ap.Apply(p); err != nil {
		n.t.Errorf("apply the network plan: %v", err)
		return
	}
	n.last = &p
}

// TestNetlinkARebootOfAnOutletDarkensWhatItFeedsUntilItBootsAndSettles
// (#2915, the NET_ADMIN lane): set-outlet's reboot of the outlet feeding a
// people counter really darkens it: from the cut its http face stops
// answering, it answers again only after the PDU's 5 s cycle and its own 10 s
// boot, its endpoint's hold ends on its own first up reading after that (not
// at the 2 s quiet), and the command settles on the PDU's walk, the PDU
// itself powered throughout. Run through make test-netadmin.
func TestNetlinkARebootOfAnOutletDarkensWhatItFeedsUntilItBootsAndSettles(t *testing.T) {
	// Serial: it owns the namespace's one firewall table and root qdisc, which
	// a parallel impairing test would overwrite.
	if os.Getenv("OMNIGLASS_NETADMIN") != "1" {
		t.Fatal("this test rewrites the network it runs in; run it through make test-netadmin")
	}
	ap := impair.NewNetlink()
	t.Cleanup(func() { _ = ap.Clear() })
	sink := &netlinkSink{ap: ap, t: t}
	got := rebootAFedOutlet(t, "edge-fed-net", sink, func(s *httpStack, sensor string) bool {
		c, err := net.DialTimeout("tcp", net.JoinHostPort(s.ips[sensor], strconv.Itoa(s.httpPort(sensor))), 300*time.Millisecond)
		if err == nil {
			c.Close()
		}
		return err != nil
	})
	if got.cmd.Status != "settled" || got.cmd.SettledBy != "observation" {
		t.Errorf("set-outlet reboot = %+v, want settled by the walk's observation", got.cmd)
	}
	if got.dark == 0 || got.dark > 3*time.Second {
		t.Errorf("the sensor went dark %v after issue, want from the cut", got.dark)
	}
	if dark := got.back - got.dark; dark < 13*time.Second {
		t.Errorf("the sensor was dark %v, want the 5 s cycle and its 10 s boot", dark)
	}
	if got.holdEnded < got.back-time.Second {
		t.Errorf("the sensor's hold ended %v after issue, before it answered again at %v", got.holdEnded, got.back)
	}
}
