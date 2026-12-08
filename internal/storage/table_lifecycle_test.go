package storage_test

import (
	"fmt"
	"strings"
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
			"records": "fans", "row": "fan", "instance": {"jsonpath": "id"}, "expiry": "1h",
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

// faults is the collection-failed events the rig's component holds, newest
// first.
func (r *tableRig) faults(t *testing.T) []string {
	t.Helper()
	rows, err := r.conn.Query(r.ctx, `select ev.message from event ev join event_type et on et.id = ev.event_type_id
		where ev.component_id = $1::uuid and et.name = 'collection-failed' order by ev.id desc`, r.comp)
	if err != nil {
		t.Fatalf("faults: %v", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var m string
		if err := rows.Scan(&m); err != nil {
			t.Fatal(err)
		}
		out = append(out, m)
	}
	return out
}

func (r *tableRig) count(t *testing.T, sql string) int {
	t.Helper()
	var n int
	if err := r.conn.QueryRow(r.ctx, sql, r.comp).Scan(&n); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return n
}

// ADR-2877 point 7: a component holds at most 4,096 instances of a key,
// live and missing together. Past it a new instance is refused with a named
// fault, never silently dropped, and the instances it holds keep landing.
func TestTheInstanceCapRefusesThe4097thInstanceWithANamedFault(t *testing.T) {
	t.Parallel()
	r := newTableRig(t)
	rows := map[string]float64{}
	var order []string
	for i := 1; i <= storage.MaxInstancesPerKey+1; i++ {
		in := fmt.Sprintf("f%04d", i)
		rows[in], order = float64(i), append(order, in)
	}
	r.read(t, rows, order...)
	last := order[len(order)-1]
	if n := r.count(t, `select count(*) from table_instance ti join endpoint e on e.id = ti.endpoint_id where e.component = $1::uuid`); n != storage.MaxInstancesPerKey {
		t.Fatalf("a read of %d rows: want %d instances held, got %d", len(order), storage.MaxInstancesPerKey, n)
	}
	if n := r.count(t, `select count(*) from metric_series where owner_id = $1::uuid and instance = '`+last+`'`); n != 0 {
		t.Fatalf("the refused instance %s: want no series, got %d", last, n)
	}
	if m := r.fanSpeed(t); m.InstanceCount != storage.MaxInstancesPerKey {
		t.Fatalf("want %d live instances, got %d", storage.MaxInstancesPerKey, m.InstanceCount)
	}
	faults := r.faults(t)
	if len(faults) != 1 || !strings.Contains(faults[0], "max_instances") || !strings.Contains(faults[0], "4096") || !strings.Contains(faults[0], last) {
		t.Fatalf("the cap's fault: want one naming max_instances, the cap and %s, got %q", last, faults)
	}

	// The same read again: the held instances keep landing, the new one is
	// refused again, and the fault is not told twice.
	r.read(t, rows, order...)
	if n := r.count(t, `select count(*) from metric m join metric_series s on s.id = m.series_id where s.owner_id = $1::uuid and s.instance = 'f0001'`); n != 2 {
		t.Fatalf("a held instance past the cap: want both its samples, got %d", n)
	}
	if faults := r.faults(t); len(faults) != 1 {
		t.Fatalf("the same refusal again: want the one fault, got %d", len(faults))
	}

	// Missing instances count: a read of one new row while the 4,096 are
	// missing is refused too.
	r.read(t, map[string]float64{"g1": 1}, "g1")
	if n := r.count(t, `select count(*) from table_instance ti join endpoint e on e.id = ti.endpoint_id where e.component = $1::uuid and ti.instance = 'g1'`); n != 0 {
		t.Fatalf("a new row while 4,096 are missing: want it refused, got %d rows", n)
	}
	if faults := r.faults(t); len(faults) != 2 || !strings.Contains(faults[0], "g1") {
		t.Fatalf("a different refusal: want a second fault naming g1, got %q", faults)
	}

	// Once they end they stop counting, and the new row lands.
	r.ends(t, time.Now().Add(8*24*time.Hour))
	r.read(t, map[string]float64{"g1": 1}, "g1")
	if m := r.fanSpeed(t); m.InstanceCount != 1 || m.Instance != "g1" {
		t.Fatalf("the missing instances ended: want g1 live, got %+v", m)
	}
}

// ADR-2877 point 7: ended instances stop costing. Retention drops an ended
// instance's table row and its series rows once its samples are pruned (the
// lanes' own windows), and keeps a live instance's, whose newest rows the
// lanes' prune never takes.
func TestRetentionDropsAnEndedInstancesRowsAndKeepsALiveOnes(t *testing.T) {
	t.Parallel()
	r := newTableRig(t)
	w := storage.OutpostWriter(r.comp, "http")
	w.Outpost = r.outpost
	land := func(rows ...string) {
		r.seq++
		ts := r.base.Add(time.Duration(r.seq) * time.Minute)
		g := storage.IngestGroup{TaskID: r.task, Writer: w, TableRead: &storage.TableReadWrite{Instances: rows}}
		for _, in := range rows {
			g.Metrics = append(g.Metrics, storage.MetricSampleWrite{OwnerKind: "component", OwnerID: r.comp, Key: "fan-speed", Instance: in, Source: "http", Value: 1000, TS: ts})
			g.Properties = append(g.Properties, storage.PropertySampleWrite{OwnerKind: "component", OwnerID: r.comp, Key: "link-state", Instance: in, Source: "http", Value: "up", TS: ts})
		}
		if res, err := r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: fmt.Sprintf("ret-%d", r.seq), Groups: []storage.IngestGroup{g}}); err != nil || !res.Landed || len(res.Refused) != 0 {
			t.Fatalf("land: %+v %v", res, err)
		}
	}
	land("f1", "f2")
	land("f1")
	r.ends(t, time.Now().Add(8*24*time.Hour)) // f2 ends at its expiry
	held := func(in string) (rows, series, props int) {
		rows = r.count(t, `select count(*) from table_instance ti join endpoint e on e.id = ti.endpoint_id where e.component = $1::uuid and ti.instance = '`+in+`'`)
		series = r.count(t, `select count(*) from metric_series where owner_id = $1::uuid and instance = '`+in+`'`)
		props = r.count(t, `select count(*) from property where component_id = $1::uuid and instance = '`+in+`'`)
		return
	}
	before := time.Now().Add(30 * 24 * time.Hour)

	// f2's samples are still in their lane's window: nothing goes.
	if n, err := r.gw.PruneEndedInstances(r.ctx, before, 100); err != nil || n != 0 {
		t.Fatalf("an ended instance whose samples are kept: want nothing pruned, got %d (%v)", n, err)
	}
	if rows, series, props := held("f2"); rows != 1 || series != 1 || props == 0 {
		t.Fatalf("f2 before its samples are pruned: want its row, series and properties kept, got %d %d %d", rows, series, props)
	}

	// The metric lane's prune has taken f2's samples (here by hand, as the
	// lane's own window would): its rows go, f1's stay.
	if _, err := r.conn.Exec(r.ctx, `delete from metric where series_id in (select id from metric_series where owner_id = $1::uuid)`, r.comp); err != nil {
		t.Fatal(err)
	}
	// Its trend hours are kept for the trend window (two years by default)
	// and its blocks for ever; the prune waits on neither, and they go with
	// the series.
	if _, err := r.conn.Exec(r.ctx, `insert into metric_trend (series_id, hour, count, min, max, sum, first, last)
		select id, date_trunc('hour', now()), 1, 1000, 1000, 1000, 1000, 1000 from metric_series where owner_id = $1::uuid`, r.comp); err != nil {
		t.Fatal(err)
	}
	if n, err := r.gw.PruneEndedInstances(r.ctx, time.Now(), 100); err != nil || n != 0 {
		t.Fatalf("an instance ended after the cutoff: want nothing pruned, got %d (%v)", n, err)
	}
	if n, err := r.gw.PruneEndedInstances(r.ctx, before, 100); err != nil || n != 1 {
		t.Fatalf("f2 ended before the cutoff, its samples pruned: want it pruned, got %d (%v)", n, err)
	}
	if rows, series, props := held("f2"); rows != 0 || series != 0 || props != 0 {
		t.Fatalf("f2 pruned: want its row, series and properties gone, got %d %d %d", rows, series, props)
	}
	// Its properties' observed stamps go with them (#3091), f1's stay.
	stamps := func(in string) int {
		return r.count(t, `select count(*) from property_observed where component_id = $1::uuid and instance = '`+in+`'`)
	}
	if f2, f1 := stamps("f2"), stamps("f1"); f2 != 0 || f1 == 0 {
		t.Fatalf("observed stamps after the prune: f2 %d, f1 %d; want f2's gone and f1's kept", f2, f1)
	}
	if n := r.count(t, `select count(*) from metric_trend tr join metric_series s on s.id = tr.series_id where s.owner_id = $1::uuid`); n != 1 {
		t.Fatalf("f2's trend hour goes with its series, f1's stays: want 1 left, got %d", n)
	}
	if rows, series, props := held("f1"); rows != 1 || series != 1 || props == 0 {
		t.Fatalf("f1, live: want its row, series and properties kept, got %d %d %d", rows, series, props)
	}

	// f2 returns after it was pruned: a new row and series, live.
	land("f1", "f2")
	if m := r.fanSpeed(t); m.InstanceCount != 2 {
		t.Fatalf("f2 back after its prune: want two live instances, got %+v", m)
	}
}

// A released firing parks a due mark on its series (#3249), and retention
// drops the mark with the series it marks: a driver whose instance ids rotate
// would otherwise leave one mark behind for each ended instance that fired.
func TestRetentionDropsTheParkedDueMarksOfAnEndedInstance(t *testing.T) {
	t.Parallel()
	r := newTableRig(t)
	r.hot(t)
	r.read(t, map[string]float64{"f1": 1200, "f2": 1400}, "f1", "f2")
	if !r.firing(t, "f2") {
		t.Fatal("f2 at 1400: want the rule firing")
	}
	r.read(t, map[string]float64{"f1": 1200}, "f1")
	if n := r.ends(t, time.Now().Add(8*24*time.Hour)); n.Released != 1 {
		t.Fatalf("eight days on: want f2's rule released, got %+v", n)
	}
	parked := func(in string) int {
		return r.count(t, `select count(*) from component_event_due where component_id = $1::uuid and instance = '`+in+`'`)
	}
	if n := parked("f2"); n != 1 {
		t.Fatalf("f2 released: want its series' mark parked, got %d marks", n)
	}
	if _, err := r.conn.Exec(r.ctx, `delete from metric where series_id in (select id from metric_series where owner_id = $1::uuid)`, r.comp); err != nil {
		t.Fatal(err)
	}
	if n, err := r.gw.PruneEndedInstances(r.ctx, time.Now().Add(30*24*time.Hour), 100); err != nil || n != 1 {
		t.Fatalf("f2 ended, its samples pruned: want it pruned, got %d (%v)", n, err)
	}
	if n := parked("f2"); n != 0 {
		t.Fatalf("f2 pruned: want its parked mark gone with its series, got %d marks", n)
	}
}

// A complete read and a later failed one in one batch (a spooled tick of
// two runs): the complete read is the table's word, and the failure after
// it marks the table stale; it does not erase the read.
func TestAFailedReadAfterACompleteOneInOneBatchKeepsTheRead(t *testing.T) {
	t.Parallel()
	r := newTableRig(t)
	r.read(t, map[string]float64{"f1": 1200}, "f1")
	w := storage.OutpostWriter(r.comp, "http")
	w.Outpost = r.outpost
	complete := storage.IngestGroup{TaskID: r.task, Writer: w, TableRead: &storage.TableReadWrite{Instances: []string{"f2"}},
		Metrics: []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.comp, Key: "fan-speed", Instance: "f2", Source: "http", Value: 1400, TS: r.base}}}
	failed := storage.IngestGroup{TaskID: r.task, Writer: w, Events: []storage.EventWrite{{OwnerKind: "component", OwnerID: r.comp,
		Key: "collection-failed", Instance: "http", Origin: "caught", Message: "timed out", Source: "http", TS: r.base}}}
	if res, err := r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: "complete-then-failed", Groups: []storage.IngestGroup{complete, failed}}); err != nil || !res.Landed {
		t.Fatalf("land: %+v %v", res, err)
	}
	if m := r.fanSpeed(t); m.InstanceCount != 1 || m.Instance != "f2" {
		t.Fatalf("the complete read saw f2 alone: want f2 live, got %+v", m)
	}
	if x := r.row(t, "f1"); x.missingSince == nil {
		t.Fatalf("f1, absent from the complete read: want missing, got %+v", x)
	}
	if _, stale := r.table(t); stale == nil {
		t.Fatal("the failed read after it: want the table stale")
	}
}

// The cap holds across the groups of one batch: rows an earlier group
// admitted count before the next group's rows are judged, though neither
// has landed yet.
func TestTheInstanceCapHoldsAcrossTheGroupsOfOneBatch(t *testing.T) {
	t.Parallel()
	r := newTableRig(t)
	w := storage.OutpostWriter(r.comp, "http")
	w.Outpost = r.outpost
	group := func(prefix string, n int) storage.IngestGroup {
		g := storage.IngestGroup{TaskID: r.task, Writer: w, TableRead: &storage.TableReadWrite{}}
		for i := 0; i < n; i++ {
			in := fmt.Sprintf("%s%04d", prefix, i)
			g.TableRead.Instances = append(g.TableRead.Instances, in)
			g.Metrics = append(g.Metrics, storage.MetricSampleWrite{OwnerKind: "component", OwnerID: r.comp, Key: "fan-speed", Instance: in, Source: "http", Value: 1, TS: r.base})
		}
		return g
	}
	if res, err := r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: "two-big-reads", Groups: []storage.IngestGroup{group("a", 3000), group("b", 3000)}}); err != nil || !res.Landed {
		t.Fatalf("land: %+v %v", res, err)
	}
	if n := r.count(t, `select count(*) from metric_series where owner_id = $1::uuid`); n != storage.MaxInstancesPerKey {
		t.Fatalf("two reads of 3,000 new rows in one batch: want the cap's %d series, got %d", storage.MaxInstancesPerKey, n)
	}
}
