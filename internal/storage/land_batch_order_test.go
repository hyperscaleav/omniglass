package storage_test

import (
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// TestABatchCarryingASeriesTwiceIsJudgedByItsNewest holds the metric lane's
// rule semantics across the move off the ingest transaction (#3309): a batch
// that carries one series twice leaves one due mark, and the pipeline judges
// the series by its newest sample, as it would had the two landed in two
// batches before the pass ran. 31 then 20 fires nothing, since 20 is where the
// series stands; judging each sample in order was the ingest transaction's.
func TestABatchCarryingASeriesTwiceIsJudgedByItsNewest(t *testing.T) {
	t.Parallel()
	r := newEdgeRig(t)
	if _, err := r.f.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{
		Name: "hot-room", SampleKey: "room-temperature", Severity: "high",
		Fire: criteria("gt", 30), Clear: ptrCriteria(criteria("lt", 25)),
		FireEventType: "rule-fired", ClearEventType: "rule-cleared",
	}, r.f.all); err != nil {
		t.Fatal(err)
	}
	bindComponents(t, r.f.gw, "hot-room", "bar-1")
	r.name = "hot-room"

	ts := time.Now().UTC().Add(-time.Minute).Truncate(time.Millisecond)
	landed, err := landOf(r.f.gw.LandBatch(r.ctx, storage.IngestBatch{
		BatchID: "twice-one-series",
		Writer:  storage.PushWriter(),
		Metrics: []storage.MetricSampleWrite{
			{OwnerKind: "component", OwnerID: "bar-1", Key: "room-temperature", Value: 31, Source: "push", TS: ts},
			{OwnerKind: "component", OwnerID: "bar-1", Key: "room-temperature", Value: 20, Source: "push", TS: ts.Add(time.Second)},
		},
	}))
	if err != nil || !landed {
		t.Fatalf("land: landed=%v err=%v", landed, err)
	}

	if evs := r.events(); len(evs) != 0 {
		t.Fatalf("one batch carrying 31 then 20 derived %d events, want none: the series stands at 20", len(evs))
	}

	// The series is the resolved owner, not how the batch names it: a push
	// naming bar-1 once by name and once by id carries one series twice, and
	// is judged by its newest just the same.
	barID := scalar(t, r.f.conn, `select id::text from component where name = 'bar-1'`)
	landed, err = landOf(r.f.gw.LandBatch(r.ctx, storage.IngestBatch{
		BatchID: "twice-one-series-two-names",
		Writer:  storage.PushWriter(),
		Metrics: []storage.MetricSampleWrite{
			{OwnerKind: "component", OwnerID: "bar-1", Key: "room-temperature", Value: 21, Source: "push", TS: ts.Add(2 * time.Second)},
			{OwnerKind: "component", OwnerID: barID, Key: "room-temperature", Value: 32, Source: "push", TS: ts.Add(3 * time.Second)},
		},
	}))
	if err != nil || !landed {
		t.Fatalf("land by name then id: landed=%v err=%v", landed, err)
	}
	if evs := r.events(); len(evs) != 1 || evs[0].key != "rule-fired" {
		got := make([]string, len(evs))
		for i, e := range evs {
			got[i] = e.key
		}
		t.Fatalf("a batch naming one component by name then by id, 21 then 32, derived %v, want one fire", got)
	}
}
