//go:build linux && netadmin

package simoutpost

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/sim"
	"github.com/hyperscaleav/omniglass/sim/component"
	"github.com/hyperscaleav/omniglass/sim/impair"
)

// #2915, the NET_ADMIN lane: a simulated PDU's outlet powers what it feeds
// through the real impairer and the kernel's own netlink. Switching outlet 2
// off cuts the people counter it feeds from the cut, on every face; switching
// it on leaves the counter dark for its 10 s boot delay and then it answers
// again. The PDU itself answers throughout. Run through make test-netadmin.
func TestNetlinkAnOutletOffDarkensWhatItFeedsAndOnBringsItBackAfterItsBoot(t *testing.T) {
	if os.Getenv("OMNIGLASS_NETADMIN") != "1" {
		t.Fatal("this test rewrites the network it runs in; run it through make test-netadmin")
	}
	cat, err := component.Catalog()
	if err != nil {
		t.Fatal(err)
	}
	e := sim.NewEngineOver(cat)
	e.SetPortMap(sim.EphemeralPorts)
	t.Cleanup(e.StopAll)
	const pduIP, sensorIP = "127.71.0.1", "127.71.0.2"
	if err := e.Sync([]sim.ComponentSnapshot{
		{ComponentID: "pdu", Hostname: "pdu", LoopbackIP: pduIP, ProfileName: "ferrite-pdu-4c", Version: 1},
		{ComponentID: "sensor", Hostname: "sensor", LoopbackIP: sensorIP, ProfileName: "tessellate-census-c1", Version: 1,
			PoweredBy: []sim.Feed{{Source: "pdu", Outlet: "2"}}},
	}); err != nil {
		t.Fatal(err)
	}
	ap := impair.NewNetlink()
	t.Cleanup(func() { _ = ap.Clear() })
	m := newImpairer(ap, true)
	arb := e.Arbiter()
	arb.SetNet(m)
	stop := make(chan struct{})
	settled := make(chan struct{})
	go func() { // the run mode's beat, faster
		defer close(settled)
		for {
			select {
			case <-stop:
				return
			case <-time.After(200 * time.Millisecond):
				arb.Settle(e.Components())
			}
		}
	}()
	t.Cleanup(func() { close(stop); <-settled })

	face := func(host, name string) string {
		for _, d := range e.Components() {
			if d.Hostname == host {
				if f, ok := d.Face(name); ok {
					return f.Addr.String()
				}
			}
		}
		t.Fatalf("%s has no %s face", host, name)
		return ""
	}
	sensorAddr, pduAddr := face("sensor", "http-api"), face("pdu", "http-api")
	answers := func(addr string) bool {
		c, err := net.DialTimeout("tcp", addr, 500*time.Millisecond)
		if err == nil {
			c.Close()
		}
		return err == nil
	}
	switchOutlet := func(state string) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, "http://"+pduAddr+"/api/outlets/state", strings.NewReader(fmt.Sprintf(`{"outlet": 2, "state": %q}`, state)))
		req.SetBasicAuth("ferrite", "ferrite")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("switch outlet 2 %s: %v", state, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("switch outlet 2 %s = %d", state, resp.StatusCode)
		}
	}
	within := func(d time.Duration, what string, ok func() bool) time.Duration {
		t.Helper()
		start := time.Now()
		for !ok() {
			if time.Since(start) > d {
				t.Fatalf("%s: not within %v", what, d)
			}
			time.Sleep(100 * time.Millisecond)
		}
		return time.Since(start)
	}

	within(5*time.Second, "the sensor answers with its outlet on", func() bool { return answers(sensorAddr) })
	switchOutlet("off")
	within(3*time.Second, "the sensor goes dark from the cut", func() bool { return !answers(sensorAddr) })
	if !answers(pduAddr) {
		t.Error("the PDU went dark cutting its own outlet")
	}
	time.Sleep(time.Second)
	if answers(sensorAddr) {
		t.Fatal("the sensor answers again with its outlet still off")
	}
	switchOutlet("on")
	took := within(16*time.Second, "the sensor answers again after its boot", func() bool { return answers(sensorAddr) })
	if took < 8*time.Second {
		t.Errorf("the sensor answered %v after power returned, inside its 10 s boot delay", took)
	}
}
