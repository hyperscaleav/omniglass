package bus

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"github.com/hyperscaleav/omniglass/internal/busca"
	"github.com/hyperscaleav/omniglass/internal/clock"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"time"

	"github.com/hyperscaleav/omniglass/internal/settings"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/sim/impair"
	"github.com/nats-io/nats-server/v2/server"
)

// Store is the narrow gateway surface the bus needs: authenticate an outpost
// connection, resolve an outpost's worklist, and record a heartbeat. Kept small so
// the auth callback and handlers can be unit-tested with a fake.
type Store interface {
	AuthenticateOutpost(ctx context.Context, name, tokenHashHex string) (bool, error)
	// An outpost's certificate (#1250): the token traded for it, whether a key
	// is still the outpost's, and every key that is.
	UseEnrollmentToken(ctx context.Context, name, tokenHashHex, keyHashHex string) error
	OutpostKeyHolds(ctx context.Context, name, keyHashHex string) (bool, error)
	OutpostKeys(ctx context.Context) (map[string]string, error)
	OutpostWorklist(ctx context.Context, name string) (storage.Worklist, error)
	// OutpostSimDevices lists the components a simulator beside the outpost serves.
	OutpostSimDevices(ctx context.Context, name string, read, simRead scope.Set) ([]storage.SimDevice, error)
	// OutpostSimWebhooks reads the webhook subscriptions of the components the
	// simulator serves (ADR-1370), for its device list alone.
	OutpostSimWebhooks(ctx context.Context, name string) (map[string]storage.SimWebhook, error)
	// PusherSimImpairments reads what is broken on the simulated services that
	// only push (#3633), by name.
	PusherSimImpairments(ctx context.Context, names []string) (map[string]impair.Impairment, error)
	// SimMeetings reads the meetings people started in simulated rooms (#4301).
	SimMeetings(ctx context.Context, within time.Duration) ([]storage.SimMeeting, error)
	RecordHeartbeat(ctx context.Context, name, release string) error
	// GetOutpost reads the release an outpost last named, before a run is
	// pushed to it (#3403).
	GetOutpost(ctx context.Context, name string, read scope.Set) (*storage.Outpost, error)
	// WorklistChanges announces each outpost a committed write changed the
	// worklist of (#1945), so the bus nudges it to pull now. A nil channel
	// announces nothing.
	WorklistChanges(ctx context.Context) (<-chan string, error)
	// OutpostCheckins and RecordPlatformMetrics are the check-in age timer's
	// read and write (#1625): every claimed outpost's last word, and the age
	// written on its platform component.
	OutpostCheckins(ctx context.Context) ([]storage.OutpostCheckin, error)
	// RecordHeardAges writes how long each service that only pushes has been
	// quiet (#3633), over the whole set at once.
	RecordHeardAges(ctx context.Context) (int, error)
	// RecordPresencePass marks the records not reported in time as missing and
	// writes the presence of every record that changed (#3633).
	RecordPresencePass(ctx context.Context) (int, error)
	// MatchRecords links each record a service reports to what its driver's
	// match lines say it is (#3760), over what changed since it last ran.
	MatchRecords(ctx context.Context) (storage.MatchResult, error)
	SettleRecordValues(ctx context.Context) error
	PruneRecords(ctx context.Context, before time.Time, limit int) (int64, error)
	PruneUnmatchedRecords(ctx context.Context, before time.Time, limit int) (int64, error)
	RecordPlatformMetrics(ctx context.Context, rows []storage.PlatformMetric) error
	// StampRuleSweep, MarkServerSeen, ReleaseRuleSweep and ServerSweepAges are
	// the rule sweep age's shared-database half (#1986): this server's
	// completed sweep, that it is alive, its clean stop, and the stamp of
	// every server seen within a window as a peer reads it.
	StampRuleSweep(ctx context.Context, componentID string) error
	MarkServerSeen(ctx context.Context, componentID string) error
	ReleaseRuleSweep(ctx context.Context, componentID string) error
	ServerSweepAges(ctx context.Context, seenWithin time.Duration) ([]storage.ServerSweepAge, error)
	// CommandQueueHealth is the command queue health timer's read (#1626):
	// every outpost's queue, and the window's counts since the previous read.
	CommandQueueHealth(ctx context.Context, since time.Time) (storage.CommandQueueRead, error)
	// RecordOrphanedBatches counts an outpost's batches the confinement fence
	// orphaned (#1200), once per flush rather than per batch.
	RecordOrphanedBatches(ctx context.Context, name string, batches int64, at time.Time) error
	// The command wire (#815): resolve-and-dispatch an outpost's pending command
	// queue, and record its execution reports.
	PendingOutpostCommands(ctx context.Context, name string) ([]storage.CommandDelivery, error)
	RecordCommandExecution(ctx context.Context, name string, commandID int64, execErr, reply string) error
	RecordUnansweredExecution(ctx context.Context, name string, commandID int64, execErr, reply string) error
	RecordListedExecution(ctx context.Context, name string, commandID int64, execErr, reply string, unanswered bool) error
	OpenCommandRuns(ctx context.Context, name string) ([]storage.CommandRun, error)
	SweepCommandSettlements(ctx context.Context) error
	// LinkRelated makes the links of the related_to correlation rules (#4198).
	LinkRelated(ctx context.Context) error
	// SweepEventRules acts on event rule streaks held for their sustain.
	SweepEventRules(ctx context.Context, now time.Time) error
	// ReconcileEventRules heals rule state that disagrees with a series'
	// newest sample, reading samples past from.
	ReconcileEventRules(ctx context.Context, st *storage.RuleReconcileState) error
	// The clock's leases (ADR-0419 as amended, #3301): one row per job, judged by
	// the database clock, the epoch the fencing token.
	clock.Leases
	// ReadLease reads a lease by name; ok is false when it was never taken.
	ReadLease(ctx context.Context, name string) (storage.Lease, bool, error)
	// EndTableInstances ends the table rows past their table's expiry, and
	// those of tables no longer read, as of now (#2887).
	EndTableInstances(ctx context.Context, now time.Time) (storage.TableInstanceEnds, error)
	// DiscoverSwitchPorts reconciles every switch's LLDP neighbor and
	// forwarding tables into the connections it proposes (#2875).
	DiscoverSwitchPorts(ctx context.Context, now time.Time) (storage.DependencyDiscovery, error)
	// CalcTick is one pass of the evaluation pipeline's calc tick (#996,
	// #3249): it serves the pending calc rule marks in set-based batches,
	// returning how many it served.
	CalcTick(ctx context.Context) (storage.CalcDrain, error)
	// The telemetry ingest consumer surface: resolve+confine a tick's task
	// owners, snapshot the sample catalog (reject-not-project), and write the
	// typed rows through one LandBatch. The catalog is two lanes (#587):
	// metric_type names route to the metric sink, property_type names to property.
	// ResolveTaskOwners resolves every task an outpost's tick names in one read
	// (#1582), each confined to the outpost; a task that is not the outpost's is
	// absent from the map, an orphan.
	ResolveTaskOwners(ctx context.Context, outpostName string, taskIDs []string) (map[string]storage.TaskOwner, error)
	// GoneTasks reports which task ids have no task row, so an orphaned group
	// for a deleted task counts as task-gone, not loss. It is asked only about
	// the ids ResolveTaskOwners left out.
	GoneTasks(ctx context.Context, taskIDs []string) (map[string]bool, error)
	// ResolveRecordOwners resolves the records one batch names on each service
	// against that service's live manages relationships, every service in
	// one read (#1282, #1582, #3633), in system mode.
	ResolveRecordOwners(ctx context.Context, ids map[string][]storage.IdentityKey) (map[string]*storage.IdentityResolution, error)
	ListMetricTypes(ctx context.Context) ([]storage.MetricType, error)
	ListPropertyTypes(ctx context.Context) ([]storage.PropertyType, error)
	// The event-type catalog snapshot: with the log kind gone from property_type,
	// a registered event_type name routes a natively-published occurrence (an xAPI
	// event, a trap) to the event sink (kind "event") as a caught event (ADR-0066).
	ListEventTypes(ctx context.Context) ([]storage.EventType, error)
	// CatalogFingerprint digests the rows the catalog is built from, so the
	// consumer reuses its catalog until a catalog changes (#1279).
	CatalogFingerprint(ctx context.Context) (string, error)
	// CommandTargetedProperties is the property type names some command type
	// targets, kept beside the catalog and carried on each batch (#1299).
	CommandTargetedProperties(ctx context.Context) (map[string]bool, error)
	// ComparedRecordFields is the fields kept with each record a service
	// reports, those some driver matches records by (#3760), read when the
	// catalog cache rebuilds.
	ComparedRecordFields(ctx context.Context) (map[string]bool, error)
	// LandBatch writes one batch's every sink (the raw log lanes, ADR-0066 and
	// #589, and the three typed sample lanes) in one transaction under the
	// batch's receipt (#311): all or nothing, and an id that already landed
	// writes nothing. The property lane is transition-only, its guard held in
	// the insert (#455). An outpost tick's groups land or drop one by one
	// (#1582): a refused group is reported in the result, its siblings land.
	LandBatch(ctx context.Context, b storage.IngestBatch) (storage.LandResult, error)
	// RecordTermedBatch writes the receipt of a batch the consumer Terms
	// whole (#1691), its declared items under the Term's cause, so they read
	// as that cause rather than missing. A later copy that lands replaces it.
	RecordTermedBatch(ctx context.Context, b storage.TermedBatch) error
	// PruneTelemetryReceipts deletes the receipts of batches landed before
	// before, past the horizon a copy of the batch could still arrive in.
	PruneTelemetryReceipts(ctx context.Context, before time.Time, batch int) (int64, error)
	// RetentionWindows and PruneSamples are the sample retention pass's (#417):
	// the windows from the settings store, and one bounded chunk of one lane.
	RetentionWindows(ctx context.Context) (settings.RetentionSettings, error)
	PruneSamples(ctx context.Context, lane string, before time.Time, limit int) (int64, error)
	// EnsureMetricPartitions and DropMetricPartitions are the metric table's
	// daily roll (#420, #1527): three days ahead at boot and on every
	// retention pass, and each day past every window dropped whole;
	// SummarizeMetricPartitions summarizes each finished day's block range
	// indexes after (#1929).
	EnsureMetricPartitions(ctx context.Context) ([]string, error)
	DropMetricPartitions(ctx context.Context, before time.Time) ([]string, error)
	SummarizeMetricPartitions(ctx context.Context) ([]string, error)
	// RetentionStatus is the storage read after each pass (#1629): the
	// metric partitions held and the stored tables' and database's bytes.
	RetentionStatus(ctx context.Context) (storage.RetentionStatus, error)
	// InsertLogLines is the housekeeping narration's write (#1708): what a
	// retention pass or the boot's partition check did, as log lines on the
	// server's platform component.
	InsertLogLines(ctx context.Context, lines []storage.LogLineWrite) error
	// CompactMetricTrends and PruneMetricTrends are the trend tier's (#1276):
	// hours closed into trends on every pass, and the trend window kept.
	CompactMetricTrends(ctx context.Context, maxHours, laneDays int) (storage.TrendCompaction, error)
	PruneMetricTrends(ctx context.Context, before time.Time, limit int) (int64, error)
	// CompactPropertyStateTrends and PrunePropertyStateTrends are the
	// time-in-state rollup's (#3169), beside the trend tier's.
	CompactPropertyStateTrends(ctx context.Context, maxHours, laneDays int) (storage.TrendCompaction, error)
	PrunePropertyStateTrends(ctx context.Context, before time.Time, limit int) (int64, error)
	// PruneCalcFoldHours is the incremental folds' (#3103): kept hours past
	// every fold's reach, and the generations no kept hour needs any more.
	PruneCalcFoldHours(ctx context.Context, before time.Time, limit int) (int64, error)
	// CompactMetricBlocks is the compacted tier's fold (#1528): closed days
	// folded into lossless blocks on every pass, beside the raw rows.
	CompactMetricBlocks(ctx context.Context, f storage.BlockFold) (storage.BlockCompaction, error)
	// AssistantSettings and PruneAssistantConversations keep the stored
	// omnibot conversations to their window (#2113).
	AssistantSettings(ctx context.Context) (settings.AssistantSettings, error)
	PruneAssistantConversations(ctx context.Context, before time.Time, limit int) (int64, error)
	// PruneEndedInstances drops up to limit ended table instances and the
	// series they held, once their samples are pruned (#2887).
	PruneEndedInstances(ctx context.Context, before time.Time, limit int) (int64, error)
	// PruneLogs is one chunk of one log table's severity band (#417).
	PruneLogs(ctx context.Context, table, band string, before time.Time, limit int) (int64, error)
	// RetentionOverrides and PruneSamplesOfType are the types with retention
	// windows of their own, and one chunk of one such type (#417).
	RetentionOverrides(ctx context.Context) ([]storage.TypeRetention, error)
	PruneSamplesOfType(ctx context.Context, lane, typeID string, days int, before time.Time, limit int) (int64, error)
}

// outpostAuth implements server.Authentication (the in-process
// CustomClientAuthentication callback). It admits four kinds of client: the
// server's own internal client (token = the boot secret, full permissions), the
// server's own collection engine (username = the server token, password = a
// secret made at boot, the subjects of that name only), an outpost by its
// certificate, with outpost-scoped subject permissions, and an outpost that is
// enrolling (username = outpost.name, password = the enrollment token's secret),
// which may ask for its certificate and do nothing else (#1250).
type outpostAuth struct {
	store         Store
	ca            *busca.CA
	internalToken string
	// serverSecret is the password of the server's own collection engine
	// (#3513), which logs in under storage.ServerToken.
	serverSecret string
}

// Check authenticates a connecting client and, on success, registers the user's
// subject permissions. An outpost password is hashed and matched against the stored
// enrollment token; the cleartext never leaves this function.
func (a *outpostAuth) Check(c server.ClientAuthentication) bool {
	opts := c.GetOpts()

	// The server's own internal client authenticates with the boot token.
	if opts.Token != "" {
		if subtle.ConstantTimeCompare([]byte(opts.Token), []byte(a.internalToken)) == 1 {
			c.RegisterUser(&server.User{Permissions: fullPermissions()})
			return true
		}
		return false
	}

	name, pass := opts.Username, opts.Password
	if name == "" {
		return false
	}
	if pass == "" {
		return a.checkCertificate(c, name)
	}
	// The server's own collection engine (#3513) is no outpost: it logs in
	// under the server token with the secret the server made at boot, held in
	// memory, and it gets the subjects of that name and no others.
	if storage.IsServerToken(name) {
		if subtle.ConstantTimeCompare([]byte(pass), []byte(a.serverSecret)) != 1 {
			return false
		}
		c.RegisterUser(&server.User{Username: name, Permissions: outpostPermissions(name)})
		return true
	}
	sum := sha256.Sum256([]byte(pass))
	ctx, cancel := context.WithTimeout(context.Background(), authDeadline)
	defer cancel()
	ok, err := a.store.AuthenticateOutpost(ctx, name, hex.EncodeToString(sum[:]))
	if err != nil || !ok {
		return false
	}
	c.RegisterUser(&server.User{Username: name, Permissions: enrollPermissions(name)})
	return true
}

// checkCertificate admits an outpost by the certificate it showed. The
// certificate says which outpost it is, and the store whether its key still is
// that outpost's.
func (a *outpostAuth) checkCertificate(c server.ClientAuthentication, name string) bool {
	named, key, err := a.ca.VerifyOutpost(c.GetTLSConnectionState(), time.Now())
	if err != nil || named != name || storage.IsServerToken(name) {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), authDeadline)
	defer cancel()
	if ok, err := a.store.OutpostKeyHolds(ctx, name, key); err != nil || !ok {
		return false
	}
	c.RegisterUser(&server.User{Username: name, Permissions: outpostPermissions(name)})
	return true
}
