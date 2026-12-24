package storage_test

import (
	"regexp"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// machineTime is a raw RFC 3339 instant, as the shipped messages once wrote
// it into the text (#3899).
var machineTime = regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}`)

// An inbox entry carries when its alarm was raised (and cleared) as fields of
// its own, and the shipped messages write no time into the stored text
// (#3899): each channel says the time its own way.
func TestAnInboxEntryCarriesTheAlarmsTimesApartFromItsText(t *testing.T) {
	t.Parallel()
	f := newPeopleFixture(t)
	f.groupRule(t)
	a, err := f.gw.RaiseAlarm(f.ctx, "", "display-1", storage.AlarmSpec{Severity: "high", Message: "no video"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.gw.ClearAlarm(f.ctx, "", "display-1", a.ID); err != nil {
		t.Fatal(err)
	}
	var cleared time.Time
	if err := connectDSN(t, f.dsn).QueryRow(f.ctx, `select cleared_at from alarm where id = $1::uuid`, a.ID).Scan(&cleared); err != nil {
		t.Fatal(err)
	}
	box, err := f.gw.ListInbox(f.ctx, f.ids["alice"], storage.InboxFilter{}, f.all, scope.Set{})
	if err != nil {
		t.Fatal(err)
	}
	if len(box.Notifications) != 2 {
		t.Fatalf("inbox = %d entries, want one raised and one cleared", len(box.Notifications))
	}
	for _, n := range box.Notifications {
		if machineTime.MatchString(n.Subject + n.Text) {
			t.Errorf("the %s entry's stored message holds a raw machine time: %q / %q", n.Transition, n.Subject, n.Text)
		}
		if n.RaisedAt == nil || !n.RaisedAt.Equal(a.RaisedAt.Truncate(time.Second)) {
			t.Errorf("the %s entry's raised time = %v, want %v", n.Transition, n.RaisedAt, a.RaisedAt)
		}
		// A raised entry is about the raise alone: the clear that followed
		// is the other entry's.
		switch n.Transition {
		case storage.TransitionRaised:
			if n.ClearedAt != nil {
				t.Errorf("the raised entry carries a cleared time: %v", n.ClearedAt)
			}
		default:
			if n.ClearedAt == nil || !n.ClearedAt.Equal(cleared.Truncate(time.Second)) {
				t.Errorf("the cleared entry's cleared time = %v, want %v", n.ClearedAt, cleared)
			}
		}
	}
}

// A row whose stored facts hold no readable time reads as one with no time,
// and never fails the whole inbox (#3899).
func TestAnInboxEntryWithNoReadableTimeStillReads(t *testing.T) {
	t.Parallel()
	f := newPeopleFixture(t)
	f.groupRule(t)
	if _, err := f.gw.RaiseAlarm(f.ctx, "", "display-1", storage.AlarmSpec{Severity: "high", Message: "no video"}); err != nil {
		t.Fatal(err)
	}
	conn := connectDSN(t, f.dsn)
	for _, facts := range []string{`{}`, `{"RaisedAt": "", "ClearedAt": "soon"}`} {
		if _, err := conn.Exec(f.ctx, `update notification set facts = $1::jsonb`, facts); err != nil {
			t.Fatal(err)
		}
		box, err := f.gw.ListInbox(f.ctx, f.ids["alice"], storage.InboxFilter{}, f.all, scope.Set{})
		if err != nil {
			t.Fatalf("facts %s: %v", facts, err)
		}
		if len(box.Notifications) != 1 || box.Notifications[0].RaisedAt != nil || box.Notifications[0].ClearedAt != nil {
			t.Fatalf("facts %s: inbox = %+v, want one entry with no times", facts, box.Notifications)
		}
	}
}
