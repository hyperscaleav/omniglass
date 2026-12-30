package api

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/sim/calendar"
	"github.com/hyperscaleav/omniglass/sim/world"
)

// LabCalendarRoom is a room the lab calendar covers, the system built in it and
// the simulated components in it, by name.
type LabCalendarRoom struct {
	calendar.Room
	System     string
	Components []string
}

// LabCalendarSource is the lab calendar the lab-only route reads (#2770): the
// rooms it covers and each room's entries in a window. The calendar is a pure
// function of the lab's world, its seed and the meetings people started, so a
// source holds no state of its own.
type LabCalendarSource interface {
	Rooms() []LabCalendarRoom
	Entries(room calendar.Room, from, to time.Time, kinds calendar.Kinds) []calendar.Entry
	// StateAt is what the room is doing at an instant.
	StateAt(room calendar.Room, at time.Time) calendar.RoomState
	// WithHandMeetings is the source with the meetings people started (#4301)
	// laid over it, as the simulators lay them over theirs.
	WithHandMeetings(meetings []storage.SimMeeting) LabCalendarSource
}

// WithLabCalendar supplies the calendar GET /lab/calendar reads. Without it a
// lab answers an empty calendar, as a lab with no plan holds no world.
func WithLabCalendar(s LabCalendarSource) Option { return func(o *options) { o.labCalendar = s } }

// WithLabClockOffset is how far ahead of real time the lab's simulated world
// runs (#2800), so a meeting started by hand starts on the clock its room keeps.
func WithLabClockOffset(d time.Duration) Option { return func(o *options) { o.labClockOffset = d } }

// WorldsCalendar is the lab calendar of one or more world files, merged: a
// room two worlds both place (a service covers another site's rooms) is one
// room holding what any of them lists in it (a service's world lists only what
// it speaks for in another site's rooms), and every world of a lab shares one seed and one set of meeting knobs.
// Pure: it reads nothing after it is built.
func WorldsCalendar(worlds ...*world.World) LabCalendarSource {
	m := &worldsCalendar{cal: map[calendar.Room]*calendar.Calendar{}}
	at := map[calendar.Room]int{}
	for _, w := range worlds {
		if w == nil {
			continue
		}
		c := w.Calendar()
		for _, s := range w.Sites {
			for _, r := range s.Rooms {
				key := calendar.Room{Site: s.Name, Building: r.Building, Room: r.Name}
				i, seen := at[key]
				if !seen {
					i = len(m.rooms)
					at[key] = i
					m.rooms = append(m.rooms, LabCalendarRoom{Room: key, System: r.System})
					if c != nil {
						m.cal[key] = c
					}
				}
				for _, comp := range r.Components {
					if !slices.Contains(m.rooms[i].Components, comp.Name) {
						m.rooms[i].Components = append(m.rooms[i].Components, comp.Name)
					}
				}
			}
		}
	}
	sort.Slice(m.rooms, func(i, j int) bool { return m.rooms[i].Key() < m.rooms[j].Key() })
	return m
}

type worldsCalendar struct {
	rooms []LabCalendarRoom
	cal   map[calendar.Room]*calendar.Calendar
}

func (m *worldsCalendar) Rooms() []LabCalendarRoom { return m.rooms }

func (m *worldsCalendar) Entries(room calendar.Room, from, to time.Time, kinds calendar.Kinds) []calendar.Entry {
	return m.cal[room].Entries(room, from, to, kinds)
}

func (m *worldsCalendar) StateAt(room calendar.Room, at time.Time) calendar.RoomState {
	return m.cal[room].StateAt(room, at)
}

func (m *worldsCalendar) WithHandMeetings(meetings []storage.SimMeeting) LabCalendarSource {
	if len(meetings) == 0 {
		return m
	}
	byRoom := map[calendar.Room][]calendar.HandMeeting{}
	for _, h := range meetings {
		byRoom[h.Room] = append(byRoom[h.Room], h.HandMeeting)
	}
	hands := func(r calendar.Room) []calendar.HandMeeting { return byRoom[r] }
	next := &worldsCalendar{rooms: m.rooms, cal: maps.Clone(m.cal)}
	for room := range byRoom {
		if c, ok := m.cal[room]; ok {
			next.cal[room] = c.WithHandMeetings(hands)
		}
	}
	return next
}

// WorldDirCalendar is the lab calendar of the world files in dir (a scale lab's
// seed writes one per site outpost into the data volume the server shares,
// #2773). The files are the lab's own scenario resolved at its size, so the
// calendar is what the simulators are told to act out, not something learned
// from collected data. The directory is read again when a file changes, and a
// lab with no world (no plan) has an empty calendar.
func WorldDirCalendar(dir string) LabCalendarSource { return &dirCalendar{dir: dir} }

type dirCalendar struct {
	dir string
	mu  sync.Mutex
	sig string
	src LabCalendarSource
}

// current loads the directory's worlds, reusing the last load while every
// file's size and modification time are unchanged.
func (d *dirCalendar) current() LabCalendarSource {
	files, _ := filepath.Glob(filepath.Join(d.dir, "*.json"))
	sort.Strings(files)
	sig := ""
	for _, f := range files {
		if fi, err := os.Stat(f); err == nil {
			sig += fmt.Sprintf("%s|%d|%d;", f, fi.Size(), fi.ModTime().UnixNano())
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.src != nil && sig == d.sig {
		return d.src
	}
	var ws []*world.World
	for _, f := range files {
		if w, err := world.Load(f); err == nil {
			ws = append(ws, w)
		}
	}
	d.sig, d.src = sig, WorldsCalendar(ws...)
	return d.src
}

func (d *dirCalendar) Rooms() []LabCalendarRoom { return d.current().Rooms() }

func (d *dirCalendar) Entries(room calendar.Room, from, to time.Time, kinds calendar.Kinds) []calendar.Entry {
	return d.current().Entries(room, from, to, kinds)
}

func (d *dirCalendar) StateAt(room calendar.Room, at time.Time) calendar.RoomState {
	return d.current().StateAt(room, at)
}

func (d *dirCalendar) WithHandMeetings(meetings []storage.SimMeeting) LabCalendarSource {
	return d.current().WithHandMeetings(meetings)
}
