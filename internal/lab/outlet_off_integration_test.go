//go:build labintegration

package lab

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/lab/scenario"
)

// An outlet switched off on a real corporate lab (#4175). Outlet 1 of a rack's
// PDU feeds the display, the video bar and the codec: switching it off raises
// one outlet-off alarm on the PDU, and each of their alarms is shown as caused
// by it. Outlet 2's processors stay up. Switching it on clears them all. A
// power cycle of the amplifier, the one component on outlet 3, raises no outlet
// alarm.
func TestIntegrationCorporateAnOutletSwitchedOffGroupsWhatItFeeds(t *testing.T) {
	ctx := context.Background()
	const systems = 20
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
		t.Fatal("the headquarters' world holds no conference system with a rack")
	}
	name := func(slot string) string { return scenario.ComponentName(system, slot, 1) }
	pdu, amp := name("power"), name("amplifier")
	fed := []string{name("main-display"), name("video-bar"), name("codec")}
	others := []string{name("dsp"), name("control-system"), amp}

	base, client := startCorporateLab(t, "outletoff", systems)
	outlet := func(n int, state string) {
		t.Helper()
		body := `{"command_type":"set-outlet","params":{"outlet":` + strconv.Itoa(n) + `,"state":"` + state + `"}}`
		issue(t, client, base, pdu, body)
	}
	alarms := func() []causedAlarm {
		got, err := openCausedAlarms(ctx, client, base)
		if err != nil {
			t.Logf("reading the alarms: %v", err)
			return nil
		}
		return got
	}
	for _, c := range append(append([]string{pdu}, fed...), others...) {
		waitUntil(t, 8*time.Minute, c+" reads up", func() bool { return verdicts(t, client, base, c) == "up" })
	}

	outlet(1, "off")
	waitWhy(t, 6*time.Minute, "outlet 1's alarm, with the three on it caused by it", func() (bool, string) {
		got := alarms()
		root := openAlarm(got, pdu, "outlet-off", "1")
		if root == nil {
			return false, "no outlet-off alarm about outlet 1"
		}
		for _, c := range fed {
			if ok, why := causedBy(got, c, "reachability-lost", func(r *rootRef) bool { return r.ID == root.ID }); !ok {
				return false, why
			}
		}
		return true, ""
	})
	for _, c := range others {
		if v := verdicts(t, client, base, c); v != "up" {
			t.Errorf("%s reads %s, and it is not on outlet 1", c, v)
		}
	}
	outlet(1, "on")
	waitUntil(t, 8*time.Minute, "the outlet's alarm and the three to clear", func() bool {
		got := alarms()
		for _, c := range fed {
			if openAlarm(got, c, "reachability-lost", "") != nil {
				return false
			}
		}
		return openAlarm(got, pdu, "outlet-off", "") == nil
	})

	issue(t, client, base, amp, `{"command_type":"power-cycle"}`)
	for until := time.Now().Add(2 * time.Minute); time.Now().Before(until); time.Sleep(5 * time.Second) {
		if a := openAlarm(alarms(), pdu, "outlet-off", ""); a != nil {
			t.Fatalf("a power cycle of %s raised outlet-off about outlet %s", amp, a.Instance)
		}
	}
}

// issue sends a command to a component.
func issue(t *testing.T, c *http.Client, base, component, body string) {
	t.Helper()
	resp, err := c.Post(base+"/api/v1/components/"+url.PathEscape(component)+"/commands:issue", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("issue %s on %s: %s", body, component, resp.Status)
	}
}
