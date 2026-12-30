package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/sim/calendar"
	"github.com/hyperscaleav/omniglass/sim/world"
)

type simMeetingView struct {
	Room    bool `json:"room"`
	Meeting *struct {
		Origin    string    `json:"origin"`
		Attendees int       `json:"attendees"`
		Start     time.Time `json:"start"`
		End       time.Time `json:"end"`
		ByHand    bool      `json:"by_hand"`
	} `json:"meeting"`
	Actions []string `json:"actions"`
}

// meetingStack is a lab of two rooms: quiet, whose calendar books nothing, and
// busy, where a meeting of the calendar's own always runs. quiet's two devices
// are in two locations.
type meetingStack struct {
	*apiClient
	conn                *pgx.Conn
	owner, half, reader string
	notLab              *apiClient
}

// meetingCalendar is the calendar of the stack's rooms.
func meetingCalendar() api.LabCalendarSource {
	busy := calendar.Knobs{BookingRate: 1, SlotMix: map[int]float64{60: 1}, Attendance: calendar.Range{Min: 4, Max: 4}}
	return api.WorldsCalendar(&world.World{Version: world.Version, Scenario: "t", Outpost: "o", CalendarSeed: 77,
		Meetings: map[string]calendar.Knobs{"quiet": {}, "busy": busy},
		Sites: []world.Site{{Name: "hq", Rooms: []world.Room{
			{Name: "r1", Building: "tower", Standard: "quiet", System: "sys-quiet", Components: []world.Component{{Name: "quiet-bar"}, {Name: "quiet-display"}}},
			{Name: "r2", Building: "tower", Standard: "busy", System: "sys-busy", Components: []world.Component{{Name: "busy-bar"}}},
			{Name: "r3", Building: "tower", Standard: "signage", System: "sys-sign", Components: []world.Component{{Name: "sign"}}},
		}}}})
}

func newMeetingStack(t *testing.T, opts ...api.Option) *meetingStack {
	t.Helper()
	dsn, ctx := labSeededDSN(t), context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	opts = append([]api.Option{api.WithLab(true), api.WithLabCalendar(meetingCalendar())}, opts...)
	srv := httptest.NewServer(api.NewHandler(gw, opts...))
	t.Cleanup(srv.Close)
	bare := httptest.NewServer(api.NewHandler(gw))
	t.Cleanup(bare.Close)
	s := &meetingStack{apiClient: &apiClient{t: t, ctx: ctx, base: srv.URL}, conn: conn, notLab: &apiClient{t: t, ctx: ctx, base: bare.URL}}
	s.owner = userWithGrants(t, ctx, dsn, "meeting-owner", []grant{{role: "owner", scopeKind: "all"}})

	all := scope.Set{All: true}
	locs := map[string]string{}
	for _, l := range []string{"front", "back"} {
		s.do(s.owner, http.MethodPost, "/locations", map[string]any{"name": l, "location_type": "building"}, http.StatusCreated)
		locs[l] = entityID(t, s.apiClient, s.owner, "/locations", l)
	}
	for name, loc := range map[string]string{"quiet-bar": "front", "quiet-display": "back", "busy-bar": "front", "sign": "front", "loose": "front"} {
		if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: name, LocationName: &loc}, all, all, all, all, all); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range []string{"sys-quiet", "sys-busy", "sys-sign"} {
		if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: n}, all, all, all); err != nil {
			t.Fatal(err)
		}
	}
	s.half = userWithGrants(t, ctx, dsn, "meeting-front", []grant{{role: "operator", scopeKind: "location", scopeID: locs["front"]}})
	s.reader = userWithGrants(t, ctx, dsn, "meeting-reader", []grant{{role: "viewer", scopeKind: "all"}})
	return s
}

func meetingPath(component string) string { return "/components/" + component + "/simulation/meeting" }

func (s *meetingStack) view(tok, component string) simMeetingView {
	s.t.Helper()
	var v simMeetingView
	if err := json.Unmarshal(s.do(tok, http.MethodGet, meetingPath(component), nil, http.StatusOK), &v); err != nil {
		s.t.Fatal(err)
	}
	return v
}

func (s *meetingStack) refused(tok, method, component string, body any, code int, says string) {
	s.t.Helper()
	got, b := s.send(tok, method, meetingPath(component), body)
	if got != code || !strings.Contains(string(b), says) {
		s.t.Errorf("%s on %s = %d %s, want %d saying %q", method, component, got, b, code, says)
	}
}

// A person starts a meeting in an empty simulated room, changes who is in it,
// is told it is running when they try again, and ends it.
func TestSimMeetingStartedByHand(t *testing.T) {
	t.Parallel()
	s := newMeetingStack(t)
	if v := s.view(s.owner, "quiet-bar"); !v.Room || v.Meeting != nil || len(v.Actions) != 1 {
		t.Fatalf("an empty room reads %+v", v)
	}
	s.refused(s.owner, http.MethodPatch, "quiet-bar", map[string]any{"attendees": 2}, http.StatusConflict, "no meeting is running")
	s.refused(s.owner, http.MethodDelete, "quiet-bar", nil, http.StatusConflict, "no meeting is running")
	s.refused(s.owner, http.MethodPost, "quiet-bar", map[string]any{"attendees": 0}, http.StatusUnprocessableEntity, "attendees")

	s.do(s.owner, http.MethodPost, meetingPath("quiet-bar"), map[string]any{"attendees": 6, "minutes": 30}, http.StatusCreated)
	// Every component in the room reads the one meeting.
	v := s.view(s.owner, "quiet-display")
	if v.Meeting == nil || v.Meeting.Attendees != 6 || v.Meeting.Origin != "booked" || !v.Meeting.ByHand || v.Meeting.End.Sub(v.Meeting.Start) != 30*time.Minute {
		t.Fatalf("the started meeting reads %+v", v.Meeting)
	}
	s.refused(s.owner, http.MethodPost, "quiet-display", map[string]any{"attendees": 2}, http.StatusConflict, "a meeting of 6 people is already running")
	s.do(s.owner, http.MethodPatch, meetingPath("quiet-bar"), map[string]any{"attendees": 1}, http.StatusOK)
	if v := s.view(s.owner, "quiet-bar"); v.Meeting == nil || v.Meeting.Attendees != 1 {
		t.Fatalf("after the change it reads %+v", v.Meeting)
	}
	s.do(s.owner, http.MethodDelete, meetingPath("quiet-bar"), nil, http.StatusNoContent)
	if v := s.view(s.owner, "quiet-bar"); v.Meeting != nil {
		t.Fatalf("after it ended the room reads %+v", v.Meeting)
	}

	// The lab calendar lists it, ended when it was ended; each change is audited.
	time.Sleep(1100 * time.Millisecond) // a meeting of no length is on no calendar
	s.do(s.owner, http.MethodPost, meetingPath("quiet-bar"), map[string]any{"attendees": 3, "origin": "walk-in"}, http.StatusCreated)
	now := time.Now().UTC()
	q := url.Values{"start": {now.Add(-time.Hour).Format(time.RFC3339)}, "end": {now.Add(time.Hour).Format(time.RFC3339)}, "system": {"sys-quiet"}}
	var cal labCalendarBody
	if err := json.Unmarshal(s.do(s.owner, http.MethodGet, "/lab/calendar?"+q.Encode(), nil, http.StatusOK), &cal); err != nil {
		t.Fatal(err)
	}
	last := cal.Entries[len(cal.Entries)-1]
	if last.Payload["origin"] != "walk-in" || last.Payload["actual"] != float64(3) {
		t.Errorf("the lab calendar's last entry is %+v", last)
	}
	var audits int
	if err := s.conn.QueryRow(s.ctx, `select count(*) from audit_log where resource = 'sim_meeting' and verb in ('create', 'update', 'end')`).Scan(&audits); err != nil {
		t.Fatal(err)
	}
	if audits != 4 {
		t.Errorf("%d audit rows, want 4: two starts, a change and an end", audits)
	}
}

// Where the lab's own calendar is holding a meeting, the room says so, and a
// person may end it but not change who is in it.
func TestSimMeetingOfTheCalendarsOwn(t *testing.T) {
	t.Parallel()
	// Stand the lab's clock in the middle of a long meeting people came to, so the
	// time the test runs at never matters.
	src, now := meetingCalendar(), time.Now()
	room := slices.IndexFunc(src.Rooms(), func(r api.LabCalendarRoom) bool { return r.System == "sys-busy" })
	entries := src.Entries(src.Rooms()[room].Room, now, now.Add(24*time.Hour), calendar.MeetingKinds)
	held := slices.IndexFunc(entries, func(e calendar.Entry) bool {
		m, ok := e.AsMeeting()
		return ok && m.Actual > 0 && e.End.Sub(e.Start) >= 40*time.Minute
	})
	if held < 0 {
		t.Fatalf("no long meeting in a day of %d", len(entries))
	}
	middle := entries[held].Start.Add(entries[held].End.Sub(entries[held].Start) / 2)
	s := newMeetingStack(t, api.WithLabClockOffset(middle.Sub(now)))
	v := s.view(s.owner, "busy-bar")
	if v.Meeting == nil || v.Meeting.ByHand || v.Meeting.Attendees < 1 {
		t.Fatalf("the busy room reads %+v", v.Meeting)
	}
	s.refused(s.owner, http.MethodPost, "busy-bar", map[string]any{"attendees": 2}, http.StatusConflict, "already running")
	s.refused(s.owner, http.MethodPatch, "busy-bar", map[string]any{"attendees": 2}, http.StatusConflict, "calendar's own")
	s.do(s.owner, http.MethodDelete, meetingPath("busy-bar"), nil, http.StatusNoContent)
	if v := s.view(s.owner, "busy-bar"); v.Meeting != nil {
		t.Fatalf("the ended meeting still runs: %+v", v.Meeting)
	}
}

// Only a person who may change every simulated component in the room may start
// one, and only in a lab's room that holds meetings.
func TestSimMeetingNeedsTheWholeRoom(t *testing.T) {
	t.Parallel()
	s := newMeetingStack(t)
	start := map[string]any{"attendees": 2}
	if v := s.view(s.half, "quiet-bar"); !v.Room || len(v.Actions) != 0 {
		t.Errorf("an operator of half the room reads %+v, want no action", v)
	}
	s.refused(s.half, http.MethodPost, "quiet-bar", start, http.StatusForbidden, "every simulated component in the room")
	s.refused(s.half, http.MethodPost, "quiet-display", start, http.StatusNotFound, "")
	s.refused(s.reader, http.MethodPost, "quiet-bar", start, http.StatusForbidden, "")
	s.refused("", http.MethodPost, "quiet-bar", start, http.StatusUnauthorized, "")
	for _, c := range []string{"loose", "sign"} {
		if v := s.view(s.owner, c); v.Room {
			t.Errorf("%s reads as in a room that holds meetings", c)
		}
		s.refused(s.owner, http.MethodPost, c, start, http.StatusConflict, "not in a simulated room")
	}
	if code, b := s.notLab.send(s.owner, http.MethodPost, meetingPath("quiet-bar"), start); code != http.StatusConflict {
		t.Errorf("a server that is no lab = %d %s, want 409", code, b)
	}
	var rows int
	if err := s.conn.QueryRow(s.ctx, `select count(*) from sim_meeting`).Scan(&rows); err != nil || rows != 0 {
		t.Errorf("%d meetings stored by refused starts (%v)", rows, err)
	}
}
