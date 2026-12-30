package storage_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/hyperscaleav/omniglass/sim/calendar"
)

// A meeting a person starts in a simulated room is kept, changed and ended, one
// at a time in a room, and each change is audited.
func TestSimMeetingRoundTrip(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })

	room := calendar.Room{Site: "hq", Building: "tower", Room: "r1"}
	other := calendar.Room{Site: "hq", Building: "tower", Room: "r2"}
	// The simulated clock may stand days from the real one.
	at := time.Now().UTC().Truncate(time.Second).Add(72 * time.Hour)
	h := calendar.HandMeeting{Origin: calendar.OriginBooked, Attendees: 6, Start: at, End: at.Add(time.Hour)}

	if _, err := gw.SetSimMeetingAttendees(ctx, "", room, at, 3); !errors.Is(err, storage.ErrNoSimMeeting) {
		t.Fatalf("a change where none runs: %v, want ErrNoSimMeeting", err)
	}
	started, err := gw.StartSimMeeting(ctx, "", room, h)
	if err != nil || started.Room != room || started.HandMeeting != h {
		t.Fatalf("started %+v (%v), want %+v", started, err, h)
	}
	if _, err := gw.StartSimMeeting(ctx, "", room, h); !errors.Is(err, storage.ErrSimMeetingRunning) {
		t.Fatalf("a second start: %v, want ErrSimMeetingRunning", err)
	}
	// A request that took its instant a second earlier, and the room second.
	early := h
	early.Start = at.Add(-time.Second)
	if _, err := gw.StartSimMeeting(ctx, "", room, early); !errors.Is(err, storage.ErrSimMeetingRunning) {
		t.Fatalf("a start a second before the running one: %v, want ErrSimMeetingRunning", err)
	}
	if _, err := gw.StartSimMeeting(ctx, "", other, h); err != nil {
		t.Fatalf("a start in another room: %v", err)
	}
	later := at.Add(10 * time.Minute)
	if m, err := gw.SetSimMeetingAttendees(ctx, "", room, later, 3); err != nil || m.Attendees != 3 || m.ID != started.ID {
		t.Fatalf("changed to %+v (%v)", m, err)
	}
	if m, err := gw.EndSimMeeting(ctx, "", room, later); err != nil || !m.End.Equal(later) || m.ID != started.ID {
		t.Fatalf("ended as %+v (%v)", m, err)
	}
	// With none of a person's running, an end marks the calendar's own.
	if m, err := gw.EndSimMeeting(ctx, "", room, later.Add(time.Minute)); err != nil || !m.Start.Equal(m.End) || m.Attendees != 0 {
		t.Fatalf("ended the calendar's own as %+v (%v)", m, err)
	}
	if ms, err := gw.SimMeetings(ctx, time.Hour); err != nil || len(ms) != 3 {
		t.Fatalf("the meetings are %+v (%v), want 3", ms, err)
	}

	// The simulators read a recent window; the next start drops what is past
	// the widest the lab calendar answers.
	if _, err := conn.Exec(ctx, `update sim_meeting set created_at = now() - interval '2 days' where room = 'r1'`); err != nil {
		t.Fatal(err)
	}
	if ms, _ := gw.SimMeetings(ctx, 32*time.Hour); len(ms) != 1 {
		t.Fatalf("%d meetings within 32 hours, want 1", len(ms))
	}
	if _, err := conn.Exec(ctx, `update sim_meeting set created_at = now() - interval '33 days' where room = 'r1'`); err != nil {
		t.Fatal(err)
	}
	h.Start = later.Add(2 * time.Minute)
	if _, err := gw.StartSimMeeting(ctx, "", room, h); err != nil {
		t.Fatal(err)
	}
	var kept, audits int
	if err := conn.QueryRow(ctx, `select (select count(*) from sim_meeting), (select count(*) from audit_log where resource = 'sim_meeting')`).Scan(&kept, &audits); err != nil {
		t.Fatal(err)
	}
	if kept != 2 || audits != 6 {
		t.Fatalf("%d meetings kept and %d audit rows, want 2 and 6", kept, audits)
	}
}
