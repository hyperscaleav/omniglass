package bus

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"net"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/settings"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/sim/impair"
	"github.com/nats-io/nats-server/v2/server"
)

// fakeStore admits exactly one (outpost, token-hash) pair, so the auth callback can
// be unit-tested without a database.
type fakeStore struct {
	validName    string
	validHashHex string
	validKeyHex  string
}

func (f fakeStore) AuthenticateOutpost(_ context.Context, name, hashHex string) (bool, error) {
	return name == f.validName && hashHex == f.validHashHex, nil
}
func (f fakeStore) UseEnrollmentToken(context.Context, string, string, string) error { return nil }
func (f fakeStore) OutpostKeyHolds(_ context.Context, name, keyHashHex string) (bool, error) {
	return name == f.validName && keyHashHex == f.validKeyHex, nil
}
func (f fakeStore) OutpostKeys(context.Context) (map[string]string, error) { return nil, nil }
func (f fakeStore) PendingOutpostCommands(context.Context, string) ([]storage.CommandDelivery, error) {
	return nil, nil
}
func (f fakeStore) RecordCommandExecution(context.Context, string, int64, string, string) error {
	return nil
}
func (f fakeStore) RecordUnansweredExecution(context.Context, string, int64, string, string) error {
	return nil
}
func (f fakeStore) SweepCommandSettlements(context.Context) error    { return nil }
func (f fakeStore) LinkRelated(context.Context) error                { return nil }
func (f fakeStore) SweepEventRules(context.Context, time.Time) error { return nil }
func (f fakeStore) CalcTick(context.Context) (storage.CalcDrain, error) {
	return storage.CalcDrain{}, nil
}
func (f fakeStore) ReconcileEventRules(context.Context, *storage.RuleReconcileState) error {
	return nil
}
func (f fakeStore) EndTableInstances(context.Context, time.Time) (storage.TableInstanceEnds, error) {
	return storage.TableInstanceEnds{}, nil
}
func (f fakeStore) DiscoverSwitchPorts(context.Context, time.Time) (storage.DependencyDiscovery, error) {
	return storage.DependencyDiscovery{}, nil
}
func (f fakeStore) OutpostSimDevices(context.Context, string, scope.Set, scope.Set) ([]storage.SimDevice, error) {
	return nil, nil
}
func (f fakeStore) WorklistChanges(context.Context) (<-chan string, error) { return nil, nil }
func (f fakeStore) PusherSimImpairments(context.Context, []string) (map[string]impair.Impairment, error) {
	return nil, nil
}
func (f fakeStore) SimMeetings(context.Context, time.Duration) ([]storage.SimMeeting, error) {
	return nil, nil
}
func (f fakeStore) OutpostSimWebhooks(context.Context, string) (map[string]storage.SimWebhook, error) {
	return nil, nil
}
func (f fakeStore) OutpostWorklist(context.Context, string) (storage.Worklist, error) {
	return storage.Worklist{}, nil
}
func (f fakeStore) RecordHeartbeat(context.Context, string, string) error { return nil }

func (f fakeStore) GetOutpost(context.Context, string, scope.Set) (*storage.Outpost, error) {
	return &storage.Outpost{}, nil
}
func (f fakeStore) RecordHeardAges(context.Context) (int, error) {
	return 0, nil
}
func (f fakeStore) MatchRecords(context.Context) (storage.MatchResult, error) {
	return storage.MatchResult{}, nil
}

func (f fakeStore) ComparedRecordFields(context.Context) (map[string]bool, error) {
	return nil, nil
}

func (f fakeStore) RecordPresencePass(context.Context) (int, error) {
	return 0, nil
}
func (f fakeStore) OutpostCheckins(context.Context) ([]storage.OutpostCheckin, error) {
	return nil, nil
}
func (f fakeStore) RecordPlatformMetrics(context.Context, []storage.PlatformMetric) error {
	return nil
}
func (f fakeStore) StampRuleSweep(context.Context, string) error   { return nil }
func (f fakeStore) MarkServerSeen(context.Context, string) error   { return nil }
func (f fakeStore) ReleaseRuleSweep(context.Context, string) error { return nil }
func (f fakeStore) ServerSweepAges(context.Context, time.Duration) ([]storage.ServerSweepAge, error) {
	return nil, nil
}
func (f fakeStore) CommandQueueHealth(context.Context, time.Time) (storage.CommandQueueRead, error) {
	return storage.CommandQueueRead{}, nil
}
func (f fakeStore) ResolveTaskOwners(context.Context, string, []string) (map[string]storage.TaskOwner, error) {
	return map[string]storage.TaskOwner{}, nil
}
func (f fakeStore) GoneTasks(context.Context, []string) (map[string]bool, error) {
	return map[string]bool{}, nil
}
func (f fakeStore) ResolveRecordOwners(context.Context, map[string][]storage.IdentityKey) (map[string]*storage.IdentityResolution, error) {
	return nil, nil
}
func (f fakeStore) ListMetricTypes(context.Context) ([]storage.MetricType, error) {
	return nil, nil
}
func (f fakeStore) ListPropertyTypes(context.Context) ([]storage.PropertyType, error) {
	return nil, nil
}
func (f fakeStore) RecordOrphanedBatches(context.Context, string, int64, time.Time) error {
	return nil
}

func (f fakeStore) LandBatch(context.Context, storage.IngestBatch) (storage.LandResult, error) {
	return storage.LandResult{Landed: true}, nil
}
func (f fakeStore) RetentionWindows(context.Context) (settings.RetentionSettings, error) {
	return settings.RetentionSettings{MetricDays: 14, PropertyDays: 90, TrendDays: 730,
		DebugLogDays: 3, InfoLogDays: 14, WarningLogDays: 30, ErrorLogDays: 90, UnmatchedRecordDays: 7}, nil
}
func (f fakeStore) RetentionOverrides(context.Context) ([]storage.TypeRetention, error) {
	return nil, nil
}
func (f fakeStore) PruneSamplesOfType(context.Context, string, string, int, time.Time, int) (int64, error) {
	return 0, nil
}
func (f fakeStore) PruneLogs(context.Context, string, string, time.Time, int) (int64, error) {
	return 0, nil
}
func (f fakeStore) PruneSamples(context.Context, string, time.Time, int) (int64, error) {
	return 0, nil
}
func (f fakeStore) EnsureMetricPartitions(context.Context) ([]string, error) { return nil, nil }
func (f fakeStore) CompactMetricTrends(context.Context, int, int) (storage.TrendCompaction, error) {
	return storage.TrendCompaction{}, nil
}
func (f fakeStore) PruneMetricTrends(context.Context, time.Time, int) (int64, error) { return 0, nil }
func (f fakeStore) CompactPropertyStateTrends(context.Context, int, int) (storage.TrendCompaction, error) {
	return storage.TrendCompaction{}, nil
}
func (f fakeStore) PrunePropertyStateTrends(context.Context, time.Time, int) (int64, error) {
	return 0, nil
}
func (f fakeStore) PruneCalcFoldHours(context.Context, time.Time, int) (int64, error) {
	return 0, nil
}
func (f fakeStore) AssistantSettings(context.Context) (settings.AssistantSettings, error) {
	return settings.AssistantSettings{}, nil
}
func (f fakeStore) SettleRecordValues(context.Context) error { return nil }
func (f fakeStore) PruneUnmatchedRecords(context.Context, time.Time, int) (int64, error) {
	return 0, nil
}

func (f fakeStore) PruneRecords(context.Context, time.Time, int) (int64, error) {
	return 0, nil
}
func (f fakeStore) PruneEndedInstances(context.Context, time.Time, int) (int64, error) {
	return 0, nil
}
func (f fakeStore) PruneAssistantConversations(context.Context, time.Time, int) (int64, error) {
	return 0, nil
}
func (f fakeStore) CompactMetricBlocks(context.Context, storage.BlockFold) (storage.BlockCompaction, error) {
	return storage.BlockCompaction{}, nil
}
func (f fakeStore) DropMetricPartitions(context.Context, time.Time) ([]string, error) {
	return nil, nil
}
func (f fakeStore) SummarizeMetricPartitions(context.Context) ([]string, error) { return nil, nil }
func (f fakeStore) RetentionStatus(context.Context) (storage.RetentionStatus, error) {
	return storage.RetentionStatus{}, nil
}
func (f fakeStore) RecordTermedBatch(context.Context, storage.TermedBatch) error { return nil }
func (f fakeStore) InsertLogLines(context.Context, []storage.LogLineWrite) error { return nil }
func (f fakeStore) PruneTelemetryReceipts(context.Context, time.Time, int) (int64, error) {
	return 0, nil
}
func (f fakeStore) ListEventTypes(context.Context) ([]storage.EventType, error) {
	return nil, nil
}
func (f fakeStore) CatalogFingerprint(context.Context) (string, error) { return "", nil }
func (f fakeStore) RecordListedExecution(context.Context, string, int64, string, string, bool) error {
	return nil
}
func (f fakeStore) OpenCommandRuns(context.Context, string) ([]storage.CommandRun, error) {
	return nil, nil
}

func (f fakeStore) CommandTargetedProperties(context.Context) (map[string]bool, error) {
	return nil, nil
}

// fakeClientAuth is a minimal server.ClientAuthentication that carries the
// presented options and captures the RegisterUser call.
type fakeClientAuth struct {
	opts       *server.ClientOpts
	registered *server.User
}

func (f *fakeClientAuth) GetOpts() *server.ClientOpts                 { return f.opts }
func (f *fakeClientAuth) RegisterUser(u *server.User)                 { f.registered = u }
func (f *fakeClientAuth) GetTLSConnectionState() *tls.ConnectionState { return nil }
func (f *fakeClientAuth) RemoteAddress() net.Addr                     { return nil }
func (f *fakeClientAuth) GetNonce() []byte                            { return nil }
func (f *fakeClientAuth) Kind() int                                   { return 0 }
func (f *fakeClientAuth) GetID() uint64                               { return 0 }

func TestAuthCheck(t *testing.T) {
	pass := "enroll-secret"
	sum := sha256.Sum256([]byte(pass))
	store := fakeStore{validName: "outpost-a", validHashHex: hex.EncodeToString(sum[:])}
	a := &outpostAuth{store: store, internalToken: "boot-secret"}

	// Internal client: right token -> full permissions.
	c := &fakeClientAuth{opts: &server.ClientOpts{Token: "boot-secret"}}
	if !a.Check(c) || c.registered == nil || c.registered.Permissions.Publish.Allow[0] != ">" {
		t.Fatalf("internal token: want admit with full perms, got %+v", c.registered)
	}
	// Wrong internal token -> reject.
	c = &fakeClientAuth{opts: &server.ClientOpts{Token: "nope"}}
	if a.Check(c) {
		t.Fatalf("wrong internal token: want reject")
	}

	// Outpost: right creds -> admit with outpost-scoped perms.
	c = &fakeClientAuth{opts: &server.ClientOpts{Username: "outpost-a", Password: pass}}
	if !a.Check(c) || c.registered == nil {
		t.Fatalf("outpost right creds: want admit")
	}
	// The token opens the request for a certificate and nothing else (#1250).
	if p := c.registered.Permissions; len(p.Publish.Allow) != 1 || p.Publish.Allow[0] != "og.v1.enroll.outpost-a" ||
		len(p.Subscribe.Allow) != 1 || p.Subscribe.Allow[0] != "_ENROLL.outpost-a.>" {
		t.Fatalf("a token's grant: %v and %v, want its enrollment alone", p.Publish.Allow, p.Subscribe.Allow)
	}
	// Outpost: wrong password -> reject, no registration.
	c = &fakeClientAuth{opts: &server.ClientOpts{Username: "outpost-a", Password: "wrong"}}
	if a.Check(c) || c.registered != nil {
		t.Fatalf("outpost wrong password: want reject")
	}
	// Empty creds -> reject.
	c = &fakeClientAuth{opts: &server.ClientOpts{}}
	if a.Check(c) {
		t.Fatalf("empty creds: want reject")
	}
}

// The server's own collection engine logs in under the server token with the
// secret the bus made at boot: it needs no row, gets the server token's
// subjects and no outpost's, and a wrong secret or a token no secret backs is
// refused (#3513).
func TestAuthCheckAdmitsTheServersOwnCollectionUnderItsToken(t *testing.T) {
	sum := sha256.Sum256([]byte("enroll-secret"))
	// The store would admit the token's own name if asked, so a pass here
	// shows the secret decides, not the database.
	store := fakeStore{validName: storage.ServerToken, validHashHex: hex.EncodeToString(sum[:])}
	a := &outpostAuth{store: store, internalToken: "boot-secret", serverSecret: "server-secret"}

	c := &fakeClientAuth{opts: &server.ClientOpts{Username: storage.ServerToken, Password: "server-secret"}}
	if !a.Check(c) || c.registered == nil {
		t.Fatalf("the server's login: want admit")
	}
	pub := c.registered.Permissions.Publish.Allow
	if pub[1] != "og.v1.heartbeat."+storage.ServerToken {
		t.Fatalf("the server's grant is not scoped to its token: %v", pub)
	}
	for _, s := range pub {
		if s == ">" || s == "og.v1.heartbeat.outpost-a" {
			t.Fatalf("the server's grant reaches beyond its token: %v", pub)
		}
	}
	for _, pass := range []string{"wrong", "enroll-secret", ""} {
		c = &fakeClientAuth{opts: &server.ClientOpts{Username: storage.ServerToken, Password: pass}}
		if a.Check(c) || c.registered != nil {
			t.Fatalf("the server token with password %q: want reject", pass)
		}
	}
}
