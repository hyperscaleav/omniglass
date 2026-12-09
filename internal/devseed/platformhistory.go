package devseed

import (
	"context"
	"fmt"
	"hash/fnv"
	"maps"
	"math"
	"slices"
	"time"

	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/logline"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// PlatformHistoryMinutes is how much platform history a capture seeds: one
// sample a minute for the hour before now, the span a sparkline draws.
const PlatformHistoryMinutes = 60

// platformHistorySource names the seeded samples, so they stay apart from the
// figures the server measures and a second run can find them.
const platformHistorySource = "devseed"

// historySeries is one (key, instance) the history writes and the shape of
// its hour: a base value, a deterministic swing around it as a share of the
// base, and a climb that the hour rises by into its newest minute (a size that
// grows). A whole series is a count, rounded to an integer.
type historySeries struct {
	instance string
	base     float64
	swing    float64
	climb    float64
	whole    bool
}

// one is a single unsplit series.
func one(base, swing float64) []historySeries {
	return []historySeries{{base: base, swing: swing}}
}

// count is a single unsplit count.
func count(base, swing float64) []historySeries {
	return []historySeries{{base: base, swing: swing, whole: true}}
}

// zero is a single unsplit series that reads 0 the whole hour: a failure or a
// queue that is healthy.
func zero() []historySeries { return []historySeries{{}} }

// consoleRoutes is the routes a console polling platform health calls, each
// with its typical slowest response in milliseconds, read off a live lab. A
// capture lab has no outpost, so these are the routes its server serves.
var consoleRoutes = []struct {
	route string
	ms    float64
}{
	{"GET /api/v1/views/platform 2xx", 10.6},
	{"GET /api/v1/views/platform/simulation 2xx", 1.8},
	{"GET /api/v1/auth/me 2xx", 1.6},
	{"GET /api/v1/auth/me/notifications 2xx", 2.4},
	{"GET /api/v1/auth/status 2xx", 0.5},
	{"GET /api/v1/settings/me 2xx", 2},
	{"GET /api/v1/simulation 2xx", 2.3},
	{"GET /api/v1/systems 2xx", 11.8},
	{"GET /api/v1/views/fleet 2xx", 11.2},
	{"GET /api/v1/components 2xx", 24},
}

// sparklineReads is the sample reads one load of platform health makes, one
// per sparkline, with its typical slowest response in milliseconds.
var sparklineReads = struct {
	route string
	count float64
	ms    float64
}{"GET /api/v1/components/{name}/metrics/{metric}/samples 2xx", 47, 33.6}

// retentionLaneNames is every lane a retention pass reports, as the pass names
// them (bus.retentionLanes): the sample lanes, the trend lane, then each log
// table's bands.
func retentionLaneNames() []string {
	lanes := []string{"metric", "property", "metric_trend", "property_state_trend"}
	for _, table := range []string{"log_line", "outpost_log"} {
		for _, band := range logline.RetentionBands() {
			lanes = append(lanes, table+"/"+band)
		}
	}
	return lanes
}

// platformHistory is the hour each server panel key draws, keyed by metric
// key. Every value is a healthy capture lab's: failures and queues read 0, the
// pool holds a connection of its size, and with no outpost nothing is ingested.
// The sizes are measured instead (platformHistoryMeasured). A key on a panel
// that is in none of the three fails
// TestPlatformHistoryCoversEveryServerPanelKey.
var platformHistory = func() map[string][]historySeries {
	h := map[string][]historySeries{
		writerclass.DBPoolAcquired:     count(0.3, 1),
		writerclass.DBPoolMax:          count(12, 0),
		writerclass.DBPoolAcquireCount: count(120, 0.3),
		writerclass.DBPoolWaitCount:    zero(),
		writerclass.DBPoolWaitDuration: zero(),
		// The database's side: the lab's server and a few sessions against
		// a stock 100 connections less the 3 reserved, nothing left open.
		writerclass.DBConnectionCount:                  count(9, 0.15),
		writerclass.DBConnectionLimit:                  count(97, 0),
		writerclass.DBConnectionIdleInTransactionCount: zero(),
		writerclass.DBTransactionOldestAge:             {{base: 0.2, swing: 0.5}},
		writerclass.CalcPendingDepth:                   zero(),
		writerclass.RuleEvaluationFailureCount:         zero(),
		writerclass.RuleEvaluationMarkFailureCount:     zero(),
		writerclass.EvalWakePublishCount:               zero(),
		writerclass.EvalWakePublishFailureCount:        zero(),
		writerclass.EvalWakeOverCapCount:               zero(),
		writerclass.EvalWakeReceivedCount:              zero(),
		writerclass.EvalMarkOldestAge:                  zero(),
		writerclass.EvalPassLag:                        zero(),
		writerclass.EvalPassCount:                      count(60, 0),
		writerclass.EvalEvaluatedCount:                 count(40, 0.2),
		writerclass.EvalSkippedCount:                   count(300, 0.1),
		writerclass.OutboxQueuedDepth:                  zero(),
		writerclass.OutboxDueAge:                       zero(),
		writerclass.IngestLaneBusy:                     zero(),
		writerclass.SeriesBytes:                        one(1150, 0.02),
		// The sweep ticks every 5 s, so a healthy lab's age runs 0 to 5.
		writerclass.RuleSweepAge:              one(2.5, 0.4),
		writerclass.RetentionPassFailureCount: zero(),
		writerclass.RetentionWindowDays:       {{instance: "metric", base: 14, whole: true}},
	}
	// A lightly loaded lab's queues (#3281): each is busy a few percent of
	// its workers.
	for _, q := range []struct {
		name            string
		rate, serviceMS float64
		workers         float64
	}{
		{"ingest", 0.2, 40, 4}, {"calc_tick", 1, 12, 1}, {"outbox", 0.01, 80, 1}, {"database_pool", 30, 3, 10},
		{"evaluation:component_event", 6, 2, 1}, {"evaluation:system_event", 1, 3, 1},
		{"evaluation:component_calc", 4, 4, 1}, {"evaluation:system_calc", 0.5, 5, 1},
	} {
		h[writerclass.QueueArrivalRate] = append(h[writerclass.QueueArrivalRate], historySeries{instance: q.name, base: q.rate, swing: 0.2})
		h[writerclass.QueueServiceTime] = append(h[writerclass.QueueServiceTime], historySeries{instance: q.name, base: q.serviceMS, swing: 0.15})
		h[writerclass.QueueWorkers] = append(h[writerclass.QueueWorkers], historySeries{instance: q.name, base: q.workers, whole: true})
		h[writerclass.QueueUtilization] = append(h[writerclass.QueueUtilization], historySeries{instance: q.name, base: q.rate * q.serviceMS / 1000 / q.workers, swing: 0.2})
		// The forecast sits a little over the measured load and no queue is
		// climbing, so the trend reads a year (capacity.MaxSaturationDays).
		h[writerclass.QueueForecastUtilization] = append(h[writerclass.QueueForecastUtilization], historySeries{instance: q.name, base: q.rate * q.serviceMS / 1000 / q.workers * 1.1, swing: 0.1})
		h[writerclass.QueueSaturationDays] = append(h[writerclass.QueueSaturationDays], historySeries{instance: q.name, base: capacity.MaxSaturationDays})
	}
	// The platform's own rules' share of those evaluations (#3281): the
	// server's and the outposts' health, a component event rule each, about
	// one a second; no calc or system rule of the platform's.
	for _, k := range []struct {
		name string
		n    float64
	}{{"evaluation:component_event", 60}, {"evaluation:system_event", 0}, {"evaluation:component_calc", 0}, {"evaluation:system_calc", 0}} {
		h[writerclass.EvalPlatformEvaluatedCount] = append(h[writerclass.EvalPlatformEvaluatedCount], historySeries{instance: k.name, base: k.n, swing: 0.1, whole: true})
	}
	for _, r := range consoleRoutes {
		h[writerclass.HTTPRequestDurationMax] = append(h[writerclass.HTTPRequestDurationMax], historySeries{instance: r.route, base: r.ms, swing: 0.3})
		h[writerclass.HTTPRequestCount] = append(h[writerclass.HTTPRequestCount], historySeries{instance: r.route, base: 1.2, swing: 0.4, whole: true})
	}
	h[writerclass.HTTPRequestDurationMax] = append(h[writerclass.HTTPRequestDurationMax], historySeries{instance: sparklineReads.route, base: sparklineReads.ms, swing: 0.3})
	h[writerclass.HTTPRequestCount] = append(h[writerclass.HTTPRequestCount], historySeries{instance: sparklineReads.route, base: sparklineReads.count, swing: 0.1, whole: true})
	for _, lane := range retentionLaneNames() {
		h[writerclass.RetentionDeletedCount] = append(h[writerclass.RetentionDeletedCount], historySeries{instance: lane})
		h[writerclass.RetentionBehind] = append(h[writerclass.RetentionBehind], historySeries{instance: lane})
	}
	// Each sweep passes twice a report window on a healthy lab.
	for _, sweep := range writerclass.Sweeps {
		h[writerclass.SweepCount] = append(h[writerclass.SweepCount], historySeries{instance: sweep, base: 2, whole: true})
		h[writerclass.SweepFailureCount] = append(h[writerclass.SweepFailureCount], historySeries{instance: sweep})
	}
	for _, c := range []string{"metric_trend compaction", "metric_block compaction", "property_state_trend compaction"} {
		h[writerclass.RetentionBehind] = append(h[writerclass.RetentionBehind], historySeries{instance: c})
	}
	return h
}()

// platformHistoryMeasured is each server panel key whose hour is anchored on
// what the database measures as the seed runs (RetentionStatus, the read the
// retention pass reports from), so the hour ends on the size the server's
// next pass writes and draws no cliff into it.
var platformHistoryMeasured = map[string]bool{
	writerclass.MetricOldestDayAge: true,
	writerclass.DBSize:             true,
	writerclass.TableBytes:         true,
}

// windowUnwritten is why a window key a capture lab never writes is left out:
// with no outpost, nothing is ingested or pushed and no query runs slow, and a
// window key past two report windows reads "not reported" however much
// history it has, so a seeded hour of it would never draw.
const windowUnwritten = "a window key no capture lab writes: it reads not reported once its newest sample is two report windows old, so a seeded hour would never draw"

// platformHistoryExempt is each server panel key the history leaves to the
// server, and why.
var platformHistoryExempt = map[string]string{
	writerclass.DBSlowQueryCount:     windowUnwritten,
	writerclass.IngestLag:            windowUnwritten,
	writerclass.IngestLagMax:         windowUnwritten,
	writerclass.IngestBatchCount:     windowUnwritten,
	writerclass.IngestSampleCount:    windowUnwritten,
	writerclass.IngestBusyReplyCount: windowUnwritten,
	writerclass.PushLaneRefusalCount: windowUnwritten,
	writerclass.PushLanePublishCount: windowUnwritten,
	writerclass.PushLaneTurnWaitP99:  windowUnwritten,
	writerclass.PushLaneTurnWaitMax:  windowUnwritten,
	// An outpost's bus requests and the telemetry acks of its batches.
	writerclass.BusRequestCount:             windowUnwritten,
	writerclass.BusRequestFailureCount:      windowUnwritten,
	writerclass.BusTelemetryAckFailureCount: windowUnwritten,
	// The per-rule and per-task figures are named by an id only the lab's
	// own estate has (#3281), so no seeded hour can name one.
	writerclass.EvalRuleDuration:       namedByEstate,
	writerclass.EvalRuleEvaluatedCount: namedByEstate,
	writerclass.EvalTailDuration:       namedByEstate,
	writerclass.EvalTailEvaluatedCount: namedByEstate,
	writerclass.TaskPollSamples:        namedByEstate,
	writerclass.TaskPollCount:          namedByEstate,
	writerclass.TaskTailPollSamples:    namedByEstate,
	writerclass.TaskTailPollCount:      namedByEstate,
}

// namedByEstate is why a per-rule or per-task key is left out of the seeded
// hour: its instance is an id minted when the lab's estate is built.
const namedByEstate = "named by a rule or task id the lab's estate mints, so a seeded hour cannot name one"

// measuredHistory is the hour of the sizes and the oldest partition's age,
// anchored on status, ending at end. A size climbs a tenth into the figure
// measured, a young lab's growth, so the little it grows between the measure
// and the server's next live sample is small against the line's own rise;
// the age is read off the oldest partition at each minute.
func measuredHistory(status storage.RetentionStatus, end time.Time) map[string][]historySeries {
	h := map[string][]historySeries{
		writerclass.DBSize: {{base: float64(status.DatabaseBytes), climb: 0.1, whole: true}},
	}
	for _, table := range slices.Sorted(maps.Keys(status.TableBytes)) {
		h[writerclass.TableBytes] = append(h[writerclass.TableBytes],
			historySeries{instance: table, base: float64(status.TableBytes[table]), climb: 0.1, whole: true})
	}
	if len(status.Partitions) > 0 {
		// The newest minute is a minute before end; the oldest is the
		// hour's span of a day before that.
		age := end.Add(-time.Minute).Sub(status.Partitions[0].From).Hours() / 24
		span := float64(PlatformHistoryMinutes-1) / (24 * 60)
		if age > 0 {
			h[writerclass.MetricOldestDayAge] = []historySeries{{base: age, climb: span / age}}
		}
	}
	return h
}

// historyValue is series s's value in minute i of n, oldest first: the base,
// raised toward the newest minute by the climb, swung by a jitter hashed from
// the series and the minute, so a line reads like a lab's noise rather than a
// wave, two series do not move in step, and two runs draw the same line.
// Never negative.
func historyValue(key string, s historySeries, i, n int) float64 {
	f := 0.0
	if n > 1 {
		f = float64(i-(n-1)) / float64(n-1)
	}
	h := fnv.New32a()
	fmt.Fprintf(h, "%s\x00%s\x00%d", key, s.instance, i)
	jitter := float64(h.Sum32()%2001)/1000 - 1
	v := s.base * (1 + s.climb*f) * (1 + s.swing*jitter)
	if s.whole {
		v = math.Round(v)
	}
	return math.Max(v, 0)
}

// SeedPlatformHistory lands an hour of the named server's platform figures,
// a sample a minute per key and instance a server panel reads, on its
// platform component, ending at the minute before now. It is for a capture
// lab only (lab --platform-history, #1790): a learner's lab reads the figures
// its own server measured. The seeded samples are their own sentinel, so a
// second run writes nothing.
func SeedPlatformHistory(ctx context.Context, gw storage.Gateway, identity string, now time.Time) error {
	component, err := gw.EnsureServerComponent(ctx, identity)
	if err != nil {
		return fmt.Errorf("platform history: server component: %w", err)
	}
	prior, err := gw.ListMetricSeries(ctx, "component", component, writerclass.DBPoolMax, 0, 100000)
	if err != nil {
		return fmt.Errorf("platform history: read sentinel: %w", err)
	}
	for _, s := range prior {
		if s.Source == platformHistorySource {
			return nil
		}
	}
	end := now.Truncate(time.Minute)
	if err := gw.RecordPlatformMetrics(ctx, historyRows(component, platformHistory, end)); err != nil {
		return fmt.Errorf("platform history: record: %w", err)
	}
	// The sizes are measured after the rest of the hour lands, so the bytes
	// it took are in the figure the measured hour ends on.
	status, err := gw.RetentionStatus(ctx)
	if err != nil {
		return fmt.Errorf("platform history: measure sizes: %w", err)
	}
	if err := gw.RecordPlatformMetrics(ctx, historyRows(component, measuredHistory(status, end), end)); err != nil {
		return fmt.Errorf("platform history: record sizes: %w", err)
	}
	return nil
}

// historyRows is history's samples on component, a minute apart, the newest
// a minute before end.
func historyRows(component string, history map[string][]historySeries, end time.Time) []storage.PlatformMetric {
	var rows []storage.PlatformMetric
	for _, key := range slices.Sorted(maps.Keys(history)) {
		for _, s := range history[key] {
			for i := range PlatformHistoryMinutes {
				rows = append(rows, storage.PlatformMetric{
					ComponentID: component, Key: key, Instance: s.instance,
					Value:  historyValue(key, s, i, PlatformHistoryMinutes),
					TS:     end.Add(-time.Duration(PlatformHistoryMinutes-i) * time.Minute),
					Source: platformHistorySource,
				})
			}
		}
	}
	return rows
}

// PlatformHistoryKeys is every key the history can write, sorted.
func PlatformHistoryKeys() []string {
	keys := slices.Collect(maps.Keys(platformHistory))
	for k := range platformHistoryMeasured {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// PlatformHistorySeries is every (key, instance) the history writes into a
// database that measures status at now.
func PlatformHistorySeries(status storage.RetentionStatus, now time.Time) [][2]string {
	history := maps.Clone(platformHistory)
	maps.Copy(history, measuredHistory(status, now.Truncate(time.Minute)))
	var out [][2]string
	for _, k := range slices.Sorted(maps.Keys(history)) {
		for _, s := range history[k] {
			out = append(out, [2]string{k, s.instance})
		}
	}
	return out
}
