package kestrelfolio

import (
	"encoding/json"
	"testing"

	"github.com/hyperscaleav/omniglass/sim/calendar"
	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/spec/spectest"
)

func TestFamilyConforms(t *testing.T) { spectest.Conform(t, Spec()) }

func route(t *testing.T, match string) spec.HTTPRoute {
	t.Helper()
	for _, r := range Spec().HTTP {
		if r.Match == match {
			return r
		}
	}
	t.Fatalf("no route %s", match)
	return spec.HTTPRoute{}
}

func get(t *testing.T, f *spectest.Fake, match string) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(route(t, match).Handle(f, spec.HTTPRequest{}).Body.([]byte), &doc); err != nil {
		t.Fatalf("%s: %v", match, err)
	}
	return doc
}

// The camera document names what an operator watches a document camera for:
// its power, its lamp, its magnification and freeze, the input it shows and the
// resolution it sends.
func TestTheCameraDocumentReportsPowerLampMagnificationFreezeAndInput(t *testing.T) {
	f := spectest.NewFake(Spec(), "kestrel-folio-d4")
	doc := get(t, f, "GET /api/camera")
	for k, want := range map[string]any{"power": "on", "lamp": "on", "magnification": 1.0, "freeze": "live", "input": "camera", "resolution": "1920x1080"} {
		if doc[k] != want {
			t.Errorf("%s = %v, want %v (document %v)", k, doc[k], want, doc)
		}
	}
	sys := get(t, f, "GET /api/system")
	if sys["model"] != "Folio D4" || sys["manufacturer"] != "Kestrel" {
		t.Errorf("system = %v", sys)
	}
}

// Each control sets what it names and refuses a value outside its list.
func TestTheControlsSetLampFreezeInputAndMagnification(t *testing.T) {
	f := spectest.NewFake(Spec(), "kestrel-folio-d4")
	for match, body := range map[string]map[string]any{
		"POST /api/camera/lamp":          {"lamp": "off"},
		"POST /api/camera/freeze":        {"freeze": "frozen"},
		"POST /api/camera/input":         {"input": "hdmi1"},
		"POST /api/camera/magnification": {"magnification": 3.5},
		"POST /api/power":                {"power": "standby"},
	} {
		if res := route(t, match).Handle(f, spec.HTTPRequest{Body: body}); res.Status >= 400 {
			t.Fatalf("%s %v: %d", match, body, res.Status)
		}
	}
	doc := get(t, f, "GET /api/camera")
	for k, want := range map[string]any{"lamp": "off", "freeze": "frozen", "input": "hdmi1", "magnification": 3.5, "power": "standby"} {
		if doc[k] != want {
			t.Errorf("%s = %v, want %v", k, doc[k], want)
		}
	}
	if res := route(t, "POST /api/camera/magnification").Handle(f, spec.HTTPRequest{Body: map[string]any{"magnification": "far"}}); res.Status != 400 {
		t.Errorf("a magnification that is not a number answers %d, want 400", res.Status)
	}
}

// The camera wakes for the room's class with its lamp lit on its own lens,
// and sleeps with its lamp out once the class is over; a room with no
// calendar leaves it as it was.
func TestTheCameraFollowsTheRoomsClass(t *testing.T) {
	f := spectest.NewFake(Spec(), "kestrel-folio-d4")
	_ = f.Write(pathPower, "standby")
	_ = f.Write(pathLamp, "off")
	_ = f.Write(pathInput, "hdmi1")
	f.Ticks(spec.TickContext{Room: spectest.IdleRoom(), Now: f.Clock})
	if f.Read(pathPower) != "standby" || f.Read(pathLamp) != "off" {
		t.Fatalf("no calendar: power %v lamp %v, want both kept", f.Read(pathPower), f.Read(pathLamp))
	}
	class := calendar.RoomState{HasCalendar: true, Scheduled: true, CallActive: true, Attendees: 30, Occupancy: calendar.PhaseInMeeting, UseUntil: f.Clock.Unix() + 600}
	f.Ticks(spec.TickContext{Room: class, Now: f.Clock})
	if f.Read(pathPower) != "on" || f.Read(pathLamp) != "on" || f.Read(pathInput) != "camera" {
		t.Fatalf("in class: power %v lamp %v input %v, want on, on, camera", f.Read(pathPower), f.Read(pathLamp), f.Read(pathInput))
	}
	after := calendar.RoomState{HasCalendar: true, Scheduled: true}
	f.Clock = f.Clock.Add(3600e9)
	f.Ticks(spec.TickContext{Room: after, Now: f.Clock})
	if f.Read(pathPower) != "standby" || f.Read(pathLamp) != "off" {
		t.Fatalf("after class: power %v lamp %v, want standby and off", f.Read(pathPower), f.Read(pathLamp))
	}
}

// A reboot clears the uptime and restores the camera's own defaults.
func TestARebootRestoresTheDefaults(t *testing.T) {
	f := spectest.NewFake(Spec(), "kestrel-folio-d4")
	_ = f.Write(pathFreeze, "frozen")
	_ = f.Write(pathMag, 4.0)
	route(t, "POST /api/admin/reboot").Handle(f, spec.HTTPRequest{})
	if f.Read(pathFreeze) != "live" || f.Read(pathBootEpoch) != f.Clock.Unix() {
		t.Errorf("after a reboot: freeze %v epoch %v", f.Read(pathFreeze), f.Read(pathBootEpoch))
	}
}

// An operator's standby puts the lamp out and a wake lights it again, so a
// sleeping camera never reports a lit lamp.
func TestStandbyPutsTheLampOut(t *testing.T) {
	f := spectest.NewFake(Spec(), "kestrel-folio-d4")
	power := route(t, "POST /api/power")
	power.Handle(f, spec.HTTPRequest{Body: map[string]any{"power": "standby"}})
	if doc := get(t, f, "GET /api/camera"); doc["power"] != "standby" || doc["lamp"] != "off" {
		t.Fatalf("after standby: %v", doc)
	}
	f.Ticks(spec.TickContext{Room: calendar.RoomState{HasCalendar: true, Scheduled: true}, Now: f.Clock})
	if f.Read(pathLamp) != "off" {
		t.Fatalf("a tick after standby relit the lamp: %v", f.Read(pathLamp))
	}
	power.Handle(f, spec.HTTPRequest{Body: map[string]any{"power": "on"}})
	if doc := get(t, f, "GET /api/camera"); doc["lamp"] != "on" {
		t.Fatalf("after waking: %v", doc)
	}
}

// The fault a document camera suffers inside itself (#3220), declared as data:
// its stage lamp burnt out, so the camera reports the lamp failed on the camera
// route its shipped driver polls, and lifting the fault lights it again.
func TestALampOutReadsFailedOnTheCameraRoute(t *testing.T) {
	if got := spectest.FaultNames(Spec()); len(got) != 1 || got[0] != "lamp-out" {
		t.Fatalf("the camera declares %v, want lamp-out", got)
	}
	f := spectest.NewFake(Spec(), "kestrel-folio-d4")
	if doc := get(t, f, "GET /api/camera"); doc["lamp"] != "on" || doc["power"] != "on" {
		t.Fatalf("at rest the camera reads %v, want on with its lamp lit", doc)
	}
	if err := spectest.Plant(f, "lamp-out", ""); err != nil {
		t.Fatal(err)
	}
	if doc := get(t, f, "GET /api/camera"); doc["lamp"] != "failed" || doc["power"] != "on" {
		t.Errorf("with its lamp out the camera reads %v, want on with its lamp failed", doc)
	}
}
