package shinracapture

import (
	"encoding/json"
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

func get(t *testing.T, f *spectest.Fake, match string, into any) {
	t.Helper()
	if err := json.Unmarshal(route(t, match).Handle(f, spec.HTTPRequest{}).Body.([]byte), into); err != nil {
		t.Fatalf("%s: %v", match, err)
	}
}

type listedSchedule struct {
	Count      int `json:"count"`
	Recordings []struct {
		Start string `json:"start"`
		End   string `json:"end"`
		State string `json:"state"`
	} `json:"recordings"`
}

// The appliance follows the room's timetable: it records the recorded class
// running now, and its schedule lists that one and the recorded classes still
// ahead in the week, never an unrecorded class or one already over.
func TestTheApplianceRecordsAndSchedulesTheTimetablesRecordedClasses(t *testing.T) {
	f := spectest.NewFake(Spec(), "shinra-capture-c2")
	now := time.Date(2026, 9, 14, 10, 30, 0, 0, time.UTC)
	f.Clock = now
	span := func(from, to string, recorded bool) behave.Span {
		at := func(hm string) int64 {
			tm, _ := time.Parse("15:04", hm)
			return time.Date(2026, 9, 14, tm.Hour(), tm.Minute(), 0, 0, time.UTC).Unix()
		}
		return behave.Span{Start: at(from), End: at(to), Actual: 40, Recorded: recorded}
	}
	spans := []behave.Span{span("08:00", "08:50", true), span("10:00", "10:50", true), span("11:00", "11:50", false), span("13:00", "13:50", true)}
	var asked [2]time.Time
	running := calendar.MeetingEntry(time.Unix(spans[1].Start, 0), time.Unix(spans[1].End, 0), calendar.Room{}, calendar.Meeting{Recorded: true, Actual: 40})
	ctx := spec.TickContext{
		Room: calendar.RoomState{HasCalendar: true, Scheduled: true, CallActive: true, HasMeeting: true, Meeting: running},
		Now:  now, Rand: behave.NewSource("cap"),
		Spans: func(from, to time.Time) []behave.Span { asked = [2]time.Time{from, to}; return spans },
	}
	for _, u := range f.Ticks(ctx) {
		t.Fatalf("undeclared: %s", u)
	}
	if asked[0] != now || asked[1] != now.Add(7*24*time.Hour) {
		t.Errorf("the schedule read %v, want the week ahead", asked)
	}
	var rec struct {
		State   string `json:"state"`
		Storage struct {
			TotalGB     float64 `json:"total_gb"`
			UsedPercent float64 `json:"used_percent"`
		} `json:"storage"`
	}
	get(t, f, "GET /api/recorder", &rec)
	if rec.State != "recording" || rec.Storage.TotalGB != 2000 || rec.Storage.UsedPercent <= 0 {
		t.Errorf("recorder = %+v", rec)
	}
	var sched listedSchedule
	get(t, f, "GET /api/schedule", &sched)
	if sched.Count != 2 || len(sched.Recordings) != 2 ||
		sched.Recordings[0].Start != "2026-09-14T10:00:00Z" || sched.Recordings[0].State != "recording" ||
		sched.Recordings[1].Start != "2026-09-14T13:00:00Z" || sched.Recordings[1].End != "2026-09-14T13:50:00Z" || sched.Recordings[1].State != "scheduled" {
		t.Errorf("schedule = %+v, want the 10:00 recording and the 13:00 one ahead", sched)
	}

	// After the recorded class it processes the recording; a room with no
	// calendar keeps what it was doing and its schedule.
	ctx.Room = calendar.RoomState{HasCalendar: true, Scheduled: true, RecordingPending: true}
	f.Ticks(ctx)
	if f.Read(pathState) != "processing" {
		t.Errorf("after the class: %v", f.Read(pathState))
	}
	f.Ticks(spec.TickContext{Room: spectest.IdleRoom(), Now: now, Rand: behave.NewSource("cap")})
	get(t, f, "GET /api/schedule", &sched)
	if f.Read(pathState) != "processing" || sched.Count != 2 {
		t.Errorf("no calendar: %v with %d scheduled, want both kept", f.Read(pathState), sched.Count)
	}
}

// A new appliance, or one in a room with no timetable, schedules nothing.
func TestAnApplianceWithNoTimetableSchedulesNothing(t *testing.T) {
	f := spectest.NewFake(Spec(), "shinra-capture-c2")
	var sched listedSchedule
	get(t, f, "GET /api/schedule", &sched)
	if sched.Count != 0 || sched.Recordings == nil || len(sched.Recordings) != 0 {
		t.Errorf("schedule = %+v, want an empty list", sched)
	}
}

// The faults a capture appliance suffers inside itself (#3220), declared as
// data: its disk full, so a recording has nowhere to go, and its recorder
// failed in a scheduled recording. Each reads on the recorder route its shipped
// driver polls.
func TestTheAppliancesFaultsReadOnItsRecorder(t *testing.T) {
	if got := spectest.FaultNames(Spec()); len(got) != 2 || got[0] != "storage-full" || got[1] != "recording-failed" {
		t.Fatalf("the appliance declares %v, want storage-full and recording-failed", got)
	}
	type recorder struct {
		State   string `json:"state"`
		Storage struct {
			FreeGB      float64 `json:"free_gb"`
			UsedPercent float64 `json:"used_percent"`
		} `json:"storage"`
	}
	full := spectest.NewFake(Spec(), "shinra-capture-c2")
	if err := spectest.Plant(full, "storage-full", ""); err != nil {
		t.Fatal(err)
	}
	var got recorder
	get(t, full, "GET /api/recorder", &got)
	if got.Storage.UsedPercent < 95 || got.Storage.FreeGB > 100 {
		t.Errorf("a full disk reads %v%% used and %v GB free, want at least 95%% and little left", got.Storage.UsedPercent, got.Storage.FreeGB)
	}
	failed := spectest.NewFake(Spec(), "shinra-capture-c2")
	if err := spectest.Plant(failed, "recording-failed", ""); err != nil {
		t.Fatal(err)
	}
	got = recorder{}
	get(t, failed, "GET /api/recorder", &got)
	if got.State != "failed" {
		t.Errorf("a failed recorder reads %q, want failed", got.State)
	}
}
