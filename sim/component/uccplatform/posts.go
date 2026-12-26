package uccplatform

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/surface"
)

// The account's webhook posts: where each goes, how it is signed, and what each
// event says. A post names its room by id, so each value lands on the system the
// service manages by that id; an id no relationship names stays an unmatched record.

// Event names the platform posts.
const (
	eventStarted   = "room.meeting.started"
	eventEnded     = "room.meeting.ended"
	eventJoined    = "room.participant.joined"
	eventLeft      = "room.participant.left"
	eventComponent = "device.status.changed"
	eventReport    = "rooms.state"
	eventIssue     = "room.issue"
)

// An issue post's kind, as the reference numbers it: triggered when a problem appears,
// cleared when it is resolved.
const (
	issueTriggered = 1
	issueCleared   = 2
)

// account is the id the platform gives the account every alert names.
const account = "ucc-lab-account"

// issueBody is a room issue post in the reference's shape (#2865): the event, its time
// in milliseconds, and the room, the issue (or the words that clear it), its type,
// the component it concerns and whether it was triggered or cleared.
func issueBody(r room, k issueKind, kind int, now time.Time) string {
	issue := k.issue
	if kind == issueCleared {
		issue = k.cleared
	}
	ms := now.UnixMilli()
	b, _ := json.Marshal(map[string]any{
		"event": eventIssue, "event_ts": ms,
		"payload": map[string]any{"account_id": account, "object": map[string]any{
			"id": r.id, "room_name": r.name, "calendar_name": r.name, "email": r.id + "@rooms.example", "issue": issue,
			"alert_type": k.alertType, "component": k.component, "alert_time": ms, "alert_kind": kind,
		}},
	})
	return string(b)
}

// post sends one event to the subscribed receiver, signed as the subscription says,
// and sends nothing before the account is subscribed (its target is empty).
func post(d spec.Component, event, body string) {
	target := strings.TrimSpace(spec.String(d, pathTarget))
	if target == "" {
		return
	}
	spec.Send(d, spec.Post{
		URL: target, Body: []byte(body), Headers: map[string]string{"X-UCC-Event": event},
		Sign: &spec.Signing{
			Scheme: strings.TrimSpace(spec.String(d, pathScheme)), Secret: strings.TrimSpace(spec.String(d, pathSecret)), Fault: strings.TrimSpace(spec.String(d, pathFault)),
			Header: "X-UCC-Signature", Prefix: "sha256=", Timestamp: "X-UCC-Timestamp", Delivery: "X-UCC-Delivery",
		},
	})
}

func quote(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// The meeting and participant posts are the reference's envelope (#2865): the
// event, its time in milliseconds, and the account and the meeting under
// payload. The reference names no room; the room is the meeting's host, the
// room's own account on the platform, whose user id is the room's id, so the
// same manages relationship names it.

// meetingNames are the reference's event names, by the platform's post.
var meetingNames = map[string]string{
	eventStarted: "meeting.started", eventEnded: "meeting.ended",
	eventJoined: "meeting.participant_joined", eventLeft: "meeting.participant_left",
}

// meetingOf is a meeting as the reference's object names it: its number and
// uuid, its host (the room), its topic, start and duration.
type meetingOf struct {
	room, uuid, topic string
	start             int64
}

func (m meetingOf) object(now time.Time) map[string]any {
	minutes := int64(0)
	if m.start > 0 {
		minutes = int64(now.Sub(time.Unix(m.start, 0)).Minutes())
	}
	return map[string]any{
		"id": digits("meeting:"+m.uuid, 11), "uuid": m.uuid, "host_id": m.room, "host_email": m.room + "@rooms.example",
		"topic": m.topic, "type": 2, "start_time": iso(m.start), "timezone": "UTC", "duration": minutes,
	}
}

// meetingEnvelope renders one post: the event and its time, the account, and
// the object.
func meetingEnvelope(event string, now time.Time, object map[string]any) string {
	b, _ := json.Marshal(map[string]any{"event": meetingNames[event], "event_ts": now.UnixMilli(),
		"payload": map[string]any{"account_id": account, "object": object}})
	return string(b)
}

// meetingBody is the post of a meeting starting or ending; an end carries its
// end time.
func meetingBody(event string, m meetingOf, now time.Time) string {
	o := m.object(now)
	if event == eventEnded {
		o["end_time"] = iso(now.Unix())
	}
	return meetingEnvelope(event, now, o)
}

// participantBody is the post of a participant joining or leaving the meeting a
// room holds: the reference names the participant, not the headcount (the
// dashboard carries that), so one is named for the headcount it makes.
func participantBody(event string, m meetingOf, headcount int64, now time.Time) string {
	o := m.object(now)
	delete(o, "host_email") // the reference's participant events carry none
	who := map[string]any{"user_id": digits("participant:"+m.uuid+":"+fmt.Sprint(headcount), 8),
		"user_name": fmt.Sprintf("Participant %d", headcount), "id": "", "participant_uuid": digits("participant-uuid:"+m.uuid+":"+fmt.Sprint(headcount), 12), "email": ""}
	if event == eventJoined {
		who["join_time"] = iso(now.Unix())
	} else {
		who["leave_time"], who["leave_reason"] = iso(now.Unix()), "left the meeting"
	}
	o["participant"] = who
	return meetingEnvelope(event, now, o)
}

// heldMeeting is the meeting a room holds now, as the platform holds it.
func heldMeeting(d spec.Component, room string) meetingOf {
	rooms, _ := d.Read(pathRooms).(map[string]any)
	r, _ := rooms[room].(map[string]any)
	return meetingOf{room: room, uuid: orText(r["meeting"], ""), topic: orText(r["topic"], ""), start: spec.Whole(r["start"])}
}

// componentBody is the post of a component's status changing.
func componentBody(room any, component, status string, ts int64) string {
	return fmt.Sprintf(`{"event":"%s","room_id":%s,"device_id":%s,"status":%s,"ts":%d}`, eventComponent, quote(room), quote(component), quote(status), ts)
}

// reportBody is the batched report: one post naming every room on the account and
// its state, as a platform's periodic digest does, in id order.
func reportBody(d spec.Component, ts int64) string {
	rooms, _ := d.Read(pathRooms).(map[string]any)
	ids := make([]string, 0, len(rooms))
	left := roomsLeftOut(d)
	for id := range rooms {
		if !left[id] {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	var b strings.Builder
	b.WriteString(`{"event":"rooms.state","rooms":[`)
	for i, id := range ids {
		if i > 0 {
			b.WriteString(",")
		}
		r, _ := rooms[id].(map[string]any)
		state := "<no value>"
		if v, ok := r["state"]; ok && v != nil {
			state = fmt.Sprint(v)
		}
		fmt.Fprintf(&b, `{"room_id":"%s","state":"%s"}`, id, state)
	}
	fmt.Fprintf(&b, `],"ts":%d}`, ts)
	return b.String()
}

// reportTick is the periodic digest.
func reportTick(d spec.Component, c spec.TickContext) []surface.Change {
	post(d, eventReport, reportBody(d, c.Now.Unix()))
	return nil
}
