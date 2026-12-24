package storage_test

import (
	"errors"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// What is kept of a record, for how long, and who loses what with a service.

// mentions lands a call event and a log line about a record, as the ingest does.
func (r *startRig) mentions(service, record string, at time.Time) {
	r.t.Helper()
	key := storage.IdentityKey{Key: "ucc-device-id", Value: record}
	res, err := r.gw.ResolveRecordOwners(r.ctx, map[string][]storage.IdentityKey{r.ids[service]: {key}})
	r.must(err)
	ref := recordOf(res[r.ids[service]], key)
	f := storage.FannedRows{Writer: storage.FanoutWriter(r.ids[service])}
	b := storage.IngestBatch{BatchID: r.next(), Writer: storage.PushWriter(), Fanned: &f}
	kind, owner := "record", ref.ID
	if o, ok := res[r.ids[service]].Owners[key]; ok {
		kind, owner, f.Relationships = o.Kind, o.ID, []string{o.RelationshipID}
	} else {
		b.Unmatched = []storage.UnmatchedRecordWrite{{ManagedByID: r.ids[service], Key: key.Key, Value: record, Count: 2, FirstAt: at, LastAt: at}}
	}
	f.Events = []storage.EventWrite{{OwnerKind: kind, OwnerID: owner, Key: "rule-fired", Message: "call dropped", Source: service + "/push", TS: at, Record: ref}}
	if kind != "system" {
		f.LogLines = []storage.LogLineWrite{{OwnerKind: kind, OwnerID: owner, UpstreamID: r.ids[service], Message: "call dropped", Source: "push", TS: at, Record: ref}}
	}
	_, err = r.gw.LandBatch(r.ctx, b)
	r.must(err)
}

// A record nothing was ever linked to goes whole after the retention period
// without a report: its values, its events and its log lines. One that is linked
// keeps them, and so does one that was: ended, or its component since deleted.
func TestOnlyWhatWasNeverLinkedAgesOutWhole(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	for _, d := range []string{"never", "linked", "ended", "component-gone", "heard"} {
		// Before any link starts, so a component deleted takes none of it.
		r.sends("cloud", sent{d, "on", 1, r.hour(0).Add(-time.Minute)})
		r.mentions("cloud", d, r.hour(0).Add(-time.Minute))
	}
	r.hand("linked", "codec-1")
	r.hand("ended", "codec-2")
	r.end("ended", "codec-2")
	r.hand("component-gone", "codec-3")
	r.must(r.gw.DeleteComponent(r.ctx, "", "codec-3", all, all))
	r.day(40)
	r.sends("cloud", sent{"heard", "on", 2, r.hour(40)})
	for {
		n, err := r.gw.PruneRecords(r.ctx, r.hour(10), 2)
		r.must(err)
		if n > 2 {
			t.Fatalf("a part took %d rows, want at most 2", n)
		}
		if n == 0 {
			break
		}
	}
	// A link also gives its component the property as it stood when it started.
	for _, c := range []struct {
		record string
		want   int
	}{{"never", 0}, {"linked", 5}, {"ended", 5}, {"component-gone", 4}, {"heard", 5}} {
		got := r.count(`select (select count(*) from metric m join metric_series s on s.id = m.series_id join service_record x on x.id = s.record_id where x.value = $1)
			+ (select count(*) from property p join service_record x on x.id = p.record_id where x.value = $1 and p.instance = '')
			+ (select count(*) from event e join service_record x on x.id = e.record_id where x.value = $1)
			+ (select count(*) from log_line l join service_record x on x.id = l.record_id where x.value = $1)`, c.record)
		if got != c.want {
			t.Errorf("%s: %d rows are kept, want %d", c.record, got, c.want)
		}
	}
}

// A record reported while a prune runs stays: the prune asks again of the row
// it is about to take.
func TestARecordReportedWhileItIsPrunedStays(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	r.sends("cloud", sent{"d1", "", 1, r.hour(0)})
	r.day(40)
	reports, err := r.conn.Begin(r.ctx)
	r.must(err)
	_, err = reports.Exec(r.ctx, `update service_record set heard_at = now()`)
	r.must(err)
	done := make(chan error, 1)
	go func() {
		_, err := r.gw.PruneRecords(r.ctx, r.hour(10), 100)
		done <- err
	}()
	waitersReach(t, r.ctx, connectDSN(t, r.dsn), 1)
	r.must(reports.Commit(r.ctx))
	r.must(<-done)
	if n := r.count(`select count(*) from service_record where value = 'd1'`); n != 1 {
		t.Errorf("%d rows of d1, want it kept: it was reported as the prune ran", n)
	}
}

// Nothing but a live link lets a service's value be about something: not an
// owner it names, an ended link, another service's link, or a link of another
// record of its own.
func TestAServicesValueIsAboutOnlyWhatItsLinkNames(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	r.at("other-cloud", "platform", "")
	r.sends("cloud", sent{"d1", "on", 1, r.hour(0)}, sent{"d2", "on", 1, r.hour(0)}, sent{"d3", "on", 1, r.hour(0)})
	r.sends("other-cloud", sent{"d1", "on", 1, r.hour(0)})
	r.hand("d1", "codec-1")
	live := r.relationship("manages_relationship", "cloud", "d1")
	r.hand("d3", "codec-3")
	ended := r.relationship("manages_relationship", "cloud", "d3")
	r.end("d3", "codec-3")
	land := func(service, record, owner string, links ...string) error {
		key := storage.IdentityKey{Key: "ucc-device-id", Value: record}
		res, err := r.gw.ResolveRecordOwners(r.ctx, map[string][]storage.IdentityKey{r.ids[service]: {key}})
		r.must(err)
		ref := res[r.ids[service]].Records[key]
		_, err = r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: r.next(), Writer: storage.PushWriter(), Fanned: &storage.FannedRows{
			Writer: storage.FanoutWriter(r.ids[service]), Relationships: links,
			Metrics: []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: owner, Key: "participant-count", Value: 66, Source: service + "/push", TS: r.hour(0), Record: ref}}}})
		return err
	}
	for _, c := range []struct {
		name string
		err  error
	}{
		{"a component it has no link to", land("cloud", "d1", r.ids["codec-2"], live)},
		{"no link at all", land("cloud", "d2", r.ids["codec-1"])},
		{"an ended link", land("cloud", "d3", r.ids["codec-3"], ended)},
		{"another service's link", land("other-cloud", "d1", r.ids["codec-1"], live)},
		{"the link of another of its records", land("cloud", "d2", r.ids["codec-1"], live)},
	} {
		if !errors.Is(c.err, storage.ErrFanoutStale) {
			t.Errorf("%s: %v, want the batch refused as stale", c.name, c.err)
		}
	}
	if n := r.count(`select count(*) from metric where value = 66`); n != 0 {
		t.Errorf("%d values landed, want none", n)
	}
	r.must(land("cloud", "d1", r.ids["codec-1"], live))
	if n := r.count(`select count(*) from metric m join metric_series s on s.id = m.series_id where m.value = 66 and s.component_id = $1`, r.ids["codec-1"]); n != 1 {
		t.Errorf("%d values landed through the live link, want 1: the refusals prove nothing", n)
	}
}

// A service's delete says first how many components and systems lose history. One
// that shows nothing it reported does not count, nor does a second record of
// one that does. The delete then takes exactly that, and what a component said
// of itself stays.
func TestAServiceDeleteTakesTheHistoryItsPreviewCounts(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	r.system("sys-1", "")
	want := func(components, systems int, when string) {
		t.Helper()
		got, err := r.gw.PreviewDeleteComponent(r.ctx, "cloud", all, all, all)
		r.must(err)
		if got != (storage.HistoryLost{Components: components, Systems: systems}) {
			t.Errorf("%s: %+v lose history, want %d components and %d systems", when, got, components, systems)
		}
	}
	r.hand("d1", "codec-1")
	want(0, 0, "a link whose record reported nothing")
	r.sends("cloud", sent{"d1", "", 1, r.hour(0)})
	want(1, 0, "a metric")
	r.hand("d2", "codec-2")
	r.sends("cloud", sent{"d2", "on", 0, r.hour(0)})
	r.end("d2", "codec-2")
	want(2, 0, "and a property through a link since ended")
	r.hand("d3", "codec-3")
	r.mentions("cloud", "d3", r.hour(0))
	want(3, 0, "and an event and a log line")
	r.hand("d4", "codec-3")
	r.sends("cloud", sent{"d4", "on", 1, r.hour(0)}, sent{"unlinked", "on", 1, r.hour(0)})
	want(3, 0, "a second record of a component already counted, and a record linked to nothing")
	_, err := r.gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: "manages", Upstream: "cloud", DownstreamKind: "system", Downstream: "sys-1", Key: "ucc-device-id", Value: "d5"}, allRelScopes())
	r.must(err)
	r.sends("cloud", sent{"d5", "on", 1, r.hour(0)})
	want(3, 1, "and a system")
	// One who reads and deletes only some of the fleet is told only of what they
	// read: the delete is theirs to make only when nothing loses history.
	narrow := scope.Set{SelfIDs: []string{r.ids["cloud"], r.ids["codec-1"]}}
	got, err := r.gw.PreviewDeleteComponent(r.ctx, "cloud", narrow, scope.Set{}, narrow)
	r.must(err)
	if got != (storage.HistoryLost{Components: 1}) {
		t.Errorf("one who reads cloud, codec-1 and no system: %+v lose history, want codec-1 alone", got)
	}
	if got, err = r.gw.PreviewDeleteComponent(r.ctx, "cloud", all, all, narrow); err != nil || got != (storage.HistoryLost{Components: 3, Systems: 1}) {
		t.Errorf("one who reads all of it: %+v (%v), want 3 components and 1 system", got, err)
	}

	r.says("codec-1", "serial-number", "SN1")
	r.must(r.gw.DeleteComponent(r.ctx, "", "cloud", all, all))
	for _, c := range []string{"codec-1", "codec-2", "codec-3"} {
		if n := r.count(`select (select count(*) from metric_series where owner_id = $1 and upstream_component_id is not null) + (select count(*) from property where component_id = $1 and upstream_component_id is not null)
			+ (select count(*) from event where component_id = $1) + (select count(*) from log_line where component_id = $1)`, r.ids[c]); n != 0 {
			t.Errorf("%s keeps %d rows of the deleted service", c, n)
		}
	}
	if n := r.count(`select count(*) from property where component_id = $1 and upstream_component_id is null`, r.ids["codec-1"]); n == 0 {
		t.Error("codec-1 lost what it said of itself")
	}
}

// An outpost's delete takes its platform component, so its preview counts what
// that one reported.
func TestAnOutpostDeletePreviewCountsItsPlatformComponent(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	o, err := r.gw.CreateOutpost(r.ctx, "", storage.OutpostSpec{Name: "edge-1"}, all, all)
	r.must(err)
	r.ids["edge-1"] = *o.PlatformComponentID
	_, err = r.gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: "manages", Upstream: "edge-1", DownstreamKind: "component", Downstream: "codec-1", Key: "ucc-device-id", Value: "d1"}, allRelScopes())
	r.must(err)
	for _, want := range []int{0, 1} {
		got, err := r.gw.PreviewDeleteOutpost(r.ctx, "edge-1", all, all, all, all)
		if err != nil || got.Components != want || got.Systems != 0 {
			t.Errorf("deleting edge-1: %+v (%v), want %d components", got, err, want)
		}
		r.sends("edge-1", sent{"d1", "on", 1, r.hour(0)})
	}
	if _, err := r.gw.PreviewDeleteOutpost(r.ctx, "edge-gone", all, all, all, all); !errors.Is(err, storage.ErrOutpostNotFound) {
		t.Errorf("no such outpost: %v, want ErrOutpostNotFound", err)
	}
	if _, err := r.gw.PreviewDeleteOutpost(r.ctx, "edge-1", all, all, all, scope.Set{}); !errors.Is(err, storage.ErrOutpostForbidden) {
		t.Errorf("one the caller may not delete: %v, want ErrOutpostForbidden", err)
	}
	if _, err := r.gw.PreviewDeleteComponent(r.ctx, "cloud", all, all, scope.Set{}); !errors.Is(err, storage.ErrComponentForbidden) {
		t.Errorf("a component the caller may not delete: %v, want ErrComponentForbidden", err)
	}
}

// A service's delete takes what it reported on others, so a person whose delete
// reaches only the service may not take it: that history is on rows they may not
// be able to see. Deleting it then needs a delete over the whole fleet. A service
// that holds nothing on others is theirs to delete (#3820).
func TestAScopedDeleteOfAServiceKeepsTheHistoryItHoldsOnOthers(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	scoped := scope.Set{IDs: []string{r.ids["cloud"]}}
	r.hand("d1", "codec-1")
	r.sends("cloud", sent{"d1", "on", 1, r.hour(0)})
	if err := r.gw.DeleteComponent(r.ctx, "", "cloud", all, scoped); !errors.Is(err, storage.ErrServiceHistoryForbidden) {
		t.Fatalf("a scoped delete of a service with history on codec-1: %v, want ErrServiceHistoryForbidden", err)
	}
	if n := r.count(`select count(*) from component where id = $1`, r.ids["cloud"]); n != 1 {
		t.Error("the refused delete took the service")
	}
	r.must(r.gw.DeleteComponent(r.ctx, "", "cloud", all, all))

	r.at("cloud-2", "platform", "")
	r.must(r.gw.DeleteComponent(r.ctx, "", "cloud-2", all, scope.Set{IDs: []string{r.ids["cloud-2"]}}))
}
