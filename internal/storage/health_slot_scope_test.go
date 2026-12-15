package storage_test

import (
	"context"
	"slices"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A system's slots name only the components the reader may read (#3021), the
// rule its member list already follows (#458): a slot's assigned_to, down and
// alarms follow the caller's component read scope, while the counts and the
// verdict are the slot's own, counted over every assignee, the same for
// everyone who may read the system (the location drill-down's rule, #2487).
func TestSystemHealthSlotsStayInComponentScope(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()

	// table-mic (quorum 1) holds bar-1 and bar-2, both out on a high alarm.
	f.mustComponent(t, ctx, "bar-2")
	if err := f.gw.AssignSlot(ctx, "", "hq-huddle", "table-mic", "bar-2", f.all, f.all, f.all, f.all); err != nil {
		t.Fatalf("assign bar-2: %v", err)
	}
	alarm1, err := f.gw.RaiseAlarm(ctx, "", "bar-1", storage.AlarmSpec{Severity: "high", Message: "bar-1 off"})
	if err != nil {
		t.Fatalf("raise on bar-1: %v", err)
	}
	if _, err := f.gw.RaiseAlarm(ctx, "", "bar-2", storage.AlarmSpec{Severity: "high", Message: "bar-2 off"}); err != nil {
		t.Fatalf("raise on bar-2: %v", err)
	}
	var bar1 string
	if err := f.conn.QueryRow(ctx, `select id::text from component where name = 'bar-1'`).Scan(&bar1); err != nil {
		t.Fatalf("bar-1 id: %v", err)
	}

	full := f.report(t, ctx, "hq-huddle")
	if len(full.Slots) != 1 || len(full.Slots[0].AssignedTo) != 2 || len(full.Slots[0].Down) != 2 || len(full.Slots[0].Alarms) != 2 {
		t.Fatalf("an all-scoped reader's slot = %+v, want both bars assigned, down and alarmed (the fixture, not the fix, is wrong)", full.Slots)
	}

	if full.Slots[0].Hidden != 0 {
		t.Errorf("an all-scoped reader's hidden = %d, want 0", full.Slots[0].Hidden)
	}

	readers := []struct {
		name string
		read scope.Set
		want []string // the components the reader may read, so the names its slot may carry
	}{
		{"no component read", scope.Set{}, []string{}},
		{"bar-1 only", scope.Set{IDs: []string{bar1}}, []string{"bar-1"}},
	}
	for _, r := range readers {
		rep, err := f.gw.SystemHealth(ctx, "hq-huddle", storage.HealthRange{}, f.all, r.read)
		if err != nil {
			t.Fatalf("%s: system health: %v", r.name, err)
		}
		if rep.Verdict != full.Verdict || rep.Reason != full.Reason {
			t.Errorf("%s: verdict %q (%q), want %q (%q): the verdict does not depend on who reads it", r.name, rep.Verdict, rep.Reason, full.Verdict, full.Reason)
		}
		// With its down names withheld, the slot still reads broken, not
		// short-staffed: the reason names the slot rule's alarm (#3656).
		if rep.Reason != "alarm on slot table-mic: A slot has fewer working members than it needs" {
			t.Errorf("%s: reason %q, want the slot impaired by a failure, not never installed", r.name, rep.Reason)
		}
		s := rep.Slots[0]
		if s.Satisfying != full.Slots[0].Satisfying || s.Short != full.Slots[0].Short || s.Spare != full.Slots[0].Spare || !s.Impaired {
			t.Errorf("%s: slot counts %+v, want the all-scoped %+v: the counts are the slot's own", r.name, s, full.Slots[0])
		}
		if wantHidden := 2 - len(r.want); s.Hidden != wantHidden {
			t.Errorf("%s: hidden = %d, want %d", r.name, s.Hidden, wantHidden)
		}
		if !slices.Equal(s.AssignedTo, r.want) {
			t.Errorf("%s: assigned_to = %v, want %v", r.name, s.AssignedTo, r.want)
		}
		if !slices.Equal(s.Down, r.want) {
			t.Errorf("%s: down = %v, want %v", r.name, s.Down, r.want)
		}
		var alarmed []string
		for _, a := range s.Alarms {
			alarmed = append(alarmed, a.ComponentName)
			if a.ComponentName == "bar-1" && a.ID != alarm1.ID {
				t.Errorf("%s: bar-1's alarm = %s, want %s", r.name, a.ID, alarm1.ID)
			}
		}
		if alarmed == nil {
			alarmed = []string{}
		}
		if !slices.Equal(alarmed, r.want) {
			t.Errorf("%s: alarms on %v, want only %v", r.name, alarmed, r.want)
		}
	}
}
