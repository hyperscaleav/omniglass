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

	"github.com/jackc/pgx/v5"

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

// TestNetlinkARebootOfAnOutletRaisesNoReachabilityAlarmWhileItsFedDeviceBoots
// (#2927, the NET_ADMIN lane): the people counter set-outlet's reboot darkens
// reads down for far longer than reachability-lost's sustain (cut to 1 s here,
// against a 15 s dark and a 2 s quiet, so without the hold it fires many
// times over), the server's sweep running as it does, and no reachability
// alarm is raised on it: its gate's planned disruption holds the rule's fire
// until its own up reading ends it. The downs are real and land; only the
// alarm waits. Run through make test-netadmin.
func TestNetlinkARebootOfAnOutletRaisesNoReachabilityAlarmWhileItsFedDeviceBoots(t *testing.T) {
	// Serial: it owns the namespace's one firewall table and root qdisc
	// (noReachabilityAlarmThroughAReboot), which a parallel impairing test
	// would overwrite.
	noReachabilityAlarmThroughAReboot(t, "edge-fed-alarm", 0, 13*time.Second)
}

// TestNetlinkAFortySecondBootRaisesNoReachabilityAlarm (#2927's acceptance,
// the NET_ADMIN lane): the codec of #2915 boots for 40 s, past set-outlet's
// 15 s quiet plus reachability-lost's own 15 s sustain, the gap that raised
// "Reachability lost" live. Its fed device here boots for 40 s, and no
// reachability alarm is raised on it: the hold lasts until its own first up
// reading, however long the boot. Run through make test-netadmin.
func TestNetlinkAFortySecondBootRaisesNoReachabilityAlarm(t *testing.T) {
	// Serial: it owns the namespace's one firewall table and root qdisc
	// (noReachabilityAlarmThroughAReboot), which a parallel impairing test
	// would overwrite.
	noReachabilityAlarmThroughAReboot(t, "edge-fed-slow", 40*time.Second, 43*time.Second)
}

// noReachabilityAlarmThroughAReboot reboots the outlet feeding a sensor whose
// boot takes boot (its product's when 0), the reachability rule's sustain cut
// to 1 s and the sweep running, and fails on any reachability alarm on it, or
// on a darkness shorter than minDark (the reboot proved nothing).
func noReachabilityAlarmThroughAReboot(t *testing.T, outpost string, boot, minDark time.Duration) {
	t.Helper()
	// Serial: it owns the namespace's one firewall table and root qdisc, which
	// a parallel impairing test would overwrite.
	if os.Getenv("OMNIGLASS_NETADMIN") != "1" {
		t.Fatal("this test rewrites the network it runs in; run it through make test-netadmin")
	}
	ap := impair.NewNetlink()
	t.Cleanup(func() { _ = ap.Clear() })
	sink := &netlinkSink{ap: ap, t: t}
	var stack *httpStack
	got := rebootAFedOutletBooting(t, outpost, sink, func(s *httpStack, sensor string) bool {
		c, err := net.DialTimeout("tcp", net.JoinHostPort(s.ips[sensor], strconv.Itoa(s.httpPort(sensor))), 300*time.Millisecond)
		if err == nil {
			c.Close()
		}
		return err != nil
	}, boot, func(s *httpStack) {
		stack = s
		conn, err := pgx.Connect(s.ctx, s.dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close(s.ctx)
		if _, err := conn.Exec(s.ctx, `update component_event_rule set fire_sustain = interval '1 second' where name = 'reachability-lost'`); err != nil {
			t.Fatal(err)
		}
		stop, done := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(done)
			for {
				select {
				case <-stop:
					return
				case <-time.After(250 * time.Millisecond):
					_ = s.gw.SweepEventRules(s.ctx, time.Now())
				}
			}
		}()
		t.Cleanup(func() { close(stop); <-done })
	})
	if got.cmd.Status != "settled" {
		t.Fatalf("set-outlet reboot = %+v, want settled", got.cmd)
	}
	if dark := got.back - got.dark; dark < minDark {
		t.Fatalf("the sensor was dark %v, want at least %v: the 5 s cycle and its boot", dark, minDark)
	}
	// Two sweeps past its up reading, for any fire still pending.
	time.Sleep(time.Second)
	conn, err := pgx.Connect(stack.ctx, stack.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(stack.ctx)
	var downs, alarms int
	if err := conn.QueryRow(stack.ctx, `select count(*) from property p join property_type pt on pt.id = p.property_type_id
		join component c on c.id = p.component_id
		where c.name = 'sensor-1' and pt.name = 'endpoint-reachable' and p.value #>> '{}' = 'down'`).Scan(&downs); err != nil {
		t.Fatal(err)
	}
	if downs == 0 {
		t.Fatal("the sensor never read down through its reboot: the test proves nothing about the alarm")
	}
	if err := conn.QueryRow(stack.ctx, `select count(*) from alarm a join component_event_rule er on er.id = a.raised_by_rule_id
		join component c on c.id = a.component_id where c.name = 'sensor-1' and er.name = 'reachability-lost'`).Scan(&alarms); err != nil {
		t.Fatal(err)
	}
	if alarms != 0 {
		t.Errorf("a reboot its fed sensor came back from (dark %v, %d down readings): want no reachability alarm, got %d", got.back-got.dark, downs, alarms)
	}
}
