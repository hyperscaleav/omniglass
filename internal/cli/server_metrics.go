package cli

import (
	"context"
	"log/slog"
	"time"

	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/notifier"
	"github.com/hyperscaleav/omniglass/internal/platformmetric"
	"github.com/hyperscaleav/omniglass/internal/settings"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// settingsReadTimeout bounds one read of a platform setting the server's
// self-report takes, so a stalled database costs the read its default.
const settingsReadTimeout = 5 * time.Second

// serverMetricsStore is what the server's self-report reads and writes; the
// gateway is one.
type serverMetricsStore interface {
	platformmetric.Store
	CollectionSettings(ctx context.Context) (settings.CollectionSettings, error)
	DatabaseSettings(ctx context.Context) (settings.DatabaseSettings, error)
	PoolStat() storage.PoolStat
	OutboxStatus(ctx context.Context) (storage.OutboxStatus, error)
	ConnectionStatus(ctx context.Context) (storage.ConnectionStatus, error)
	DatabaseSize(ctx context.Context) (int64, error)
}

// serverMetrics is the server's measure of itself (#1627): the recorder the
// API's request middleware and the slow-query tracer count into, and the
// tracer, which is built before the gateway it is installed on.
type serverMetrics struct {
	rec    *platformmetric.Recorder
	tracer *storage.SlowQueryTracer
}

// newServerMetrics is a recorder and a tracer that counts each slow query
// into it, logging to log.
func newServerMetrics(log *slog.Logger, now func() time.Time) *serverMetrics {
	rec := platformmetric.NewRecorder(now)
	return &serverMetrics{
		rec:    rec,
		tracer: storage.NewSlowQueryTracer(log, now, func() { rec.Count(writerclass.DBSlowQueryCount, "", 1) }),
	}
}

// applySlowQuery moves the tracer to database.slow_query_ms. A setting that
// cannot be read keeps the threshold the tracer has.
func (m *serverMetrics) applySlowQuery(ctx context.Context, gw serverMetricsStore) {
	ctx, cancel := context.WithTimeout(ctx, settingsReadTimeout)
	defer cancel()
	s, err := gw.DatabaseSettings(ctx)
	if err != nil {
		return
	}
	m.tracer.SetThreshold(time.Duration(s.SlowQueryMS) * time.Millisecond)
}

// serverReportWindow is the collection report window, as the webhook receiver
// arms on: collection.report_seconds, else a minute when it cannot be read.
func serverReportWindow(ctx context.Context, gw serverMetricsStore) time.Duration {
	ctx, cancel := context.WithTimeout(ctx, settingsReadTimeout)
	defer cancel()
	s, err := gw.CollectionSettings(ctx)
	if err != nil || s.ReportSeconds <= 0 {
		return time.Minute
	}
	return time.Duration(s.ReportSeconds) * time.Second
}

// reporter lands the recorder's windows on the server's component: each
// window it gauges the pool, the database's own connections, the outbox, the database's size (#1985), the
// process's runtime and the disk holding dataDir (#1707), runs the samplers it is handed (the bus's, #1628),
// and re-reads the slow-query setting, so a change to it takes within a
// window without a restart.
func (m *serverMetrics) reporter(gw serverMetricsStore, componentID, dataDir string, log *slog.Logger, samplers ...platformmetric.Sampler) *platformmetric.Reporter {
	all := append([]platformmetric.Sampler{
		platformmetric.PoolSampler(gw.PoolStat),
		platformmetric.RuntimeSampler(platformmetric.ReadProcess),
		platformmetric.DiskSampler(dataDir, platformmetric.ReadDisk, log),
		outboxSampler(gw),
		connectionSampler(gw),
		dbSizeSampler(gw),
		func(ctx context.Context, _ *platformmetric.Recorder) { m.applySlowQuery(ctx, gw) },
	}, samplers...)
	return platformmetric.NewReporter(m.rec, gw, componentID,
		func(ctx context.Context) time.Duration { return serverReportWindow(ctx, gw) },
		log, all...)
}

// outboxSampler gauges the notification outbox each window (#1628): its
// queued depth and how long its oldest due row has waited. A read that fails
// says nothing that window.
func outboxSampler(gw serverMetricsStore) platformmetric.Sampler {
	return func(ctx context.Context, r *platformmetric.Recorder) {
		ctx, cancel := context.WithTimeout(ctx, settingsReadTimeout)
		defer cancel()
		st, err := gw.OutboxStatus(ctx)
		if err != nil {
			return
		}
		r.Gauge(writerclass.OutboxQueuedDepth, "", float64(st.Queued))
		r.Gauge(writerclass.OutboxDueAge, "", st.DueAge.Seconds())
	}
}

// connectionSampler gauges the database's side of its connections each window
// (#1980): the backends held against the limit that admits clients, the ones
// idle in a transaction, and the oldest open transaction's age in seconds. A
// read that fails says nothing that window: a database out of connections is
// the one that cannot answer, and a zero would read as healthy.
func connectionSampler(gw serverMetricsStore) platformmetric.Sampler {
	return func(ctx context.Context, r *platformmetric.Recorder) {
		ctx, cancel := context.WithTimeout(ctx, settingsReadTimeout)
		defer cancel()
		st, err := gw.ConnectionStatus(ctx)
		if err != nil {
			return
		}
		r.Gauge(writerclass.DBConnectionCount, "", float64(st.Held))
		r.Gauge(writerclass.DBConnectionLimit, "", float64(st.Limit))
		r.Gauge(writerclass.DBConnectionIdleInTransactionCount, "", float64(st.IdleInTransaction))
		r.Gauge(writerclass.DBTransactionOldestAge, "", st.OldestTransactionAge.Seconds())
	}
}

// dbSizeSampler gauges the database's on-disk bytes each window (#1985), so
// a trend rule reads its growth at the report window's grain. A read that
// fails says nothing that window.
func dbSizeSampler(gw serverMetricsStore) platformmetric.Sampler {
	return func(ctx context.Context, r *platformmetric.Recorder) {
		ctx, cancel := context.WithTimeout(ctx, settingsReadTimeout)
		defer cancel()
		n, err := gw.DatabaseSize(ctx)
		if err != nil {
			return
		}
		r.Gauge(writerclass.DBSize, "", float64(n))
	}
}

// queueSampler measures the five queues the capacity model reads (#3281):
// the bus's ingest pool, evaluation per rule kind and calc tick, the
// notification outbox (a row delivered is an arrival, its delivery the
// service, one worker) and the database pool (a connection use is an
// arrival, the time it was held the service, the pool's size the workers).
func queueSampler(gw interface{ PoolStat() storage.PoolStat }, busSrv interface{ RegisterQueues(*platformmetric.Queues) }, notif interface {
	Tally() (int64, time.Duration)
}) platformmetric.Sampler {
	q := platformmetric.NewQueues()
	busSrv.RegisterQueues(q)
	q.Register(capacity.QueueOutbox, func() platformmetric.QueueTally {
		rows, busy := notif.Tally()
		return platformmetric.QueueTally{Arrivals: rows, Service: busy, Workers: notifier.Workers}
	})
	q.Register(capacity.QueueDatabasePool, func() platformmetric.QueueTally { return platformmetric.PoolTally(gw.PoolStat()) })
	return q.Sampler()
}
