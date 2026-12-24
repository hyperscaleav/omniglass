package storage_test

import (
	"errors"
	"fmt"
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
	r.must(r.gw.DeleteComponent(r.ctx, "", "codec-3", all, all, storage.Edits{Components: all, Systems: all}))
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
		got, err := r.gw.PreviewDeleteComponent(r.ctx, "cloud", all, all, storage.Edits{Components: all, Systems: all})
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

	r.says("codec-1", "serial-number", "SN1")
	r.must(r.gw.DeleteComponent(r.ctx, "", "cloud", all, all, storage.Edits{Components: all, Systems: all}))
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

// Deleting a service takes history from what it reported on, so it takes the right
// to edit every one of them. The check is the delete's own: what it finds there
// counts, whatever a preview said.
func TestAServiceDeleteTakesTheRightToEditAllThatLosesHistory(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	r.system("sys-1", "")
	r.hand("d1", "codec-1")
	r.hand("d2", "codec-2")
	_, err := r.gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: "manages", Upstream: "cloud", DownstreamKind: "system", Downstream: "sys-1", Key: "ucc-device-id", Value: "d5"}, allRelScopes())
	r.must(err)
	r.sends("cloud", sent{"d1", "on", 1, r.hour(0)}, sent{"d2", "on", 1, r.hour(0)}, sent{"d5", "on", 1, r.hour(0)}, sent{"d3", "on", 1, r.hour(0)})
	some := func(names ...string) (s scope.Set) {
		for _, n := range names {
			s.IDs = append(s.IDs, r.ids[n])
		}
		return s
	}
	held := func() int {
		return r.count(`select (select count(*) from metric_series where upstream_component_id is not null) + (select count(*) from property where upstream_component_id is not null) + (select count(*) from component where name = 'cloud')`)
	}
	before := held()
	refused := func(when string, edits storage.Edits, components, systems int, words string) {
		t.Helper()
		want := storage.HistoryOutsideError{Components: components, Systems: systems}
		n, err := r.gw.PreviewDeleteComponent(r.ctx, "cloud", all, some("cloud"), edits)
		r.must(err)
		if n.Outside != want || n.Outside.Reason() != words {
			t.Errorf("%s: the preview says %+v, %q, want %+v, %q", when, n.Outside, n.Outside.Reason(), want, words)
		}
		var got storage.HistoryOutsideError
		if err := r.gw.DeleteComponent(r.ctx, "", "cloud", all, some("cloud"), edits); !errors.As(err, &got) || got != want {
			t.Errorf("%s: the delete answers %v, want it refused for %+v", when, err, want)
		}
		if n := held(); n != before {
			t.Errorf("%s: %d rows left of %d: a refused delete took something", when, n, before)
		}
	}
	refused("the service alone", storage.Edits{Components: some("cloud")}, 2, 1,
		"2 components and 1 system outside your access would lose history. Ask someone who can edit them.")
	refused("all but one component", storage.Edits{Components: some("cloud", "codec-1"), Systems: some("sys-1")}, 1, 0,
		"1 component outside your access would lose history. Ask someone who can edit it.")
	refused("all but the system", storage.Edits{Components: some("codec-1", "codec-2")}, 0, 1,
		"1 system outside your access would lose history. Ask someone who can edit it.")

	// A link approved after the preview, and before the delete.
	edits := storage.Edits{Components: some("cloud", "codec-1", "codec-2"), Systems: some("sys-1")}
	n, err := r.gw.PreviewDeleteComponent(r.ctx, "cloud", all, some("cloud"), edits)
	r.must(err)
	if n.Outside.Reason() != "" {
		t.Fatalf("the preview refuses (%+v) someone who may edit everything", n)
	}
	r.hand("d3", "codec-3")
	r.sends("cloud", sent{"d3", "off", 2, r.hour(0).Add(time.Minute)})
	before = held()
	refused("a component linked since the preview", edits, 1, 0,
		"1 component outside your access would lose history. Ask someone who can edit it.")

	edits.Components = some("codec-1", "codec-2", "codec-3")
	r.must(r.gw.DeleteComponent(r.ctx, "", "cloud", all, some("cloud"), edits))
	if n := held(); n != 0 {
		t.Errorf("%d rows left after the delete, want none", n)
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
		got, err := r.gw.PreviewDeleteOutpost(r.ctx, "edge-1", all, all, allEdits)
		if err != nil || got.Components != want || got.Systems != 0 {
			t.Errorf("deleting edge-1: %+v (%v), want %d components", got, err, want)
		}
		r.sends("edge-1", sent{"d1", "on", 1, r.hour(0)})
	}
	if _, err := r.gw.PreviewDeleteOutpost(r.ctx, "edge-gone", all, all, allEdits); !errors.Is(err, storage.ErrOutpostNotFound) {
		t.Errorf("no such outpost: %v, want ErrOutpostNotFound", err)
	}
	if _, err := r.gw.PreviewDeleteOutpost(r.ctx, "edge-1", all, scope.Set{}, allEdits); !errors.Is(err, storage.ErrOutpostForbidden) {
		t.Errorf("one the caller may not delete: %v, want ErrOutpostForbidden", err)
	}
	if _, err := r.gw.PreviewDeleteComponent(r.ctx, "cloud", all, scope.Set{}, storage.Edits{Components: all, Systems: all}); !errors.Is(err, storage.ErrComponentForbidden) {
		t.Errorf("a component the caller may not delete: %v, want ErrComponentForbidden", err)
	}
}

// An outpost's delete takes its platform component, so it takes the right to
// edit everything that loses history with it, as a service's delete does: the
// right to delete outposts is not enough.
func TestAnOutpostDeleteTakesTheRightToEditAllThatLosesHistory(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	o, err := r.gw.CreateOutpost(r.ctx, "", storage.OutpostSpec{Name: "edge-1"}, all, all)
	r.must(err)
	r.ids["edge-1"] = *o.PlatformComponentID
	_, err = r.gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: "manages", Upstream: "edge-1", DownstreamKind: "component", Downstream: "codec-1", Key: "ucc-device-id", Value: "d1"}, allRelScopes())
	r.must(err)
	r.sends("edge-1", sent{"d1", "on", 1, r.hour(0)})
	readOnly := storage.Edits{Components: scope.Set{IDs: []string{r.ids["edge-1"]}}}
	want := storage.HistoryOutsideError{Components: 1}
	n, err := r.gw.PreviewDeleteOutpost(r.ctx, "edge-1", all, all, readOnly)
	r.must(err)
	if n.Outside != want {
		t.Errorf("the preview says %+v, want the delete refused for %+v", n.Outside, want)
	}
	var got storage.HistoryOutsideError
	if err := r.gw.DeleteOutpost(r.ctx, "", "edge-1", all, all, readOnly, allSecrets); !errors.As(err, &got) || got != want {
		t.Errorf("the delete answers %v, want it refused for %+v", err, want)
	}
	if n := r.count(`select count(*) from outpost where name = 'edge-1'`); n != 1 {
		t.Errorf("%d outposts named edge-1 after a refused delete, want it kept", n)
	}
	r.must(r.gw.DeleteOutpost(r.ctx, "", "edge-1", all, all, allEdits, allSecrets))
}

// A record linked while a prune waits on it stays: the link holds the row
// before it writes, and the prune asks again of a live link once it has it.
func TestARecordLinkedWhileItIsPrunedStays(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	r.hand("d1", "codec-1")
	r.end("d1", "codec-1")
	r.day(40)
	link, err := r.conn.Begin(r.ctx)
	r.must(err)
	_, err = link.Exec(r.ctx, `select 1 from service_record where value = 'd1' for no key update`)
	r.must(err)
	_, err = link.Exec(r.ctx, `update manages_relationship set ended_at = null where value = 'd1'`)
	r.must(err)
	done := make(chan error, 1)
	go func() {
		_, err := r.gw.PruneRecords(r.ctx, r.hour(10), 100)
		done <- err
	}()
	waitersReach(t, r.ctx, connectDSN(t, r.dsn), 1)
	r.must(link.Commit(r.ctx))
	r.must(<-done)
	if n := r.count(`select count(*) from service_record where value = 'd1'`); n != 1 {
		t.Errorf("%d rows of d1, want it kept: it was linked as the prune ran", n)
	}
}

// A landing that hears two silent records takes them by service, key and value.
// A prune takes them in that order too, whatever their ids, so neither holds
// what the other waits for.
func TestAPruneTakesRecordsInALandingsOrder(t *testing.T) {
	t.Parallel()
	for _, linked := range []bool{true, false} {
		t.Run(fmt.Sprintf("linked once %v", linked), func(t *testing.T) {
			t.Parallel()
			r := newStartRig(t)
			// The later value has the lower id, so id order is not value order.
			for _, v := range []string{"d9", "d1"} {
				_, err := r.conn.Exec(r.ctx, `insert into service_record (service_id, key_id, value, heard_at, was_linked)
					select $1, (select id from property_type where name = 'ucc-device-id'), $2, $3, $4`, r.ids["cloud"], v, r.hour(0), linked)
				r.must(err)
			}
			r.day(40)
			landing, err := r.conn.Begin(r.ctx)
			r.must(err)
			take := func(v string) {
				t.Helper()
				if _, err := landing.Exec(r.ctx, `select 1 from service_record where value = $1 for no key update`, v); err != nil {
					t.Fatalf("take %s as a landing does: %v", v, err)
				}
			}
			take("d1")
			done := make(chan error, 1)
			go func() {
				_, err := r.gw.PruneRecords(r.ctx, r.hour(10), 100)
				done <- err
			}()
			waitersReach(t, r.ctx, connectDSN(t, r.dsn), 1)
			take("d9")
			r.must(landing.Commit(r.ctx))
			r.must(<-done)
		})
	}
}
