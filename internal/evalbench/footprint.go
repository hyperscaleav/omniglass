package evalbench

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The footprint (#3281): what the capacity model adds to each role before any
// load (the base), and the disk each retention lane takes per landed sample.
// The idle figures are read before the candidate's evaluator is built and
// before the stream; the lanes' growth is read around the measured stream.

// The retention lanes, named as the capacity model's (capacity.LaneMetric and
// its siblings) and the settings keys retention.<lane>_days.
const (
	LaneMetric   = "metric"
	LaneProperty = "property"
	LaneTrend    = "trend"
)

// Footprint is a candidate run's idle footprint and its lanes' growth.
type Footprint struct {
	Idle  IdleFootprint `json:"idle"`
	Lanes []LaneBytes   `json:"lanes"`
}

// IdleFootprint is what the evaluator's process and the database hold before
// the stream, with the bench's fleet seeded. A figure the bench could not read
// is absent, never zero.
type IdleFootprint struct {
	// ProcessRSSBytes is this process's resident memory after a collection
	// returned what it could to the system, before the evaluator is built:
	// the Go runtime, the storage code and the fleet the bench drives. The
	// server's API and message bus are not in this process.
	ProcessRSSBytes *int64 `json:"process_rss_bytes,omitempty"`
	// DatabaseBytes is pg_database_size of the run's database: the schema,
	// the seeded fleet and its catalog, before any measured sample.
	DatabaseBytes int64 `json:"database_bytes"`
	// DatabaseSharedMemoryBytes is the shared memory Postgres set aside
	// (shared_memory_size, Postgres 15 and later): its buffers and the rest of
	// its shared state. A connection's own memory is not in it.
	DatabaseSharedMemoryBytes *int64 `json:"database_shared_memory_bytes,omitempty"`
	// Systems is the fleet seeded.
	Systems int `json:"systems"`
}

// LaneBytes is one retention lane's disk per landed sample over the run.
type LaneBytes struct {
	Lane string `json:"lane"`
	// Bytes is what the lane's tables grew by (or, for the trend, what one
	// hour of its rows takes), and Samples the samples landed over the run.
	Bytes   int64 `json:"bytes"`
	Samples int64 `json:"samples"`
	// BytesPerSample is the lane's disk for one landed sample, held for one
	// day of its retention; absent when the lane did not grow.
	BytesPerSample *float64 `json:"bytes_per_sample,omitempty"`
	// How says what was read.
	How string `json:"how"`
}

// laneSizes are the lanes' tables' bytes at one moment.
type laneSizes struct{ metric, property int64 }

// rssFromStatus is VmRSS from a /proc/<pid>/status text, in bytes.
func rssFromStatus(status string) (int64, bool) {
	for _, line := range strings.Split(status, "\n") {
		rest, ok := strings.CutPrefix(line, "VmRSS:")
		if !ok {
			continue
		}
		f := strings.Fields(rest)
		if len(f) != 2 || f[1] != "kB" {
			return 0, false
		}
		kb, err := strconv.ParseInt(f[0], 10, 64)
		if err != nil || kb <= 0 {
			return 0, false
		}
		return kb << 10, true
	}
	return 0, false
}

// processRSS is this process's resident memory after a collection, nil where
// /proc is not readable.
func processRSS() *int64 {
	runtime.GC()
	debug.FreeOSMemory()
	b, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return nil
	}
	if v, ok := rssFromStatus(string(b)); ok {
		return &v
	}
	return nil
}

// readIdle reads the idle footprint on conn, the run's database.
func readIdle(ctx context.Context, conn *pgx.Conn, systems int) (IdleFootprint, error) {
	f := IdleFootprint{ProcessRSSBytes: processRSS(), Systems: systems}
	var shared *int64
	if err := conn.QueryRow(ctx, `select pg_database_size(current_database()),
		pg_size_bytes(nullif(current_setting('shared_memory_size', true), ''))`).Scan(&f.DatabaseBytes, &shared); err != nil {
		return IdleFootprint{}, fmt.Errorf("evalbench: read the idle footprint: %w", err)
	}
	f.DatabaseSharedMemoryBytes = shared
	return f, nil
}

// readLaneSizes reads the metric lane's tables (the metric partitions and
// the blocks folded beside them) and the property lane's, and the newest
// metric id, the mark the trend's fold starts after.
func readLaneSizes(ctx context.Context, conn *pgx.Conn) (laneSizes, int64, error) {
	var s laneSizes
	var maxID int64
	err := conn.QueryRow(ctx, `select
		(select coalesce(sum(pg_total_relation_size(t.relid)), 0)::bigint
		   from unnest(array['metric', 'metric_block']) l, lateral pg_partition_tree(to_regclass(l)) t),
		pg_total_relation_size('property'),
		(select coalesce(max(id), 0) from metric)`).Scan(&s.metric, &s.property, &maxID)
	if err != nil {
		return laneSizes{}, 0, fmt.Errorf("evalbench: read the lanes' sizes: %w", err)
	}
	return s, maxID, nil
}

// perSample is bytes over samples, nil when either is not positive: a lane
// that did not grow has no measured cost, which is not a cost of zero.
func perSample(bytes, samples int64) *float64 {
	if bytes <= 0 || samples <= 0 {
		return nil
	}
	v := float64(bytes) / float64(samples)
	return &v
}

// trendPerSample is the trend lane's bytes for one landed sample held a day:
// a trend row is one series' hour, so an hour of the fleet takes a row per
// series, and an hour lands samplesPerSecond x 3600 samples. Nil when any
// figure is missing.
func trendPerSample(t storage.TrendFootprint, samplesPerSecond float64) *float64 {
	if t.Rows <= 0 || t.Series <= 0 || t.Bytes <= 0 || samplesPerSecond <= 0 {
		return nil
	}
	v := float64(t.Bytes) / float64(t.Rows) * float64(t.Series) / (samplesPerSecond * 3600)
	return &v
}

// lanes is each lane's figure from the sizes before and after the stream, the
// trend fold, and the samples the stream landed over seconds of its clock.
func lanes(before, after laneSizes, trend storage.TrendFootprint, samples int64, seconds float64) []LaneBytes {
	metric := after.metric - before.metric
	property := after.property - before.property
	rate := 0.0
	if seconds > 0 {
		rate = float64(samples) / seconds
	}
	return []LaneBytes{
		{Lane: LaneMetric, Bytes: metric, Samples: samples, BytesPerSample: perSample(metric, samples),
			How: "what the metric partitions and blocks grew by over the stream, indexes included, over the samples landed; the run closes no day, so the blocks a closed day folds beside its rows are not in it"},
		{Lane: LaneProperty, Bytes: property, Samples: samples, BytesPerSample: perSample(property, samples),
			How: "what the property table grew by over the stream, indexes included, over the samples landed"},
		{Lane: LaneTrend, Bytes: trend.Bytes, Samples: samples, BytesPerSample: trendPerSample(trend, rate),
			How: fmt.Sprintf("the run's metric samples folded into hourly trends with the compaction's own fold and rolled back (%d rows of %d series): the bytes a row times a row per series an hour, over the samples an hour lands; the property time-in-state rollup is not in it", trend.Rows, trend.Series)},
	}
}

// String is the footprint in one log line.
func (f *Footprint) String() string {
	num := func(p *int64) string {
		if p == nil {
			return "not read"
		}
		return strconv.FormatInt(*p, 10)
	}
	out := fmt.Sprintf("idle process %s bytes, database %d bytes, shared memory %s bytes", num(f.Idle.ProcessRSSBytes), f.Idle.DatabaseBytes, num(f.Idle.DatabaseSharedMemoryBytes))
	for _, l := range f.Lanes {
		if l.BytesPerSample == nil {
			out += fmt.Sprintf("; %s lane no figure", l.Lane)
			continue
		}
		out += fmt.Sprintf("; %s lane %.1f bytes a sample", l.Lane, *l.BytesPerSample)
	}
	return out
}
