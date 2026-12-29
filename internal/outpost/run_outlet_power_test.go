//go:build linux

package outpost_test

import (
	"fmt"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection/probekeys"
	"github.com/hyperscaleav/omniglass/sim"
	"github.com/hyperscaleav/omniglass/sim/impair"
)

// fedReboot is what a reboot of a PDU outlet that feeds a sensor came to
// (#2915): the command as it ended, and when, from issue, the sensor went
// dark, answered again and had its hold end on its own up reading.
type fedReboot struct {
	cmd                   waitedCommand
	dark, back, holdEnded time.Duration
}

// rebootAFedOutlet drives set-outlet {outlet: 2, state: reboot} over the real
// wire (ferrite-pdu-snmp's walk, ferrite-pdu-api's switch) on a simulated
// Ferrite PDU whose outlet 2 feeds a simulated people counter, wired as the
// simulator is handed it: the sensor's snapshot names the outlet its power
// dependency names. sink is the network the arbiter settles to, settled on a
// beat as the simulator run mode does; dark says whether the sensor answers
// now. The reboot's quiet is short and its hold long, so the hold ends on the
// sensor's own up reading. Each of before runs on the stack once it is wired,
// before the reboot is issued.
func rebootAFedOutlet(t *testing.T, outpostName string, sink sim.NetSink, dark func(s *httpStack, sensor string) bool, before ...func(s *httpStack)) fedReboot {
	t.Helper()
	return rebootAFedOutletBooting(t, outpostName, sink, dark, 0, before...)
}

// rebootAFedOutletBooting is rebootAFedOutlet with the sensor's boot delay
// overridden (boot > 0): a slower component than its product (#2927's 40 s codec).
func rebootAFedOutletBooting(t *testing.T, outpostName string, sink sim.NetSink, dark func(s *httpStack, sensor string) bool, boot time.Duration, before ...func(s *httpStack)) fedReboot {
	t.Helper()
	var pduProfile, sensorProfile string
	s := newHTTPStack(t, outpostName, nil, func(store *fleetShape) []string {
		pduProfile = driverProfile(t, store, "ferrite-pdu-snmp")
		sensorProfile = driverProfile(t, store, "tessellate-census-http")
		return []string{pduProfile, sensorProfile}
	})
	for i := range s.snaps {
		if s.snaps[i].ComponentID == sensorProfile {
			s.snaps[i].PoweredBy = []sim.Feed{{Source: pduProfile, Outlet: "2"}}
		}
	}
	if err := s.engine.Sync(s.snaps); err != nil {
		t.Fatal(err)
	}
	if boot > 0 {
		for _, d := range s.engine.Components() {
			if d.ComponentID == sensorProfile {
				d.SetBootDelay(boot)
			}
		}
	}
	s.engine.Arbiter().SetNet(sink)
	stop, beat := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(beat)
		for {
			select {
			case <-stop:
				return
			case <-time.After(200 * time.Millisecond):
				s.engine.Arbiter().Settle(s.engine.Components())
			}
		}
	}()
	t.Cleanup(func() { close(stop); <-beat; s.engine.Arbiter().Shutdown(s.engine.Components()) })

	owner := s.ownerToken()
	s.fastDriver("ferrite-pdu-snmp", "pdu-snmp-fast")
	s.community("pdu-community", "public")
	s.secret("pdu-login", "basic-auth", map[string]string{"username": "ferrite", "password": "ferrite"})
	s.component("power-1")
	s.attachHTTP("power-1", "pdu-snmp-fast", outpostName, map[string]string{
		"host": s.ips[pduProfile], "port": fmt.Sprint(s.facePort(pduProfile, "snmp")), "community": "pdu-community"})
	s.attachHTTP("power-1", "ferrite-pdu-api", outpostName, map[string]string{
		"host": s.ips[pduProfile], "port": fmt.Sprint(s.httpPort(pduProfile)), "login": "pdu-login"})
	s.fastDriver("tessellate-census-http", "sensor-fast")
	s.component("sensor-1")
	s.secret("census-key", "api-key", map[string]string{"key": "census-lab-key"})
	web := s.attachHTTP("sensor-1", "sensor-fast", outpostName, map[string]string{
		"host": s.ips[sensorProfile], "port": fmt.Sprint(s.httpPort(sensorProfile)), "key": "census-key"})
	if code := s.api(owner, http.MethodPost, "/relationships",
		map[string]any{"type": "connection", "kind": "power-cord", "upstream": "power-1", "upstream_port": "2", "downstream_kind": "component", "downstream": "sensor-1"}, nil); code >= 300 {
		t.Fatalf("plug sensor-1 into power-1 outlet 2 = %d", code)
	}
	s.setDisruption("set-outlet", 2*time.Second, 120*time.Second)
	s.runOutpostReporting(outpostName, time.Second)
	s.waitForAt("power-1", "outlet-state", "2", is("on"), "outlet 2 on, as the PDU starts")
	if dark(s, sensorProfile) {
		t.Fatal("the sensor is dark before the reboot")
	}
	for _, f := range before {
		f(s)
	}

	var out fedReboot
	if code := s.api(owner, http.MethodPost, "/components/power-1/commands:issue",
		map[string]any{"command_type": "set-outlet", "params": map[string]any{"outlet": 2, "state": "reboot"}}, &out.cmd); code >= 300 {
		t.Fatalf("issue set-outlet reboot = %d", code)
	}
	issued := time.Now()
	held := func() bool {
		v := s.latest("sensor-1", web.Name, probekeys.EndpointRejection)
		return strings.HasPrefix(v, "disrupted ") && strings.Contains(v, fmt.Sprintf("command-%d", out.cmd.ID))
	}
	sawHeld := false
	for deadline := time.Now().Add(patience(60*time.Second + boot)); out.cmd.Status != "settled" || out.back == 0 || out.holdEnded == 0; {
		if time.Now().After(deadline) || out.cmd.Status == "failed" || out.cmd.Status == "timed-out" {
			t.Fatalf("after %v: set-outlet reboot = %+v, sensor dark at %v back at %v hold ended at %v; want settled, back and released",
				time.Since(issued), out.cmd, out.dark, out.back, out.holdEnded)
		}
		since := time.Since(issued)
		isDark := dark(s, sensorProfile)
		switch {
		case isDark && out.dark == 0:
			out.dark = since
		case !isDark && out.dark != 0 && out.back == 0:
			out.back = since
		}
		if held() {
			sawHeld = true
		} else if sawHeld && out.holdEnded == 0 {
			out.holdEnded = since
		}
		time.Sleep(50 * time.Millisecond)
		if out.cmd.Status != "settled" {
			s.api(owner, http.MethodGet, fmt.Sprintf("/components/power-1/commands/%d", out.cmd.ID), nil, &out.cmd)
		}
	}
	if !sawHeld {
		t.Error("the sensor's endpoint was never held by the reboot")
	}
	return out
}

// recordingSink is the network as a test reads it: what the arbiter last
// resolved, by component id.
type recordingSink struct {
	mu   sync.Mutex
	last map[string]impair.Impairment
}

func (r *recordingSink) Reconcile(_ map[string]netip.Addr, wants map[string]impair.Impairment) {
	r.mu.Lock()
	r.last = wants
	r.mu.Unlock()
}

func (r *recordingSink) unplugged(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.last[id].Unplugged
}

// TestARebootOfAnOutletDarkensWhatItFeedsAndStillSettles (#2915): the
// simulator wants the sensor unplugged from the moment set-outlet's reboot
// cuts its outlet, through the PDU's 5 s cycle and the sensor's 10 s boot
// after, and the command settles on the PDU's walk all the same: the PDU
// itself stays powered. This is the arbiter's side; the NET_ADMIN lane's twin
// (run_outlet_power_netadmin_test.go) proves the sensor really goes dark.
func TestARebootOfAnOutletDarkensWhatItFeedsAndStillSettles(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres + nats-server + the simulator")
	}
	sink := &recordingSink{}
	got := rebootAFedOutlet(t, "edge-fed", sink, func(_ *httpStack, sensor string) bool { return sink.unplugged(sensor) })
	if got.cmd.Status != "settled" || got.cmd.SettledBy != "observation" {
		t.Errorf("set-outlet reboot = %+v, want settled by the walk's observation", got.cmd)
	}
	if got.dark == 0 || got.dark > 3*time.Second {
		t.Errorf("the sensor went dark %v after issue, want from the cut", got.dark)
	}
	if dark := got.back - got.dark; dark < 13*time.Second {
		t.Errorf("the sensor was dark %v, want the 5 s cycle and its 10 s boot", dark)
	}
}
