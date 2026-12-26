package uccplatform

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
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

func call(t *testing.T, f *spectest.Fake, match, body string) spec.HTTPResponse {
	t.Helper()
	var parsed map[string]any
	_ = json.Unmarshal([]byte(body), &parsed)
	return route(t, match).Handle(f, spec.HTTPRequest{Body: parsed, Raw: []byte(body)})
}

func subscribed(t *testing.T) *spectest.Fake {
	t.Helper()
	f := spectest.NewFake(Spec(), Name)
	if res := call(t, f, "POST /api/webhooks", `{"url": "https://hooks.example/ucc", "scheme": "hmac", "secret": "k"}`); res.Status != 0 {
		t.Fatalf("subscribe: %d %s", res.Status, res.Body)
	}
	return f
}

// The account posts nothing before it is subscribed; once it is, each post carries
// the event in a header and is signed as the subscription says.
//
// meetingPost reads a meeting or participant post in the reference's envelope
// (#2865): its event, the meeting's host (the room's own account), its uuid, the
// participant's name, and whether any key names a room, which the reference's
// bodies never do.
type meetingPost struct {
	Event, Host, UUID, Topic, Participant string
	NamesRoom                             bool
}

func readMeetingPost(t *testing.T, body []byte) meetingPost {
	t.Helper()
	var doc struct {
		Event   string `json:"event"`
		TS      int64  `json:"event_ts"`
		Payload struct {
			Account string `json:"account_id"`
			Object  struct {
				ID, UUID, Topic string
				Host            string `json:"host_id"`
				Participant     struct {
					Name string `json:"user_name"`
				} `json:"participant"`
			} `json:"object"`
		} `json:"payload"`
	}
	if err := json.Unmarshal(body, &doc); err != nil || doc.TS == 0 || doc.Payload.Account == "" || doc.Payload.Object.ID == "" {
		t.Fatalf("not the reference's envelope (%v): %s", err, body)
	}
	o := doc.Payload.Object
	return meetingPost{Event: doc.Event, Host: o.Host, UUID: o.UUID, Topic: o.Topic, Participant: o.Participant.Name,
		NamesRoom: strings.Contains(string(body), `"room_id"`) || strings.Contains(string(body), `"room"`)}
}

func TestPostsWaitForASubscriptionAndAreSignedAsItSays(t *testing.T) {
	f := spectest.NewFake(Spec(), Name)
	call(t, f, "POST /api/rooms/meetings/start", `{"room": "r1", "id": "m-1"}`)
	if len(f.Posts) != 0 {
		t.Fatalf("an unsubscribed account posted %+v", f.Posts)
	}
	f = subscribed(t)
	call(t, f, "POST /api/rooms/meetings/start", `{"room": "r1", "id": "m-1", "participants": 4, "topic": "Sync"}`)
	if len(f.Posts) != 1 {
		t.Fatalf("posts = %+v", f.Posts)
	}
	p := f.Posts[0]
	got := readMeetingPost(t, p.Body)
	if got != (meetingPost{Event: "meeting.started", Host: "r1", UUID: "m-1", Topic: "Sync"}) || p.URL != "https://hooks.example/ucc" || p.Headers["X-UCC-Event"] != "room.meeting.started" {
		t.Errorf("post = %s %s %v: %+v", p.URL, p.Body, p.Headers, got)
	}
	if s := p.Sign; s == nil || s.Scheme != "hmac" || s.Secret != "k" || s.Header != "X-UCC-Signature" || s.Prefix != "sha256=" || s.Timestamp != "X-UCC-Timestamp" || s.Delivery != "X-UCC-Delivery" {
		t.Errorf("signing = %+v", s)
	}
}

// A subscription is checked whole before any of it is written, and a refusal names
// every field wrong, in the engine's own words.
func TestASubscriptionIsCheckedWholeBeforeItIsWritten(t *testing.T) {
	f := spectest.NewFake(Spec(), Name)
	res := call(t, f, "POST /api/webhooks", `{"url": "ftp://x/y", "scheme": "bogus", "fault": "wrong"}`)
	body := string(res.Body.([]byte))
	for _, want := range []string{`"path":"configuration.webhook.target_url"`, `"path":"configuration.webhook.scheme"`, `"path":"configuration.webhook.fault"`, `"enum":["hmac","token","basic","none"]`} {
		if res.Status != 400 || !strings.Contains(body, want) {
			t.Errorf("status %d body %s lacks %s", res.Status, body, want)
		}
	}
	if len(f.Writes) != 0 {
		t.Errorf("a refused subscription wrote %v", f.Writes)
	}
	for _, ok := range []string{`{"url": ""}`, `{"url": "http://x/y", "scheme": "none"}`, `{"url": "https://h/x", "fault": "redeliver", "secret": "s"}`} {
		if res := call(t, f, "POST /api/webhooks", ok); res.Status != 0 {
			t.Errorf("%s refused: %s", ok, res.Body)
		}
	}
	if res := call(t, f, "POST /api/webhooks", `{}`); res.Status != 400 {
		t.Errorf("a subscription with no url: status %d, want a refusal", res.Status)
	}
}

// A start is checked whole: a refused topic, id or count writes no field and leaves
// the room reading as it did, and a topic alone is refused in the engine's validation
// words.
func TestAStartIsCheckedWholeAndLeavesTheRoomAsItWas(t *testing.T) {
	for _, tc := range []struct{ name, body, want string }{
		{"a topic of markup", `{"room": "r1", "id": "m-1", "topic": "<b>x</b>"}`, `{"error":"validation failed","fields":[{"path":"status.rooms.r1.topic","value":"\u003cb\u003ex\u003c/b\u003e","pattern":"^[A-Za-z0-9 .,'-]{0,64}$"}]}`},
		{"an id with a space", `{"room": "r1", "id": "m 1"}`, `status.rooms.r1.meeting`},
		{"a count of four digits", `{"room": "r1", "id": "m-1", "participants": 1000}`, `status.rooms.r1.participants`},
		{"a negative count", `{"room": "r1", "id": "m-1", "participants": -1}`, `"value":"-1"`},
		{"no id", `{"room": "r1"}`, `\u003cno value\u003e`},
		{"a room with a dot", `{"room": "a.b", "id": "m-1"}`, `state path segment`},
		{"no room", `{"id": "m-1"}`, `state path segment`},
		{"an id that is a number", `{"room": "r1", "id": 5}`, `id must be text`},
	} {
		f := subscribed(t)
		before := len(f.Writes)
		res := call(t, f, "POST /api/rooms/meetings/start", tc.body)
		if res.Status != 400 || !strings.Contains(string(res.Body.([]byte)), tc.want) || len(f.Writes) != before || len(f.Posts) != 0 {
			t.Errorf("%s: status %d, body %s, %d writes, %d posts; want a 400 naming %s that changes and posts nothing", tc.name, res.Status, res.Body, len(f.Writes)-before, len(f.Posts), tc.want)
		}
	}
	f := subscribed(t)
	call(t, f, "POST /api/rooms/meetings/start", `{"room": "r1", "id": "m-1"}`)
	if f.Read("status.rooms.r1.participants") != int64(1) || f.Read("status.rooms.r1.state") != "in-call" || f.Read("status.rooms.r1.topic") != "" {
		t.Errorf("a start with the defaults left %v %v %q", f.Read("status.rooms.r1.participants"), f.Read("status.rooms.r1.state"), f.Read("status.rooms.r1.topic"))
	}
}

// Ending clears what the meeting held; joining and leaving set the headcount after,
// a join defaulting to one and a leave to none; a component's status is stamped and posted.
func TestEndJoinLeaveAndComponentStatus(t *testing.T) {
	f := subscribed(t)
	call(t, f, "POST /api/rooms/meetings/start", `{"room": "r1", "id": "m-1", "participants": 4, "topic": "Sync"}`)
	call(t, f, "POST /api/rooms/participants/join", `{"room": "r1"}`)
	if f.Read("status.rooms.r1.participants") != int64(1) {
		t.Errorf("a join with no count left %v, want one", f.Read("status.rooms.r1.participants"))
	}
	call(t, f, "POST /api/rooms/participants/leave", `{"room": "r1"}`)
	if f.Read("status.rooms.r1.participants") != int64(0) {
		t.Errorf("a leave with no count left %v, want none", f.Read("status.rooms.r1.participants"))
	}
	call(t, f, "POST /api/rooms/meetings/end", `{"room": "r1"}`)
	for path, want := range map[string]any{"state": "idle", "meeting": "", "participants": int64(0), "topic": "", "start": int64(0)} {
		if got := f.Read("status.rooms.r1." + path); got != want {
			t.Errorf("after an end %s = %v, want %v", path, got, want)
		}
	}
	call(t, f, "POST /api/devices/status", `{"device": "zd-spare-bar", "room": "zr-boardroom-b", "status": "offline"}`)
	if f.Read("status.devices.zd-spare-bar.status") != "offline" || f.Read("status.devices.zd-spare-bar.last_seen") != f.Clock.Unix() {
		t.Errorf("device = %v seen %v", f.Read("status.devices.zd-spare-bar.status"), f.Read("status.devices.zd-spare-bar.last_seen"))
	}
	// The meeting and participant posts are the reference's envelope, the room
	// the meeting's host; the component status post is the platform's own.
	var events []string
	for _, p := range f.Posts {
		if p.Headers["X-UCC-Event"] == "device.status.changed" {
			if !strings.Contains(string(p.Body), `"event":"device.status.changed","room_id":"zr-boardroom-b","device_id":"zd-spare-bar","status":"offline"`) {
				t.Errorf("component post = %s", p.Body)
			}
			continue
		}
		m := readMeetingPost(t, p.Body)
		if m.Host != "r1" || m.NamesRoom || m.UUID != "m-1" {
			t.Errorf("%s post = %+v from %s", p.Headers["X-UCC-Event"], m, p.Body)
		}
		if strings.HasPrefix(m.Event, "meeting.participant_") && m.Participant == "" {
			t.Errorf("%s names no participant: %s", m.Event, p.Body)
		}
		events = append(events, p.Headers["X-UCC-Event"]+"="+m.Event)
	}
	if got := strings.Join(events, ","); got != "room.meeting.started=meeting.started,room.participant.joined=meeting.participant_joined,room.participant.left=meeting.participant_left,room.meeting.ended=meeting.ended" {
		t.Errorf("posts = %s", got)
	}
	if res := call(t, f, "POST /api/devices/status", `{"device": "zd-spare-bar", "status": "asleep"}`); res.Status != 400 {
		t.Errorf("an unknown device status: %d", res.Status)
	}
}

// A room is added idle, and adding a room the account already knows changes
// nothing: it keeps its call, or the offline it reads while its codec or bar is
// unplugged (#3966).
func TestAddingARoomKeepsItsCall(t *testing.T) {
	f := spectest.NewFake(Spec(), Name)
	call(t, f, "POST /api/rooms", `{"id": "hq-conf-1"}`)
	call(t, f, "POST /api/rooms", `{"id": "zr-huddle-north"}`)
	if f.Read("status.rooms.hq-conf-1.state") != "idle" || f.Read("status.rooms.zr-huddle-north.state") != "in-call" {
		t.Errorf("added %v, kept %v", f.Read("status.rooms.hq-conf-1.state"), f.Read("status.rooms.zr-huddle-north.state"))
	}
	_ = f.Write("status.rooms.hq-conf-1.state", "offline")
	if res := call(t, f, "POST /api/rooms", `{"id": "hq-conf-1"}`); res.Status >= 300 {
		t.Errorf("adding a known offline room: %d %s", res.Status, res.Body)
	}
	if got := f.Read("status.rooms.hq-conf-1.state"); got != "offline" {
		t.Errorf("an offline room added again reads %v, want offline kept", got)
	}
	if res := call(t, f, "POST /api/rooms", `{"id": "a.b"}`); res.Status != 400 {
		t.Errorf("a room id with a dot: %d", res.Status)
	}
}

// rooms is a world of two placed rooms the calendar holds a meeting in.
type rooms struct {
	spec.Rooms
	meeting map[string]calendar.Entry
	offline map[string]bool
	books   map[string]behave.Bookings
	listed  []spec.ListedComponent
}

func (r rooms) Listed() []spec.ListedComponent { return r.listed }

func (rooms) Served() []spec.ServedRoom {
	return []spec.ServedRoom{{System: "sys-a", Site: "hq", Building: "tower", Room: "r1", Label: "Curie"}, {System: "sys-b", Site: "hq", Building: "tower", Room: "r2"}}
}
func (rooms) Place(system string) (calendar.Room, bool) {
	switch system {
	case "sys-a":
		return calendar.Room{Site: "hq", Building: "tower", Room: "r1"}, true
	case "sys-b":
		return calendar.Room{Site: "hq", Building: "tower", Room: "r2"}, true
	}
	return calendar.Room{}, false
}
func (r rooms) MeetingNow(c calendar.Room) (calendar.Entry, bool) {
	e, ok := r.meeting[c.Room]
	return e, ok
}
func (r rooms) Bookings(c calendar.Room) behave.Bookings { return r.books[c.Room] }
func (r rooms) Offline(system string) bool               { return r.offline[system] }

func runCalendar(f *spectest.Fake) {
	for _, ch := range Spec().Ticks[0].Run(f, spec.TickContext{Now: f.Clock}) {
		_ = f.Write(ch.Path, ch.Value)
	}
}

// A room is on the account because something in it is signed in to the platform
// (#3760): a sign's room, which holds nothing the platform manages, is not one of
// its rooms, so no room waits for a match that can never come.
func TestTheAccountHoldsOnlyRoomsWithAManagedComponent(t *testing.T) {
	f := spectest.NewFake(Spec(), Name)
	f.RoomsRead = rooms{listed: []spec.ListedComponent{
		{ID: "dev-a", Name: "bar", Type: "bar", System: "sys-a"},
		{ID: "dev-b", Name: "camera", Type: "camera", System: "sys-b"},
	}}
	runCalendar(f)
	held, _ := f.Read(pathRooms).(map[string]any)
	if _, ok := held["sys-a"]; !ok {
		t.Errorf("the room with a bar is not on the account: %v", held)
	}
	if _, ok := held["sys-b"]; ok {
		t.Errorf("the room with only a camera is on the account: %v", held)
	}
}

// The calendar tick reads each placed room off the calendar and announces a boundary
// once subscribed: nothing for a room it has just learned, a started when a meeting
// begins, an ended when it ends, and a room it does not place keeps its state.
func TestTheCalendarTickReadsRoomsAndAnnouncesBoundaries(t *testing.T) {
	start := time.Date(2026, 11, 3, 9, 0, 0, 0, time.UTC)
	held := calendar.MeetingEntry(start, start.Add(time.Hour), calendar.Room{Site: "hq", Building: "tower", Room: "r1"}, calendar.Meeting{Actual: 3, Organizer: "Quinn", Outcome: calendar.OutcomeHeld})
	noShow := calendar.MeetingEntry(start, start.Add(time.Hour), calendar.Room{Site: "hq", Building: "tower", Room: "r2"}, calendar.Meeting{Outcome: calendar.OutcomeNoShow, Organizer: "Gray"})
	w := rooms{meeting: map[string]calendar.Entry{"r1": held, "r2": noShow}, offline: map[string]bool{}, books: map[string]behave.Bookings{
		"r1": {Booked: true, State: "booked", Now: &behave.Booking{Organizer: "Quinn", SlotStart: 100, SlotEnd: 200}, Next: &behave.Booking{Organizer: "Gray", SlotStart: 300}},
	}}
	f := subscribed(t)
	call(t, f, "POST /api/rooms", `{"id": "hq-added"}`)
	f.RoomsRead = w
	runCalendar(f)
	if f.Read("status.rooms.hq-added.state") != "idle" {
		t.Errorf("a room a route added lost its state: %v", f.Read("status.rooms.hq-added"))
	}
	if len(f.Posts) != 0 {
		t.Fatalf("a room just learned was announced: %s", f.Posts[0].Body)
	}
	if f.Read("status.rooms.sys-a.state") != "in-call" || f.Read("status.rooms.sys-a.meeting") != "m-"+itoa(start.Unix())+"-sys-a" || f.Read("status.rooms.sys-a.participants") != int64(3) || f.Read("status.rooms.sys-a.topic") != "Meeting hosted by Quinn" {
		t.Errorf("sys-a reads %v", f.Read("status.rooms.sys-a"))
	}
	if f.Read("status.rooms.sys-a.name") != "Curie" || f.Read("status.rooms.sys-b.name") != "r2" || f.Read("status.rooms.sys-b.state") != "idle" {
		t.Errorf("names %v %v, a no-show reads %v", f.Read("status.rooms.sys-a.name"), f.Read("status.rooms.sys-b.name"), f.Read("status.rooms.sys-b.state"))
	}
	// Who booked the meeting hosts it; the booking itself is the scheduling
	// platform's to report, and the room holds none (#2865).
	if f.Read("status.rooms.sys-a.host") != "Quinn" || f.Read("status.rooms.sys-a.location") != "tower" || f.Read("status.rooms.sys-a.booking") != nil {
		t.Errorf("sys-a holds host %v, location %v, booking %v", f.Read("status.rooms.sys-a.host"), f.Read("status.rooms.sys-a.location"), f.Read("status.rooms.sys-a.booking"))
	}
	// The rooms come from the world (#2932): the dev fleet's fixture rooms are
	// gone once a world places any, and a room a route added is kept.
	if f.Read("status.rooms.zr-boardroom-b") != nil || f.Read("status.rooms.zr-huddle-north") != nil {
		t.Errorf("a fixture room outlived the world's rooms: %v", f.Read("status.rooms"))
	}
	// The meeting ends: the tick announces it, once.
	w.meeting = map[string]calendar.Entry{}
	f.RoomsRead = w
	runCalendar(f)
	if len(f.Posts) != 1 || f.Posts[0].Headers["X-UCC-Event"] != "room.meeting.ended" {
		t.Fatalf("the end was announced as %+v", f.Posts)
	}
	if m := readMeetingPost(t, f.Posts[0].Body); m.Event != "meeting.ended" || m.Host != "sys-a" || m.UUID != "m-"+itoa(start.Unix())+"-sys-a" || m.NamesRoom {
		t.Fatalf("the end was announced as %+v", m)
	}
	runCalendar(f)
	if len(f.Posts) != 1 {
		t.Errorf("the end was announced again: %d posts", len(f.Posts))
	}
	// A new meeting: a started post names the meeting.
	w.meeting = map[string]calendar.Entry{"r1": held}
	f.RoomsRead = w
	runCalendar(f)
	if len(f.Posts) != 2 {
		t.Fatalf("the start was announced as %+v", f.Posts)
	}
	if m := readMeetingPost(t, f.Posts[1].Body); m.Event != "meeting.started" || m.Host != "sys-a" || m.Topic != "Meeting hosted by Quinn" || m.NamesRoom {
		t.Errorf("the start was announced as %+v", m)
	}
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }

// A room whose codec or bar is unplugged reads offline, and keeps its meeting.
func TestAnUnpluggedRoomReadsOffline(t *testing.T) {
	f := spectest.NewFake(Spec(), Name)
	f.RoomsRead = rooms{offline: map[string]bool{"sys-a": true}}
	runCalendar(f)
	if f.Read("status.rooms.sys-a.state") != "offline" || f.Read("status.rooms.sys-b.state") != "idle" {
		t.Errorf("states %v %v", f.Read("status.rooms.sys-a.state"), f.Read("status.rooms.sys-b.state"))
	}
}

// The room list answers the reference's shape (#2865): each room's id twice (id and
// room_id), name, location, activation code, tags and its status in the reference's
// words (Available, InMeeting, Offline), and no booking: a room with no name is
// named by its id.
func TestTheRoomListReadsEachRoomAsThePlatformDoes(t *testing.T) {
	f := spectest.NewFake(Spec(), Name)
	_ = f.Write("status.rooms.hq-new.state", "offline")
	res := route(t, "GET /api/rooms").Handle(f, spec.HTTPRequest{Query: map[string]string{"page_size": "300"}})
	var doc struct {
		Rooms []map[string]any `json:"rooms"`
	}
	if err := json.Unmarshal(res.Body.([]byte), &doc); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, res.Body)
	}
	got := map[string]string{}
	for _, r := range doc.Rooms {
		got[r["id"].(string)] = fmt.Sprintf("%v/%v", r["status"], r["name"])
		if r["room_id"] != r["id"] || len(fmt.Sprint(r["activation_code"])) != 19 || r["tag_ids"] == nil {
			t.Errorf("room %v lacks the reference's fields", r)
		}
		if _, ok := r["booking"]; ok {
			t.Errorf("room %v carries a booking", r["id"])
		}
	}
	for id, want := range map[string]string{"hq-new": "Offline/hq-new", "zr-huddle-north": "InMeeting/Huddle North", "zr-boardroom-a": "Available/Boardroom A"} {
		if got[id] != want {
			t.Errorf("%s reads %q, want %q", id, got[id], want)
		}
	}
}

// health is a world of two placed rooms and the components the platform lists in
// them: sys-a a bar, a controller, a camera and a microphone, sys-b a codec and a
// scheduling panel.
func healthWorld(offline map[string]bool, down ...string) rooms {
	isDown := map[string]bool{}
	for _, id := range down {
		isDown[id] = true
	}
	var out []spec.ListedComponent
	for _, l := range []spec.ListedComponent{
		{ID: "dev-bar", Name: "a-bar", System: "sys-a", Type: "bar", Firmware: "2.7.3", Manufacturer: "Kestrel", Model: "Vroom 50", Address: "127.0.0.9"},
		{ID: "dev-touch", Name: "a-touch", System: "sys-a", Type: "controller", Firmware: "4.1.2", Manufacturer: "Newtron", Model: "Panel 7"},
		{ID: "dev-cam", Name: "a-cam", System: "sys-a", Type: "camera", Firmware: "1.0"},
		{ID: "dev-mic", Name: "a-mic", System: "sys-a", Type: "microphone", Firmware: "1.0"},
		{ID: "dev-codec", Name: "b-codec", System: "sys-b", Type: "codec", Firmware: "2.7.3"},
		{ID: "dev-sched", Name: "b-sched", System: "sys-b", Type: "scheduling-panel", Firmware: "3.0"},
	} {
		if isDown[l.ID] {
			l.Offline, l.Since = true, 1000
		}
		out = append(out, l)
	}
	return rooms{offline: offline, listed: out}
}

// dashboardOf is the dashboard's rooms by id.
func dashboardOf(t *testing.T, f *spectest.Fake) map[string]map[string]any {
	t.Helper()
	res := route(t, "GET /api/metrics/rooms").Handle(f, spec.HTTPRequest{Query: map[string]string{"page_size": "300"}})
	var doc struct {
		Total int              `json:"total_records"`
		Rooms []map[string]any `json:"rooms"`
	}
	if err := json.Unmarshal(res.Body.([]byte), &doc); err != nil || doc.Total != len(doc.Rooms) {
		t.Fatalf("dashboard = %+v (%v) from %s", doc, err, res.Body)
	}
	out := map[string]map[string]any{}
	for _, r := range doc.Rooms {
		out[r["id"].(string)] = r
	}
	return out
}

// The dashboard rates each room (#2865): healthy with no issue; a warning naming
// each managed component or peripheral the world has unplugged, in the reference's
// words; critical with the one issue Room is offline when its codec or bar is
// down. It names the selected camera, microphone and speaker (the room's own
// camera and microphone, else its room computer), the room computer's address, and
// the meeting the room holds.
func TestTheDashboardRatesEachRoomsHealthAndNamesItsPeripherals(t *testing.T) {
	f := spectest.NewFake(Spec(), Name)
	f.RoomsRead = healthWorld(map[string]bool{})
	runCalendar(f)
	d := dashboardOf(t, f)
	a, b := d["sys-a"], d["sys-b"]
	if a["health"] != "healthy" || len(a["issues"].([]any)) != 0 || a["status"] != "Available" {
		t.Errorf("a room with nothing down reads %v %v %v", a["health"], a["issues"], a["status"])
	}
	if a["camera"] != "a-cam" || a["microphone"] != "a-mic" || a["speaker"] != "a-bar" || a["device_ip"] != "Computer : 127.0.0.9" {
		t.Errorf("sys-a peripherals %v %v %v, address %v", a["camera"], a["microphone"], a["speaker"], a["device_ip"])
	}
	if b["camera"] != "b-codec" || b["microphone"] != "b-codec" || b["speaker"] != "b-codec" || b["location"] != "tower" || b["location_id"] == "" {
		t.Errorf("sys-b reads %v", b)
	}

	f.RoomsRead = healthWorld(map[string]bool{"sys-b": true}, "dev-touch", "dev-cam", "dev-sched")
	runCalendar(f)
	d = dashboardOf(t, f)
	if a := d["sys-a"]; a["health"] != "warning" || fmt.Sprint(a["issues"]) != "[Selected camera has disconnected Room Controller disconnected]" {
		t.Errorf("sys-a with its controller and camera down reads %v %v", a["health"], a["issues"])
	}
	if b := d["sys-b"]; b["health"] != "critical" || fmt.Sprint(b["issues"]) != "[Room is offline Scheduling Display disconnected]" || b["status"] != "Offline" {
		t.Errorf("an offline room reads %v %v %v", b["health"], b["issues"], b["status"])
	}
}

// An offline room keeps the issues it had (#2865 review): the room's own issue
// leads, a camera still unplugged stays an issue, so the camera reads disconnected
// throughout and no clearing is posted for a camera that never came back.
func TestAnOfflineRoomKeepsTheIssuesItHad(t *testing.T) {
	f := spectest.NewFake(Spec(), Name)
	f.RoomsRead = healthWorld(map[string]bool{})
	runCalendar(f)
	call(t, f, "POST /api/webhooks", `{"url": "https://hooks.example/ucc", "scheme": "hmac", "secret": "k"}`)
	f.RoomsRead = healthWorld(map[string]bool{}, "dev-cam")
	runCalendar(f)
	f.RoomsRead = healthWorld(map[string]bool{"sys-a": true}, "dev-cam", "dev-bar")
	runCalendar(f)
	if a := dashboardOf(t, f)["sys-a"]; fmt.Sprint(a["issues"]) != "[Room is offline Selected camera has disconnected]" || a["health"] != "critical" {
		t.Errorf("the offline room reads %v %v", a["health"], a["issues"])
	}
	for _, p := range f.Posts {
		if strings.Contains(string(p.Body), "reconnected") {
			t.Errorf("a clearing was posted for a camera still unplugged: %s", p.Body)
		}
	}
	if len(f.Posts) != 2 {
		t.Errorf("posts = %d, want the camera's issue and the room's", len(f.Posts))
	}
}

// A room left out of every list posts nothing. What changed in it meanwhile is
// posted once it is back, so no issue stays open for good (#3756).
func TestARoomLeftOutPostsItsIssueChangesOnceItIsBack(t *testing.T) {
	f := spectest.NewFake(Spec(), Name)
	leave := func(rooms string) { call(t, f, "POST /api/rooms/left-out", `{"rooms": "`+rooms+`"}`) }
	tick := func(offline ...string) {
		f.RoomsRead = healthWorld(map[string]bool{}, offline...)
		runCalendar(f)
	}
	tick()
	call(t, f, "POST /api/webhooks", `{"url": "https://hooks.example/ucc", "scheme": "hmac", "secret": "k"}`)
	posted := func(when string, want ...string) {
		t.Helper()
		var got []string
		for _, p := range f.Posts {
			for _, word := range []string{"has disconnected", "reconnected"} {
				if strings.Contains(string(p.Body), word) {
					got = append(got, word)
				}
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: the camera's posts are %q, want %q", when, got, want)
		}
	}
	tick("dev-cam")
	posted("the camera unplugged", "has disconnected")
	leave("sys-a")
	tick()
	tick()
	posted("plugged in again while the room is left out", "has disconnected")
	leave("")
	tick()
	posted("the room is back", "has disconnected", "reconnected")

	leave("sys-a")
	tick("dev-cam")
	leave("")
	tick("dev-cam")
	posted("unplugged while it was left out", "has disconnected", "reconnected", "has disconnected")
}

// The dashboard page carries every room's peripherals (#2865, the extension the
// reference README names): each camera and microphone of its own, its room
// computer's built-in camera and microphone where it has none, and the room
// computer's speaker, each by id, name and the list it is on, Offline while
// unplugged. A room with two cameras lists both.
func TestTheDashboardListsEveryPeripheralOfEachRoom(t *testing.T) {
	f := spectest.NewFake(Spec(), Name)
	w := healthWorld(map[string]bool{}, "dev-cam2")
	w.listed = append(w.listed, spec.ListedComponent{ID: "dev-cam2", Name: "a-cam-2", System: "sys-a", Type: "camera", Offline: true, Since: 5})
	f.RoomsRead = w
	runCalendar(f)
	res := route(t, "GET /api/metrics/rooms").Handle(f, spec.HTTPRequest{Query: map[string]string{"page_size": "300"}})
	var doc struct {
		Peripherals []struct {
			RoomID                 string `json:"room_id"`
			ID, Name, Kind, Status string
		} `json:"peripherals"`
	}
	if err := json.Unmarshal(res.Body.([]byte), &doc); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, p := range doc.Peripherals {
		got[p.ID] = p.RoomID + " " + p.Kind + " " + p.Name + " " + p.Status
	}
	want := map[string]string{
		"dev-cam":              "sys-a camera a-cam Online",
		"dev-cam2":             "sys-a camera a-cam-2 Offline",
		"dev-mic":              "sys-a microphone a-mic Online",
		"dev-bar-speaker":      "sys-a speaker a-bar Online",
		"dev-codec-camera":     "sys-b camera b-codec Online",
		"dev-codec-microphone": "sys-b microphone b-codec Online",
		"dev-codec-speaker":    "sys-b speaker b-codec Online",
	}
	if len(got) != len(want) {
		t.Fatalf("peripherals = %v, want %v", got, want)
	}
	for id, v := range want {
		if got[id] != v {
			t.Errorf("%s = %q, want %q", id, got[id], v)
		}
	}
}

// The dashboard carries the meeting a room holds on the list (the extension the
// reference README names) and on the room's details, empty when it holds none.
func TestTheDashboardCarriesEachRoomsLiveMeeting(t *testing.T) {
	f := spectest.NewFake(Spec(), Name)
	start := f.Clock.Add(-75 * time.Minute)
	held := calendar.MeetingEntry(start, start.Add(2*time.Hour), calendar.Room{Site: "hq", Building: "tower", Room: "r1"}, calendar.Meeting{Actual: 4, Organizer: "Quinn", Outcome: calendar.OutcomeHeld})
	w := healthWorld(map[string]bool{})
	w.meeting = map[string]calendar.Entry{"r1": held}
	f.RoomsRead = w
	runCalendar(f)
	lm := dashboardOf(t, f)["sys-a"]["live_meeting"].(map[string]any)
	if lm["topic"] != "Meeting hosted by Quinn" || lm["host"] != "Quinn" || lm["participants"] != float64(4) || lm["duration"] != "01:15" || lm["start_time"] != start.UTC().Format(time.RFC3339) {
		t.Errorf("live meeting = %v", lm)
	}
	if idle := dashboardOf(t, f)["sys-b"]["live_meeting"].(map[string]any); idle["topic"] != "" || idle["participants"] != float64(0) {
		t.Errorf("an idle room's live meeting = %v", idle)
	}
	res := route(t, "GET /api/metrics/rooms/{id}").Handle(f, spec.HTTPRequest{Params: map[string]string{"id": "sys-a"}})
	var detail map[string]any
	if err := json.Unmarshal(res.Body.([]byte), &detail); err != nil || detail["live_meeting"].(map[string]any)["topic"] != "Meeting hosted by Quinn" || detail["past_meetings"] == nil {
		t.Errorf("detail = %s (%v)", res.Body, err)
	}
	if res := route(t, "GET /api/metrics/rooms/{id}").Handle(f, spec.HTTPRequest{Params: map[string]string{"id": "nowhere"}}); res.Status != 404 || !strings.Contains(string(res.Body.([]byte)), "Room not found: nowhere") {
		t.Errorf("an unknown room = %d %s", res.Status, res.Body)
	}
}

// A room's list of managed components names them alone (#2865): the room
// computer and the controller, each with its type, model, manufacturer, version and
// address, never the camera or the microphone, which are the room's peripherals.
func TestARoomsManagedComponentsAreItsComputerAndPanels(t *testing.T) {
	f := spectest.NewFake(Spec(), Name)
	f.RoomsRead = healthWorld(map[string]bool{}, "dev-touch")
	runCalendar(f)
	res := route(t, "GET /api/rooms/{id}/devices").Handle(f, spec.HTTPRequest{Params: map[string]string{"id": "sys-a"}})
	var doc struct {
		Components []map[string]any `json:"devices"`
	}
	if err := json.Unmarshal(res.Body.([]byte), &doc); err != nil || len(doc.Components) != 2 {
		t.Fatalf("devices = %s (%v)", res.Body, err)
	}
	bar, touch := doc.Components[0], doc.Components[1]
	if bar["device_type"] != "Room Computer" || bar["device_model"] != "Vroom 50" || bar["device_manufacturer"] != "Kestrel" || bar["app_version"] != "2.7.3" || bar["ip_address"] != "127.0.0.9" || bar["status"] != "Online" || bar["room_name"] != "Curie" {
		t.Errorf("the bar reads %v", bar)
	}
	if touch["device_type"] != "Controller" || touch["status"] != "Offline" {
		t.Errorf("the controller reads %v", touch)
	}
	if res := route(t, "GET /api/rooms/{id}/devices").Handle(f, spec.HTTPRequest{Params: map[string]string{"id": "nowhere"}}); res.Status != 404 {
		t.Errorf("an unknown room = %d", res.Status)
	}
}

// Once subscribed, the calendar tick posts a room issue post in the reference's shape
// for each issue that appears and clears it in the words that clear it (#2865); a
// room it learns, or an issue it held before it was subscribed, is learned quietly.
func TestTheCalendarTickPostsEachIssueAsItAppearsAndClears(t *testing.T) {
	f := spectest.NewFake(Spec(), Name)
	f.RoomsRead = healthWorld(map[string]bool{}, "dev-cam")
	runCalendar(f)
	call(t, f, "POST /api/webhooks", `{"url": "https://hooks.example/ucc", "scheme": "hmac", "secret": "k"}`)
	runCalendar(f)
	if len(f.Posts) != 0 {
		t.Fatalf("an issue held before the subscription was posted: %s", f.Posts[0].Body)
	}
	f.RoomsRead = healthWorld(map[string]bool{}, "dev-cam", "dev-touch")
	runCalendar(f)
	f.RoomsRead = healthWorld(map[string]bool{}, "dev-touch")
	runCalendar(f)
	runCalendar(f)
	if len(f.Posts) != 2 {
		t.Fatalf("posts = %d, want the controller's alert and the camera's clearing", len(f.Posts))
	}
	type alert struct {
		Event   string `json:"event"`
		TS      int64  `json:"event_ts"`
		Payload struct {
			Account string `json:"account_id"`
			Object  struct {
				ID, Issue, RoomName string
				Kind                int `json:"alert_kind"`
				Type                int `json:"alert_type"`
				Component           int `json:"component"`
			} `json:"object"`
		} `json:"payload"`
	}
	var got []alert
	for _, p := range f.Posts {
		var a alert
		if err := json.Unmarshal(p.Body, &a); err != nil || p.Headers["X-UCC-Event"] != "room.issue" || a.Event != "room.issue" {
			t.Fatalf("post %s %v: %v", p.Body, p.Headers, err)
		}
		got = append(got, a)
	}
	if o := got[0].Payload.Object; o.ID != "sys-a" || o.Issue != "Room Controller disconnected" || o.Kind != 1 || o.Type != 1 || o.Component != 2 || got[0].TS != f.Clock.UnixMilli() {
		t.Errorf("the controller's alert = %+v", got[0])
	}
	if o := got[1].Payload.Object; o.Issue != "Selected camera is reconnected" || o.Kind != 2 || o.Type != 2 || o.Component != 5 {
		t.Errorf("the camera's clearing = %+v", got[1])
	}
}

// components merge the world's listing (online, or offline since the arbiter had the
// component unplugged) with the components the platform holds that no room places, in id
// order, a held component seen now when it holds no time.
type listing struct{ spec.Rooms }

func (listing) Listed() []spec.ListedComponent {
	return []spec.ListedComponent{
		{ID: "dev-a", Name: "a-codec", System: "sys-a", Type: "codec", Firmware: "2.7", Manufacturer: "Kestrel", Model: "Vroom 50"},
		{ID: "dev-b", Name: "b-bar", System: "sys-a", Type: "bar", Firmware: "2.7", Offline: true, Since: 1234},
		{ID: "dev-c", Name: "a-cam", System: "sys-a", Type: "camera", Firmware: "1.0"},
	}
}

func TestTheComponentListMergesTheWorldAndWhatThePlatformHolds(t *testing.T) {
	f := spectest.NewFake(Spec(), Name)
	call(t, f, "POST /api/devices/status", `{"device": "hq-reported", "room": "sys-a", "status": "offline"}`)
	_ = f.Write("status.devices.hq-mic.type", "microphone")
	f.RoomsRead = listing{}
	res := route(t, "GET /api/devices").Handle(f, spec.HTTPRequest{Query: map[string]string{"page_size": "4"}})
	var doc struct {
		Components []struct {
			ID       string `json:"device_id"`
			Status   int    `json:"device_status"`
			Type     int    `json:"device_type"`
			Seen     string `json:"last_online"`
			Model    string `json:"model"`
			Vendor   string `json:"vendor"`
			Version  string `json:"app_version"`
			RoomID   string `json:"room_id"`
			Enrolled bool   `json:"enrolled_in_management"`
		} `json:"devices"`
		Next string `json:"next_page_token"`
	}
	if err := json.Unmarshal(res.Body.([]byte), &doc); err != nil || len(doc.Components) != 4 || doc.Next != "" {
		t.Fatalf("devices = %+v (%v) from %s", doc, err, res.Body)
	}
	// The world's managed components and one a route reported, never a
	// microphone (a peripheral) nor the dev fleet's fixture components once a
	// world lists any (#2932) but the spare bar nobody added (#3760), each in the reference's numbers.
	now := f.Clock.UTC().Format(time.RFC3339)
	for i, want := range []struct {
		id           string
		status, kind int
		seen         string
	}{{"dev-a", 1, 0, now}, {"dev-b", 0, 0, "1970-01-01T00:20:34Z"}, {"hq-reported", 0, 0, now}} {
		if g := doc.Components[i]; g.ID != want.id || g.Status != want.status || g.Type != want.kind || g.Seen != want.seen || !g.Enrolled {
			t.Errorf("device %d = %+v, want %+v", i, g, want)
		}
	}
	if g := doc.Components[0]; g.Model != "Vroom 50" || g.Vendor != "Kestrel" || g.Version != "2.7" || g.RoomID != "sys-a" {
		t.Errorf("the codec reads %+v", g)
	}
}

// The dashboard lists every room by name and id, a room with no name by its id and
// one with no state as idle, and escapes what the account holds.
func TestTheDashboardListsTheRoomsAndEscapesThem(t *testing.T) {
	f := spectest.NewFake(Spec(), Name)
	_ = f.Write("status.rooms.hq-bare.meeting", "m")
	_ = f.Write("status.rooms.hq-evil.name", "<script>x</script>")
	page := string(route(t, "GET /").Handle(f, spec.HTTPRequest{}).Body.([]byte))
	for _, want := range []string{`<span class="k">Boardroom A (zr-boardroom-a)</span><span>idle</span>`, `<span class="k">hq-bare (hq-bare)</span><span>idle</span>`, `&lt;script&gt;x&lt;/script&gt; (hq-evil)`, "// apiURL() resolves"} {
		if !strings.Contains(page, want) {
			t.Errorf("the dashboard lacks %q", want)
		}
	}
	if strings.Contains(page, "<script>x</script>") {
		t.Error("a room name reached the page unescaped")
	}
}

// The family declares the webhook face the simulator subscribes it through.
func TestTheFamilyDeclaresItsWebhookFace(t *testing.T) {
	cat, err := spec.NewCatalog(Spec())
	if err != nil {
		t.Fatal(err)
	}
	r, _ := cat.ForProduct(Name)
	w := r.Definition.WebhookFace()
	if w == nil || w.Subscribe != "/api/webhooks" || w.Driver != "ucc-webhook" || w.Provision != "/api/rooms" || r.Definition.PushFace() != nil {
		t.Errorf("webhook face = %+v", w)
	}
}

// The account answers its own id, the one its posts name, which is what tells
// this service from another account of the same platform (#4039).
func TestTheAccountAnswersItsOwnID(t *testing.T) {
	var doc struct {
		ID string `json:"id"`
	}
	res := route(t, "GET /api/account").Handle(spectest.NewFake(Spec(), Name), spec.HTTPRequest{})
	if err := json.Unmarshal(res.Body.([]byte), &doc); err != nil || doc.ID != account {
		t.Errorf("account = %s (%v), want %s", res.Body, err, account)
	}
}
