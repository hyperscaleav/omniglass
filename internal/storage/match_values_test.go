package storage_test

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// What an unmatched record last said (#3760): the latest value of each metric
// and property it sent, with no history, read beside it on the service's
// unmatched list, and let go once it links.

// landValues lands one batch of record d1 on cloud: its serial number, and a
// latency and a software version to keep while it is unmatched.
func (r *matchRig) landValues(rtt, version string) {
	r.t.Helper()
	now := time.Now()
	b := storage.IngestBatch{BatchID: r.next(), Writer: storage.PushWriter(),
		Records: []storage.ServiceRecordWrite{{ServiceID: r.ids["cloud"], Key: "ucc-device-id", Value: "d1",
			Fields: map[string]string{"serial-number": "SN1"},
			Values: []storage.RecordValue{{Name: "icmp-rtt-avg", Metric: true, Value: rtt}, {Name: "software-version", Value: version}}}}}
	if r.link("cloud", "d1") == "" {
		b.Unmatched = []storage.UnmatchedRecordWrite{{ManagedByID: r.ids["cloud"], Key: "ucc-device-id", Value: "d1",
			Count: 2, FirstAt: now, LastAt: now, Keys: []string{"icmp-rtt-avg", "software-version"}}}
	}
	_, err := r.gw.LandBatch(r.ctx, b)
	r.must(err)
}

func (r *matchRig) keptValues() int {
	r.t.Helper()
	return r.count(`select count(*) from service_record_field where not compared`)
}

// An unmatched record keeps only the latest value of each metric and property
// it sent, and the fields its driver compares, read with their labels and units. Once it links, the values go: the
// component it links to holds them from then on.
func TestAnUnmatchedRecordKeepsItsLatestValues(t *testing.T) {
	t.Parallel()
	r := &matchRig{heardRig: newHeardRig(t)}
	r.product("platform", managingSpec)
	r.at("cloud", "platform", "")
	r.at("codec", "", "")
	r.landValues("12.5", "1.0")
	r.landValues("13", "1.1")
	got := r.unmatched("cloud", "d1", all, all).Values
	want := []storage.RecordReading{
		{Key: "icmp-rtt-avg", Label: readingLabel(got, "icmp-rtt-avg"), Kind: "metric", Value: "13", Unit: "ms"},
		{Key: "serial-number", Label: readingLabel(got, "serial-number"), Kind: "property", Value: "SN1"},
		{Key: "software-version", Label: readingLabel(got, "software-version"), Kind: "property", Value: "1.1"},
	}
	for i := range got {
		if age := time.Since(got[i].LastObservedAt); age < 0 || age > time.Minute {
			t.Errorf("%s last observed %v ago, want just now", got[i].Key, age)
		}
		got[i].LastObservedAt = time.Time{}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("values = %+v, want %+v", got, want)
	}
	for _, v := range got {
		if v.Label == "" {
			t.Errorf("%s has no label", v.Key)
		}
	}
	if n := r.keptValues(); n != 2 {
		t.Errorf("%d values kept, want 2 (the latest of each, no history)", n)
	}

	r.says("codec", "serial-number", "SN1")
	r.matchAndApprove()
	r.wantLink("once it matches", "cloud", "d1", "codec by proposal")
	if n := r.keptValues(); n != 0 {
		t.Errorf("%d values kept once it linked, want 0", n)
	}
	r.landValues("14", "1.2")
	if n := r.keptValues(); n != 0 {
		t.Errorf("%d values kept for a linked record, want 0", n)
	}
}

// Each kept value says when it was last observed. Hearing the same value again
// does not write it, until its time is a minute old: then it is refreshed,
// so a value a service keeps sending reads as current, and one it stopped
// sending reads as old.
func TestAnUnmatchedRecordsValueSaysWhenItWasLastObserved(t *testing.T) {
	t.Parallel()
	r := &matchRig{heardRig: newHeardRig(t)}
	r.product("platform", managingSpec)
	r.at("cloud", "platform", "")
	r.landValues("12.5", "1.0")
	observed := func() map[string]time.Time {
		m := map[string]time.Time{}
		for _, v := range r.unmatched("cloud", "d1", all, all).Values {
			m[v.Key] = v.LastObservedAt
		}
		return m
	}
	back := func(d string) {
		_, err := r.conn.Exec(r.ctx, `update service_record_field set said_at = now() - $1::interval where not compared`, d)
		r.must(err)
	}

	back("20 seconds")
	before := observed()
	r.landValues("12.5", "1.0")
	if got := observed(); !got["icmp-rtt-avg"].Equal(before["icmp-rtt-avg"]) {
		t.Errorf("a value heard again within a minute was rewritten: %v -> %v", before["icmp-rtt-avg"], got["icmp-rtt-avg"])
	}

	back("2 minutes")
	r.landValues("12.5", "1.0")
	for k, at := range observed() {
		if time.Since(at) > time.Minute {
			t.Errorf("%s still last observed %v ago after it was heard again", k, time.Since(at))
		}
	}
}

// A record that leaves the unmatched list by age takes its values with it.
func TestAnAgedRecordLetsGoOfItsValues(t *testing.T) {
	t.Parallel()
	r := &matchRig{heardRig: newHeardRig(t)}
	r.product("platform", managingSpec)
	r.at("cloud", "platform", "")
	r.landValues("12.5", "1.0")
	_, err := r.conn.Exec(r.ctx, `update unmatched_record set last_heard_at = now() - interval '8 days'`)
	r.must(err)
	// Another record's batch holds the service to its bound and age.
	r.hears("cloud", "ucc-device-id", "d2", "serial-number=SN2")
	if n := r.keptValues(); n != 0 {
		t.Errorf("%d values kept after the record aged out, want 0", n)
	}
}

func readingLabel(got []storage.RecordReading, key string) string {
	for _, v := range got {
		if v.Key == key {
			return v.Label
		}
	}
	return ""
}

// A record past the unmatched list that is not heard for the list's age goes,
// with its fields, so a big service's records do not grow forever. One heard
// again stays, and so does a linked one however long it is quiet.
func TestARecordNotHeardForTheAgeGoes(t *testing.T) {
	t.Parallel()
	r := &matchRig{heardRig: newHeardRig(t)}
	r.product("platform", managingSpec)
	r.at("cloud", "platform", "")
	r.at("codec", "", "")
	r.says("codec", "serial-number", "SN2")
	for _, rec := range []struct{ value, serial string }{{"d1", "SN1"}, {"d2", "SN2"}, {"d4", "SN4"}} {
		r.hears("cloud", "ucc-device-id", rec.value, "serial-number="+rec.serial)
	}
	r.matchAndApprove()
	r.wantLink("the linked one", "cloud", "d2", "codec by proposal")
	// d1 and d4 fell off the unmatched list for its bound, and nobody heard
	// any of the three for longer than the list keeps a record.
	_, err := r.conn.Exec(r.ctx, `delete from unmatched_record where value in ('d1', 'd4')`)
	r.must(err)
	_, err = r.conn.Exec(r.ctx, `update service_record set heard_at = now() - $1::interval - interval '1 hour'`, storage.UnmatchedMaxAge.String())
	r.must(err)
	// d4 is heard again, and another record's batch runs the age pass.
	r.hears("cloud", "ucc-device-id", "d4", "serial-number=SN4")
	r.hears("cloud", "ucc-device-id", "d3", "serial-number=SN3")
	kept := map[string]bool{}
	rows, err := r.conn.Query(r.ctx, `select value from service_record`)
	r.must(err)
	for rows.Next() {
		var v string
		r.must(rows.Scan(&v))
		kept[v] = true
	}
	r.must(rows.Err())
	if kept["d1"] || !kept["d2"] || !kept["d3"] || !kept["d4"] {
		t.Errorf("kept %v, want d2 (linked), d3 and d4 (heard), and not d1", kept)
	}
	if n := r.count(`select count(*) from service_record_field where value = 'd1'`); n != 0 {
		t.Errorf("d1 kept %d fields, want none", n)
	}
	// d4 was kept, not let go and made again: what the match found stays.
	r.wantFound("heard again", "cloud", "d4", storage.MatchNone, 0)
}

// One pass lets go of a bounded number of aged records, so it never holds a
// long lock; the next pass takes the rest.
func TestAgedRecordsGoInBatches(t *testing.T) {
	t.Parallel()
	r := &matchRig{heardRig: newHeardRig(t)}
	r.product("platform", managingSpec)
	r.at("cloud", "platform", "")
	aged := storage.ServiceRecordAgeBatch + 200
	_, err := r.conn.Exec(r.ctx, `insert into service_record (service_id, key_id, value, heard_at)
		select $1, (select id from property_type where name = 'ucc-device-id'), 'old-' || n, now() - $3::interval - interval '1 hour'
		from generate_series(1, $2::int) n`, r.ids["cloud"], aged, storage.UnmatchedMaxAge.String())
	r.must(err)
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	if n := r.count(`select count(*) from service_record where value like 'old-%'`); n != 200 {
		t.Errorf("after one pass %d aged records are left, want 200", n)
	}
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	if n := r.count(`select count(*) from service_record where value like 'old-%'`); n != 0 {
		t.Errorf("after two passes %d aged records are left, want none", n)
	}
}

// Two records that match one component are shared, and neither links. When
// one of them ages out, the other is looked at again and links: whether the
// one that went was on the unmatched list or past it.
func TestARecordLeftSharedLinksOnceTheOtherAgesOut(t *testing.T) {
	t.Parallel()
	for _, onList := range []bool{true, false} {
		r := &matchRig{heardRig: newHeardRig(t)}
		r.product("platform", managingSpec)
		r.at("cloud", "platform", "")
		r.at("codec", "", "")
		r.says("codec", "serial-number", "SN1")
		r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
		r.hears("cloud", "ucc-device-id", "d2", "serial-number=SN1")
		r.matchAndApprove()
		r.wantFound("both on one component", "cloud", "d1", storage.MatchShared, 1)
		// d2 is not heard again for longer than the list keeps a record.
		_, err := r.conn.Exec(r.ctx, `update service_record set heard_at = now() - $1::interval - interval '1 hour' where value = 'd2'`, storage.UnmatchedMaxAge.String())
		r.must(err)
		if onList {
			_, err = r.conn.Exec(r.ctx, `update unmatched_record set last_heard_at = now() - $1::interval - interval '1 hour' where value = 'd2'`, storage.UnmatchedMaxAge.String())
		} else {
			_, err = r.conn.Exec(r.ctx, `delete from unmatched_record where value = 'd2'`)
		}
		r.must(err)
		// d1 is heard again, saying what it said, and its batch lets d2 go.
		r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
		if n := r.count(`select count(*) from service_record where value = 'd2'`); n != 0 {
			t.Fatalf("on the list %v: d2 was kept", onList)
		}
		r.matchAndApprove()
		r.wantLink(fmt.Sprintf("on the list %v: once d2 is gone", onList), "cloud", "d1", "codec by proposal")
	}
}

// A record a person links by hand lets go of the values kept for a person to
// read, as one linked by approval does: the component holds them now, and a
// linked record is never aged out, so they would stay and read as latest if
// the link ended.
func TestALinkByHandLetsGoOfTheValuesKeptToRead(t *testing.T) {
	t.Parallel()
	r := &matchRig{heardRig: newHeardRig(t)}
	r.product("platform", managingSpec)
	r.at("cloud", "platform", "")
	r.at("codec", "", "")
	r.landValues("12.5", "1.0")
	if n := r.keptValues(); n != 2 {
		t.Fatalf("%d values kept before the link, want 2", n)
	}
	_, err := r.gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: "manages", Upstream: "cloud", DownstreamKind: "component",
		Downstream: "codec", Key: "ucc-device-id", Value: "d1"}, allRelScopes())
	r.must(err)
	if n := r.keptValues(); n != 0 {
		t.Errorf("%d values kept once linked by hand, want 0", n)
	}
	if n := r.count(`select count(*) from service_record_field where compared`); n == 0 {
		t.Error("the compared fields went too")
	}
}
