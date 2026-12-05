//go:build linux

package outpost_test

import (
	"bytes"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/sim"
)

// TestOutpostPolarisDSPReadsItsProgramOutput (#1493): the shipped
// polaris-dsp-snmp driver on the simulated DSP's SNMP face lands the program
// output's level and mute beside the DSP's identity and uptime, the class
// signals the lab's DSPs read nothing but identity without. A mute set over
// the DSP's HTTP API reads back as muted on the next poll.
func TestOutpostPolarisDSPReadsItsProgramOutput(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres + nats-server + the simulator")
	}
	var prof string
	s := newHTTPStack(t, "edge-dsp", nil, func(store *fleetShape) []string {
		prof = driverProfile(t, store, "polaris-dsp-snmp")
		return []string{prof}
	})
	s.community("dsp-community", "public")
	s.component("dsp-1")
	dev := s.devices[prof]
	var snmpPort, httpPort int
	for _, f := range dev.Faces() {
		switch f.Protocol {
		case "snmp":
			snmpPort = int(f.Addr.Port())
		case "http":
			httpPort = int(f.Addr.Port())
		}
	}
	ep := s.attachHTTP("dsp-1", "polaris-dsp-snmp", "edge-dsp", map[string]string{
		"host": s.ips[prof], "port": fmt.Sprint(snmpPort), "community": "dsp-community"})
	s.runOutpost("edge-dsp")

	s.waitFor("dsp-1", ep.Name, "endpoint-responsive", is("up"), "up: the agent answered")
	s.waitFor("dsp-1", ep.Name, "model-number", is(fmt.Sprint(dev.ReadPath("configuration.device.model"))), "the model, sysDescr")
	s.waitFor("dsp-1", ep.Name, "serial-number", is(fmt.Sprint(dev.ReadPath("configuration.device.serial"))), "the serial, off the Polaris arc")
	s.waitFor("dsp-1", ep.Name, "firmware-version", is(fmt.Sprint(dev.ReadPath("configuration.firmware.version"))), "the firmware")
	s.waitFor("dsp-1", ep.Name, "mute", is("false"), "unmuted at rest")
	s.waitMetric("dsp-1", ep.Name, "uptime", func(v float64) bool { return v >= 0 }, "an uptime")
	// The level drifts on its own tick, so it is held to the band the
	// profile runs it in rather than to one instant's value.
	s.waitMetric("dsp-1", ep.Name, "audio-level", func(v float64) bool { return v >= -40 && v <= -6 }, "a program level inside the DSP's band")

	req, _ := http.NewRequest(http.MethodPost, fmt.Sprintf("http://%s:%d/api/output/mute", s.ips[prof], httpPort), bytes.NewBufferString(`{"mute": true}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Polaris-Token", "polaris-lab-token")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("mute: status %d", resp.StatusCode)
	}
	s.runOutpost("edge-dsp") // a restarted outpost polls at once, rather than in 30s
	s.waitFor("dsp-1", ep.Name, "mute", is("true"), "muted, set over HTTP")

	// Each strip's peak (#3220): the driver walks the DSP's channel table and
	// names each peak by its channel, so the first table mic's input reads
	// below the ceiling at rest, at 0 dBFS with input-clipping planted, and
	// below it again once the fault lifts. A matrix output, never gated, holds
	// its declared peak throughout.
	peak := func(channel string, ok func(float64) bool, what string) {
		t.Helper()
		waitFor(t, "peak-level["+channel+"] "+what, patience(20*time.Second), func() bool {
			m, err := s.gw.LatestMetricInstance(s.ctx, "dsp-1", "peak-level", channel)
			return err == nil && m != nil && ok(m.Value)
		})
	}
	peak("1", func(v float64) bool { return v < -6 }, "below the ceiling at rest")
	peak("16", func(v float64) bool { return v == -35 }, "Matrix Out D's declared peak")
	s.plant("edge-dsp", map[*sim.Component][]string{dev: {"input-clipping"}})
	peak("1", func(v float64) bool { return v == 0 }, "at 0 dBFS, clipping")
	s.lift("edge-dsp")
	peak("1", func(v float64) bool { return v < -6 }, "below the ceiling once lifted")
	peak("16", func(v float64) bool { return v == -35 }, "untouched by the fault")
}
