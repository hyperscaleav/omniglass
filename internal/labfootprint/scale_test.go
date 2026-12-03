package labfootprint

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/hyperscaleav/omniglass/internal/closedloop"
	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/delivery"
	"github.com/hyperscaleav/omniglass/internal/lab"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// A percentile is the nearest rank: the smallest value at or above p percent
// of the sample, so it is always a value that was observed, never an
// interpolation between two.
func TestPercentile(t *testing.T) {
	ten := []float64{9, 1, 8, 2, 7, 3, 6, 4, 5, 10}
	for _, c := range []struct {
		p    float64
		want float64
	}{{50, 5}, {95, 10}, {10, 1}, {11, 2}, {100, 10}, {0, 1}} {
		if got := Percentile(ten, c.p); got != c.want {
			t.Errorf("p%v of 1..10 = %v, want %v", c.p, got, c.want)
		}
	}
	if got := Percentile([]float64{42}, 95); got != 42 {
		t.Errorf("p95 of one value = %v, want it", got)
	}
	if got := Percentile(nil, 50); got != 0 {
		t.Errorf("p50 of nothing = %v, want 0", got)
	}
	// The input is not reordered: a caller's series keeps its order.
	if ten[0] != 9 || ten[9] != 10 {
		t.Errorf("Percentile sorted its input: %v", ten)
	}
	hundred := make([]float64, 100)
	for i := range hundred {
		hundred[i] = float64(i + 1)
	}
	if got := Percentile(hundred, 95); got != 95 {
		t.Errorf("p95 of 1..100 = %v, want 95", got)
	}
}

func TestQuantilesOf(t *testing.T) {
	q := QuantilesOf([]float64{10, 20, 30, 40})
	if q.P50 != 20 || q.P95 != 40 || q.P99 != 40 || q.N != 4 {
		t.Fatalf("quantiles %+v, want p50 20, p95 40, p99 40 of 4", q)
	}
	// The p99 is the scaling target's figure (under 5 s): of 1..200 it is 198,
	// where the p95 is 190.
	twoHundred := make([]float64, 200)
	for i := range twoHundred {
		twoHundred[i] = float64(i + 1)
	}
	if q := QuantilesOf(twoHundred); q.P95 != 190 || q.P99 != 198 {
		t.Fatalf("quantiles of 1..200 %+v, want p95 190, p99 198", q)
	}
	ms := DurationQuantiles([]time.Duration{4 * time.Millisecond, 2 * time.Millisecond, 250 * time.Microsecond})
	if !near(ms.P50, 2) || !near(ms.P95, 4) || ms.N != 3 {
		t.Fatalf("duration quantiles %+v, want p50 2 ms, p95 4 ms", ms)
	}
	if got := QuantilesOf(nil); got != (Quantiles{}) {
		t.Fatalf("no values: %+v, want the zero value", got)
	}
}

// The lag query prints one number of seconds a line; a row with no commit
// time (a frozen one) prints an empty line and is left out.
func TestParseLagSeconds(t *testing.T) {
	got, err := ParseLagSeconds("0.250\n\n1.5\n -0.001\n")
	if err != nil {
		t.Fatal(err)
	}
	want := []float64{0.25, 1.5, -0.001}
	if len(got) != len(want) {
		t.Fatalf("lags %v, want %v", got, want)
	}
	for i := range want {
		if !near(got[i], want[i]) {
			t.Errorf("lag %d = %v, want %v", i, got[i], want[i])
		}
	}
	if _, err := ParseLagSeconds("0.25\nsoon\n"); err == nil || !strings.Contains(err.Error(), "soon") {
		t.Fatalf("a non-number: %v, want an error naming it", err)
	}
}

// A redelivery is the server saying it will see a batch again, or giving up
// on one after its deliveries ran out; other lines, lines of other facilities
// included, are not.
func TestCountRedeliveries(t *testing.T) {
	log := strings.Join([]string{
		`time=2026-11-08T10:00:00Z level=INFO msg="embedded nats-server listening" addr=0.0.0.0:4222`,
		`time=2026-11-08T10:00:01Z level=WARN msg="telemetry ack not confirmed, the batch will be redelivered and held by its receipt" subject=og.t.n1 error=timeout`,
		`time=2026-11-08T10:00:02Z level=WARN msg="telemetry message dropped after repeated failures" subject=og.t.n2 delivered=5`,
		`time=2026-11-08T10:00:03Z level=WARN msg="telemetry batch refused, dropped" subject=og.t.n3`,
		`{"level":"WARN","msg":"telemetry ack not confirmed, the batch will be redelivered and held by its receipt"}`,
		"",
	}, "\n")
	n, err := CountRedeliveries(strings.NewReader(log))
	if err != nil {
		t.Fatal(err)
	}
	if n.Unconfirmed != 2 || n.Abandoned != 1 || n.Total() != 3 {
		t.Fatalf("redeliveries %+v, want 2 unconfirmed acks and 1 abandoned (3 in all)", n)
	}
	if n, _ := CountRedeliveries(strings.NewReader("")); n.Total() != 0 {
		t.Fatalf("an empty log: %+v", n)
	}
}

func at(s int) time.Time { return time.Date(2026, 11, 8, 12, 0, s, 0, time.UTC) }

// The drain rate is the rows the retention pass removed over the time it took
// from the first reading that showed it working to the last, so the server's
// restart and the pass's compaction before its first delete are not counted
// as slow deleting; the time they cost is reported beside it.
func TestDrainOf(t *testing.T) {
	samples := []DrainSample{
		{At: at(0), Remaining: 100_000},
		{At: at(2), Remaining: 100_000},
		{At: at(4), Remaining: 100_000}, // still starting
		{At: at(6), Remaining: 70_000},  // the first delete is seen here
		{At: at(8), Remaining: 30_000},
		{At: at(10), Remaining: 0},
	}
	d := DrainOf(100_000, samples)
	if !d.Complete || d.Drained != 100_000 || d.Remaining != 0 {
		t.Fatalf("drain %+v, want all 100,000 drained", d)
	}
	// 100,000 rows from the reading before the first delete (4 s) to the last (10 s).
	if !near(d.Seconds, 6) || !near(d.RowsPerMinute, 1_000_000) {
		t.Fatalf("drain took %v s at %v a minute, want 6 s at 1,000,000", d.Seconds, d.RowsPerMinute)
	}
	if !near(d.StartSeconds, 4) || !near(d.TotalSeconds, 10) {
		t.Fatalf("start %v s, total %v s, want 4 and 10", d.StartSeconds, d.TotalSeconds)
	}
}

func TestDrainOfIncomplete(t *testing.T) {
	// A pass that is behind: the budget of one pass drained, the rest waits
	// for the next, a minute on.
	d := DrainOf(300_000, []DrainSample{
		{At: at(0), Remaining: 300_000},
		{At: at(30), Remaining: 100_000},
		{At: at(60), Remaining: 100_000},
	})
	if d.Complete || d.Drained != 200_000 || d.Remaining != 100_000 {
		t.Fatalf("drain %+v, want 200,000 drained and 100,000 left", d)
	}
	if !near(d.RowsPerMinute, 400_000) {
		t.Fatalf("rate %v, want 200,000 rows over the 30 s from the last reading before the first delete", d.RowsPerMinute)
	}
	// Nothing ever moved: no rate, and the table says so rather than 0 a minute.
	none := DrainOf(1000, []DrainSample{{At: at(0), Remaining: 1000}, {At: at(10), Remaining: 1000}})
	if none.Drained != 0 || none.RowsPerMinute != 0 || none.Complete {
		t.Fatalf("a drain that never started: %+v", none)
	}
	if got := DrainOf(1000, nil); got.Drained != 0 || got.Complete {
		t.Fatalf("no readings: %+v", got)
	}
}

func scaleWindowFixture() (DBCounters, DBCounters, map[string]Usage, map[string]Usage) {
	t0 := at(0)
	t1 := t0.Add(10 * time.Minute)
	db0 := DBCounters{At: t0, MetricRows: 1000, PropertyRows: 50, MetricBytes: 1 << 20, PropertyBytes: 1 << 10,
		DatabaseBytes: 100 << 20, ReceiptBytes: 1 << 20, WALBytes: 10 << 20, ReceiptsInserted: 500}
	db1 := DBCounters{At: t1, MetricRows: 1000 + 27_330, PropertyRows: 50 + 150, MetricBytes: 1<<20 + 10<<20, PropertyBytes: 1<<10 + 100<<10,
		DatabaseBytes: 100<<20 + 12<<20, ReceiptBytes: 1<<20 + 1<<20, WALBytes: 10<<20 + 30<<20, ReceiptsInserted: 500 + 600}
	use0 := map[string]Usage{
		"server":  {At: t0, CPUNanos: 0, Anon: 10 << 20},
		"db":      {At: t0, CPUNanos: 0, Anon: 10 << 20},
		"edge-hq": {At: t0, CPUNanos: 0, Anon: 10 << 20},
	}
	use1 := map[string]Usage{
		"server":  {At: t1, CPUNanos: 60_000_000_000, Anon: 100 << 20, Shmem: 4 << 20},   // 100 millicores
		"db":      {At: t1, CPUNanos: 120_000_000_000, Anon: 200 << 20, Shmem: 56 << 20}, // 200 millicores
		"edge-hq": {At: t1, CPUNanos: 30_000_000_000, Anon: 50 << 20},                    // 50 millicores
	}
	return db0, db1, use0, use1
}

func TestScaleRunExtrapolates(t *testing.T) {
	db0, db1, use0, use1 := scaleWindowFixture()
	w, err := WindowOf(db0, db1, use0, use1)
	if err != nil {
		t.Fatal(err)
	}
	rep := SummarizeScale(ScaleRun{
		Build: "abc123", Scenario: "corporate", Systems: 100, Sites: 3, Components: 900, Tasks: 3000,
		Started: at(0), Warmup: time.Minute, Window: 10 * time.Minute, Measured: w,
		Lag: []float64{0.1, 0.2, 0.3, 0.4, 2.0}, Redeliveries: Redeliveries{Unconfirmed: 1},
		FleetView: []time.Duration{10 * time.Millisecond, 20 * time.Millisecond, 90 * time.Millisecond},
		Drain:     DrainOf(100, []DrainSample{{At: at(0), Remaining: 100}, {At: at(6), Remaining: 0}}),
	})
	if !near(rep.MetricRowsPerMinute, 2733) || !near(rep.PropertyRowsPerMinute, 15) {
		t.Errorf("rows a minute metric %v property %v, want 2733 and 15 (27,330 and 150 rows over 10 minutes)", rep.MetricRowsPerMinute, rep.PropertyRowsPerMinute)
	}
	// 10 MiB of metric table in 10 minutes is 1,440 MiB a day; the WAL's 30 MiB is 4,320.
	if !near(rep.MetricBytesPerDay, 10*144*(1<<20)) || !near(rep.WALBytesPerDay, 30*144*(1<<20)) {
		t.Errorf("a day: metric %v WAL %v, want %v and %v", rep.MetricBytesPerDay, rep.WALBytesPerDay, 1440*(1<<20), 4320*(1<<20))
	}
	if rep.MetricRowsPerDay != rep.MetricRowsPerMinute*1440 {
		t.Errorf("rows a day %v, want the minute's rate times 1,440", rep.MetricRowsPerDay)
	}
	names := []string{}
	for _, c := range rep.Containers {
		names = append(names, c.Name)
	}
	// Server and Postgres first, then the outposts by name, the total last.
	if got := strings.Join(names, ","); got != "server,db,edge-hq,total" {
		t.Errorf("containers listed %s, want server,db,edge-hq,total", got)
	}
	last := rep.Containers[len(rep.Containers)-1]
	if !near(last.Millicores, 350) || !near(last.WorkingSetMiB, 100+4+200+56+50) {
		t.Errorf("total %+v, want 350 millicores and 410 MiB", last)
	}
	if !near(rep.IngestLag.P50, 300) || !near(rep.IngestLag.P95, 2000) || !near(rep.IngestLag.P99, 2000) {
		t.Errorf("lag %+v, want p50 300 ms, p95 and p99 2000 ms (the lag is read in seconds, reported in milliseconds)", rep.IngestLag)
	}
	// 30 MiB of WAL for 27,480 samples is 1,144.7 bytes a sample.
	if !near(rep.WALBytesPerSample, float64(30<<20)/27_480) {
		t.Errorf("WAL a sample %v, want %v", rep.WALBytesPerSample, float64(30<<20)/27_480)
	}
	if rep.FleetView.P50 != 20 || rep.FleetView.P95 != 90 {
		t.Errorf("fleet view %+v, want p50 20 ms, p95 90 ms", rep.FleetView)
	}
	if rep.WindowS != 600 || rep.WarmupS != 60 {
		t.Errorf("window %d s warm-up %d s, want 600 and 60", rep.WindowS, rep.WarmupS)
	}
}

// The table carries every row the harness promises, and the JSON the same
// figures so two runs can be compared.
func TestScaleReportTableAndJSON(t *testing.T) {
	db0, db1, use0, use1 := scaleWindowFixture()
	w, _ := WindowOf(db0, db1, use0, use1)
	rep := SummarizeScale(ScaleRun{
		Build: "abc123", Scenario: "corporate", Systems: 100, Sites: 3, Components: 900, Tasks: 3000,
		Started: at(0), Window: 10 * time.Minute, Measured: w,
		Lag: []float64{0.5}, FleetView: []time.Duration{time.Millisecond},
		Lane:  LaneOf([]LaneSample{{At: at(30), Batches: 100, Busy: 10 * time.Second}, {At: at(90), Batches: 160, Busy: 25 * time.Second}}, at(0), at(600)),
		Drain: DrainOf(100, []DrainSample{{At: at(0), Remaining: 100}, {At: at(6), Remaining: 0}}),
	})
	table := rep.Table()
	for _, row := range []string{
		"metric rows a minute", "property rows a minute", "metric table a day", "WAL a day", "WAL a sample",
		"server cpu", "db cpu", "edge-hq cpu", "total cpu", "server memory", "edge-hq memory",
		"batches landed", "samples landed", "samples per batch", "batches a second",
		"ingest lag p50", "ingest lag p95", "ingest lag p99", "consumer redeliveries", "consumer lane busy",
		"fleet view p50", "fleet view p95", "retention drain",
	} {
		if !strings.Contains(table, row) {
			t.Errorf("the table has no %q row:\n%s", row, table)
		}
	}
	if !strings.Contains(table, "2,733") {
		t.Errorf("the table does not print the metric rate with separators:\n%s", table)
	}
	b, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	// 600 receipts carried 27,480 rows over 600 s: 45.8 samples a batch, 1 batch a second.
	// The lane: 60 batches took 15 s of a 60 s span, 25 % busy at 250 ms a batch.
	for _, key := range []string{`"batches_landed":600`, `"samples_landed":27480`, `"samples_per_batch":45.8`, `"batches_per_second":1`,
		`"wal_bytes_per_sample":1144.73`, `"p99":500`, `"consumer_lane":{"measured":true,"lanes":1,"batches":60,"busy_fraction":0.25,"service_ms":250,"span_seconds":60}`} {
		if !strings.Contains(string(b), key) {
			t.Errorf("the JSON has no %s:\n%s", key, b)
		}
	}
	if !strings.Contains(table, "600") || !strings.Contains(table, "45.8") {
		t.Errorf("the table does not print the batch figures:\n%s", table)
	}
	if !strings.Contains(table, "25.0 %   (250.0 ms a batch, 60 batches over 60 s)") {
		t.Errorf("the table does not print the lane's busy fraction with its service time:\n%s", table)
	}
	if !strings.Contains(table, "1,145 B") {
		t.Errorf("the table does not print the WAL a sample:\n%s", table)
	}
	var back ScaleReport
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if back.MetricRowsPerMinute != rep.MetricRowsPerMinute || back.IngestLag != rep.IngestLag ||
		back.Drain.RowsPerMinute != rep.Drain.RowsPerMinute || len(back.Containers) != len(rep.Containers) {
		t.Errorf("the JSON did not round trip:\n%s", b)
	}
}

// A drain that never began, or no backlog asked for, reads as what it is.
func TestScaleTableDrainStates(t *testing.T) {
	db0, db1, use0, use1 := scaleWindowFixture()
	w, _ := WindowOf(db0, db1, use0, use1)
	run := ScaleRun{Window: 10 * time.Minute, Measured: w, Lag: []float64{1}, FleetView: []time.Duration{time.Millisecond}}
	run.Drain = DrainOf(1000, []DrainSample{{At: at(0), Remaining: 1000}, {At: at(10), Remaining: 1000}})
	if got := SummarizeScale(run).Table(); !strings.Contains(got, "never started") {
		t.Errorf("a drain that never started:\n%s", got)
	}
	run.Drain = Drain{}
	if got := SummarizeScale(run).Table(); !strings.Contains(got, "not measured") {
		t.Errorf("no backlog:\n%s", got)
	}
}

// The gap query prints three bar-separated numbers; a cell is empty when the
// metric table has no observed row to read it from.
func TestParseLagAges(t *testing.T) {
	got, err := ParseLagAges("3.5|130.25|190.75\n")
	if err != nil {
		t.Fatal(err)
	}
	if got.CommitAgeS == nil || got.ProbeAgeS == nil || got.ProbeBeforeWindowEndS == nil ||
		!near(*got.CommitAgeS, 3.5) || !near(*got.ProbeAgeS, 130.25) || !near(*got.ProbeBeforeWindowEndS, 190.75) {
		t.Fatalf("ages %+v, want 3.5, 130.25 and 190.75", got)
	}
	empty, err := ParseLagAges("||\n")
	if err != nil || empty != (LagAges{}) {
		t.Fatalf("no rows: %+v, %v, want the zero value", empty, err)
	}
	for _, bad := range []string{"1|2\n", "1|soon|3\n", ""} {
		if _, err := ParseLagAges(bad); err == nil {
			t.Errorf("%q parsed, want an error", bad)
		}
	}
}

func f64(v float64) *float64 { return &v }

// A window no sample probed in had landed by the end of is not a failed run:
// the table prints every figure, the lag cell reads not measured, and the
// JSON carries the reason and the ages.
func TestScaleReportWithoutALag(t *testing.T) {
	db0, db1, use0, use1 := scaleWindowFixture()
	w, _ := WindowOf(db0, db1, use0, use1)
	gap := NewLagGap(LagAges{CommitAgeS: f64(3), ProbeAgeS: f64(40), ProbeBeforeWindowEndS: f64(55)}, 10*time.Minute)
	rep := SummarizeScale(ScaleRun{
		Build: "abc123", Scenario: "corporate", Systems: 1000, Started: at(0), Window: 10 * time.Minute, Measured: w,
		LagGap: &gap, FleetView: []time.Duration{time.Millisecond},
	})
	table := rep.Table()
	for _, want := range []string{
		"metric rows a minute", "fleet view p50", "retention drain", // the other figures still print
		"no sample probed in the window had landed by its end",
		"landed 3 s before the read", "probed 40 s before it",
	} {
		if !strings.Contains(table, want) {
			t.Errorf("the table lacks %q:\n%s", want, table)
		}
	}
	for _, row := range []string{"ingest lag p50", "ingest lag p95"} {
		if !regexp.MustCompile(row + `\s+not measured\n`).MatchString(table) {
			t.Errorf("the %s cell does not read not measured:\n%s", row, table)
		}
	}
	if strings.Contains(table, "exceeds the window") {
		t.Errorf("a lag within the window reads as past it:\n%s", table)
	}
	b, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	var back struct {
		Gap struct {
			Reason          string   `json:"reason"`
			CommitAge       *float64 `json:"newest_commit_age_seconds"`
			ProbeAge        *float64 `json:"newest_probe_age_seconds"`
			BeforeWindowEnd *float64 `json:"newest_probe_before_window_end_seconds"`
			Exceeds         bool     `json:"exceeds_window"`
		} `json:"ingest_lag_not_measured"`
		Lag Quantiles `json:"ingest_lag_ms"`
	}
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	g := back.Gap
	if g.Reason != "no sample probed in the window had landed by its end" || g.CommitAge == nil || *g.CommitAge != 3 ||
		g.ProbeAge == nil || *g.ProbeAge != 40 || g.BeforeWindowEnd == nil || *g.BeforeWindowEnd != 55 || g.Exceeds {
		t.Errorf("the JSON gap is %+v, want the reason and the ages:\n%s", g, b)
	}
	if back.Lag != (Quantiles{}) {
		t.Errorf("a lag was reported with none measured: %+v", back.Lag)
	}
}

// A newest landed sample probed before the window began is a finding: the
// footer says by how much, measured from the window's end.
func TestScaleTableLagPastTheWindow(t *testing.T) {
	db0, db1, use0, use1 := scaleWindowFixture()
	w, _ := WindowOf(db0, db1, use0, use1)
	run := ScaleRun{Window: 2 * time.Minute, Measured: w, FleetView: []time.Duration{time.Millisecond}}

	gap := NewLagGap(LagAges{CommitAgeS: f64(1), ProbeAgeS: f64(190), ProbeBeforeWindowEndS: f64(185)}, 2*time.Minute)
	if !gap.ExceedsWindow {
		t.Fatalf("a sample probed 185 s before a 120 s window's end: %+v, want past the window", gap)
	}
	run.LagGap = &gap
	want := "ingest lag exceeds the window: newest landed sample probed 185 s before the window ended"
	if got := SummarizeScale(run).Table(); !strings.Contains(got, want) {
		t.Errorf("the footer lacks %q:\n%s", want, got)
	}

	// Probed at the window's very start is inside it; with no sample at all
	// there is nothing to measure against.
	if NewLagGap(LagAges{ProbeBeforeWindowEndS: f64(120)}, 2*time.Minute).ExceedsWindow {
		t.Error("a sample probed at the window's start reads as past it")
	}
	none := NewLagGap(LagAges{}, 2*time.Minute)
	run.LagGap = &none
	got := SummarizeScale(run).Table()
	if none.ExceedsWindow || strings.Contains(got, "exceeds the window") || !strings.Contains(got, "holds no observed sample") {
		t.Errorf("an empty metric table:\n%s", got)
	}
}

// The server logs its ingest lane's tally as a text line every so often; the
// harness reads the cumulative batches and busy time from each.
func TestParseLaneLog(t *testing.T) {
	log := `time=2026-11-08T12:00:30.250Z level=INFO msg="worklist served" outpost=edge-hq
time=2026-11-08T12:00:30.500Z level=INFO msg="ingest lane" facility=ingest batches=100 busy_ms=10000
time=2026-11-08T12:01:00.500Z level=INFO msg="telemetry ack not confirmed, the batch will be redelivered and held by its receipt" id=x
time=2026-11-08T12:01:00.750-07:00 level=INFO msg="ingest lane" facility=ingest batches=160 busy_ms=25000
time=2026-11-08T12:01:30Z level=INFO msg="ingest lane" facility=ingest partition=2 batches=7 busy_ms=900
`
	got, err := ParseLaneLog(strings.NewReader(log))
	if err != nil {
		t.Fatal(err)
	}
	want := []LaneSample{
		{At: time.Date(2026, 11, 8, 12, 0, 30, 500_000_000, time.UTC), Batches: 100, Busy: 10 * time.Second},
		{At: time.Date(2026, 11, 8, 19, 1, 0, 750_000_000, time.UTC), Batches: 160, Busy: 25 * time.Second},
		{At: time.Date(2026, 11, 8, 12, 1, 30, 0, time.UTC), Partition: "2", Batches: 7, Busy: 900 * time.Millisecond},
	}
	if len(got) != len(want) {
		t.Fatalf("parsed %d samples, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if !got[i].At.Equal(want[i].At) || got[i].Partition != want[i].Partition || got[i].Batches != want[i].Batches || got[i].Busy != want[i].Busy {
			t.Errorf("sample %d: %+v, want %+v", i, got[i], want[i])
		}
	}
	if _, err := ParseLaneLog(strings.NewReader(`time=2026-11-08T12:00:30Z level=INFO msg="ingest lane" facility=ingest batches=x busy_ms=1`)); err == nil {
		t.Error("a tally line with an unreadable count parsed")
	}
	if got, err := ParseLaneLog(strings.NewReader("")); err != nil || len(got) != 0 {
		t.Errorf("an empty log: %v, %v", got, err)
	}
}

// The lane's busy fraction is the busy time between the first and last tally
// inside the window over the time between them, so the tallies before the
// window (the warm-up) and the partial intervals at its edges do not count.
func TestLaneOf(t *testing.T) {
	samples := []LaneSample{
		{At: at(-30), Batches: 50, Busy: 5 * time.Second},
		{At: at(30), Batches: 100, Busy: 10 * time.Second},
		{At: at(60), Batches: 130, Busy: 17 * time.Second},
		{At: at(90), Batches: 160, Busy: 25 * time.Second},
		{At: at(630), Batches: 400, Busy: 90 * time.Second},
	}
	l := LaneOf(samples, at(0), at(600))
	if !l.Measured || l.Batches != 60 || !near(l.BusyFraction, 0.25) || !near(l.ServiceMs, 250) || !near(l.SpanSeconds, 60) {
		t.Errorf("lane %+v, want 60 batches, 25 %% busy, 250 ms a batch over 60 s", l)
	}
	if l := LaneOf(samples[:2], at(0), at(600)); l.Measured || l.Reason == "" {
		t.Errorf("one tally in the window measured a lane: %+v", l)
	}
	if l := LaneOf(nil, at(0), at(600)); l.Measured || l.Reason == "" {
		t.Errorf("no tallies measured a lane: %+v", l)
	}
	// Counters that went backwards mean the server restarted inside the window.
	restarted := []LaneSample{{At: at(30), Batches: 100, Busy: 10 * time.Second}, {At: at(90), Batches: 20, Busy: time.Second}}
	if l := LaneOf(restarted, at(0), at(600)); l.Measured || !strings.Contains(l.Reason, "restart") {
		t.Errorf("a restarted server's tallies measured a lane: %+v", l)
	}
	// A restart whose new count overtook the old one by the window's end
	// still shows between two neighbours.
	overtook := []LaneSample{
		{At: at(30), Batches: 100, Busy: 10 * time.Second},
		{At: at(60), Batches: 20, Busy: time.Second},
		{At: at(90), Batches: 150, Busy: 25 * time.Second},
	}
	if l := LaneOf(overtook, at(0), at(600)); l.Measured || !strings.Contains(l.Reason, "restart") {
		t.Errorf("a mid-window restart that overtook the old count measured a lane: %+v", l)
	}
	// An idle lane is measured, at nothing.
	idle := []LaneSample{{At: at(30), Batches: 100, Busy: 10 * time.Second}, {At: at(90), Batches: 100, Busy: 10 * time.Second}}
	if l := LaneOf(idle, at(0), at(600)); !l.Measured || l.BusyFraction != 0 || l.ServiceMs != 0 {
		t.Errorf("an idle lane: %+v, want measured at 0", l)
	}
	if got := SummarizeScale(ScaleRun{Lane: LaneOf(nil, at(0), at(600))}).Table(); !regexp.MustCompile(`consumer lane busy +not measured\n`).MatchString(got) || !strings.Contains(got, "consumer lane not measured: the server logged 0 lane tallies") {
		t.Errorf("an unmeasured lane does not say so in the table:\n%s", got)
	}
}

// Partitioned lanes run side by side (#1896), so the lane that says whether
// ingest keeps up is the busiest one, not the sum of them: four lanes each a
// fifth busy are a consumer with room, not one 80 % busy. Each lane's
// running total is its own, the batches are every lane's, the mean service
// time is over every batch, and the durables outside the partitions (the
// push lane's, one left draining) share a tally that is not a lane of its own.
func TestLaneOfPartitions(t *testing.T) {
	samples := []LaneSample{
		{At: at(30), Partition: "0", Batches: 100, Busy: 10 * time.Second},
		{At: at(30), Partition: "1", Batches: 100, Busy: 10 * time.Second},
		{At: at(30), Partition: "other", Batches: 5, Busy: time.Second},
		{At: at(90), Partition: "0", Batches: 160, Busy: 22 * time.Second},
		{At: at(90), Partition: "1", Batches: 130, Busy: 40 * time.Second},
		{At: at(90), Partition: "other", Batches: 900, Busy: 600 * time.Second},
		// Partition 2 logged once in the window: it moved in one interval
		// only, so it has no span of its own and measures nothing.
		{At: at(60), Partition: "2", Batches: 4, Busy: time.Second},
	}
	l := LaneOf(samples, at(0), at(600))
	if !l.Measured || l.Lanes != 2 || l.Busiest != "1" || !near(l.BusyFraction, 0.5) {
		t.Fatalf("lanes %+v, want 2 measured with partition 1 the busiest at 50 %%", l)
	}
	if l.Batches != 90 || !near(l.ServiceMs, 42000.0/90) || !near(l.SpanSeconds, 60) {
		t.Errorf("lanes %+v, want 90 batches at %.1f ms a batch over 60 s", l, 42000.0/90)
	}
	if got := l.describe(); !strings.Contains(got, "busiest of 2 lanes") {
		t.Errorf("a partitioned lane's cell does not say it is the busiest: %q", got)
	}
	// A restart shows in any one lane.
	restarted := append([]LaneSample{}, samples...)
	restarted = append(restarted, LaneSample{At: at(120), Partition: "0", Batches: 3, Busy: time.Second})
	if l := LaneOf(restarted, at(0), at(600)); l.Measured || !strings.Contains(l.Reason, "restart") {
		t.Errorf("one lane's tallies went backwards and the lanes measured: %+v", l)
	}
	// Only the tally outside the partitions is no lane to measure.
	if l := LaneOf(samples[2:3:3], at(0), at(600)); l.Measured {
		t.Errorf("the other durables' tally measured a lane: %+v", l)
	}
	other := []LaneSample{samples[2], samples[5]}
	if l := LaneOf(other, at(0), at(600)); l.Measured || l.Reason == "" {
		t.Errorf("the other durables' tally measured a lane: %+v", l)
	}
}

// receipt is one landed batch of boot b on outpost "edge-hq", minted at second
// s, declaring counts by kind from the running offsets before, with every
// declared item stored unless outcome says otherwise.
func receipt(b string, seq uint64, s int, declared delivery.Declared, outcome func(*delivery.Tally)) delivery.Receipt {
	var t delivery.Tally
	for k, c := range declared {
		t.Add(k, delivery.Stored, int(c.Count))
	}
	if outcome != nil {
		t = delivery.Tally{}
		outcome(&t)
	}
	return delivery.Receipt{Outpost: "edge-hq", Boot: b, Seq: seq, Minted: at(s), Resolved: seq - 1, Deliveries: 1, Declared: declared, Outcome: t}
}

// deliveryRun is a run whose delivery read covers (0 s, 600 s] and found
// receipts, with a later receipt per boot so each one has settled.
func deliveryRun(receipts ...delivery.Receipt) ScaleRun {
	db0, db1, use0, use1 := scaleWindowFixture()
	w, _ := WindowOf(db0, db1, use0, use1)
	return ScaleRun{Window: 10 * time.Minute, Measured: w, Lag: []float64{1}, FleetView: []time.Duration{time.Millisecond},
		Delivery: DeliveryRead{Window: delivery.Window{From: at(0), To: at(600)}, Receipts: receipts, Read: true, StreamClear: true}}
}

// The delivery table has one row per kind the window's batches carried
// across each hop, the outpost's then the ingest's, and none for a kind that
// crossed nothing: a row that would read 0 of 0 is absent, not a fake
// healthy 0.
func TestScaleDeliveryRowPerKindCrossed(t *testing.T) {
	d := func(m, p uint64, before uint64) delivery.Declared {
		return delivery.Declared{delivery.Metric: {Count: m, Before: before * m}, delivery.Property: {Count: p, Before: before * p}}
	}
	rep := SummarizeScale(deliveryRun(
		receipt("b1", 1, 100, d(40, 4, 0), nil),
		receipt("b1", 2, 200, d(40, 4, 1), nil),
		receipt("b1", 3, 700, d(40, 4, 2), nil),
	))
	if len(rep.Delivery) != 4 {
		t.Fatalf("delivery rows = %+v, want metric and property on each hop only", rep.Delivery)
	}
	for i, k := range []delivery.Kind{delivery.Metric, delivery.Property} {
		for j, h := range []delivery.Hop{delivery.Outpost, delivery.Ingest} {
			r := rep.Delivery[2*i+j]
			if r.Kind != k || r.Hop != h || r.In != uint64(80/(1+9*i)) || r.Out != r.In || r.Loss == nil || *r.Loss != 0 {
				t.Errorf("row %d = %+v, want %s %s with 0 loss", 2*i+j, r, k, h)
			}
		}
	}
	table := rep.Table()
	for _, want := range []string{"delivery    lane     hop      in       out      loss     dedup  cause",
		"metric      outpost  outpost  80       80       0        0      -", "metric      outpost  ingest   80       80       0        0      -",
		"property    outpost  outpost  8        8        0        0      -", "property    outpost  ingest   8        8        0        0      -",
		"end to end  outpost  metric 0  property 0  event -  log -"} {
		if !strings.Contains(table, want) {
			t.Errorf("the table has no %q:\n%s", want, table)
		}
	}
	for _, absent := range []string{"event       outpost", "event       push", "log         outpost", "log         push"} {
		if strings.Contains(table, absent) {
			t.Errorf("the table has a row for a kind that crossed nothing, %q:\n%s", absent, table)
		}
	}
}

// A loss shows its largest outcome as the cause, and every JSON row carries
// the same keys for every kind, with every outcome counted (0 included), and
// no loss key for a kind with nothing in.
func TestScaleDeliveryCauseAndJSON(t *testing.T) {
	rep := SummarizeScale(deliveryRun(
		receipt("b1", 1, 100, delivery.Declared{delivery.Metric: {Count: 10}, delivery.Property: {Count: 10}, delivery.Event: {Count: 0}}, func(t *delivery.Tally) {
			t.Add(delivery.Metric, delivery.Stored, 10)
			t.Add(delivery.Property, delivery.Stored, 5)
			t.Add(delivery.Property, delivery.RefusedUnregistered, 4)
			t.Add(delivery.Property, delivery.RefusedInvalid, 1)
		}),
		receipt("b1", 2, 700, delivery.Declared{delivery.Metric: {Count: 10, Before: 10}, delivery.Property: {Count: 10, Before: 10}}, nil),
	))
	table := rep.Table()
	if !strings.Contains(table, "property    outpost  ingest   10       5        0.5      0      refused-unregistered") {
		t.Errorf("the property row does not name its largest outcome as the cause:\n%s", table)
	}
	if !strings.Contains(table, "end to end  outpost  metric 0  property 0.5  event -  log -") {
		t.Errorf("the end-to-end line does not carry the property loss:\n%s", table)
	}
	b, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	var back struct {
		Delivery []map[string]json.RawMessage `json:"delivery"`
	}
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if len(back.Delivery) != 6 {
		t.Fatalf("delivery JSON = %s, want metric, property and event rows on each hop", b)
	}
	for _, row := range back.Delivery {
		kind := string(row["kind"])
		for _, key := range []string{"lane", "hop", "kind", "in", "out", "deduplicated", "outcomes"} {
			if _, ok := row[key]; !ok {
				t.Errorf("the %s row has no %q key: %s", kind, key, b)
			}
		}
		_, hasLoss := row["loss"]
		if want := kind != `"event"`; hasLoss != want {
			t.Errorf("the %s row has a loss key %v, want %v (event had nothing in): %s", kind, hasLoss, want, b)
		}
		var outcomes map[string]uint64
		if err := json.Unmarshal(row["outcomes"], &outcomes); err != nil {
			t.Fatal(err)
		}
		var hop delivery.Hop
		if err := json.Unmarshal(row["hop"], &hop); err != nil {
			t.Fatal(err)
		}
		for _, o := range delivery.OutcomesOf(hop) {
			if _, ok := outcomes[string(o)]; !ok {
				t.Errorf("the %s %s row's outcomes has no %q: %s", kind, hop, o, row["outcomes"])
			}
		}
		if len(outcomes) != len(delivery.OutcomesOf(hop)) {
			t.Errorf("the %s %s row counts outcomes of another hop: %s", kind, hop, row["outcomes"])
		}
		if kind == `"property"` && hop == delivery.Ingest && (outcomes["refused-unregistered"] != 4 || outcomes["refused-invalid"] != 1 || outcomes["stored"] != 5) {
			t.Errorf("property outcomes = %v", outcomes)
		}
	}
	if !strings.Contains(string(b), `"delivery_end_to_end":{"metric":0,"property":0.5}`) {
		t.Errorf("the JSON end to end is not per kind with a ratio: %s", b)
	}
}

// An unbound sample (an identity no binding places, which the conduit's
// inbox surfaces) is accounted for, not lost: the row reads 0 and names no
// cause, while a refusal beside it still reads as loss.
func TestScaleDeliveryUnboundIsNotLoss(t *testing.T) {
	rep := SummarizeScale(deliveryRun(
		receipt("b1", 1, 100, delivery.Declared{delivery.Metric: {Count: 10}, delivery.Property: {Count: 10}}, func(t *delivery.Tally) {
			t.Add(delivery.Metric, delivery.Stored, 8)
			t.Add(delivery.Metric, delivery.Unbound, 2)
			t.Add(delivery.Property, delivery.Stored, 6)
			t.Add(delivery.Property, delivery.Unbound, 2)
			t.Add(delivery.Property, delivery.RefusedWriter, 2)
		}),
		receipt("b1", 2, 700, delivery.Declared{delivery.Metric: {Count: 10, Before: 10}, delivery.Property: {Count: 10, Before: 10}}, nil),
	))
	table := rep.Table()
	for _, want := range []string{"metric      outpost  ingest   10       10       0        0      -",
		"property    outpost  ingest   10       8        0.2      0      refused-writer"} {
		if !strings.Contains(table, want) {
			t.Errorf("the table has no %q:\n%s", want, table)
		}
	}
	if r := rowOn(t, rep, delivery.Ingest, delivery.Metric); r.Outcomes[delivery.Unbound] != 2 {
		t.Errorf("metric outcomes %v, want the 2 unbound still counted", r.Outcomes)
	}
}

// A boot whose batches are not all known when the read gives up prints as
// unsettled, with its outpost, and no ratio comes from it: the ratios are only
// the settled boots'. A stream still holding batches leaves every boot
// unsettled, since any of them could still land.
func TestScaleDeliveryUnsettled(t *testing.T) {
	m := func(n, before uint64) delivery.Declared {
		return delivery.Declared{delivery.Metric: {Count: n, Before: before}}
	}
	run := deliveryRun(
		receipt("b1", 1, 100, m(10, 0), nil),
		receipt("b1", 2, 700, m(10, 10), nil),
		// b2 has nothing landed after the window: its tail could be in a spool.
		delivery.Receipt{Outpost: "edge-west", Boot: "b2", Seq: 1, Minted: at(100), Deliveries: 1, Declared: m(7, 0), Outcome: tallyOf(delivery.Metric, delivery.Stored, 7)},
	)
	rep := SummarizeScale(run)
	if len(rep.Delivery) != 2 || rep.Delivery[0].In != 10 || rep.Delivery[1].In != 10 {
		t.Errorf("rows = %+v, want metric on each hop over the settled boot alone (10 in)", rep.Delivery)
	}
	table := rep.Table()
	if !strings.Contains(table, "unsettled   outpost edge-west, boot b2: no ratio") {
		t.Errorf("the table does not name the unsettled boot:\n%s", table)
	}
	b, _ := json.Marshal(rep)
	if !strings.Contains(string(b), `"delivery_unsettled":[{"outpost":"edge-west","boot":"b2"}]`) {
		t.Errorf("the JSON does not name the unsettled boot: %s", b)
	}

	run.Delivery.StreamClear = false
	rep = SummarizeScale(run)
	if len(rep.Delivery) != 0 || len(rep.DeliveryUnsettled) != 2 {
		t.Errorf("with the stream still holding batches: rows %+v, unsettled %+v; want no rows and both boots", rep.Delivery, rep.DeliveryUnsettled)
	}
	if table := rep.Table(); !strings.Contains(table, "outpost edge-hq, boot b1: no ratio") || strings.Contains(table, "end to end") {
		t.Errorf("an unsettled stream still prints a ratio:\n%s", table)
	}
}

// simBracket is one outpost's closed-loop bracket over the window in which the
// sim settled in requests of protocol p: withheld of them it chose not to
// answer, and the outpost got returned replies back (the rest timed out).
func simBracket(outpost, p string, in, withheld, returned int64) closedloop.OutpostBracket {
	start := collection.SimObservation{Outpost: outpost, FleetGeneration: 1, Protocols: []collection.SimProtocolObservation{{Protocol: p}}}
	end := collection.SimObservation{Outpost: outpost, FleetGeneration: 1, Protocols: []collection.SimProtocolObservation{
		{Protocol: p, Received: in, Answered: in - withheld, Withheld: withheld}}}
	return closedloop.OutpostBracket{Outpost: outpost, Window: 2 * time.Minute,
		Start: collection.EndpointObservation{SimBefore: start, SimAfter: start,
			Outpost: collection.RequestTallySnapshot{Outpost: outpost, Transports: []collection.TallyCounters{{Transport: p}}}},
		End: collection.EndpointObservation{SimBefore: end, SimAfter: end,
			Outpost: collection.RequestTallySnapshot{Outpost: outpost, Transports: []collection.TallyCounters{
				{Transport: p, Sent: in, Answered: returned, TimedOut: in - returned}}}},
	}
}

// The sim hop (#1694) prints a row per protocol the outposts polled, ahead of
// each kind's outpost and ingest rows: what the simulated endpoints settled against what came
// back to the outpost, a withheld answer read as the hop's loss. End to end
// composes the sim hop's loss into every kind's: a reply the outpost never got
// is every item it would have carried.
func TestScaleDeliverySimRowPerProtocol(t *testing.T) {
	run := deliveryRun(
		receipt("b1", 1, 100, delivery.Declared{delivery.Metric: {Count: 80}, delivery.Property: {Count: 8}}, nil),
		receipt("b1", 2, 700, delivery.Declared{delivery.Metric: {Count: 80, Before: 80}, delivery.Property: {Count: 8, Before: 8}}, nil),
	)
	run.Endpoints = []closedloop.OutpostBracket{simBracket("edge-hq", "http", 60, 0, 60), simBracket("edge-hq", "snmp", 40, 10, 30)}
	rep := SummarizeScale(run)
	if len(rep.Delivery) != 6 {
		t.Fatalf("delivery rows = %+v, want http and snmp sim rows, then metric and property outpost and ingest rows", rep.Delivery)
	}
	snmp := rep.Delivery[1]
	if snmp.Hop != delivery.Sim || snmp.Protocol != "snmp" || snmp.In != 40 || snmp.Out != 30 || snmp.Loss == nil || *snmp.Loss != 0.25 ||
		snmp.Outcomes[delivery.Withheld] != 10 || snmp.Cause() != delivery.Withheld {
		t.Errorf("the snmp sim row = %+v, want 40 in, 30 out, 0.25 lost to withheld", snmp)
	}
	table := rep.Table()
	want := "delivery    lane     hop      in       out      loss     dedup  cause\n" +
		"http        outpost  sim      60       60       0        -      -\n" +
		"snmp        outpost  sim      40       30       0.25     -      withheld\n" +
		"metric      outpost  outpost  80       80       0        0      -\n" +
		"metric      outpost  ingest   80       80       0        0      -\n" +
		"property    outpost  outpost  8        8        0        0      -\n" +
		"property    outpost  ingest   8        8        0        0      -\n" +
		"end to end  outpost  metric 0.1  property 0.1  event -  log -\n"
	if !strings.Contains(table, want) {
		t.Errorf("the table has no\n%s\nin:\n%s", want, table)
	}
	if got := rep.DeliveryEndToEnd[delivery.Metric]; got < 0.0999999 || got > 0.1000001 {
		t.Errorf("metric end to end %v, want 0.1: the sim hop's 10 of 100 composed with ingest's 0", got)
	}

	b, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	var back struct {
		Delivery []map[string]json.RawMessage `json:"delivery"`
	}
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	for _, row := range back.Delivery[:2] {
		for _, key := range []string{"hop", "protocol", "in", "out", "loss", "deduplicated", "outcomes"} {
			if _, ok := row[key]; !ok {
				t.Errorf("a sim row has no %q key: %s", key, b)
			}
		}
		if _, ok := row["kind"]; ok {
			t.Errorf("a sim row carries a kind, which the sim cannot know: %s", b)
		}
		var outcomes map[string]uint64
		if err := json.Unmarshal(row["outcomes"], &outcomes); err != nil {
			t.Fatal(err)
		}
		if len(outcomes) != len(delivery.SimOutcomes) {
			t.Errorf("sim outcomes = %v, want exactly %v", outcomes, delivery.SimOutcomes)
		}
		for _, o := range delivery.SimOutcomes {
			if _, ok := outcomes[string(o)]; !ok {
				t.Errorf("a sim row's outcomes has no %q: %s", o, row["outcomes"])
			}
		}
	}
}

// The sim hop reads from the closed loop, not the receipts, so a run that
// read no receipts still prints it, and says the ingest hop was not
// measured; a healthy sim reads 0.
func TestScaleDeliverySimRowWithoutReceipts(t *testing.T) {
	run := deliveryRun()
	run.Delivery = DeliveryRead{Reason: "the window is over 23 h"}
	run.Endpoints = []closedloop.OutpostBracket{simBracket("edge-hq", "snmp", 30, 0, 30), simBracket("edge-west", "snmp", 20, 0, 20)}
	table := SummarizeScale(run).Table()
	for _, want := range []string{"snmp        outpost  sim     50       50       0        -      -\n", "ingest      not measured: the window is over 23 h\n"} {
		if !strings.Contains(table, want) {
			t.Errorf("the table has no %q:\n%s", want, table)
		}
	}
	if strings.Contains(table, "delivery    not measured") {
		t.Errorf("the table says delivery was not measured over a sim row:\n%s", table)
	}
}

// A run whose closed loop was not read says the sim hop was not measured,
// under the end-to-end line it is missing from, rather than reading as a
// lab with no sim hop at all.
func TestScaleDeliverySimNotMeasured(t *testing.T) {
	run := deliveryRun(receipt("b1", 1, 100, delivery.Declared{delivery.Metric: {Count: 80}}, nil))
	run.EndpointsGap = "edge-west did not answer the mark"
	table := SummarizeScale(run).Table()
	if !strings.Contains(table, "sim         not measured: edge-west did not answer the mark\n") {
		t.Errorf("the table hides the unread sim hop:\n%s", table)
	}
}

// An outpost that restarted in the window is left out of the summed sim row, and
// the table names it: the row otherwise reads as every outpost's.
func TestScaleDeliverySimNamesRestartedOutpost(t *testing.T) {
	run := deliveryRun(receipt("b1", 1, 100, delivery.Declared{delivery.Metric: {Count: 80}}, nil))
	west := simBracket("edge-west", "snmp", 20, 0, 20)
	west.End.SimBefore.Started = west.Start.SimBefore.Started.Add(time.Minute)
	west.End.SimAfter.Started = west.End.SimBefore.Started
	run.Endpoints = []closedloop.OutpostBracket{simBracket("edge-hq", "snmp", 30, 0, 30), west}
	table := SummarizeScale(run).Table()
	for _, want := range []string{"snmp        outpost  sim     30       30       0        -      -\n", "sim         not counted: edge-west restarted or changed fleet in the window\n"} {
		if !strings.Contains(table, want) {
			t.Errorf("the table has no %q:\n%s", want, table)
		}
	}
	if strings.Contains(table, "not counted: edge-hq") {
		t.Errorf("the table names an outpost that did not restart:\n%s", table)
	}
}

// rowOn is the report's row for a kind across a hop.
func rowOn(t *testing.T, rep ScaleReport, h delivery.Hop, k delivery.Kind) DeliveryRow {
	t.Helper()
	for _, r := range rep.Delivery {
		if r.Hop == h && r.Kind == k {
			return r
		}
	}
	t.Fatalf("no %s %s row in %+v", k, h, rep.Delivery)
	return DeliveryRow{}
}

// TestScaleDeliveryPrintsTheOutpostRowPerKind (#1692): the table prints the
// outpost hop's row for each kind ahead of the ingest's. A batch the spool
// dropped at its cap reads as the outpost's loss under spool-overflow, the
// ingest row over what the outpost shipped reads 0, and end to end composes
// the two; self-logs the outpost lost before minting read under their cause.
func TestScaleDeliveryPrintsTheOutpostRowPerKind(t *testing.T) {
	m := func(n, before uint64) delivery.Declared {
		return delivery.Declared{delivery.Metric: {Count: n, Before: before}, delivery.Log: {Count: 1, Before: before / 10}}
	}
	third := receipt("b1", 3, 300, m(10, 20), nil)
	third.Loss = delivery.OutpostLoss{
		Dropped: []delivery.Drop{{Cause: delivery.SpoolOverflow, From: 2, To: 2, Items: map[delivery.Kind]uint64{delivery.Metric: 10, delivery.Log: 1}}},
		Lost:    map[delivery.Outcome]map[delivery.Kind]uint64{delivery.SelfLogOverflow: {delivery.Log: 2}},
	}
	rep := SummarizeScale(deliveryRun(
		receipt("b1", 1, 100, m(10, 0), nil),
		third,
		receipt("b1", 4, 700, m(10, 30), nil),
	))
	outpost, ingest := rowOn(t, rep, delivery.Outpost, delivery.Metric), rowOn(t, rep, delivery.Ingest, delivery.Metric)
	if outpost.In != 30 || outpost.Out != 20 || outpost.Outcomes[delivery.SpoolOverflow] != 10 || outpost.Cause() != delivery.SpoolOverflow {
		t.Errorf("outpost metric row = %+v, want 30 in, 20 shipped, 10 spool-overflow", outpost)
	}
	if ingest.In != 20 || ingest.Out != 20 || ingest.Loss == nil || *ingest.Loss != 0 {
		t.Errorf("ingest metric row = %+v, want the 20 the outpost shipped, all landed", ingest)
	}
	table := rep.Table()
	for _, want := range []string{
		"metric      outpost  outpost  30       20       0.3333   0      spool-overflow\nmetric      outpost  ingest   20       20       0        0      -\n",
		"log         outpost  outpost  5        2        0.6      0      self-log-overflow\nlog         outpost  ingest   2        2        0        0      -\n",
		"end to end  outpost  metric 0.3333  property -  event -  log 0.6",
	} {
		if !strings.Contains(table, want) {
			t.Errorf("the table has no %q:\n%s", want, table)
		}
	}
	if strings.Contains(table, "missing     outpost") {
		t.Errorf("a gap the outpost dropped reads as missing at ingest:\n%s", table)
	}
}

// TestScaleDeliveryNamesAnEndedBootsTail (#1692): a boot that never settled
// because its outpost started again is read as far as it landed, and the table
// names its tail as never shipped and uncounted rather than leaving the
// boot unsettled.
func TestScaleDeliveryNamesAnEndedBootsTail(t *testing.T) {
	m := func(n, before uint64) delivery.Declared {
		return delivery.Declared{delivery.Metric: {Count: n, Before: before}}
	}
	next := receipt("b2", 1, 400, m(5, 0), nil)
	rep := SummarizeScale(deliveryRun(
		receipt("b1", 1, 100, m(10, 0), nil),
		receipt("b1", 2, 200, m(10, 10), nil),
		next,
		receipt("b2", 2, 700, m(5, 5), nil),
	))
	if len(rep.DeliveryUnsettled) != 0 || len(rep.DeliveryEnded) != 1 || rep.DeliveryEnded[0].Boot != "b1" || rep.DeliveryEnded[0].Last != 2 {
		t.Fatalf("unsettled %+v, ended %+v; want b1 ended at seq 2", rep.DeliveryUnsettled, rep.DeliveryEnded)
	}
	if r := rowOn(t, rep, delivery.Outpost, delivery.Metric); r.In != 25 || r.Out != 25 {
		t.Errorf("outpost metric row = %+v, want both boots read as far as they landed (25)", r)
	}
	if table := rep.Table(); !strings.Contains(table, "unshipped   outpost edge-hq, boot b1: last seq 2 landed, boot b2 began "+at(400).UTC().Format(time.RFC3339)+"; anything after 2 never shipped, uncounted") {
		t.Errorf("the table does not name the ended boot's tail:\n%s", table)
	}
	b, _ := json.Marshal(rep)
	if !strings.Contains(string(b), `"delivery_unshipped":[{"outpost":"edge-hq","boot":"b1","last_seq":2,"next_boot":"b2"`) {
		t.Errorf("the JSON does not name the ended boot: %s", b)
	}
}

// pushed is one batch the API's push lane published (#1696): the same ledger
// as an outpost's, under the server's own boot, with no outpost.
func pushed(seq uint64, s int, declared delivery.Declared, outcome func(*delivery.Tally)) delivery.Receipt {
	r := receipt("push-boot", seq, s, declared, outcome)
	r.Outpost = ""
	return r
}

// The push lane reads as its own ingest-hop row, apart from the outpost lane's
// (#1696): its loss is not folded into the outposts', and its one hop is not
// composed into the outpost lane's end to end. A pushed batch Termed at ingest
// leaves a hole in the server's boot, read as missing on the push row alone.
func TestScaleDeliveryPushLaneRowsApart(t *testing.T) {
	m := func(n, before uint64) delivery.Declared {
		return delivery.Declared{delivery.Metric: {Count: n, Before: before}}
	}
	rep := SummarizeScale(deliveryRun(
		receipt("b1", 1, 100, m(40, 0), nil),
		receipt("b1", 2, 700, m(40, 40), nil),
		pushed(1, 100, m(3, 0), nil),
		// seq 2, 2 metrics, was Termed at ingest and left no receipt.
		pushed(3, 300, m(2, 5), nil),
		pushed(4, 700, m(1, 7), nil),
	))
	if len(rep.Delivery) != 3 {
		t.Fatalf("delivery rows = %+v, want the outpost lane's two hops and the push lane's one for metric", rep.Delivery)
	}
	outpostRow, pushRow := rep.Delivery[1], rep.Delivery[2]
	if outpostRow.Lane != LaneOutpost || outpostRow.In != 40 || outpostRow.Out != 40 || outpostRow.Loss == nil || *outpostRow.Loss != 0 {
		t.Errorf("outpost row = %+v, want 40 in 40 out, 0 loss", outpostRow)
	}
	if pushRow.Lane != LanePush || pushRow.Hop != delivery.Ingest || pushRow.In != 7 || pushRow.Out != 5 ||
		pushRow.Outcomes[delivery.Missing] != 2 || pushRow.Cause() != delivery.Missing {
		t.Errorf("push row = %+v, want 7 in 5 out, 2 missing", pushRow)
	}
	if got := rep.DeliveryEndToEnd[delivery.Metric]; got != 0 {
		t.Errorf("outpost end to end metric = %v, want 0: the push lane's loss is its own row's", got)
	}
	table := rep.Table()
	for _, want := range []string{
		"metric      outpost  ingest   40       40       0        0      -",
		"metric      push     ingest   7        5        0.2857   0      missing",
		"end to end  outpost  metric 0  property -  event -  log -",
		"missing     push     " + pushMissingLabel,
	} {
		if !strings.Contains(table, want) {
			t.Errorf("the table has no %q:\n%s", want, table)
		}
	}
	if strings.Contains(table, "missing     outpost") {
		t.Errorf("the outpost lane lost nothing but reads missing:\n%s", table)
	}
	b, _ := json.Marshal(rep)
	if !strings.Contains(string(b), `"lane":"push","hop":"ingest","kind":"metric","in":7,"out":5`) {
		t.Errorf("the JSON push row is not marked by its lane: %s", b)
	}
}

// A push boot whose batches are not all known prints as the push lane's,
// not as an outpost with no name.
func TestScaleDeliveryPushLaneUnsettled(t *testing.T) {
	rep := SummarizeScale(deliveryRun(
		pushed(1, 100, delivery.Declared{delivery.Metric: {Count: 3}}, nil),
	))
	if len(rep.Delivery) != 0 || len(rep.DeliveryUnsettled) != 1 {
		t.Fatalf("rows %+v, unsettled %+v; want the push boot unsettled", rep.Delivery, rep.DeliveryUnsettled)
	}
	if table := rep.Table(); !strings.Contains(table, "unsettled   push lane, boot push-boot: no ratio") {
		t.Errorf("the table does not name the unsettled push boot:\n%s", table)
	}
}

// A run that read no receipts says so, not a table of nothing.
func TestScaleDeliveryNotRead(t *testing.T) {
	run := deliveryRun()
	run.Delivery = DeliveryRead{Reason: "the window is over 23 h"}
	table := SummarizeScale(run).Table()
	if !strings.Contains(table, "delivery    not measured: the window is over 23 h") {
		t.Errorf("an unread delivery:\n%s", table)
	}
}

// The receipts read parses one JSON object a line, the shape the query
// writes with the ledger and outcome packed (#1699), into receipts the
// reconcile reads.
func TestParseReceipts(t *testing.T) {
	out := `{"outpost":"edge-hq","boot":"b1","seq":3,"minted":"2026-11-09T12:00:01.25+00:00","resolved":2,"deliveries":2,"ledger":[4,8,null,null,null,null,null,null],"outcome":[1,4],"outpost_loss":{"dropped":[{"cause":"spool-overflow","from":2,"to":2,"items":{"metric":4}}]}}
{"outpost":null,"boot":"b2","seq":1,"minted":"2026-11-09T12:00:02+00:00","resolved":0,"deliveries":1,"ledger":[null,null,null,null,null,null,null,null],"outcome":null}
`
	rs, err := ParseReceipts(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) != 2 {
		t.Fatalf("receipts = %+v", rs)
	}
	r := rs[0]
	if r.Outpost != "edge-hq" || r.Boot != "b1" || r.Seq != 3 || r.Resolved != 2 || r.Deliveries != 2 ||
		!r.Minted.Equal(time.Date(2026, 11, 9, 12, 0, 1, 250e6, time.UTC)) ||
		r.Declared[delivery.Metric] != (delivery.Count{Count: 4, Before: 8}) || r.Outcome.Count(delivery.Metric, delivery.Stored) != 4 {
		t.Errorf("receipt = %+v", r)
	}
	if d := r.Loss.Dropped; len(d) != 1 || d[0].Cause != delivery.SpoolOverflow || d[0].Items[delivery.Metric] != 4 {
		t.Errorf("receipt outpost loss = %+v, want seq 2's 4 metrics dropped at the cap", r.Loss)
	}
	if !rs[1].Outcome.Empty() || rs[1].Outpost != "" {
		t.Errorf("a receipt with no outcome yet = %+v", rs[1])
	}
	if _, err := ParseReceipts("not json\n"); err == nil {
		t.Error("a line that is not a receipt parsed")
	}
	if _, err := ParseReceipts(`{"boot":"b1","seq":1,"ledger":[4,null],"outcome":[]}` + "\n"); err == nil {
		t.Error("a ledger holding half a pair parsed")
	}
	if _, err := ParseReceipts(`{"boot":"b1","seq":1,"ledger":[],"outcome":[99,1]}` + "\n"); err == nil {
		t.Error("an outcome naming no kind and outcome parsed")
	}
}

// The backlog read is every report the server gauged the telemetry stream in
// after the window closed, oldest first: the stream's last sequence and the
// consumer's ack floor paired by the report they were flushed in. A gauge a
// report did not carry is unread there, never a 0, and a line that is not a
// sample is skipped.
func TestParseBacklog(t *testing.T) {
	out := fmt.Sprintf("bus-consumer-ack-floor|%[1]s|38\nbus-stream-last-seq|%[1]s|40\nbus-stream-last-seq|%[2]s|50\nnot a sample\nbus-stream-last-seq|%[2]s|x\n",
		epoch(at(660)), epoch(at(720)))
	got := ParseBacklog(out)
	want := Backlog{
		{At: at(660), Head: 40, Floor: 38, SeenHead: true, SeenFloor: true},
		{At: at(720), Head: 50, SeenHead: true},
	}
	if len(got) != len(want) {
		t.Fatalf("backlog = %+v, want %+v", got, want)
	}
	for i := range want {
		if !got[i].At.Equal(want[i].At) || got[i].Head != want[i].Head || got[i].Floor != want[i].Floor ||
			got[i].SeenHead != want[i].SeenHead || got[i].SeenFloor != want[i].SeenFloor {
			t.Errorf("sample %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	if len(ParseBacklog("")) != 0 {
		t.Error("an empty read parsed a sample")
	}
	q := BacklogQuery(at(600))
	for _, name := range []string{"bus-stream-last-seq", "bus-consumer-ack-floor", epoch(at(600))} {
		if !strings.Contains(q, name) {
			t.Errorf("the backlog query does not read %s:\n%s", name, q)
		}
	}
}

// The stream has settled once a report read its last sequence after every
// window batch was known published, and the consumer's ack floor then
// reached it (#1758): every batch at or below it was landed or dropped,
// however many batches arrived behind it. A report's flush follows its
// reads, so only a report whose previous report flushed at or after that
// moment proves its read came after it.
func TestBacklogSettled(t *testing.T) {
	p := at(700)
	sample := func(s int, head, floor float64) BacklogSample {
		return BacklogSample{At: at(s), Head: head, Floor: floor, SeenHead: true, SeenFloor: true}
	}
	for _, c := range []struct {
		name    string
		backlog Backlog
		settled bool
		why     string
	}{
		{"the floor passes a later head", Backlog{sample(660, 40, 38), sample(720, 50, 48), sample(780, 60, 58), sample(840, 70, 68)}, true, ""},
		{"a report's own floor reaches its head", Backlog{sample(720, 50, 48), sample(780, 60, 60)}, true, ""},
		{"a floor that never passes", Backlog{sample(720, 50, 48), sample(780, 60, 58), sample(840, 70, 59)}, false,
			"the ack floor reached 59, not yet past the stream's last sequence 60"},
		{"reports before the moment do not count", Backlog{sample(650, 40, 40), sample(690, 45, 45)}, false,
			"the stream's last sequence was never read"},
		{"a report stamped after it may have read before it", Backlog{sample(690, 45, 40), sample(710, 50, 50)}, false,
			"the stream's last sequence was never read"},
		{"the report after that one counts", Backlog{sample(690, 45, 40), sample(710, 50, 50), sample(770, 55, 55)}, true, ""},
		{"nothing gauged", nil, false, "the stream's last sequence was never read"},
		{"a floor never read", Backlog{sample(720, 50, 48), {At: at(780), Head: 60, SeenHead: true}}, false,
			"the consumer's ack floor was never read"},
	} {
		settled, why := c.backlog.Settled(p)
		if settled != c.settled || !strings.Contains(why, c.why) || (c.settled && why != "") {
			t.Errorf("%s: settled %v (%q), want %v (%q)", c.name, settled, why, c.settled, c.why)
		}
	}
}

// Every batch the read reconciles was known published by the latest mint
// that proved a boot settled, or that began the boot after an ended one, and
// never before the window closed (#1758).
func TestPublishedAt(t *testing.T) {
	m := func(n, before uint64) delivery.Declared {
		return delivery.Declared{delivery.Metric: {Count: n, Before: before}}
	}
	w := delivery.Window{From: at(0), To: at(600)}
	if got := PublishedAt(w, nil); !got.Equal(at(600)) {
		t.Errorf("no receipts: published at %v, want the window's close", got)
	}
	settled := []delivery.Receipt{receipt("b1", 1, 100, m(10, 0), nil), receipt("b1", 2, 700, m(10, 10), nil), receipt("b1", 3, 760, m(10, 20), nil)}
	if got := PublishedAt(w, settled); !got.Equal(at(700)) {
		t.Errorf("a settled boot: published at %v, want its proving mint at 700 s", got)
	}
	ended := []delivery.Receipt{receipt("b1", 1, 100, m(10, 0), nil), receipt("b1", 2, 200, m(10, 10), nil), receipt("b2", 1, 650, m(5, 0), nil)}
	ended[2].Resolved = 0
	if got := PublishedAt(w, ended); !got.Equal(at(650)) {
		t.Errorf("an ended boot: published at %v, want the next boot's first mint at 650 s", got)
	}
}

// The regression #1758 names: under steady load the consumer holds one batch
// pending and one in flight at every report, so the stream never reads
// empty, yet its ack floor passes the last sequence read after every window
// batch was published. The read settles and reads every hop; before, it ran
// out its bound and named every boot unsettled.
func TestScaleDeliverySettlesUnderSteadyLoad(t *testing.T) {
	m := func(n, before uint64) delivery.Declared {
		return delivery.Declared{delivery.Metric: {Count: n, Before: before}}
	}
	rs := []delivery.Receipt{receipt("b1", 1, 100, m(10, 0), nil), receipt("b1", 2, 700, m(10, 10), nil)}
	busy := func(s int, head float64) BacklogSample {
		return BacklogSample{At: at(s), Head: head, Floor: head - 2, SeenHead: true, SeenFloor: true}
	}
	run := deliveryRun(rs...)
	run.Delivery = DeliveryReadOf(run.Delivery.Window, rs, Backlog{busy(660, 40), busy(720, 50), busy(780, 60), busy(840, 70)})
	if !run.Delivery.StreamClear {
		t.Fatal("a stream whose ack floor passed its settled head did not read clear")
	}
	rep := SummarizeScale(run)
	if len(rep.DeliveryUnsettled) != 0 || rep.DeliveryNote != "" {
		t.Fatalf("unsettled %+v, note %q; want the boot read", rep.DeliveryUnsettled, rep.DeliveryNote)
	}
	if r := rowOn(t, rep, delivery.Outpost, delivery.Metric); r.In != 10 || r.Out != 10 {
		t.Errorf("outpost metric row = %+v, want the window's 10", r)
	}
	if r := rowOn(t, rep, delivery.Ingest, delivery.Metric); r.In != 10 || r.Out != 10 {
		t.Errorf("ingest metric row = %+v, want the window's 10", r)
	}

	// An ack floor that never passes leaves every boot unsettled, and says why.
	stuck := func(s int, head float64) BacklogSample {
		return BacklogSample{At: at(s), Head: head, Floor: 55, SeenHead: true, SeenFloor: true}
	}
	run.Delivery = DeliveryReadOf(run.Delivery.Window, rs, Backlog{stuck(660, 40), stuck(720, 50), stuck(780, 60), stuck(840, 70)})
	rep = SummarizeScale(run)
	if run.Delivery.StreamClear || len(rep.Delivery) != 0 || len(rep.DeliveryUnsettled) != 1 {
		t.Fatalf("clear %v, rows %+v, unsettled %+v; want no rows and the boot unsettled", run.Delivery.StreamClear, rep.Delivery, rep.DeliveryUnsettled)
	}
	if want := "unsettled: the telemetry stream had not settled when the settle ran out: the ack floor reached 55, not yet past the stream's last sequence 60"; rep.DeliveryNote != want {
		t.Errorf("note = %q, want %q", rep.DeliveryNote, want)
	}
}

func tallyOf(k delivery.Kind, o delivery.Outcome, n int) delivery.Tally {
	var t delivery.Tally
	t.Add(k, o, n)
	return t
}

// The schedule hop (#1693) prints as its own row ahead of the kind's other
// hops, its runs due in and runs made out, a passed-over due its cause, and
// end to end composes it with the ingest. A kind no schedule produces (here
// property, crossing the ingest alone, and event, scheduled but never due)
// has no schedule row, not a fake healthy 0; with no schedule row anywhere
// the table reads as it did.
func TestScaleDeliveryScheduleHopRow(t *testing.T) {
	d := func(m, p uint64, before uint64) delivery.Declared {
		return delivery.Declared{delivery.Metric: {Count: m, Before: before * m}, delivery.Property: {Count: p, Before: before * p}}
	}
	run := deliveryRun(
		receipt("b1", 1, 100, d(40, 4, 0), nil),
		receipt("b1", 2, 200, d(40, 4, 1), nil),
		receipt("b1", 3, 700, d(40, 4, 2), nil),
	)
	before := SummarizeScale(run).Table()
	run.Delivery.Schedule = []ScheduleCount{{Kind: delivery.Metric, Due: 10, Made: 8}, {Kind: delivery.Event}}
	rep := SummarizeScale(run)
	if len(rep.Delivery) != 5 {
		t.Fatalf("delivery rows = %+v, want metric schedule, outpost and ingest, and property outpost and ingest", rep.Delivery)
	}
	if r := rep.Delivery[0]; r.Hop != delivery.Schedule || r.Kind != delivery.Metric || r.In != 10 || r.Out != 8 ||
		r.Loss == nil || *r.Loss != 0.2 || r.Cause() != delivery.Skipped || r.Outcomes[delivery.Made] != 8 || r.Outcomes[delivery.Skipped] != 2 {
		t.Errorf("schedule row = %+v, want metric 10 due, 8 made, 0.2 lost to skipped dues", r)
	}
	table := rep.Table()
	for _, want := range []string{
		"delivery    lane     hop       in       out      loss     dedup  cause",
		"metric      outpost  schedule  10       8        0.2      0      skipped\n" +
			"metric      outpost  outpost   80       80       0        0      -\n" +
			"metric      outpost  ingest    80       80       0        0      -\n",
		"property    outpost  outpost   8        8        0        0      -",
		"property    outpost  ingest    8        8        0        0      -",
		"end to end  outpost  metric 0.2  property 0  event -  log -",
	} {
		if !strings.Contains(table, want) {
			t.Errorf("the table has no %q:\n%s", want, table)
		}
	}
	for _, absent := range []string{"property    outpost  schedule", "event       outpost  schedule"} {
		if strings.Contains(table, absent) {
			t.Errorf("the table has a schedule row for a kind no schedule produced, %q:\n%s", absent, table)
		}
	}
	if strings.Index(table, "metric      outpost  schedule") > strings.Index(table, "metric      outpost  ingest") {
		t.Errorf("the schedule row does not lead its kind's hops:\n%s", table)
	}
	if !strings.Contains(before, "delivery    lane     hop      in       out") || strings.Contains(before, "schedule") {
		t.Errorf("with no schedule read the table changed:\n%s", before)
	}
	b, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `{"lane":"outpost","hop":"schedule","kind":"metric","in":10,"out":8,"loss":0.2,"deduplicated":0,"outcomes":{"made":8,"skipped":2}}`) {
		t.Errorf("the JSON schedule row: %s", b)
	}
}

// End to end composes the hops a kind has a ratio on and reads a hop with
// nothing in as passing nothing on to lose: a schedule that skipped every due
// leaves the ingest nothing to carry, and end to end reads that kind's whole
// loss, not "-". With no ingest row (every boot unsettled) the kind's end to
// end is not known, and the schedule hop alone does not stand for it.
func TestScaleDeliveryEndToEndOverASilencedHop(t *testing.T) {
	d := func(m, p uint64, before uint64) delivery.Declared {
		return delivery.Declared{delivery.Metric: {Count: m, Before: before * m}, delivery.Property: {Count: p, Before: before * p}}
	}
	run := deliveryRun(
		receipt("b1", 1, 100, d(40, 0, 0), nil),
		receipt("b1", 2, 200, d(40, 0, 1), nil),
		receipt("b1", 3, 700, d(40, 0, 2), nil),
	)
	run.Delivery.Schedule = []ScheduleCount{{Kind: delivery.Metric, Due: 10, Made: 10}, {Kind: delivery.Property, Due: 10}}
	rep := SummarizeScale(run)
	if got, ok := rep.DeliveryEndToEnd[delivery.Property]; !ok || got != 1 {
		t.Errorf("property end to end = %v (%v), want 1: every due skipped", got, ok)
	}
	if table := rep.Table(); !strings.Contains(table, "end to end  outpost  metric 0  property 1  event -  log -") {
		t.Errorf("the end to end line does not read the skipped kind's loss:\n%s", table)
	}

	run.Delivery.StreamClear = false
	rep = SummarizeScale(run)
	if len(rep.DeliveryEndToEnd) != 0 {
		t.Errorf("end to end = %v with every boot unsettled, want none", rep.DeliveryEndToEnd)
	}
	if table := rep.Table(); !strings.Contains(table, "end to end  outpost  metric -  property -  event -  log -") {
		t.Errorf("the end to end line reads a ratio with no ingest settled:\n%s", table)
	}
}

// A scale bring-up runs `lab run` at the asked size, held for this process,
// and asks for the induced refusal (#1698) only when the run says so: off,
// the lab is the plain one every other measurement reads.
func TestScaleRunArgsInduceTheRefusalOnlyWhenAsked(t *testing.T) {
	cfg := ScaleConfig{Scenario: "corporate", Systems: 30, ReadyTimeout: 10 * time.Minute}
	off := strings.Join(scaleRunArgs(cfg, "/tmp/x/lab.env", 42), " ")
	want := "lab run --scenario corporate --systems 30 --port 0 --ready-file /tmp/x/lab.env --while-pid 42 --ready-timeout 10m0s"
	if off != want {
		t.Errorf("args = %q, want %q", off, want)
	}
	cfg.InduceUnregistered = true
	if on := strings.Join(scaleRunArgs(cfg, "/tmp/x/lab.env", 42), " "); on != want+" --induce-unregistered" {
		t.Errorf("induced args = %q, want the flag appended", on)
	}
}

// A scale bring-up the perf gate runs on a named image (#1640) passes it to
// `lab run`; with none, the lab runs the binary's own build.
func TestScaleRunArgsNameTheImageOnlyWhenSet(t *testing.T) {
	cfg := ScaleConfig{Scenario: "corporate", Systems: 30, ReadyTimeout: 10 * time.Minute}
	if off := strings.Join(scaleRunArgs(cfg, "/tmp/x/lab.env", 42), " "); strings.Contains(off, "--image") {
		t.Errorf("args = %q, want no --image when the config names none", off)
	}
	cfg.Image = "omniglass:mine"
	on := strings.Join(scaleRunArgs(cfg, "/tmp/x/lab.env", 42), " ")
	if !strings.Contains(on, " --image omniglass:mine") {
		t.Errorf("args = %q, want --image omniglass:mine", on)
	}
}

// The attached measurement reads the fleet from the lab it measures (#1719):
// the scenario and size come from the server container's labels, and the
// --scenario and --systems flags, which only size a lab the run brings up,
// never relabel a lab already running.
func TestScaleRunReadsTheFleetFromTheLab(t *testing.T) {
	cfg := ScaleConfig{Scenario: "empty", Systems: 999, Warmup: time.Minute, Window: 5 * time.Minute}
	labels := map[string]string{lab.LabelLabScenario: "corporate", lab.LabelLabSystems: "300"}
	run, err := scaleRunOf(labels, cfg, 9)
	if err != nil {
		t.Fatal(err)
	}
	if run.Scenario != "corporate" || run.Systems != 300 || run.Sites != 9 || run.Warmup != time.Minute || run.Window != 5*time.Minute {
		t.Fatalf("run %+v, want corporate at 300 systems on 9 sites over the config's windows", run)
	}
	if _, err := scaleRunOf(map[string]string{}, cfg, 9); err == nil || !strings.Contains(err.Error(), "bring it up again") {
		t.Fatalf("an unlabelled lab: err %v, want a refusal that says to bring it up again", err)
	}
	if _, err := scaleRunOf(map[string]string{lab.LabelLabScenario: "empty"}, cfg, 1); err == nil || !strings.Contains(err.Error(), "runs the empty scenario, which has no size") {
		t.Fatalf("the empty lab: err %v, want a refusal naming its scenario", err)
	}
}

// The window's usage is read on a steady tick from its start until it is
// stopped, every container each tick, so its working set has reads spread
// across the window to take the median of; once stopped nothing more is read.
func TestSampleUsageReadsAcrossTheWindowUntilStopped(t *testing.T) {
	var (
		mu    sync.Mutex
		calls int
	)
	read := func(context.Context) (map[string]Usage, error) {
		mu.Lock()
		defer mu.Unlock()
		calls++
		return map[string]Usage{"server": {Anon: uint64(calls) << 20}, "db": {Anon: 1 << 20}}, nil
	}
	finish := sampleUsage(context.Background(), 10*time.Millisecond, read)
	time.Sleep(150 * time.Millisecond)
	reads, err := finish()
	if err != nil {
		t.Fatal(err)
	}
	if n := len(reads["server"]); n < 5 || len(reads["db"]) != n {
		t.Fatalf("%d server and %d db reads over 150 ms at a 10 ms tick, want at least 5 of each", n, len(reads["db"]))
	}
	mu.Lock()
	at := calls
	mu.Unlock()
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	after := calls
	mu.Unlock()
	if after != at {
		t.Errorf("%d reads after the sampling stopped, want none", after-at)
	}
	again, err := finish()
	if err != nil || len(again["server"]) != len(reads["server"]) {
		t.Errorf("a second finish gave %d reads, %v; want the same reads", len(again["server"]), err)
	}
}

// A read that fails is the window's error and ends the reads; a read the stop
// itself cuts short is not an error, since the window it served has closed.
func TestSampleUsageFailsOnAFailedReadNotOnTheStop(t *testing.T) {
	calls := 0
	failing := func(context.Context) (map[string]Usage, error) {
		calls++
		if calls == 3 {
			return nil, errors.New("read the server container: no such container")
		}
		return map[string]Usage{"server": {}}, nil
	}
	finish := sampleUsage(context.Background(), time.Millisecond, failing)
	time.Sleep(50 * time.Millisecond)
	if _, err := finish(); err == nil || !strings.Contains(err.Error(), "server container") {
		t.Errorf("err = %v, want the failed read", err)
	}
	if calls != 3 {
		t.Errorf("%d reads, want none after the failed third", calls)
	}

	blocked := func(ctx context.Context) (map[string]Usage, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	finish = sampleUsage(context.Background(), time.Millisecond, blocked)
	time.Sleep(20 * time.Millisecond)
	if _, err := finish(); err != nil {
		t.Errorf("a read cut short by the stop: err = %v, want none", err)
	}
}
