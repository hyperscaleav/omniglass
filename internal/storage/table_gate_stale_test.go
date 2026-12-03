package storage_test

import (
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A table on an endpoint its gate holds shut reads stale (#2908): the gate
// stops the read before it is attempted, so no failed read lands to mark the
// table, and the table's staleness is derived from the gate the outpost
// published. Its rows stay live (a missing row needs a complete read
// without it, ADR-2877 point 4) and the notice names when the gate closed.

// publishGate lands the endpoint-rejection an outpost publishes for the
// rig's endpoint.
func (r *tableRig) publishGate(t *testing.T, value string, at time.Time) {
	t.Helper()
	var ep string
	if err := r.conn.QueryRow(r.ctx, `select name from endpoint where component = $1::uuid`, r.comp).Scan(&ep); err != nil {
		t.Fatalf("the rig's endpoint: %v", err)
	}
	w := storage.OutpostWriter(r.comp, ep)
	w.Outpost = r.outpost
	if err := r.gw.InsertPropertySamples(r.ctx, w, []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.comp,
		Key: "endpoint-rejection", Instance: ep, Value: value, Source: ep, TS: at}}); err != nil {
		t.Fatalf("publish the gate %q: %v", value, err)
	}
}

// fanTable is the fan-speed key's read: its one table and its instances.
func (r *tableRig) fanTable(t *testing.T) storage.KeyInstances {
	t.Helper()
	keys, err := r.gw.ComponentInstances(r.ctx, "rack-t", "fan-speed", scope.Set{All: true})
	if err != nil {
		t.Fatalf("instances: %v", err)
	}
	for _, k := range keys {
		if k.Key == "fan-speed" {
			return k
		}
	}
	t.Fatalf("no fan-speed key in %+v", keys)
	return storage.KeyInstances{}
}

func TestATableOnAnEndpointItsGateHoldsShutReadsStaleAndItsRowsStayLive(t *testing.T) {
	t.Parallel()
	r := newTableRig(t)
	r.read(t, map[string]float64{"f1": 1200, "f2": 1400}, "f1", "f2")

	k := r.fanTable(t)
	if len(k.Tables) != 1 || k.Tables[0].StaleSince != nil {
		t.Fatalf("an open gate, a complete read: want a fresh table, got %+v", k.Tables)
	}

	// The probe read down twice and the gate closed after the table's read:
	// no read is attempted, so nothing lands on the table.
	readAt := k.Tables[0].ReadAt
	closed := readAt.Add(2 * time.Minute).UTC().Truncate(time.Second)
	r.publishGate(t, "unreachable "+closed.Format(time.RFC3339)+" probe", closed)
	k = r.fanTable(t)
	if len(k.Tables) != 1 || k.Tables[0].StaleSince == nil || !k.Tables[0].StaleSince.Equal(closed) {
		t.Fatalf("a table its gate holds shut: want stale since %v, got %+v", closed, k.Tables)
	}
	if !k.Tables[0].ReadAt.Equal(readAt) {
		t.Fatalf("the gate confirms nothing: want the table's read unchanged at %v, got %v", readAt, k.Tables[0].ReadAt)
	}
	if len(k.Instances) != 2 {
		t.Fatalf("rows are not missing for a read never attempted: want 2 instances, got %+v", k.Instances)
	}
	for _, in := range k.Instances {
		if in.Presence != storage.PresenceLive {
			t.Fatalf("a gated read leaves %s as it was: want live, got %s", in.Instance, in.Presence)
		}
	}

	// The probe reads up and the gate opens: the table is no longer held.
	reopened := closed.Add(time.Minute)
	r.publishGate(t, "none", reopened)
	if k = r.fanTable(t); k.Tables[0].StaleSince != nil {
		t.Fatalf("the gate opened: want the table fresh again, got stale since %v", k.Tables[0].StaleSince)
	}
}

// A stored stale (a read that failed) and a gate together: the table is stale
// since the earlier of the two.
func TestAGatedTableStaysStaleSinceTheFirstOfItsFailureAndItsGate(t *testing.T) {
	t.Parallel()
	r := newTableRig(t)
	r.read(t, map[string]float64{"f1": 1200}, "f1")
	r.failed(t, "timeout", nil)
	_, stored := r.table(t)
	if stored == nil {
		t.Fatal("the failed read: want the table stale")
	}
	later := stored.Add(time.Hour).UTC().Truncate(time.Second)
	r.publishGate(t, "unreachable "+later.Format(time.RFC3339)+" probe", later)
	k := r.fanTable(t)
	if k.Tables[0].StaleSince == nil || !k.Tables[0].StaleSince.Equal(*stored) {
		t.Fatalf("failed since %v, gated since %v: want stale since the first, got %v", stored, later, k.Tables[0].StaleSince)
	}
}
