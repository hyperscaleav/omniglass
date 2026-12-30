package simoutpost

import (
	"slices"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/sim"
	"github.com/hyperscaleav/omniglass/sim/calendar"
	"github.com/hyperscaleav/omniglass/sim/world"
)

// WorldEnv carries the path of an outpost's world file (#2773) to its
// simulator, as PushersEnv carries its pushers: the lab writes the file from
// the scenario and names it here. Unset, the simulator holds no world.
const WorldEnv = "OMNIGLASS_SIM_WORLD"

// ClockOffsetEnv carries the offset of the simulated world's clock (#2800), a
// Go duration ("36h", "-90m"), to the simulator. Unset, the world runs on real
// time. It is the first knob of the simulator's clock (#1362 adds a speed).
const ClockOffsetEnv = "OMNIGLASS_SIM_CLOCK_OFFSET"

// LoadClockOffset reads the offset a ClockOffsetEnv value names; empty is none.
func LoadClockOffset(raw string) (time.Duration, error) { return sim.ParseClockOffset(raw) }

// LoadWorld reads the world file a path names; an empty path is no world.
func LoadWorld(path string) (*world.World, error) {
	if path == "" {
		return nil, nil
	}
	return world.Load(path)
}

// installWorld gives an engine the world it simulates: the world itself, for a
// service to resolve a system to a room, and the lab calendar the world's
// seed and meeting knobs imply. A nil world leaves the engine as it is, with
// no calendar and no rooms.
func installWorld(e *sim.Engine, w *world.World) {
	if w == nil {
		return
	}
	e.SetWorld(w)
	e.SetCalendar(w.Calendar())
}

// handMeetings lays the meetings people started by hand (#4301) over the
// world's calendar, for every engine beside the outpost. The server hands over
// the whole list on each pull, so a simulator that restarts picks them up again.
type handMeetings struct {
	base *calendar.Calendar
	held []collection.SimMeeting
}

// apply gives the engines the calendar with these meetings. The same list again
// changes nothing, so what a room has already worked out stands.
func (h *handMeetings) apply(meetings []collection.SimMeeting, engines ...*sim.Engine) {
	if h.base == nil || slices.EqualFunc(h.held, meetings, sameMeeting) {
		return
	}
	h.held = meetings
	byRoom := map[calendar.Room][]calendar.HandMeeting{}
	for _, m := range meetings {
		room := calendar.Room{Site: m.Site, Building: m.Building, Room: m.Room}
		byRoom[room] = append(byRoom[room], calendar.HandMeeting{Origin: calendar.Origin(m.Origin), Attendees: m.Attendees, Start: m.Start.UTC(), End: m.End.UTC()})
	}
	cal := h.base.WithHandMeetings(func(r calendar.Room) []calendar.HandMeeting { return byRoom[r] })
	for _, e := range engines {
		e.SetCalendar(cal)
	}
}

func sameMeeting(a, b collection.SimMeeting) bool {
	if !a.Start.Equal(b.Start) || !a.End.Equal(b.End) {
		return false
	}
	a.Start, a.End, b.Start, b.End = time.Time{}, time.Time{}, time.Time{}, time.Time{}
	return a == b
}
