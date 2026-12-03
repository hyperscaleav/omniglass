package sim

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/sim/calendar"
	"github.com/hyperscaleav/omniglass/sim/calendar/caltest"
	"github.com/hyperscaleav/omniglass/sim/world"
)

// uccWorld is a meeting platform account over a world of three rooms, each a
// system the account covers, and the lab calendar of the seed, its clock pinned
// to *at.
func uccWorld(t *testing.T, at *time.Time) (*Component, *calendar.Calendar, map[string]calendar.Room) {
	t.Helper()
	k := calTestKnobs()
	cal := calendar.New(7, func(calendar.Room) (calendar.Knobs, bool) { return k, true })
	e := shippedEngine(t)
	e.SetCalendar(cal)
	rooms := map[string]calendar.Room{}
	w := &world.World{Version: world.Version}
	site := world.Site{Name: "hq"}
	svc := world.Service{Name: "ucc-hq", Profile: "ucc-platform", Webhook: true}
	for _, n := range []string{"r1", "r2", "r3"} {
		sys := "hq-" + n
		label := uccRoomLabels[n]
		site.Rooms = append(site.Rooms, world.Room{Name: n, Label: label, Building: "tower", System: sys})
		rooms[sys] = calendar.Room{Site: "hq", Building: "tower", Room: n}
		svc.Covers = append(svc.Covers, world.Cover{System: sys, Site: "hq", Building: "tower", Room: n, Label: label})
	}
	w.Sites = []world.Site{site}
	w.Services = []world.Service{svc}
	e.SetWorld(w)
	if err := e.LoadComponents([]ComponentSnapshot{{ComponentID: "ucc-hq", Hostname: "ucc-hq", LoopbackIP: "127.0.0.1", ProfileName: "ucc-platform", Version: 1}}); err != nil {
		t.Fatal(err)
	}
	d := e.Components()[0]
	d.SetClock(func() time.Time { return *at })
	tickByName(t, d, "rooms_calendar") // the account learns its rooms from the world
	return d, cal, rooms
}

// uccRoomLabels are the names the world gives the three rooms (#2757).
var uccRoomLabels = map[string]string{"r1": "Curie", "r2": "Hopper", "r3": "Huddle 3"}

type uccRoom struct {
	Status, Meeting, Topic, Health string
	Participants                   int
	Start                          int64
}

// walkPages reads a token-paged list two at a time to its last page, handing
// each page's body to read, which returns how many records it held.
func walkPages(t *testing.T, d *Component, path string, read func([]byte) int) {
	t.Helper()
	token := ""
	for pages := 0; ; pages++ {
		target := path + "?page_size=2"
		if token != "" {
			target += "&next_page_token=" + token
		}
		body := uccCall(t, d, http.MethodGet, target, "")
		if n := read(body); n > 2 {
			t.Fatalf("a page of two of %s holds %d records", path, n)
		}
		var doc struct {
			NextPageToken string `json:"next_page_token"`
		}
		if err := json.Unmarshal(body, &doc); err != nil {
			t.Fatal(err)
		}
		if token = doc.NextPageToken; token == "" {
			return
		}
		if pages > 50 {
			t.Fatalf("%s never ends", path)
		}
	}
}

// readRoomDocs reads every room off the room list (its status) and the dashboard
// (its health and the meeting it holds), each through pages of two (#2865).
func readRoomDocs(t *testing.T, d *Component) map[string]uccRoom {
	t.Helper()
	out := map[string]uccRoom{}
	walkPages(t, d, "/api/rooms", func(body []byte) int {
		var doc struct {
			Rooms []struct{ ID, Status string }
		}
		if err := json.Unmarshal(body, &doc); err != nil {
			t.Fatal(err)
		}
		for _, r := range doc.Rooms {
			if _, dup := out[r.ID]; dup {
				t.Fatalf("room %s is on two pages", r.ID)
			}
			out[r.ID] = uccRoom{Status: r.Status}
		}
		return len(doc.Rooms)
	})
	walkPages(t, d, "/api/metrics/rooms", func(body []byte) int {
		var doc struct {
			Rooms []struct {
				ID, Health  string
				LiveMeeting struct {
					UUID, Topic  string
					StartTime    string `json:"start_time"`
					Participants int
				} `json:"live_meeting"`
			}
		}
		if err := json.Unmarshal(body, &doc); err != nil {
			t.Fatal(err)
		}
		for _, r := range doc.Rooms {
			got := out[r.ID]
			got.Health, got.Meeting, got.Topic, got.Participants = r.Health, r.LiveMeeting.UUID, r.LiveMeeting.Topic, r.LiveMeeting.Participants
			if ts, err := time.Parse(time.RFC3339, r.LiveMeeting.StartTime); err == nil {
				got.Start = ts.Unix()
			}
			out[r.ID] = got
		}
		return len(doc.Rooms)
	})
	return out
}

// The platform's room list is the lab calendar's (#2767, #2790): over a
// simulated day on a pinned clock, after every tick each room the world places
// reads InMeeting exactly when somebody is in it (a no-show reads Available),
// and its dashboard names the meeting by its start and the room and counts who
// came, all read through pages of two; a room the world does not name keeps the
// state its routes gave it. What is booked is no part of the account (#2865).
func TestTheUCCPlatformsRoomsFollowTheLabCalendar(t *testing.T) {
	day := time.Date(2026, 11, 26, 0, 0, 0, 0, time.UTC)
	at := day
	d, cal, rooms := uccWorld(t, &at)
	var inCall, noShow, walkIn int
	for i := range 24 * 60 * 4 {
		at = day.Add(time.Duration(i) * 15 * time.Second)
		tickByName(t, d, "rooms_calendar")
		if i%4 != 0 {
			continue // read the room list each minute: one read is a full walk
		}
		got := readRoomDocs(t, d)
		for sys, room := range rooms {
			e, in := held(cal, room, at)
			r := got[sys]
			if r.Status != map[bool]string{true: "InMeeting", false: "Available"}[in] || r.Health != "healthy" {
				t.Fatalf("at %s %s reads %q, want in-meeting %v", at.Format("15:04:05"), sys, r.Status, in)
			}
			wantMeeting := ""
			if in {
				wantMeeting = fmt.Sprintf("m-%d-%s", e.Start.Unix(), sys)
				inCall++
				if caltest.M(e).Origin == calendar.OriginWalkIn {
					walkIn++
				}
				if r.Participants != caltest.M(e).Actual || r.Start != e.Start.Unix() || r.Topic == "" {
					t.Fatalf("at %s %s holds %+v, want %d people from %d with a topic", at.Format("15:04:05"), sys, r, caltest.M(e).Actual, e.Start.Unix())
				}
			} else if r.Participants != 0 || r.Topic != "" || r.Start != 0 {
				t.Fatalf("at %s %s reads %+v with nobody in it", at.Format("15:04:05"), sys, r)
			}
			if r.Meeting != wantMeeting {
				t.Fatalf("at %s %s names meeting %q, want %q", at.Format("15:04:05"), sys, r.Meeting, wantMeeting)
			}
			if now, ok := cal.Now(room, at, calendar.MeetingKinds); ok && caltest.M(now).Outcome == calendar.OutcomeNoShow {
				noShow++
				if r.Status != "Available" {
					t.Fatalf("at %s %s holds a no-show and reads %+v, want available", at.Format("15:04:05"), sys, r)
				}
			}
		}
		// The account's rooms are the world's (#2932): the dev fleet's
		// fixture rooms are not listed beside them.
		if z, ok := got["zr-huddle-north"]; ok {
			t.Fatalf("at %s the dev fleet's fixture room is listed beside the world's: %+v", at.Format("15:04"), z)
		}
	}
	if inCall == 0 || noShow == 0 || walkIn == 0 {
		t.Fatalf("the day sampled %d in-meeting, %d no-show and %d walk-in room-minutes; want all", inCall, noShow, walkIn)
	}
}

// The platform tells the server when a meeting starts and ends (#2767): a
// signed room.meeting.started when a room's meeting begins and a
// room.meeting.ended when it ends, one per boundary and in order per room, a
// meeting starting as the last one ends told as the end and then the start, and
// none for the meetings already running when the account was subscribed.
func TestTheUCCPlatformPostsAMeetingsBoundaries(t *testing.T) {
	day := time.Date(2026, 11, 26, 0, 0, 0, 0, time.UTC)
	at := day.Add(8 * time.Hour)
	d, cal, rooms := uccWorld(t, &at)
	var c caught
	sub, _ := json.Marshal(map[string]string{"url": c.server(t).URL, "scheme": "hmac", "secret": "ucc-lab-signing-key"})
	uccCall(t, d, http.MethodPost, "/api/webhooks", string(sub))

	type told struct{ event, meeting string }
	want := map[string][]told{}
	last := map[string]string{} // each room's meeting at the last tick, "" for none
	sent := 0
	step := func(i int) {
		at = day.Add(8*time.Hour + time.Duration(i)*15*time.Second)
		tickByName(t, d, "rooms_calendar")
		for sys, room := range rooms {
			cur := ""
			if e, in := held(cal, room, at); in {
				cur = fmt.Sprintf("m-%d-%s", e.Start.Unix(), sys)
			}
			if i > 0 && cur != last[sys] {
				// Told one boundary a tick: the ended before the started.
				if last[sys] != "" {
					want[sys] = append(want[sys], told{"room.meeting.ended", last[sys]})
				}
				if cur != "" {
					want[sys] = append(want[sys], told{"room.meeting.started", cur})
				}
			}
			last[sys] = cur
		}
		if kind, _ := d.ReadPath("status.sim.announce.kind").(string); kind != "" {
			sent++
			c.wait(t, sent)
		}
	}
	for i := 0; i < 10*60*4+8; i++ { // 08:00 to 18:00, and a few ticks for a queued boundary
		step(i)
	}
	total := 0
	for _, w := range want {
		total += len(w)
	}
	if total < 6 {
		t.Fatalf("the calendar holds only %d boundaries in the window", total)
	}
	posts := c.wait(t, total)
	got := map[string][]told{}
	for _, p := range posts {
		var b struct{ Event, RoomID, Meeting string }
		var raw struct {
			Event   string `json:"event"`
			RoomID  string `json:"room_id"`
			Meeting string `json:"meeting"`
		}
		if err := json.Unmarshal(p.Body, &raw); err != nil {
			t.Fatalf("a post is not JSON: %v: %s", err, p.Body)
		}
		b.Event, b.RoomID, b.Meeting = raw.Event, raw.RoomID, raw.Meeting
		if p.Header.Get("X-UCC-Event") != b.Event {
			t.Errorf("post %s carries event header %q", p.Body, p.Header.Get("X-UCC-Event"))
		}
		if b.Event == "rooms.state" {
			continue
		}
		if p.Header.Get("X-UCC-Signature") == "" {
			t.Errorf("post %s is unsigned", p.Body)
		}
		got[b.RoomID] = append(got[b.RoomID], told{b.Event, b.Meeting})
	}
	for sys, w := range want {
		if fmt.Sprint(got[sys]) != fmt.Sprint(w) {
			t.Errorf("%s was told\n%v\nwant\n%v", sys, got[sys], w)
		}
	}
	for sys := range got {
		if _, ok := want[sys]; !ok {
			t.Errorf("%s was told %v with no boundary on the calendar", sys, got[sys])
		}
	}
}

// The platform lists each room by the name a company gave it (#2757), and its
// dashboard says where it is, the building and a location id, as the reference
// does (#2865); the id stays the system.
func TestTheUCCPlatformListsEachRoomByNameWithItsLocation(t *testing.T) {
	at := time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC)
	d, _, _ := uccWorld(t, &at)
	var doc struct {
		Rooms []struct {
			ID, Name, Location string
			LocationID         string `json:"location_id"`
		}
	}
	if err := json.Unmarshal(uccCall(t, d, http.MethodGet, "/api/metrics/rooms", ""), &doc); err != nil {
		t.Fatal(err)
	}
	got := map[string][2]string{}
	for _, r := range doc.Rooms {
		got[r.ID] = [2]string{r.Name, r.Location}
		if r.LocationID == "" {
			t.Errorf("room %s names no location id", r.ID)
		}
	}
	if err := json.Unmarshal(uccCall(t, d, http.MethodGet, "/api/rooms", ""), &doc); err != nil {
		t.Fatal(err)
	}
	for _, r := range doc.Rooms {
		got[r.ID] = [2]string{r.Name, got[r.ID][1]}
	}
	for n, label := range uccRoomLabels {
		if want := [2]string{label, "tower"}; got["hq-"+n] != want {
			t.Errorf("room hq-%s lists as %v, want name %q in building %q", n, got["hq-"+n], want[0], want[1])
		}
	}
}
