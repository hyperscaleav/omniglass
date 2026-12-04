package lyraassist

import (
	"encoding/json"
	"testing"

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

func transmitter(t *testing.T, f *spectest.Fake) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(route(t, "GET /api/transmitter").Handle(f, spec.HTTPRequest{}).Body.([]byte), &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

// The transmitter document names its power, the channel its listeners tune
// to, its band and the level of the program audio it carries; the channel
// takes one of the band's seventeen and refuses any other.
func TestTheTransmitterReportsPowerChannelAndLevel(t *testing.T) {
	f := spectest.NewFake(Spec(), "lyra-assist-t1")
	doc := transmitter(t, f)
	if doc["power"] != "on" || doc["channel"] != "7" || doc["band"] != "72-76 MHz" {
		t.Fatalf("transmitter = %v", doc)
	}
	if _, ok := doc["input_level_dbfs"].(float64); !ok {
		t.Errorf("input level = %v, want a number", doc["input_level_dbfs"])
	}
	ch := route(t, "POST /api/transmitter/channel")
	if res := ch.Handle(f, spec.HTTPRequest{Body: map[string]any{"channel": "17"}}); res.Status >= 400 || transmitter(t, f)["channel"] != "17" {
		t.Errorf("channel 17: %d, now %v", res.Status, transmitter(t, f)["channel"])
	}
	if res := ch.Handle(f, spec.HTTPRequest{Body: map[string]any{"channel": "18"}}); res.Status != 400 {
		t.Errorf("channel 18 answers %d, want 400", res.Status)
	}
}

// The level rides the program audio while a class someone attends runs and
// sits at the noise floor otherwise, and at the floor whatever the room does
// while the transmitter is in standby.
func TestTheLevelRidesTheClassAndRestsInStandby(t *testing.T) {
	f := spectest.NewFake(Spec(), "lyra-assist-t1")
	src := behave.NewSource("als")
	class := calendar.RoomState{HasCalendar: true, CallActive: true, Attendees: 80}
	level := func(room calendar.RoomState) float64 {
		f.Ticks(spec.TickContext{Room: room, Now: f.Clock, Rand: src})
		return f.Read(pathLevel).(float64)
	}
	if got := level(class); got < program.Speech.Lo || got > program.Speech.Hi {
		t.Errorf("in class: %v, want inside %v..%v", got, program.Speech.Lo, program.Speech.Hi)
	}
	if got := level(calendar.RoomState{HasCalendar: true}); got > program.FloorBand.Hi {
		t.Errorf("between classes: %v, want the floor", got)
	}
	_ = f.Write(pathPower, "standby")
	if got := level(class); got > program.FloorBand.Hi {
		t.Errorf("in standby during a class: %v, want the floor", got)
	}
}

// In standby the level rests at the floor even in a room with no calendar,
// where an open transmitter walks on its own.
func TestStandbyRestsAtTheFloorWithNoCalendar(t *testing.T) {
	f := spectest.NewFake(Spec(), "lyra-assist-t1")
	src := behave.NewSource("als-off")
	_ = f.Write(pathPower, "standby")
	for i := 0; i < 30; i++ {
		f.Ticks(spec.TickContext{Room: spectest.IdleRoom(), Now: f.Clock, Rand: src})
		if got := f.Read(pathLevel).(float64); got > program.FloorBand.Hi || got < program.FloorBand.Lo {
			t.Fatalf("tick %d in standby with no calendar: %v, want the floor", i, got)
		}
	}
}
