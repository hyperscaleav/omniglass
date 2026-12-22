//go:build labintegration

package lab

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/lab/scenario"
	"github.com/hyperscaleav/omniglass/sim/calendar"
)

// A scripted problem that unplugs a PDU darkens everything its outlets feed
// (#3831), and each of their alarms is shown as caused by the PDU's, the same
// grouping a PDU that loses its mains gets. When the window ends the PDU comes
// back, its loads boot again, and every alarm clears. The test writes a world
// whose problem it times from its own clock and restarts the headquarters
// simulator, as the scripted problems test does.
func TestIntegrationAScriptedProblemOnAPDUDarkensItsLoads(t *testing.T) {
	ctx := context.Background()
	const systems = 20
	base, client := startCorporateLab(t, "pduproblem", systems)
	project := fmt.Sprintf("omniglass-%s-it-%d", "pduproblem", os.Getpid())

	m, err := scenario.Shipped("corporate")
	if err != nil {
		t.Fatal(err)
	}
	cat, err := scenario.ShippedCatalog()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := scenario.Resolve(m, cat, systems)
	if err != nil {
		t.Fatal(err)
	}
	// The world as shipped, to find a conference room with a rack.
	w, err := scenario.SiteWorld(m, cat, plan, "hq")
	if err != nil {
		t.Fatal(err)
	}
	var system string
	for _, s := range w.Sites {
		for _, r := range s.Rooms {
			if system == "" && r.Standard == "divisible-conference" {
				system = r.System
			}
		}
	}
	if system == "" {
		t.Fatal("the headquarters' world holds no conference room with a rack")
	}
	name := func(slot string) string { return scenario.ComponentName(system, slot, 1) }
	sw, pdu := name("network-switch"), name("power")
	loads := []string{name("main-display"), name("video-bar"), name("codec"), name("dsp"), name("control-system"), name("amplifier")}

	// The window opens five minutes from now on the minute and lasts eight:
	// time for the simulator to restart and settle before it, and for the
	// alarms to open and group inside it.
	open := time.Now().UTC().Add(5 * time.Minute).Truncate(time.Minute)
	const dur = 8 * time.Minute
	m.Calendar.Problems = scenario.Problems{
		{ProblemSpec: calendar.ProblemSpec{Name: "test-pdu-dark", Cadence: "daily", At: open.Format("15:04"), For: dur,
			Scope:      calendar.Scope{Rooms: []string{system}, Role: "power"},
			Impairment: calendar.Impairment{Unplugged: true}}},
	}
	w, err = scenario.SiteWorld(m, cat, plan, "hq")
	if err != nil {
		t.Fatal(err)
	}
	b, err := w.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "edge-hq.json")
	if err := os.WriteFile(file, b, 0o644); err != nil {
		t.Fatal(err)
	}
	docker(t, "cp", file, project+"-server-1:"+WorldFile(scenario.SiteOutpost("hq")))
	docker(t, "restart", project+"-"+scenario.SiteOutpost("hq")+"-1")

	alarms := func() []causedAlarm {
		got, err := openCausedAlarms(ctx, client, base)
		if err != nil {
			t.Logf("reading the alarms: %v", err)
			return nil
		}
		return got
	}
	everyone := append([]string{sw, pdu}, loads...)

	// Before the window everything on the rack answers.
	for _, c := range everyone {
		waitUntil(t, time.Until(open.Add(-10*time.Second)), c+" reads up before the window", func() bool { return verdicts(t, client, base, c) == "up" })
	}

	// Inside it: the PDU and everything its outlets feed read down, and each
	// load's alarm is shown as caused by the PDU's.
	time.Sleep(time.Until(open.Add(10 * time.Second)))
	for _, c := range append([]string{pdu}, loads...) {
		waitUntil(t, time.Until(open.Add(dur-2*time.Minute)), c+" reads down with the PDU's scripted problem", func() bool { return verdicts(t, client, base, c) == "down" })
	}
	waitWhy(t, time.Until(open.Add(dur-10*time.Second)), "every load's alarms caused by the PDU's", func() (bool, string) {
		got := alarms()
		if len(openAlarms(got, pdu, "reachability-lost")) == 0 {
			return false, "the PDU has no open reachability alarm"
		}
		for _, a := range openAlarms(got, pdu, "reachability-lost") {
			if a.Caused {
				return false, "the PDU's own alarm is caused: " + a.Instance
			}
		}
		for _, c := range loads {
			if ok, why := causedBy(got, c, "reachability-lost", func(r *rootRef) bool { return r.Component == pdu }); !ok {
				return false, why
			}
		}
		return true, ""
	})
	if v := verdicts(t, client, base, sw); v != "up" {
		t.Errorf("%s reads %s, and it is fed by none of the PDU's outlets", sw, v)
	}

	// After it: the PDU and its loads come back and every alarm clears.
	time.Sleep(time.Until(open.Add(dur + 10*time.Second)))
	for _, c := range append([]string{pdu}, loads...) {
		waitUntil(t, 5*time.Minute, c+" reads up after the window", func() bool { return verdicts(t, client, base, c) == "up" })
	}
	waitUntil(t, 5*time.Minute, "the PDU's alarms and its loads' to clear", func() bool {
		for _, a := range alarms() {
			if a.Rule == "reachability-lost" && (a.Component == pdu || contains(loads, a.Component)) {
				return false
			}
		}
		return true
	})
}
