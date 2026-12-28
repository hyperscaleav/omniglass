package storage_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/db"
	"github.com/hyperscaleav/omniglass/internal/correlate"
	"github.com/hyperscaleav/omniglass/internal/migrate"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// An alarm is caused by another only where a defined cause says it can be
// (#3737, ADR-3737). Every other alarm stands alone and people are told.

const definedCauseVersion = "20261217135921"

// causeRig is the correlation fixture with every raise paged, and a connection
// of its own to move an alarm's opening back in time.
type causeRig struct {
	*corrFixture
	conn *pgx.Conn
}

func newCauseRig(t *testing.T) *causeRig {
	t.Helper()
	f := newCorrFixture(t)
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(context.Background()) })
	if _, err := f.gw.CreateActionRule(f.ctx, "", storage.ActionRuleSpec{Name: "page-all", On: []string{"raised"}, When: "true", Targets: []string{"ops-chat"}}, f.all); err != nil {
		t.Fatal(err)
	}
	return &causeRig{corrFixture: f, conn: conn}
}

// opened moves an alarm's opening to ago before now.
func (r *causeRig) opened(t *testing.T, a *storage.Alarm, ago time.Duration) {
	t.Helper()
	if _, err := r.conn.Exec(r.ctx, `update alarm set raised_at = now() - make_interval(secs => $2) where id = $1::uuid`, a.ID, ago.Seconds()); err != nil {
		t.Fatal(err)
	}
}

// wornLamp has comp report a light source at the end of its life and returns
// the alarm the shipped rule opens.
func (r *causeRig) wornLamp(t *testing.T, comp string) *storage.Alarm {
	t.Helper()
	if err := insertMetrics(r.ctx, r.gw, []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: comp, Key: "light-source-life", Value: 0.05, TS: time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
	return r.raisedBy(t, comp, "light-source-worn")
}

// sent delivers everything queued and returns the alarms whose raise went out.
func (r *causeRig) sent(t *testing.T) map[string]int {
	t.Helper()
	out := map[string]int{}
	for {
		took, err := r.gw.DeliverNext(r.ctx, func(_ context.Context, n storage.NotificationSend) storage.SendResult {
			out[n.AlarmID]++
			return storage.SendResult{OK: true, Status: 200}
		})
		if err != nil {
			t.Fatal(err)
		}
		if !took {
			return out
		}
	}
}

func (r *causeRig) sweep(t *testing.T) {
	t.Helper()
	if err := r.gw.SweepEventRules(r.ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
}

// root is the component whose alarm a is grouped under, "" when a stands alone.
func (r *causeRig) root(t *testing.T, a *storage.Alarm) string {
	t.Helper()
	got := r.alarm(t, a.ComponentName, a.ID)
	if !got.Caused() {
		return ""
	}
	return got.RootComponentName
}

// Behind a dead switch, a display's worn lamp stands alone and is told, while
// its "Reachability lost" is grouped under the switch's and held back. An alarm
// somebody raised by hand there stands alone too.
func TestAWornLampBehindADeadSwitchStandsAlone(t *testing.T) {
	t.Parallel()
	for _, lampFirst := range []bool{true, false} {
		r := newCauseRig(t)
		var lamp *storage.Alarm
		if lampFirst {
			lamp = r.wornLamp(t, "display-1")
		}
		sw := r.down(t, "switch-1")
		if !lampFirst {
			lamp = r.wornLamp(t, "display-1")
		}
		lost := r.down(t, "display-1")
		hand := r.raise(t, "display-1", "high", "cracked panel")
		if got := r.root(t, lamp); got != "" {
			t.Errorf("lamp first %v: the worn lamp is grouped under %s, want it alone", lampFirst, got)
		}
		if got := r.root(t, hand); got != "" {
			t.Errorf("lamp first %v: the hand-raised alarm is grouped under %s, want it alone", lampFirst, got)
		}
		if got := r.root(t, lost); got != "switch-1" {
			t.Errorf("lamp first %v: the display's reachability alarm is under %q, want switch-1", lampFirst, got)
		}
		sent := r.sent(t)
		if sent[lamp.ID] == 0 || sent[hand.ID] == 0 || sent[sw.ID] == 0 {
			t.Errorf("lamp first %v: sent %v, want the lamp's, the hand-raised one's and the switch's", lampFirst, sent)
		}
		if sent[lost.ID] != 0 {
			t.Errorf("lamp first %v: the display's reachability alarm was sent %d times, want it held back", lampFirst, sent[lost.ID])
		}
	}
}

// An alarm that opened an hour before the switch failed stands alone. One that
// opened a minute before is grouped: the display was noticed first.
func TestAnAlarmThatOpenedLongBeforeTheOutageStandsAlone(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	long, just := r.down(t, "display-1"), r.down(t, "display-2")
	r.opened(t, long, time.Hour)
	r.opened(t, just, time.Minute)
	if sent := r.sent(t); sent[long.ID] == 0 {
		t.Fatalf("sent %v, want the early alarm told when it opened", sent)
	}
	sw := r.down(t, "switch-1")
	if got := r.root(t, long); got != "" {
		t.Errorf("the alarm open for an hour is grouped under %s, want it alone", got)
	}
	if got := r.root(t, just); got != "switch-1" {
		t.Errorf("the alarm a minute old is under %q, want switch-1", got)
	}
	// Judged again by a removed relationship, it is not grouped then either.
	if err := r.gw.DeleteComponentDependency(r.ctx, "", "decoder-1", "path", "switch-1", r.all, r.all); err != nil {
		t.Fatal(err)
	}
	r.sweep(t)
	if a := r.alarm(t, "display-1", long.ID); a.RootAlarmID != "" || a.PromotedAt != nil {
		t.Errorf("after a sweep the early alarm = %+v, want it as it was", a)
	}
	if got := r.root(t, just); got != "switch-1" || r.sent(t)[sw.ID] == 0 {
		t.Errorf("after a sweep the later alarm is under %q, want switch-1", got)
	}
}

// An outage-level alarm on the switch that is not about reachability (its own
// recorder failed, or somebody raised one by hand) causes nothing behind it.
func TestAnOutageNotAboutReachabilityCausesNothing(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	before := r.down(t, "display-1")
	r.reads(t, "switch-1", "recording-state", "failed")
	if a := r.raisedBy(t, "switch-1", "recorder-failed"); a.Severity != "high" {
		t.Fatalf("the switch's own fault is %s, want an outage-level one", a.Severity)
	}
	r.raise(t, "switch-1", "disaster", "on fire")
	after := r.down(t, "display-2")
	for _, a := range []*storage.Alarm{before, after} {
		if got := r.root(t, a); got != "" {
			t.Errorf("%s is grouped under %s, want it alone", a.ComponentName, got)
		}
	}
	if sent := r.sent(t); sent[before.ID] == 0 || sent[after.ID] == 0 {
		t.Errorf("sent %v, want both displays' alarms told", sent)
	}
}

// A dark port groups what is plugged into it and stopped answering, and
// nothing else: not what is on another port, and not a worn lamp on this one.
func TestADarkPortGroupsOnlyWhatIsPluggedIntoIt(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	for comp, port := range map[string]string{"speaker-1": "ge2", "amp-1": "ge3"} {
		if _, err := r.gw.CreateComponentDependency(r.ctx, "", comp, storage.ComponentDependencySpec{Upstream: "switch-1", Kind: "path", Port: port}, r.all, r.all); err != nil {
			t.Fatal(err)
		}
	}
	early, lamp := r.down(t, "speaker-1"), r.wornLamp(t, "speaker-1")
	if err := insertProperties(r.ctx, r.gw, []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: "switch-1",
		Key: storage.PortLinkKey, Instance: "ge2", Value: "down", TS: time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.conn.Exec(r.ctx, `update component_event_rule_state set since = since - interval '20 seconds'`); err != nil {
		t.Fatal(err)
	}
	r.sweep(t)
	port := r.raisedBy(t, "switch-1", storage.PortLinkRule)
	other := r.down(t, "amp-1")
	if a := r.alarm(t, "speaker-1", early.ID); a.RootAlarmID != port.ID {
		t.Errorf("the speaker on ge2 is under %q, want the port's alarm %s", a.RootAlarmID, port.ID)
	}
	if got := r.root(t, other); got != "" {
		t.Errorf("the amplifier on ge3 is grouped under %s, want it alone", got)
	}
	if got := r.root(t, lamp); got != "" {
		t.Errorf("a worn lamp on ge2 is grouped under %s, want it alone", got)
	}
}

// A PDU, the switch it powers, a decoder on the switch and a display the
// decoder feeds: one root, whatever order they are noticed in. What the feed
// carries is the signal: the display's own worn lamp is none of it.
func TestAChainNamesOneRootWhateverOrderItIsNoticedIn(t *testing.T) {
	t.Parallel()
	for _, order := range [][]string{{"pdu", "switch", "decoder", "display"}, {"display", "decoder", "switch", "pdu"}, {"decoder", "pdu", "display", "switch"}} {
		r := newCauseRig(t)
		if _, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: "pdu-1"}, r.all, r.all, r.all, r.all, r.all); err != nil {
			t.Fatal(err)
		}
		if _, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: "wall-1"}, r.all, r.all, r.all, r.all, r.all); err != nil {
			t.Fatal(err)
		}
		for dep, spec := range map[string]storage.ComponentDependencySpec{
			"switch-1": {Upstream: "pdu-1", Kind: storage.DependencyPower, Outlet: "1"},
			"wall-1":   {Upstream: "decoder-1", Kind: storage.DependencySignal, Role: "media"},
		} {
			if _, err := r.gw.CreateComponentDependency(r.ctx, "", dep, spec, r.all, r.all); err != nil {
				t.Fatal(err)
			}
		}
		alarms := map[string]*storage.Alarm{}
		for _, who := range order {
			if who == "display" {
				alarms[who] = r.noSignal(t, "wall-1")
			} else {
				alarms[who] = r.down(t, who+"-1")
			}
		}
		lamp := r.wornLamp(t, "wall-1")
		for _, who := range []string{"switch", "decoder", "display"} {
			if got := r.root(t, alarms[who]); got != "pdu-1" {
				t.Errorf("noticed %v: the %s is under %q, want pdu-1", order, who, got)
			}
		}
		if got := r.root(t, alarms["pdu"]) + r.root(t, lamp); got != "" {
			t.Errorf("noticed %v: the PDU or the worn lamp is grouped under %s, want each alone", order, got)
		}
		if sent := r.sent(t); len(sent) != 2 || sent[alarms["pdu"].ID] == 0 || sent[lamp.ID] == 0 {
			t.Errorf("noticed %v: sent %v, want the PDU's and the lamp's alone", order, sent)
		}
	}
}

// throughCore puts switch-1 behind a core switch.
func (r *causeRig) throughCore(t *testing.T) {
	t.Helper()
	if _, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: "core-1"}, r.all, r.all, r.all, r.all, r.all); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.CreateComponentDependency(r.ctx, "", "switch-1", storage.ComponentDependencySpec{Upstream: "core-1", Kind: "path"}, r.all, r.all); err != nil {
		t.Fatal(err)
	}
}

// whileHeld runs do while another transaction holds the alarms' rows.
func (r *causeRig) whileHeld(t *testing.T, do func(), held ...*storage.Alarm) {
	t.Helper()
	tx, err := r.conn.Begin(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(r.ctx) }()
	for _, a := range held {
		if _, err := tx.Exec(r.ctx, `select 1 from alarm where id = $1::uuid for update`, a.ID); err != nil {
			t.Fatal(err)
		}
	}
	do()
}

// A display behind an edge switch behind a core switch. The core goes down
// while other work holds alarm rows below it, so its round skips them (#3741).
// The edge switch's alarm is put under the core's by the round, or by the
// delivery of its queued raise. Either way the display's alarm names the core
// after the next sweep: a chain names one root. Only the core's alarm is told.
func TestAnAlarmFollowsTheOneAboveItToItsRoot(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name          string
		edge, display bool
	}{
		{"only the edge switch's alarm is held", true, false},
		{"both alarms are held", true, true},
		{"only the display's alarm is held", false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := newCauseRig(t)
			r.throughCore(t)
			edge, display := r.down(t, "switch-1"), r.down(t, "display-1")
			if got := r.root(t, display); got != "switch-1" {
				t.Fatalf("the display starts under %q, want switch-1", got)
			}
			var held []*storage.Alarm
			if c.edge {
				held = append(held, edge)
			}
			if c.display {
				held = append(held, display)
			}
			var core *storage.Alarm
			r.whileHeld(t, func() { core = r.down(t, "core-1") }, held...)
			sent := r.sent(t)
			r.sweep(t)
			for _, a := range []*storage.Alarm{edge, display} {
				if got := r.root(t, a); got != "core-1" {
					t.Errorf("%s's alarm is under %q, want core-1", a.ComponentName, got)
				}
			}
			r.sweep(t)
			for id, n := range r.sent(t) {
				sent[id] += n
			}
			if sent[core.ID] == 0 || sent[edge.ID] != 0 || sent[display.ID] != 0 {
				t.Errorf("sent %v, want the core switch's alarm %s alone", sent, core.ID)
			}
		})
	}
}

// The core switch comes back, and what is behind it stays down because the PDU
// that powers the edge switch failed too. The sweep asks each alarm for its new
// cause, one at a time. When it asks the display's first, that one names the
// edge switch's, which only then moves under the PDU's. The display's follows
// at the next sweep, and nobody is told about either.
func TestAnAlarmFollowsOneThatMovesWhenItsRootClears(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	r.throughCore(t)
	if _, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: "pdu-1"}, r.all, r.all, r.all, r.all, r.all); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.CreateComponentDependency(r.ctx, "", "switch-1", storage.ComponentDependencySpec{Upstream: "pdu-1", Kind: storage.DependencyPower, Outlet: "1"}, r.all, r.all); err != nil {
		t.Fatal(err)
	}
	core := r.down(t, "core-1")
	below := []*storage.Alarm{r.down(t, "display-1"), r.down(t, "display-2"), r.down(t, "decoder-1")}
	edge := r.down(t, "switch-1")
	// Alarms are asked in the order of their ids, which are random: the edge
	// switch's gets the last one, with what points at it.
	const last = "ffffffff-ffff-ffff-ffff-ffffffffffff"
	for _, sql := range []string{
		`set session_replication_role = replica`,
		`update event set alarm_id = '` + last + `' where alarm_id = '` + edge.ID + `'`,
		`update notification set alarm_id = '` + last + `' where alarm_id = '` + edge.ID + `'`,
		`update alarm set id = '` + last + `' where id = '` + edge.ID + `'`,
		`set session_replication_role = origin`,
	} {
		if _, err := r.conn.Exec(r.ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	edge.ID = last
	pdu := r.down(t, "pdu-1")
	sent := r.sent(t)
	readsReachable(t, r.ctx, r.gw, "core-1", "up")
	if _, err := r.conn.Exec(r.ctx, `update alarm set cleared_at = cleared_at - interval '1 minute' where id = $1::uuid`, core.ID); err != nil {
		t.Fatal(err)
	}
	r.sweep(t)
	if got := r.root(t, edge); got != "pdu-1" {
		t.Fatalf("the edge switch's alarm is under %q, want pdu-1", got)
	}
	r.sweep(t)
	for _, a := range below {
		if got := r.root(t, a); got != "pdu-1" {
			t.Errorf("%s's alarm is under %q, want pdu-1", a.ComponentName, got)
		}
	}
	r.sweep(t)
	for id, n := range r.sent(t) {
		sent[id] += n
	}
	for _, a := range append(below, edge) {
		if sent[a.ID] != 0 {
			t.Errorf("%s's alarm was sent %d times, want it quiet", a.ComponentName, sent[a.ID])
		}
	}
	if sent[pdu.ID] == 0 {
		t.Errorf("sent %v, want the PDU's alarm told", sent)
	}
}

// The sweep's own check moves an alarm and the ones under it together, so it
// needs no mark for them: the edge switch loses its path through the core and
// is still powered by the PDU. An alarm held at that moment is asked again.
func TestTheSweepsCheckMovesAChainTogether(t *testing.T) {
	t.Parallel()
	for _, held := range []bool{false, true} {
		r := newCauseRig(t)
		r.throughCore(t)
		if _, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: "pdu-1"}, r.all, r.all, r.all, r.all, r.all); err != nil {
			t.Fatal(err)
		}
		if _, err := r.gw.CreateComponentDependency(r.ctx, "", "switch-1", storage.ComponentDependencySpec{Upstream: "pdu-1", Kind: storage.DependencyPower, Outlet: "1"}, r.all, r.all); err != nil {
			t.Fatal(err)
		}
		r.down(t, "core-1")
		edge, display := r.down(t, "switch-1"), r.down(t, "display-1")
		r.down(t, "pdu-1")
		r.sent(t)
		if err := r.gw.DeleteComponentDependency(r.ctx, "", "switch-1", "path", "core-1", r.all, r.all); err != nil {
			t.Fatal(err)
		}
		if held {
			r.whileHeld(t, func() { r.sweep(t) }, display)
		}
		r.sweep(t)
		for _, a := range []*storage.Alarm{edge, display} {
			if got := r.root(t, a); got != "pdu-1" {
				t.Errorf("held %v: %s's alarm is under %q, want pdu-1", held, a.ComponentName, got)
			}
		}
		if sent := r.sent(t); len(sent) != 0 {
			t.Errorf("held %v: sent %v, want nobody told", held, sent)
		}
	}
}

// The root of a grouped alarm moves under one that opened too long after the
// alarm: the display may name neither, so it stands alone and is told.
func TestAnAlarmWhoseRootMovesUnderALaterOneStandsAlone(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	if _, err := r.gw.CreateComponentDependency(r.ctx, "", "switch-1", storage.ComponentDependencySpec{Upstream: "server-1", Kind: "host"}, r.all, r.all); err != nil {
		t.Fatal(err)
	}
	display := r.down(t, "display-1")
	r.opened(t, display, 8*time.Minute)
	sw := r.down(t, "switch-1")
	r.opened(t, sw, 4*time.Minute)
	// Grouped while the two were four minutes apart.
	if _, err := r.conn.Exec(r.ctx, `update alarm set root_alarm_id = $2::uuid where id = $1::uuid`, display.ID, sw.ID); err != nil {
		t.Fatal(err)
	}
	r.down(t, "server-1")
	if got := r.root(t, sw); got != "server-1" {
		t.Fatalf("the switch is under %q, want server-1", got)
	}
	r.sent(t)
	r.sweep(t)
	if a := r.alarm(t, "display-1", display.ID); a.Caused() || a.PromotedAt == nil {
		t.Errorf("the display's alarm = %+v, want it alone", a)
	}
	if sent := r.sent(t); sent[display.ID] == 0 {
		t.Errorf("sent %v, want the display's alarm told", sent)
	}
}

// The switch recovers and fails again, and the display never came back. Its
// alarm opened long before the second outage, so that outage did not cause it:
// once the first one's end has run its course the display is told.
func TestAnAlarmOpenSinceAnEarlierOutageIsNotPutUnderTheNext(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	first := r.down(t, "switch-1")
	display := r.down(t, "display-1")
	r.opened(t, first, time.Hour)
	r.opened(t, display, time.Hour)
	readsReachable(t, r.ctx, r.gw, "switch-1", "up")
	again := r.down(t, "switch-1")
	if again.ID == first.ID {
		t.Fatal("the switch's alarm did not close and open again")
	}
	late := r.down(t, "display-2")
	if _, err := r.conn.Exec(r.ctx, `update alarm set cleared_at = cleared_at - interval '1 minute' where id = $1::uuid`, first.ID); err != nil {
		t.Fatal(err)
	}
	r.sweep(t)
	if a := r.alarm(t, "display-1", display.ID); a.Caused() || a.PromotedAt == nil {
		t.Errorf("the display's alarm = %+v, want it alone", a)
	}
	if got := r.root(t, late); got != "switch-1" {
		t.Errorf("a display failing after the second outage is under %q, want switch-1", got)
	}
}

// A release that ships a name an operator already uses leaves the operator's
// key in its place (#1432). A rule on that key reads what the operator means by
// it, not the value a defined cause names, so its alarm stands alone.
func TestAnOperatorsKeyOfTheSameNameIsNoDefinedCause(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	for _, sql := range []string{
		`set session_replication_role = replica`,
		`insert into property_type (namespace, name, data_type) select 'local', name, data_type from property_type where namespace = 'builtin' and name = 'signal-state'`,
		`set session_replication_role = origin`,
	} {
		if _, err := r.conn.Exec(r.ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	r.down(t, "server-1")
	if got := r.root(t, r.noSignal(t, "decoder-1")); got != "" {
		t.Errorf("an alarm on the operator's own signal-state is grouped under %s, want it alone", got)
	}
}

// What a round locks is what the chooser could move: of the open alarms below a
// raise, the ones its cause reaches, and that did not open first.
func TestARoundTakesOnlyTheAlarmsItCouldMove(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	if _, err := r.gw.CreateComponentDependency(r.ctx, "", "switch-1", storage.ComponentDependencySpec{Upstream: "server-1", Kind: "host"}, r.all, r.all); err != nil {
		t.Fatal(err)
	}
	fresh, old, feed := r.down(t, "display-1"), r.down(t, "display-2"), r.noSignal(t, "decoder-1")
	r.wornLamp(t, "display-1")
	r.raise(t, "display-1", "high", "cracked panel")
	r.opened(t, old, time.Hour)
	takes := func(a *storage.Alarm) []string {
		t.Helper()
		ids, err := r.gw.ExportRoundTakes(r.ctx, a.ID)
		if err != nil {
			t.Fatal(err)
		}
		slices.Sort(ids)
		return ids
	}
	sw := r.down(t, "switch-1")
	if got, want := takes(sw), []string{fresh.ID}; !slices.Equal(got, want) {
		t.Errorf("the switch's round takes %v, want the fresh display's alarm %v: the decoder's signal comes from the server", got, want)
	}
	// The server feeds the decoder, and hosts the switch above the displays.
	server := r.down(t, "server-1")
	want := []string{fresh.ID, sw.ID, feed.ID}
	slices.Sort(want)
	if got := takes(server); !slices.Equal(got, want) {
		t.Errorf("the server's round takes %v, want %v", got, want)
	}
	// An hour-old outage above the raise could be passed on to the hour-old
	// alarm, so the round takes it now. The fresh one is grouped under the
	// server's alarm already, which the switch's does not move.
	r.opened(t, server, time.Hour)
	if got, want := takes(sw), []string{old.ID}; !slices.Equal(got, want) {
		t.Errorf("under an hour-old outage the switch's round takes %v, want %v", got, want)
	}
}

// Before the upgrade everything below an outage was grouped under it. After it,
// an alarm the outage cannot have caused stands alone and is told once, an alarm
// it can have caused stays quiet, and running the migration again tells nobody.
func TestTheUpgradeFreesAlarmsTheOutageCannotHaveCaused(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	sw := r.down(t, "switch-1")
	lost, early := r.down(t, "display-1"), r.down(t, "display-2")
	lamp, hand := r.wornLamp(t, "display-1"), r.raise(t, "decoder-1", "high", "cracked panel")
	disk := r.raise(t, "amp-1", "high", "disk full")
	below := r.noSignal(t, "speaker-1")
	r.sent(t)
	if err := migrate.RollbackBelow(r.dsn, definedCauseVersion); err != nil {
		t.Fatal(err)
	}
	r.opened(t, early, time.Hour)
	// As the release before left them: under any outage above, told nobody.
	for a, root := range map[*storage.Alarm]*storage.Alarm{early: sw, lamp: sw, hand: sw, below: disk} {
		if _, err := r.conn.Exec(r.ctx, `update alarm set root_alarm_id = $2::uuid where id = $1::uuid`, a.ID, root.ID); err != nil {
			t.Fatal(err)
		}
	}
	if err := migrate.Run(r.dsn); err != nil {
		t.Fatal(err)
	}
	told := map[string]int{}
	tell := func() {
		t.Helper()
		for range 3 {
			r.sweep(t)
			for id, n := range r.sent(t) {
				told[id] += n
			}
		}
	}
	tell()
	// Two action rules page a high alarm, page-ops and page-all; a worn lamp is
	// a warning, which page-all alone takes.
	want := map[string]int{early.ID: 2, lamp.ID: 1, hand.ID: 2, below.ID: 2}
	check := func(when string) {
		t.Helper()
		for _, a := range []*storage.Alarm{early, lamp, hand, below} {
			if got := r.alarm(t, a.ComponentName, a.ID); got.Caused() || got.PromotedAt == nil {
				t.Errorf("%s: %s %q = %+v, want it alone", when, a.ComponentName, a.Message, got)
			}
			if told[a.ID] != want[a.ID] {
				t.Errorf("%s: %s %q was sent %d times, want %d, once a rule", when, a.ComponentName, a.Message, told[a.ID], want[a.ID])
			}
		}
		if got := r.root(t, lost); got != "switch-1" || told[lost.ID] != 0 {
			t.Errorf("%s: the display's reachability alarm is under %q, sent %d times, want it quiet under switch-1", when, got, told[lost.ID])
		}
	}
	check("after the upgrade")
	raw, err := db.FS.ReadFile("migrations/" + definedCauseVersion + "_alarm_defined_cause_recheck.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(raw), "-- migrate:down")
	if _, err := r.conn.Exec(r.ctx, up); err != nil {
		t.Fatal(err)
	}
	tell()
	check("after the same migration again")
}

// A system alarm follows its member's. Once the member's alarm is no longer put
// down to an outside PDU, the system alarm names the member's alarm and stays
// quiet under it, and the system reads its own fault, not impacted.
func TestASystemFollowsAMemberAlarmThatIsNoLongerCaused(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.pager(t)
	f.component(t, "pdu-1")
	f.powers(t, "pdu-1", f.projectorN, 1)
	f.sweep(t)
	pdu := f.down(t, "pdu-1")
	fault := f.alarmAt(t, f.projectorN, "high")
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(f.ctx)
	if _, err := conn.Exec(f.ctx, `update alarm set root_alarm_id = $2::uuid where id = $1::uuid`, fault.ID, pdu.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(f.ctx, `insert into health_recompute_due (component_id) values ($1::uuid)`, f.projector); err != nil {
		t.Fatal(err)
	}
	// What the old release's evaluation left: the system impacted. It is
	// evaluated before the schema goes back, since today's code reads columns
	// that came later.
	f.settle(t)
	if got, want := f.health(t), "outage impacted "+pdu.ID; got != want {
		t.Fatalf("before the upgrade health = %q, want %q", got, want)
	}
	if err := migrate.RollbackBelow(f.dsn, definedCauseVersion); err != nil {
		t.Fatal(err)
	}
	if err := migrate.Run(f.dsn); err != nil {
		t.Fatal(err)
	}
	f.settle(t)
	if got, want := f.health(t), "outage own "+fault.ID; got != want {
		t.Errorf("after the upgrade health = %q, want %q", got, want)
	}
	if open := f.open(t); len(open) != 1 || open[0].RootAlarmID != fault.ID || open[0].PromotedAt != nil {
		t.Errorf("system alarms %+v, want one, grouped under the projector's own alarm", open)
	}
	if n := f.paged(t); n != 0 {
		t.Errorf("%d raises paged for the system, want none: its alarm is the projector's", n)
	}
}

// Every value and kind of relationship a defined cause names is one the
// platform ships, so a renamed key cannot quietly stop a cause.
func TestEveryDefinedCauseNamesAShippedValueAndKind(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	kinds := []string{storage.DependencyPath, storage.DependencyPower, storage.DependencyHost, storage.DependencySignal}
	for _, c := range correlate.Causes {
		for _, key := range []string{c.Key, c.Causes} {
			var ships bool
			if err := r.conn.QueryRow(r.ctx, `select exists (select 1 from property_type where namespace = 'builtin' and name = $1)`, key).Scan(&ships); err != nil {
				t.Fatal(err)
			}
			if !ships {
				t.Errorf("a defined cause names %q, which is no shipped property", key)
			}
		}
		for _, k := range c.Along {
			if !slices.Contains(kinds, k) {
				t.Errorf("a defined cause travels along %q, which is no kind of relationship", k)
			}
		}
	}
}
