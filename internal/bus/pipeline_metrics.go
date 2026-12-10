package bus

import (
	"context"
	"github.com/hyperscaleav/omniglass/internal/capacity"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/delivery"
	"github.com/hyperscaleav/omniglass/internal/platformmetric"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
	ogv1 "github.com/hyperscaleav/omniglass/proto/og/v1"
)

// The server's pipeline, measured from inside (#1628): how far behind ingest
// lands, how deep the telemetry consumer and the calc and outbox queues run,
// whether the bus request-reply paths fail, all recorded through the
// process's platformmetric.Recorder (#1627) and landed on the server's
// platform component once a report window. A failure count always has its
// attempts beside it (ingest-batch-count, bus-request-count, sweep-count), so
// every loss figure reads as a ratio where 0 is healthy; the push lane's
// refusals stand beside push-lane-publish-count the same way.

// pipelineMetrics is the bus's handle on the recorder. Its zero value records
// nothing, so a Server built without one (a fixture) instruments as a no-op.
type pipelineMetrics struct{ rec *platformmetric.Recorder }

// count adds n to a window count; a count of nothing is no activity.
func (m pipelineMetrics) count(key, instance string, n float64) {
	if m.rec != nil && n > 0 {
		m.rec.Count(key, instance, n)
	}
}

func (m pipelineMetrics) mean(key, instance string, v float64) {
	if m.rec != nil {
		m.rec.Mean(key, instance, v)
	}
}

func (m pipelineMetrics) max(key, instance string, v float64) {
	if m.rec != nil {
		m.rec.Max(key, instance, v)
	}
}

func (m pipelineMetrics) quantile(key, instance string, q float64, d time.Duration) {
	if m.rec != nil {
		m.rec.Quantile(key, instance, q, d)
	}
}

// pushTurn records one caller's wait for the push lane's publish turn
// (#1746): a publish, a refusal when the wait ran out, and the wait toward
// the window's p99 and max in milliseconds, a refusal's whole bound included.
// A wait its caller abandoned folds into the wait alone: it neither took the
// turn nor was answered 503, but the pusher still waited on the lane.
func (m pipelineMetrics) pushTurn(t delivery.Turn) {
	m.quantile(writerclass.PushLaneTurnWaitP99, "", 0.99, t.Wait)
	m.max(writerclass.PushLaneTurnWaitMax, "", float64(t.Wait)/float64(time.Millisecond))
	if t.Abandoned {
		return
	}
	m.count(writerclass.PushLanePublishCount, "", 1)
	m.failure(writerclass.PushLaneRefusalCount, "", t.Refused)
}

// failure counts one attempt's failure, 1 when it failed and 0 when it did
// not. Counted even at zero, unlike a quiet count: a window of attempts lands
// its failures beside them, so the pair reads "0 / n", healthy, rather than a
// failure figure never reported (#1769).
func (m pipelineMetrics) failure(key, instance string, failed bool) {
	if m.rec == nil {
		return
	}
	n := 0.0
	if failed {
		n = 1
	}
	m.rec.Count(key, instance, n)
}

func (m pipelineMetrics) gauge(key, instance string, v float64) {
	if m.rec != nil {
		m.rec.Gauge(key, instance, v)
	}
}

// landing is what one committed batch carried, for its lag: how many samples
// across its typed lanes and its groups', and the newest and oldest of their
// timestamps. A sample with no ts on it, its group or its batch counts as
// throughput but not toward lag (the insert stamps it at ingest, so it was
// never late).
type landing struct {
	samples        int
	newest, oldest time.Time
}

func (l *landing) observe(ts time.Time) {
	l.samples++
	if ts.IsZero() {
		return
	}
	if l.oldest.IsZero() || ts.Before(l.oldest) {
		l.oldest = ts
	}
	if ts.After(l.newest) {
		l.newest = ts
	}
}

// lanes observes the typed samples b carries under the same ts rule its
// rows land by (sampleTime): b is a batch, or one group's view of its tick
// (groupView).
func (l *landing) lanes(b *ogv1.TelemetryBatch) {
	for _, s := range b.GetMetrics() {
		l.observe(sampleTime(b, s.GetTs()))
	}
	for _, s := range b.GetProperties() {
		l.observe(sampleTime(b, s.GetTs()))
	}
	for _, s := range b.GetEvents() {
		l.observe(sampleTime(b, s.GetTs()))
	}
}

// batchLanding reads a batch's landing: its own lanes and every group's.
// Pure.
func batchLanding(ev *ogv1.TelemetryBatch) landing {
	var l landing
	l.lanes(ev)
	for _, g := range ev.GetGroups() {
		l.lanes(groupView(ev, g))
	}
	return l
}

// observeLanding records a committed batch's lag at now, its landing time:
// the window mean of ingest-lag over each batch's newest and oldest sample,
// the window max of ingest-lag-max over its oldest, and its samples into
// ingest-sample-count. The lag is server time minus the sample's ts, so a
// outpost clock ahead of the server reads short (even negative) and one behind
// reads long: kept as read, the skew is the clock's to fix (#419). A batch
// with no samples observes nothing.
func observeLanding(m pipelineMetrics, now time.Time, l landing) {
	if l.samples == 0 {
		return
	}
	m.count(writerclass.IngestSampleCount, "", float64(l.samples))
	if l.oldest.IsZero() {
		return
	}
	m.mean(writerclass.IngestLag, "", now.Sub(l.newest).Seconds())
	m.mean(writerclass.IngestLag, "", now.Sub(l.oldest).Seconds())
	m.max(writerclass.IngestLagMax, "", now.Sub(l.oldest).Seconds())
}

// committed records a batch whose transaction has just landed it: one more
// batch, the samples it landed and their lag, at the moment it committed. A
// batch its receipt held to a no-op (LandResult.Landed false: a redelivery or
// a replay) landed nothing and is never recorded, and an outpost tick's landing
// is only its groups that landed, never one the fence or the gateway dropped.
func (s *Server) committed(l landing) {
	s.metrics.count(writerclass.IngestBatchCount, "", 1)
	observeLanding(s.metrics, time.Now(), l)
}

// drop terminates a telemetry batch and counts its items as lost at the
// server's hop (#1659). An undecodable batch has no items it can name, so it
// counts none; the ledger reads its items missing.
func (s *Server) drop(msg interface{ Term() error }, items map[delivery.Kind]int) {
	_ = msg.Term()
	s.flow.Lost(items)
}

// settled counts a landing's items at the server's hop (#1659): the store's
// outcome for a batch that landed, and for one its receipt held (a copy an
// earlier delivery landed), every item in and out, so a redelivery reads no
// loss.
func (s *Server) settled(ev *ogv1.TelemetryBatch, res storage.LandResult) {
	if res.Landed {
		s.flow.Landed(res.Outcome)
		return
	}
	s.flow.Delivered(delivery.BatchItems(ev))
}

// The request-reply paths, the instances of bus-request-count and
// bus-request-failure-count.
const (
	requestHeartbeat     = "heartbeat"
	requestCommandPull   = "command-pull"
	requestCommandReport = "command-report"
)

// request records one request on path, and whether it failed.
func (s *Server) request(path string, err error) {
	s.metrics.count(writerclass.BusRequestCount, path, 1)
	s.metrics.failure(writerclass.BusRequestFailureCount, path, err != nil)
}

// failOnce says when a failing path's warning is news: the first failure for
// a key, and not again until that key has succeeded, so an outpost heartbeating
// into a database that is down logs once, not every beat.
type failOnce struct {
	mu      sync.Mutex
	failing map[string]bool
}

// failed marks key failing, true when it was not already.
func (f *failOnce) failed(key string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failing[key] {
		return false
	}
	if f.failing == nil {
		f.failing = map[string]bool{}
	}
	f.failing[key] = true
	return true
}

// ok clears key, so its next failure is news again.
func (f *failOnce) ok(key string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.failing, key)
}

// heartbeatFailLog is the warning an outpost's heartbeat write failure logs, once
// per run of failures.
const heartbeatFailLog = "heartbeat not recorded, the outpost may read as silent"

// warnRelease says why outpost is refused, once until it runs the server's
// release.
func (s *Server) warnRelease(outpost, reason string) {
	if s.releaseRefused.failed(outpost) {
		slog.Warn("outpost refused", "facility", "bus", "outpost", outpost, "reason", reason)
	}
}

// recordHeartbeat records outpost's heartbeat, counting it and its failure.
func (s *Server) recordHeartbeat(ctx context.Context, outpost, release string) {
	// The server's own collection has no outpost row to stamp, and runs the
	// server's release: it has no silence for a check-in age to measure.
	if storage.IsServerToken(outpost) {
		s.request(requestHeartbeat, nil)
		return
	}
	if reason := collection.ReleaseRefusal(s.release, release); reason != "" {
		s.warnRelease(outpost, reason)
	} else {
		s.releaseRefused.ok(outpost)
	}
	err := s.store.RecordHeartbeat(ctx, outpost, release)
	s.request(requestHeartbeat, err)
	if err != nil {
		if s.heartbeatFail.failed(outpost) {
			slog.Warn(heartbeatFailLog, "facility", "bus", "outpost", outpost, "error", err.Error())
		}
		return
	}
	s.heartbeatFail.ok(outpost)
}

// sweep runs one sweep, recording its duration, that it ran, and whether it
// failed. It returns the sweep's error.
func (s *Server) sweep(name string, run func() error) error {
	start := time.Now()
	err := run()
	s.metrics.mean(writerclass.SweepDuration, name, float64(time.Since(start))/float64(time.Millisecond))
	s.metrics.count(writerclass.SweepCount, name, 1)
	s.metrics.failure(writerclass.SweepFailureCount, name, err != nil)
	return err
}

// worklistOutcomes names each worklist pull outcome, bus-worklist-pull-count's
// instances, in WorklistCounts order.
var worklistOutcomes = []string{"served", "read-failed", "oversize", "respond-failed", "expired", "abandoned", "busy"}

func (c WorklistCounts) values() []int64 {
	return []int64{c.Served, c.ReadFailed, c.Oversize, c.RespondFailed, c.Expired, c.Abandoned, c.Busy}
}

// worklistDeltas is each outcome's count between two reads of the running
// totals: the window's own, never negative (a lower read is a fresh tally,
// not activity), and only the outcomes that moved. Pure.
func worklistDeltas(prev, cur WorklistCounts) map[string]int64 {
	out := map[string]int64{}
	p, c := prev.values(), cur.values()
	for i, name := range worklistOutcomes {
		if d := c[i] - p[i]; d > 0 {
			out[name] = d
		}
	}
	return out
}

// worklistSampler counts each window's worklist pulls by outcome from read,
// the server's running totals, keeping the last read so each window counts
// only its own.
func worklistSampler(read func() WorklistCounts) func(pipelineMetrics) {
	prev := read()
	return func(m pipelineMetrics) {
		cur := read()
		for name, d := range worklistDeltas(prev, cur) {
			m.count(writerclass.BusWorklistPullCount, name, float64(d))
		}
		prev = cur
	}
}

// busySampler counts each window's busy replies (requests the landing pool
// answered busy, #3302) from read, the server's running total, keeping the last
// read so each window counts only its own. It writes the count even at 0, as a
// failure count is, so every report window carries the figure.
func busySampler(read func() int64) func(pipelineMetrics) {
	prev := read()
	return func(m pipelineMetrics) {
		cur := read()
		if m.rec != nil {
			m.rec.Count(writerclass.IngestBusyReplyCount, "", float64(max(cur-prev, 0)))
		}
		prev = cur
	}
}

// poolBusy is the fraction of the landing pool's capacity (slots landings at
// once, over wall) the landings held between two readings of its tally
// (#3300). Pure.
func poolBusy(prev, cur LaneTally, slots int, wall time.Duration) float64 {
	if slots < 1 {
		return 0
	}
	return platformmetric.BusyFraction(max(cur.Busy-prev.Busy, 0), wall*time.Duration(slots))
}

// Sampler is the bus's window-close reading for a platformmetric.Reporter:
// the landing pool's busy fraction and the busy replies it answered, the
// window's worklist pulls by outcome and
// its largest worklist reply.
func (s *Server) Sampler() platformmetric.Sampler {
	worklist := worklistSampler(s.WorklistCounts)
	busy := busySampler(s.IngestBusy)
	wake := wakeSampler(s.WakeCounts)
	evals := s.evals.Sampler()
	prevPool, prevAt := s.landBusy.read(), time.Now()
	return func(ctx context.Context, r *platformmetric.Recorder) {
		m := pipelineMetrics{r}
		worklist(m)
		busy(m)
		wake(m)
		now := time.Now()
		pool := s.landBusy.read()
		m.gauge(writerclass.IngestLaneBusy, "", poolBusy(prevPool, pool, s.IngestSlots(), now.Sub(prevAt)))
		prevPool, prevAt = pool, now
		for _, b := range s.WorklistReplyBytes() {
			m.max(writerclass.BusWorklistReplyBytesMax, "", float64(b))
		}
		m.gauge(writerclass.RuleSweepAge, "", s.sweepClock.Age(now).Seconds())
		evalLagSample(ctx, s.store, m)
		for _, rd := range s.flow.Take().Readings() {
			m.gauge(rd.Key, rd.Instance, rd.Value)
		}
		evals(ctx, r)
		s.polls.Take().Write(r, platformmetric.TaskCostKeys, 1)
	}
}

// RegisterQueues adds the server's measured queues to q (#3281): the ingest
// pool (a batch landed is an arrival, the time it held a landing slot its
// service, the slots its workers), the evaluation queue of each rule kind
// (from the pipeline's cost reports; the pipeline serves on one goroutine)
// and the calc tick (a pass is an arrival, its duration the service, one
// worker).
func (s *Server) RegisterQueues(q *platformmetric.Queues) {
	q.Register(capacity.QueueIngest, func() platformmetric.QueueTally {
		t := s.landBusy.read()
		return platformmetric.QueueTally{Arrivals: t.Batches, Service: t.Busy, Workers: s.IngestSlots()}
	})
	s.evals.Register(q, storage.PipelineWorkers)
	q.Register(capacity.QueueCalcTick, func() platformmetric.QueueTally {
		t := s.calcBusy.read()
		return platformmetric.QueueTally{Arrivals: t.Batches, Service: t.Busy, Workers: 1}
	})
}

// passAccount sums what one pass of the evaluation pipeline evaluated and
// passed over (#3363). It is the pass's storage.EvalAccount; evaluations run
// on the pass's goroutine, but a mutex keeps it honest for any that do not.
type passAccount struct {
	mu                 sync.Mutex
	evaluated, skipped int
	// fwd also receives each cost: the server's ledger of the pipeline's
	// work (#3281).
	fwd storage.EvalAccount
}

func (a *passAccount) Evaluated(c storage.EvalCost) {
	if a.fwd != nil {
		a.fwd.Evaluated(c)
	}
	a.mu.Lock()
	a.evaluated += c.Evaluations
	a.skipped += c.Skips
	a.mu.Unlock()
}

// record counts a completed pass and its evaluations and skips toward the
// window. The pass counts even when it did nothing, so a window's passes read
// as the denominator of the other two.
func (a *passAccount) record(m pipelineMetrics) {
	a.mu.Lock()
	ev, sk := a.evaluated, a.skipped
	a.mu.Unlock()
	m.count(writerclass.EvalPassCount, "", 1)
	m.count(writerclass.EvalEvaluatedCount, "", float64(ev))
	m.count(writerclass.EvalSkippedCount, "", float64(sk))
}

// evalLagStore is the store's reads of the evaluation pipeline's lag.
type evalLagStore interface {
	OldestDueMarkAges(ctx context.Context) (map[string]time.Duration, error)
	PartitionPassLags(ctx context.Context) (map[int]time.Duration, error)
}

// evalLagReadTimeout bounds each evaluation-lag read, as the server's other
// samplers bound theirs, so a database that stops answering costs only that
// read's gauges for the window and never stalls the reporter.
const evalLagReadTimeout = 5 * time.Second

// evalLagSample gauges, at a window's close, the age of the oldest unspent due
// mark of each kind and each partition's pass lag (#3363). A read that fails
// says nothing that window: a database that cannot answer must not read as a
// caught-up evaluator.
func evalLagSample(ctx context.Context, store any, m pipelineMetrics) {
	st, ok := store.(evalLagStore)
	if !ok {
		return
	}
	if ages, err := boundedLagRead(ctx, st.OldestDueMarkAges); err == nil {
		for _, kind := range storage.MarkKinds() {
			m.gauge(writerclass.EvalMarkOldestAge, kind, ages[kind].Seconds())
		}
	}
	if lags, err := boundedLagRead(ctx, st.PartitionPassLags); err == nil {
		for part, lag := range lags {
			m.gauge(writerclass.EvalPassLag, strconv.Itoa(part), lag.Seconds())
		}
	}
}

// boundedLagRead runs one evaluation-lag read under evalLagReadTimeout.
func boundedLagRead[T any](ctx context.Context, read func(context.Context) (T, error)) (T, error) {
	ctx, cancel := context.WithTimeout(ctx, evalLagReadTimeout)
	defer cancel()
	return read(ctx)
}
