package newtroncore

import (
	"fmt"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/sim/behave"
	"github.com/hyperscaleav/omniglass/sim/calendar"
	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/spec/spectest"
)

func TestFamilyConforms(t *testing.T) { spectest.Conform(t, Spec()) }

// The model table is the line: each row a product that reports itself, the
// catalog and the row agreeing.
func TestEveryRowIsAProductThatReportsItself(t *testing.T) {
	cat, err := spec.NewCatalog(Spec())
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range Rows {
		res, ok := cat.ForProduct(r.Product)
		if !ok || res.Definition.ID() != Name {
			t.Fatalf("%s resolves to %+v, want the %s family", r.Product, res.Definition, Name)
		}
		if res.Identity.Model != r.Model || res.Identity.Manufacturer != "Newtron" || res.Identity.ComponentType != "control-processor" || res.Identity.Summary != r.Summary() {
			t.Errorf("%s: identity = %+v", r.Product, res.Identity)
		}
		f := spectest.NewFake(Spec(), r.Product)
		if spec.String(f, pathProgram) != running || spec.String(f, pathPorts) != r.Ports || spec.Int(f, pathPanels) != r.Panels || spec.String(f, pathFirmware) != r.Firmware {
			t.Errorf("%s: state does not carry its row", r.Product)
		}
	}
}

const pathFirmware = "configuration.firmware.version"

func ask(t *testing.T, f *spectest.Fake, line string) string {
	t.Helper()
	for _, c := range surfaceOf(f).Commanders {
		if r, ok := c.Handle(line); ok {
			for _, ch := range r.Changes {
				_ = f.Write(ch.Path, ch.Value)
			}
			return r.Text
		}
	}
	return "-ERR " + line
}

// The processor answers the panel's room, and its own program, ports, panels,
// room power, temperature and macro, each as the NVP driver reads them.
func TestTheProcessorAnswersItsOwnLinesBesideThePanelsRoom(t *testing.T) {
	f := spectest.NewFake(Spec(), "newtron-core-3")
	for _, tc := range [][2]string{
		{"GET INPUT", "INPUT hdmi1"}, {"GET SCENE", "SCENE idle"}, {"GET PROGRAM", "PROGRAM running"},
		{"GET PORTS", "PORTS com1=connected com2=connected ir1=idle relay1=open"}, {"GET PANELS", "PANELS 3"},
		{"GET ROOMPOWER", "ROOMPOWER standby"}, {"GET ROUTES", "ROUTES out1=hdmi1 out2=hdmi1 out3=hdmi1 out4=hdmi1"}, {"GET ROOMTEMP", "ROOMTEMP 21.5"}, {"GET MACRO", "MACRO none 0"},
		{"SET PROGRAM stopped", "PROGRAM stopped"}, {"SET INPUT dp1", "INPUT dp1"}, {"SET SCENE vc", "SCENE vc"},
	} {
		if got := ask(t, f, tc[0]); got != tc[1] {
			t.Errorf("%s = %q, want %q", tc[0], got, tc[1])
		}
	}
	if got := ask(t, f, "GET PROGRAM"); got != "PROGRAM stopped" {
		t.Errorf("the program after the stop reads %q", got)
	}
	for _, line := range []string{"SET PROGRAM paused", "SET PROGRAM", "get program", "GET BOOKING"} {
		if got := ask(t, f, line); got != "-ERR "+line {
			t.Errorf("%q = %q, want it refused as no command", line, got)
		}
	}
}

// A processor lists its own lines after the panel's, the order a shell's help
// names them in, and subscribes to the program beside the panel's subjects.
func TestTheProcessorListsAndPublishesWhatItAnswers(t *testing.T) {
	f := spectest.NewFake(Spec(), "newtron-core-3")
	sf := surfaceOf(f)
	var lines []string
	for _, c := range sf.Commanders {
		lines = append(lines, c.Commands()...)
	}
	if len(lines) != 25 || lines[0] != "GET INPUT" || lines[14] != "GET PROGRAM" || lines[len(lines)-1] != "UNSUBSCRIBE PROGRAM" {
		t.Fatalf("help lists %d lines, from %q to %q", len(lines), lines[0], lines[len(lines)-1])
	}
	var subjects []string
	for _, s := range sf.Subjects["nvp"] {
		subjects = append(subjects, s.Match)
	}
	if fmt.Sprint(subjects) != "[status.control.program status.video.input status.diagnostics.log status.room.scene]" {
		t.Errorf("subjects = %v", subjects)
	}
	for _, s := range sf.Subjects["nvp"] {
		if s.Path == pathProgram && s.Push("stopped") != "EVT PROGRAM stopped" {
			t.Errorf("a program change is pushed as %q", s.Push("stopped"))
		}
	}
}

func run(f *spectest.Fake, tick spec.Tick, room calendar.RoomState, now time.Time) {
	for _, ch := range tick.Run(f, spec.TickContext{Room: room, Now: now, Rand: behave.NewSource(f.ID)}) {
		_ = f.Write(ch.Path, ch.Value)
	}
}

func tickNamed(t *testing.T, name string) spec.Tick {
	t.Helper()
	for _, tk := range Spec().Ticks {
		if tk.Name == name {
			return tk
		}
	}
	t.Fatalf("no tick %s", name)
	return spec.Tick{}
}

// The room starts for a meeting and ends after it: the macro that ran as it
// went on or to standby is held beside the second it ran, and a room with no
// calendar runs none and sits at its setpoint.
func TestTheMeetingStartsAndEndsTheRoom(t *testing.T) {
	cal := calendar.New(24, func(calendar.Room) (calendar.Knobs, bool) {
		return calendar.Knobs{BookingRate: 0.5, SlotMix: map[int]float64{15: 1, 30: 2, 60: 2}, NoShowRate: 0.2, EndEarlyRate: 0.2, EndLateRate: 0.15,
			Attendance: calendar.Range{Min: 2, Max: 6}, WalkInRate: 0.25, Hours: calendar.Hours{Start: 8, End: 14}}, true
	})
	room := calendar.Room{Site: "hq", Building: "tower", Room: "tower-1-01"}
	day := time.Date(2026, 11, 3, 0, 0, 0, 0, time.UTC)

	f := spectest.NewFake(Spec(), "newtron-core-3")
	meeting, climate := tickNamed(t, "room_meeting"), tickNamed(t, "room_climate")
	var starts, ends int
	var warmest float64
	for at := day.Add(7 * time.Hour); at.Before(day.Add(15 * time.Hour)); at = at.Add(30 * time.Second) {
		before := spec.String(f, pathMacro) + spec.String(f, pathMacroAt)
		rs := cal.StateAt(room, at)
		run(f, meeting, rs, at)
		run(f, climate, rs, at)
		if spec.String(f, pathMacro)+spec.String(f, pathMacroAt) != before {
			switch spec.String(f, pathMacro) {
			case "start-meeting":
				starts++
			case "end-meeting":
				ends++
			}
			if spec.Int64(f, pathMacroAt) != at.Unix() {
				t.Fatalf("%s: the macro ran at %d", at.Format("15:04:05"), spec.Int64(f, pathMacroAt))
			}
		}
		if (spec.String(f, pathRoomPower) == "on") != rs.InUse {
			t.Fatalf("%s: room power %s with the room in use %v", at.Format("15:04:05"), spec.String(f, pathRoomPower), rs.InUse)
		}
		warmest = max(warmest, spec.Float(f, pathClimate))
	}
	if starts == 0 || starts != ends || warmest <= 21.5 {
		t.Fatalf("%d starts, %d ends, warmest %v: want every meeting started and ended and the room warmed", starts, ends, warmest)
	}

	idle := spectest.NewFake(Spec(), "newtron-core-3")
	for i := 0; i < 60; i++ {
		at := day.Add(10*time.Hour + time.Duration(i)*30*time.Second)
		run(idle, meeting, spectest.IdleRoom(), at)
		run(idle, climate, spectest.IdleRoom(), at)
		if idle.Read(pathMacro) != "none" || spec.String(idle, pathRoomPower) != "standby" || spec.Float(idle, pathClimate) != 21.5 {
			t.Fatalf("no calendar, tick %d: macro %v power %v climate %v", i, idle.Read(pathMacro), idle.Read(pathRoomPower), idle.Read(pathClimate))
		}
	}
}

// The processor holds the display input it has routed to each of its four
// outputs (#3208), all on hdmi1 at rest, and reads them on one line.
func TestTheProcessorReportsTheSourceRoutedToEachOutput(t *testing.T) {
	f := spectest.NewFake(Spec(), "newtron-core-3")
	for _, out := range outputs {
		if got := spec.String(f, pathRoutes+"."+out); got != "hdmi1" {
			t.Errorf("%s is routed to %q at rest, want hdmi1", out, got)
		}
	}
	if len(outputs) != 4 || outputs[0] != "out1" || outputs[3] != "out4" {
		t.Errorf("outputs = %v, want out1..out4", outputs)
	}
	_ = f.Write(pathRoutes+".out2", "hdmi3")
	if got := ask(t, f, "GET ROUTES"); got != "ROUTES out1=hdmi1 out2=hdmi3 out3=hdmi1 out4=hdmi1" {
		t.Errorf("GET ROUTES = %q", got)
	}
}

// The start-meeting macro routes every output to hdmi1, so a healthy room's
// processor and displays agree; between macros an output keeps what it holds.
func TestTheStartMeetingMacroRoutesEveryOutputToHDMI1(t *testing.T) {
	f := spectest.NewFake(Spec(), "newtron-core-3")
	_ = f.Write(pathRoutes+".out1", "hdmi2")
	_ = f.Write(pathRoutes+".out3", "dp1")
	meeting := tickNamed(t, "room_meeting")
	day := time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC)
	busy := calendar.RoomState{HasCalendar: true, InUse: true}
	run(f, meeting, busy, day)
	if spec.String(f, pathMacro) != "start-meeting" {
		t.Fatalf("macro = %q, want start-meeting", spec.String(f, pathMacro))
	}
	if got := ask(t, f, "GET ROUTES"); got != "ROUTES out1=hdmi1 out2=hdmi1 out3=hdmi1 out4=hdmi1" {
		t.Errorf("after the start macro GET ROUTES = %q", got)
	}
	// Mid-meeting, an output set elsewhere is left as it is.
	_ = f.Write(pathRoutes+".out4", "hdmi2")
	run(f, meeting, busy, day.Add(30*time.Second))
	if got := spec.String(f, pathRoutes+".out4"); got != "hdmi2" {
		t.Errorf("mid-meeting out4 = %q, want it left on hdmi2", got)
	}
}

// routing-stuck (#3208): the processor believes an output is routed to hdmi2
// but the display never followed. Planted on an output it holds that output's
// selection at hdmi2 and no other; it needs the output named.
func TestRoutingStuckHoldsOneOutputsSelection(t *testing.T) {
	var stuck spec.Fault
	for _, x := range Spec().Faults {
		if x.Name == "routing-stuck" {
			stuck = x
		}
	}
	if stuck.Name == "" || stuck.Summary == "" {
		t.Fatal("the processor declares no routing-stuck fault with a summary")
	}
	f := spectest.NewFake(Spec(), "newtron-core-3")
	pins, err := stuck.Resolve("out2", f.Read)
	if err != nil {
		t.Fatal(err)
	}
	if len(pins) != 1 || pins[0].Path != pathRoutes+".out2" || pins[0].Value != "hdmi2" {
		t.Fatalf("pins = %+v, want out2 held at hdmi2", pins)
	}
	if _, err := stuck.Resolve("", f.Read); err == nil {
		t.Error("planted with no output named")
	}
	if _, err := stuck.Resolve("out9", f.Read); err == nil {
		t.Error("planted on an output the processor does not have")
	}
	_ = f.Write(pins[0].Path, pins[0].Value)
	if got := ask(t, f, "GET ROUTES"); got != "ROUTES out1=hdmi1 out2=hdmi2 out3=hdmi1 out4=hdmi1" {
		t.Errorf("stuck, GET ROUTES = %q", got)
	}
}
