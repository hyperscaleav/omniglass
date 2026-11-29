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

// ends runs the expiry sweep as of now and fails on an error.
func (r *tableRig) ends(t *testing.T, now time.Time) storage.TableInstanceEnds {
	t.Helper()
	n, err := r.gw.EndTableInstances(r.ctx, now)
	if err != nil {
		t.Fatalf("end table instances as of %v: %v", now, err)
	}
	return n
}

func TestAMissingRowEndsAtItsTablesExpiryAndAReturningRowResumesItsSeries(t *testing.T) {
	t.Parallel()
	r := newTableRig(t)
	r.read(t, map[string]float64{"f1": 1200, "f2": 1400}, "f1", "f2")
	r.read(t, map[string]float64{"f1": 1210}, "f1")
	f2 := r.row(t, "f2")
	now := time.Now()

	// Six days on, inside the 7 day default: nothing ends.
	if n := r.ends(t, now.Add(6*24*time.Hour)); n.Expired != 0 {
		t.Fatalf("six days after f2 was last observed: want nothing ended, got %+v", n)
	}
	if x := r.row(t, "f2"); x.endedAt != nil {
		t.Fatalf("f2 inside its expiry: want missing, got %+v", x)
	}

	// Eight days on: f2 ended at its expiry, f1 (live) untouched.
	if n := r.ends(t, now.Add(8*24*time.Hour)); n.Expired != 1 {
		t.Fatalf("eight days on: want f2 alone ended, got %+v", n)
	}
	x := r.row(t, "f2")
	if x.endedAt == nil || x.endReason == nil || *x.endReason != "expired" || !x.endedAt.Equal(f2.lastObserved.Add(7*24*time.Hour)) {
		t.Fatalf("f2 past its expiry: want ended expired at %v, got %+v", f2.lastObserved.Add(7*24*time.Hour), x)
	}
	if x := r.row(t, "f1"); x.endedAt != nil || x.missingSince != nil {
		t.Fatalf("f1, live: want untouched, got %+v", x)
	}
	if m := r.fanSpeed(t); m.InstanceCount != 1 || m.Instance != "f1" {
		t.Fatalf("f2 ended: want f1 alone live, got %+v", m)
	}

	// f2 returns after it ended: live again on the series it had.
	r.read(t, map[string]float64{"f1": 1220, "f2": 1600}, "f1", "f2")
	if x := r.row(t, "f2"); x.endedAt != nil || x.endReason != nil || x.missingSince != nil {
		t.Fatalf("f2 back after it ended: want live, got %+v", x)
	}
	if m := r.fanSpeed(t); m.InstanceCount != 2 {
		t.Fatalf("f2 back: want two live instances, got %+v", m)
	}
	var series, samples int
	if err := r.conn.QueryRow(r.ctx, `select count(distinct s.id), count(m.*) from metric_series s join metric m on m.series_id = s.id
		where s.owner_id = $1::uuid and s.instance = 'f2'`, r.comp).Scan(&series, &samples); err != nil || series != 1 || samples != 2 {
		t.Fatalf("f2's series: %d series holding %d samples (%v), want the one series it resumed, holding both", series, samples, err)
	}
}

func TestATableDeclaresItsOwnExpiry(t *testing.T) {
	t.Parallel()
	r := newTableRig(t)
	spec := []byte(`{"version": 1, "transport": "http",
		"inputs": [{"name": "host", "kind": "string", "required": true}],
		"polls": [{"name": "fans", "schedule": {"every": "30s"}, "request": {"path": "/fans"},
			"records": "fans", "instance": {"jsonpath": "id"}, "expiry": "1h",
			"emits": [{"name": "fan-speed", "extract": {"jsonpath": "rpm"}}]}]}`)
	if _, err := r.gw.UpdateDriver(r.ctx, "", r.drv.ID, storage.DriverPatch{Spec: spec}); err != nil {
		t.Fatalf("declare an expiry: %v", err)
	}
	r.read(t, map[string]float64{"f1": 1200, "f2": 1400}, "f1", "f2")
	r.read(t, map[string]float64{"f1": 1210}, "f1")
	if n := r.ends(t, time.Now().Add(30*time.Minute)); n.Expired != 0 {
		t.Fatalf("half an hour into a 1h expiry: want nothing ended, got %+v", n)
	}
	if n := r.ends(t, time.Now().Add(2*time.Hour)); n.Expired != 1 {
		t.Fatalf("two hours into a 1h expiry: want f2 ended, got %+v", n)
	}
}

func TestARowEndsWhenItsDriverStopsReadingTheTable(t *testing.T) {
	t.Parallel()
	r := newTableRig(t)
	r.read(t, map[string]float64{"f1": 1200, "f2": 1400}, "f1", "f2")
	r.read(t, map[string]float64{"f1": 1210}, "f1")
	plain := []byte(`{"version": 1, "transport": "http",
		"inputs": [{"name": "host", "kind": "string", "required": true}],
		"polls": [{"name": "fans", "schedule": {"every": "30s"}, "request": {"path": "/fans"},
			"emits": [{"name": "fan-speed", "extract": {"jsonpath": "rpm"}}]}]}`)
	if _, err := r.gw.UpdateDriver(r.ctx, "", r.drv.ID, storage.DriverPatch{Spec: plain}); err != nil {
		t.Fatalf("read no table: %v", err)
	}
	now := time.Now()
	if n := r.ends(t, now); n.TableGone != 2 {
		t.Fatalf("a poll that reads no table: want both its rows ended, got %+v", n)
	}
	for _, in := range []string{"f1", "f2"} {
		if x := r.row(t, in); x.endedAt == nil || x.endReason == nil || *x.endReason != "table_gone" {
			t.Fatalf("%s: want ended, its table gone, got %+v", in, x)
		}
	}
	if n := r.ends(t, now); n.TableGone != 0 || n.Expired != 0 {
		t.Fatalf("a second sweep: want nothing more ended, got %+v", n)
	}
}
