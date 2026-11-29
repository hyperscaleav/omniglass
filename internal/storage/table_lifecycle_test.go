package storage_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A table row's lifecycle (#2887, ADR-2877 point 4): live while the latest
// complete read of its table saw it, missing since the first complete read
// without it (its last observed time the read before), and ended after its
// table's expiry, by an operator, or when its driver stops reading the
// table. A read that failed, faulted or was capped changes no row and marks
// the table stale.

// tableRow is one table_instance row as the lifecycle leaves it.
type tableRow struct {
	lastObserved time.Time
	missingSince *time.Time
	endedAt      *time.Time
	endReason    *string
}

func (r *tableRig) row(t *testing.T, instance string) tableRow {
	t.Helper()
	var x tableRow
	if err := r.conn.QueryRow(r.ctx, `select ti.last_observed_at, ti.missing_since, ti.ended_at, ti.end_reason
		from table_instance ti join endpoint e on e.id = ti.endpoint_id
		where e.component = $1::uuid and ti.instance = $2`, r.comp, instance).Scan(&x.lastObserved, &x.missingSince, &x.endedAt, &x.endReason); err != nil {
		t.Fatalf("table row %s: %v", instance, err)
	}
	return x
}

// table is the rig's table_read row: its latest complete read and since
// when it is stale (nil when it is not).
func (r *tableRig) table(t *testing.T) (readAt time.Time, staleSince *time.Time) {
	t.Helper()
	if err := r.conn.QueryRow(r.ctx, `select tr.read_at, tr.stale_since from table_read tr
		join endpoint e on e.id = tr.endpoint_id where e.component = $1::uuid`, r.comp).Scan(&readAt, &staleSince); err != nil {
		t.Fatalf("table read: %v", err)
	}
	return readAt, staleSince
}

// failed lands what an outpost sends of a read that did not complete: the
// rows it read before a cap, if any, with no table read, and the
// collection-failed naming why.
func (r *tableRig) failed(t *testing.T, cause string, rows map[string]float64, order ...string) {
	t.Helper()
	r.seq++
	ts := r.base.Add(time.Duration(r.seq) * time.Minute)
	w := storage.OutpostWriter(r.comp, "http")
	w.Outpost = r.outpost
	g := storage.IngestGroup{TaskID: r.task, Writer: w, Events: []storage.EventWrite{{OwnerKind: "component", OwnerID: r.comp,
		Key: "collection-failed", Instance: "http", Origin: "caught", Message: cause, Source: "http", TS: ts}}}
	for _, in := range order {
		g.Metrics = append(g.Metrics, storage.MetricSampleWrite{OwnerKind: "component", OwnerID: r.comp, Key: "fan-speed",
			Instance: in, Source: "http", Value: rows[in], TS: ts})
	}
	res, err := r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: fmt.Sprintf("table-%d", r.seq), Groups: []storage.IngestGroup{g}})
	if err != nil || !res.Landed || len(res.Refused) != 0 {
		t.Fatalf("land failed read %d: %+v %v", r.seq, res, err)
	}
}

func TestARowAbsentFromACompleteReadIsMissingSinceThatRead(t *testing.T) {
	t.Parallel()
	r := newTableRig(t)
	r.read(t, map[string]float64{"f1": 1200, "f2": 1400}, "f1", "f2")
	first, _ := r.table(t)

	r.read(t, map[string]float64{"f1": 1210}, "f1")
	second, stale := r.table(t)
	if stale != nil {
		t.Fatalf("a complete read leaves its table fresh, got stale since %v", stale)
	}
	f2 := r.row(t, "f2")
	if f2.missingSince == nil || !f2.missingSince.Equal(second) {
		t.Fatalf("f2 absent from the read at %v: want missing since then, got %+v", second, f2)
	}
	if !f2.lastObserved.Equal(first) {
		t.Fatalf("f2's last observed time is the read before (%v), got %v", first, f2.lastObserved)
	}
	if f1 := r.row(t, "f1"); f1.missingSince != nil || !f1.lastObserved.Equal(second) {
		t.Fatalf("f1, in the read: want live, last observed at %v, got %+v", second, f1)
	}

	// A second read without it keeps the time it went missing.
	r.read(t, map[string]float64{"f1": 1220}, "f1")
	if again := r.row(t, "f2"); again.missingSince == nil || !again.missingSince.Equal(second) {
		t.Fatalf("f2 still absent: want missing since %v still, got %+v", second, again)
	}

	// It returns: live again, the same row.
	r.read(t, map[string]float64{"f1": 1230, "f2": 1500}, "f1", "f2")
	back, _ := r.table(t)
	if f2 := r.row(t, "f2"); f2.missingSince != nil || !f2.lastObserved.Equal(back) {
		t.Fatalf("f2 back in the read: want live, got %+v", f2)
	}
}

func TestACappedOrFailedReadChangesNoRowAndMarksTheTableStale(t *testing.T) {
	t.Parallel()
	r := newTableRig(t)
	r.read(t, map[string]float64{"f1": 1200, "f2": 1400}, "f1", "f2")
	readAt, _ := r.table(t)

	// A capped read: the rows before the cap land, no table read is made.
	r.failed(t, "the read passed its cap", map[string]float64{"f1": 1210}, "f1")
	if at, stale := r.table(t); !at.Equal(readAt) || stale == nil {
		t.Fatalf("a capped read: want the table's read unchanged at %v and the table stale, got %v stale since %v", readAt, at, stale)
	}
	_, firstStale := r.table(t)
	for _, in := range []string{"f1", "f2"} {
		if x := r.row(t, in); x.missingSince != nil || !x.lastObserved.Equal(readAt) {
			t.Fatalf("a capped read changes no row: %s %+v", in, x)
		}
	}
	if m := r.fanSpeed(t); m.InstanceCount != 2 {
		t.Fatalf("a capped read: want both rows still live, got %+v", m)
	}

	// A failed fetch lands nothing but the fault: still stale since the first.
	r.failed(t, "connection refused", nil)
	if _, stale := r.table(t); stale == nil || !stale.Equal(*firstStale) {
		t.Fatalf("a second failed read: want stale since the first (%v), got %v", firstStale, stale)
	}

	// The next complete read is the table's word again, and fresh.
	r.read(t, map[string]float64{"f1": 1220}, "f1")
	if _, stale := r.table(t); stale != nil {
		t.Fatalf("a complete read after a failed one: want the table fresh, got stale since %v", stale)
	}
	if x := r.row(t, "f2"); x.missingSince == nil {
		t.Fatalf("f2 absent from the complete read: want missing, got %+v", x)
	}
}
