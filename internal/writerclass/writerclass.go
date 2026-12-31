// Package writerclass declares who may write each telemetry key (ADR-0161).
// Every metric, property and event type has exactly one writer class, and each
// class admits a fixed set of writers: the entry points a write comes through.
// The Storage Gateway checks every sample and event write against it, the way it
// injects scope on every query, so no route can forget to.
//
// Four classes form the reserved system family, fixed and internal: outpost-probe
// (the keys an outpost's own probes and session machine write, declared in
// probekeys), platform (keys only the Omniglass process itself writes: the
// health rollup's verdict, the webhook receiver's counts, and its
// self-monitoring, an outpost's self-report among it),
// command-lifecycle (the events a command's own lifecycle writes:
// command-issued, and its terminal command-settled, command-failed or
// command-timed-out) and alarm-lifecycle (the events a person's own raise and
// clear of an alarm write: alarm-raised and alarm-cleared). Their names are declared in code and reserved against
// operator-created types. The other two are resolved from the catalogs: calc (a
// calc rule names the key as its output) and collected (every other key: a
// driver's emits on the outpost lane, a push, the observers fusion reconciles by
// source).
//
// A leaf: storage, the push route, the outpost lane and the driver spec all read
// this one ruling.
package writerclass

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/hyperscaleav/omniglass/internal/collection/probekeys"
)

// Class is a key's writer class.
type Class string

// The writer classes. OutpostProbe, Platform and CommandLifecycle are the
// reserved system family.
const (
	OutpostProbe     Class = "outpost-probe"
	Platform         Class = "platform"
	CommandLifecycle Class = "command-lifecycle"
	AlarmLifecycle   Class = "alarm-lifecycle"
	Calc             Class = "calc"
	Collected        Class = "collected"
)

// Classes is every writer class, the reserved family first.
func Classes() []Class {
	return []Class{OutpostProbe, Platform, CommandLifecycle, AlarmLifecycle, Calc, Collected}
}

// Reserved reports a class of the reserved system family: fixed, internal, its
// keys declared in code and their names closed to operator-created types.
func (c Class) Reserved() bool {
	return c == OutpostProbe || c == Platform || c == CommandLifecycle || c == AlarmLifecycle
}

// Writer is the entry point a write comes through, which the gateway matches
// against the key's class. Each writer fixes the provenance it writes.
type Writer string

// The writers.
const (
	// Outpost is the outpost lane: an outpost's own collection (its probes, its session
	// machine, the drivers it runs), observed, bound to the endpoint its task
	// ran against.
	Outpost Writer = "outpost"
	// Push is the telemetry push lane, observed.
	Push Writer = "push"
	// Fanout is a service's value landed on the system or component an
	// manages relationship names (#1282, #3633), on the outpost lane or the
	// webhook lane, observed. It speaks only for a collected key, held to what
	// the service manages.
	Fanout Writer = "fan-out"
	// CalcRule is a calc rule's tick writing its own output, calculated.
	CalcRule Writer = "calc-rule"
	// Process is the Omniglass process itself (the server, later an outpost of
	// itself): the health rollup today, calculated.
	Process Writer = "process"
	// Command is a command issue: its intended value and its caused event.
	Command Writer = "command"
	// CommandReply is a command's reply read through its driver binding, an
	// observation of the command's target.
	CommandReply Writer = "command-reply"
	// Operator is an operator's declared value.
	Operator Writer = "operator"
	// KeyPin is an operator's key pin (an ssh host key, a tls certificate's
	// public key), declared through an endpoint's audited :retry.
	KeyPin Writer = "key-pin"
	// EventRule is an event rule's fire or clear event.
	EventRule Writer = "event-rule"
	// HandAlarm is a person raising an alarm, or clearing one they or another
	// person raised (#4196).
	HandAlarm Writer = "hand-alarm"
)

// Writers is every writer.
func Writers() []Writer {
	return []Writer{Outpost, Push, Fanout, CalcRule, Process, Command, CommandReply, Operator, KeyPin, EventRule, HandAlarm}
}

// Health is the platform key the health rollup writes: the rolled-up verdict
// of a component, system or location.
const Health = "health"

// The webhook receiver's counts (#1369): an endpoint's webhook posts the
// server accepted, and those it refused, over a report window. The server
// counts them, so they are the process's to write, never an outpost's or a
// push's.
const (
	WebhookPostCount    = "webhook-post-count"
	WebhookRefusalCount = "webhook-refusal-count"
)

// The platform's self-monitoring keys (#1094, #1625), with no prefix: the
// platform class reserves them by name, as it does health. CheckinAge is the
// server's reading of an outpost's last check-in; the rest an outpost reports of
// itself, on its own platform component. The process-* keys are generic: any
// Omniglass process reports them of itself.
const (
	CheckinAge            = "checkin-age"
	ReleaseSkew           = "release-skew"
	HeardAgeRatio         = "heard-age-ratio"
	ListedByService       = "listed-by-service"
	RuleSweepAge          = "rule-sweep-age"
	WorklistTaskCount     = "worklist-task-count"
	WorklistPullLossRatio = "worklist-pull-loss-ratio"
	TickDuration          = "tick-duration"
	TickOverrunCount      = "tick-overrun-count"
	ScheduleLateness      = "schedule-lateness"
	ScheduleGapExcess     = "schedule-gap-excess"
	ScheduleSkipCount     = "schedule-skip-count"
	WorkerBusyFraction    = "worker-busy-fraction"
	LaneWorkerCount       = "lane-worker-count"
	SpoolBatchCount       = "spool-batch-count"
	SessionHeldCount      = "session-held-count"
	ProcessGoroutineCount = "process-goroutine-count"
	ProcessHeapSize       = "process-heap-size"
	ProcessGCPause        = "process-gc-pause"
	ProcessCPUSeconds     = "process-cpu-seconds"
	ProcessFDCount        = "process-fd-count"
	ProcessUptime         = "process-uptime"
)

// The retention pass's figures (#1629), landed by the process on the
// server's own platform component after each pass: per lane, the rows it
// removed and whether it stopped short of the window (behind, a 0 or 1 flag,
// keyed by the lane's name as the instance); per pass, its duration, its
// failed steps and its partition roll; the trend and block compactions' lag
// behind now; and the storage read after it, the partitions held, the oldest
// day's age and each stored table's bytes. The database's own size is the
// server's figure of every window (DBSize), not the pass's.
const (
	RetentionDeletedCount       = "retention-deleted-count"
	RetentionBehind             = "retention-behind"
	RetentionPassDuration       = "retention-pass-duration"
	RetentionPassFailureCount   = "retention-pass-failure-count"
	RetentionWindowDays         = "retention-window-days"
	MetricPartitionCreatedCount = "metric-partition-created-count"
	MetricPartitionDroppedCount = "metric-partition-dropped-count"
	MetricPartitionCount        = "metric-partition-count"
	MetricOldestDayAge          = "metric-oldest-day-age"
	MetricTrendMarkLag          = "metric-trend-mark-lag"
	MetricBlockMarkLag          = "metric-block-mark-lag"
	TableBytes                  = "table-bytes"
)

// retentionWriter is what writes the retention figures.
const retentionWriter = "the server's retention pass"

// The server's request and database keys (#1627): what the server's HTTP
// surface served and how its database pool held up, over a report window,
// landed by the server on its own platform component. An http-request-* key
// is per instance, the request's method, route template and status class; the
// db-* keys have no instance. DBSize is the database's on-disk bytes, as
// pg_database_size reads it (#1985).
const (
	HTTPRequestCount       = "http-request-count"
	HTTPRequestDuration    = "http-request-duration"
	HTTPRequestDurationMax = "http-request-duration-max"
	DBSlowQueryCount       = "db-slow-query-count"
	DBPoolAcquired         = "db-pool-acquired"
	DBPoolIdle             = "db-pool-idle"
	DBPoolTotal            = "db-pool-total"
	DBPoolMax              = "db-pool-max"
	DBPoolAcquireCount     = "db-pool-acquire-count"
	DBPoolWaitCount        = "db-pool-wait-count"
	DBPoolWaitDuration     = "db-pool-wait-duration"
	DBSize                 = "db-size"
)

// The database's own side of its connections (#1980), read from Postgres each
// report window: every backend held against the limit that admits clients
// (max_connections less the superuser reserve), the ones idle in a
// transaction, and the oldest open transaction's age. They see what the
// server's pool cannot: a migrate, a psql session, a lab measure or a second
// server holding connections the pool never opened.
const (
	DBConnectionCount                  = "db-connection-count"
	DBConnectionLimit                  = "db-connection-limit"
	DBConnectionIdleInTransactionCount = "db-connection-idle-in-transaction-count"
	DBTransactionOldestAge             = "db-transaction-oldest-age"
)

// The server's pipeline keys (#1628): how far behind ingest is, how busy the
// landing pool runs and how often it turns a request away, how deep the
// calc queue and the notification outbox stand, and
// whether the bus request-reply paths and the sweeps are failing, over a
// report window, landed by the server on its own platform component. Every
// failure count has the count it is a share of: a drop or an ack failure of
// ingest-batch-count, a request failure of bus-request-count, a sweep failure
// of sweep-count, a push lane refusal of push-lane-publish-count, so each loss
// reads as a ratio where zero is healthy.
const (
	IngestLag                      = "ingest-lag"
	IngestLagMax                   = "ingest-lag-max"
	IngestBatchCount               = "ingest-batch-count"
	IngestSampleCount              = "ingest-sample-count"
	IngestLaneBusy                 = "ingest-lane-busy"
	IngestBusyReplyCount           = "ingest-busy-reply-count"
	BusTelemetryAckFailureCount    = "bus-telemetry-ack-failure-count"
	BusWorklistPullCount           = "bus-worklist-pull-count"
	BusWorklistReplyBytesMax       = "bus-worklist-reply-bytes-max"
	BusRequestCount                = "bus-request-count"
	BusRequestFailureCount         = "bus-request-failure-count"
	CalcPendingDepth               = "calc-pending-depth"
	CalcServedCount                = "calc-served-count"
	CalcPassDuration               = "calc-pass-duration"
	CalcFoldCount                  = "calc-fold-count"
	CalcFoldRows                   = "calc-fold-rows"
	CalcFoldDuration               = "calc-fold-duration"
	OutboxQueuedDepth              = "outbox-queued-depth"
	OutboxDueAge                   = "outbox-due-age"
	SweepDuration                  = "sweep-duration"
	SweepCount                     = "sweep-count"
	SweepFailureCount              = "sweep-failure-count"
	RuleEvaluationFailureCount     = "rule-evaluation-failure-count"
	RuleEvaluationMarkFailureCount = "rule-evaluation-mark-failure-count"
	EvalWakePublishCount           = "eval-wake-publish-count"
	EvalWakePublishFailureCount    = "eval-wake-publish-failure-count"
	EvalWakeOverCapCount           = "eval-wake-over-cap-count"
	EvalWakeReceivedCount          = "eval-wake-received-count"
	// The evaluation pipeline's lag (#3363): the oldest unspent due mark by
	// kind, the pass lag by partition, and what each pass evaluated and
	// skipped.
	EvalMarkOldestAge  = "eval-mark-oldest-age"
	EvalPassLag        = "eval-pass-lag"
	EvalPassCount      = "eval-pass-count"
	EvalEvaluatedCount = "eval-evaluated-count"
	EvalSkippedCount   = "eval-skipped-count"
	// The capacity model's live figures (#3281). Per queue (instance = the
	// queue's name, "evaluation:<kind>" for a rule kind): arrivals a second,
	// the mean service time of one arrival in ms, the workers serving, and
	// utilization, arrival x service / workers, 1 meaning every worker busy.
	QueueArrivalRate = "queue-arrival-rate"
	QueueServiceTime = "queue-service-time"
	QueueWorkers     = "queue-workers"
	QueueUtilization = "queue-utilization"
	// The forecast (#3281), written by the capacity forecast timer from the
	// history above (instance = the queue): the utilization expected at the
	// polling tasks' configured cadence, and the days until the fitted daily
	// trend reaches 1 (365 when it never does; not written before three
	// days of data). The seeded queue-forecast-high and queue-saturating
	// rules read them.
	QueueForecastUtilization = "queue-forecast-utilization"
	QueueSaturationDays      = "queue-saturation-days"
	// Live cost attribution (#3281). Per rule (instance = the rule's id, the
	// costliest 200 of the window) the mean ms one evaluation took and the
	// evaluations; the rules below that cut roll up per rule kind (instance =
	// the kind) in the tail keys. A driver task reads the same way: the mean
	// samples one poll returned and the polls, the tail rolled up by the
	// task's transport. SeriesBytes is the stored bytes one series costs.
	EvalRuleDuration       = "eval-rule-duration"
	EvalRuleEvaluatedCount = "eval-rule-evaluated-count"
	EvalTailDuration       = "eval-tail-duration"
	EvalTailEvaluatedCount = "eval-tail-evaluated-count"
	// EvalPlatformEvaluatedCount is the evaluations of the window that were
	// the platform's own rules (those on a platform key, on the server's and
	// the outposts' platform components), by rule kind (instance = the
	// queue's name, "evaluation:<kind>"). The capacity forecast holds them
	// apart: they do not grow with the fleet.
	EvalPlatformEvaluatedCount = "eval-platform-evaluated-count"
	TaskPollSamples            = "task-poll-samples"
	TaskPollCount              = "task-poll-count"
	TaskTailPollSamples        = "task-tail-poll-samples"
	TaskTailPollCount          = "task-tail-poll-count"
	SeriesBytes                = "series-bytes"
	// The push lane's one publisher (#1746): every caller that waited for
	// the publish turn, those whose wait ran out (answered 503, minting
	// nothing), and the wait itself, its p99 and its largest.
	PushLanePublishCount = "push-lane-publish-count"
	PushLaneRefusalCount = "push-lane-refusal-count"
	PushLaneTurnWaitP99  = "push-lane-turn-wait-p99"
	PushLaneTurnWaitMax  = "push-lane-turn-wait-max"
)

// The sweeps the server's settlement tick times, the instances of the sweep-*
// keys.
const (
	SweepCommandSettlement = "command-settlement"
	SweepEventRule         = "event-rule"
)

// Sweeps is every sweep the server times.
var Sweeps = []string{SweepCommandSettlement, SweepEventRule}

// serverPipelineWriter is what writes the server's pipeline keys.
const serverPipelineWriter = "the server's pipeline recorder"

// serverSelfWriter is what writes the server's request and database keys.
const serverSelfWriter = "the server's request and database recorder"

// An outpost's command queue (#1626): what waits for the outpost, how long the
// oldest has waited, each command's issue-to-dispatch and dispatch-to-execute
// latency, its redeliveries, the commands stuck dispatched and those that
// aged out unexecuted. The server reads them off the command rows; an outpost
// counts only the pulls of its queue that failed.
const (
	CommandPendingCount     = "command-pending-count"
	CommandPendingAge       = "command-pending-age"
	CommandDispatchLatency  = "command-dispatch-latency"
	CommandExecutionLatency = "command-execution-latency"
	CommandRedeliveryCount  = "command-redelivery-count"
	CommandStuckCount       = "command-stuck-count"
	CommandExpiredCount     = "command-expired-count"
	CommandPullFailureCount = "command-pull-failure-count"
)

// The instances of command-expired-count: a command that aged out before any
// outpost took it, and one taken but never reported executed.
const (
	CommandExpiredUndelivered = "undelivered"
	CommandExpiredUnexecuted  = "unexecuted"
)

// The server's identity (#1644): the build a server runs and when it last
// started, two properties its boot writes on its own platform component, so
// Platform health can say which Omniglass is running and for how long.
const (
	ServerVersion   = "server-version"
	ServerStartedAt = "server-started-at"
)

// serverBootWriter is what writes the server's identity properties.
const serverBootWriter = "the server boot"

// DataDirDiskUsedRatio is the share of the filesystem holding the server's
// data directory that is in use (#1707): used bytes over total, 0 empty and 1
// full, written every report window on the server's own platform component.
const DataDirDiskUsedRatio = "data-dir-disk-used-ratio"

// serverDiskWriter is what writes the data directory's disk figure.
const serverDiskWriter = "the server's data directory disk sampler"

// A hop's delivery (#1659): the items per kind that arrived at it and the
// items it handed on, and the loss between them, each one series per
// telemetry kind (the kind is the instance), written every window, zero when
// quiet. The outpost writes its spool's side on its outpost-self report; the
// server writes its ingest's side on its own component.
const (
	DeliveryInCount   = "delivery-in-count"
	DeliveryOutCount  = "delivery-out-count"
	DeliveryLossRatio = "delivery-loss-ratio"
)

// deliveryWriter is what writes a hop's delivery keys: any Omniglass process
// that is a hop, of itself. An outpost reports them on its outpost-self lane, so they
// are outpost-self keys too.
const deliveryWriter = "a hop, of itself (an outpost's spool on its outpost-self report, the server's ingest on its own component)"

// outpostSelfWriter is what writes an outpost's self-report: the outpost, of itself,
// landed by the process on the outpost's platform component.
const outpostSelfWriter = "an outpost, of itself (its outpost-self report)"

// processSelfWriter is what writes the generic process-* keys: any Omniglass
// process, of itself. An outpost reports them on its outpost-self lane, so they are
// outpost-self keys too; the server lands them on its own component.
const processSelfWriter = "a process, of itself (an outpost on its outpost-self report, the server on its own component)"

// heardAgeWriter is what writes heard-age-ratio (#3633): the pass that says how
// long each service that only pushes has been quiet. It lands on the service's
// own component, not on a platform one.
const heardAgeWriter = "the server's heard-age timer"

// recordPresenceWriter is what writes listed-by-service (#3633): the server, on
// the component or system a service's record is about, when the record's
// presence changes. It lands on the observed subject, not on a platform
// component.
const recordPresenceWriter = "the server's check on what each service lists"

// platform maps each platform key to the part of the process that writes it.
// A key only the Omniglass process writes about itself joins here with its
// writer.
var platform = map[string]string{
	Health:                "the health rollup",
	WebhookPostCount:      "the webhook receiver",
	WebhookRefusalCount:   "the webhook receiver",
	CheckinAge:            "the server's check-in timer",
	ReleaseSkew:           "the server's check-in timer",
	HeardAgeRatio:         heardAgeWriter,
	ListedByService:       recordPresenceWriter,
	RuleSweepAge:          "the server's sweep age timer (a server's own, and each peer's)",
	WorklistTaskCount:     outpostSelfWriter,
	WorklistPullLossRatio: outpostSelfWriter,
	TickDuration:          outpostSelfWriter,
	TickOverrunCount:      outpostSelfWriter,
	ScheduleLateness:      outpostSelfWriter,
	ScheduleGapExcess:     outpostSelfWriter,
	ScheduleSkipCount:     outpostSelfWriter,
	WorkerBusyFraction:    outpostSelfWriter,
	LaneWorkerCount:       outpostSelfWriter,
	SpoolBatchCount:       outpostSelfWriter,
	SessionHeldCount:      outpostSelfWriter,
	ProcessGoroutineCount: processSelfWriter,
	ProcessHeapSize:       processSelfWriter,
	ProcessGCPause:        processSelfWriter,
	ProcessCPUSeconds:     processSelfWriter,
	ProcessFDCount:        processSelfWriter,
	ProcessUptime:         processSelfWriter,
	DeliveryInCount:       deliveryWriter,
	DeliveryOutCount:      deliveryWriter,
	DeliveryLossRatio:     deliveryWriter,

	RetentionDeletedCount:       retentionWriter,
	RetentionBehind:             retentionWriter,
	RetentionPassDuration:       retentionWriter,
	RetentionPassFailureCount:   retentionWriter,
	RetentionWindowDays:         retentionWriter,
	MetricPartitionCreatedCount: retentionWriter,
	MetricPartitionDroppedCount: retentionWriter,
	MetricPartitionCount:        retentionWriter,
	MetricOldestDayAge:          retentionWriter,
	MetricTrendMarkLag:          retentionWriter,
	MetricBlockMarkLag:          retentionWriter,
	TableBytes:                  retentionWriter,

	// The server, of itself (#1627).
	HTTPRequestCount:       serverSelfWriter,
	HTTPRequestDuration:    serverSelfWriter,
	HTTPRequestDurationMax: serverSelfWriter,
	DBSlowQueryCount:       serverSelfWriter,
	DBPoolAcquired:         serverSelfWriter,
	DBPoolIdle:             serverSelfWriter,
	DBPoolTotal:            serverSelfWriter,
	DBPoolMax:              serverSelfWriter,
	DBPoolAcquireCount:     serverSelfWriter,
	DBPoolWaitCount:        serverSelfWriter,
	DBPoolWaitDuration:     serverSelfWriter,
	DBSize:                 serverSelfWriter,

	// The database's side of its connections (#1980).
	DBConnectionCount:                  serverSelfWriter,
	DBConnectionLimit:                  serverSelfWriter,
	DBConnectionIdleInTransactionCount: serverSelfWriter,
	DBTransactionOldestAge:             serverSelfWriter,

	// The server's pipeline (#1628).
	IngestLag:                      serverPipelineWriter,
	IngestLagMax:                   serverPipelineWriter,
	IngestBatchCount:               serverPipelineWriter,
	IngestSampleCount:              serverPipelineWriter,
	IngestLaneBusy:                 serverPipelineWriter,
	IngestBusyReplyCount:           serverPipelineWriter,
	BusTelemetryAckFailureCount:    serverPipelineWriter,
	BusWorklistPullCount:           serverPipelineWriter,
	BusWorklistReplyBytesMax:       serverPipelineWriter,
	BusRequestCount:                serverPipelineWriter,
	BusRequestFailureCount:         serverPipelineWriter,
	CalcPendingDepth:               serverPipelineWriter,
	CalcServedCount:                serverPipelineWriter,
	CalcPassDuration:               serverPipelineWriter,
	CalcFoldCount:                  serverPipelineWriter,
	CalcFoldRows:                   serverPipelineWriter,
	CalcFoldDuration:               serverPipelineWriter,
	OutboxQueuedDepth:              serverPipelineWriter,
	OutboxDueAge:                   serverPipelineWriter,
	SweepDuration:                  serverPipelineWriter,
	SweepCount:                     serverPipelineWriter,
	SweepFailureCount:              serverPipelineWriter,
	RuleEvaluationFailureCount:     serverPipelineWriter,
	RuleEvaluationMarkFailureCount: serverPipelineWriter,
	EvalWakePublishCount:           serverPipelineWriter,
	EvalWakePublishFailureCount:    serverPipelineWriter,
	EvalWakeOverCapCount:           serverPipelineWriter,
	EvalWakeReceivedCount:          serverPipelineWriter,
	EvalMarkOldestAge:              serverPipelineWriter,
	EvalPassLag:                    serverPipelineWriter,
	EvalPassCount:                  serverPipelineWriter,
	EvalEvaluatedCount:             serverPipelineWriter,
	EvalSkippedCount:               serverPipelineWriter,
	QueueArrivalRate:               serverPipelineWriter,
	QueueServiceTime:               serverPipelineWriter,
	QueueWorkers:                   serverPipelineWriter,
	QueueUtilization:               serverPipelineWriter,
	QueueForecastUtilization:       "the server's capacity forecast timer",
	QueueSaturationDays:            "the server's capacity forecast timer",
	EvalRuleDuration:               serverPipelineWriter,
	EvalRuleEvaluatedCount:         serverPipelineWriter,
	EvalPlatformEvaluatedCount:     serverPipelineWriter,
	EvalTailDuration:               serverPipelineWriter,
	EvalTailEvaluatedCount:         serverPipelineWriter,
	TaskPollSamples:                serverPipelineWriter,
	TaskPollCount:                  serverPipelineWriter,
	TaskTailPollSamples:            serverPipelineWriter,
	TaskTailPollCount:              serverPipelineWriter,
	SeriesBytes:                    serverSelfWriter,
	PushLanePublishCount:           serverPipelineWriter,
	PushLaneRefusalCount:           serverPipelineWriter,
	PushLaneTurnWaitP99:            serverPipelineWriter,
	PushLaneTurnWaitMax:            serverPipelineWriter,

	// The server's identity (#1644).
	ServerVersion:   serverBootWriter,
	ServerStartedAt: serverBootWriter,

	// The server's data directory disk (#1707).
	DataDirDiskUsedRatio: serverDiskWriter,

	// An outpost's command queue (#1626).
	CommandPendingCount:     "the server's command queue timer",
	CommandPendingAge:       "the server's command queue timer",
	CommandDispatchLatency:  "the command wire, at a command's first dispatch",
	CommandExecutionLatency: "the command wire, at a command's execution report",
	CommandRedeliveryCount:  "the server's command queue timer",
	CommandStuckCount:       "the server's command queue timer",
	CommandExpiredCount:     "the server's command queue timer",
	CommandPullFailureCount: outpostSelfWriter,
}

// OutpostSelf reports a platform key an outpost may report of itself on the
// outpost-self lane (#1625), exactly (the wire carries the declared name). A
// outpost's self-report never speaks for another writer's key: an outpost naming
// health or checkin-age on the lane is refused like any undeclared key.
func OutpostSelf(key string) bool { return outpostSelf(platform[key]) }

// ProcessSelf reports whether key is one any Omniglass process reports of
// itself (the process-* keys): a series that restarts with the process, so
// a rule's age on it runs from the process's start, ProcessUptime (#1985).
func ProcessSelf(key string) bool { return platform[key] == processSelfWriter }

// outpostSelf reports a writer whose keys an outpost reports of itself.
func outpostSelf(by string) bool {
	return by == outpostSelfWriter || by == processSelfWriter || by == deliveryWriter
}

// IsPlatformKey reports whether key, exactly as stored, is a platform key:
// one the platform's own writers write to its own components. Unlike
// Reserved it does no case folding, for a hot path that holds the stored name.
func IsPlatformKey(key string) bool {
	_, ok := platform[key]
	return ok
}

// PlatformKeys is every platform key, whoever writes it, sorted.
func PlatformKeys() []string { return platformKeysWhere(func(string) bool { return true }) }

// OutpostSelfKeys is every key an outpost reports of itself, sorted.
func OutpostSelfKeys() []string { return platformKeysWhere(outpostSelf) }

// OutpostComponentKeys is every platform key landed on an outpost's own
// platform component, sorted: the server's reading of its check-in, the
// server's account of its command queue, and what it reports of itself
// (OutpostSelfKeys). A rule on one binds to the outpost product (#3252).
func OutpostComponentKeys() []string {
	return platformKeysWhere(func(by string) bool { return onOutpost(by) })
}

// ServerComponentKeys is every platform key the server lands on its own
// platform component, sorted: its sweeps, its pipeline, its requests and
// database, its retention pass, its disk, its boot, and the process and hop
// keys it reports of itself. A rule on one binds to the server product
// (#3252).
func ServerComponentKeys() []string {
	return platformKeysWhere(func(by string) bool {
		switch by {
		case processSelfWriter, deliveryWriter:
			return true
		case "the health rollup", "the webhook receiver", heardAgeWriter, recordPresenceWriter:
			return false
		}
		return !onOutpost(by)
	})
}

// onOutpost reports a writer whose keys land on an outpost's component.
func onOutpost(by string) bool {
	return outpostSelf(by) || by == "the server's check-in timer" || strings.HasPrefix(by, "the server's command queue") ||
		strings.HasPrefix(by, "the command wire")
}

// RetentionKeys is every key the retention pass reports, sorted (#1629).
func RetentionKeys() []string {
	return platformKeysWhere(func(by string) bool { return by == retentionWriter })
}

// platformKeysWhere is every platform key whose writer keep admits, sorted.
func platformKeysWhere(keep func(by string) bool) []string {
	var out []string
	for k, by := range platform {
		if keep(by) {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

// CommandIssued is the event a command's issue lands on its owner's timeline,
// the event its intended value is caused by.
const CommandIssued = "command-issued"

// The events a command's terminal status lands on its owner's timeline
// (#1155), one per recorded outcome, so a failure reads by its type rather
// than out of a message.
const (
	CommandSettled  = "command-settled"
	CommandFailed   = "command-failed"
	CommandTimedOut = "command-timed-out"
	// CommandUnconfirmed: it was sent, or may have been, and nothing proves
	// whether it worked (#4494).
	CommandUnconfirmed = "command-sent-not-confirmed"
)

// commandLifecycle maps each event of a command's lifecycle to what it says.
// Only a command writes one: a push, an outpost, a driver or an event rule landing
// one would put a command on the timeline that nobody issued, or settle one
// nobody's evidence decided.
var commandLifecycle = map[string]string{
	CommandIssued:      "a command's issue, on the timeline of the owner it was issued to",
	CommandSettled:     "a command settling, from its reply or an observation of its target",
	CommandFailed:      "a command failing: its execution failed, or its evidence contradicted its intent",
	CommandTimedOut:    "a command timing out: its settle window closed with no evidence",
	CommandUnconfirmed: "a command ending sent, not confirmed: nothing proves whether it worked",
}

// The events a hand-raised alarm lands on its component's timeline (#4196): a
// person raising it, and a person clearing it. The notification types of the
// same names are the messages an action rule sends about any alarm.
const (
	AlarmRaised  = "alarm-raised"
	AlarmCleared = "alarm-cleared"
)

// alarmLifecycle maps each event of a hand-raised alarm to what it says. Only a
// person's own raise or clear writes one: a push, an outpost, a driver or an
// event rule landing one would say a person did what nobody did. A rule's alarm
// has the rule's own events.
var alarmLifecycle = map[string]string{
	AlarmRaised:  "a person raising an alarm, on the component it is about",
	AlarmCleared: "a person clearing an alarm a person raised",
}

// CommandOutcomeEvent is the lifecycle event a command's terminal status
// writes, and false for a status that is not terminal.
func CommandOutcomeEvent(status string) (string, bool) {
	switch status {
	case "settled":
		return CommandSettled, true
	case "failed":
		return CommandFailed, true
	case "timed-out":
		return CommandTimedOut, true
	case "sent-not-confirmed":
		return CommandUnconfirmed, true
	}
	return "", false
}

// pinnable are the outpost-probe keys an operator may also declare, each with its
// path: a declared row is never the outpost's observation (the reads serve only
// observed rows), and this one is a control input the worklist hands back.
var pinnable = map[string]string{
	probekeys.SSHHostKey:     "an operator's pin, set with an ssh endpoint's :retry (ADR-0157)",
	probekeys.TLSCertificate: "an operator's pin, set with a tls endpoint's :retry (ADR-0160)",
}

// Pinnable reports an outpost-probe key an operator may pin through :retry: the
// key a transport's key pin rides.
func Pinnable(key string) bool { return pinnable[key] != "" }

// admits is the whole ruling: the writers each class admits.
//
//   - outpost-probe: the outpost lane alone (and KeyPin on a pinnable key): a
//     push, a calc rule, a command, an operator or an event rule never writes
//     what the console reads as the outpost's own observation.
//   - platform: the process alone.
//   - command-lifecycle: a command alone, its issue landing command-issued
//     and its terminal status the outcome event.
//   - alarm-lifecycle: a person's own raise or clear of an alarm alone.
//   - calc: the rule that outputs it, and an operator's declared value, which
//     resolves ahead of the calculated one by design (properties page).
//   - collected: every observer (the outpost lane carrying a driver's emits, a
//     push, a service's value about another system or component, a command's
//     reply), a command's intended value, an operator's
//     declared value, an event rule's event. A calc rule never: its output is a
//     key it owns, so a collected key is never one.
var admits = map[Class][]Writer{
	OutpostProbe:     {Outpost},
	Platform:         {Process},
	CommandLifecycle: {Command},
	AlarmLifecycle:   {HandAlarm},
	Calc:             {CalcRule, Operator},
	Collected:        {Outpost, Push, Fanout, Command, CommandReply, Operator, EventRule},
}

// Admits reports whether w may write key, whose class is c.
func Admits(c Class, w Writer, key string) bool {
	if slices.Contains(admits[c], w) {
		return true
	}
	return c == OutpostProbe && w == KeyPin && pinnable[key] != ""
}

// Reserved returns the reserved class a key's name holds, if any. It matches
// case-insensitively and ignores surrounding space, failing closed the way the
// probekeys ruling does: a variant is refused as reserved should a lookup that
// would refuse it as unregistered ever loosen.
func Reserved(name string) (Class, bool) {
	if probekeys.IsOutpostOnly(name) {
		return OutpostProbe, true
	}
	if _, ok := platformKey(name); ok {
		return Platform, true
	}
	if keyIn(commandLifecycle, name) {
		return CommandLifecycle, true
	}
	if keyIn(alarmLifecycle, name) {
		return AlarmLifecycle, true
	}
	return "", false
}

// keyIn reports whether name is one of keys, case-insensitively.
func keyIn(keys map[string]string, name string) bool {
	name = strings.TrimSpace(name)
	for k := range keys {
		if strings.EqualFold(k, name) {
			return true
		}
	}
	return false
}

// platformKey resolves name to its platform key, case-insensitively.
func platformKey(name string) (string, bool) {
	name = strings.TrimSpace(name)
	for k := range platform {
		if strings.EqualFold(k, name) {
			return k, true
		}
	}
	return "", false
}

// ReservedNames is every reserved key, every reserved class, sorted, a fresh
// slice.
func ReservedNames() []string {
	out := probekeys.OutpostOnly()
	for k := range platform {
		out = append(out, k)
	}
	for k := range commandLifecycle {
		out = append(out, k)
	}
	for k := range alarmLifecycle {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// Of resolves a key's class: its reserved class by name, else calc when a calc
// rule outputs it (calcOwned, read from the catalog by the caller), else
// collected.
func Of(name string, calcOwned bool) Class {
	if c, ok := Reserved(name); ok {
		return c
	}
	if calcOwned {
		return Calc
	}
	return Collected
}

// Refusal is the reason a write of key by w is refused, naming the key and the
// writer that owns it. rule names the calc rule a calc key belongs to.
func Refusal(c Class, key string, w Writer, rule string) string {
	switch c {
	case OutpostProbe:
		if w == Outpost {
			return key + " is a native probe key: an outpost writes it only under the endpoint whose task it ran"
		}
		return key + " is a native probe key, an outpost's own observation: only the outpost writes it"
	case Platform:
		by := "the Omniglass process"
		if k, ok := platformKey(key); ok {
			by = platform[k]
		}
		return key + " is a platform key: only " + by + " writes it"
	case CommandLifecycle:
		return key + " is a command's lifecycle event: only a command's issue writes it"
	case AlarmLifecycle:
		return key + " is a hand-raised alarm's event: only a person raising or clearing an alarm writes it"
	case Calc:
		if rule == "" {
			return key + " is written by a calc rule: only that rule writes it"
		}
		return key + " is written by the calc rule " + rule + ": only that rule writes it"
	default:
		return key + " is a collected key: a " + string(w) + " does not write it"
	}
}

// classDoc is each class in one line, for the docs render.
var classDoc = map[Class]string{
	OutpostProbe:     "what an outpost's own probes and session machine write: the outpost's account of an endpoint",
	Platform:         "what only the Omniglass process writes about itself or its rollups",
	CommandLifecycle: "the events a command's own lifecycle writes on its owner's timeline",
	AlarmLifecycle:   "the events a person's own raise and clear of an alarm write on its component's timeline",
	Calc:             "a key a calc rule names as its output",
	Collected:        "every other key: what a driver's emits, a push, a command or an operator say",
}

// writerDoc is each writer in one line, for the docs render.
var writerDoc = map[Writer]string{
	Outpost:      "the outpost lane, under the endpoint whose task the outpost ran",
	Push:         "the telemetry push lane",
	Fanout:       "a value a service reports, landed on the system or component its manages relationship names (ADR-1282)",
	CalcRule:     "the calc rule's tick",
	Process:      "the Omniglass process: the health rollup, the webhook receiver, and the platform's self-monitoring, an outpost's self-report landed on its platform component",
	Command:      "a command's intended value and caused event",
	CommandReply: "a command's reply, read through its driver binding",
	Operator:     "an operator's declared value",
	KeyPin:       "an operator's key pin (an ssh host key, a tls certificate's public key), through an endpoint's :retry",
	EventRule:    "an event rule's fire or clear event",
	HandAlarm:    "a person raising an alarm, or clearing one a person raised",
}

// ClassFact is one class as data: what it holds, and who may write it.
type ClassFact struct {
	Class    Class        `json:"class"`
	Reserved bool         `json:"reserved"`
	Doc      string       `json:"doc"`
	Keys     []string     `json:"keys,omitempty"`
	Admits   []WriterFact `json:"admits"`
	Pins     []PinFact    `json:"pins,omitempty"`
}

// PinFact is the one declared row an outpost-probe key admits: the key, the
// writer that may pin it, and its path.
type PinFact struct {
	Key    string `json:"key"`
	Writer Writer `json:"writer"`
	Doc    string `json:"doc"`
}

// WriterFact is one writer as data.
type WriterFact struct {
	Writer Writer `json:"writer"`
	Doc    string `json:"doc"`
}

// Facts is the whole ruling as data, in class order: the docs render it
// (cmd/writerclassgen writes docs/src/generated/writerclass.json) so the page
// that teaches the ruling cannot drift from the one the gateway enforces.
func Facts() []ClassFact {
	out := make([]ClassFact, 0, len(Classes()))
	for _, c := range Classes() {
		f := ClassFact{Class: c, Reserved: c.Reserved(), Doc: classDoc[c]}
		switch c {
		case OutpostProbe:
			f.Keys = probekeys.OutpostOnly()
			for _, k := range slices.Sorted(maps.Keys(pinnable)) {
				f.Pins = append(f.Pins, PinFact{Key: k, Writer: KeyPin, Doc: pinnable[k]})
			}
		case Platform:
			for k := range platform {
				f.Keys = append(f.Keys, k)
			}
			slices.Sort(f.Keys)
		case CommandLifecycle:
			for k := range commandLifecycle {
				f.Keys = append(f.Keys, k)
			}
			slices.Sort(f.Keys)
		case AlarmLifecycle:
			for k := range alarmLifecycle {
				f.Keys = append(f.Keys, k)
			}
			slices.Sort(f.Keys)
		}
		for _, w := range admits[c] {
			f.Admits = append(f.Admits, WriterFact{Writer: w, Doc: writerDoc[w]})
		}
		out = append(out, f)
	}
	return out
}

// FactsJSON is Facts as the indented JSON the docs read, newline-terminated.
func FactsJSON() ([]byte, error) {
	b, err := json.MarshalIndent(Facts(), "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}
