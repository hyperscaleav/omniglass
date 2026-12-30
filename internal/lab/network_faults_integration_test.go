//go:build labintegration

package lab

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/lab/scenario"
)

// rootRef is the alarm another is shown as caused by.
type rootRef struct {
	ID        string `json:"id"`
	Component string `json:"component"`
}

// causedAlarm is an open alarm as the queue shows its cause (#3807).
type causedAlarm struct {
	ID        string   `json:"id"`
	Component string   `json:"component"`
	Rule      string   `json:"raised_by_rule"`
	Instance  string   `json:"instance"`
	Caused    bool     `json:"caused"`
	Root      *rootRef `json:"root_alarm"`
}

func openCausedAlarms(ctx context.Context, c *http.Client, base string) ([]causedAlarm, error) {
	var out struct {
		Alarms []causedAlarm `json:"alarms"`
	}
	err := getJSON(ctx, c, base+"/api/v1/alarms?limit=500", &out)
	return out.Alarms, err
}

// openAlarms is every open alarm of a rule on a component: a component with
// several endpoints has one reachability alarm for each.
func openAlarms(alarms []causedAlarm, component, rule string) []causedAlarm {
	var out []causedAlarm
	for _, a := range alarms {
		if a.Component == component && a.Rule == rule {
			out = append(out, a)
		}
	}
	return out
}

// causedBy says the component has open alarms of the rule and every one is
// shown as caused by an alarm for which isRoot says yes; why says what is
// missing when not.
func causedBy(alarms []causedAlarm, component, rule string, isRoot func(*rootRef) bool) (ok bool, why string) {
	got := openAlarms(alarms, component, rule)
	if len(got) == 0 {
		return false, component + " has no open " + rule + " alarm"
	}
	for _, a := range got {
		if !a.Caused || a.Root == nil || !isRoot(a.Root) {
			return false, fmt.Sprintf("%s's %s alarm %s has caused=%v root=%+v", component, rule, a.Instance, a.Caused, a.Root)
		}
	}
	return true, ""
}

// waitWhy is waitUntil that says what it was still missing when time ran out.
func waitWhy(t *testing.T, within time.Duration, what string, cond func() (bool, string)) {
	t.Helper()
	var why string
	waitUntil(t, within, what, func() bool {
		var ok bool
		ok, why = cond()
		if !ok {
			t.Logf("still waiting for %s: %s", what, why)
		}
		return ok
	})
}

// openAlarm is the open alarm of a rule on a component (and, when instance is
// set, on that instance), nil when there is none.
func openAlarm(alarms []causedAlarm, component, rule, instance string) *causedAlarm {
	for i, a := range alarms {
		if a.Component == component && a.Rule == rule && (instance == "" || a.Instance == instance) {
			return &alarms[i]
		}
	}
	return nil
}

// A cable pulled out of one switch port, and a PDU that loses its mains
// (#3807), as the lab shows them. On a real corporate lab: the seed has
// linked each switch port to the component the simulator plugs into it, so
// pulling ge2 drops that port's link and darkens its camera alone, the switch
// raises port-link-down for ge2 and for no other port, and the camera's own
// alarm is shown as caused by the port's. Putting the cable back clears both.
// A PDU losing its mains goes dark with every component on its outlets, and
// each of their alarms, and each switch port that goes dark with one, is shown as
// caused by the PDU's, however often it happens (#4166).
func TestIntegrationCorporateCableAndMainsFaultsGroupTheirAlarms(t *testing.T) {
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
		t.Fatal("the headquarters' world holds no conference room with a rack")
	}
	name := func(slot string) string { return scenario.ComponentName(system, slot, 1) }
	sw, pdu := name("network-switch"), name("power")
	// The simulator's own wiring (gantrypoe.Peers): ge2 holds the camera, and
	// the touch panel, the scheduling panel and the people counter sit on
	// ge4, ge5 and ge6, each a different port.
	camera := name("camera")
	bystanders := []string{name("video-bar"), name("touch-control"), name("scheduling-panel"), name("people-counter")}
	loads := []string{name("main-display"), name("video-bar"), name("codec"), name("dsp"), name("control-system"), name("amplifier")}

	base, client := startCorporateLab(t, "cablemains", systems)
	api := base + "/api/v1"
	plant := func(component, body string) {
		t.Helper()
		put(t, client, api+"/components/"+url.PathEscape(component)+"/impairment", body)
	}
	alarms := func() []causedAlarm {
		got, err := openCausedAlarms(ctx, client, base)
		if err != nil {
			t.Logf("reading the alarms: %v", err)
			return nil
		}
		return got
	}
	everyoneUp := append(append([]string{sw, pdu, camera}, bystanders...), loads...)
	for _, c := range everyoneUp {
		waitUntil(t, 8*time.Minute, c+" reads up", func() bool { return verdicts(t, client, base, c) == "up" })
	}
	waitUntil(t, 3*time.Minute, "no port or reachability alarm on the rack", func() bool {
		for _, a := range alarms() {
			if (a.Rule == "port-link-down" || a.Rule == "reachability-lost") && strings.HasPrefix(a.Component, system+"-") {
				return false
			}
		}
		return true
	})

	t.Run("a pulled cable", func(t *testing.T) {
		plant(sw, `{"faults":[{"name":"cable-pulled-ge2"}]}`)
		waitUntil(t, 5*time.Minute, camera+" reads down with its cable pulled", func() bool { return verdicts(t, client, base, camera) == "down" })
		waitWhy(t, 5*time.Minute, "port-link-down on ge2 and the camera's alarms caused by it", func() (bool, string) {
			got := alarms()
			port := openAlarm(got, sw, "port-link-down", "ge2")
			if port == nil {
				return false, "no port-link-down alarm on ge2"
			}
			return causedBy(got, camera, "reachability-lost", func(r *rootRef) bool {
				return r.ID == port.ID
			})
		})
		// Nothing else on the switch lost its link or its answer.
		for _, a := range alarms() {
			if a.Component == sw && a.Rule == "port-link-down" && a.Instance != "ge2" {
				t.Errorf("port-link-down on %s, with only ge2's cable pulled", a.Instance)
			}
		}
		for _, c := range append([]string{sw}, bystanders...) {
			if v := verdicts(t, client, base, c); v != "up" {
				t.Errorf("%s reads %s with only the camera's cable pulled", c, v)
			}
		}

		plant(sw, `{}`)
		waitUntil(t, 5*time.Minute, camera+" reads up with its cable put back", func() bool { return verdicts(t, client, base, camera) == "up" })
		waitUntil(t, 5*time.Minute, "the port's alarm and the camera's to clear", func() bool {
			got := alarms()
			return openAlarm(got, sw, "port-link-down", "") == nil && openAlarm(got, camera, "reachability-lost", "") == nil
		})
	})

	t.Run("PoE cut on one port", func(t *testing.T) {
		plant(sw, `{"faults":[{"name":"poe-off-ge2"}]}`)
		waitUntil(t, 5*time.Minute, camera+" reads down with its PoE cut", func() bool { return verdicts(t, client, base, camera) == "down" })
		waitWhy(t, 5*time.Minute, "port-link-down on ge2 and the camera's alarms caused by it", func() (bool, string) {
			got := alarms()
			port := openAlarm(got, sw, "port-link-down", "ge2")
			if port == nil {
				return false, "no port-link-down alarm on ge2"
			}
			return causedBy(got, camera, "reachability-lost", func(r *rootRef) bool { return r.ID == port.ID })
		})
		for _, a := range alarms() {
			if a.Component == sw && a.Rule == "port-link-down" && a.Instance != "ge2" {
				t.Errorf("port-link-down on %s, with only ge2's PoE cut", a.Instance)
			}
		}
		for _, c := range append([]string{sw}, bystanders...) {
			if v := verdicts(t, client, base, c); v != "up" {
				t.Errorf("%s reads %s with only the camera's PoE cut", c, v)
			}
		}
		plant(sw, `{}`)
		waitUntil(t, 5*time.Minute, camera+" reads up with its PoE back", func() bool { return verdicts(t, client, base, camera) == "up" })
		waitUntil(t, 5*time.Minute, "the port's alarm and the camera's to clear", func() bool {
			got := alarms()
			return openAlarm(got, sw, "port-link-down", "") == nil && openAlarm(got, camera, "reachability-lost", "") == nil
		})
	})

	t.Run("a dark switch", func(t *testing.T) {
		// The switch powers the bar, camera, touch panel, scheduling panel and
		// people counter over PoE; the codec and the control system only lose
		// their network, which a dark switch does not make them go dark for.
		powered := []string{camera, name("video-bar"), name("touch-control"), name("scheduling-panel"), name("people-counter")}
		plant(sw, `{"unplugged":true}`)
		for _, c := range append([]string{sw}, powered...) {
			waitUntil(t, 5*time.Minute, c+" reads down with the switch dark", func() bool { return verdicts(t, client, base, c) == "down" })
		}
		waitWhy(t, 5*time.Minute, "every PoE device's alarms caused by the switch's", func() (bool, string) {
			got := alarms()
			if len(openAlarms(got, sw, "reachability-lost")) == 0 {
				return false, "the switch has no open reachability alarm"
			}
			for _, c := range powered {
				ok, why := causedBy(got, c, "reachability-lost", func(r *rootRef) bool { return r.Component == sw })
				if !ok {
					return false, why
				}
			}
			return true, ""
		})
		for _, c := range []string{name("codec"), name("control-system")} {
			if v := verdicts(t, client, base, c); v != "up" {
				t.Errorf("%s reads %s, and the switch does not power it over PoE", c, v)
			}
		}
		plant(sw, `{}`)
		for _, c := range append([]string{sw}, powered...) {
			waitUntil(t, 5*time.Minute, c+" reads up with the switch back", func() bool { return verdicts(t, client, base, c) == "up" })
		}
		waitUntil(t, 5*time.Minute, "the switch's alarms and its devices' to clear", func() bool {
			for _, a := range alarms() {
				if a.Rule == "reachability-lost" && (a.Component == sw || contains(powered, a.Component)) {
					return false
				}
			}
			return true
		})
	})

	// The switch is fed from elsewhere and stays up, so each of its ports facing
	// a dark load loses its link too. All of it is one outage, the PDU's,
	// whichever alarm opens first: the polls race, so each time is another order.
	for try := range 3 {
		t.Run(fmt.Sprintf("a PDU that loses its mains, time %d", try+1), func(t *testing.T) {
			plant(pdu, `{"faults":[{"name":"mains-lost"}]}`)
			for _, c := range append([]string{pdu}, loads...) {
				waitUntil(t, 5*time.Minute, c+" reads down with the PDU's mains lost", func() bool { return verdicts(t, client, base, c) == "down" })
			}
			waitWhy(t, 5*time.Minute, "every load's alarms and every dark port caused by the PDU's", func() (bool, string) {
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
					ok, why := causedBy(got, c, "reachability-lost", func(r *rootRef) bool {
						return r.Component == pdu
					})
					if !ok {
						return false, why
					}
				}
				ports := openAlarms(got, sw, "port-link-down")
				if len(ports) < 2 {
					return false, fmt.Sprintf("%d ports of the switch are dark, want one for each load plugged into it", len(ports))
				}
				for _, a := range ports {
					if !a.Caused || a.Root == nil || a.Root.Component != pdu {
						return false, fmt.Sprintf("port-link-down on %s is not caused by the PDU: %+v", a.Instance, a.Root)
					}
				}
				var under []string
				for _, a := range got {
					if a.Root != nil && a.Root.Component == pdu {
						under = append(under, a.Component+" "+a.Rule+" "+a.Instance)
					}
				}
				slices.Sort(under)
				t.Logf("under the PDU: %s", strings.Join(under, ", "))
				return true, ""
			})
			for _, c := range []string{sw, camera} {
				if v := verdicts(t, client, base, c); v != "up" {
					t.Errorf("%s reads %s, and it is fed by none of the PDU's outlets", c, v)
				}
			}
			plant(pdu, `{}`)
			for _, c := range append([]string{pdu}, loads...) {
				waitUntil(t, 5*time.Minute, c+" reads up with the mains back", func() bool { return verdicts(t, client, base, c) == "up" })
			}
			waitUntil(t, 5*time.Minute, "the PDU's alarms and the ports' to clear", func() bool {
				got := alarms()
				for _, a := range got {
					if a.Rule == "reachability-lost" && (a.Component == pdu || contains(loads, a.Component)) {
						return false
					}
				}
				return len(openAlarms(got, sw, "port-link-down")) == 0
			})
		})
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
