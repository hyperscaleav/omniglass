package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/sim/calendar"
)

// defaultSimMeetingMinutes is how long a meeting started by hand runs when
// nobody says.
const defaultSimMeetingMinutes = 60

type simMeetingBody struct {
	Origin    string    `json:"origin" enum:"booked,walk-in" doc:"How it came to be: booked ahead, or people who walked in."`
	Attendees int       `json:"attendees" doc:"How many people are in it; 0 for a booked meeting nobody came to."`
	Start     time.Time `json:"start" doc:"When it began, on the simulated room's clock."`
	End       time.Time `json:"end" doc:"When it ends by itself."`
	ByHand    bool      `json:"by_hand" doc:"A person started it. False for a meeting of the lab's own calendar, whose people cannot be changed."`
}

type simMeetingOutput struct {
	Body struct {
		Room    bool            `json:"room" doc:"The component is in a simulated room that holds meetings."`
		Meeting *simMeetingBody `json:"meeting,omitempty" doc:"The meeting running in the room now; absent when none is."`
		Actions []string        `json:"actions,omitempty" doc:"What the caller may do: update, when they may start, change and end a meeting here."`
	}
}

type startSimMeetingInput struct {
	Name string `path:"name" doc:"A simulated component in the room: its name, or a dotted address"`
	Body struct {
		Origin    string `json:"origin,omitempty" required:"false" enum:"booked,walk-in" default:"booked" doc:"booked shows on the booking service too; walk-in is people using the room with no booking"`
		Attendees int    `json:"attendees" minimum:"1" maximum:"1000" example:"6" doc:"How many people are in the room"`
		Minutes   int    `json:"minutes,omitempty" required:"false" minimum:"1" maximum:"480" default:"60" doc:"How long it runs unless it is ended first"`
	}
}

type updateSimMeetingInput struct {
	Name string `path:"name" doc:"A simulated component in the room: its name, or a dotted address"`
	Body struct {
		Attendees int `json:"attendees" minimum:"1" maximum:"1000" example:"3" doc:"How many people are in the room"`
	}
}

// simRooms answers for the simulated rooms a component's meetings are held in.
type simRooms struct {
	a      *authenticator
	gw     storage.Gateway
	src    LabCalendarSource
	offset time.Duration
}

// now is the simulated world's time, to the second it is read at.
func (r *simRooms) now() time.Time { return time.Now().Add(r.offset).UTC().Truncate(time.Second) }

// of is the room a component is in, by the name the lab's world gives it, as the
// simulator places it. False for one in no room that holds meetings.
func (r *simRooms) of(ctx context.Context, id string) (LabCalendarRoom, bool, error) {
	if !r.a.lab || r.src == nil {
		return LabCalendarRoom{}, false, nil
	}
	c, err := r.gw.GetComponent(ctx, id, r.a.scopeFor(ctx, "component", "read"))
	if err != nil {
		return LabCalendarRoom{}, false, mapComponentErr(err)
	}
	for _, room := range r.src.Rooms() {
		if slices.Contains(room.Components, c.Name) {
			return room, r.src.StateAt(room.Room, r.now()).HasCalendar, nil
		}
	}
	return LabCalendarRoom{}, false, nil
}

// covers is whether the caller may change the simulation of every component in
// the room: all of them act a meeting out, so one grant over one of them is not
// enough (ADR-4076).
func (r *simRooms) covers(ctx context.Context, room LabCalendarRoom) (bool, error) {
	ids, err := r.gw.ComponentsNamed(ctx, room.Components)
	if err != nil {
		return false, huma.Error500InternalServerError("resolve the room's components")
	}
	for _, reach := range []struct{ resource, action string }{{"simulation", "update"}, {"component", "read"}} {
		in, err := r.gw.InScopeIDs(ctx, "component", ids, r.a.scopeFor(ctx, reach.resource, reach.action))
		if err != nil {
			return false, huma.Error500InternalServerError("resolve the room's components")
		}
		for _, id := range ids {
			if !in[id] {
				return false, nil
			}
		}
	}
	return len(ids) > 0, nil
}

// running is the meeting in the room now, nil for none.
func (r *simRooms) running(ctx context.Context, room LabCalendarRoom) (*simMeetingBody, error) {
	hand, err := r.gw.SimMeetings(ctx, labMeetingsKept)
	if err != nil {
		return nil, huma.Error500InternalServerError("read the meetings started by hand")
	}
	at := r.now()
	st := r.src.WithHandMeetings(hand).StateAt(room.Room, at)
	m, ok := st.Meeting.AsMeeting()
	if !st.HasMeeting || !ok {
		return nil, nil
	}
	out := &simMeetingBody{Origin: string(m.Origin), Attendees: m.Actual, Start: st.Meeting.Start, End: st.Meeting.End}
	out.ByHand = slices.ContainsFunc(hand, func(h storage.SimMeeting) bool {
		return h.Room == room.Room && !at.Before(h.Start) && at.Before(h.End)
	})
	return out, nil
}

// changing is the room a change is asked for through a component in it, once the
// caller is known to be allowed it.
func (r *simRooms) changing(ctx context.Context, ref string) (LabCalendarRoom, error) {
	target, err := simulationChange(ctx, r.a, r.gw, ref)
	if err != nil {
		return LabCalendarRoom{}, err
	}
	room, meets, err := r.of(ctx, target.id)
	if err != nil {
		return room, err
	}
	if !meets {
		return room, huma.Error409Conflict(fmt.Sprintf("%s is not in a simulated room that holds meetings", ref))
	}
	may, err := r.covers(ctx, room)
	if err != nil {
		return room, err
	}
	if !may {
		return room, huma.Error403Forbidden("every simulated component in the room acts out a meeting, and your grants do not carry simulation:update for all of them")
	}
	return room, nil
}

// answer is the room's meeting after a change by a caller who may make one.
func (r *simRooms) answer(ctx context.Context, room LabCalendarRoom) (*simMeetingOutput, error) {
	out := &simMeetingOutput{}
	out.Body.Room, out.Body.Actions = true, []string{"update"}
	var err error
	out.Body.Meeting, err = r.running(ctx, room)
	return out, err
}

func registerSimMeetingRoutes(api huma.API, a *authenticator, gw storage.Gateway, src LabCalendarSource, offset time.Duration) {
	rooms := &simRooms{a: a, gw: gw, src: src, offset: offset}
	const path = "/components/{name}/simulation/meeting"
	const who = " Gated by simulation:update, which must reach every simulated component in the room, since they all act the meeting out: a component outside the caller's component:read is a non-disclosing 404, and a room with one they may not change is a 403. A component in no simulated room that holds meetings is a 409."

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-component-simulation-meeting",
		Method:      http.MethodGet,
		Path:        path,
		Summary:     "Get the meeting in a simulated component's room",
		Description: "The meeting running now in the simulated room the component is in, whether the lab's own calendar holds it or a person started it (by_hand). room is false for a component in no room that holds meetings, and on a server that is not a lab. Gated by simulation:read, which must reach the component: one outside the caller's component:read is a non-disclosing 404, and one it can open without simulation:read covering it is a 403.",
	}, "simulation", "read"), func(ctx context.Context, in *impairmentPathInput) (*simMeetingOutput, error) {
		id, err := simulationTarget(ctx, a, gw, in.Name, "read")
		if err != nil {
			return nil, err
		}
		out := &simMeetingOutput{}
		room, meets, err := rooms.of(ctx, id)
		if err != nil || !meets {
			return out, err
		}
		out.Body.Room = true
		if out.Body.Meeting, err = rooms.running(ctx, room); err != nil {
			return nil, err
		}
		may, err := rooms.covers(ctx, room)
		if err != nil {
			return nil, err
		}
		if may {
			out.Body.Actions = []string{"update"}
		}
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID:   "start-component-simulation-meeting",
		Method:        http.MethodPost,
		Path:          path,
		DefaultStatus: http.StatusCreated,
		Summary:       "Start a meeting in a simulated component's room",
		Description:   "Starts a meeting now in the simulated room the component is in: people come in, and every simulated component in the room, the meeting platform and, for a booked one, the booking service act it out from their simulator's next pull. It ends by itself after minutes, or when it is ended. Meetings the lab's calendar would begin while it runs are not held. Audited. A meeting with people in it already running is a 409 that says so: end it first." + who,
	}, "simulation", "update"), func(ctx context.Context, in *startSimMeetingInput) (*simMeetingOutput, error) {
		room, err := rooms.changing(ctx, in.Name)
		if err != nil {
			return nil, err
		}
		now, err := rooms.running(ctx, room)
		if err != nil {
			return nil, err
		}
		if now != nil && now.Attendees > 0 {
			return nil, simMeetingRunning(now)
		}
		at := rooms.now()
		minutes := in.Body.Minutes
		if minutes == 0 {
			minutes = defaultSimMeetingMinutes
		}
		origin := calendar.Origin(in.Body.Origin)
		if origin == "" {
			origin = calendar.OriginBooked
		}
		_, err = gw.StartSimMeeting(ctx, actorID(ctx), room.Room, calendar.HandMeeting{Origin: origin, Attendees: in.Body.Attendees,
			Start: at, End: at.Add(time.Duration(minutes) * time.Minute)})
		if errors.Is(err, storage.ErrSimMeetingRunning) {
			return nil, huma.Error409Conflict("a meeting is already running in this room; end it first")
		}
		if err != nil {
			return nil, huma.Error500InternalServerError("start the meeting")
		}
		return rooms.answer(ctx, room)
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "update-component-simulation-meeting",
		Method:      http.MethodPatch,
		Path:        path,
		Summary:     "Set how many people are in a simulated room's meeting",
		Description: "Sets how many people are in the meeting a person started in the simulated room the component is in, while it runs. Audited. No such meeting is a 409, a meeting of the lab's own calendar included: end that one and start another." + who,
	}, "simulation", "update"), func(ctx context.Context, in *updateSimMeetingInput) (*simMeetingOutput, error) {
		room, err := rooms.changing(ctx, in.Name)
		if err != nil {
			return nil, err
		}
		_, err = gw.SetSimMeetingAttendees(ctx, actorID(ctx), room.Room, rooms.now(), in.Body.Attendees)
		if errors.Is(err, storage.ErrNoSimMeeting) {
			now, rerr := rooms.running(ctx, room)
			if rerr != nil {
				return nil, rerr
			}
			if now != nil {
				return nil, huma.Error409Conflict("the meeting running here is the lab calendar's own, so its people cannot be changed; end it and start another")
			}
			return nil, huma.Error409Conflict("no meeting is running in this room")
		}
		if err != nil {
			return nil, huma.Error500InternalServerError("set the meeting's people")
		}
		return rooms.answer(ctx, room)
	})

	huma.Register(api, a.gated(removes(removalSoft, huma.Operation{
		OperationID: "end-component-simulation-meeting",
		Method:      http.MethodDelete,
		Path:        path,
		Summary:     "End the meeting in a simulated component's room",
		Description: "Ends the meeting running now in the simulated room the component is in, one a person started or one of the lab's own calendar: everyone leaves, and every simulated component goes idle as it does after any meeting. The meeting stays on the lab calendar as one that ended now. Audited. No meeting running is a 409." + who,
	}), "simulation", "update"), func(ctx context.Context, in *impairmentPathInput) (*struct{}, error) {
		room, err := rooms.changing(ctx, in.Name)
		if err != nil {
			return nil, err
		}
		now, err := rooms.running(ctx, room)
		if err != nil {
			return nil, err
		}
		if now == nil {
			return nil, huma.Error409Conflict("no meeting is running in this room")
		}
		if _, err := gw.EndSimMeeting(ctx, actorID(ctx), room.Room, rooms.now()); err != nil {
			return nil, huma.Error500InternalServerError("end the meeting")
		}
		return nil, nil
	})
}

// simMeetingRunning is the refusal of a start where people are already meeting.
func simMeetingRunning(m *simMeetingBody) error {
	people := "people"
	if m.Attendees == 1 {
		people = "person"
	}
	return huma.Error409Conflict(fmt.Sprintf("a meeting of %d %s is already running in this room until %s; end it first",
		m.Attendees, people, m.End.UTC().Format("15:04 UTC")))
}
