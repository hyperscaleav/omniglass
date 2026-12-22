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

func (c *countingStore) ResolveRecordOwners(ctx context.Context, ids map[string][]storage.IdentityKey) (map[string]*storage.IdentityResolution, error) {
	c.resolves.Add(1)
	return c.PG.ResolveRecordOwners(ctx, ids)
}

// fanIngest is a managing component (meetings-cloud) polled by outpost-a's task t-rooms
// over its http endpoint, managing a system on each of two room ids, and a second
// outpost holding a task of its own on another component.
type fanIngest struct {
	ctx       context.Context
	gw        *storage.PG
	store     *countingStore
	conn      *pgx.Conn
	srv       *Server
	managedBy string
	actor     string
	roomA     string // the relationship by which meetings-cloud manages room-a on zr-a
	seq       int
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
	if err := conn.QueryRow(ctx, `select id::text from component where name = 'meetings-cloud'`).Scan(&f.managedBy); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{Username: "root", SecretHash: make([]byte, 32), Prefix: "root0000"}); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(ctx, `select user_id from person where username = 'root'`).Scan(&f.actor); err != nil {
		t.Fatal(err)
	}
	f.roomA = f.observeRoom(t, "zr-a", "room-a")
	f.observeRoom(t, "zr-b", "room-b")
	f.store = &countingStore{PG: gw}
	f.srv = &Server{store: f.store, orphans: newOrphanTally(orphanWindow)}
	return f
}

func allRelationshipScopes() storage.RelationshipScopes {
	all := scope.Set{All: true}
	return storage.RelationshipScopes{ComponentRead: all, ComponentUpdate: all, SystemRead: all, SystemUpdate: all}
}

// rec is the instance the managing component keeps its room record value
// under (storage.RecordInstance).
func (f *fanIngest) rec(t *testing.T, value string) string {
	t.Helper()
	var id string
	if err := f.conn.QueryRow(f.ctx, `select id::text from property_type where name = 'ucc-room-id'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return storage.RecordInstance(id, value, "")
}

// manage makes service's record (ucc-room-id, value) about a system or a
// component, and returns the relationship's id.
func (f *fanIngest) manage(t *testing.T, service, value, kind, name string) string {
	t.Helper()
	r, err := f.gw.CreateRelationship(f.ctx, f.actor, storage.RelationshipSpec{Type: "manages", Upstream: service,
		DownstreamKind: kind, Downstream: name, Key: "ucc-room-id", Value: value}, allRelationshipScopes())
	if err != nil {
		t.Fatalf("observe %s on %s: %v", name, value, err)
	}
	return r.ID
}

// observeRoom makes meetings-cloud's record value about a system.
func (f *fanIngest) observeRoom(t *testing.T, value, system string) string {
	t.Helper()
	return f.manage(t, "meetings-cloud", value, "system", system)
}

// end ends a relationship.
func (f *fanIngest) end(t *testing.T, id string) {
	t.Helper()
	if err := f.gw.EndRelationship(f.ctx, f.actor, id, allRelationshipScopes()); err != nil {
		t.Fatalf("end relationship %s: %v", id, err)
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
// named by its room id, and one unidentified sample about the managing component itself.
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
	ev.Owner, ev.Source = &ogv1.Owner{Kind: "component", Ref: f.managedBy}, "http"
	return collection.APITelemetrySubject, ev
}

// landed is every observed row on a system, as evaluation key value instance
// source, sorted. The presence of a record, which the server writes, is not one
// the service landed, so it is left out.
func (f *fanIngest) landed(t *testing.T) []string {
	t.Helper()
	rows, err := f.conn.Query(f.ctx, `
		select s.name, t.name, p.value #>> '{}', p.instance, p.source, p.provenance from property p
			join system s on s.id = p.system_id join property_type t on t.id = p.property_type_id where p.provenance = 'observed'
				and t.name <> 'listed-by-service'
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
// outpost polling the managing component's room list and the managing component posting the same
// list to its webhook land the same rows, each room's values on the system
// its relationship names, observed, at the empty instance, naming the service
// and its endpoint in source; the sample naming no record stays on the
// service; the room with no relationship lands on no system, stays with the
// service under its record (#3820) and waits as an unmatched record.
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
		// The managing component holds its own sample, and keeps the
		// unmatched record's two values under the record (#3820).
		if n := f.count(t, `select count(*) from `+storagetest.MetricRows+` metric where component_id = $1 and instance = ''`, f.managedBy); n != 1 {
			t.Errorf("%s: the managing component holds %d metric rows of its own, want its one unidentified sample", lane, n)
		}
		if n := f.count(t, `select count(*) from property where component_id = $1 and instance <> $2`, f.managedBy, f.rec(t, "zr-x")); n != 0 {
			t.Errorf("%s: a value about a placed record landed on the managing component (%d rows)", lane, n)
		}
		if n := f.count(t, `select (select count(*) from property where component_id = $1 and instance = $2)
			+ (select count(*) from `+storagetest.MetricRows+` metric where component_id = $1 and instance = $2)`, f.managedBy, f.rec(t, "zr-x")); n != 2 {
			t.Errorf("%s: the managing component keeps %d values under the unmatched record zr-x, want its two", lane, n)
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
		unmatched, err := f.gw.ListUnmatchedRecords(f.ctx, "meetings-cloud", scope.Set{All: true}, scope.Set{All: true})
		if err != nil || len(unmatched) != 1 || unmatched[0].Value != "zr-x" || unmatched[0].Count != 2 {
			t.Errorf("%s: unmatched = %+v (%v), want zr-x heard twice", lane, unmatched, err)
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

// TestFanOutFollowsTheRelationships: a relationship made for an unmatched
// record makes its next value land with no restart; ending it makes the next
// one unmatched again at once; a redelivery lands nothing twice; an
// outpost-probe key named under a placed record is never written on the owner.
func TestFanOutFollowsTheRelationships(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newFanIngest(t)
	subject, ev := f.outpostLane(rooms("zr-x"))
	f.deliver(t, subject, ev, "first")
	f.deliver(t, subject, ev, "first") // a redelivery
	unmatched, _ := f.gw.ListUnmatchedRecords(f.ctx, "meetings-cloud", scope.Set{All: true}, scope.Set{All: true})
	if len(unmatched) != 1 || unmatched[0].Count != 2 {
		t.Fatalf("unmatched = %+v, want zr-x heard twice once (the redelivery counted nothing)", unmatched)
	}

	observed := f.observeRoom(t, "zr-x", "room-c")
	if unmatched, _ := f.gw.ListUnmatchedRecords(f.ctx, "meetings-cloud", scope.Set{All: true}, scope.Set{All: true}); len(unmatched) != 0 {
		t.Errorf("once observed, the record is still unmatched: %+v", unmatched)
	}
	probed := rooms("zr-x")
	probed.Metrics = append(probed.Metrics, &ogv1.MetricSample{Name: "tcp-connect-time", Value: 1, Identity: room("zr-x")})
	subject, ev = f.outpostLane(probed)
	f.deliver(t, subject, ev, "")
	if n := f.count(t, `select count(*) from property p join system s on s.id = p.system_id where s.name = 'room-c' and p.provenance = 'observed' and p.property_type_id <> (select id from property_type where name = 'listed-by-service')`); n != 1 {
		t.Errorf("once observed, room-c holds %d call-state rows, want one", n)
	}
	if n := f.count(t, `select count(*) from `+storagetest.MetricRows+` m join metric_type t on t.id = m.metric_type_id where t.name = 'tcp-connect-time'`); n != 0 {
		t.Errorf("an outpost-probe key under a placed record landed %d rows", n)
	}

	f.end(t, observed)
	subject, ev = f.outpostLane(rooms("zr-x"))
	f.deliver(t, subject, ev, "")
	if n := f.count(t, `select count(*) from `+storagetest.MetricRows+` m join system s on s.id = m.system_id where s.name = 'room-c'`); n != 1 {
		t.Errorf("after the end, room-c holds %d metric rows, want the one landed while it was observed", n)
	}
	unmatched, _ = f.gw.ListUnmatchedRecords(f.ctx, "meetings-cloud", scope.Set{All: true}, scope.Set{All: true})
	if len(unmatched) != 1 || unmatched[0].Value != "zr-x" {
		t.Errorf("after the end, the unmatched records are %+v, want zr-x again", unmatched)
	}
}

// TestConfinementComesBeforeTheFanOut: an outpost cannot land a fanned value
// through another outpost's task: the batch is an orphan, dropped before any
// record is read, and nothing lands on the observed systems.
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
		t.Errorf("an orphan batch landed %v on the observed systems", rows)
	}
	// And an outpost's own task on another component cannot reach this
	// service's relationships: its records resolve on its own service.
	ev = rooms("zr-a")
	ev.TaskId, ev.OutpostId = "t-other", "outpost-b"
	f.deliver(t, collection.TelemetrySubject("outpost-b"), asTick(ev), "")
	if rows := f.landed(t); len(rows) != 0 {
		t.Errorf("another managing component's batch landed %v on meetings-cloud's owners", rows)
	}
}

// TestFanOutResolvesOwnersInOneRead: a batch of two hundred identified
// records, each about its own observed system, issues exactly the statements a
// batch of three does: the records resolve in one read, the gateway's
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
		f.observeRoom(t, fmt.Sprintf("zr-%03d", i), name)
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
// owner it fanned out to, never on the managing component. Owned here by a component:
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
	f.manage(t, "meetings-cloud", "zr-p", "component", "bar-p")
	if _, err := f.gw.CreateEventRule(f.ctx, "", storage.EventRuleSpec{Name: "in-a-call", SampleKey: "call-state",
		Fire: rules.Criteria{Expr: `value == "active"`}, Severity: "high", FireEventType: "rule-fired"}, all); err != nil {
		t.Fatal(err)
	}
	// The component reports call-state only as the managing component fans it in, which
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
	if managedBy, _ := f.gw.ListAlarms(f.ctx, "meetings-cloud", storage.AlarmFilter{}); len(managedBy) != 0 {
		t.Errorf("the managing component raised %d alarms for a value it fanned out", len(managedBy))
	}
}

// TestARulesFannedAlarmClearsAcrossAManagerRename (#2885): a rule reduces
// across an instance's observers, and a fanned row's observer is its
// managing component and endpoint, never the managing component's name when it was written. So
// after a rename the managing component's clearing value is the same observer as its
// firing one, not a second observer whose frozen reading holds the alarm
// open.
func TestARulesFannedAlarmClearsAcrossAManagerRename(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newFanIngest(t)
	all := scope.Set{All: true}
	if _, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: "bar-r"}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	f.manage(t, "meetings-cloud", "zr-r", "component", "bar-r")
	if _, err := f.gw.CreateEventRule(f.ctx, "", storage.EventRuleSpec{Name: "in-a-call-r", SampleKey: "call-state",
		Fire: rules.Criteria{Expr: `value == "active"`}, Severity: "high", FireEventType: "rule-fired"}, all); err != nil {
		t.Fatal(err)
	}
	// The component reports call-state only as the managing component fans it in, which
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
		t.Fatalf("rename the managing component: %v", err)
	}
	subject, ev = f.webhookLane(callState("idle"))
	f.deliver(t, subject, ev, "")
	if n := open(); n != 0 {
		var dump string
		_ = f.conn.QueryRow(f.ctx, `select string_agg(p.instance || '|' || p.source || '|' || coalesce(p.upstream_component_id::text,'-') || '|' || (p.value #>> '{}'), ' ; ') from property p join component c on c.id = p.component_id where c.name = 'bar-r'`).Scan(&dump)
		t.Fatalf("the renamed managing component's call idle: %d alarms on the owner, want the alarm cleared; rows %s", n, dump)
	}
}

// TestAFannedSampleNamesItsManagerAcrossARename: a fanned sample records its
// managing component by uuid, so renaming the managing component never orphans the history that
// says where a value came from: the sample still resolves to it and reads
// with its new name.
func TestAFannedSampleNamesItsManagerAcrossARename(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newFanIngest(t)
	all := scope.Set{All: true}
	subject, ev := f.outpostLane(rooms("zr-a"))
	f.deliver(t, subject, ev, "")
	if n := f.count(t, `select count(*) from property where upstream_component_id = $1::uuid`, f.managedBy); n != 1 {
		t.Fatalf("%d fanned property rows record the managing component by uuid, want one", n)
	}
	if _, err := f.gw.RenameComponent(f.ctx, f.actor, "meetings-cloud", "rooms-cloud", all, all, false); err != nil {
		t.Fatalf("rename the managing component: %v", err)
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

// TestATickResolvesEveryManagerInOneRead: an outpost tick whose groups poll
// two services, each naming records of its own, resolves them all in one read
// (#1582), and each value still lands on what its own service manages: a
// value lands only through its group's service.
func TestATickResolvesEveryManagerInOneRead(t *testing.T) {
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
		t.Fatalf("second managing component: %v", err)
	}
	// zr-b is room-b's on meetings-cloud; on rooms-cloud the same id is
	// another room's, so a mixed-up resolution lands it on the wrong one.
	f.manage(t, "rooms-cloud", "zr-b", "system", "room-c")
	meetings, other := rooms("zr-a"), rooms("zr-b")
	meetings.TaskId, other.TaskId = "t-rooms", "t-rooms-2"
	tick := asTick(meetings)
	tick.OutpostId = "outpost-a"
	tick.Groups = append(tick.Groups, asTick(other).GetGroups()...)
	f.deliver(t, collection.TelemetrySubject("outpost-a"), tick, "")
	if n := f.store.resolves.Load(); n != 1 {
		t.Errorf("a tick fanning on two managing components read its identities %d times, want once", n)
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

// TestAFannedValueIsLiveWhileItsManagerStillReportsIt holds ADR-2877 point 6
// for a value a service reported: its source names the service's endpoint, not
// one of the owner's, so it is live while that endpoint exists and the service
// has a live relationship to the owner. Ending the relationship ends it, as
// deleting the service's endpoint does: the value is frozen (nothing refreshes
// it) and the owner-level read leaves it out, while its rows stay on their
// series.
func TestAFannedValueIsLiveWhileItsManagerStillReportsIt(t *testing.T) {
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
		t.Fatalf("an observed room: call-state is %q, want active", got)
	}
	f.end(t, f.roomA)
	if got := callState(f); got != "" {
		t.Fatalf("the relationship ended: call-state is %q, want no live value", got)
	}
	if n := f.count(t, `select count(*) from property p join system s on s.id = p.system_id where s.name = 'room-a' and p.provenance = 'observed' and p.property_type_id <> (select id from property_type where name = 'listed-by-service')`); n != 1 {
		t.Fatalf("the relationship ended: room-a holds %d property rows, want its one row kept", n)
	}

	// Observed again it is live again; its service's endpoint deleted ends it.
	f.observeRoom(t, "zr-a", "room-a")
	if got := callState(f); got != `"active"` {
		t.Fatalf("observed again: call-state is %q, want active", got)
	}
	if _, err := f.conn.Exec(f.ctx, `delete from endpoint where name = 'http'`); err != nil {
		t.Fatalf("delete the managing component's endpoint: %v", err)
	}
	if got := callState(f); got != "" {
		t.Fatalf("the managing component's endpoint deleted: call-state is %q, want no live value", got)
	}
}

// TestARenamedManagerIsStillOneObserver: a fanned value's source carries the
// managing component's name as it was when written, so the observer it names is the
// managing component by id and its endpoint, never the name. Across a rename, an
// unchanged value is no transition of the managing component's series, and a changed
// one replaces the old reading rather than standing beside it as a second
// live observer whose frozen value holds the owner in drift.
func TestARenamedManagerIsStillOneObserver(t *testing.T) {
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
			where s.name = 'room-a' and p.provenance = 'observed' and p.property_type_id <> (select id from property_type where name = 'listed-by-service')`)
	}
	subject, ev := f.outpostLane(callState("active"))
	f.deliver(t, subject, ev, "")
	if _, err := f.gw.SetProperty(f.ctx, "", "system", "room-a", "call-state", "", []byte(`"idle"`), all, all); err != nil {
		t.Fatalf("declare call-state: %v", err)
	}
	if _, err := f.gw.RenameComponent(f.ctx, f.actor, "meetings-cloud", "rooms-cloud", all, all, false); err != nil {
		t.Fatalf("rename the managing component: %v", err)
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
				t.Fatalf("the renamed managing component agreeing with want: want is=idle and no drift, got %+v", r)
			}
			return
		}
	}
	t.Fatal("call-state is not among room-a's properties")
}

// TestAnIdentifiedRowLandsAtItsInstance (ADR-2865): a sample an identified table
// read names a row of lands on the owner its record is about, at that row's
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
