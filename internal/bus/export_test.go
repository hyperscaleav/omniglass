package bus

import (
	"context"
	"errors"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/delivery"
	ogv1 "github.com/hyperscaleav/omniglass/proto/og/v1"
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

// UseTelemetryLanes puts the server on the JetStream lanes the outposts and
// the push path used before #3300: the request subscription is dropped (the
// stream and the subscription both answer the outpost's subject) and the
// stream and its durables are created, as a boot did. For the tests that drive
// the lane path itself, which stays until #3302 removes it.
func (s *Server) UseTelemetryLanes() error {
	for _, sub := range s.subs {
		if sub.Subject == collection.TelemetryWildcard {
			_ = sub.Unsubscribe()
		}
	}
	return s.startTelemetryConsumer()
}

// PublishTelemetryOnLane is the push path as it was before #3300: the batch,
// stamped with the push ledger, is published to the stream and acked when the
// stream has stored it, landing later on a lane. It needs UseTelemetryLanes.
func (s *Server) PublishTelemetryOnLane(ctx context.Context, b *ogv1.TelemetryBatch) error {
	return s.push.Publish(ctx, delivery.BatchItems(b), func(st delivery.Stamp) error {
		b.Ledger = st.Proto()
		_, err := s.publishTelemetry(ctx, b, collection.NewBatchID())
		return err
	})
}

// PublishTelemetryAs publishes b on the lane push path under the given id, and
// reports whether the stream held it as a duplicate of a copy it had already
// stored: what a publisher's retry looks like to the stream. It needs
// UseTelemetryLanes.
func (s *Server) PublishTelemetryAs(ctx context.Context, b *ogv1.TelemetryBatch, id string) (bool, error) {
	return s.publishTelemetry(ctx, b, id)
}

// LandPushAs lands b on the push path under the given id, as PublishTelemetry
// does under a fresh one: what a pusher's retry looks like to the receipt.
func (s *Server) LandPushAs(ctx context.Context, b *ogv1.TelemetryBatch, id string) error {
	return s.landPush(ctx, b, id)
}

// DeleteTelemetryStream deletes OG_TELEMETRY (its consumer with it), so a
// publish has no stream to store it.
func (s *Server) DeleteTelemetryStream(ctx context.Context) error {
	s.stopLanes()
	js, err := jetstream.New(s.nc)
	if err != nil {
		return err
	}
	return js.DeleteStream(ctx, telemetryStream)
}

// StopTelemetryLanes stops every lane's pull loop and leaves the stream and
// its durables as they are, as a server that stops does.
func (s *Server) StopTelemetryLanes() { s.stopLanes() }

// StopTelemetryLanesCountingLive stops the lanes as StopTelemetryLanes does
// and returns how many of their pull loops still held their subscription at
// the instant the stop returned: a loop that does can still take a batch.
func (s *Server) StopTelemetryLanesCountingLive() int {
	s.lanesMu.Lock()
	lanes := append([]*ingestLane(nil), s.lanes...)
	s.lanesMu.Unlock()
	s.stopLanes()
	live := 0
	for _, l := range lanes {
		select {
		case <-l.cc.Closed():
		default:
			live++
		}
	}
	return live
}

// DeletePartitionDurables deletes every partition's durable and leaves the
// batches filed under them, as a durable lost while its batches stay.
func (s *Server) DeletePartitionDurables(ctx context.Context) error {
	for i := range s.partitions {
		if err := s.telemetry.DeleteConsumer(ctx, partitionDurable(i)); err != nil {
			return err
		}
	}
	return nil
}

// UnpartitionTelemetryStream stores outpost batches under the outpost's own subject
// again, as the stream did before it filed them by partition.
func (s *Server) UnpartitionTelemetryStream(ctx context.Context) error {
	js, err := jetstream.New(s.nc)
	if err != nil {
		return err
	}
	stream, err := js.Stream(ctx, telemetryStream)
	if err != nil {
		return err
	}
	cfg := stream.CachedInfo().Config
	cfg.SubjectTransform = nil
	_, err = js.UpdateStream(ctx, cfg)
	return err
}

// RestartTelemetryConsumer creates the stream and its consumer again, as the
// server does at start.
func (s *Server) RestartTelemetryConsumer() error {
	return s.startTelemetryConsumer()
}

// TelemetryBacklog is how many batches OG_TELEMETRY still holds. The stream
// is a work queue, so a batch leaves it only when the consumer acks it: zero
// means every batch published so far, a redelivery included, was taken and
// acked.
func (s *Server) TelemetryBacklog(ctx context.Context) (uint64, error) {
	if s.js == nil {
		return 0, nil // no stream: the lanes are not in use (UseTelemetryLanes)
	}
	stream, err := s.js.Stream(ctx, telemetryStream)
	if err != nil {
		return 0, err
	}
	info, err := stream.Info(ctx)
	if err != nil {
		return 0, err
	}
	return info.State.Msgs, nil
}

// TelemetryDuplicateWindow is how long OG_TELEMETRY, as the server created
// it, remembers a batch's Nats-Msg-Id.
func (s *Server) TelemetryDuplicateWindow(ctx context.Context) (time.Duration, error) {
	stream, err := s.js.Stream(ctx, telemetryStream)
	if err != nil {
		return 0, err
	}
	info, err := stream.Info(ctx)
	if err != nil {
		return 0, err
	}
	return info.Config.Duplicates, nil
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

// CalcPassNow runs one calc drain now, as the calc tick does each
// calcTickEvery, so a test reads the pass's figures without waiting on it.
func (s *Server) CalcPassNow(ctx context.Context) { s.calcPass(ctx) }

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

// PrepareTelemetryLanes creates the lane durables as a boot attempt does and
// reports how many it made, without starting any of them (#3267).
func (s *Server) PrepareTelemetryLanes() (int, error) {
	pending, err := s.prepareTelemetryLanes(s.telemetry, 0)
	return len(pending), err
}

// NumLanes is how many ingest lanes are consuming.
func (s *Server) NumLanes() int {
	s.lanesMu.Lock()
	defer s.lanesMu.Unlock()
	return len(s.lanes)
}

// Partitions is the lane count the server runs.
func (s *Server) Partitions() int { return s.partitions }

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
// created as that release did, with nothing consuming them. A batch published
// to the subject is then stored, to wait for the next boot's drain.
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
	s.js = js
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	stream, prior, err := s.ensureTelemetryStream(ctx, js)
	if err != nil {
		return err
	}
	_, err = s.prepareTelemetryLanes(stream, prior)
	return err
}
