package uccplatform

import (
	"fmt"
	"sort"
	"time"

	"github.com/hyperscaleav/omniglass/sim/calendar"
	"github.com/hyperscaleav/omniglass/sim/component/internal/bind"
	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/surface"
)

// topicOf is the topic a meeting reads as: the lab calendar carries no topic of its
// own, so the platform names it for the person who booked it, and a walk-in, which
// nobody booked, plainly.
func topicOf(organizer string) string {
	if organizer != "" {
		return "Meeting hosted by " + organizer
	}
	return "Walk-in meeting"
}

// placedRoom is a room the world places, as the calendar reads it now: in a call
// exactly when its meeting has somebody in it, the meeting named by its start and the
// room, who came and who booked it, and where the room is. A booked meeting nobody
// came to leaves the room available, and a room whose codec or bar the arbiter has
// unplugged reads offline. What the calendar books is the scheduling platform's to
// report, not this one's (#2865).
func placedRoom(world spec.Rooms, s spec.ServedRoom) map[string]any {
	room := s.Calendar()
	var in bool
	var meeting, topic, host string
	var participants, start int64
	if e, ok := world.MeetingNow(room); ok {
		if m, isMeeting := e.AsMeeting(); isMeeting && m.Outcome != calendar.OutcomeNoShow {
			in, meeting, participants, start = true, fmt.Sprintf("m-%d-%s", e.Start.Unix(), s.System), int64(m.Actual), e.Start.Unix()
			topic, host = topicOf(m.Organizer), m.Organizer
		}
	}
	state := "idle"
	switch {
	case world.Offline(s.System):
		state = "offline"
	case in:
		state = "in-call"
	}
	return map[string]any{
		"name": orText(s.Label, s.Room), "address": s.Room, "location": s.Building, "location_id": locationID(s.Site, s.Building),
		"state": state, "meeting": meeting, "participants": participants, "topic": topic, "host": host, "start": start,
	}
}

// keptRoom is a room the world does not place, as its routes left it, with the
// fields a placed room has: it keeps the state its routes gave it.
func keptRoom(id string, held map[string]any) map[string]any {
	return map[string]any{
		"name": orText(held["name"], id), "address": orText(held["address"], ""), "location": orText(held["location"], ""),
		"location_id": orText(held["location_id"], ""), "state": orText(held["state"], "idle"),
		"meeting": orText(held["meeting"], ""), "participants": spec.Whole(held["participants"]), "topic": orText(held["topic"], ""),
		"host": orText(held["host"], ""), "start": spec.Whole(held["start"]),
	}
}

// announcement is the one post a tick makes: a meeting that began or ended.
type announcement struct{ kind, room, meeting string }

func (a announcement) value() map[string]any {
	return map[string]any{"kind": a.kind, "room": a.room, "meeting": a.meeting}
}

// calendarTick reads each room the world places off the lab calendar into
// status.rooms and tells the server when a meeting begins or ends: one post a tick,
// an ended before a started when a meeting follows another, in room-id order when
// several fall due together. A room left out of the lists posts nothing and keeps the
// meeting last told of, as announceIssues does for issues, so a start or an end it
// missed is posted once it is back (#4179), and it holds no other room's post up.
// Before the account is subscribed, and for a room it has
// just learned, it posts nothing and takes the room's state as it stands, so a lab
// does not announce every meeting already running; the batched report tells the whole
// state. status.sim is the simulator's: told is the meeting each room was last told of
// ("-" for none) and announce is what this tick posts.
func calendarTick() spec.Tick {
	return spec.Tick{
		Name: "rooms_calendar", Interval: bind.Seconds(15), OnStart: true,
		Writes: []string{pathRooms, pathAnnounce, pathTold, pathIssues},
		Run: func(d spec.Component, c spec.TickContext) []surface.Change {
			world := spec.RoomsOf(d)
			rooms := map[string]any{}
			listed := world.Listed()
			signedIn := map[string]bool{}
			for _, l := range listed {
				signedIn[l.System] = signedIn[l.System] || Manages(l.Type)
			}
			for _, s := range world.Served() {
				// A room is on the account because something in it is signed in: a
				// sign's room is not (#3760). A world that lists nothing says neither.
				if s.System != "" && (len(listed) == 0 || signedIn[s.System]) {
					rooms[s.System] = placedRoom(world, s)
				}
			}
			held, _ := d.Read(pathRooms).(map[string]any)
			placesRooms := len(rooms) > 0
			for id, v := range held {
				// A world that places rooms is the account's rooms (#2932): the
				// dev fleet's fixture rooms go, and a room a route added stays.
				if placesRooms && fixtureRoom(id) {
					continue
				}
				if _, placed := world.Place(id); !placed {
					m, _ := v.(map[string]any)
					rooms[id] = keptRoom(id, m)
				}
			}
			ids := make([]string, 0, len(rooms))
			for id := range rooms {
				ids = append(ids, id)
			}
			sort.Strings(ids)
			told, _ := d.Read(pathTold).(map[string]any)
			subscribed := spec.String(d, pathTarget) != ""

			left := roomsLeftOut(d)
			var out announcement
			for _, id := range ids {
				if _, placed := world.Place(id); !placed || left[id] || out.kind != "" {
					continue
				}
				r := rooms[id].(map[string]any)
				switch t, _ := told[id].(string); {
				case !subscribed || t == "":
				case t != "-" && (r["state"] == "idle" || r["meeting"] != t):
					out = announcement{"ended", id, t}
				case t == "-" && r["state"] == "in-call":
					out = announcement{"started", id, r["meeting"].(string)}
				}
			}
			newTold := map[string]any{}
			for _, id := range ids {
				if _, placed := world.Place(id); !placed {
					continue
				}
				r := rooms[id].(map[string]any)
				v, _ := told[id].(string)
				switch {
				case subscribed && left[id]:
					if v != "" {
						newTold[id] = v
					}
				case subscribed && v != "":
					newTold[id] = v
					if out.room == id {
						newTold[id] = "-"
						if out.kind == "started" {
							newTold[id] = r["meeting"]
						}
					}
				case r["state"] == "in-call":
					newTold[id] = r["meeting"]
				default:
					newTold[id] = "-"
				}
			}
			if out.kind != "" {
				m := meetingOf{room: out.room, uuid: out.meeting}
				if r, _ := rooms[out.room].(map[string]any); out.kind == "started" && r != nil {
					m.topic, m.start = orText(r["topic"], ""), spec.Whole(r["start"])
				}
				post(d, "room.meeting."+out.kind, meetingBody("room.meeting."+out.kind, m, c.Now))
			}
			issues := announceIssues(d, rooms, subscribed, c.Now)
			return []surface.Change{{Path: pathRooms, Value: rooms}, {Path: pathAnnounce, Value: out.value()}, {Path: pathTold, Value: newTold}, {Path: pathIssues, Value: issues}}
		},
	}
}

// announceIssues compares each room's issues with the ones the platform last told of
// and, once subscribed, posts a room issue post for each (#2865): triggered for an issue
// that appeared, cleared, in the words that clear it, for one that went. A room it
// has not told of before is learned quietly, as a meeting already running is, so a
// lab does not announce every issue it starts with. One left out of the lists posts
// nothing and keeps the issues last told of, so what changed meanwhile is posted
// once it is back. It returns what it now holds told, every room's issues by id.
func announceIssues(d spec.Component, rooms map[string]any, subscribed bool, now time.Time) map[string]any {
	told, _ := d.Read(pathIssues).(map[string]any)
	out := map[string]any{}
	left := roomsLeftOut(d)
	for _, r := range roomsFrom(d, rooms) {
		was, known := told[r.id].([]any)
		if left[r.id] {
			if known {
				out[r.id] = was
			}
			continue
		}
		list := make([]any, len(r.issues))
		for i, s := range r.issues {
			list[i] = s
		}
		out[r.id] = list
		if !subscribed || !known {
			continue
		}
		had := map[string]bool{}
		for _, v := range was {
			had[fmt.Sprint(v)] = true
		}
		has := map[string]bool{}
		for _, s := range r.issues {
			has[s] = true
			if k, ok := issueKinds[s]; ok && !had[s] {
				post(d, eventIssue, issueBody(r, k, issueTriggered, now))
			}
		}
		for _, v := range was {
			if k, ok := issueKinds[fmt.Sprint(v)]; ok && !has[k.issue] {
				post(d, eventIssue, issueBody(r, k, issueCleared, now))
			}
		}
	}
	return out
}
