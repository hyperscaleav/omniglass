package sim

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/sim/calendar"
)

// uccLeftOut drives a meeting platform over the lab calendar, subscribed, and
// keeps what it posted about each room's meetings, in order (#4179).
type uccLeftOut struct {
	t     *testing.T
	d     *Component
	at    *time.Time
	rooms map[string]calendar.Room
	cal   *calendar.Calendar
	c     caught
	left  string // the rooms left out, as the last leave named them
	sent  int    // the posts the ticks so far have made
}

func newUCCLeftOut(t *testing.T, start time.Time) *uccLeftOut {
	t.Helper()
	at := start
	d, cal, rooms := uccWorld(t, &at)
	u := &uccLeftOut{t: t, d: d, at: &at, cal: cal, rooms: rooms}
	sub, _ := json.Marshal(map[string]string{"url": u.c.server(t).URL, "scheme": "hmac", "secret": "ucc-lab-signing-key"})
	uccCall(t, d, http.MethodPost, "/api/webhooks", string(sub))
	return u
}

// leave names the rooms the platform stops listing; "" lists them all again.
func (u *uccLeftOut) leave(rooms string) {
	u.t.Helper()
	uccCall(u.t, u.d, http.MethodPost, "/api/rooms/left-out", `{"rooms": "`+rooms+`"}`)
	u.left = rooms
}

// tick moves the clock, ticks once and, when the tick says it posts a boundary,
// waits for that post: delivery is off the tick, and no sleep bounds it. A tick
// that says it posts nothing has sent nothing to wait for.
func (u *uccLeftOut) tick(at time.Time) {
	u.t.Helper()
	*u.at = at
	tickByName(u.t, u.d, "rooms_calendar")
	if kind, _ := u.d.ReadPath("status.sim.announce.kind").(string); kind == "" {
		return
	}
	room, _ := u.d.ReadPath("status.sim.announce.room").(string)
	if slices.Contains(strings.Split(u.left, ","), room) {
		u.t.Errorf("the tick at %s announced %s while it was left out", at.Format("15:04:05"), room)
		return
	}
	u.sent++
	u.c.wait(u.t, u.sent)
}

// drain ticks enough for every boundary due at a time to be posted.
func (u *uccLeftOut) drain(at time.Time) {
	u.t.Helper()
	for range 4 {
		u.tick(at)
	}
}

// told checks the meeting posts about a room so far.
func (u *uccLeftOut) told(when, room string, want ...string) {
	u.t.Helper()
	u.c.mu.Lock()
	posts := slices.Clone(u.c.posts)
	u.c.mu.Unlock()
	var got []string
	for _, p := range posts {
		if event, r, meeting := readUCCPost(u.t, p); r == room {
			got = append(got, event+" "+meeting)
		}
	}
	if !slices.Equal(got, want) {
		u.t.Errorf("%s: %s was told\n%q\nwant\n%q", when, room, got, want)
	}
}

type loneMeeting struct {
	start, end       time.Time
	started, stopped string
}

// loneMeetings are a room's held meetings of ten minutes or more with five
// clear minutes each side, over two weeks.
func loneMeetings(u *uccLeftOut, sys string) []loneMeeting {
	day := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)
	es := u.cal.Entries(u.rooms[sys], day, day.AddDate(0, 0, 14), calendar.MeetingKinds)
	var out []loneMeeting
	for i := 1; i+1 < len(es); i++ {
		e := es[i]
		if _, in := held(u.cal, u.rooms[sys], e.Start); !in || e.End.Sub(e.Start) < 10*time.Minute ||
			e.Start.Sub(es[i-1].End) < 5*time.Minute || es[i+1].Start.Sub(e.End) < 5*time.Minute {
			continue
		}
		id := fmt.Sprintf("m-%d-%s", e.Start.Unix(), sys)
		out = append(out, loneMeeting{e.Start, e.End, "room.meeting.started " + id, "room.meeting.ended " + id})
	}
	return out
}

func firstLoneMeeting(t *testing.T, sys string) loneMeeting {
	t.Helper()
	probe := newUCCLeftOut(t, time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC))
	ms := loneMeetings(probe, sys)
	if len(ms) == 0 {
		t.Fatalf("the calendar holds no lone meeting for %s", sys)
	}
	return ms[0]
}

// A meeting that starts while its room is left out is told once the room is
// back, and its end after it (#4179).
func TestTheUCCPlatformPostsAStartMissedWhileARoomWasLeftOut(t *testing.T) {
	m := firstLoneMeeting(t, "hq-r1")
	u := newUCCLeftOut(t, m.start.Add(-time.Minute))
	u.leave("hq-r1")
	u.drain(m.start.Add(time.Minute))
	u.told("while left out", "hq-r1")
	u.leave("")
	u.drain(m.start.Add(2 * time.Minute))
	u.told("back", "hq-r1", m.started)
	u.drain(m.end.Add(time.Minute))
	u.told("over", "hq-r1", m.started, m.stopped)
}

// A meeting that ends while its room is left out is ended once the room is back.
func TestTheUCCPlatformPostsAnEndMissedWhileARoomWasLeftOut(t *testing.T) {
	m := firstLoneMeeting(t, "hq-r1")
	u := newUCCLeftOut(t, m.start.Add(-time.Minute))
	u.drain(m.start.Add(time.Minute))
	u.told("running", "hq-r1", m.started)
	u.leave("hq-r1")
	u.drain(m.end.Add(time.Minute))
	u.told("while left out", "hq-r1", m.started)
	u.leave("")
	u.drain(m.end.Add(2 * time.Minute))
	u.told("back", "hq-r1", m.started, m.stopped)
}

// A meeting that runs across a room being left out and back is not told twice,
// and one that starts and ends inside that time is told of in neither half
// (#4179 leaves it out of scope).
func TestTheUCCPlatformDoesNotRepeatOrHalfTellAMeetingAroundALeftOutRoom(t *testing.T) {
	m := firstLoneMeeting(t, "hq-r1")
	u := newUCCLeftOut(t, m.start.Add(-time.Minute))
	u.drain(m.start.Add(time.Minute))
	u.leave("hq-r1")
	u.drain(m.start.Add(2 * time.Minute))
	u.leave("")
	u.drain(m.start.Add(3 * time.Minute))
	u.told("still running", "hq-r1", m.started)
	u.drain(m.end.Add(time.Minute))
	u.told("over", "hq-r1", m.started, m.stopped)

	u = newUCCLeftOut(t, m.start.Add(-time.Minute))
	u.leave("hq-r1")
	u.drain(m.start.Add(time.Minute))
	u.drain(m.end.Add(time.Minute))
	u.leave("")
	u.drain(m.end.Add(2 * time.Minute))
	u.told("started and ended while left out", "hq-r1")
}

// Two rooms back at once are each told once, their own posts in order, one post a
// tick in room id order; and a room left out holds back no other room.
func TestTheUCCPlatformPostsEachOfTwoLeftOutRooms(t *testing.T) {
	probe := newUCCLeftOut(t, time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC))
	var a, b loneMeeting
	for _, x := range loneMeetings(probe, "hq-r1") {
		for _, y := range loneMeetings(probe, "hq-r2") {
			_, busy := held(probe.cal, probe.rooms["hq-r2"], x.start.Add(-time.Minute))
			if a.started == "" && !busy && y.start.After(x.start) && y.start.Before(x.end.Add(-4*time.Minute)) {
				a, b = x, y
			}
		}
	}
	if a.started == "" {
		t.Fatal("the calendar holds no two lone meetings that overlap")
	}
	u := newUCCLeftOut(t, a.start.Add(-time.Minute))
	u.leave("hq-r1,hq-r2")
	u.drain(b.start.Add(time.Minute))
	u.leave("")
	u.tick(b.start.Add(2 * time.Minute))
	u.told("the first tick back", "hq-r1", a.started)
	u.told("the first tick back", "hq-r2")
	u.drain(b.start.Add(2 * time.Minute))
	u.told("back", "hq-r1", a.started)
	u.told("back", "hq-r2", b.started)

	// hq-r1, the first by id, has a start waiting; hq-r2's is posted at once.
	u = newUCCLeftOut(t, a.start.Add(-time.Minute))
	u.leave("hq-r1")
	u.tick(b.start.Add(time.Minute))
	u.told("beside a left-out room", "hq-r1")
	u.told("beside a left-out room", "hq-r2", b.started)
}
