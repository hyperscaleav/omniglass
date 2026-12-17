package bus

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/querycount"
	ogv1 "github.com/hyperscaleav/omniglass/proto/og/v1"
	"github.com/jackc/pgx/v5"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"google.golang.org/protobuf/proto"
)

// countingStore counts the fan-out's reads, so a test can tell confinement
// dropped a batch before any identity was read.
type countingStore struct {
	*storage.PG
	resolves atomic.Int64
}

func (c *countingStore) ResolveIdentityBindings(ctx context.Context, ids map[string][]storage.IdentityKey) (map[string]*storage.IdentityResolution, error) {
	c.resolves.Add(1)
	return c.PG.ResolveIdentityBindings(ctx, ids)
}

// fanIngest is an observing component (meetings-cloud) polled by outpost-a's task t-rooms
// over its http endpoint, two of its room ids bound to systems, and a second
// outpost holding a task of its own on another component.
type fanIngest struct {
	ctx        context.Context
	gw         *storage.PG
	store      *countingStore
	conn       *pgx.Conn
	srv        *Server
	observedBy string
	actor      string
	seq        int
}

func newFanIngest(t *testing.T, opts ...storage.Option) *fanIngest {
	t.Helper()
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn, opts...)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	t.Cleanup(gw.Close)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(ctx) })
	all := scope.Set{All: true}
	for _, n := range []string{"outpost-a", "outpost-b"} {
		if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: n}, all, all); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []string{"meetings-cloud", "other-cloud"} {
		if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: c}, all, all, all, all, all); err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range []string{"room-a", "room-b", "room-c"} {
		if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: s}, all, all, all); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := conn.Exec(ctx, `
		insert into endpoint (name, transport, component, outpost_id, params) values
			('http', 'http', (select id from component where name = 'meetings-cloud'), (select user_id from outpost where name = 'outpost-a'), '{"target":"127.0.0.1:443"}'::jsonb),
			('http-b', 'http', (select id from component where name = 'other-cloud'), (select user_id from outpost where name = 'outpost-b'), '{"target":"127.0.0.1:443"}'::jsonb);
		insert into task (id, mode, endpoint_id, enabled) values
			('t-rooms', 'poll', (select id from endpoint where name = 'http'), true),
			('t-other', 'poll', (select id from endpoint where name = 'http-b'), true)`); err != nil {
		t.Fatalf("endpoints and tasks: %v", err)
	}
	f := &fanIngest{ctx: ctx, gw: gw, conn: conn}
	if err := conn.QueryRow(ctx, `select id::text from component where name = 'meetings-cloud'`).Scan(&f.observedBy); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{Username: "root", SecretHash: make([]byte, 32), Prefix: "root0000"}); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(ctx, `select user_id from person where username = 'root'`).Scan(&f.actor); err != nil {
		t.Fatal(err)
	}
	f.bind(t, "zr-a", "room-a")
	f.bind(t, "zr-b", "room-b")
	f.store = &countingStore{PG: gw}
	f.srv = &Server{store: f.store, orphans: newOrphanTally(orphanWindow)}
	return f
}

func (f *fanIngest) scopes() storage.IdentityBindingScopes {
	all := scope.Set{All: true}
	return storage.IdentityBindingScopes{ComponentRead: all, ComponentUpdate: all, SystemRead: all, SystemUpdate: all}
}

func (f *fanIngest) bind(t *testing.T, value, system string) {
	t.Helper()
	if _, err := f.gw.PutIdentityBinding(f.ctx, f.actor, "meetings-cloud", "ucc-room-id", value, storage.IdentityBindingOwner{Kind: "system", Name: system}, f.scopes()); err != nil {
		t.Fatalf("bind %s: %v", value, err)
	}
}

// deliver hands a batch to the real handler as JetStream would and fails
// unless it was acked.
func (f *fanIngest) deliver(t *testing.T, subject string, ev *ogv1.TelemetryBatch, id string) {
	t.Helper()
	data, err := proto.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	if id == "" {
		f.seq++
		id = fmt.Sprintf("fan-%d", f.seq)
	}
	m := &deliveredMsg{subject: subject, data: data, header: nats.Header{jetstream.MsgIDHeader: []string{id}}}
	f.srv.handleTelemetry(m)
	if !m.acked || m.termed || m.naked {
		t.Fatalf("batch %s: acked=%v termed=%v naked=%v", id, m.acked, m.termed, m.naked)
	}
}

// rooms is the room list as both arrivals carry it: each room's call state,
// named by its room id, and one unidentified sample about the observing component itself.
func rooms(ids ...string) *ogv1.TelemetryBatch {
	ev := &ogv1.TelemetryBatch{Metrics: []*ogv1.MetricSample{{Name: "participant-count", Value: 1}}}
	for i, id := range ids {
		state := "active"
		if i%2 == 1 {
			state = "idle"
		}
		ev.Properties = append(ev.Properties, &ogv1.PropertySample{Name: "call-state", ValueJson: `"` + state + `"`, Identity: room(id)})
		ev.Metrics = append(ev.Metrics, &ogv1.MetricSample{Name: "participant-count", Value: float64(i + 2), Identity: room(id)})
	}
	return ev
}

func (f *fanIngest) outpostLane(ev *ogv1.TelemetryBatch) (string, *ogv1.TelemetryBatch) {
	ev.TaskId, ev.OutpostId = "t-rooms", "outpost-a"
	return collection.TelemetrySubject("outpost-a"), asTick(ev)
}

func (f *fanIngest) webhookLane(ev *ogv1.TelemetryBatch) (string, *ogv1.TelemetryBatch) {
	ev.Owner, ev.Source = &ogv1.Owner{Kind: "component", Ref: f.observedBy}, "http"
	return collection.APITelemetrySubject, ev
}

// landed is every observed row on a system, as evaluation key value instance
// source, sorted.
func (f *fanIngest) landed(t *testing.T) []string {
	t.Helper()
	rows, err := f.conn.Query(f.ctx, `
		select s.name, t.name, p.value #>> '{}', p.instance, p.source, p.provenance from property p
			join system s on s.id = p.system_id join property_type t on t.id = p.property_type_id where p.provenance = 'observed'
		union all
		select s.name, t.name, m.value::text, m.instance, m.source, m.provenance from `+storagetest.MetricRows+` m
			join system s on s.id = m.system_id join metric_type t on t.id = m.metric_type_id where m.provenance = 'observed'`)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for rows.Next() {
		var a, b, c, d, e, g string
		if err := rows.Scan(&a, &b, &c, &d, &e, &g); err != nil {
			t.Fatal(err)
		}
		out = append(out, strings.Join([]string{a, b, c, "[" + d + "]", e, g}, " "))
	}
	sort.Strings(out)
	return out
}

func (f *fanIngest) count(t *testing.T, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := f.conn.QueryRow(f.ctx, sql, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return n
}

// TestBothArrivalsFanOutTheSameRows is the epic's acceptance (#1282): a
// outpost polling the observing component's room list and the observing component posting the same
// list to its webhook land the same rows, each room's values on its bound
// system, observed, at the empty instance, naming the observing component and its
// endpoint in source; the unidentified sample stays on the observing component; the
// unbound room lands nowhere and waits in the observing component's inbox.
func TestBothArrivalsFanOutTheSameRows(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	got := map[string][]string{}
	for _, lane := range []string{"outpost", "webhook"} {
		f := newFanIngest(t)
		subject, ev := f.outpostLane(rooms("zr-a", "zr-b", "zr-x"))
		if lane == "webhook" {
			subject, ev = f.webhookLane(rooms("zr-a", "zr-b", "zr-x"))
		}
		f.deliver(t, subject, ev, "")
		got[lane] = f.landed(t)
		if n := f.count(t, `select count(*) from `+storagetest.MetricRows+` metric where component_id = $1`, f.observedBy); n != 1 {
			t.Errorf("%s: the observing component holds %d metric rows, want its one unidentified sample", lane, n)
		}
		if n := f.count(t, `select count(*) from property where component_id = $1`, f.observedBy); n != 0 {
			t.Errorf("%s: an identified value landed on the observing component (%d rows)", lane, n)
		}
		// The owner-level read shows it: an empty instance is the owner's
		// own series, never a retired observer.
		effs, err := f.gw.EffectiveProperties(f.ctx, "system", "room-a", scope.Set{All: true})
		if err != nil {
			t.Fatal(err)
		}
		shown := false
		for _, e := range effs {
			if e.PropertyTypeName == "call-state" && e.Reconciliation != nil && string(e.Reconciliation.Is) == `"active"` {
				shown = true
			}
		}
		if !shown {
			t.Errorf("%s: room-a's properties read %+v, want call-state is active", lane, effs)
		}
		inbox, err := f.gw.ListUnboundIdentities(f.ctx, "meetings-cloud", scope.Set{All: true})
		if err != nil || len(inbox) != 1 || inbox[0].Value != "zr-x" || inbox[0].Count != 2 {
			t.Errorf("%s: inbox = %+v (%v), want zr-x heard twice", lane, inbox, err)
		}
	}
	want := []string{
		"room-a call-state active [] meetings-cloud/http observed",
		"room-a participant-count 2 [] meetings-cloud/http observed",
		"room-b call-state idle [] meetings-cloud/http observed",
		"room-b participant-count 3 [] meetings-cloud/http observed",
	}
	for lane, rows := range got {
		if strings.Join(rows, "\n") != strings.Join(want, "\n") {
			t.Errorf("%s lane landed:\n%s\nwant:\n%s", lane, strings.Join(rows, "\n"), strings.Join(want, "\n"))
		}
	}
}

// TestFanOutFollowsTheBindings: binding an unbound identity makes its next
// value land on the owner with no restart; deleting the binding makes the
// next one unbound again; a redelivery lands nothing twice; an outpost-probe key
// named under a bound identity is never written on the owner.
func TestFanOutFollowsTheBindings(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newFanIngest(t)
	subject, ev := f.outpostLane(rooms("zr-x"))
	f.deliver(t, subject, ev, "first")
	f.deliver(t, subject, ev, "first") // a redelivery
	inbox, _ := f.gw.ListUnboundIdentities(f.ctx, "meetings-cloud", scope.Set{All: true})
	if len(inbox) != 1 || inbox[0].Count != 2 {
		t.Fatalf("inbox = %+v, want zr-x heard twice once (the redelivery counted nothing)", inbox)
	}

	f.bind(t, "zr-x", "room-c")
	if inbox, _ := f.gw.ListUnboundIdentities(f.ctx, "meetings-cloud", scope.Set{All: true}); len(inbox) != 0 {
		t.Errorf("after binding, the inbox still holds %+v", inbox)
	}
	probed := rooms("zr-x")
	probed.Metrics = append(probed.Metrics, &ogv1.MetricSample{Name: "tcp-connect-time", Value: 1, Identity: room("zr-x")})
	subject, ev = f.outpostLane(probed)
	f.deliver(t, subject, ev, "")
	if n := f.count(t, `select count(*) from property p join system s on s.id = p.system_id where s.name = 'room-c' and p.provenance = 'observed'`); n != 1 {
		t.Errorf("after binding, room-c holds %d call-state rows, want one", n)
	}
	if n := f.count(t, `select count(*) from `+storagetest.MetricRows+` m join metric_type t on t.id = m.metric_type_id where t.name = 'tcp-connect-time'`); n != 0 {
		t.Errorf("an outpost-probe key under a bound identity landed %d rows", n)
	}

	if err := f.gw.DeleteIdentityBinding(f.ctx, f.actor, "meetings-cloud", "ucc-room-id", "zr-x", f.scopes()); err != nil {
		t.Fatal(err)
	}
	subject, ev = f.outpostLane(rooms("zr-x"))
	f.deliver(t, subject, ev, "")
	if n := f.count(t, `select count(*) from `+storagetest.MetricRows+` m join system s on s.id = m.system_id where s.name = 'room-c'`); n != 1 {
		t.Errorf("after unbinding, room-c holds %d metric rows, want the one landed while bound", n)
	}
	inbox, _ = f.gw.ListUnboundIdentities(f.ctx, "meetings-cloud", scope.Set{All: true})
	if len(inbox) != 1 || inbox[0].Value != "zr-x" {
		t.Errorf("after unbinding, inbox = %+v, want zr-x again", inbox)
	}
}

// TestConfinementComesBeforeTheFanOut: an outpost cannot land a fanned value
// through another outpost's task: the batch is an orphan, dropped before any
// identity is read, and nothing lands on the bound owners.
func TestConfinementComesBeforeTheFanOut(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newFanIngest(t)
	ev := rooms("zr-a", "zr-b")
	ev.TaskId, ev.OutpostId = "t-rooms", "outpost-b"
	f.deliver(t, collection.TelemetrySubject("outpost-b"), asTick(ev), "")
	if n := f.store.resolves.Load(); n != 0 {
		t.Errorf("an orphan batch's identities were read %d times, want none", n)
	}
	if rows := f.landed(t); len(rows) != 0 {
		t.Errorf("an orphan batch landed %v on the bound owners", rows)
	}
	// And an outpost's own task on another component cannot reach this
	// observing component's bindings: its identities resolve on its own observing component.
	ev = rooms("zr-a")
	ev.TaskId, ev.OutpostId = "t-other", "outpost-b"
	f.deliver(t, collection.TelemetrySubject("outpost-b"), asTick(ev), "")
	if rows := f.landed(t); len(rows) != 0 {
		t.Errorf("another observing component's batch landed %v on meetings-cloud's owners", rows)
	}
}

// TestFanOutResolvesOwnersInOneRead: a batch of two hundred identified
// records, each about its own bound system, issues exactly the statements a
// batch of three does: the identities resolve in one read, the gateway's
// fence is one read, and each owner's arc comes with it (#1282). Measured on
// the metric lane, which lands in one statement however many rows; the
// property lane writes a row per statement, as it always has.
func TestFanOutResolvesOwnersInOneRead(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	counter := querycount.New()
	f := newFanIngest(t, storage.WithQueryTracer(counter))
	all := scope.Set{All: true}
	for i := range 200 {
		name := fmt.Sprintf("room-%03d", i)
		if _, err := f.gw.CreateSystem(f.ctx, "", storage.SystemSpec{Name: name}, all, all, all); err != nil {
			t.Fatal(err)
		}
		f.bind(t, fmt.Sprintf("zr-%03d", i), name)
	}
	statements := func(n int) int {
		ev := &ogv1.TelemetryBatch{}
		for i := range n {
			ev.Metrics = append(ev.Metrics, &ogv1.MetricSample{Name: "participant-count", Value: float64(i), Identity: room(fmt.Sprintf("zr-%03d", i))})
		}
		subject, tick := f.outpostLane(ev)
		f.deliver(t, subject, tick, "") // warm the catalog and the first rows
		counter.Reset()
		subject, tick = f.outpostLane(ev)
		f.deliver(t, subject, tick, "")
		return counter.N()
	}
	three, many := statements(3), statements(200)
	if three != many {
		t.Errorf("a batch of 200 identified records issued %d statements, a batch of 3 issued %d: the fan-out reads per owner\n%s",
			many, three, strings.Join(counter.Summary(), "\n"))
	}
	if n := f.count(t, `select count(*) from `+storagetest.MetricRows+` m join system s on s.id = m.system_id`); n != 2*3+2*200 {
		t.Errorf("landed %d fanned metric rows, want %d", n, 2*3+2*200)
	}
}

// TestAnOwnersRuleJudgesAFannedValue: a fanned value is the owner's sample
// like any other, so an event rule over its key raises the alarm on the
// owner it fanned out to, never on the observing component. Owned here by a component:
// event rules do not yet judge a system's samples (#1002), so a system
// owner's rule waits on that issue.
func TestAnOwnersRuleJudgesAFannedValue(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newFanIngest(t)
	all := scope.Set{All: true}
	if _, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: "bar-p"}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.PutIdentityBinding(f.ctx, f.actor, "meetings-cloud", "ucc-room-id", "zr-p",
		storage.IdentityBindingOwner{Kind: "component", Name: "bar-p"}, f.scopes()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.CreateEventRule(f.ctx, "", storage.EventRuleSpec{Name: "in-a-call", SampleKey: "call-state",
		Fire: rules.Criteria{Expr: `value == "active"`}, Severity: "high", FireEventType: "rule-fired"}, all); err != nil {
		t.Fatal(err)
	}
	// The component reports call-state only as the observing component fans it in, which
	// a binding's fit check does not read, so it is bound directly (#3252).
	if _, err := f.conn.Exec(f.ctx, `insert into component_event_rule_binding (rule_id, component_id)
		select r.id, c.id from component_event_rule r, component c where r.name = $1 and c.name = $2`, "in-a-call", "bar-p"); err != nil {
		t.Fatal(err)
	}
	subject, ev := f.webhookLane(&ogv1.TelemetryBatch{Properties: []*ogv1.PropertySample{
		{Name: "call-state", ValueJson: `"active"`, Identity: room("zr-p")}}})
	f.deliver(t, subject, ev, "")
	got, err := f.gw.ListAlarms(f.ctx, "bar-p", storage.AlarmFilter{})
	if err != nil || len(got) != 1 {
		t.Fatalf("alarms on the owner = %+v (%v), want the rule's one alarm", got, err)
	}
	if observedBy, _ := f.gw.ListAlarms(f.ctx, "meetings-cloud", storage.AlarmFilter{}); len(observedBy) != 0 {
		t.Errorf("the observing component raised %d alarms for a value it fanned out", len(observedBy))
	}
}

// TestARulesFannedAlarmClearsAcrossAObserverRename (#2885): a rule reduces
// across an instance's observers, and a fanned row's observer is its
// observing component and endpoint, never the observing component's name when it was written. So
// after a rename the observing component's clearing value is the same observer as its
// firing one, not a second observer whose frozen reading holds the alarm
// open.
func TestARulesFannedAlarmClearsAcrossAObserverRename(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newFanIngest(t)
	all := scope.Set{All: true}
	if _, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: "bar-r"}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.PutIdentityBinding(f.ctx, f.actor, "meetings-cloud", "ucc-room-id", "zr-r",
		storage.IdentityBindingOwner{Kind: "component", Name: "bar-r"}, f.scopes()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.CreateEventRule(f.ctx, "", storage.EventRuleSpec{Name: "in-a-call-r", SampleKey: "call-state",
		Fire: rules.Criteria{Expr: `value == "active"`}, Severity: "high", FireEventType: "rule-fired"}, all); err != nil {
		t.Fatal(err)
	}
	// The component reports call-state only as the observing component fans it in, which
	// a binding's fit check does not read, so it is bound directly (#3252).
	if _, err := f.conn.Exec(f.ctx, `insert into component_event_rule_binding (rule_id, component_id)
		select r.id, c.id from component_event_rule r, component c where r.name = $1 and c.name = $2`, "in-a-call-r", "bar-r"); err != nil {
		t.Fatal(err)
	}
	callState := func(state string) *ogv1.TelemetryBatch {
		return &ogv1.TelemetryBatch{Properties: []*ogv1.PropertySample{{Name: "call-state", ValueJson: `"` + state + `"`, Identity: room("zr-r")}}}
	}
	open := func() int {
		got, err := f.gw.ListAlarms(f.ctx, "bar-r", storage.AlarmFilter{})
		if err != nil {
			t.Fatal(err)
		}
		return len(got)
	}
	subject, ev := f.webhookLane(callState("active"))
	f.deliver(t, subject, ev, "")
	if n := open(); n != 1 {
		t.Fatalf("the fanned call active: %d alarms on the owner, want 1", n)
	}
	if _, err := f.gw.RenameComponent(f.ctx, f.actor, "meetings-cloud", "rooms-cloud", all, all, false); err != nil {
		t.Fatalf("rename the observing component: %v", err)
	}
	subject, ev = f.webhookLane(callState("idle"))
	f.deliver(t, subject, ev, "")
	if n := open(); n != 0 {
		var dump string
		_ = f.conn.QueryRow(f.ctx, `select string_agg(p.instance || '|' || p.source || '|' || coalesce(p.observed_by_id::text,'-') || '|' || (p.value #>> '{}'), ' ; ') from property p join component c on c.id = p.component_id where c.name = 'bar-r'`).Scan(&dump)
		t.Fatalf("the renamed observing component's call idle: %d alarms on the owner, want the alarm cleared; rows %s", n, dump)
	}
}

// TestAFannedSampleNamesItsObserverAcrossARename: a fanned sample records its
// observing component by uuid, so renaming the observing component never orphans the history that
// says where a value came from: the sample still resolves to it and reads
// with its new name.
func TestAFannedSampleNamesItsObserverAcrossARename(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newFanIngest(t)
	all := scope.Set{All: true}
	subject, ev := f.outpostLane(rooms("zr-a"))
	f.deliver(t, subject, ev, "")
	if n := f.count(t, `select count(*) from property where observed_by_id = $1::uuid`, f.observedBy); n != 1 {
		t.Fatalf("%d fanned property rows record the observing component by uuid, want one", n)
	}
	if _, err := f.gw.RenameComponent(f.ctx, f.actor, "meetings-cloud", "rooms-cloud", all, all, false); err != nil {
		t.Fatalf("rename the observing component: %v", err)
	}
	props, err := f.gw.ListPropertySeries(f.ctx, "system", "room-a", "call-state", 0, 10)
	if err != nil || len(props) != 1 {
		t.Fatalf("room-a's call-state = %+v (%v), want one row", props, err)
	}
	if props[0].Source != "rooms-cloud/http" {
		t.Errorf("after the rename the fanned sample reads source %q, want rooms-cloud/http", props[0].Source)
	}
	metrics, err := f.gw.ListMetricSeries(f.ctx, "system", "room-a", "participant-count", 0, 10)
	if err != nil || len(metrics) != 1 || metrics[0].Source != "rooms-cloud/http" {
		t.Errorf("room-a's participant-count = %+v (%v), want one row naming rooms-cloud/http", metrics, err)
	}
}

// TestATickResolvesEveryObserverInOneRead: an outpost tick whose groups poll two
// observing components, each naming identities bound on its own observing component, resolves them
// all in one read (#1582), and each value still lands on the owner its own
// observing component binds: a value fans out only through its group's observing component.
func TestATickResolvesEveryObserverInOneRead(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newFanIngest(t)
	all := scope.Set{All: true}
	if _, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: "rooms-cloud"}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := f.conn.Exec(f.ctx, `
		insert into endpoint (name, transport, component, outpost_id, params) values
			('http-r', 'http', (select id from component where name = 'rooms-cloud'), (select user_id from outpost where name = 'outpost-a'), '{"target":"127.0.0.1:443"}'::jsonb);
		insert into task (id, mode, endpoint_id, enabled) values
			('t-rooms-2', 'poll', (select id from endpoint where name = 'http-r'), true)`); err != nil {
		t.Fatalf("second observing component: %v", err)
	}
	// zr-b is bound on meetings-cloud to room-b; on rooms-cloud the same id
	// is another room's, so a mixed-up resolution lands it on the wrong one.
	if _, err := f.gw.PutIdentityBinding(f.ctx, f.actor, "rooms-cloud", "ucc-room-id", "zr-b", storage.IdentityBindingOwner{Kind: "system", Name: "room-c"}, f.scopes()); err != nil {
		t.Fatalf("bind on rooms-cloud: %v", err)
	}
	meetings, other := rooms("zr-a"), rooms("zr-b")
	meetings.TaskId, other.TaskId = "t-rooms", "t-rooms-2"
	tick := asTick(meetings)
	tick.OutpostId = "outpost-a"
	tick.Groups = append(tick.Groups, asTick(other).GetGroups()...)
	f.deliver(t, collection.TelemetrySubject("outpost-a"), tick, "")
	if n := f.store.resolves.Load(); n != 1 {
		t.Errorf("a tick fanning on two observing components read its identities %d times, want once", n)
	}
	want := []string{
		"room-a call-state active [] meetings-cloud/http observed",
		"room-a participant-count 2 [] meetings-cloud/http observed",
		"room-c call-state active [] rooms-cloud/http-r observed",
		"room-c participant-count 2 [] rooms-cloud/http-r observed",
	}
	if got := f.landed(t); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("landed:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestAFannedValueIsLiveWhileItsObserverStillReportsIt holds ADR-2877 point 6
// for a observer-fanned value: its source names the observing component's endpoint, not
// one of the owner's, so it is live while that endpoint exists and the
// observing component's binding for the owner exists. Removing the binding ends it, as
// deleting the observing component's endpoint does: the value is frozen (nothing
// refreshes it) and the owner-level read leaves it out, while its rows stay
// on their series.
func TestAFannedValueIsLiveWhileItsObserverStillReportsIt(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	callState := func(f *fanIngest) string {
		t.Helper()
		effs, err := f.gw.EffectiveProperties(f.ctx, "system", "room-a", scope.Set{All: true})
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range effs {
			if e.PropertyTypeName == "call-state" && e.Reconciliation != nil {
				return string(e.Reconciliation.Is)
			}
		}
		return ""
	}
	f := newFanIngest(t)
	subject, ev := f.outpostLane(rooms("zr-a"))
	f.deliver(t, subject, ev, "")
	if got := callState(f); got != `"active"` {
		t.Fatalf("a bound room: call-state is %q, want active", got)
	}
	if err := f.gw.DeleteIdentityBinding(f.ctx, f.actor, "meetings-cloud", "ucc-room-id", "zr-a", f.scopes()); err != nil {
		t.Fatalf("unbind zr-a: %v", err)
	}
	if got := callState(f); got != "" {
		t.Fatalf("the binding removed: call-state is %q, want no live value", got)
	}
	if n := f.count(t, `select count(*) from property p join system s on s.id = p.system_id where s.name = 'room-a' and p.provenance = 'observed'`); n != 1 {
		t.Fatalf("the binding removed: room-a holds %d property rows, want its one row kept", n)
	}

	// Bound again it is live again; its observing component's endpoint deleted ends it.
	f.bind(t, "zr-a", "room-a")
	if got := callState(f); got != `"active"` {
		t.Fatalf("rebound: call-state is %q, want active", got)
	}
	if _, err := f.conn.Exec(f.ctx, `delete from endpoint where name = 'http'`); err != nil {
		t.Fatalf("delete the observing component's endpoint: %v", err)
	}
	if got := callState(f); got != "" {
		t.Fatalf("the observing component's endpoint deleted: call-state is %q, want no live value", got)
	}
}

// TestARenamedObserverIsStillOneObserver: a fanned value's source carries the
// observing component's name as it was when written, so the observer it names is the
// observing component by id and its endpoint, never the name. Across a rename, an
// unchanged value is no transition of the observing component's series, and a changed
// one replaces the old reading rather than standing beside it as a second
// live observer whose frozen value holds the owner in drift.
func TestARenamedObserverIsStillOneObserver(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newFanIngest(t)
	all := scope.Set{All: true}
	callState := func(state string) *ogv1.TelemetryBatch {
		return &ogv1.TelemetryBatch{Properties: []*ogv1.PropertySample{{Name: "call-state", ValueJson: `"` + state + `"`, Identity: room("zr-a")}}}
	}
	rows := func() int {
		return f.count(t, `select count(*) from property p join system s on s.id = p.system_id
			where s.name = 'room-a' and p.provenance = 'observed'`)
	}
	subject, ev := f.outpostLane(callState("active"))
	f.deliver(t, subject, ev, "")
	if _, err := f.gw.SetProperty(f.ctx, "", "system", "room-a", "call-state", "", []byte(`"idle"`), all, all); err != nil {
		t.Fatalf("declare call-state: %v", err)
	}
	if _, err := f.gw.RenameComponent(f.ctx, f.actor, "meetings-cloud", "rooms-cloud", all, all, false); err != nil {
		t.Fatalf("rename the observing component: %v", err)
	}
	subject, ev = f.outpostLane(callState("active"))
	f.deliver(t, subject, ev, "")
	if n := rows(); n != 1 {
		t.Fatalf("an unchanged value after the rename: room-a holds %d observed rows, want 1", n)
	}
	subject, ev = f.outpostLane(callState("idle"))
	f.deliver(t, subject, ev, "")
	effs, err := f.gw.EffectiveProperties(f.ctx, "system", "room-a", all)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range effs {
		if e.PropertyTypeName == "call-state" {
			if r := e.Reconciliation; r == nil || string(r.Is) != `"idle"` || r.Drift {
				t.Fatalf("the renamed observing component agreeing with want: want is=idle and no drift, got %+v", r)
			}
			return
		}
	}
	t.Fatal("call-state is not among room-a's properties")
}

// TestAnIdentifiedRowLandsAtItsInstance (ADR-2865): a sample an identified table
// read names a row of lands on the owner its identity binds, at that row's
// instance, beside the owner's own value of the key; two rows of one room are
// two instances.
func TestAnIdentifiedRowLandsAtItsInstance(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newFanIngest(t)
	ev := &ogv1.TelemetryBatch{Properties: []*ogv1.PropertySample{
		{Name: "call-state", ValueJson: `"active"`, Identity: room("zr-a")},
		{Name: "call-state", ValueJson: `"idle"`, Instance: "line-1", Identity: room("zr-a")},
		{Name: "call-state", ValueJson: `"active"`, Instance: "line-2", Identity: room("zr-a")},
	}}
	subject, tick := f.outpostLane(ev)
	f.deliver(t, subject, tick, "")
	rows := strings.Join(f.landed(t), "\n")
	for _, want := range []string{
		"room-a call-state active [] meetings-cloud/http observed",
		"room-a call-state idle [line-1] meetings-cloud/http observed",
		"room-a call-state active [line-2] meetings-cloud/http observed",
	} {
		if !strings.Contains(rows, want) {
			t.Errorf("landed rows lack %q:\n%s", want, rows)
		}
	}
}

// TestAnIdentifiedRowIsLiveToTheOwnersReads (ADR-2865): a row the shipped
// ucc-rooms driver's identified table fans out is live to the owner-level read,
// so a room's peripherals reach its properties beside its own value of a key.
func TestAnIdentifiedRowIsLiveToTheOwnersReads(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newFanIngest(t)
	if _, err := f.conn.Exec(f.ctx, `update endpoint set driver_id = (select id from driver where name = 'ucc-rooms') where name = 'http'`); err != nil {
		t.Fatal(err)
	}
	ev := &ogv1.TelemetryBatch{Properties: []*ogv1.PropertySample{
		{Name: "room-status", ValueJson: `"available"`, Identity: room("zr-a")},
		{Name: "peripheral-connection", ValueJson: `"connected"`, Instance: "cam-a", Identity: room("zr-a")},
		{Name: "peripheral-connection", ValueJson: `"disconnected"`, Instance: "cam-b", Identity: room("zr-a")},
	}}
	subject, tick := f.outpostLane(ev)
	f.deliver(t, subject, tick, "")
	effs, err := f.gw.EffectiveProperties(f.ctx, "system", "room-a", scope.Set{All: true})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, e := range effs {
		seen[e.PropertyTypeName] = e.Reconciliation != nil
	}
	if !seen["room-status"] || !seen["peripheral-connection"] {
		t.Errorf("the owner-level read holds %v, want room-status and the peripherals' connection", seen)
	}
}
