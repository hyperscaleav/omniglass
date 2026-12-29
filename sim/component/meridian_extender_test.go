package component

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/sim/calendar"
	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/spec/spectest"
)

// extender is the Meridian extender as its profile gives it
// (meridian-extender.yaml).
func extender(t *testing.T) spec.Spec { return profileOf(t, "meridian-extender") }

const (
	pathLink      = "status.extender.link"
	pathSignal    = "status.extender.signal"
	pathBootEpoch = "status.device.boot_epoch"
)

func TestTheExtenderIsAProductThatReportsItself(t *testing.T) {
	cat, err := spec.NewCatalog(extender(t))
	if err != nil {
		t.Fatal(err)
	}
	res, ok := cat.ForProduct("meridian-xl-1")
	if !ok || res.Definition.ID() != "meridian-extender" {
		t.Fatalf("it resolves to %+v, want the meridian-extender profile", res.Definition)
	}
	if res.Identity.Model != "XL-1" || res.Identity.ComponentType != "av-extender" || res.Identity.Summary != "Meridian XL-1, AV extender" {
		t.Errorf("identity = %+v", res.Identity)
	}
	var status map[string]map[string]any
	body := ask(t, spectest.NewFake(extender(t), "meridian-xl-1"), "GET /api/status", nil).Body.([]byte)
	if err := json.Unmarshal(body, &status); err != nil || status["device"]["model"] != "XL-1" || status["device"]["firmware"] != "3.2.0" {
		t.Errorf("status = %s (%v)", body, err)
	}
}

func TestTheExtendersUptimeIsWholeWhateverIsHeld(t *testing.T) {
	f := spectest.NewFake(extender(t), "meridian-xl-1")
	_ = f.Write("status.device.uptime", 61.5)
	var status map[string]map[string]any
	body := ask(t, f, "GET /api/status", nil).Body.([]byte)
	if err := json.Unmarshal(body, &status); err != nil || status["device"]["uptime"] != 61.0 {
		t.Errorf("status = %s (%v)", body, err)
	}
}

// An extender has no route: its API is a status and a reboot, and the
// reboot retrains a link a scenario pulled.
func TestAnExtenderTakesNoRouteAndARebootRetrainsTheLink(t *testing.T) {
	for _, r := range extender(t).HTTP {
		if strings.Contains(r.Match, "route") {
			t.Fatalf("an extender serves %s", r.Match)
		}
	}
	f := spectest.NewFake(extender(t), "meridian-xl-1")
	_ = f.Write(pathLink, "down")
	for _, r := range extender(t).HTTP {
		if r.Match == "POST /api/admin/reboot" {
			r.Handle(f, spec.HTTPRequest{})
		}
	}
	if f.Read(pathLink) != "up" || f.Read(pathBootEpoch) != f.Clock.Unix() {
		t.Fatalf("after a reboot: link %v, epoch %v", f.Read(pathLink), f.Read(pathBootEpoch))
	}
}

// The signal is the meeting's: present while a meeting someone attends is held,
// absent otherwise, and a room with no calendar keeps it. The link is the
// cable's, and no tick touches it.
func TestTheSignalFollowsTheMeetingAndTheLinkIsLeftAlone(t *testing.T) {
	f := spectest.NewFake(extender(t), "meridian-xl-1")
	tick := extender(t).Ticks[0]
	_ = f.Write(pathLink, "down")
	step := func(room calendar.RoomState) {
		for _, ch := range tick.Run(f, spec.TickContext{Room: room}) {
			if ch.Path == pathLink {
				t.Fatalf("a tick wrote the link")
			}
			_ = f.Write(ch.Path, ch.Value)
		}
	}
	step(calendar.RoomState{HasCalendar: true, CallActive: true})
	if f.Read(pathSignal) != "present" {
		t.Fatalf("in a meeting: %v", f.Read(pathSignal))
	}
	step(calendar.RoomState{HasCalendar: true})
	if f.Read(pathSignal) != "absent" {
		t.Fatalf("between meetings: %v", f.Read(pathSignal))
	}
	step(spectest.IdleRoom())
	if f.Read(pathSignal) != "absent" || f.Read(pathLink) != "down" {
		t.Fatalf("no calendar: signal %v link %v, want both as they were", f.Read(pathSignal), f.Read(pathLink))
	}
}
