package storage_test

import (
	"slices"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A service's events move to another component when its record's link is
// corrected (#3820). A link between two of them names where they are now, and
// never where they were.
func TestALinkFollowsEventsThatMoveToAnotherComponent(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	all := scope.Set{All: true}
	for _, n := range []string{"test-firmware-changed", "test-button-pressed"} {
		_, err := r.gw.CreateEventType(r.ctx, "", storage.EventTypeSpec{Name: n})
		r.must(err)
	}
	_, err := r.gw.CreateCorrelationRule(r.ctx, "", storage.CorrelationRuleSpec{Name: "press-after-firmware", TimeLimit: 10 * time.Minute, Type: storage.CorrelationRelatedTo,
		Event: []storage.CorrelationEvent{{EventType: "test-button-pressed"}}, Related: []storage.CorrelationRelated{{CorrelationEvent: storage.CorrelationEvent{EventType: "test-firmware-changed"}}}}, all, all)
	r.must(err)
	on := true
	_, err = r.gw.UpdateCorrelationRule(r.ctx, "", "press-after-firmware", storage.CorrelationRulePatch{Enabled: &on}, storage.CorrelationInclude{Read: all}, all)
	r.must(err)

	r.sends("cloud", sent{"d1", "on", 1, r.hour(0)})
	ref := &storage.RecordRef{IdentityKey: storage.IdentityKey{Key: "ucc-device-id", Value: "d1"}, ID: r.record("d1")}
	at := time.Now().UTC().Add(-time.Minute)
	event := func(typ, message string) storage.EventWrite {
		return storage.EventWrite{OwnerKind: "record", OwnerID: ref.ID, Key: typ, Message: message, Source: "cloud/https", TS: at, Record: ref}
	}
	f := storage.FannedRows{Writer: storage.FanoutWriter(r.ids["cloud"]), Events: []storage.EventWrite{event("test-firmware-changed", "firmware"), event("test-button-pressed", "press")}}
	_, err = r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: r.next(), Writer: storage.PushWriter(), Fanned: &f,
		Unmatched: []storage.UnmatchedRecordWrite{{ManagedByID: r.ids["cloud"], Key: "ucc-device-id", Value: "d1", Count: 2, FirstAt: at, LastAt: at}}})
	r.must(err)
	give := func(component string) {
		t.Helper()
		_, err := r.conn.Exec(r.ctx, `update service_record set proposed_since = array[$1::timestamptz], candidate_ids = array[$2::uuid], outcome = 'matched', first_match = true`, at.Add(-time.Hour), r.ids[component])
		r.must(err)
		r.hand("d1", component)
		storage.ExportWaitRecordValues(r.gw)
	}
	var press int64
	r.must(r.conn.QueryRow(r.ctx, `select id from event where message = 'press'`).Scan(&press))
	named := func(when string, components scope.Set, want ...string) {
		t.Helper()
		got, err := r.gw.ListRelated(r.ctx, nil, []int64{press}, components, scope.Set{})
		r.must(err)
		var names []string
		for _, e := range got.Events[press] {
			names = append(names, e.ComponentName)
		}
		if !slices.Equal(names, want) {
			t.Errorf("%s: the press names %v, want %v", when, names, want)
		}
	}

	give("codec-1")
	r.must(r.gw.LinkRelated(r.ctx))
	named("linked on codec-1", scope.Set{}, "codec-1")

	id := r.relationship("manages_relationship", "cloud", "d1")
	r.end("d1", "codec-1")
	r.must(r.gw.PurgeRelationship(r.ctx, "", id, allRelScopes()))
	storage.ExportWaitRecordValues(r.gw)
	named("on no component", scope.Set{})
	named("on no component, to who reads codec-1", scope.Set{IDs: []string{r.ids["codec-1"]}})

	give("codec-2")
	named("moved to codec-2", scope.Set{}, "codec-2")
	named("moved, to who reads codec-1", scope.Set{IDs: []string{r.ids["codec-1"]}}, "codec-2")
	named("moved, to who reads codec-2", scope.Set{IDs: []string{r.ids["codec-2"]}}, "codec-2")
	var held int
	r.must(r.conn.QueryRow(r.ctx, `select count(*) from related_candidate where component_id = $1`, r.ids["codec-1"]).Scan(&held))
	if held != 0 {
		t.Errorf("the pass still holds %d events on codec-1", held)
	}
}
