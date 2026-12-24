package bus

import (
	"slices"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	ogv1 "github.com/hyperscaleav/omniglass/proto/og/v1"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Values a service reports about a record, through the whole ingest. The tests
// of PR #3856 that state behavior, not where a value is stored.

// recordValue is one value the service reports about record, at ts.
func recordValue(record string, value float64, ts time.Time) *ogv1.TelemetryBatch {
	return &ogv1.TelemetryBatch{Metrics: []*ogv1.MetricSample{
		{Name: "participant-count", Value: value, Ts: timestamppb.New(ts), Identity: room(record)}}}
}

// codecs makes components by name.
func (f *fanIngest) codecs(t *testing.T, names ...string) {
	t.Helper()
	all := scope.Set{All: true}
	for _, n := range names {
		if _, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: n}, all, all, all, all, all); err != nil {
			t.Fatal(err)
		}
	}
}

// serviceSeries is every participant-count value the service reported about
// record, whatever it is about, oldest first.
func (f *fanIngest) serviceSeries(t *testing.T, record string) []float64 {
	t.Helper()
	rows, err := f.conn.Query(f.ctx, `select m.value from (select x.ts, x.value, x.series_id, q.metric_type_id from metric x join metric_series q on q.id = x.series_id) m
		join metric_type t on t.id = m.metric_type_id
		join metric_series s on s.id = m.series_id
		where s.upstream_component_id = $1::uuid and s.record_id = $2::uuid and t.name = 'participant-count' order by m.ts`, f.managedBy, f.rec(t, record))
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []float64
	for rows.Next() {
		var v float64
		if err := rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		out = append(out, v)
	}
	return out
}

// componentSeries is a component's participant-count history as a read gives
// it, oldest first.
func (f *fanIngest) componentSeries(t *testing.T, name string) []float64 {
	t.Helper()
	got, err := f.gw.ListMetricSeries(f.ctx, "component", name, "participant-count", 0, 100)
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	var out []float64
	for i := len(got) - 1; i >= 0; i-- {
		out = append(out, got[i].Value)
	}
	return out
}

// An unmatched record keeps every value it reported, each at its own time, on
// the service that reported it.
func TestAnUnmatchedRecordKeepsItsHistoryOnTheService(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newFanIngest(t)
	start := time.Now().UTC().Add(-10 * time.Minute).Truncate(time.Second)
	for i, v := range []float64{3, 4, 5} {
		subject, ev := f.webhookLane(recordValue("zr-u", v, start.Add(time.Duration(i)*time.Minute)))
		f.deliver(t, subject, ev, "")
	}
	if got := f.serviceSeries(t, "zr-u"); !slices.Equal(got, []float64{3, 4, 5}) {
		t.Errorf("the service holds %v under zr-u, want every value it reported, [3 4 5]", got)
	}
	var times []time.Time
	rows, err := f.conn.Query(f.ctx, `select m.ts from (select x.ts, x.value, x.series_id, q.metric_type_id from metric x join metric_series q on q.id = x.series_id) m join metric_series s on s.id = m.series_id where s.upstream_component_id = $1::uuid and s.record_id = $2::uuid order by m.ts`, f.managedBy, f.rec(t, "zr-u"))
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var ts time.Time
		if err := rows.Scan(&ts); err != nil {
			t.Fatal(err)
		}
		times = append(times, ts.UTC())
	}
	rows.Close()
	want := []time.Time{start, start.Add(time.Minute), start.Add(2 * time.Minute)}
	if !slices.EqualFunc(times, want, time.Time.Equal) {
		t.Errorf("the values are stored at %v, want each at its own time %v", times, want)
	}
}

// A record linked to codec-a, then re-matched to codec-b: each codec reads the
// values reported while the record described it, the service keeps them all,
// each value once.
func TestARematchLeavesTheFirstComponentsPastWhereItWas(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newFanIngest(t)
	f.codecs(t, "codec-a", "codec-b")
	// Every time is pinned, half an hour apart, from one clock: the values'
	// dates and the relationships' bounds, so no skew between this process
	// and the database orders them.
	t0 := time.Now().UTC().Add(-3 * time.Hour).Truncate(time.Second)
	at := func(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }
	report := func(v float64, ts time.Time) {
		t.Helper()
		subject, ev := f.webhookLane(recordValue("zr-q", v, ts))
		f.deliver(t, subject, ev, "")
	}
	bound := func(id string, from time.Time, to *time.Time) {
		t.Helper()
		if _, err := f.conn.Exec(f.ctx, `update manages_relationship set created_at = $2, ended_at = $3 where id = $1::uuid`, id, from, to); err != nil {
			t.Fatal(err)
		}
	}
	report(1, at(0)) // unmatched
	a := f.manage(t, "meetings-cloud", "zr-q", "component", "codec-a")
	bound(a, at(30), nil)
	report(2, at(60))
	f.end(t, a)
	ended := at(90)
	bound(a, at(30), &ended)
	b := f.manage(t, "meetings-cloud", "zr-q", "component", "codec-b")
	bound(b, at(90), nil)
	report(3, at(120))

	if got := f.serviceSeries(t, "zr-q"); !slices.Equal(got, []float64{1, 2, 3}) {
		t.Errorf("the service holds %v under zr-q, want [1 2 3]", got)
	}
	if got := f.componentSeries(t, "codec-a"); !slices.Equal(got, []float64{2}) {
		t.Errorf("codec-a reads %v, want only the value reported while the record described it, [2]", got)
	}
	if got := f.componentSeries(t, "codec-b"); !slices.Equal(got, []float64{3}) {
		t.Errorf("codec-b reads %v, want only the value reported since the re-match, [3]", got)
	}
}

// A value about a record dated far ahead is held to the server's clock when it
// lands, so it stays in the past of the component the record described then.
// Kept at its own date, it would read as the newest value of the record's
// next component, ahead of every real report there, until that date came.
func TestAFutureDatedRecordValueStaysWithTheComponentItDescribed(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newFanIngest(t)
	f.codecs(t, "codec-a", "codec-b")
	report := func(v float64, ts time.Time) {
		t.Helper()
		subject, ev := f.webhookLane(recordValue("zr-f", v, ts))
		f.deliver(t, subject, ev, "")
	}
	a := f.manage(t, "meetings-cloud", "zr-f", "component", "codec-a")
	ahead := time.Now().UTC().AddDate(1, 0, 0)
	report(1, ahead)
	subject, ev := f.webhookLane(&ogv1.TelemetryBatch{Logs: []*ogv1.LogLine{
		{Message: "dated ahead", Ts: timestamppb.New(ahead), Identity: room("zr-f")}}})
	f.deliver(t, subject, ev, "")
	f.end(t, a)
	f.manage(t, "meetings-cloud", "zr-f", "component", "codec-b")
	report(2, time.Now().UTC().Add(time.Second))

	var stored time.Time
	if err := f.conn.QueryRow(f.ctx, `select m.ts from (select x.ts, x.value, x.series_id, q.metric_type_id from metric x join metric_series q on q.id = x.series_id) m
		join metric_series s on s.id = m.series_id where s.upstream_component_id = $1::uuid and s.record_id = $2::uuid and m.value = 1`, f.managedBy, f.rec(t, "zr-f")).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if !stored.Before(ahead.Add(-24 * time.Hour)) {
		t.Errorf("the value dated %v is stored at %v, want it held to the server's clock", ahead, stored)
	}
	if err := f.conn.QueryRow(f.ctx, `select l.ts from log_line l
		where l.upstream_component_id = $1::uuid and l.record_id = $2::uuid and l.message = 'dated ahead'`, f.managedBy, f.rec(t, "zr-f")).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if !stored.Before(ahead.Add(-24 * time.Hour)) {
		t.Errorf("the line dated %v is stored at %v, want it held to the server's clock", ahead, stored)
	}
	if got := f.componentSeries(t, "codec-b"); !slices.Equal(got, []float64{2}) {
		t.Errorf("codec-b reads %v, want only its own report [2], not codec-a's future-dated value", got)
	}
	if got := f.componentSeries(t, "codec-a"); !slices.Equal(got, []float64{1}) {
		t.Errorf("codec-a reads %v, want the value reported while the record described it, [1]", got)
	}
}

// A rule bound on a codec raises from a value the platform reported about the
// codec's record. A rule with a sustain holds a streak on the codec while it
// waits; a re-match ends that streak, so the next codec starts its own.
func TestACodecRuleRaisesFromAPlatformValueAndItsStreakEndsAtARematch(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newFanIngest(t)
	f.codecs(t, "codec-a", "codec-b")
	a := f.manage(t, "meetings-cloud", "zr-s", "component", "codec-a")
	all := scope.Set{All: true}
	for _, r := range []storage.EventRuleSpec{
		{Name: "in-a-call", SampleKey: "call-state", Fire: rules.Criteria{Expr: `value == "active"`}, Severity: "high", FireEventType: "rule-fired"},
		{Name: "long-call", SampleKey: "call-state", Fire: rules.Criteria{Expr: `value == "active"`}, FireSustain: time.Hour, Severity: "warning", FireEventType: "rule-fired"},
	} {
		if _, err := f.gw.CreateEventRule(f.ctx, "", r, all); err != nil {
			t.Fatal(err)
		}
		if _, err := f.conn.Exec(f.ctx, `insert into component_event_rule_binding (rule_id, component_id)
			select r.id, c.id from component_event_rule r, component c where r.name = $1 and c.name in ('codec-a', 'codec-b')`, r.Name); err != nil {
			t.Fatal(err)
		}
	}
	subject, ev := f.webhookLane(&ogv1.TelemetryBatch{Properties: []*ogv1.PropertySample{
		{Name: "call-state", ValueJson: `"active"`, Identity: room("zr-s")}}})
	f.deliver(t, subject, ev, "")
	if err := f.gw.EventTick(f.ctx); err != nil {
		t.Fatal(err)
	}
	got, err := f.gw.ListAlarms(f.ctx, "codec-a", storage.AlarmFilter{})
	if err != nil || len(got) != 1 {
		t.Fatalf("alarms on codec-a = %+v (%v), want the rule's one alarm", got, err)
	}
	if svc, _ := f.gw.ListAlarms(f.ctx, "meetings-cloud", storage.AlarmFilter{}); len(svc) != 0 {
		t.Errorf("the service raised %d alarms for a value about codec-a", len(svc))
	}
	streak := `select count(*) from component_event_rule_state s join component_event_rule r on r.id = s.rule_id
		join component c on c.id = s.component_id where r.name = 'long-call' and c.name = $1`
	if n := f.count(t, streak, "codec-a"); n != 1 {
		t.Fatalf("codec-a holds %d long-call streaks, want the one waiting on its sustain", n)
	}

	f.end(t, a)
	if n := f.count(t, streak, "codec-a"); n != 0 {
		t.Errorf("codec-a holds %d long-call streaks after the record left it, want none", n)
	}
	// The record's value was the only one the alarm stood on, so the alarm
	// ends with the link: no value that could clear it can reach codec-a now.
	if open, err := f.gw.ListAlarms(f.ctx, "codec-a", storage.AlarmFilter{}); err != nil || len(open) != 0 {
		t.Errorf("open alarms on codec-a after the record left it = %+v (%v), want none", open, err)
	}
	if n := f.count(t, `select count(*) from component_event_rule_firing f join component c on c.id = f.component_id
		where c.name = $1`, "codec-a"); n != 0 {
		t.Errorf("codec-a holds %d firings after the record left it, want none", n)
	}
	if n := f.count(t, `select count(*) from alarm a join component c on c.id = a.component_id
		where c.name = $1 and a.cleared_reason = 'link_ended'`, "codec-a"); n != 1 {
		t.Errorf("codec-a has %d alarms cleared with the reason link_ended, want the in-a-call one", n)
	}
	// The value was reported well before the re-match, so a streak that
	// started from the value's own time, as codec-a's did, shows.
	if _, err := f.conn.Exec(f.ctx, `update property set ts = now() - interval '10 minutes' where record_id = $1::uuid`, f.rec(t, "zr-s")); err != nil {
		t.Fatal(err)
	}
	rematched := time.Now()
	f.manage(t, "meetings-cloud", "zr-s", "component", "codec-b")
	// The rules look once the record's values are the codec's, a moment after.
	for f.count(t, `select count(*) from record_value_move`) > 0 {
		time.Sleep(10 * time.Millisecond)
	}
	if err := f.gw.EventTick(f.ctx); err != nil {
		t.Fatal(err)
	}
	var since time.Time
	if err := f.conn.QueryRow(f.ctx, `select s.since from component_event_rule_state s join component_event_rule r on r.id = s.rule_id
		join component c on c.id = s.component_id where r.name = 'long-call' and c.name = 'codec-b'`).Scan(&since); err != nil {
		t.Fatalf("codec-b's long-call streak: %v, want one started by the record's current value", err)
	}
	if since.Before(rematched.Add(-time.Second)) {
		t.Errorf("codec-b's streak started at %v, before the re-match at %v: it carried codec-a's", since, rematched)
	}
}

// Every change to a record's link leaves an audit row and a history row, in
// the transaction that made the change.
func TestEachLinkChangeLeavesAnAuditRowInItsTransaction(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newFanIngest(t)
	f.codecs(t, "codec-a", "codec-b")
	a := f.manage(t, "meetings-cloud", "zr-l", "component", "codec-a")
	f.end(t, a)
	b := f.manage(t, "meetings-cloud", "zr-l", "component", "codec-b")
	for _, id := range []string{a, b} {
		rows, err := f.conn.Query(f.ctx, `select h.change, exists (select 1 from audit_log l
				where l.resource = 'relationship' and l.resource_id = h.relationship_id::text and l.xmin = h.xmin)
			from relationship_history h where h.relationship_id = $1::uuid order by h.id`, id)
		if err != nil {
			t.Fatal(err)
		}
		var changes []string
		for rows.Next() {
			var change string
			var audited bool
			if err := rows.Scan(&change, &audited); err != nil {
				t.Fatal(err)
			}
			if !audited {
				t.Errorf("link %s: the %s change has no audit row in its transaction", id, change)
			}
			changes = append(changes, change)
		}
		rows.Close()
		if len(changes) == 0 {
			t.Errorf("link %s left no history", id)
		}
	}
}

// A record is its key and its value (#3820): a service that reports a room
// "7" and a device "7" keeps them apart. Only the device is linked to codec-c,
// so codec-c reads the device's values alone, never the unmatched room's.
func TestTwoRecordsThatShareAValueKeepApart(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newFanIngest(t)
	f.codecs(t, "codec-c")
	if _, err := f.gw.CreateRelationship(f.ctx, f.actor, storage.RelationshipSpec{Type: "manages", Upstream: "meetings-cloud",
		DownstreamKind: "component", Downstream: "codec-c", Key: "ucc-device-id", Value: "7"}, allRelationshipScopes()); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Add(time.Second)
	subject, ev := f.webhookLane(&ogv1.TelemetryBatch{Metrics: []*ogv1.MetricSample{
		{Name: "participant-count", Value: 5, Ts: timestamppb.New(now), Identity: room("7")},
		{Name: "participant-count", Value: 9, Ts: timestamppb.New(now), Identity: &ogv1.Identity{Key: "ucc-device-id", Value: "7"}},
	}})
	f.deliver(t, subject, ev, "")
	if got := f.componentSeries(t, "codec-c"); !slices.Equal(got, []float64{9}) {
		t.Errorf("codec-c reads %v, want only its device's 9, not the room 7's 5", got)
	}
	if got := f.serviceSeries(t, "7"); !slices.Equal(got, []float64{5}) {
		t.Errorf("the service keeps %v under the room 7, want its own 5", got)
	}
}

// rec is the row of the service's room record.
func (f *fanIngest) rec(t *testing.T, value string) string {
	t.Helper()
	var id string
	if err := f.conn.QueryRow(f.ctx, `select s.id::text from service_record s join property_type k on k.id = s.key_id
		where s.service_id = $1::uuid and k.name = 'ucc-room-id' and s.value = $2`, f.managedBy, value).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}
