package bus

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/storage"
	ogv1 "github.com/hyperscaleav/omniglass/proto/og/v1"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// SetTelemetryAckWait shortens how long the stream waits for an ack before it
// redelivers, for a test that kills a consumer and waits on the redelivery;
// the returned func restores it. The bus tests run serially, so the shared
// value is never read by two at once.
func SetTelemetryAckWait(d time.Duration) (restore func()) {
	prior := telemetryAckWait
	telemetryAckWait = d
	return func() { telemetryAckWait = prior }
}

// SetOrphanWindow sets how often one outpost's orphaned batches are warned about
// and how often their count reaches the store, for a test of #1200; the
// returned func restores both. It applies to a Server built after it.
func SetOrphanWindow(window, flush time.Duration) (restore func()) {
	pw, pf := orphanWindow, orphanFlushEvery
	orphanWindow, orphanFlushEvery = window, flush
	return func() { orphanWindow, orphanFlushEvery = pw, pf }
}

// SetLaneLogEvery shortens how often the ingest lane logs its tally, for a
// test that reads the line; it returns the restore.
func SetLaneLogEvery(every time.Duration) (restore func()) {
	prior := laneLogEvery
	laneLogEvery = every
	return func() { laneLogEvery = prior }
}

// LandPushAs lands b on the push path under the given id, as PublishTelemetry
// does under a fresh one: what a pusher's retry looks like to the receipt.
func (s *Server) LandPushAs(ctx context.Context, b *ogv1.TelemetryBatch, id string) error {
	return s.landPush(ctx, b, id)
}

// SetTelemetryNakDelay sets the base of the backoff a transiently failed
// batch is redelivered after; the returned func restores it.
func SetTelemetryNakDelay(d time.Duration) (restore func()) {
	prior := telemetryNakDelay
	telemetryNakDelay = d
	return func() { telemetryNakDelay = prior }
}

// MaxPayload is the largest message the bus accepts, as the server's own
// client reads it from the server.
func (s *Server) MaxPayload() int64 { return s.nc.MaxPayload() }

// AsTick is a one-task batch as the outpost tick that carries it (#1582): its
// task's rows in the tick's one group.
func AsTick(ev *ogv1.TelemetryBatch) *ogv1.TelemetryBatch { return asTick(ev) }

// CalcPassNow runs one calc pass now, as the calc tick does each
// calcTickEvery, so a test reads the pass's figures without waiting on it.
func (s *Server) CalcPassNow(ctx context.Context)      { s.calcPass(ctx) }
func (s *Server) RuleSweepTickNow(ctx context.Context) { s.ruleSweepTick(ctx) }

// HeartbeatFailLog is the warning a run of failed heartbeat writes logs once.
const HeartbeatFailLog = heartbeatFailLog

// NumRoutes is how many route connections the bus node holds to its peers
// (#3267).
func (s *Server) NumRoutes() int { return s.ns.NumRoutes() }

// InternalToken is the server's own client credential, for a test that reads
// JetStream state as the server does.
func (s *Server) InternalToken() string { return s.internalToken }

// RouteAddr is where the bus node listens for its peers' routes (#3267).
func (s *Server) RouteAddr() string { return s.ns.ClusterAddr().String() }

// SetClockLease shortens the clock's lease for servers built after it, so a
// test sees a lease move to a survivor in seconds; it returns the restore.
func SetClockLease(d time.Duration) (restore func()) {
	prior := clockLease
	clockLease = d
	return func() { clockLease = prior }
}

// SetLandDeadline shortens the bound on one landing, for a test of a database
// that never answers; it returns the restore.
func SetLandDeadline(d time.Duration) (restore func()) {
	prior := landDeadline
	landDeadline = d
	return func() { landDeadline = prior }
}

// SetLandTakeHook runs fn where a landing is about to be counted, for a test
// that holds a request there while the server shuts down; it returns the
// restore.
func SetLandTakeHook(fn func()) (restore func()) {
	prior := landTakeHook
	landTakeHook = fn
	return func() { landTakeHook = prior }
}

// SetLegacyDrainHook runs fn with the booting server's client URL, once the
// legacy stream is off the telemetry subjects and before its batches land; it
// returns the restore.
func SetLegacyDrainHook(fn func(clientURL string)) (restore func()) {
	prior := legacyDrainHook
	legacyDrainHook = fn
	return func() { legacyDrainHook = prior }
}

// SetLegacyDrainWait bounds the boot's drain of a legacy stream, for a test of
// a drain that cannot finish; it returns the restore.
func SetLegacyDrainWait(d time.Duration) (restore func()) {
	prior := legacyDrainWait
	legacyDrainWait = d
	return func() { legacyDrainWait = prior }
}

// PauseAfterLaneStop makes the drain's stop wait d after it has signalled the
// pull loop and before it waits for the loop to finish, so the loop has time to
// unsubscribe first (the order that hid a landing still in flight, #3388); it
// returns the restore.
func PauseAfterLaneStop(d time.Duration) (restore func()) {
	prior := laneStopPause
	laneStopPause = func() { time.Sleep(d) }
	return func() { laneStopPause = prior }
}

// TelemetryStreamState reads OG_TELEMETRY over the server's own client: whether
// it exists, the subjects it captures and the messages it holds.
func (s *Server) TelemetryStreamState(ctx context.Context) (exists bool, subjects []string, msgs uint64, err error) {
	js, err := jetstream.New(s.nc)
	if err != nil {
		return false, nil, 0, err
	}
	st, err := js.Stream(ctx, telemetryStream)
	if errors.Is(err, jetstream.ErrStreamNotFound) {
		return false, nil, 0, nil
	}
	if err != nil {
		return false, nil, 0, err
	}
	info := st.CachedInfo()
	return true, info.Config.Subjects, info.State.Msgs, nil
}

// CreateLegacyTelemetryStream makes this server look like one an earlier
// release left behind: the request subscription is dropped (the stream is what
// answers the outpost's subject then) and OG_TELEMETRY and its durables are
// created as that release did (a work queue filing each outpost's batches
// under one of four partitions, a durable for each), with nothing consuming
// them. A batch published to the subject is then stored, to wait for the next
// boot's drain.
func (s *Server) CreateLegacyTelemetryStream() error {
	for _, sub := range s.subs {
		if sub.Subject == collection.TelemetryWildcard {
			_ = sub.Unsubscribe()
		}
	}
	js, err := jetstream.New(s.nc)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	const partitions = 4
	stream, err := js.CreateOrUpdateStream(ctx, jetstream.StreamConfig{
		Name:       telemetryStream,
		Subjects:   []string{collection.TelemetryWildcard, telemetryPrefix + "*.*", collection.APITelemetrySubject},
		Retention:  jetstream.WorkQueuePolicy,
		Duplicates: 5 * time.Minute,
		SubjectTransform: &jetstream.SubjectTransformConfig{
			Source:      collection.TelemetryWildcard,
			Destination: fmt.Sprintf("%s{{partition(%d,1)}}.{{wildcard(1)}}", telemetryPrefix, partitions),
		},
	})
	if err != nil {
		return err
	}
	if _, err := stream.CreateOrUpdateConsumer(ctx, laneConfig("og-telemetry-worker", []string{collection.TelemetryWildcard, collection.APITelemetrySubject})); err != nil {
		return err
	}
	for i := range partitions {
		if _, err := stream.CreateOrUpdateConsumer(ctx, laneConfig(fmt.Sprintf("og-telemetry-worker-%d", i), []string{fmt.Sprintf("%s%d.*", telemetryPrefix, i)})); err != nil {
			return err
		}
	}
	return nil
}

// ForceJetStream makes servers built after it run JetStream whatever their
// store holds, as the release before #3302 did on every boot, so a test can
// leave an old install's stream behind; it returns the restore.
func ForceJetStream() (restore func()) {
	prior := jetStreamForced
	jetStreamForced = true
	return func() { jetStreamForced = prior }
}

// JetStreamEnabled is whether the bus member runs JetStream.
func (s *Server) JetStreamEnabled() bool { return s.ns.JetStreamEnabled() }

// SetCallbackDeadlines shortens the bounds on a control-plane callback and on
// an outpost authentication; it returns the restore.
func SetCallbackDeadlines(callback, auth time.Duration) (restore func()) {
	pc, pa := callbackDeadline, authDeadline
	callbackDeadline, authDeadline = callback, auth
	return func() { callbackDeadline, authDeadline = pc, pa }
}

// ReconcileWakes subscribes to the partitions the store holds now, as the wake
// hub does each second, so a test reads the result without waiting on it.
func (s *Server) ReconcileWakes() { s.wake.reconcile() }

// WakeInterest is whether a subscriber of partition's wake subject is known to
// this node's bus member: a request on it that times out has a subscriber that
// does not reply, one that fails at once has none.
func (s *Server) WakeInterest(partition int) bool {
	_, err := s.nc.Request(WakeSubject(partition), []byte("[]"), 200*time.Millisecond)
	return errors.Is(err, nats.ErrTimeout)
}

// DropWakeReceive throws away every wake this node's subscriptions deliver,
// the wake lost on its way in.
func (s *Server) DropWakeReceive(drop bool) { s.wake.dropReceive.Store(drop) }

// FailWakePublish makes every wake this node publishes fail with err; nil
// restores the publish.
func (s *Server) FailWakePublish(err error) {
	if err == nil {
		s.wake.publishErr.Store(nil)
		return
	}
	s.wake.publishErr.Store(&err)
}

// WireRoundTrip is a wake's value as the holder decodes it.
func WireRoundTrip(v any) any {
	b, _, _ := encodeWakes([]storage.Wake{{Value: v}})
	out, _ := decodeWakes(b)
	return out[0].Value
}

// Interest is how many subscriptions this node knows for subject, its own and
// the ones its peers told it about over the routes.
func (s *Server) Interest(subject string) int { return s.ns.GlobalAccount().Interest(subject) }

// ObservedSubject is the subject the read-again notices cross servers on.
const ObservedSubject = observedSubject

// SetEndedLoginsEvery sets how often open connections are checked, and returns
// what puts it back.
func SetEndedLoginsEvery(d time.Duration) (restore func()) {
	was := endedLoginsEvery
	endedLoginsEvery = d
	return func() { endedLoginsEvery = was }
}
