package storage_test

import (
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// Whether a service still lists a record (#3633). A complete read of the
// service's list marks the records it left out as missing, and a record
// reported again is live. A record not reported for the driver's record_every
// is missing too, unless the service is not heard. The server writes
// record-presence on the subject, only when the presence changes, and the
// shipped rule raises one alarm below outage on that component.

// listingSpec is a service that lists component records and says each must be
// reported every ten minutes. It declares no expect_every, so it raises no
// not-heard alarm of its own in these tests.
const listingSpec = `{"version": 1, "provides": [{"type": "observation", "serves": "booking", "instances": "records", "for": "component",
	"values": ["booking-count"], "record_key": {"key": "ucc-room-id", "unique": true}, "record_every": "10m"}]}`

type presenceRig struct {
	*heardRig
	svc string
}

func newPresenceRig(t *testing.T) *presenceRig {
	t.Helper()
	r := &presenceRig{heardRig: newHeardRig(t)}
	r.product("lab-ucc", listingSpec)
	if _, err := r.gw.CreateProduct(r.ctx, "", storage.Product{Name: "lab-codec", Label: "Codec", Kind: string(storage.ProductDevice), ComponentType: "display"}); err != nil {
		t.Fatal(err)
	}
	r.official("lab-codec")
	r.service("ucc", "lab-ucc")
	r.svc = r.ids["ucc"]
	return r
}

// subject makes a component and the service's observation of it on a record.
func (r *presenceRig) subject(name, record string) string {
	r.t.Helper()
	product := "lab-codec"
	c, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: name, ProductName: &product}, all, all, all, all, all)
	if err != nil {
		r.t.Fatal(err)
	}
	r.ids[name] = c.ID
	if _, err := r.gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: "observation", UpstreamKind: "component", Upstream: "ucc",
		DownstreamKind: "component", Downstream: name, Key: "ucc-room-id", Value: record}, allRelScopes()); err != nil {
		r.t.Fatal(err)
	}
	return c.ID
}

// report is a batch that names the records, as ingest resolves them.
func (r *presenceRig) report(records ...string) {
	r.t.Helper()
	keys := make([]storage.IdentityKey, len(records))
	for i, v := range records {
		keys[i] = storage.IdentityKey{Key: "ucc-room-id", Value: v}
	}
	if _, err := r.gw.ResolveRecordOwners(r.ctx, map[string][]storage.IdentityKey{r.svc: keys}); err != nil {
		r.t.Fatal(err)
	}
}

// read lands a complete read of the service's list.
func (r *presenceRig) read(id string, records ...string) {
	r.t.Helper()
	if records == nil {
		records = []string{}
	}
	if _, err := r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: id, Groups: []storage.IngestGroup{{
		Writer: storage.OutpostWriter(r.svc, "ep"), RecordRead: &storage.RecordReadWrite{Key: "ucc-room-id", Values: records}}}}); err != nil {
		r.t.Fatal(err)
	}
}

// missing is the records the service has marked missing.
func (r *presenceRig) missing() string {
	r.t.Helper()
	var out string
	if err := r.conn.QueryRow(r.ctx, `select coalesce(string_agg(o.value, ',' order by o.value), '') from observation_relationship_live l
		join observation_relationship o on o.id = l.relationship_id where l.missing_since is not null`).Scan(&out); err != nil {
		r.t.Fatal(err)
	}
	return out
}

// written is the record-presence values the server wrote on a subject, oldest
// first, joined by a comma.
func (r *presenceRig) written(subject string) string {
	r.t.Helper()
	rows, err := r.conn.Query(r.ctx, `select p.value #>> '{}' || '@' || p.instance from property p
		join property_type t on t.id = p.property_type_id
		where t.name = 'record-presence' and p.component_id = $1 order by p.ts, p.id`, r.ids[subject])
	if err != nil {
		r.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			r.t.Fatal(err)
		}
		out = append(out, s)
	}
	return strings.Join(out, ",")
}

// sweep moves the clock, runs the presence pass and evaluates the rules.
func (r *presenceRig) sweep(at time.Time) {
	r.t.Helper()
	at = at.Truncate(time.Microsecond)
	storagetest.StopClock(r.t, r.dsn, at)
	if _, err := r.gw.RecordPresencePass(r.ctx); err != nil {
		r.t.Fatalf("presence pass at %s: %v", at, err)
	}
	r.last = at
	if err := r.gw.SweepEventRules(r.ctx, at); err != nil {
		r.t.Fatal(err)
	}
}

// run passes on the pass's own interval until the time, as the clock would.
func (r *presenceRig) run(until time.Time) {
	r.t.Helper()
	for at := r.last.Add(storage.HeardAgeEvery); !at.After(until); at = at.Add(storage.HeardAgeEvery) {
		r.sweep(at)
	}
}

// alarms is the record-not-listed alarms ever raised on a component, and those open.
func (r *presenceRig) alarms(name string) (ever, open int, severity string) {
	r.t.Helper()
	list, err := r.gw.ListAlarms(r.ctx, name, storage.AlarmFilter{IncludeCleared: true})
	if err != nil {
		r.t.Fatal(err)
	}
	for _, a := range list {
		if a.RaisedByRule == nil || *a.RaisedByRule != "record-not-listed" {
			r.t.Errorf("%s has an alarm raised by %v, want only record-not-listed", name, a.RaisedByRule)
			continue
		}
		ever++
		severity = a.Severity
		if a.ClearedAt == nil {
			open++
		}
	}
	return ever, open, severity
}

// A complete read leaves out the records the service stopped listing. It marks
// them missing, writes the presence once, and a report of the record brings it
// back. A record the service never reported is not marked.
func TestACompleteReadMarksTheRecordsItLeftOut(t *testing.T) {
	t.Parallel()
	r := newPresenceRig(t)
	r.sweep(time.Now().UTC().Add(-time.Hour))
	r.subject("codec-1", "D-1")
	r.subject("codec-2", "D-2")
	r.subject("codec-3", "D-3") // never reported
	r.report("D-1", "D-2")
	if got := r.written("codec-1") + " " + r.written("codec-3"); got != "live@ucc " {
		t.Fatalf("after the first report, written %q, want live on the reported codec and nothing on the other", got)
	}

	r.read("read-1", "D-1")
	if got := r.missing(); got != "D-2" {
		t.Fatalf("missing after a read listing D-1 = %q, want D-2 (D-3 was never reported)", got)
	}
	if got := r.written("codec-2"); got != "live@ucc,missing@ucc" {
		t.Fatalf("codec-2 written %q, want live then missing, from the service", got)
	}
	r.read("read-2", "D-1")
	if got := r.written("codec-2"); got != "live@ucc,missing@ucc" {
		t.Fatalf("a second read of the same list wrote again: %q", got)
	}

	// A report of it is the end of it, whichever lane brought the report.
	r.report("D-2")
	if r.missing() != "" || r.written("codec-2") != "live@ucc,missing@ucc,live@ucc" {
		t.Fatalf("after a report: missing %q, written %q, want none missing and live written again", r.missing(), r.written("codec-2"))
	}
	if got := r.written("codec-3"); got != "" {
		t.Fatalf("a record never reported has presence written: %q", got)
	}

	// An empty list that read well is a complete read of nothing.
	r.read("read-3")
	if got := r.missing(); got != "D-1,D-2" {
		t.Fatalf("missing after an empty complete read = %q, want D-1,D-2", got)
	}
	// A batch with no record read says nothing of what is missing.
	r.report("D-1")
	if _, err := r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: "no-read", Groups: []storage.IngestGroup{{Writer: storage.OutpostWriter(r.svc, "ep")}}}); err != nil {
		t.Fatal(err)
	}
	if got := r.missing(); got != "D-2" {
		t.Fatalf("a batch with no read changed what is missing: %q", got)
	}
}

// A relationship that ends has its presence written once as ended, and the
// rule clears.
func TestAnEndedRelationshipWritesEnded(t *testing.T) {
	t.Parallel()
	r := newPresenceRig(t)
	r.sweep(time.Now().UTC().Add(-time.Hour))
	r.subject("codec-1", "D-1")
	r.report("D-1")
	rels, err := r.gw.ListComponentRelationships(r.ctx, "codec-1", "", allRelScopes())
	if err != nil || len(rels.Relationships) != 1 {
		t.Fatalf("relationships %v, %v", rels, err)
	}
	if err := r.gw.EndRelationship(r.ctx, "", rels.Relationships[0].ID, allRelScopes()); err != nil {
		t.Fatal(err)
	}
	r.sweep(r.last.Add(15 * time.Second))
	r.sweep(r.last.Add(15 * time.Second))
	if got := r.written("codec-1"); got != "live@ucc,ended@ucc" {
		t.Fatalf("written %q, want live then ended, once each", got)
	}
}

// A record not reported for as long as its driver's record_every is missing,
// and the shipped rule raises one alarm on the component, below outage, which
// clears when the record is reported again. Nothing is raised on the service.
func TestARecordNotReportedInTimeGoesMissingAndRaisesOneAlarm(t *testing.T) {
	t.Parallel()
	r := newPresenceRig(t)
	start := time.Now().UTC().Add(-3 * time.Hour)
	r.sweep(start)
	r.subject("codec-1", "D-1")
	r.subject("codec-2", "D-2")
	storagetest.StopClock(t, r.dsn, start)
	r.report("D-1", "D-2")
	r.sweep(start.Add(15 * time.Second))
	r.run(start.Add(9*time.Minute + 45*time.Second))
	if r.missing() != "" {
		t.Fatalf("missing %q before record_every has passed", r.missing())
	}
	// D-2 is reported again; D-1 is not.
	storagetest.StopClock(t, r.dsn, start.Add(9*time.Minute+45*time.Second))
	r.report("D-2")
	r.run(start.Add(10*time.Minute + 30*time.Second))
	if got := r.missing(); got != "D-1" {
		t.Fatalf("missing %q, want D-1 alone", got)
	}
	if ever, open, sev := r.alarms("codec-1"); ever != 1 || open != 1 || sev != "warning" {
		t.Fatalf("codec-1 alarms: %d raised, %d open, severity %q; want one open warning", ever, open, sev)
	}
	if ever, _, _ := r.alarms("codec-2"); ever != 0 {
		t.Fatalf("codec-2 raised %d alarms, want none", ever)
	}
	if ever, _, _ := r.alarms("ucc"); ever != 0 {
		t.Fatalf("the service raised %d alarms, want none: one record must not change its health", ever)
	}
	if got := r.written("codec-1"); got != "live@ucc,missing@ucc" {
		t.Fatalf("written %q", got)
	}
	r.sweep(r.last.Add(15 * time.Second))
	if _, open, _ := r.alarms("codec-1"); open != 1 {
		t.Fatalf("the alarm did not stay one open alarm: %d", open)
	}
	storagetest.StopClock(t, r.dsn, r.last.Add(5*time.Second))
	r.report("D-1")
	r.sweep(r.last.Add(15 * time.Second))
	if ever, open, _ := r.alarms("codec-1"); ever != 1 || open != 0 {
		t.Fatalf("after the record is reported: %d raised, %d open, want 1 and 0", ever, open)
	}
}

// While the service is not heard, no record goes missing for want of a report:
// the outage is the service's. Once it is heard again each record has a whole
// record_every to be reported.
func TestNoRecordGoesMissingWhileItsServiceIsNotHeard(t *testing.T) {
	t.Parallel()
	r := newPresenceRig(t)
	start := time.Now().UTC().Add(-3 * time.Hour)
	r.sweep(start)
	r.subject("codec-1", "D-1")
	storagetest.StopClock(t, r.dsn, start)
	r.report("D-1")
	if _, err := r.conn.Exec(r.ctx, `insert into alarm (component_id, severity, message, dedup_key) values ($1,
		(select name from severity_level where health_effect = 'outage' order by rank limit 1), 'off', 'test')`, r.svc); err != nil {
		t.Fatal(err)
	}
	r.run(start.Add(30 * time.Minute))
	if got := r.missing(); got != "" {
		t.Fatalf("missing %q while the service has an open outage alarm", got)
	}
	if _, err := r.conn.Exec(r.ctx, `update alarm set cleared_at = now() where component_id = $1`, r.svc); err != nil {
		t.Fatal(err)
	}
	back := r.last.Add(15 * time.Second)
	r.sweep(back)
	r.run(back.Add(9 * time.Minute))
	if got := r.missing(); got != "" {
		t.Fatalf("missing %q, but the service was heard again only %s ago", got, "9 minutes")
	}
	r.run(back.Add(10*time.Minute + 15*time.Second))
	if got := r.missing(); got != "D-1" {
		t.Fatalf("missing %q, want D-1 once a whole record_every has passed since the service came back", got)
	}
}

// Time when no server was listening is not counted against a record.
func TestAServerAwayDoesNotMakeARecordMissing(t *testing.T) {
	t.Parallel()
	r := newPresenceRig(t)
	start := time.Now().UTC().Add(-6 * time.Hour)
	r.sweep(start)
	r.subject("codec-1", "D-1")
	storagetest.StopClock(t, r.dsn, start)
	r.report("D-1")
	r.sweep(start.Add(15 * time.Second))
	back := r.last.Add(3 * time.Hour)
	r.sweep(back)
	if got := r.missing(); got != "" {
		t.Fatalf("missing %q right after the server came back from a gap", got)
	}
	r.run(back.Add(9 * time.Minute))
	if got := r.missing(); got != "" {
		t.Fatalf("missing %q before a whole record_every after the gap", got)
	}
	r.run(back.Add(10*time.Minute + 15*time.Second))
	if got := r.missing(); got != "D-1" {
		t.Fatalf("missing %q, want D-1 once record_every has passed after the gap", got)
	}
}

// The relationship lists tell each record's presence: live, missing, ended,
// never reported, and unknown while the service is not heard.
func TestTheRelationshipListsSayEachRecordsPresence(t *testing.T) {
	t.Parallel()
	r := newPresenceRig(t)
	r.sweep(time.Now().UTC().Add(-time.Hour))
	for i, n := range []string{"codec-1", "codec-2", "codec-3"} {
		r.subject(n, "D-"+string(rune('1'+i)))
	}
	r.report("D-1", "D-2")
	r.read("read-1", "D-1")
	got := func() map[string]string {
		t.Helper()
		out := map[string]string{}
		list, err := r.gw.ListRelationships(r.ctx, storage.RelationshipFilter{}, allRelScopes())
		if err != nil {
			t.Fatal(err)
		}
		for _, rel := range list.Relationships {
			out[rel.DownstreamName] = rel.Presence
			if rel.Presence != "unknown" && (rel.Presence == "missing") != (rel.MissingSince != nil) {
				t.Errorf("%s is %s with missing_since %v", rel.DownstreamName, rel.Presence, rel.MissingSince)
			}
		}
		return out
	}
	want := map[string]string{"codec-1": "live", "codec-2": "missing", "codec-3": "never_reported"}
	if g := got(); !equalMaps(g, want) {
		t.Fatalf("presence %v, want %v", g, want)
	}
	if _, err := r.conn.Exec(r.ctx, `insert into alarm (component_id, severity, message, dedup_key) values ($1,
		(select name from severity_level where health_effect = 'outage' order by rank limit 1), 'off', 'test')`, r.svc); err != nil {
		t.Fatal(err)
	}
	want = map[string]string{"codec-1": "unknown", "codec-2": "unknown", "codec-3": "never_reported"}
	if g := got(); !equalMaps(g, want) {
		t.Fatalf("presence with the service not heard %v, want %v", g, want)
	}
}

func equalMaps(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}
