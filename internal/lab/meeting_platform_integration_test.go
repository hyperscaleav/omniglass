//go:build labintegration

package lab

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/lab/scenario"
	"github.com/hyperscaleav/omniglass/internal/labcheck"
	"github.com/hyperscaleav/omniglass/sim/calendar"
	"github.com/hyperscaleav/omniglass/sim/calendar/caltest"
	"github.com/hyperscaleav/omniglass/sim/world"
)

// The fleet's one meeting platform is a managing component that speaks for every room and
// lists every device (#2790, ADR-1282): on a corporate lab, one poll of its
// paged room list lands each room's call state and headcount on the system
// the service manages by that room's id, and one poll of its paged
// device list lands each device's platform status and firmware on the component
// the service manages by its id, all of it the calendar's and the world's own: the plan's
// scenario resolved at the same size, the world of the headquarters, and the
// calendar it implies. A signed meeting-started post lands on the system its
// room id names, and a room id and a device id no relationship names stay
// unmatched records.
func TestIntegrationCorporateMeetingPlatformFansOut(t *testing.T) {
	ctx := context.Background()
	const systems = 20
	// pageOfDevices is the device page the driver declares (ucc-rooms, 20 a page).
	const pageOfDevices = 20
	m, err := scenario.Shipped("corporate")
	if err != nil {
		t.Fatal(err)
	}
	cat, err := scenario.ShippedCatalog()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := scenario.Resolve(m, cat, systems)
	if err != nil {
		t.Fatal(err)
	}
	w, err := scenario.SiteWorld(m, cat, plan, "hq")
	if err != nil {
		t.Fatal(err)
	}
	cal := w.Calendar()
	if cal == nil {
		t.Fatal("the corporate world holds no calendar")
	}
	var managedBy string
	var covers []string
	for _, svc := range w.Services {
		if svc.Webhook && svc.Polled {
			managedBy = svc.Name
			for _, c := range svc.Covers {
				covers = append(covers, c.System)
			}
		}
	}
	// The platform covers every room of every site, each room once: a sign
	// that shares a conference room's room is not covered again (#3000).
	rooms := map[string]bool{}
	for _, st := range plan.Sites {
		for _, sy := range st.Systems {
			rooms[sy.Room] = true
		}
	}
	if managedBy == "" || len(covers) != len(rooms) {
		t.Fatalf("the headquarters' world holds the meeting platform %q covering %d rooms, want it covering all %d", managedBy, len(covers), len(rooms))
	}
	// The platform lists the components it manages; a camera or a microphone
	// is a room's peripheral on it (#2865).
	var listed []world.Listing
	signedIn := map[string]bool{}
	for _, l := range w.Listed(managedBy) {
		if !scenario.PlatformManages(l.Type) {
			continue
		}
		signedIn[l.System] = true
		// The seed leaves one training room for a learner to approve (#3889), so
		// what the platform says of it lands nowhere.
		if !strings.Contains(l.System, "training-room") {
			listed = append(listed, l)
		}
	}
	// A sign's room has nothing signed in to the platform, so it lists none.
	covers = slices.DeleteFunc(covers, func(sys string) bool { return !signedIn[sys] || strings.Contains(sys, "training-room") })
	if len(listed) <= pageOfDevices {
		t.Fatalf("the world lists %d devices, want more than the %d a page holds so the poll must walk", len(listed), pageOfDevices)
	}
	sort.Strings(covers)

	// Rooms: each judged system carries the platform's call state and headcount
	// as the calendar had it. The first rooms and the last, so the list's later
	// pages (ten rooms a page) are walked too.
	var judgedRooms []string
	judgedRooms = append(judgedRooms, covers[:3]...)
	judgedRooms = append(judgedRooms, covers[len(covers)-3:]...)

	// The run is independent of the hour (#2757): the simulator's clock is
	// offset so that it starts half a minute into a held, attended meeting of
	// one judged room, whatever time it is really, so the in-meeting fan-out is
	// always exercised and a room is never idle by the hour alone. The meeting
	// is a day or more ahead of real time, so real time is never in it by luck.
	const into = 30 * time.Second
	var meetingRoom string
	var meeting calendar.Entry
	from := time.Now().Add(24 * time.Hour).Truncate(time.Hour)
	for _, sys := range judgedRooms {
		at, _ := w.PlaceSystem(sys)
		for _, e := range cal.Entries(at.CalRoom(), from, from.Add(10*24*time.Hour), calendar.MeetingKinds) {
			mt := caltest.M(e)
			if mt.Origin != calendar.OriginBooked || mt.Outcome != calendar.OutcomeHeld || mt.Actual < 2 || e.End.Sub(e.Start) < 55*time.Minute {
				continue
			}
			if len(cal.Entries(at.CalRoom(), e.Start.Add(-time.Hour), e.End.Add(time.Hour), calendar.ProblemKinds)) > 0 {
				continue
			}
			if meetingRoom == "" || e.Start.Before(meeting.Start) {
				meetingRoom, meeting = sys, e
			}
		}
	}
	if meetingRoom == "" {
		t.Fatal("the plan's calendar holds no long, held, attended meeting in a judged room in the next ten days")
	}
	offset := time.Until(meeting.Start.Add(into)).Round(time.Second)
	t.Logf("%s: the offset %v puts the simulator %v into a meeting of %d", meetingRoom, offset, into, caltest.M(meeting).Actual)
	base, client := startCorporateLabWith(t, "meeting", systems, "--sim-clock-offset", offset.String())

	get := func(path string, into any) error { return getJSON(ctx, client, base+"/api/v1"+path, into) }
	type series struct {
		Samples []struct {
			TS    time.Time `json:"ts"`
			Value any       `json:"value"`
		} `json:"samples"`
	}
	read := func(path string) series {
		var s series
		deadline := time.Now().Add(8 * time.Minute)
		for {
			if err := get(path, &s); err == nil && len(s.Samples) > 0 {
				return s
			}
			if time.Now().After(deadline) {
				t.Fatalf("after eight minutes %s holds no sample", path)
			}
			time.Sleep(10 * time.Second)
		}
	}
	// occupied says whether the calendar had somebody in the room at some
	// instant in the window before ts, and the most who could have come then.
	// The sample's time is real; the simulated world's is offset from it.
	occupied := func(room calendar.Room, ts time.Time, window time.Duration) (could, couldNot bool, most int) {
		ts = ts.Add(offset)
		for at := ts.Add(-window); !at.After(ts); at = at.Add(5 * time.Second) {
			if e, ok := cal.Now(room, at, calendar.MeetingKinds); ok && caltest.M(e).Outcome != calendar.OutcomeNoShow {
				could = true
				most = max(most, caltest.M(e).Actual)
			} else {
				couldNot = true
			}
		}
		return
	}

	states := 0
	var activeSeen bool
	for _, sys := range judgedRooms {
		at, ok := w.PlaceSystem(sys)
		if !ok {
			t.Fatalf("the world places no system %s", sys)
		}
		room := at.CalRoom()
		cs := read("/systems/" + url.PathEscape(sys) + "/properties/call-state/samples?hours=1")
		for _, s := range cs.Samples {
			could, couldNot, _ := occupied(room, s.TS, 2*time.Minute)
			switch v := fmt.Sprint(s.Value); {
			case v == "active" && !could:
				t.Fatalf("the platform fanned call-state active to %s at %s with nobody in the room on the calendar in the two minutes before", sys, s.TS)
			case v == "idle" && !couldNot:
				t.Fatalf("the platform fanned call-state idle to %s at %s while the calendar had the room in a meeting throughout the two minutes before", sys, s.TS)
			}
			activeSeen = activeSeen || (sys == meetingRoom && fmt.Sprint(s.Value) == "active")
			states++
		}
		pc := read("/systems/" + url.PathEscape(sys) + "/metrics/participant-count/samples?hours=1")
		for _, s := range pc.Samples {
			_, _, most := occupied(room, s.TS, 2*time.Minute)
			if v, ok := s.Value.(float64); !ok || v < 0 || int(v) > most {
				t.Fatalf("the platform fanned participant-count %v to %s at %s, at most %d came", s.Value, sys, s.TS, most)
			}
		}
	}
	if !activeSeen {
		t.Fatalf("the platform never fanned call-state active to %s, whose calendar has it in a meeting from before the lab came up", meetingRoom)
	}

	// Devices: each judged device's component carries the platform's status
	// for it (online) and, as its app version, the version the world says it
	// reports, through the fan-out, from the first page of devices and the last.
	var judgedDevices = append(append([]string{}, idsOf(listed[:3])...), idsOf(listed[len(listed)-3:])...)
	byID := map[string]string{}
	firmware := map[string]string{}
	for _, l := range listed {
		byID[l.ID], firmware[l.ID] = l.Name, l.Firmware
	}
	for _, id := range judgedDevices {
		name := byID[id]
		ps := read("/components/" + url.PathEscape(name) + "/properties/platform-state/samples?hours=1")
		for _, s := range ps.Samples {
			if v := fmt.Sprint(s.Value); v != "online" {
				t.Fatalf("the platform fanned platform-state %s to %s at %s, want online (nothing in the lab has it unplugged)", v, name, s.TS)
			}
		}
		fw := read("/components/" + url.PathEscape(name) + "/properties/software-version/samples?hours=1")
		seen := false
		for _, s := range fw.Samples {
			seen = seen || fmt.Sprint(s.Value) == firmware[id]
		}
		if firmware[id] != "" && !seen {
			t.Fatalf("%s carries software-version samples %v, none the world's %q", name, fw.Samples, firmware[id])
		}
	}

	// A signed meeting-started post lands on the system its room id names: fire
	// the platform's own route in a room, and the system holds a call-started
	// event naming the meeting the route started (only a post of that meeting
	// can carry it).
	quiet := covers[len(covers)/2]
	var comp struct {
		ID string `json:"id"`
	}
	if err := get("/components/"+url.PathEscape(managedBy), &comp); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"room":%q,"id":"m-lab-2790","participants":3}`, quiet)
	deadline := time.Now().Add(5 * time.Minute)
	for {
		// The platform is told of its webhook endpoint when the lab subscribes it; until
		// then a start posts nowhere.
		if _, err := fireOnComponent(ctx, client, base, comp.ID, labcheck.Fire{Surface: "http-api", Method: "POST", Path: "/api/rooms/meetings/start", Body: body}); err != nil && time.Now().After(deadline) {
			t.Fatalf("firing a meeting start in %s: %v", quiet, err)
		}
		var evs struct {
			Events []map[string]any `json:"events"`
		}
		if err := get("/systems/"+url.PathEscape(quiet)+"/events?limit=200", &evs); err == nil {
			found := false
			for _, e := range evs.Events {
				found = found || (e["key"] == "call-started" && strings.Contains(fmt.Sprint(e), "m-lab-2790"))
			}
			if found {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("after five minutes %s holds no call-started event for the meeting the platform started", quiet)
		}
		time.Sleep(15 * time.Second)
	}

	// Every link above is the seed's (#3889), and what stays unmatched says what
	// the match found: nothing for the device nobody added, two components for the
	// scheduling panel whose serial number was typed on another one too, one for
	// what waits for approval in the training room, and no system for that room
	// until something in it is linked.
	var unmatched struct {
		Records []struct {
			Value string
			Match struct{ Reason string }
		} `json:"records"`
	}
	deadline = time.Now().Add(6 * time.Minute)
	for {
		spare, twice, waits, others := false, 0, 0, 0
		if err := get("/components/"+url.PathEscape(managedBy)+"/unmatched", &unmatched); err == nil {
			for _, u := range unmatched.Records {
				switch {
				case u.Value == "zd-spare-bar" && strings.HasPrefix(u.Match.Reason, "No component has serial number"):
					spare = true
				case strings.HasPrefix(u.Match.Reason, "More than one component has serial number"):
					twice++
				case strings.HasPrefix(u.Match.Reason, "One component has serial number"):
					waits++
				case strings.Contains(u.Value, "training-room") && strings.HasPrefix(u.Match.Reason, "No system has a component with"):
				default:
					others++
				}
			}
			if spare && twice <= 1 && waits == 1 && others == 0 {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("after six minutes the managing component %s holds %+v unmatched, want the device nobody added, the training room and its one first match, and at most one serial number typed twice", managedBy, unmatched.Records)
		}
		time.Sleep(10 * time.Second)
	}
	t.Logf("%s: %d call-state samples agree with the calendar over %d rooms; %d of %d devices judged; a started post landed on %s", managedBy, states, len(judgedRooms), len(judgedDevices), len(listed), quiet)
}

func idsOf(ls []world.Listing) []string {
	out := make([]string, len(ls))
	for i, l := range ls {
		out[i] = l.ID
	}
	return out
}
