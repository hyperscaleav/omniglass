//go:build labintegration

package lab

import (
	"context"
	"fmt"
	"net/url"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/lab/scenario"
	"github.com/hyperscaleav/omniglass/internal/labcheck"
	"github.com/hyperscaleav/omniglass/sim/world"
)

// A meeting platform that stops listing a component it still has (#3633): the
// platform's complete read of its component list leaves one out, so the
// component it is about gets one warning alarm from the shipped
// record-not-listed rule. When the platform lists it again the alarm clears
// with nobody touching it. The fault is the platform's own left-out route,
// fired through the lab as an operator would.
func TestIntegrationAPlatformThatStopsListingAComponentRaisesOneAlarm(t *testing.T) {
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
	var platform string
	for _, svc := range w.Services {
		if svc.Webhook && svc.Polled {
			platform = svc.Name
		}
	}
	var listed []world.Listing
	for _, l := range w.Listed(platform) {
		if scenario.PlatformManages(l.Type) {
			listed = append(listed, l)
		}
	}
	if platform == "" || len(listed) == 0 {
		t.Fatalf("the headquarters' world holds the platform %q listing %d components, want some", platform, len(listed))
	}
	target := listed[0]
	base, client := startCorporateLab(t, "presence", systems)

	var service, component struct {
		ID string `json:"id"`
	}
	if err := getJSON(ctx, client, base+"/api/v1/components/"+url.PathEscape(platform), &service); err != nil {
		t.Fatal(err)
	}
	if err := getJSON(ctx, client, base+"/api/v1/components/"+url.PathEscape(target.Name), &component); err != nil {
		t.Fatal(err)
	}
	notListed := func() int {
		alarms, err := openLabAlarms(ctx, client, base)
		if err != nil {
			return -1
		}
		n := 0
		for _, a := range alarms {
			if a.Rule == "record-not-listed" && a.ComponentID == component.ID {
				n++
			}
		}
		return n
	}
	leftOut := func(ids string) {
		t.Helper()
		body := fmt.Sprintf(`{"devices":%q}`, ids)
		if _, err := fireOnComponent(ctx, client, base, service.ID, labcheck.Fire{Surface: "http-api", Method: "POST", Path: "/api/devices/left-out", Body: body}); err != nil {
			t.Fatalf("firing the left-out fault: %v", err)
		}
	}

	// The platform lists everything, so nothing is raised yet. Wait for the
	// component's record to be reported before leaving it out: a record never
	// reported stays never reported and raises nothing.
	waitUntil(t, 8*time.Minute, "the platform to report the component's record as live", func() bool {
		var props struct {
			Properties []struct {
				Key      string `json:"key"`
				Instance string `json:"instance"`
				Value    any    `json:"value"`
			} `json:"properties"`
		}
		if err := getJSON(ctx, client, base+"/api/v1/components/"+url.PathEscape(target.Name)+"/properties", &props); err != nil {
			return false
		}
		for _, p := range props.Properties {
			if p.Key == "record-presence" && fmt.Sprint(p.Value) == "live" {
				return true
			}
		}
		return false
	})
	if n := notListed(); n != 0 {
		t.Fatalf("%s has %d record-not-listed alarms while the platform lists it, want none", target.Name, n)
	}

	leftOut(target.ID)
	waitUntil(t, 6*time.Minute, "the platform leaving the component out of its list to raise one alarm", func() bool { return notListed() == 1 })
	// A later poll leaves it out again; it stays one alarm.
	time.Sleep(90 * time.Second)
	if n := notListed(); n != 1 {
		t.Errorf("%s has %d record-not-listed alarms after more polls, want one", target.Name, n)
	}

	leftOut("")
	waitUntil(t, 6*time.Minute, "the platform listing the component again to clear the alarm", func() bool { return notListed() == 0 })
}
