package storage_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/correlate"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// Dependency correlation (#3100, ADR-2895, ADR-3737): an alarm on a component
// is caused by its upstream's outage, transitively, where a defined cause says
// it can be. It is marked with its root alarm, stays its own row, and its
// notifications are written suppressed naming the root, so a down switch pages
// once. Any other alarm stands alone.

type corrFixture struct {
	gw    *storage.PG
	dsn   string
	ctx   context.Context
	all   scope.Set
	comps map[string]string
}

// newCorrFixture is a switch with two displays and a decoder reached through
// it, a video server feeding the decoder its stream, an amplifier feeding a
// speaker, and one webhook action rule paging every high raise and clear.
func newCorrFixture(t *testing.T, opts ...storage.Option) *corrFixture {
	t.Helper()
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn, opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	f := &corrFixture{gw: gw, dsn: dsn, ctx: ctx, all: scope.Set{All: true}, comps: map[string]string{}}
	for _, n := range []string{"switch-1", "display-1", "display-2", "decoder-1", "server-1", "amp-1", "speaker-1"} {
		c, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: n}, f.all, f.all, f.all, f.all, f.all)
		if err != nil {
			t.Fatal(err)
		}
		f.comps[n] = c.ID
	}
	// Every rule watched every component before bindings (#3252): the
	// shipped rules bind to the components' product. The probe rule binds to
	// a component when it stops answering (stopAnswering), since none has an
	// endpoint row for its transport to reach.
	bindOfficialRules(t, gw, "generic-device")
	if _, err := gw.CreateEventRule(ctx, "", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "no-signal", SampleKey: correlate.SignalKey,
		Fire: criteria("eq", "absent"), Clear: ptrCriteria(criteria("eq", "present")), Severity: "high"}, f.all); err != nil {
		t.Fatal(err)
	}
	bindEverywhere(t, gw, "no-signal")
	for _, e := range []struct{ dep, up, kind string }{
		{"display-1", "switch-1", connection.KindNetworkLink},
		{"display-2", "switch-1", connection.KindNetworkLink},
		{"decoder-1", "switch-1", connection.KindNetworkLink},
		{"decoder-1", "server-1", connection.KindHDMICable},
		{"speaker-1", "amp-1", connection.KindSpeakerWire},
	} {
		if _, err := storagetest.Connect(ctx, gw, "", e.dep, storagetest.Link{Upstream: e.up, Kind: e.kind}, f.all); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := gw.CreateNotificationTarget(ctx, "", storage.NotificationTargetSpec{Name: "ops-chat", Kind: storage.ChannelWebhook,
		URL: "https://hooks.example.com/ops"}, f.all, storage.SecretUse{}, storage.PeopleUse{}); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateActionRule(ctx, "", storage.ActionRuleSpec{Name: "page-ops", On: []string{"raised", "cleared"},
		When: "severity_rank >= 40", Targets: []string{"ops-chat"}}, f.all); err != nil {
		t.Fatal(err)
	}
	return f
}

// down has comp stop answering: the alarm the shipped reachability rule opens.
func (f *corrFixture) down(t *testing.T, comp string) *storage.Alarm {
	t.Helper()
	return stopAnswering(t, f.ctx, f.gw, comp)
}

// reads lands one property reading on comp.
func (f *corrFixture) reads(t *testing.T, comp, key, value string) {
	t.Helper()
	if err := insertProperties(f.ctx, f.gw, []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: comp, Key: key, Value: value, TS: time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
}

// raisedBy is the open alarm rule raised on comp.
func (f *corrFixture) raisedBy(t *testing.T, comp, rule string) *storage.Alarm {
	t.Helper()
	as, err := f.gw.ListAlarms(f.ctx, comp, storage.AlarmFilter{})
	if err != nil {
		t.Fatal(err)
	}
	for i := range as {
		if as[i].RaisedByRule != nil && *as[i].RaisedByRule == rule {
			return &as[i]
		}
	}
	t.Fatalf("%s opened no %s alarm", comp, rule)
	return nil
}

// noSignal has comp report no signal and returns the alarm that opens.
func (f *corrFixture) noSignal(t *testing.T, comp string) *storage.Alarm {
	t.Helper()
	f.reads(t, comp, correlate.SignalKey, "absent")
	return f.raisedBy(t, comp, "no-signal")
}

// raise raises an alarm by hand: it causes nothing and nothing causes it.
func (f *corrFixture) raise(t *testing.T, comp, severity, key string) *storage.Alarm {
	t.Helper()
	a, err := f.gw.RaiseAlarm(f.ctx, "", comp, storage.AlarmSpec{Severity: severity, Message: comp + " " + key, DedupKey: key})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func (f *corrFixture) alarm(t *testing.T, comp, id string) storage.Alarm {
	t.Helper()
	as, err := f.gw.ListAlarms(f.ctx, comp, storage.AlarmFilter{IncludeCleared: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range as {
		if a.ID == id {
			return a
		}
	}
	t.Fatalf("alarm %s not on %s", id, comp)
	return storage.Alarm{}
}

func (f *corrFixture) rows(t *testing.T, alarmID string) []storage.Notification {
	t.Helper()
	ns, err := f.gw.ListNotifications(f.ctx, storage.NotificationFilter{AlarmID: alarmID}, f.all, scope.Set{}, storage.RecipientView{All: true})
	if err != nil {
		t.Fatal(err)
	}
	return ns
}

// A down switch roots the alarms of what is reached through it: one root, its
// children marked and suppressed naming it, and one notification sent.
func TestASwitchOutageRootsItsDependentsAlarmsAndPagesOnce(t *testing.T) {
	t.Parallel()
	f := newCorrFixture(t)
	root := f.down(t, "switch-1")
	var kids []*storage.Alarm
	for _, c := range []string{"display-1", "display-2", "decoder-1"} {
		kids = append(kids, f.down(t, c))
	}
	if r := f.alarm(t, "switch-1", root.ID); r.Caused() {
		t.Errorf("the switch's own alarm = %+v, want a root", r)
	}
	queued := 0
	for _, n := range f.rows(t, root.ID) {
		if n.Status != storage.NotificationSuppressed {
			queued++
		}
	}
	if queued != 1 {
		t.Errorf("the root wrote %d live notifications, want 1", queued)
	}
	for _, k := range kids {
		a := f.alarm(t, k.ComponentName, k.ID)
		if !a.Caused() || a.RootAlarmID != root.ID || a.RootComponentName != "switch-1" {
			t.Errorf("%s's alarm = root %q on %q, want caused of the switch's %s", k.ComponentName, a.RootAlarmID, a.RootComponentName, root.ID)
		}
		ns := f.rows(t, k.ID)
		if len(ns) == 0 {
			t.Errorf("%s's raise wrote no row; a suppressed row stays on the alarm's history", k.ComponentName)
		}
		for _, n := range ns {
			if n.Status != storage.NotificationSuppressed || n.LastError != storage.CausedSuppressed || n.RootComponentName != "switch-1" {
				t.Errorf("%s's %s row = %s %q root %q, want suppressed as a caused alarm, its root read as switch-1", k.ComponentName, n.Transition, n.Status, n.LastError, n.RootComponentName)
			}
		}
	}
	// A degraded upstream explains nothing, though its rule reads the right
	// value: the amplifier's probe alarm is bound here as a warning.
	if err := storage.ExportBindRule(f.ctx, f.gw, "reachability-lost", storage.EventRuleBindingSpec{Component: "amp-1",
		Overrides: storage.EventRuleOverrides{FireSustain: new(time.Duration(0)), Severity: new("warning")}}); err != nil {
		t.Fatal(err)
	}
	if a := f.down(t, "amp-1"); a.Severity != "warning" {
		t.Fatalf("the amplifier's alarm is %s, want a warning", a.Severity)
	}
	if s := f.alarm(t, "speaker-1", f.noSignal(t, "speaker-1").ID); s.Caused() {
		t.Errorf("the speaker's alarm under a degraded amplifier = root %q, want a root of its own", s.RootAlarmID)
	}
}

// A signal upstream roots too: a down video server explains its decoder's
// "no signal". And an alarm open before its upstream's outage becomes
// caused when the outage opens, its clear then still notifying since
// its raise was announced.
func TestAnOutageRootsTheOpenAlarmsOfWhatDependsOnIt(t *testing.T) {
	t.Parallel()
	f := newCorrFixture(t)
	early := f.noSignal(t, "decoder-1")
	if a := f.alarm(t, "decoder-1", early.ID); a.Caused() {
		t.Fatalf("with nothing upstream down the decoder's alarm = root %q, want a root", a.RootAlarmID)
	}
	// Its raise reaches people before the server goes down.
	for {
		took, err := f.gw.DeliverNext(f.ctx, func(context.Context, storage.NotificationSend) storage.SendResult {
			return storage.SendResult{OK: true, Status: 200}
		})
		if err != nil {
			t.Fatal(err)
		}
		if !took {
			break
		}
	}
	server := f.down(t, "server-1")
	a := f.alarm(t, "decoder-1", early.ID)
	if a.RootAlarmID != server.ID || a.RootComponentName != "server-1" {
		t.Fatalf("after the server's outage the decoder's alarm = root %q on %q, want the server's %s", a.RootAlarmID, a.RootComponentName, server.ID)
	}
	if err := f.gw.ClearAlarm(f.ctx, "", "decoder-1", early.ID); err != nil {
		t.Fatal(err)
	}
	for _, n := range f.rows(t, early.ID) {
		if n.Transition == "cleared" && n.Status == storage.NotificationSuppressed {
			t.Errorf("the clear of an alarm whose raise was announced = %s %q, want it sent", n.Status, n.LastError)
		}
	}
}

// A cycle across kinds keeps the older outage the root: the switch is
// powered from a PDU whose management port is on that switch. The PDU's
// outage opens first, so the switch's, opened after, is its caused alarm,
// and the PDU's alarm is not moved under the newer one.
func TestACycleAcrossKindsKeepsTheOlderOutageTheRoot(t *testing.T) {
	t.Parallel()
	f := newCorrFixture(t)
	if _, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: "pdu-1"}, f.all, f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	if _, err := storagetest.Connect(f.ctx, f.gw, "", "switch-1", storagetest.Link{Upstream: "pdu-1", Kind: connection.KindPowerCord, Port: "1"}, f.all); err != nil {
		t.Fatal(err)
	}
	if _, err := storagetest.Connect(f.ctx, f.gw, "", "pdu-1", storagetest.Link{Upstream: "switch-1", Kind: connection.KindNetworkLink}, f.all); err != nil {
		t.Fatal(err)
	}
	pdu := f.down(t, "pdu-1")
	sw := f.down(t, "switch-1")
	if a := f.alarm(t, "switch-1", sw.ID); a.RootAlarmID != pdu.ID {
		t.Errorf("switch root = %q, want the older PDU outage %s", a.RootAlarmID, pdu.ID)
	}
	if a := f.alarm(t, "pdu-1", pdu.ID); a.RootAlarmID != "" {
		t.Errorf("PDU root = %q, want none: the newer switch outage must not adopt the alarm that roots it", a.RootAlarmID)
	}
}

// An upstream that recovers in the same round a dependent fails roots
// nothing: the round's ends are cleared before its raises are rooted, so the
// display's new alarm is not named caused by the switch alarm that
// closed beside it.
func TestAnUpstreamEndingInTheRoundADependentFiresRootsNothing(t *testing.T) {
	t.Parallel()
	f := newCorrFixture(t)
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(f.ctx) })
	if _, err := f.gw.CreateEventRule(f.ctx, "", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "feed-lost", SampleKey: correlate.ReachableKey,
		Fire: criteria("eq", "down"), FireSustain: 10 * time.Second, Clear: ptrCriteria(criteria("eq", "up")), Severity: "high"}, f.all); err != nil {
		t.Fatal(err)
	}
	bindEverywhere(t, f.gw, "feed-lost")
	feed := func(states ...string) {
		t.Helper()
		var ws []storage.PropertySampleWrite
		for i := 0; i < len(states); i += 2 {
			ws = append(ws, storage.PropertySampleWrite{OwnerKind: "component", OwnerID: states[i], Key: correlate.ReachableKey, Instance: "tcp", Value: states[i+1], TS: time.Now().UTC()})
		}
		if err := insertProperties(f.ctx, f.gw, ws); err != nil {
			t.Fatal(err)
		}
	}
	elapse := func() {
		t.Helper()
		if _, err := conn.Exec(f.ctx, `update component_event_rule_state set since = since - interval '12 seconds'`); err != nil {
			t.Fatal(err)
		}
	}
	ruleAlarm := func(comp string) storage.Alarm {
		t.Helper()
		as, err := f.gw.ListAlarms(f.ctx, comp, storage.AlarmFilter{IncludeCleared: true})
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range as {
			if a.RaisedByRule != nil && *a.RaisedByRule == "feed-lost" {
				return a
			}
		}
		t.Fatalf("no feed-lost alarm on %s", comp)
		return storage.Alarm{}
	}
	feed("switch-1", "down")
	elapse()
	feed("switch-1", "down", "display-1", "down")
	if a := ruleAlarm("switch-1"); a.ClearedAt != nil {
		t.Fatalf("the switch's alarm = %+v, want open", a)
	}
	elapse()
	// One write: the switch recovers and the display's sustain has run.
	feed("switch-1", "up", "display-1", "down")
	if a := ruleAlarm("switch-1"); a.ClearedAt == nil {
		t.Fatalf("the switch's alarm is still open, want it cleared by the round")
	}
	if a := ruleAlarm("display-1"); a.ClearedAt != nil || a.RootAlarmID != "" {
		t.Errorf("the display's alarm = cleared %v root %q, want open and a root of its own", a.ClearedAt, a.RootAlarmID)
	}
}

// A raise still queued when its upstream's outage opens is not sent: the
// delivery tick reads the alarm's root and writes the row suppressed, and
// since that raise never reached anyone, its clear is suppressed too.
func TestAQueuedRaiseIsSuppressedOnceItsUpstreamsOutageOpens(t *testing.T) {
	t.Parallel()
	f := newCorrFixture(t)
	child := f.down(t, "display-1")
	f.down(t, "switch-1")
	sent := map[string]bool{}
	for {
		took, err := f.gw.DeliverNext(f.ctx, func(_ context.Context, n storage.NotificationSend) storage.SendResult {
			sent[n.AlarmID] = true
			return storage.SendResult{}
		})
		if err != nil {
			t.Fatal(err)
		}
		if !took {
			break
		}
	}
	if sent[child.ID] {
		t.Error("the display's raise was sent after the switch's outage explained it")
	}
	for _, n := range f.rows(t, child.ID) {
		if n.Status != storage.NotificationSuppressed || n.LastError != storage.CausedSuppressed || n.RootComponentName != "switch-1" {
			t.Errorf("the display's %s row = %s %q root %q, want suppressed as caused by switch-1", n.Transition, n.Status, n.LastError, n.RootComponentName)
		}
	}
	if err := f.gw.ClearAlarm(f.ctx, "", "display-1", child.ID); err != nil {
		t.Fatal(err)
	}
	for _, n := range f.rows(t, child.ID) {
		if n.Transition == "cleared" && n.Status != storage.NotificationSuppressed {
			t.Errorf("the clear of a raise nobody was told of = %s, want suppressed", n.Status)
		}
	}
}

// A chain names one root: a display behind an edge switch behind a core
// switch, the core going down after the edge, reads the core as its root.
func TestAChainOfOutagesNamesOneRoot(t *testing.T) {
	t.Parallel()
	f := newCorrFixture(t)
	core, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: "core-1"}, f.all, f.all, f.all, f.all, f.all)
	if err != nil {
		t.Fatal(err)
	}
	_ = core
	if _, err := storagetest.Connect(f.ctx, f.gw, "", "switch-1", storagetest.Link{Upstream: "core-1", Kind: connection.KindNetworkLink}, f.all); err != nil {
		t.Fatal(err)
	}
	edge := f.down(t, "switch-1")
	disp := f.down(t, "display-1")
	if a := f.alarm(t, "display-1", disp.ID); a.RootAlarmID != edge.ID {
		t.Fatalf("display root = %q, want the edge switch's %s", a.RootAlarmID, edge.ID)
	}
	coreDown := f.down(t, "core-1")
	if a := f.alarm(t, "switch-1", edge.ID); a.RootAlarmID != coreDown.ID {
		t.Errorf("edge switch root = %q, want the core's %s", a.RootAlarmID, coreDown.ID)
	}
	if a := f.alarm(t, "display-1", disp.ID); a.RootAlarmID != coreDown.ID {
		t.Errorf("display root = %q, want the core's %s: a chain names one root", a.RootAlarmID, coreDown.ID)
	}
}

// Only an outage or a port's link explains: a warning on a switch port's
// error counter does not root the camera plugged into that port (#3100).
func TestOnlyAPortsLinkAlarmRootsWhatIsPluggedIntoIt(t *testing.T) {
	t.Parallel()
	f := newCorrFixture(t)
	if _, err := storagetest.Connect(f.ctx, f.gw, "", "speaker-1", storagetest.Link{Upstream: "switch-1", Kind: connection.KindNetworkLink, Port: "ge2"}, f.all); err != nil {
		t.Fatal(err)
	}
	// A hand-raised alarm keyed like a rule's port alarm is no rule on the
	// port's link, so it explains nothing.
	if _, err := f.gw.RaiseAlarm(f.ctx, "", "switch-1", storage.AlarmSpec{Severity: "warning", Message: "ge2 errors", DedupKey: "ge2"}); err != nil {
		t.Fatal(err)
	}
	first := f.down(t, "speaker-1")
	if a := f.alarm(t, "speaker-1", first.ID); a.Caused() {
		t.Errorf("a warning on switch-1 rooted speaker-1: %+v", a.RootAlarmID)
	}
	// A rule on the port's link, a warning (the switch is not out), roots the
	// speaker on ge2, already open, and nothing on another port.
	if _, err := f.gw.CreateEventRule(f.ctx, "", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "port-down", SampleKey: storage.PortLinkKey,
		Fire: criteria("eq", "down"), Clear: ptrCriteria(criteria("eq", "up")), Severity: "warning"}, f.all); err != nil {
		t.Fatal(err)
	}
	bindEverywhere(t, f.gw, "port-down")
	link := func(port string) {
		t.Helper()
		if err := insertProperties(f.ctx, f.gw, []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: "switch-1",
			Key: storage.PortLinkKey, Instance: port, Value: "down", TS: time.Now().UTC()}}); err != nil {
			t.Fatal(err)
		}
	}
	link("ge5")
	if a := f.alarm(t, "speaker-1", first.ID); a.Caused() {
		t.Errorf("ge5 going down rooted the speaker on ge2: %+v", a.RootAlarmID)
	}
	link("ge2")
	if a := f.alarm(t, "speaker-1", first.ID); !a.Caused() || a.RootComponentName != "switch-1" {
		t.Errorf("ge2 going down left the speaker plugged into it = root %q, want switch-1's port alarm", a.RootAlarmID)
	}
}

// An outage's adoption never waits on a dependent's alarm row another
// transaction holds (an operator clearing it): it skips it, so the raise,
// which may hold health locks inside an ingest, cannot deadlock against a
// clear that took the row first (#3100).
func TestAnOutagesAdoptionSkipsAnAlarmRowItCannotLock(t *testing.T) {
	t.Parallel()
	f := newCorrFixture(t)
	child := f.down(t, "display-1")
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(f.ctx)
	tx, err := conn.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(f.ctx) }()
	if _, err := tx.Exec(f.ctx, `select 1 from alarm where id = $1 for update`, child.ID); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(f.ctx, 10*time.Second)
	defer cancel()
	stopAnswering(t, ctx, f.gw, "switch-1")
	if err := tx.Rollback(f.ctx); err != nil {
		t.Fatal(err)
	}
	if a := f.alarm(t, "display-1", child.ID); a.Caused() {
		t.Errorf("the held alarm was rooted through its lock: %+v", a.RootAlarmID)
	}
}

// The delivery tick rooting a queued raise moves the component's cause: it is
// marked, and the sweep records the edge (#3102).
func TestADeliveryThatRootsARaiseRecordsTheComponentImpacted(t *testing.T) {
	t.Parallel()
	f := newCorrFixture(t)
	child := f.down(t, "display-1")
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(f.ctx)
	// The race of two raises committing together, made by hand: the switch's
	// alarm opens without adopting the display's.
	var root string
	if err := conn.QueryRow(f.ctx, `insert into alarm (component_id, severity, message, dedup_key, raised_by_rule_id)
		select c.id, 'high', 'switch down', 'rule:' || r.id || ':tcp', r.id from component c, component_event_rule r
		where c.name = 'switch-1' and r.name = 'reachability-lost' returning id::text`).Scan(&root); err != nil {
		t.Fatal(err)
	}
	for {
		took, err := f.gw.DeliverNext(f.ctx, func(context.Context, storage.NotificationSend) storage.SendResult {
			return storage.SendResult{OK: true, Status: 200}
		})
		if err != nil {
			t.Fatal(err)
		}
		if !took {
			break
		}
	}
	if a := f.alarm(t, "display-1", child.ID); a.RootAlarmID != root {
		t.Fatalf("the delivery left the display's alarm = root %q, want %s", a.RootAlarmID, root)
	}
	if err := f.gw.SweepEventRules(f.ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	var cause, rootRec string
	if err := conn.QueryRow(f.ctx, `select coalesce(p.cause, ''), coalesce(p.root_alarm_id::text, '') from property p
		join property_type pt on pt.id = p.property_type_id join component c on c.id = p.component_id
		where c.name = 'display-1' and pt.name = 'health' order by p.id desc limit 1`).Scan(&cause, &rootRec); err != nil {
		t.Fatal(err)
	}
	if cause != "impacted" || rootRec != root {
		t.Errorf("display-1's recorded health = %q root %q, want impacted by %s", cause, rootRec, root)
	}
}

// stmtCounter counts the statements a gateway issues that contain a fragment.
type stmtCounter struct {
	mu   sync.Mutex
	seen []string
}

func (s *stmtCounter) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seen = append(s.seen, strings.Join(strings.Fields(d.SQL), " "))
	return ctx
}

func (s *stmtCounter) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func (s *stmtCounter) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seen = nil
}

func (s *stmtCounter) count(fragment string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, q := range s.seen {
		if strings.Contains(q, fragment) {
			n++
		}
	}
	return n
}

// A fleet-wide outage adopts in sets (#3632): a switch going down under
// every display it reaches, each display's alarm already open, roots them
// all, through the edge switch between, from one read of the round's inputs
// and one write, however many there are.
func TestAFleetWideOutageAdoptsInSets(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	counter := &stmtCounter{}
	gw, err := storage.NewPG(ctx, storagetest.NewDSN(t), storage.WithQueryTracer(counter))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	all := scope.Set{All: true}
	const n = 40
	for _, name := range []string{"core-sw", "edge-sw"} {
		if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: name}, all, all, all, all, all); err != nil {
			t.Fatal(err)
		}
	}
	var displays []*storage.Alarm
	for i := range n {
		name := fmt.Sprintf("display-%02d", i)
		if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: name}, all, all, all, all, all); err != nil {
			t.Fatal(err)
		}
		sw := "core-sw"
		if i%2 == 1 {
			sw = "edge-sw"
		}
		if _, err := storagetest.Connect(ctx, gw, "", name, storagetest.Link{Upstream: sw, Kind: connection.KindNetworkLink}, all); err != nil {
			t.Fatal(err)
		}
		a := stopAnswering(t, ctx, gw, name)
		if a.RootAlarmID != "" {
			t.Fatalf("%s's alarm opened rooted under %s with nothing above it down", name, a.RootAlarmID)
		}
		displays = append(displays, a)
	}
	if _, err := storagetest.Connect(ctx, gw, "", "edge-sw", storagetest.Link{Upstream: "core-sw", Kind: connection.KindNetworkLink}, all); err != nil {
		t.Fatal(err)
	}
	counter.reset()
	root := stopAnswering(t, ctx, gw, "core-sw")
	if reads, writes := counter.count("named_rule(id, key) as"), counter.count("update alarm a set root_alarm_id"); reads != 1 || writes != 1 {
		t.Errorf("the core switch's outage read its round %d times and wrote roots %d times, want once each for %d alarms", reads, writes, n)
	}
	for i, d := range displays {
		as, err := gw.ListAlarms(ctx, fmt.Sprintf("display-%02d", i), storage.AlarmFilter{})
		if err != nil {
			t.Fatal(err)
		}
		if len(as) != 1 || as[0].ID != d.ID || as[0].RootAlarmID != root.ID {
			t.Fatalf("display-%02d's alarm = %+v, want it adopted under the core switch's %s", i, as, root.ID)
		}
	}
}
