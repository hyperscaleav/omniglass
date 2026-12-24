package storage_test

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// What stands at the edges of a link: what a component says now once its
// record left, what goes with a deleted service, and a landing beside an
// approval.

// offRules gives the codecs a rule on each lane that a record's "off" and a
// count over 3 fire.
func (r *startRig) offRules(names ...string) {
	r.t.Helper()
	for _, name := range names {
		_, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: name, SampleKey: "power-state", Fire: exprCriteria(`value == "off"`),
			Severity: "warning", FireEventType: "rule-fired"}, all)
		r.must(err)
		bindComponents(r.t, r.gw, name, "codec-1", "codec-2")
	}
}

func (r *startRig) alarms(component, more string) int {
	r.t.Helper()
	return r.count(`select count(*) from alarm where component_id = $1 and `+more, r.ids[component])
}

// saysNow is what a component's latest reads give for the two keys.
func (r *startRig) saysNow(component string) string {
	r.t.Helper()
	out := ""
	v, err := r.gw.LatestValue(r.ctx, "component", r.ids[component], "power-state", "", "observed", all)
	if err == nil && v != nil {
		out = string(v.Value)
	}
	m, err := r.gw.LatestMetricInstance(r.ctx, component, "participant-count", "")
	if err == nil && m != nil {
		out += fmt.Sprintf(" %g", m.Value)
	}
	return out
}

// Once its record left, a component's rules hold nothing on the record's last
// value: not the ones it had, not one made later, not the drift check.
func TestNothingRaisesFromARecordThatLeft(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	r.offRules("left-off")
	r.proposed()
	r.approveOnly("proposed on day 1", "")
	r.looks()
	if n := r.alarms("codec-1", "cleared_at is null"); n != 1 {
		t.Fatalf("codec-1 has %d open alarms while linked, want 1", n)
	}
	r.offRules("made-linked")
	r.looks()
	r.must(r.gw.ReconcileEventRules(r.ctx, &storage.RuleReconcileState{}))
	r.looks()
	if n := r.alarms("codec-1", "cleared_at is null"); n != 2 {
		t.Fatalf("codec-1 has %d open alarms while linked, want one of each rule: the rest proves nothing", n)
	}
	state := &storage.RuleReconcileState{}
	r.must(r.gw.ReconcileEventRules(r.ctx, state))
	r.sends("cloud", sent{"d1", "off", 5, r.hour(3)})
	r.end("d1", "codec-1")
	// The latest reads still give what it last said, as on main: its past.
	if got := r.saysNow("codec-1"); got != `"off" 5` {
		t.Errorf("codec-1 last said %s, want its past kept", got)
	}
	r.looks()
	if n := r.alarms("codec-1", "cleared_at is null"); n != 0 {
		t.Errorf("codec-1 has %d open alarms after its record left", n)
	}
	r.offRules("made-later")
	r.looks()
	if n := r.alarms("codec-1", "cleared_at is null"); n != 0 {
		t.Errorf("a rule made after the record left raised %d alarms from its last value", n)
	}
	r.must(r.gw.ReconcileEventRules(r.ctx, state))
	r.must(r.gw.ReconcileEventRules(r.ctx, &storage.RuleReconcileState{}))
	r.looks()
	if n := r.alarms("codec-1", "cleared_at is null"); n != 0 {
		t.Errorf("the drift check raised %d alarms from the value of a record that left", n)
	}
}

// Deleting the service clears an alarm that stood on its record alone.
func TestDeletingTheServiceLeavesNoAlarmOfItsRecords(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	r.offRules("left-off")
	r.proposed()
	r.approveOnly("proposed on day 1", "")
	r.must(r.gw.EventTick(r.ctx))
	if n := r.alarms("codec-1", "cleared_at is null"); n != 1 {
		t.Fatalf("codec-1 has %d open alarms while linked, want 1", n)
	}
	r.must(r.gw.DeleteComponent(r.ctx, "", "cloud", all, all, storage.Edits{Components: all, Systems: all}))
	r.must(r.gw.EventTick(r.ctx))
	if n := r.alarms("codec-1", "cleared_at is null"); n != 0 {
		t.Errorf("codec-1 has %d open alarms once the service they stood on is gone", n)
	}
}

// Two records about one component are two sources of it, and undoing one
// leaves the other's values.
func TestTwoRecordsOfOneComponentComeApart(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	r.sends("cloud", sent{"d1", "on", 1, r.hour(0)}, sent{"d2", "on", 2, r.hour(0)})
	r.hand("d1", "codec-1")
	r.hand("d2", "codec-1")
	at := time.Now().UTC().Add(time.Second)
	r.sends("cloud", sent{"d1", "off", 3, at}, sent{"d2", "off", 4, at.Add(time.Second)})
	if n := r.count(`select count(*) from metric m join metric_series s on s.id = m.series_id where s.component_id = $1 and s.record_id is not null`, r.ids["codec-1"]); n != 4 {
		t.Errorf("codec-1 has %d samples, want two of each record", n)
	}
	id := r.relationship("manages_relationship", "cloud", "d1")
	r.end("d1", "codec-1")
	r.must(r.gw.PurgeRelationship(r.ctx, "", id, allRelScopes()))
	if n := r.count(`select count(*) from metric m join metric_series s on s.id = m.series_id join service_record x on x.id = s.record_id where s.component_id = $1 and x.value = 'd2'`, r.ids["codec-1"]); n != 2 {
		t.Errorf("codec-1 has %d samples of d2, want its two", n)
	}
	if n := r.count(`select count(*) from metric_series s join service_record x on x.id = s.record_id where s.component_id = $1 and x.value = 'd1'`, r.ids["codec-1"]); n != 0 {
		t.Errorf("codec-1 keeps %d series of d1", n)
	}
}

// An event and a log line about an unlinked record are kept, go to the
// component with an approval, and come back with a purge.
func TestEventsAndLogLinesFollowTheLink(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	r.sends("cloud", sent{"d1", "on", 1, r.hour(0)})
	ref := &storage.RecordRef{IdentityKey: storage.IdentityKey{Key: "ucc-device-id", Value: "d1"}, ID: r.record("d1")}
	at := time.Now().UTC().Add(-time.Minute)
	f := storage.FannedRows{Writer: storage.FanoutWriter(r.ids["cloud"]),
		Events:   []storage.EventWrite{{OwnerKind: "record", OwnerID: ref.ID, Key: "rule-fired", Message: "call dropped", Source: "cloud/https", TS: at, Record: ref}},
		LogLines: []storage.LogLineWrite{{OwnerKind: "record", OwnerID: ref.ID, UpstreamID: r.ids["cloud"], Message: "call dropped", TS: at, Record: ref}}}
	_, err := r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: r.next(), Writer: storage.PushWriter(), Fanned: &f,
		Unmatched: []storage.UnmatchedRecordWrite{{ManagedByID: r.ids["cloud"], Key: "ucc-device-id", Value: "d1", Count: 2, FirstAt: at, LastAt: at}}})
	r.must(err)
	reads := func(component string) string {
		t.Helper()
		storage.ExportWaitRecordValues(r.gw)
		ev, err := r.gw.ListComponentEvents(r.ctx, component, storage.HistoryRange{Window: 24 * time.Hour}, 100, storage.EventFilter{})
		r.must(err)
		ln, err := r.gw.ListComponentLogs(r.ctx, component, storage.HistoryRange{Window: 24 * time.Hour}, 100, storage.LogFilter{Unlinked: true})
		r.must(err)
		return fmt.Sprint(len(ev), " ", len(ln))
	}
	// The unlinked line shows on the service's own Logs, to who may update it.
	if c, s := reads("codec-1"), reads("cloud"); c != "0 0" || s != "0 1" {
		t.Errorf("unlinked: codec-1 reads %s and the service %s, want 0 0 and 0 1", c, s)
	}
	_, err = r.conn.Exec(r.ctx, `update service_record set proposed_since = array[$1::timestamptz], candidate_ids = array[$2::uuid], outcome = 'matched', first_match = true`, at.Add(-time.Hour), r.ids["codec-1"])
	r.must(err)
	r.hand("d1", "codec-1")
	if c, s := reads("codec-1"), reads("cloud"); c != "1 1" || s != "0 0" {
		t.Errorf("linked: codec-1 reads %s and the service %s, want 1 1 and 0 0", c, s)
	}
	id := r.relationship("manages_relationship", "cloud", "d1")
	r.end("d1", "codec-1")
	r.must(r.gw.PurgeRelationship(r.ctx, "", id, allRelScopes()))
	if c, s := reads("codec-1"), reads("cloud"); c != "0 0" || s != "0 1" {
		t.Errorf("taken back: codec-1 reads %s and the service %s, want 0 0 and 0 1", c, s)
	}
}

// Landings beside approvals, ends and purges of the same records: no value is
// lost or doubled, and none is about a component its record has no link to.
func TestLandingsBesideLinkChangesLoseNothing(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	const batches, writers = 40, 3
	var wg sync.WaitGroup
	errs := make(chan error, writers*batches+100)
	start := time.Now().UTC().Add(-time.Hour)
	r.sends("cloud", sent{"d1", "on", 1, start})
	for w := range writers {
		wg.Go(func() {
			for i := range batches {
				at := start.Add(time.Duration(i*writers+w+1) * time.Millisecond)
				for {
					err := landRecords(r.ctx, r.gw, r.ids["cloud"], "cloud", fmt.Sprintf("w%d-%d", w, i), []sent{{"d1", "", float64(i + 2), at}})
					if err == nil {
						break
					}
					// The ingest redelivers both: a link that changed, and a series
					// another batch is just starting, or a link purged under it.
					var pg *pgconn.PgError
					if !errors.Is(err, storage.ErrFanoutStale) && !(errors.As(err, &pg) && (pg.Code == "23502" || pg.Code == "23503")) {
						errs <- err
						break
					}
				}
			}
		})
	}
	wg.Go(func() {
		for i := range 8 {
			to := []string{"codec-1", "codec-2"}[i%2]
			rel, err := r.gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: "manages", Upstream: "cloud", DownstreamKind: "component", Downstream: to, Key: "ucc-device-id", Value: "d1"}, allRelScopes())
			if err != nil {
				errs <- err
				return
			}
			if err := r.gw.EndRelationship(r.ctx, "", rel.ID, allRelScopes()); err != nil {
				errs <- err
				return
			}
			if err := r.gw.PurgeRelationship(r.ctx, "", rel.ID, allRelScopes()); err != nil {
				errs <- err
				return
			}
		}
	})
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	r.must(r.gw.SettleRecordValues(r.ctx))
	if n := r.count(`select count(*) from metric m join metric_series s on s.id = m.series_id where s.record_id is not null`); n != batches*writers+1 {
		t.Errorf("%d samples are stored, want %d", n, batches*writers+1)
	}
	if n := r.count(`select count(*) from metric m join metric_series s on s.id = m.series_id where s.record_id is not null and s.component_id is not null`); n != 0 {
		t.Errorf("%d samples are about a component, and every link was taken back", n)
	}
}

// The moment an approval answers, before the rest of the record's history is
// filled in, the component says what the record says now, and the next report
// of the same value is no change.
func TestAnApprovalAnswersWithTheCurrentValues(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	r.proposed()
	hold := storage.ExportHoldRecordValues(r.gw)
	r.approveOnly("proposed on day 1", "")
	if got := r.saysNow("codec-1"); got != `"off" 4` {
		t.Errorf("before the fill codec-1 says %s, want what the record says now", got)
	}
	r.sends("cloud", sent{"d1", "on", 5, r.hour(2.8)})
	r.sends("cloud", sent{"d1", "off", 6, r.hour(3)})
	hold()
	r.must(r.gw.SettleRecordValues(r.ctx))
	r.wantShows("filled", "component", r.ids["codec-1"], "3@1.5 4@2.5 5@2.8 6@3 on@1 off@2.5 on@2.8 off@3")
}

// More rows than a slice takes, over many properties and equal times, all get
// their subject once.
func TestALongRecordIsFilledInSlices(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	r.sends("cloud", sent{"d1", "on", 1, r.hour(0)}, sent{"d2", "on", 1, r.hour(0)})
	_, err := r.conn.Exec(r.ctx, `insert into property (ts, owner_kind, record_id, property_type_id, instance, value, provenance, source, upstream_component_id)
		select $1::timestamptz + n / 3 * interval '1 second', 'record', p.record_id, p.property_type_id, 'part-' || i, to_jsonb(n::text), 'observed', p.source, p.upstream_component_id
		from property p cross join generate_series(1, 4000) n cross join generate_series(1, 4) i where p.record_id is not null`, r.day0)
	r.must(err)
	for i, d := range []string{"d1", "d2"} {
		_, err = r.conn.Exec(r.ctx, `update service_record set proposed_since = array[$1::timestamptz], candidate_ids = array[$2::uuid], outcome = 'matched', first_match = true where value = $3`,
			r.day0.Add(10*time.Minute), r.ids[[]string{"codec-1", "codec-2"}[i]], d)
		r.must(err)
		r.hand(d, []string{"codec-1", "codec-2"}[i])
	}
	for _, c := range []string{"codec-1", "codec-2"} {
		if n := r.count(`select count(*) from property where component_id = $1 and instance <> ''`, r.ids[c]); n != 4*(4000-3*600+1) {
			t.Errorf("%s has %d rows, want %d", c, n, 4*(4000-3*600+1))
		}
	}
	if n := r.count(`select count(*) from property where record_id is not null and component_id is not null and ts < $1`, r.day0.Add(10*time.Minute)); n != 0 {
		t.Errorf("%d rows from before the links are the components'", n)
	}
}
