package basaltlectern

import (
	"encoding/json"
	"math"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/sim/behave"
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

// The agent reports its own health, its version and how long ago it completed
// its heartbeat: a beat every interval since the computer booted, so the age
// climbs to the interval and starts over, read off the clock with no timer.
func TestTheAgentReportsItsHealthVersionAndHeartbeat(t *testing.T) {
	f := spectest.NewFake(Spec(), "basalt-lectern-l2")
	boot := f.Clock.Add(-10 * time.Minute)
	_ = f.Write(pathBootEpoch, boot.Unix())
	for _, tc := range []struct {
		after time.Duration
		want  float64
	}{{10*time.Minute + 12*time.Second, 12}, {10*time.Minute + 59*time.Second, 59}, {11 * time.Minute, 0}} {
		f.Clock = boot.Add(tc.after)
		doc := get(t, f, "GET /api/v1/agent")
		beat, _ := doc["heartbeat"].(map[string]any)
		if doc["status"] != "ok" || doc["version"] != "4.2.1" || beat["age_seconds"] != tc.want || beat["interval_seconds"] != 60.0 {
			t.Errorf("%s after boot: agent = %v, want ok, 4.2.1 and a heartbeat %v seconds old", tc.after, doc, tc.want)
		}
	}
}

// The system document carries the identity, the uptime and the load an
// operator watches a lectern PC for: processor, memory and disk.
func TestTheSystemDocumentReportsIdentityUptimeAndDisk(t *testing.T) {
	f := spectest.NewFake(Spec(), "basalt-lectern-l2")
	doc := get(t, f, "GET /api/v1/system")
	disk, _ := doc["disk"].(map[string]any)
	if doc["model"] != "Lectern L2" || doc["manufacturer"] != "Basalt" || disk["total_gb"] != 512.0 {
		t.Fatalf("system = %v", doc)
	}
	used, free := disk["used_percent"].(float64), disk["free_gb"].(float64)
	if want := 512 * (100 - used) / 100; used <= 0 || used >= 100 || math.Abs(free-want) > 0.05 {
		t.Errorf("disk: %v%% used and %v GB free of 512", used, free)
	}
}

// Someone is signed in while a class runs and nobody between classes; a
// sign-out from the agent or a reboot ends the session.
func TestTheSessionFollowsTheRoomsClass(t *testing.T) {
	f := spectest.NewFake(Spec(), "basalt-lectern-l2")
	tick := func(room calendar.RoomState) {
		for _, u := range f.Ticks(spec.TickContext{Room: room, Now: f.Clock, Rand: behave.NewSource("pc")}) {
			t.Fatalf("undeclared: %s", u)
		}
	}
	tick(calendar.RoomState{HasCalendar: true, CallActive: true, Attendees: 20})
	if doc := get(t, f, "GET /api/v1/session"); doc["state"] != "logged-in" || doc["user"] != "instructor" {
		t.Fatalf("in class: session = %v", doc)
	}
	route(t, "POST /api/v1/session/logoff").Handle(f, spec.HTTPRequest{})
	if doc := get(t, f, "GET /api/v1/session"); doc["state"] != "logged-out" || doc["user"] != "" {
		t.Fatalf("after a sign-out: session = %v", doc)
	}
	tick(calendar.RoomState{HasCalendar: true, CallActive: true, Attendees: 20})
	route(t, "POST /api/v1/system/reboot").Handle(f, spec.HTTPRequest{})
	if f.Read(pathSession) != "logged-out" || f.Read(pathBootEpoch) != f.Clock.Unix() {
		t.Fatalf("after a reboot: session %v epoch %v", f.Read(pathSession), f.Read(pathBootEpoch))
	}
	tick(calendar.RoomState{HasCalendar: true})
	if f.Read(pathSession) != "logged-out" {
		t.Fatalf("between classes: %v", f.Read(pathSession))
	}
}

// The fault a lectern computer suffers inside itself (#3220), declared as
// data: its management agent has stopped beating while its API still answers,
// so the heartbeat it reports is long past its interval, which a healthy agent
// never reads.
func TestAStaleAgentReportsAHeartbeatLongPastItsInterval(t *testing.T) {
	if got := spectest.FaultNames(Spec()); len(got) != 1 || got[0] != "agent-stale" {
		t.Fatalf("the computer declares %v, want agent-stale", got)
	}
	f := spectest.NewFake(Spec(), "basalt-lectern-l2")
	_ = f.Write(pathBootEpoch, f.Clock.Add(-2*time.Hour).Unix())
	age := func() float64 {
		beat, _ := get(t, f, "GET /api/v1/agent")["heartbeat"].(map[string]any)
		return beat["age_seconds"].(float64)
	}
	if got := age(); got >= heartbeatInterval {
		t.Fatalf("a healthy agent's heartbeat is %vs old, want under its interval", got)
	}
	if err := spectest.Plant(f, "agent-stale", ""); err != nil {
		t.Fatal(err)
	}
	if got := age(); got < 10*heartbeatInterval {
		t.Errorf("a stale agent's heartbeat is %vs old, want at least ten intervals", got)
	}
}
