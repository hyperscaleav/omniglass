package storage_test

import (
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
		b.Unmatched = []storage.UnmatchedRecordWrite{{ObservedByID: r.ids["cloud"], Key: "ucc-device-id", Value: "d1",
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
// it sent, read with its label and unit. Once it links, the values go: the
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
		{Key: "software-version", Label: readingLabel(got, "software-version"), Kind: "property", Value: "1.1"},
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
	r.match()
	r.wantLink("once it matches", "cloud", "d1", "codec by match")
	if n := r.keptValues(); n != 0 {
		t.Errorf("%d values kept once it linked, want 0", n)
	}
	r.landValues("14", "1.2")
	if n := r.keptValues(); n != 0 {
		t.Errorf("%d values kept for a linked record, want 0", n)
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
