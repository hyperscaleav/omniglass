package storage_test

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/tail"
)

// changesSince reads the change notices the tail carries after cursor, as
// "<kind>:<id>" topics, and the cursor after them.
func changesSince(t *testing.T, gw *storage.PG, cursor string) ([]string, string) {
	t.Helper()
	commits, next, err := gw.ViewTail().Read(cursor, 0)
	if err != nil {
		t.Fatalf("read the tail: %v", err)
	}
	var out []string
	for _, c := range commits {
		for _, r := range c.Rows {
			if r.Lane == tail.LaneChange {
				out = append(out, r.OwnerKind+":"+r.OwnerID)
			}
		}
	}
	return out, next
}

// A write that recomputes health names the system and component it moved on
// the tail's change lane, once its transaction commits (#2731): an alarm on a
// member is a change to the member and to the system it staffs, and a slot
// assignment, which moves the system's slots and members, is a change to the
// system. A write that fails publishes nothing.
func TestHealthRecomputePublishesChanges(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()
	var sysID, barID string
	if err := f.conn.QueryRow(ctx, `select (select id::text from system where name = 'hq-huddle'), (select id::text from component where name = 'bar-1')`).Scan(&sysID, &barID); err != nil {
		t.Fatal(err)
	}
	has := func(got []string, want string) bool {
		for _, g := range got {
			if g == want {
				return true
			}
		}
		return false
	}

	defer f.gw.ViewTail().FollowChanges()()
	cursor := f.gw.ViewTail().Cursor()
	if _, err := f.gw.RaiseAlarm(ctx, "", "bar-1", storage.AlarmSpec{Severity: "high", Message: "mic dead"}); err != nil {
		t.Fatalf("raise alarm: %v", err)
	}
	got, cursor := changesSince(t, f.gw, cursor)
	if !has(got, "system:"+sysID) || !has(got, "component:"+barID) {
		t.Fatalf("an alarm's changes = %v, want system:%s and component:%s", got, sysID, barID)
	}

	if err := f.gw.UnassignSlot(ctx, "", "hq-huddle", "table-mic", "bar-1", f.all, f.all, f.all, f.all); err != nil {
		t.Fatalf("unassign: %v", err)
	}
	got, cursor = changesSince(t, f.gw, cursor)
	if !has(got, "system:"+sysID) {
		t.Fatalf("an unassign's changes = %v, want system:%s", got, sysID)
	}

	// Assigning a component that does not exist fails inside its transaction:
	// nothing it may have noted publishes.
	if err := f.gw.AssignSlot(ctx, "", "hq-huddle", "table-mic", "no-such-bar", f.all, f.all, f.all, f.all); err == nil {
		t.Fatal("assigning a missing component succeeded")
	}
	if got, _ = changesSince(t, f.gw, cursor); len(got) != 0 {
		t.Fatalf("a failed write published %v", got)
	}
}

// A recompute storm nobody follows leaves the ring alone (#2731): with no
// stream following topics, change notices publish nothing, so a binding's
// cursor taken before the storm still resumes after it; the same storm with
// a follower is what fills the ring.
func TestChangeStormWithNoFollowerLeavesCursorResumable(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()
	hub := f.gw.ViewTail()
	cursor := hub.Cursor()
	// Well past the ring: every alarm raise is a health recompute.
	for i := 0; i < 20; i++ {
		spec := storage.AlarmSpec{Severity: "high", Message: "storm", DedupKey: fmt.Sprintf("k%d", i)}
		if _, err := f.gw.RaiseAlarm(ctx, "", "bar-1", spec); err != nil {
			t.Fatalf("raise alarm: %v", err)
		}
	}
	commits, _, err := hub.Read(cursor, 0)
	if err != nil {
		t.Fatalf("the cursor from before the storm no longer resumes: %v", err)
	}
	for _, c := range commits {
		for _, r := range c.Rows {
			if r.Lane == tail.LaneChange {
				t.Fatalf("a change notice published with no follower: %+v", r)
			}
		}
	}

	defer hub.FollowChanges()()
	if _, err := f.gw.RaiseAlarm(ctx, "", "bar-1", storage.AlarmSpec{Severity: "high", Message: "followed", DedupKey: "f"}); err != nil {
		t.Fatalf("raise alarm: %v", err)
	}
	if got, _ := changesSince(t, f.gw, cursor); len(got) == 0 {
		t.Fatal("a followed recompute published no notice")
	}
}

// Acknowledging, snoozing and unsnoozing an alarm, and a snooze that runs out,
// name every page the alarm is on, though none of them moves health (#3722): a
// component's alarm its component and the system it is in, a system's own alarm
// that system and the one it fills a slot of. One that changes nothing names
// nothing.
func TestAnAlarmSomeoneActsOnPublishesItsPages(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	child, _ := f.childRoom(t)
	onSystem := f.downSystem(t, child)
	onComponent, err := f.gw.RaiseAlarm(f.ctx, "", f.projector, storage.AlarmSpec{Severity: "high", Message: "no lamp"})
	if err != nil {
		t.Fatal(err)
	}
	defer f.gw.ViewTail().FollowChanges()()

	for _, owner := range []struct {
		name                          string
		pages                         []string
		ack, snooze, again, unsnoozed func() error
	}{
		{"component", []string{"component:" + f.projector, "system:" + f.sysID},
			func() error { _, err := f.gw.AcknowledgeAlarm(f.ctx, "", f.projector, onComponent.ID); return err },
			func() error {
				_, err := f.gw.SnoozeAlarm(f.ctx, "", f.projector, onComponent.ID, time.Hour)
				return err
			},
			func() error {
				_, err := f.gw.SnoozeAlarm(f.ctx, "", f.projector, onComponent.ID, time.Hour)
				return err
			},
			func() error { _, err := f.gw.UnsnoozeAlarm(f.ctx, "", f.projector, onComponent.ID); return err }},
		{"system", []string{"system:" + child, "system:" + f.sysID},
			func() error { _, err := f.gw.AcknowledgeSystemAlarm(f.ctx, "", child, onSystem.ID); return err },
			func() error { _, err := f.gw.SnoozeSystemAlarm(f.ctx, "", child, onSystem.ID, time.Hour); return err },
			func() error { _, err := f.gw.SnoozeSystemAlarm(f.ctx, "", child, onSystem.ID, time.Hour); return err },
			func() error { _, err := f.gw.UnsnoozeSystemAlarm(f.ctx, "", child, onSystem.ID); return err }},
	} {
		for _, step := range []struct {
			name string
			do   func() error
			want []string
		}{
			{"acknowledge", owner.ack, owner.pages},
			{"acknowledge again", owner.ack, nil},
			{"snooze", owner.snooze, owner.pages},
			{"unsnooze", owner.unsnoozed, owner.pages},
			{"unsnooze again", owner.unsnoozed, nil},
			{"snooze once more", owner.again, owner.pages},
			{"the snooze runs out", func() error {
				if err := f.gw.ExportExpireSnoozes(f.ctx); err != nil {
					return err
				}
				n, err := f.gw.EndExpiredSnoozes(f.ctx, 10)
				if err == nil && n != 1 {
					err = fmt.Errorf("ended %d snoozes, want 1", n)
				}
				return err
			}, owner.pages},
		} {
			cursor := f.gw.ViewTail().Cursor()
			if err := step.do(); err != nil {
				t.Fatalf("%s: %s: %v", owner.name, step.name, err)
			}
			got, _ := changesSince(t, f.gw, cursor)
			slices.Sort(got)
			want := slices.Sorted(slices.Values(step.want))
			if !slices.Equal(got, want) {
				t.Errorf("%s: %s named %v, want %v", owner.name, step.name, got, want)
			}
		}
	}
}
