package storage_test

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// The shipped port-link rule (#2895, ADR-2895): a switch port going down
// with a declared dependent on it raises one alarm on the switch, named for
// the port, which roots the dependent's alarm and is the only page; a port
// nothing is declared on raises nothing, since an unused port going dark is
// no fault.
func TestTheShippedPortRuleRootsWhatIsPluggedIntoTheDownPort(t *testing.T) {
	t.Parallel()
	f := newCorrFixture(t)
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(f.ctx) })
	if _, err := storagetest.Connect(f.ctx, f.gw, "", "speaker-1", storagetest.Link{Upstream: "switch-1", Kind: connection.KindNetworkLink, Port: "ge2"}, f.all); err != nil {
		t.Fatal(err)
	}
	// Every alarm pages here, the port's Average one included.
	if _, err := f.gw.CreateActionRule(f.ctx, "", storage.ActionRuleSpec{Name: "page-all", On: []string{"raised"}, When: "true", Targets: []string{"ops-chat"}}, f.all); err != nil {
		t.Fatal(err)
	}
	link := func(port, v string) {
		t.Helper()
		if err := insertProperties(f.ctx, f.gw, []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: "switch-1",
			Key: storage.PortLinkKey, Instance: port, Value: v, TS: time.Now().UTC()}}); err != nil {
			t.Fatal(err)
		}
	}
	elapse := func() {
		t.Helper()
		if _, err := conn.Exec(f.ctx, `update component_event_rule_state set since = since - interval '20 seconds'`); err != nil {
			t.Fatal(err)
		}
		if err := f.gw.SweepEventRules(f.ctx, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	portAlarms := func() []storage.Alarm {
		t.Helper()
		as, err := f.gw.ListAlarms(f.ctx, "switch-1", storage.AlarmFilter{})
		if err != nil {
			t.Fatal(err)
		}
		var out []storage.Alarm
		for _, a := range as {
			if a.RaisedByRule != nil && *a.RaisedByRule == storage.PortLinkRule {
				out = append(out, a)
			}
		}
		return out
	}

	link("ge5", "down")
	elapse()
	if got := portAlarms(); len(got) != 0 {
		t.Fatalf("ge5, with nothing declared on it, raised %+v", got)
	}

	link("ge2", "down")
	elapse()
	ports := portAlarms()
	if len(ports) != 1 || ports[0].Instance() != "ge2" {
		t.Fatalf("ge2 down with speaker-1 on it raised %+v, want one alarm about ge2", ports)
	}
	speaker := f.down(t, "speaker-1")
	if a := f.alarm(t, "speaker-1", speaker.ID); a.RootAlarmID != ports[0].ID {
		t.Errorf("speaker-1's alarm = root %q, want the port alarm %s", a.RootAlarmID, ports[0].ID)
	}
	live := 0
	for _, id := range []string{ports[0].ID, speaker.ID} {
		for _, n := range f.rows(t, id) {
			if n.Status != storage.NotificationSuppressed {
				live++
			}
		}
	}
	if live != 1 {
		t.Errorf("the port storm wrote %d live notifications, want 1, the port's", live)
	}

	link("ge2", "up")
	if got := portAlarms(); len(got) != 0 {
		t.Errorf("ge2 back up left %+v open", got)
	}
}

// A port's dependency declared while the port is already dark, and removed
// while its alarm is open, is judged at the write: no further link reading
// comes while the value holds, so the port rule is judged again on the
// switch's port when an edge naming it is written or removed.
func TestAPortRuleIsJudgedAgainWhenAnEdgeOnItsPortIsWritten(t *testing.T) {
	t.Parallel()
	f := newCorrFixture(t)
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(f.ctx) })
	if err := insertProperties(f.ctx, f.gw, []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: "switch-1",
		Key: storage.PortLinkKey, Instance: "ge2", Value: "down", TS: time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
	open := func() int {
		t.Helper()
		as, err := f.gw.ListAlarms(f.ctx, "switch-1", storage.AlarmFilter{})
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, a := range as {
			if a.RaisedByRule != nil && *a.RaisedByRule == storage.PortLinkRule {
				n++
			}
		}
		return n
	}
	if _, err := storagetest.Connect(f.ctx, f.gw, "", "speaker-1", storagetest.Link{Upstream: "switch-1", Kind: connection.KindNetworkLink, Port: "ge2"}, f.all); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(f.ctx, `update component_event_rule_state set since = since - interval '20 seconds'`); err != nil {
		t.Fatal(err)
	}
	if err := f.gw.SweepEventRules(f.ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	if n := open(); n != 1 {
		t.Fatalf("ge2, dark before speaker-1 was declared on it, holds %d port alarms after the sustain, want 1", n)
	}
	if err := storagetest.Disconnect(f.ctx, f.gw, "", "speaker-1", connection.KindNetworkLink, "switch-1", f.all); err != nil {
		t.Fatal(err)
	}
	if n := open(); n != 0 {
		t.Errorf("with nothing declared on ge2 any more, %d port alarms stay open", n)
	}
}

// A move approved from a discovery proposal leaves the old port empty, so
// the port rule is judged again on the old port too (#3805): no further link
// reading comes while the port stays down, and the old port's alarm would
// stay open for a port that feeds nothing.
func TestAnApprovedMoveJudgesTheOldPortAgain(t *testing.T) {
	t.Parallel()
	f := newCorrFixture(t)
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(f.ctx) })
	if err := insertProperties(f.ctx, f.gw, []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: "switch-1",
		Key: storage.PortLinkKey, Instance: "ge2", Value: "down", TS: time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
	if _, err := storagetest.Connect(f.ctx, f.gw, "", "speaker-1", storagetest.Link{Upstream: "switch-1", Kind: connection.KindNetworkLink, Port: "ge2"}, f.all); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(f.ctx, `update component_event_rule_state set since = since - interval '20 seconds'`); err != nil {
		t.Fatal(err)
	}
	if err := f.gw.SweepEventRules(f.ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	open := func() int {
		t.Helper()
		as, err := f.gw.ListAlarms(f.ctx, "switch-1", storage.AlarmFilter{})
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, a := range as {
			if a.RaisedByRule != nil && *a.RaisedByRule == storage.PortLinkRule && a.Instance() == "ge2" {
				n++
			}
		}
		return n
	}
	if n := open(); n != 1 {
		t.Fatalf("ge2 down with speaker-1 on it holds %d port alarms, want 1", n)
	}
	var id string
	if err := conn.QueryRow(f.ctx, `insert into dependency_proposal (component_id, upstream_id, kind, port, source)
		values ($1::uuid, $2::uuid, 'path', 'ge3', 'switch-tables') returning id::text`,
		f.comps["speaker-1"], f.comps["switch-1"]).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, d, err := f.gw.AcceptDependencyProposal(f.ctx, "", id, storagetest.LinkScopes(f.all)); err != nil || d.UpstreamInstance != "ge3" {
		t.Fatalf("accept the move = %+v %v, want the edge on ge3", d, err)
	}
	if n := open(); n != 0 {
		t.Errorf("speaker-1 moved off ge2, yet %d port alarms stay open on it", n)
	}
}
