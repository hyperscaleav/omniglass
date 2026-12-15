package storage_test

import (
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// TestABatchJudgesEachSampleOfASeriesInOrder holds the metric lane's rule
// semantics across #1274's batched write: a batch that carries one series
// twice is judged sample by sample, in order, exactly as two batches would be.
// The rule fires on the first sample and clears on the second, so the batch
// leaves both events and no open alarm. A write that landed every row before
// judging any would find the second row newer than the first, skip the first
// as stale, and never fire.
func TestABatchJudgesEachSampleOfASeriesInOrder(t *testing.T) {
	t.Parallel()
	r := newTransitionRig(t)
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

	evs := r.events()
	if len(evs) != 2 || evs[0].key != "rule-fired" || evs[1].key != "rule-cleared" {
		got := make([]string, len(evs))
		for i, e := range evs {
			got[i] = e.key
		}
		t.Fatalf("one batch carrying 31 then 20 derived %v, want [rule-fired rule-cleared]", got)
	}
	if a := r.openAlarm(""); a != "" {
		t.Fatalf("an alarm is still open after the clearing sample: %s", a)
	}

	// The series is the resolved owner, not how the batch names it: a push
	// naming bar-1 once by name and once by id carries one series twice, and
	// is judged sample by sample just the same.
	barID := scalar(t, r.f.conn, `select id::text from component where name = 'bar-1'`)
	landed, err = landOf(r.f.gw.LandBatch(r.ctx, storage.IngestBatch{
		BatchID: "twice-one-series-two-names",
		Writer:  storage.PushWriter(),
		Metrics: []storage.MetricSampleWrite{
			{OwnerKind: "component", OwnerID: "bar-1", Key: "room-temperature", Value: 32, Source: "push", TS: ts.Add(2 * time.Second)},
			{OwnerKind: "component", OwnerID: barID, Key: "room-temperature", Value: 21, Source: "push", TS: ts.Add(3 * time.Second)},
		},
	}))
	if err != nil || !landed {
		t.Fatalf("land by name then id: landed=%v err=%v", landed, err)
	}
	if evs := r.events(); len(evs) != 4 || evs[2].key != "rule-fired" || evs[3].key != "rule-cleared" {
		got := make([]string, len(evs))
		for i, e := range evs {
			got[i] = e.key
		}
		t.Fatalf("a batch naming one component by name then by id derived %v, want a second fire and clear", got)
	}
}

// An input that fires then clears inside one batch (the shape of a port down
// then up) writes its fire and its clear and
// leaves no alarm open, on a rule with no sustain: the pipeline evaluates each
// sample the landing carried, in order (#3309).
func TestABatchCarryingDownThenUpFiresAndClears(t *testing.T) {
	t.Parallel()
	r := newTransitionRig(t)
	if _, err := r.f.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{
		Name: "port-flap", SampleKey: "video-input", Severity: "high",
		Fire: criteria("eq", "hdmi1"), Clear: ptrCriteria(criteria("eq", "hdmi2")),
		FireEventType: "rule-fired", ClearEventType: "rule-cleared",
	}, r.f.all); err != nil {
		t.Fatal(err)
	}
	bindComponents(t, r.f.gw, "port-flap", "bar-1")
	r.name = "port-flap"
	ts := time.Now().UTC().Add(-time.Minute).Truncate(time.Millisecond)
	landed, err := landOf(r.f.gw.LandBatch(r.ctx, storage.IngestBatch{
		BatchID: "flap-one-batch",
		Writer:  storage.PushWriter(),
		Properties: []storage.PropertySampleWrite{
			{OwnerKind: "component", OwnerID: "bar-1", Key: "video-input", Instance: "tcp", Value: "hdmi1", Source: "push", TS: ts},
			{OwnerKind: "component", OwnerID: "bar-1", Key: "video-input", Instance: "tcp", Value: "hdmi2", Source: "push", TS: ts.Add(time.Second)},
		},
	}))
	if err != nil || !landed {
		t.Fatalf("land: landed=%v err=%v", landed, err)
	}
	evs := r.events()
	if len(evs) != 2 || evs[0].key != "rule-fired" || evs[1].key != "rule-cleared" {
		got := make([]string, len(evs))
		for i, e := range evs {
			got[i] = e.key
		}
		t.Fatalf("one batch carrying down then up derived %v, want [rule-fired rule-cleared]", got)
	}
	if a := r.openAlarm("tcp"); a != "" {
		t.Fatalf("an alarm is still open after the up sample: %s", a)
	}
}
