package storage_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/delivery"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// ADR-2877 point 1: an observed value's observer is its source, and the
// property lane keys an observed series on it as the metric lane keys its
// series rows. Two endpoints observing one row (the owner's own value, the
// empty instance) on one owner are two series: each one's transition guard
// compares against its own latest, so neither's reading is written as a
// flip of the other's, and the owner-level read reduces across both
// perspectives, so a disagreeing observer is never hidden behind a newer
// agreeing one.
func TestTwoObserversOfOneRowAreTwoSeries(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	all := scope.Set{All: true}
	comp, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "panel-1"}, all, all, all, all, all)
	if err != nil {
		t.Fatalf("create component: %v", err)
	}
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "edge"}, all, all); err != nil {
		t.Fatalf("create outpost: %v", err)
	}
	conn := connectDSN(t, dsn)
	mustExec(t, conn, `insert into endpoint (name, transport, component, outpost_id, params) values
		('tcp', 'tcp', $1::uuid, (select user_id from outpost where name = 'edge'), '{"target":"10.0.0.1:23"}'::jsonb),
		('ssh', 'ssh', $1::uuid, (select user_id from outpost where name = 'edge'), '{"target":"10.0.0.1:22"}'::jsonb)`, comp.ID)
	if _, err := gw.SetProperty(ctx, "", "component", "panel-1", "video-input", "", json.RawMessage(`"hdmi1"`), all, all); err != nil {
		t.Fatalf("declare video-input: %v", err)
	}
	base := time.Now().UTC().Truncate(time.Microsecond).Add(-10 * time.Minute)
	// observe lands one reading of the owner's own value from the endpoint
	// ep, its observer named in source, through the ingest's guarded write.
	seq := 0
	observe := func(ep, value string, at time.Duration) {
		t.Helper()
		seq++
		if _, err := gw.LandBatch(ctx, storage.IngestBatch{
			BatchID: fmt.Sprintf("observe-%d", seq),
			Writer:  storage.OutpostWriter(comp.ID, ep),
			Properties: []storage.PropertySampleWrite{{
				OwnerKind: "component", OwnerID: comp.ID, Key: "video-input", Value: value, Source: ep, TS: base.Add(at),
			}},
		}); err != nil {
			t.Fatalf("observe %s from %s: %v", value, ep, err)
		}
	}
	rowsFrom := func() map[string]int {
		t.Helper()
		got, err := gw.ListPropertySeries(ctx, "component", "panel-1", "video-input", 0, 100)
		if err != nil {
			t.Fatalf("list the series: %v", err)
		}
		out := map[string]int{}
		for _, r := range got {
			if r.Provenance == "observed" {
				out[r.Source]++
			}
		}
		return out
	}

	observe("ssh", "hdmi2", time.Second)
	observe("tcp", "hdmi1", 2*time.Second)
	// The ssh endpoint disagrees with want and the tcp endpoint, newer, agrees:
	// the worst case is ssh's, which a series keyed without its observer
	// would have overwritten with tcp's newer row.
	// The two share the empty instance, so the observer the worst case
	// came from is named beside it (#2885).
	if r := reconOf(t, gw, "component", "panel-1", "video-input"); string(r.Is) != `"hdmi2"` || !r.Drift || r.IsInstance != "" || r.IsSource != "ssh" {
		t.Fatalf("two observers, one disagreeing: want is=hdmi2 from ssh at the empty instance and drift; got is=%s at %q from %q drift=%v", r.Is, r.IsInstance, r.IsSource, r.Drift)
	}
	// Each observer repeating its own value is no transition of its own
	// series, so nothing is written: the guard reads each source's latest.
	observe("ssh", "hdmi2", 3*time.Second)
	observe("tcp", "hdmi1", 4*time.Second)
	if got := rowsFrom(); got["ssh"] != 1 || got["tcp"] != 1 || len(got) != 2 {
		t.Fatalf("each observer repeating its value: want one row per source, got %v", got)
	}
	// So does one batch carrying both observers' unchanged values, the rows
	// landing in one statement.
	if _, err := gw.LandBatch(ctx, storage.IngestBatch{
		BatchID: "both-at-once",
		Writer:  storage.PushWriter(),
		Properties: []storage.PropertySampleWrite{
			{OwnerKind: "component", OwnerID: comp.ID, Key: "video-input", Value: "hdmi2", Source: "ssh", TS: base.Add(4500 * time.Millisecond)},
			{OwnerKind: "component", OwnerID: comp.ID, Key: "video-input", Value: "hdmi1", Source: "tcp", TS: base.Add(4500 * time.Millisecond)},
		},
	}); err != nil {
		t.Fatalf("land both observers at once: %v", err)
	}
	if got := rowsFrom(); got["ssh"] != 1 || got["tcp"] != 1 || len(got) != 2 {
		t.Fatalf("both observers repeating in one batch: want one row per source, got %v", got)
	}
	// One batch where one observer repeats itself and the other changes: the
	// change lands and is counted stored, the repeat is coalesced, each row
	// judged on its own series.
	res, err := gw.LandBatch(ctx, storage.IngestBatch{
		BatchID: "one-of-two-changes",
		Writer:  storage.PushWriter(),
		Properties: []storage.PropertySampleWrite{
			{OwnerKind: "component", OwnerID: comp.ID, Key: "video-input", Value: "hdmi2", Source: "ssh", TS: base.Add(4600 * time.Millisecond)},
			{OwnerKind: "component", OwnerID: comp.ID, Key: "video-input", Value: "hdmi3", Source: "tcp", TS: base.Add(4600 * time.Millisecond)},
		},
	})
	if err != nil {
		t.Fatalf("land one change and one repeat: %v", err)
	}
	if s, c := res.Outcome.Count(delivery.Property, delivery.Stored), res.Outcome.Count(delivery.Property, delivery.Coalesced); s != 1 || c != 1 {
		t.Fatalf("one change and one repeat in one batch: want 1 stored and 1 coalesced, got %d stored and %d coalesced", s, c)
	}
	if got := rowsFrom(); got["ssh"] != 1 || got["tcp"] != 2 {
		t.Fatalf("one change and one repeat in one batch: want ssh 1 row and tcp 2, got %v", got)
	}
	// Both observers come round to want: no drift.
	observe("tcp", "hdmi1", 5*time.Second)
	observe("ssh", "hdmi1", 5*time.Second)
	if r := reconOf(t, gw, "component", "panel-1", "video-input"); string(r.Is) != `"hdmi1"` || r.Drift {
		t.Fatalf("both observers agreeing: want is=hdmi1 and no drift; got is=%s drift=%v", r.Is, r.Drift)
	}
}

// #2885 (ADR-2877 points 2 and 6): with plain values at the empty instance,
// an instance naming a transport is an endpoint's own value only on a probe
// key, so on any other key no owner-level read counts it, whatever endpoints
// the owner has (a probe key's stays live while its endpoint is, which the
// reachability reads hold). And a read
// naming one instance (LatestProperty, PropertyTransitions) reads that
// instance's live observers: a retired observer's newer reading never stands
// in for a live one's.
func TestAnInstanceNamingAnEndpointIsAProbeKeysOnly(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	all := scope.Set{All: true}
	comp, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "panel-2"}, all, all, all, all, all)
	if err != nil {
		t.Fatalf("create component: %v", err)
	}
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "edge"}, all, all); err != nil {
		t.Fatalf("create outpost: %v", err)
	}
	conn := connectDSN(t, dsn)
	mustExec(t, conn, `insert into endpoint (name, transport, component, outpost_id, params) values
		('tcp', 'tcp', $1::uuid, (select user_id from outpost where name = 'edge'), '{"target":"10.0.0.1:23"}'::jsonb)`, comp.ID)
	base := time.Now().UTC().Truncate(time.Microsecond).Add(-10 * time.Minute)
	seq := 0
	land := func(key, instance, source, value string) {
		t.Helper()
		seq++
		if _, err := gw.LandBatch(ctx, storage.IngestBatch{BatchID: fmt.Sprintf("land-%d", seq), Writer: storage.OutpostWriter(comp.ID, "tcp"),
			Properties: []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: comp.ID, Key: key, Instance: instance,
				Value: value, Source: source, TS: base.Add(time.Duration(seq) * time.Second)}}}); err != nil {
			t.Fatalf("land %s[%s] from %s: %v", key, instance, source, err)
		}
	}
	// A value at an instance naming the tcp endpoint, the owner holding tcp:
	// not the owner's value of the key, so the owner-level read has none.
	land("video-input", "tcp", "tcp", "hdmi2")
	for _, p := range mustResolveOwner(t, gw, "component", "panel-2", all) {
		if p.PropertyTypeName == "video-input" {
			t.Errorf("a non-probe key at an endpoint-named instance: the owner reads %+v, want no value of the key", p)
		}
	}
	land("video-input", "", "tcp", "hdmi1")
	if r := reconOf(t, gw, "component", "panel-2", "video-input"); string(r.Is) != `"hdmi1"` {
		t.Errorf("the empty instance from tcp: is=%s, want hdmi1", r.Is)
	}
	// A retired observer (ssh, which the owner has no endpoint of) writes
	// the instance newer than tcp: the reads naming the instance read tcp.
	land("video-input", "", "ssh", "hdmi9")
	got, err := gw.LatestProperty(ctx, "panel-2", "video-input", "")
	if err != nil || got == nil || got.Value != "hdmi1" || got.Source != "tcp" {
		t.Errorf("latest of the empty instance with a retired observer newer: %+v (%v), want tcp's hdmi1", got, err)
	}
	flips, err := gw.PropertyTransitions(ctx, "panel-2", "video-input", "", 0)
	if err != nil || len(flips) != 1 || flips[0].Source != "tcp" {
		t.Errorf("transitions of the empty instance with a retired observer: %+v (%v), want tcp's one row", flips, err)
	}
}
