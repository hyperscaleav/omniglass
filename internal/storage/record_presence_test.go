package storage_test

import (
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// Whether a service still lists a record (#3633). A complete read of the
// service's list marks the records it left out as missing, and a record
// reported again is live. A record not reported for the driver's record_every
// is missing too, unless the service is not heard. The server writes
// listed-by-service on the subject, only when the presence changes, and the
// shipped rule raises one alarm below outage on that component.

// listingSpec is a service that lists component records and says each must be
// reported every ten minutes. It declares no expect_every, so it raises no
// not-heard alarm of its own in these tests.
const listingSpec = `{"version": 1, "provides": [{"type": "manages", "instances": "records", "for": "component",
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
	if _, err := r.gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: "manages", UpstreamKind: "component", Upstream: "ucc",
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
	if err := r.conn.QueryRow(r.ctx, `select coalesce(string_agg(o.value, ',' order by o.value), '') from manages_relationship_live l
		join manages_relationship o on o.id = l.relationship_id where l.missing_since is not null`).Scan(&out); err != nil {
		r.t.Fatal(err)
	}
	return out
}

// written is the listed-by-service values the server wrote on a subject, oldest
// first, joined by a comma.
func (r *presenceRig) written(subject string) string {
	r.t.Helper()
	rows, err := r.conn.Query(r.ctx, `select p.value #>> '{}' || '@' || p.instance from property p
		join property_type t on t.id = p.property_type_id
		where t.name = 'listed-by-service' and p.component_id = $1 order by p.ts, p.id`, r.ids[subject])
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

// alarms is the not-listed-by-service alarms ever raised on a component, and those open.
func (r *presenceRig) alarms(name string) (ever, open int, severity string) {
	r.t.Helper()
	list, err := r.gw.ListAlarms(r.ctx, name, storage.AlarmFilter{IncludeCleared: true})
	if err != nil {
		r.t.Fatal(err)
	}
	for _, a := range list {
		if a.RaisedByRule == nil || *a.RaisedByRule != "not-listed-by-service" {
			r.t.Errorf("%s has an alarm raised by %v, want only not-listed-by-service", name, a.RaisedByRule)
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

	// Being on the list is enough, even when no value came with the record.
	r.read("left-out-again", "D-1")
	r.read("listed-with-no-value", "D-1", "D-2")
	if got := r.written("codec-2"); r.missing() != "" || !strings.HasSuffix(got, "missing@ucc,live@ucc") {
		t.Fatalf("a record back on the list: missing %q, written %q, want none missing and live again", r.missing(), got)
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

// A record a complete read lists is reported, whether or not a value came with
// it, so it does not go missing for want of a value.
func TestARecordStillListedDoesNotGoMissingWithTime(t *testing.T) {
	t.Parallel()
	r := newPresenceRig(t)
	start := time.Now().UTC().Add(-3 * time.Hour)
	r.sweep(start)
	r.subject("codec-1", "D-1")
	storagetest.StopClock(t, r.dsn, start)
	r.report("D-1")
	r.run(start.Add(8 * time.Minute))
	storagetest.StopClock(t, r.dsn, r.last)
	r.read("still-listed", "D-1")
	r.run(start.Add(17 * time.Minute))
	if got := r.missing(); got != "" {
		t.Fatalf("missing %q nine minutes after a read listed it", got)
	}
	r.run(start.Add(18*time.Minute + 30*time.Second))
	if got := r.missing(); got != "D-1" {
		t.Fatalf("missing %q, want D-1 a whole record_every after the last read that listed it", got)
	}
}

// The first pass after an upgrade finds records whose last report was filled
// in by the migration, from when a value last changed. It gives each a whole
// record_every before it can go missing, as it does after any time away.
func TestTheFirstPassMarksNoRecordMissing(t *testing.T) {
	t.Parallel()
	r := newPresenceRig(t)
	start := time.Now().UTC().Add(-3 * time.Hour)
	r.subject("codec-1", "D-1")
	storagetest.StopClock(t, r.dsn, start)
	r.report("D-1")
	first := start.Add(time.Hour)
	r.sweep(first)
	if got := r.missing(); got != "" {
		t.Fatalf("the first pass marked %q missing", got)
	}
	r.run(first.Add(10*time.Minute + 15*time.Second))
	if got := r.missing(); got != "D-1" {
		t.Fatalf("missing %q, want D-1 once a whole record_every has passed", got)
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

// relate makes another relationship of the service to a component that is
// already about one record, for a second record of the same component.
func (r *presenceRig) relate(subject, record string) string {
	r.t.Helper()
	rel, err := r.gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: "manages", UpstreamKind: "component", Upstream: "ucc",
		DownstreamKind: "component", Downstream: subject, Key: "ucc-room-id", Value: record}, allRelScopes())
	if err != nil {
		r.t.Fatal(err)
	}
	return rel.ID
}

// end ends the live relationship of the service on a record of a component.
func (r *presenceRig) end(subject, record string) {
	r.t.Helper()
	list, err := r.gw.ListComponentRelationships(r.ctx, subject, "", allRelScopes())
	if err != nil {
		r.t.Fatal(err)
	}
	for _, rel := range list.Relationships {
		if rel.Value == record && rel.EndedAt == nil {
			if err := r.gw.EndRelationship(r.ctx, "", rel.ID, allRelScopes()); err != nil {
				r.t.Fatal(err)
			}
			return
		}
	}
	r.t.Fatalf("no live relationship of %s on %s", subject, record)
}

// The property holds one value for a component and a service, however many
// records the service has about the component. With two records and one
// missing the value is missing; once that one is reported it is live, and no
// record's change writes over another's (#3633).
func TestOneComponentWithTwoRecordsHasOnePresence(t *testing.T) {
	t.Parallel()
	r := newPresenceRig(t)
	r.sweep(time.Now().UTC().Add(-time.Hour))
	r.subject("codec-1", "D-1")
	r.relate("codec-1", "D-2")
	r.report("D-1", "D-2")
	r.read("read-1", "D-1") // D-2 left out
	if got := r.written("codec-1"); got != "live@ucc,missing@ucc" {
		t.Fatalf("one of two records missing: written %q, want live then missing", got)
	}
	r.read("read-2", "D-2") // now D-1 is left out too, and D-2 is back
	r.report("D-2")
	if got := r.written("codec-1"); got != "live@ucc,missing@ucc" {
		t.Fatalf("one record reported, the other still missing: written %q, want no new value", got)
	}
	r.report("D-1")
	if got := r.written("codec-1"); got != "live@ucc,missing@ucc,live@ucc" {
		t.Fatalf("both reported: written %q, want live again", got)
	}
}

// One record ending leaves the other live, so the value stays live. It reads
// ended only when every record of the pair has ended.
func TestOneEndedRecordOfTwoLeavesTheComponentLive(t *testing.T) {
	t.Parallel()
	r := newPresenceRig(t)
	r.sweep(time.Now().UTC().Add(-time.Hour))
	r.subject("codec-1", "D-1")
	r.relate("codec-1", "D-2")
	r.report("D-1", "D-2")
	r.end("codec-1", "D-1")
	r.sweep(r.last.Add(15 * time.Second))
	r.sweep(r.last.Add(15 * time.Second))
	if got := r.written("codec-1"); got != "live@ucc" {
		t.Fatalf("one of two records ended: written %q, want live alone", got)
	}
	r.end("codec-1", "D-2")
	r.sweep(r.last.Add(15 * time.Second))
	if got := r.written("codec-1"); got != "live@ucc,ended@ucc" {
		t.Fatalf("both ended: written %q, want live then ended", got)
	}
}

// A record ended and related again before the pass runs never reads ended: the
// pass sees one live record.
func TestAnEndAndAFreshRelationshipInOnePassWriteNothing(t *testing.T) {
	t.Parallel()
	r := newPresenceRig(t)
	r.sweep(time.Now().UTC().Add(-time.Hour))
	r.subject("codec-1", "D-1")
	r.report("D-1")
	r.end("codec-1", "D-1")
	r.relate("codec-1", "D-1")
	r.report("D-1")
	r.sweep(r.last.Add(15 * time.Second))
	r.sweep(r.last.Add(15 * time.Second))
	if got := r.written("codec-1"); got != "live@ucc" {
		t.Fatalf("end and re-relate: written %q, want live alone", got)
	}
}

// The value is written under the service's name. A renamed service leaves its
// old instance behind, so the old value is ended (clearing its alarm) and the
// current presence is written under the new name; records still missing then
// raise an alarm of their own under it.
func TestARenamedServiceEndsItsOldPresenceAndWritesTheNew(t *testing.T) {
	t.Parallel()
	r := newPresenceRig(t)
	r.sweep(time.Now().UTC().Add(-time.Hour))
	r.subject("codec-1", "D-1")
	r.subject("codec-2", "D-2")
	storagetest.StopClock(t, r.dsn, r.last)
	r.report("D-1", "D-2")
	r.sweep(r.last.Add(15 * time.Second))
	storagetest.StopClock(t, r.dsn, r.last)
	r.read("read-1", "D-2") // D-1 left out
	r.sweep(r.last.Add(15 * time.Second))
	if _, open, _ := r.alarms("codec-1"); open != 1 {
		var dump string
		_ = r.conn.QueryRow(r.ctx, `select coalesce(string_agg(a.severity||':'||a.message||':'||coalesce(a.cleared_at::text,'open')||':'||c.name, ' ; '),'none') from alarm a join component c on c.id=a.component_id`).Scan(&dump)
		t.Fatalf("before the rename, codec-1 has %d open alarms, want 1 (written %q, missing %q); alarms: %s", open, r.written("codec-1"), r.missing(), dump)
	}
	if _, err := r.gw.RenameComponent(r.ctx, "", "ucc", "ucc-renamed", all, all, false); err != nil {
		t.Fatal(err)
	}
	r.sweep(r.last.Add(15 * time.Second))
	r.sweep(r.last.Add(15 * time.Second))
	if got := r.written("codec-1"); got != "live@ucc,missing@ucc,ended@ucc,missing@ucc-renamed" {
		t.Fatalf("codec-1 written %q after the rename", got)
	}
	if got := r.written("codec-2"); got != "live@ucc,ended@ucc,live@ucc-renamed" {
		t.Fatalf("codec-2 written %q after the rename", got)
	}
	// One alarm is open, the new one for the record still missing.
	ever, open, _ := r.alarmsAny("codec-1")
	if ever != 2 || open != 1 {
		t.Fatalf("codec-1 alarms after the rename: %d raised, %d open, want 2 and 1", ever, open)
	}
	r.sweep(r.last.Add(15 * time.Second))
	if got := r.written("codec-1"); got != "live@ucc,missing@ucc,ended@ucc,missing@ucc-renamed" {
		t.Fatalf("a later pass wrote again: %q", got)
	}
}

// alarmsAny counts alarms on a component without caring which rule raised them.
func (r *presenceRig) alarmsAny(name string) (ever, open int, _ string) {
	r.t.Helper()
	list, err := r.gw.ListAlarms(r.ctx, name, storage.AlarmFilter{IncludeCleared: true})
	if err != nil {
		r.t.Fatal(err)
	}
	for _, a := range list {
		ever++
		if a.ClearedAt == nil {
			open++
		}
	}
	return ever, open, ""
}

// A service deleted while a record is missing must not leave the alarm open on
// the component for ever (#3633).
func TestDeletingAServiceClearsTheAlarmOfItsMissingRecord(t *testing.T) {
	t.Parallel()
	r := newPresenceRig(t)
	r.sweep(time.Now().UTC().Add(-time.Hour))
	r.subject("codec-1", "D-1")
	storagetest.StopClock(t, r.dsn, r.last)
	r.report("D-1")
	r.sweep(r.last.Add(15 * time.Second))
	storagetest.StopClock(t, r.dsn, r.last)
	r.read("read-1")
	r.sweep(r.last.Add(15 * time.Second))
	if _, open, _ := r.alarms("codec-1"); open != 1 {
		t.Fatalf("before the delete, %d open alarms, want 1", open)
	}
	if err := r.gw.DeleteComponent(r.ctx, "", "ucc", all, all, storage.Edits{Components: all, Systems: all}); err != nil {
		t.Fatal(err)
	}
	r.sweep(r.last.Add(15 * time.Second))
	r.sweep(r.last.Add(15 * time.Second))
	if _, open, _ := r.alarmsAny("codec-1"); open != 0 {
		t.Fatalf("after the service was deleted, codec-1 still has %d open alarms", open)
	}
}

// The alarm the rule raises is on its own: it roots no other alarm, and it is
// put under none, whatever else is wrong (#3633).
func TestARecordNotListedAlarmCausesNothingAndIsCausedByNothing(t *testing.T) {
	t.Parallel()
	r := newPresenceRig(t)
	r.sweep(time.Now().UTC().Add(-time.Hour))
	r.subject("codec-1", "D-1")
	r.subject("codec-2", "D-2")
	// codec-1 depends on a switch that is down, and codec-2 depends on codec-1.
	product := "lab-codec"
	for _, n := range []string{"switch-1"} {
		c, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: n, ProductName: &product}, all, all, all, all, all)
		if err != nil {
			t.Fatal(err)
		}
		r.ids[n] = c.ID
	}
	// The switch's alarm is the shipped Reachability lost, the one that can
	// cause others.
	if tag, err := r.conn.Exec(r.ctx, `insert into alarm (component_id, severity, message, dedup_key, raised_by_rule_id)
		select $1, 'high', 'down', 'rule:' || id || ':tcp', id from component_event_rule where name = 'reachability-lost'`, r.ids["switch-1"]); err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("raise the switch's outage: %v, %v", tag, err)
	}
	if _, err := storagetest.Connect(r.ctx, r.gw, "", "codec-1", storagetest.Link{Upstream: "switch-1", Kind: connection.KindNetworkLink}, all); err != nil {
		t.Fatal(err)
	}
	if _, err := storagetest.Connect(r.ctx, r.gw, "", "codec-2", storagetest.Link{Upstream: "codec-1", Kind: connection.KindNetworkLink}, all); err != nil {
		t.Fatal(err)
	}
	storagetest.StopClock(t, r.dsn, r.last)
	r.report("D-1", "D-2")
	r.sweep(r.last.Add(15 * time.Second))
	storagetest.StopClock(t, r.dsn, r.last)
	r.read("read-1", "D-2") // D-1 left out
	r.sweep(r.last.Add(15 * time.Second))
	if _, open, _ := r.alarms("codec-1"); open != 1 {
		t.Fatalf("%d open alarms on codec-1, want 1", open)
	}
	var rooted, roots int
	if err := r.conn.QueryRow(r.ctx, `select
		(select count(*) from alarm a join component_event_rule e on e.id = a.raised_by_rule_id where e.name = 'not-listed-by-service' and a.root_alarm_id is not null),
		(select count(*) from alarm a join alarm root on root.id = a.root_alarm_id join component_event_rule e on e.id = root.raised_by_rule_id where e.name = 'not-listed-by-service')`).Scan(&rooted, &roots); err != nil {
		t.Fatal(err)
	}
	if rooted != 0 || roots != 0 {
		t.Fatalf("the rule's alarm is under %d alarms and roots %d, want none of either", rooted, roots)
	}
}

// A component deleted while its record is missing takes its presence with it,
// and the pass goes on without an error.
func TestDeletingTheComponentOfAMissingRecordLeavesThePassWell(t *testing.T) {
	t.Parallel()
	r := newPresenceRig(t)
	r.sweep(time.Now().UTC().Add(-time.Hour))
	r.subject("codec-1", "D-1")
	r.report("D-1")
	r.read("read-1")
	if err := r.gw.DeleteComponent(r.ctx, "", "codec-1", all, all, storage.Edits{Components: all, Systems: all}); err != nil {
		t.Fatal(err)
	}
	r.sweep(r.last.Add(15 * time.Second))
	r.sweep(r.last.Add(15 * time.Second))
	var n int
	if err := r.conn.QueryRow(r.ctx, `select count(*) from record_presence_state`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d presence rows are left for a deleted component (%v), want none", n, err)
	}
}

// lastWritten is the last listed-by-service value written on the subject.
func (r *presenceRig) lastWritten(subject string) string {
	r.t.Helper()
	parts := strings.Split(r.written(subject), ",")
	return parts[len(parts)-1]
}

// Two syncs may overlap. One reads "missing", the record is reported and its
// own sync finds nothing to do, then the first writes. The value must still
// end live, with no alarm left open.
func TestARecordReportedWhileAPassWritesMissingEndsLive(t *testing.T) {
	t.Parallel()
	r := newPresenceRig(t)
	r.sweep(time.Now().UTC().Add(-time.Hour))
	r.subject("codec-1", "D-1")
	r.report("D-1")
	r.sweep(r.last.Add(15 * time.Second))
	if got := r.written("codec-1"); got != "live@ucc" {
		t.Fatalf("setup: written %q", got)
	}
	storagetest.StopClock(t, r.dsn, r.last.Add(5*time.Second))
	storage.OnRecordPresenceRead(r.svc, func() { r.report("D-1") })
	r.read("left-out", "other")
	r.sweep(r.last.Add(30 * time.Second))
	r.sweep(r.last.Add(15 * time.Second))
	if got := r.lastWritten("codec-1"); got != "live@ucc" {
		t.Fatalf("the record was reported, but the last value is %q (all: %s)", got, r.written("codec-1"))
	}
	if r.missing() != "" {
		t.Fatalf("missing %q after the report", r.missing())
	}
	if _, open, _ := r.alarms("codec-1"); open != 0 {
		t.Fatalf("%d alarms left open for a record that is listed", open)
	}
}

// The other order: a sync reads "live", the record is left out and its own sync
// writes missing, then the first one writes. The value must end missing.
func TestARecordLeftOutWhileAPassWritesLiveEndsMissing(t *testing.T) {
	t.Parallel()
	r := newPresenceRig(t)
	r.sweep(time.Now().UTC().Add(-time.Hour))
	r.subject("codec-1", "D-1")
	storagetest.StopClock(t, r.dsn, r.last.Add(5*time.Second))
	storage.OnRecordPresenceRead(r.svc, func() { r.read("left-out", "other") })
	r.report("D-1")
	r.sweep(r.last.Add(30 * time.Second))
	r.sweep(r.last.Add(15 * time.Second))
	if got := r.lastWritten("codec-1"); got != "missing@ucc" {
		t.Fatalf("the record was left out, but the last value is %q (all: %s)", got, r.written("codec-1"))
	}
	var st string
	if err := r.conn.QueryRow(r.ctx, `select presence from record_presence_state where service_id = $1`, r.svc).Scan(&st); err != nil || st != "missing" {
		t.Fatalf("state %q, %v; want missing", st, err)
	}
}

// A relationship ended after a sync has worked out "missing" and before it
// writes: the sync must not note the end as written, or no later pass would
// write it and the alarm would stay open.
func TestARelationshipEndedWhileAPassWritesStillEndsItsPresence(t *testing.T) {
	t.Parallel()
	r := newPresenceRig(t)
	r.sweep(time.Now().UTC().Add(-time.Hour))
	r.subject("codec-1", "D-1")
	r.report("D-1")
	r.sweep(r.last.Add(15 * time.Second))
	storagetest.StopClock(t, r.dsn, r.last.Add(5*time.Second))
	storage.OnRecordPresenceWrite(r.svc, func() { r.end("codec-1", "D-1") })
	r.read("left-out", "other")
	r.sweep(r.last.Add(30 * time.Second))
	r.sweep(r.last.Add(15 * time.Second))
	if got := r.lastWritten("codec-1"); got != "ended@ucc" {
		t.Fatalf("the relationship ended, but the last value is %q (all: %s)", got, r.written("codec-1"))
	}
	if _, open, _ := r.alarms("codec-1"); open != 0 {
		t.Fatalf("%d alarms left open for a relationship that ended", open)
	}
}

// A pass finds that a component's one record has ended, and before it locks
// anything the service reports another record of the same component. The pass
// must work the presence out from the relationships there are when it writes, so
// the component is still listed and nothing is written.
func TestARelationshipMadeBetweenAPassesReadAndItsWriteCounts(t *testing.T) {
	t.Parallel()
	r := newPresenceRig(t)
	r.sweep(time.Now().UTC().Add(-time.Hour))
	r.subject("codec-1", "D-1")
	r.report("D-1")
	r.sweep(r.last.Add(15 * time.Second))
	if got := r.written("codec-1"); got != "live@ucc" {
		t.Fatalf("before: %q, want live@ucc", got)
	}
	r.end("codec-1", "D-1")
	made := false
	storage.OnRecordPresenceRead(r.svc, func() { r.relate("codec-1", "D-2"); r.report("D-2"); made = true })
	r.sweep(r.last.Add(15 * time.Second))
	if !made {
		t.Fatal("the pass did not stop between its read and its write")
	}
	if got := r.written("codec-1"); got != "live@ucc" {
		t.Fatalf("written %q, want only live@ucc: the component is still on the list", got)
	}
	r.sweep(r.last.Add(15 * time.Second))
	if got := r.written("codec-1"); got != "live@ucc" {
		t.Fatalf("after another pass %q, want only live@ucc", got)
	}
}

// A large service that goes quiet is written in many short transactions. One of
// many owners would hold most of the locks that property series share, and nearly
// every landing would wait for it to end.
func TestALargeServicesPresenceIsWrittenInSeveralTransactions(t *testing.T) {
	t.Parallel()
	r := newPresenceRig(t)
	const systems = 1500
	for _, q := range []string{
		`insert into system (name) select 'many-' || n from generate_series(1, 1500) n`,
		`insert into manages_relationship (upstream_component_id, upstream_instance, downstream_system_id, key_id, value, by)
			select c.id, s.name, s.id, k.id, s.name, 'seed' from component c, system s, property_type k
			where c.name = 'ucc' and s.name like 'many-%' and k.name = 'ucc-room-id'`,
		`insert into manages_relationship_live (relationship_id, last_reported_at, missing_since)
			select id, now() - interval '1 hour', now() from manages_relationship where upstream_instance like 'many-%'`,
	} {
		if _, err := r.conn.Exec(r.ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.gw.RecordPresencePass(r.ctx); err != nil {
		t.Fatal(err)
	}
	var written, most int
	if err := r.conn.QueryRow(r.ctx, `select coalesce(sum(n), 0), coalesce(max(n), 0) from
		(select count(*) n from record_presence_state where presence = 'missing' group by xmin::text) t`).Scan(&written, &most); err != nil {
		t.Fatal(err)
	}
	if written != systems || most > 100 {
		t.Fatalf("wrote %d of %d, %d in one transaction; want all, at most 100 in each", written, systems, most)
	}
}
