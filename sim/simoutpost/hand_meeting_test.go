package simoutpost

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/sim"
	"github.com/hyperscaleav/omniglass/sim/calendar"
	"github.com/hyperscaleav/omniglass/sim/simtest/shipped"
	"github.com/hyperscaleav/omniglass/sim/world"
)

// handRig is one room of simulated components and the two services that speak for
// it, on a clock the test moves.
type handRig struct {
	t      *testing.T
	at     time.Time
	engine *sim.Engine
	hand   handMeetings
}

const handCounter, handBar, handPlatform, handScheduler = "counter-1", "bar-1", "ucc-1", "booking-1"

func newHandRig(t *testing.T, at time.Time) *handRig {
	t.Helper()
	covers := []world.Cover{{System: "s1", Site: "hq", Building: "tower", Room: "r1", Label: "Curie"}}
	w := &world.World{Version: world.Version, Scenario: "t", Outpost: "edge-hq", CalendarSeed: 42,
		Meetings: map[string]calendar.Knobs{"huddle": {BookingRate: 1, SlotMix: map[int]float64{60: 1},
			Attendance: calendar.Range{Min: 2, Max: 2}, Hours: calendar.Hours{Start: 8, End: 18}}},
		Sites: []world.Site{{Name: "hq", Rooms: []world.Room{{Name: "r1", Building: "tower", Standard: "huddle", System: "s1"}}}},
		Services: []world.Service{{Name: handPlatform, Profile: "ucc-platform", Covers: covers},
			{Name: handScheduler, Profile: "scheduling-service", Covers: covers}}}
	r := &handRig{t: t, at: at, engine: shipped.Engine(t), hand: handMeetings{base: w.Calendar()}}
	installWorld(r.engine, w)
	var snaps []sim.ComponentSnapshot
	for i, c := range []struct{ name, profile string }{
		{handCounter, "tessellate-census-c1"}, {handBar, "kestrel-bar"}, {handPlatform, "ucc-platform"}, {handScheduler, "scheduling-service"},
	} {
		s := sim.ComponentSnapshot{ComponentID: c.name, Hostname: c.name, LoopbackIP: fmt.Sprintf("127.0.0.%d", i+1), ProfileName: c.profile, Version: 1}
		if i < 2 {
			s.SiteCode, s.Building, s.Room = "hq", "tower", "r1"
		}
		snaps = append(snaps, s)
	}
	if err := r.engine.LoadComponents(snaps); err != nil {
		t.Fatal(err)
	}
	for _, d := range r.engine.Components() {
		d.StopBehaviors()
		d.SetClock(func() time.Time { return r.at })
	}
	return r
}

// run moves the clock on, every component doing what it does by itself.
func (r *handRig) run(d time.Duration) {
	r.t.Helper()
	for end := r.at.Add(d); r.at.Before(end); {
		r.at = r.at.Add(10 * time.Second)
		for _, c := range r.engine.Components() {
			for _, name := range c.Behaviors() {
				c.TickBehavior(name)
			}
		}
	}
}

func (r *handRig) read(component, path string) string {
	r.t.Helper()
	i := slices.IndexFunc(r.engine.Components(), func(d *sim.Component) bool { return d.Hostname == component })
	return fmt.Sprint(r.engine.Components()[i].ReadPath(path))
}

// expect holds what each component says of the room.
func (r *handRig) expect(when, people, inCall, platform, booked string) {
	r.t.Helper()
	for _, c := range []struct{ what, component, path, want string }{
		{"the counter's people", handCounter, "status.occupancy.people_count", people},
		{"the bar's call", handBar, "status.call.active", inCall},
		{"the meeting platform's room", handPlatform, "status.rooms.s1.state", platform},
		{"the booking service's rooms in progress", handScheduler, "status.bookings.in_progress", booked},
	} {
		if got := r.read(c.component, c.path); got != c.want {
			r.t.Errorf("%s: %s = %s, want %s", when, c.what, got, c.want)
		}
	}
}

func (r *handRig) meeting(origin string, people int, start time.Time, d time.Duration) collection.SimMeeting {
	return collection.SimMeeting{Site: "hq", Building: "tower", Room: "r1", Origin: origin, Attendees: people, Start: start, End: start.Add(d)}
}

// A meeting started by hand outside the calendar's hours is acted out by every
// component: the counter, the bar, the meeting platform and the booking service.
func TestEveryComponentActsOutAHandMeeting(t *testing.T) {
	evening := time.Date(2026, 11, 3, 20, 0, 0, 0, time.UTC)
	r := newHandRig(t, evening)
	r.run(2 * time.Minute)
	r.expect("before", "0", "false", "idle", "0")

	m := r.meeting("booked", 1, r.at, time.Hour)
	r.hand.apply([]collection.SimMeeting{m}, r.engine)
	r.run(2 * time.Minute)
	r.expect("booked and running", "1", "true", "in-call", "1")

	m.Attendees = 7
	r.hand.apply([]collection.SimMeeting{m}, r.engine)
	r.run(2 * time.Minute)
	if n := r.read(handCounter, "status.occupancy.people_count"); n != "7" && n != "6" { // one may have stepped out
		t.Errorf("after the count is set to 7 the counter reads %s", n)
	}
	if n := r.read(handPlatform, "status.rooms.s1.participants"); n != "7" {
		t.Errorf("after the count is set to 7 the platform reads %s", n)
	}

	m.End = r.at
	r.hand.apply([]collection.SimMeeting{m}, r.engine)
	r.run(2 * time.Minute)
	r.expect("ended", "0", "false", "idle", "0")
}

// A walk-in is in the room and on no booking.
func TestAHandWalkInIsNoBooking(t *testing.T) {
	r := newHandRig(t, time.Date(2026, 11, 3, 20, 0, 0, 0, time.UTC))
	r.hand.apply([]collection.SimMeeting{r.meeting("walk-in", 1, r.at, time.Hour)}, r.engine)
	r.run(2 * time.Minute)
	r.expect("a walk-in", "1", "true", "in-call", "0")
}

// Ending the calendar's own meeting empties the room on every component.
func TestEndingTheCalendarsMeetingEmptiesTheRoom(t *testing.T) {
	r := newHandRig(t, time.Date(2026, 11, 3, 12, 20, 0, 0, time.UTC))
	r.run(2 * time.Minute)
	if r.read(handBar, "status.call.active") != "true" {
		t.Fatal("the calendar holds no meeting at 12:22; the test proves nothing")
	}
	r.hand.apply([]collection.SimMeeting{r.meeting("walk-in", 0, r.at, 0)}, r.engine)
	r.run(2 * time.Minute)
	r.expect("ended", "0", "false", "idle", "0")
}

// The same list again keeps the calendar the rooms have already read.
func TestTheSameHandMeetingsChangeNothing(t *testing.T) {
	r := newHandRig(t, time.Date(2026, 11, 3, 20, 0, 0, 0, time.UTC))
	ms := []collection.SimMeeting{r.meeting("walk-in", 3, r.at, time.Hour)}
	r.hand.apply(ms, r.engine)
	was := r.engine.Calendar()
	r.hand.apply(slices.Clone(ms), r.engine)
	if r.engine.Calendar() != was {
		t.Error("the same meetings again gave the engine another calendar")
	}
	r.hand.apply(nil, r.engine)
	if r.engine.Calendar() == was {
		t.Error("a meeting taken off the list is still held")
	}
}
