package outpost

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/delivery"
	"github.com/hyperscaleav/omniglass/internal/metrictime"
	ogv1 "github.com/hyperscaleav/omniglass/proto/og/v1"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// The spool's caps (#454): how many batches, how many encoded bytes, and how
// long, an outpost holds while no server will commit them. Past any of them
// the oldest batch is dropped, so an outpost behind a long outage keeps the newest
// stretch of what it collected, and says how much it dropped. The age cap sits
// well inside the server's receipt horizon (24 hours, ADR-0311): a batch a
// server committed but whose ack was lost cannot come back after its receipt
// is pruned and land twice.
const (
	maxSpoolBatches = 10000
	maxSpoolBytes   = 16 << 20
	maxSpoolAge     = 12 * time.Hour
)

// spoolPublishTimeout bounds the wait for one batch's ack: a request a server
// answers after the commit, so it is longer than a bus round trip. A landing
// can wait on the block lock behind a fold chunk (ADR-1529); one that outlasts
// it is sent again, and the receipt keeps the two from landing twice. It is also
// how long an outpost waits on a batch whose server died holding it while the
// outpost's own connection stayed up: the queue group may route a request to
// any server, and only the outpost's own server's loss ends its wait at once.
const spoolPublishTimeout = 30 * time.Second

// An outpost's tick lands as one batch (#1582): the spool gathers the task groups
// added within defaultFlushEvery and flushes them as one TelemetryBatch, or
// sooner once the groups pending reach defaultFlushBytes, so an outpost with many
// tasks pays one publish, one ack and one consumer turn per tick, not one per
// task. The threshold stays well under the bus's default max payload (1 MiB).
const (
	defaultFlushEvery = time.Second
	defaultFlushBytes = 512 << 10
)

// flushBytesFor is the flush threshold on a bus whose max payload is
// maxPayload (#3129): the default, or half the payload on a bus configured
// smaller, so a batch at the threshold, with its header and ledger, stays
// under what the bus takes. An unknown payload (zero) keeps the default.
func flushBytesFor(maxPayload int64) int {
	if maxPayload <= 0 || maxPayload/2 >= defaultFlushBytes {
		return defaultFlushBytes
	}
	return int(maxPayload / 2)
}

// groupsField is the TelemetryBatch field the task groups ride, read from
// the generated descriptor so the hand-built encoding cannot drift from it.
var groupsField = protowire.Number((&ogv1.TelemetryBatch{}).ProtoReflect().Descriptor().Fields().ByName("groups").Number())

// ledgerField is the TelemetryBatch field the delivery ledger rides (#1641),
// appended to a batch's bytes as they are queued.
var ledgerField = protowire.Number((&ogv1.TelemetryBatch{}).ProtoReflect().Descriptor().Fields().ByName("ledger").Number())

// stopper is a pending flush timer: Stop cancels it.
type stopper interface{ Stop() bool }

// timeAfterFunc is the spool's default flush timer.
func timeAfterFunc(d time.Duration, f func()) stopper { return time.AfterFunc(d, f) }

// ackWait blocks until a server has answered one batch: nil is its word that
// it committed the batch, or had already committed a copy under its id.
type ackWait func(ctx context.Context) error

// publishFunc starts sending one encoded batch to subject under id and
// returns, the ackWait being the server's answer. An error from starting is
// the send's own (a batch too large for the bus, a connection that is gone).
type publishFunc func(subject string, data []byte, id string) (ackWait, error)

// maxFailedIDs bounds the batches a requestPublisher remembers failures of; a
// batch dropped from the spool is never told to it, so the memory is capped
// rather than pruned.
const maxFailedIDs = 4096

// requestPublisher is the outpost's publishFunc (#3300): each batch is a core
// NATS request on the outpost's telemetry subject, under its id, answered by a
// server only after the Postgres commit. It counts, per batch, the replies that
// said a landing failed (collection.ErrAckRetry) and sends the count as the
// request's attempt header, so the server can stop a batch that never lands;
// a busy server, a lost reply and a dead server count nothing.
type requestPublisher struct {
	nc      *nats.Conn
	release string // sent on each batch: the server saves none from another release (#3403)

	mu     sync.Mutex
	failed map[string]uint64
}

// requestPublish is the publishFunc that sends each batch to a server over nc
// and waits for its commit's reply (collection.AckResult). release is the
// release this outpost runs.
func requestPublish(nc *nats.Conn, release string) publishFunc {
	p := &requestPublisher{nc: nc, release: release, failed: map[string]uint64{}}
	return p.publish
}

func (p *requestPublisher) publish(subject string, data []byte, id string) (ackWait, error) {
	return func(ctx context.Context) error {
		msg := nats.NewMsg(subject)
		msg.Data = data
		msg.Header.Set(jetstream.MsgIDHeader, id)
		msg.Header.Set(collection.ReleaseHeader, p.release)
		p.mu.Lock()
		attempt := p.failed[id] + 1
		p.mu.Unlock()
		msg.Header.Set(collection.AttemptHeader, strconv.FormatUint(attempt, 10))
		reply, err := requestUnlessDropped(ctx, p.nc, msg)
		if err != nil {
			return err
		}
		err = collection.AckResult(reply.Data)
		p.mu.Lock()
		switch {
		case err == nil:
			delete(p.failed, id)
		case errors.Is(err, collection.ErrAckRetry):
			if len(p.failed) >= maxFailedIDs {
				p.failed = map[string]uint64{}
			}
			p.failed[id]++
		}
		p.mu.Unlock()
		return err
	}, nil
}

// requestUnlessDropped sends msg as a request and waits for the reply, until
// ctx ends. A connection that drops with the request in flight never answers
// it: the request would wait out its whole timeout on a server that is gone.
// The drop ends the wait at once, with an error wrapping nats.ErrDisconnected,
// and the caller sends again, under the same id, once the connection is back
// on a server that is up.
func requestUnlessDropped(ctx context.Context, nc *nats.Conn, msg *nats.Msg) (*nats.Msg, error) {
	lost := nc.StatusChanged(nats.DISCONNECTED, nats.RECONNECTING, nats.CLOSED)
	defer nc.RemoveStatusListener(lost)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var dropped atomic.Bool
	go func() {
		select {
		case <-lost:
			dropped.Store(true)
			cancel()
		case <-ctx.Done():
		}
	}()
	reply, err := requestAckWord(ctx, nc, msg)
	if err != nil && dropped.Load() {
		return nil, fmt.Errorf("the bus connection dropped with the request unanswered: %w", nats.ErrDisconnected)
	}
	return reply, err
}

// requestAckWord publishes msg with a reply inbox of its own and returns the
// first reply that is one of the ack words (collection.IsAckWord). Any other
// reply is ignored and the wait goes on to ctx's end: it is not a server's
// answer (a JetStream stream that still captures the subject sends its PubAck
// to the request's inbox ahead of the server's word), so it counts toward
// nothing, and a server's real word after it is still read. A subject nobody
// subscribes to answers at once with nats.ErrNoResponders, as a plain request
// does.
func requestAckWord(ctx context.Context, nc *nats.Conn, msg *nats.Msg) (*nats.Msg, error) {
	sub, err := nc.SubscribeSync(nc.NewRespInbox())
	if err != nil {
		return nil, err
	}
	defer func() { _ = sub.Unsubscribe() }()
	msg.Reply = sub.Subject
	if err := nc.PublishMsg(msg); err != nil {
		return nil, err
	}
	for {
		reply, err := sub.NextMsgWithContext(ctx)
		if err != nil {
			return nil, err
		}
		if reply.Header.Get("Status") == "503" && len(reply.Data) == 0 {
			return nil, nats.ErrNoResponders
		}
		if collection.IsAckWord(reply.Data) {
			return reply, nil
		}
	}
}

// refused reports whether a send failed for a reason no retry changes: the
// batch is larger than the bus takes, its subject is malformed, or a server
// said it will never take it. Such a batch is dropped and told, never held:
// held at the head, it would block every batch behind it until an overflow
// pushed it out.
func refused(err error) bool {
	return errors.Is(err, nats.ErrMaxPayload) || errors.Is(err, nats.ErrBadSubject) || errors.Is(err, collection.ErrAckRefused)
}

// spooledBatch is one encoded batch, the Nats-Msg-Id it was minted with, the
// boot and delivery seq that minted it, its items per kind, and when it was
// queued. A batch kept on disk (#3413) holds no bytes here: size is its length,
// and the spool reads it back to send it. A carried batch is one an earlier run
// of the outpost minted and left on disk.
type spooledBatch struct {
	id      string
	boot    string
	seq     uint64
	data    []byte
	size    int
	kinds   map[delivery.Kind]int
	queued  time.Time
	onDisk  bool
	carried bool
}

// telemetrySpool is the outpost's every telemetry send (#453, #454, #3300): a
// batch is minted an id and queued, and a shipper ships the queue in order, one
// batch in flight at a time, removing each once a server has committed it and
// said so. A batch no server has acked stays queued and ships again under the
// same id, so a retry of a batch a server committed but whose reply was lost is
// held to a no-op by the server's receipt. One in flight keeps the batches
// landing in the order they were sent, across servers and retries, which the
// property lane's transition guard relies on (ADR-0311). It is bounded by
// count, bytes and age, dropping the oldest batch past any of them and telling
// the drop once, the self-log buffer's shape (logs.go).
//
// A send only queues and returns: no caller (a session's goroutine, the
// tick) ever waits on a server. The shipper is a goroutine that runs while
// there is something to ship. After a failed send the spool holds: sends only
// queue, so an outpost that cannot reach the bus pays one failed attempt, not
// one per batch. With a backoff set, the retry comes by itself after a
// jittered, growing wait (a busy or restarted server meets no synchronized
// burst), and the tick's retry is held to it; with none, the tick's retry
// ships the queue again from its head.
//
// Known edge, reachable only at the caps (age, count): a head batch the spool
// drops while a stalled server may still commit it can land after the batch
// sent next. The caps are unchanged (ADR-3300).
//
// A task's samples arrive as a group (add), held until the flush: on the
// timer flushEvery after the first group, once the groups pending reach
// flushBytes, ahead of a whole batch sent, and at a drain. The flush mints the
// batch's id and encodes its bytes once, so every retry ships the same bytes
// under the same id.
//
// Every batch is stamped, as it is queued, with the boot's delivery ledger
// (#1641): a dense seq, its items per kind and the boot's running offsets,
// and resolved, the highest seq below which nothing is still queued. All of
// it is minted under mu, so seq and the offsets are dense in queue order, and
// encoded into the batch's bytes once, so every retry carries it unchanged.
type telemetrySpool struct {
	subject    string
	outpost    string
	publish    publishFunc
	maxBatches int
	maxBytes   int
	maxAge     time.Duration
	now        func() time.Time
	ackTimeout time.Duration                       // how long one send waits for a server's word; zero is spoolPublishTimeout
	backoff    func(attempt int) time.Duration     // the wait before the attempt-th retry of a failed send; nil retries at each tick
	flushEvery time.Duration                       // the longest a group waits for its batch
	flushBytes int                                 // the pending group bytes that flush at once
	afterFunc  func(time.Duration, func()) stopper // the flush timer, a test's to fake
	tally      *collection.RequestTally            // counts each batch acknowledged or dropped (#1639); nil counts nothing
	store      batchStore                          // keeps the batches on disk (#3413); nil keeps them in memory alone
	storeErr   bool                                // the last put failed and was told: told again only once one works
	owedPuts   []spooledBatch                      // queued batches not yet written to disk, written by unlock
	owedRemove []spooledBatch                      // batches gone from the queue whose files unlock removes
	diskBusy   int                                 // callers doing owed disk work now
	diskIdle   chan struct{}                       // closed when diskBusy falls to zero; drain waits on it

	mu         sync.Mutex
	masks      map[string][]string // each task's secrets, masked out of its groups (setMasks)
	keeps      map[string][]string // each task's names a secret must not mask part of (setMasks)
	queue      []spooledBatch      // queue[:sent] is the batch with a server: never dropped
	sent       int
	bytes      int
	shipping   bool                  // a shipper goroutine is running
	idle       chan struct{}         // closed when the running shipper stops
	held       bool                  // a send failed since the last retry: sends only queue
	lastErr    error                 // the send error that held the spool
	failures   int                   // sends failed in a row, the backoff's attempt
	retryAt    time.Time             // the earliest the backoff lets the spool send again
	dropped    int                   // batches dropped since the last notice
	dropping   bool                  // the current overflow has been told at its start
	overflowed bool                  // batches dropped since the run loop last asked
	groups     [][]byte              // the pending groups, each encoded as its batch field
	kinds      map[delivery.Kind]int // the pending groups' items per kind
	ledger     *delivery.Ledger      // this boot's delivery count
	groupBytes int                   // the encoded bytes of groups
	timer      stopper               // the armed flush timer, nil while nothing is pending
	timerGen   int                   // the flush count, so a timer that lost a race is a no-op
	flow       delivery.Counts       // the items settled since the last takeFigures: acked, or lost here
}

// newTelemetrySpool is outpost's spool shipping to subject through publish, at
// the default caps and flush.
func newTelemetrySpool(subject, outpost string, publish publishFunc) *telemetrySpool {
	return &telemetrySpool{subject: subject, outpost: outpost, publish: publish, maxBatches: maxSpoolBatches, maxBytes: maxSpoolBytes,
		maxAge: maxSpoolAge, now: time.Now,
		flushEvery: defaultFlushEvery, flushBytes: defaultFlushBytes, afterFunc: timeAfterFunc,
		ledger: delivery.NewLedger(collection.NewBatchID())}
}

// add holds a task's group for the next batch. A group with nothing in it is
// skipped. A group larger than flushBytes is cut into parts within it
// (splitGroup, #3129), each added as a group, so no batch reaches the bus's
// max payload for a big task. A group that would take the pending bytes past
// flushBytes flushes what is pending first; the pending bytes reaching
// flushBytes flush at once; otherwise the first group arms the timer. It
// never waits on the stream; it fails only on a group it cannot encode.
func (s *telemetrySpool) add(g *ogv1.TaskGroup) error {
	if groupEmpty(g) {
		return nil
	}
	s.mu.Lock()
	mask, keep := s.masks[g.GetTaskId()], s.keeps[g.GetTaskId()]
	s.unlock()
	maskGroup(g, mask, keep)
	stampGroupMillis(g)
	for _, part := range splitGroup(g, s.flushBytes) {
		if err := s.addPart(part); err != nil {
			return err
		}
	}
	return nil
}

// addPart holds one group, masked and stamped and within flushBytes unless
// a single sample of it is not, for the next batch.
func (s *telemetrySpool) addPart(g *ogv1.TaskGroup) error {
	b, err := proto.Marshal(g)
	if err != nil {
		items := map[delivery.Kind]int{}
		delivery.GroupItems(items, g)
		s.lost(delivery.EncodeFailed, items)
		return fmt.Errorf("outpost: marshal task group: %w", err)
	}
	field := protowire.AppendBytes(protowire.AppendTag(nil, groupsField, protowire.BytesType), b)
	s.mu.Lock()
	started := false
	if len(s.groups) > 0 && s.groupBytes+len(field) > s.flushBytes {
		started = s.flushLocked()
	}
	s.groups = append(s.groups, field)
	s.groupBytes += len(field)
	if s.kinds == nil {
		s.kinds = map[delivery.Kind]int{}
	}
	delivery.GroupItems(s.kinds, g)
	if s.groupBytes >= s.flushBytes {
		if s.flushLocked() {
			started = true
		}
	} else if s.timer == nil {
		s.armLocked()
	}
	s.unlock()
	if started {
		s.tellOverflowStart()
	}
	return nil
}

// splitGroup cuts g into parts whose encoding as a batch field is within
// budget bytes (#3129): one poll can collect more than the bus carries in a
// message (a platform listing every device of a big fleet), and a batch past
// the bus's max payload is refused whole. Each part is g's task at g's ts,
// with a run of g's samples, lane by lane in order, so together the parts
// carry every sample once. Each part carries g's whole table read, if any:
// the server holds a part's rows to the instance cap against the read it
// rides with, so a part without it would land rows past the cap, and a read
// landed more than once records the same rows. Each carries g's commands run
// too, since each is of the same reading. A group within budget is g
// itself; a sample that alone is over budget rides in a part of its own.
//
// A read so large that it leaves less than half the budget for samples
// still gives each part half the budget of samples, so the parts run over
// budget by the read's size rather than the read riding once per sample: a
// part then rides alone in its batch, under the bus's payload while the read
// is under half of it, and a read past that never fit a batch at all.
func splitGroup(g *ogv1.TaskGroup, budget int) []*ogv1.TaskGroup {
	if budget <= 0 || groupFieldSize(g) <= budget {
		return []*ogv1.TaskGroup{g}
	}
	base := func() *ogv1.TaskGroup {
		return &ogv1.TaskGroup{TaskId: g.GetTaskId(), Ts: g.GetTs(), TableRead: g.GetTableRead(), RecordRead: g.GetRecordRead(), CommandsRun: g.GetCommandsRun()}
	}
	baseSize := proto.Size(base())
	room := max(budget-fieldSize(baseSize), budget/2)
	var parts []*ogv1.TaskGroup
	cur, size, empty := base(), 0, true
	// take puts one sample of n encoded bytes in the current part, first
	// starting a new part when it would take this one's samples past room.
	take := func(n int, put func(p *ogv1.TaskGroup)) {
		n += protowire.SizeTag(1) + protowire.SizeVarint(uint64(n))
		if !empty && size+n > room {
			parts = append(parts, cur)
			cur, size = base(), 0
		}
		put(cur)
		size += n
		empty = false
	}
	for _, m := range g.GetMetrics() {
		take(proto.Size(m), func(p *ogv1.TaskGroup) { p.Metrics = append(p.Metrics, m) })
	}
	for _, x := range g.GetProperties() {
		take(proto.Size(x), func(p *ogv1.TaskGroup) { p.Properties = append(p.Properties, x) })
	}
	for _, e := range g.GetEvents() {
		take(proto.Size(e), func(p *ogv1.TaskGroup) { p.Events = append(p.Events, e) })
	}
	for _, l := range g.GetTaskLogs() {
		take(proto.Size(l), func(p *ogv1.TaskGroup) { p.TaskLogs = append(p.TaskLogs, l) })
	}
	return append(parts, cur)
}

// groupFieldSize is g's encoded size as a batch's groups field.
func groupFieldSize(g *ogv1.TaskGroup) int { return fieldSize(proto.Size(g)) }

// fieldSize is a group of n encoded bytes' size as a batch's groups field:
// its tag, its length and its bytes.
func fieldSize(n int) int {
	return protowire.SizeTag(groupsField) + protowire.SizeVarint(uint64(n)) + n
}

// queueLocked stamps the batch data with the boot's next ledger and queues
// it under a fresh id, after dropping what has aged out: resolved is read
// once the aged batches are gone and before this one joins the queue, so it
// names exactly what had left the spool. It reports whether a drop began an
// overflow.
func (s *telemetrySpool) queueLocked(data []byte, kinds map[delivery.Kind]int) bool {
	started := s.expireLocked()
	resolved := s.ledgerLocked().Last()
	// A batch carried from an earlier run has that run's seqs, not this one's:
	// what this run has resolved is below its own oldest batch still queued.
	for _, b := range s.queue {
		if !b.carried {
			resolved = b.seq - 1
			break
		}
	}
	stamp := s.ledger.Mint(kinds, s.now().UTC(), resolved)
	l, err := proto.Marshal(stamp.Proto())
	if err != nil {
		// A ledger is numbers and a UUID; it cannot fail to encode. Should
		// it, the batch still ships: its items read as missing, not lost
		// silently.
		slog.Warn("telemetry batch ledger did not encode", "facility", "delivery", "seq", stamp.Seq, "error", err.Error())
	} else {
		data = protowire.AppendBytes(protowire.AppendTag(data, ledgerField, protowire.BytesType), l)
	}
	if s.enqueueLocked(spooledBatch{id: collection.NewBatchID(), boot: s.ledger.Boot(), seq: stamp.Seq, data: data, size: len(data), kinds: kinds, queued: s.now()}) {
		started = true
	}
	return started
}

// groupEmpty reports whether g carries no sample on any lane.
func groupEmpty(g *ogv1.TaskGroup) bool {
	return len(g.GetMetrics()) == 0 && len(g.GetProperties()) == 0 && len(g.GetEvents()) == 0 && len(g.GetTaskLogs()) == 0
}

// armLocked starts the flush timer for the groups now pending. The timer
// carries the flush count it was armed under, so one that fires after its
// groups already flushed does nothing.
func (s *telemetrySpool) armLocked() {
	every := s.flushEvery
	if every <= 0 {
		every = defaultFlushEvery
	}
	gen := s.timerGen
	s.timer = s.afterFunc(every, func() { s.timerFlush(gen) })
}

// timerFlush is the flush timer firing: it flushes unless the groups it was
// armed for already went.
func (s *telemetrySpool) timerFlush(gen int) {
	s.mu.Lock()
	started := false
	if gen == s.timerGen && len(s.groups) > 0 {
		started = s.flushLocked()
	}
	s.unlock()
	if started {
		s.tellOverflowStart()
	}
}

// flush ships the pending groups now, as one batch.
func (s *telemetrySpool) flush() {
	s.mu.Lock()
	started := s.flushLocked()
	s.unlock()
	if started {
		s.tellOverflowStart()
	}
}

// flushLocked turns the pending groups into one batch: the outpost's id, the
// flush time, and the groups in the order added, encoded once and minted
// one id, then queued and shipped as any batch. It reports whether queueing
// began an overflow.
func (s *telemetrySpool) flushLocked() bool {
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	s.timerGen++
	if len(s.groups) == 0 {
		return false
	}
	groups, size, kinds := s.groups, s.groupBytes, s.kinds
	s.groups, s.groupBytes, s.kinds = nil, 0, nil
	head, err := proto.Marshal(&ogv1.TelemetryBatch{OutpostId: s.outpost, Ts: timestamppb.New(s.now().UTC())})
	if err != nil {
		// Only an outpost id that is not UTF-8 fails here; config refuses one.
		slog.Warn("telemetry batch header did not encode, groups dropped", "facility", "delivery", "groups", len(groups), "error", err.Error())
		s.ledgerLocked().Lose(delivery.EncodeFailed, kinds)
		s.flow.Lost(kinds)
		return false
	}
	b := make([]byte, 0, len(head)+size+64)
	b = append(b, head...)
	for _, g := range groups {
		b = append(b, g...)
	}
	started := s.queueLocked(b, kinds)
	if !s.held {
		s.shipLocked()
	}
	return started
}

// send queues a whole batch (the outpost's own logs) behind the groups pending,
// which flush first so the stream keeps the order things happened in: it
// mints the batch's id, queues it, and starts the shipper unless the spool is
// holding. It never waits on the stream; it fails only on a batch it cannot
// encode.
func (s *telemetrySpool) send(ev *ogv1.TelemetryBatch) error {
	stampMetricMillis(ev)
	b, err := proto.Marshal(ev)
	if err != nil {
		s.lost(delivery.EncodeFailed, delivery.BatchItems(ev))
		return fmt.Errorf("outpost: marshal telemetry batch: %w", err)
	}
	kinds := delivery.BatchItems(ev)
	s.mu.Lock()
	started := s.flushLocked()
	if s.queueLocked(b, kinds) {
		started = true
	}
	if !s.held {
		s.shipLocked()
	}
	s.unlock()
	if started {
		s.tellOverflowStart()
	}
	return nil
}

// stampMetricMillis puts every metric sample of ev, its outpost-self samples
// included, on its own ts, whole milliseconds (#1526): a sample with no ts
// takes the batch's, and a batch with neither is left for the ingest to
// stamp. Done where every batch leaves the outpost, so no probe, driver or
// session has to remember to. The other lanes, and the batch's own ts, are
// sent as they were.
func stampMetricMillis(ev *ogv1.TelemetryBatch) {
	for _, lane := range [][]*ogv1.MetricSample{ev.GetMetrics(), ev.GetOutpostSelf().GetMetrics()} {
		for _, m := range lane {
			ts := m.GetTs()
			if ts == nil {
				ts = ev.GetTs()
			}
			if ts != nil {
				m.Ts = timestamppb.New(metrictime.MetricTime(ts.AsTime()))
			}
		}
	}
}

// stampGroupMillis is stampMetricMillis for a task group: a metric with no
// ts takes the group's, and every metric ts is whole milliseconds.
func stampGroupMillis(g *ogv1.TaskGroup) {
	for _, m := range g.GetMetrics() {
		ts := m.GetTs()
		if ts == nil {
			ts = g.GetTs()
		}
		if ts != nil {
			m.Ts = timestamppb.New(metrictime.MetricTime(ts.AsTime()))
		}
	}
}

// tellOverflowStart says, once per overflow, that the spool began dropping.
func (s *telemetrySpool) tellOverflowStart() {
	slog.Warn("telemetry spool full, dropping the oldest batches", "facility", "delivery",
		"batches", s.maxBatches, "bytes", s.maxBytes, "age", s.maxAge.String())
}

// dropLocked drops the queued batch at i (never one with the stream) for
// cause and counts it, on the ledger so the next batch minted names the drop
// (#1692), reporting whether this drop began an overflow. A carried batch's
// seqs are an earlier run's, so its items count as lost on this run's
// ledger rather than as a run of this run's seqs.
func (s *telemetrySpool) dropLocked(i int, cause delivery.Outcome) bool {
	b := s.queue[i]
	s.bytes -= b.size
	s.flow.Lost(b.kinds)
	if b.carried {
		s.ledgerLocked().Lose(cause, b.kinds)
	} else {
		s.ledgerLocked().Drop(cause, b.seq, b.kinds)
	}
	s.forgetLocked(b)
	s.queue = append(s.queue[:i], s.queue[i+1:]...)
	s.dropped++
	s.tally.BatchDropped()
	s.overflowed = true
	if !s.dropping {
		s.dropping = true
		return true
	}
	return false
}

// expireLocked drops the batches past the age cap. The queue is in the order
// batches were queued, so they are the oldest, just behind those with the
// stream.
func (s *telemetrySpool) expireLocked() bool {
	started := false
	cutoff := s.now().Add(-s.maxAge)
	for s.sent < len(s.queue) && s.queue[s.sent].queued.Before(cutoff) {
		if s.dropLocked(s.sent, delivery.SpoolExpired) {
			started = true
		}
	}
	return started
}

// enqueueLocked appends b, first dropping the oldest batches (never one with
// the stream) until it fits both caps. It reports whether a drop began an
// overflow, so the caller tells it once.
func (s *telemetrySpool) enqueueLocked(b spooledBatch) bool {
	started := false
	for s.sent < len(s.queue) && (len(s.queue)+1 > s.maxBatches || s.bytes+b.size > s.maxBytes) {
		if s.dropLocked(s.sent, delivery.SpoolOverflow) {
			started = true
		}
	}
	s.keepLocked(&b)
	s.queue = append(s.queue, b)
	s.bytes += b.size
	return started
}

// keepLocked notes that a newly queued batch is owed a write to disk, which
// unlock does once the lock is released (#3441): a slow disk holds up only the
// write, never the queue, the lanes or the shipper.
func (s *telemetrySpool) keepLocked(b *spooledBatch) {
	if s.store != nil {
		s.owedPuts = append(s.owedPuts, *b)
	}
}

// forgetLocked notes that a batch that has left the spool is owed the removal
// of its file, which unlock does once the lock is released. A batch whose
// write is still in flight is removed when that write lands.
func (s *telemetrySpool) forgetLocked(b spooledBatch) {
	if s.store != nil && b.onDisk {
		s.owedRemove = append(s.owedRemove, b)
	}
}

// unlock releases the lock, then does the disk work owed: the writes of
// batches queued and the removals of batches gone, in that order of need. A
// written batch still queued lets go of its bytes; one that left the queue
// while it was being written (a server took it, or a cap dropped it) has its
// file removed, so a restart does not send it again. A batch the disk will not
// take (it is full, or gone) stays in memory and still ships; the failure is
// told once, and again only after a put has worked. Every holder of the lock
// that may queue or drop a batch releases it through unlock.
func (s *telemetrySpool) unlock() {
	busy := false
	for {
		st, puts, removes := s.store, s.owedPuts, s.owedRemove
		if st == nil || len(puts)+len(removes) == 0 {
			if busy {
				s.diskBusy--
				if s.diskBusy == 0 {
					close(s.diskIdle)
				}
			}
			s.mu.Unlock()
			return
		}
		if !busy {
			busy = true
			if s.diskBusy == 0 {
				s.diskIdle = make(chan struct{})
			}
			s.diskBusy++
		}
		s.owedPuts, s.owedRemove = nil, nil
		s.mu.Unlock()
		for _, b := range removes {
			st.remove(b)
		}
		errs := make([]error, len(puts))
		for i := range puts {
			errs[i] = st.put(&puts[i])
		}
		s.mu.Lock()
		for i, b := range puts {
			if errs[i] != nil {
				if !s.storeErr {
					s.storeErr = true
					slog.Warn("could not keep a batch on disk; it is held in memory and is lost if the outpost stops before a server takes it",
						"facility", "delivery", "error", errs[i].Error())
				}
				continue
			}
			s.storeErr = false
			if j := s.queuedLocked(b.id); j >= 0 {
				s.queue[j].data, s.queue[j].onDisk = nil, true
			} else {
				s.owedRemove = append(s.owedRemove, b)
			}
		}
	}
}

// waitDisk waits until no caller is doing owed disk work, or ctx ends.
func (s *telemetrySpool) waitDisk(ctx context.Context) error {
	s.mu.Lock()
	busy, idle := s.diskBusy > 0, s.diskIdle
	s.mu.Unlock()
	if !busy {
		return nil
	}
	select {
	case <-idle:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("outpost: the spool folder was still being written: %w", ctx.Err())
	}
}

// queuedLocked is where the batch id sits in the queue, or -1. A batch being
// written was queued last, so the search runs from the tail.
func (s *telemetrySpool) queuedLocked(id string) int {
	for i := len(s.queue) - 1; i >= 0; i-- {
		if s.queue[i].id == id {
			return i
		}
	}
	return -1
}

// useStore keeps the spool's batches in st from now on and queues the batches
// an earlier run left there, oldest first, ahead of anything new, dropping the
// oldest past the caps. Call it before the first send.
func (s *telemetrySpool) useStore(st batchStore, carried []spooledBatch) {
	s.mu.Lock()
	s.store = st
	started := false
	for _, b := range carried {
		if s.enqueueCarriedLocked(b) {
			started = true
		}
	}
	s.unlock()
	if started {
		s.tellOverflowStart()
	}
}

// enqueueCarriedLocked queues a carried batch, already on disk, at the caps.
func (s *telemetrySpool) enqueueCarriedLocked(b spooledBatch) bool {
	started := false
	for s.sent < len(s.queue) && (len(s.queue)+1 > s.maxBatches || s.bytes+b.size > s.maxBytes) {
		if s.dropLocked(s.sent, delivery.SpoolOverflow) {
			started = true
		}
	}
	s.queue = append(s.queue, b)
	s.bytes += b.size
	return started
}

// shipLocked starts the shipper if there is something to ship and none is
// running.
func (s *telemetrySpool) shipLocked() {
	if s.shipping || len(s.queue) == 0 {
		return
	}
	s.shipping = true
	s.idle = make(chan struct{})
	go s.ship()
}

// ship is the shipper: it sends the queue's head, waits for a server's word
// that it committed it, and removes it, one batch at a time, in queue order. A
// batch the bus refuses outright is dropped and told; any other failure holds
// the spool until its retry, and the batch is sent again then under its id.
func (s *telemetrySpool) ship() {
	for {
		s.mu.Lock()
		if s.held || s.sent >= len(s.queue) {
			// Tell the drops before the shipper stops: stopping wakes drain, and
			// an outpost that drains then exits must not lose the notice. The lock
			// is released to log, so a batch queued meanwhile is shipped by the
			// next pass, which tells nothing and stops.
			if dropped := s.takeNoticeLocked(); dropped > 0 {
				s.unlock()
				slog.Warn("telemetry spool overflow, oldest batches dropped", "facility", "delivery", "dropped", dropped)
				continue
			}
			s.stopLocked()
			s.unlock()
			return
		}
		b := s.queue[s.sent]
		s.sent++
		s.unlock()

		data := b.data
		if data == nil {
			var lerr error
			if data, lerr = s.store.load(b); lerr != nil {
				s.unreadable(b, lerr)
				continue
			}
		}
		wait, err := s.publish(s.subject, data, b.id)
		if err == nil {
			timeout := s.ackTimeout
			if timeout <= 0 {
				timeout = spoolPublishTimeout
			}
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			err = wait(ctx)
			cancel()
		}

		s.mu.Lock()
		if err == nil || refused(err) {
			// The head was with a server, so nothing dropped it: it is
			// still queue[0].
			head := s.queue[0]
			s.bytes -= head.size
			if err == nil {
				s.flow.Delivered(head.kinds)
				if !head.carried {
					s.ledgerLocked().Stored(head.seq)
				}
			} else {
				s.flow.Lost(head.kinds)
				if head.carried {
					s.ledgerLocked().Lose(delivery.BusRefused, head.kinds)
				} else {
					s.ledgerLocked().Drop(delivery.BusRefused, head.seq, head.kinds)
				}
			}
			s.forgetLocked(head)
			size := head.size
			s.queue[0] = spooledBatch{}
			s.queue = s.queue[1:]
			s.sent--
			s.failures = 0
			if err != nil {
				s.dropped++
				s.overflowed = true
				s.tally.BatchDropped()
			} else {
				s.tally.BatchAcknowledged()
			}
			s.unlock()
			if err != nil {
				slog.Warn("telemetry batch refused by the bus, dropped", "facility", "delivery", "bytes", size, "error", err.Error())
			}
			continue
		}
		wasHeld := s.held
		s.held = true
		s.lastErr = err
		n := len(s.queue)
		wait2 := s.scheduleRetryLocked()
		s.stopLocked()
		s.unlock()
		if !wasHeld {
			slog.Warn("telemetry batch not acked, holding batches for the retry", "facility", "delivery", "held", n, "retry_in", wait2.String(), "error", err.Error())
		}
		return
	}
}

// unreadable drops the batch the shipper just took, whose bytes could not be
// read back from disk: it cannot be sent, so it would hold the queue forever.
// It counts as spool-unreadable and is told; the batches behind it go on.
func (s *telemetrySpool) unreadable(b spooledBatch, err error) {
	s.mu.Lock()
	st := s.store
	s.sent--
	for i := range s.queue {
		if s.queue[i].id == b.id {
			cause := delivery.SpoolUnreadable
			b := s.queue[i]
			s.bytes -= b.size
			s.flow.Lost(b.kinds)
			if b.carried {
				s.ledgerLocked().Lose(cause, b.kinds)
			} else {
				s.ledgerLocked().Drop(cause, b.seq, b.kinds)
			}
			s.queue = append(s.queue[:i], s.queue[i+1:]...)
			s.tally.BatchDropped()
			s.overflowed = true
			break
		}
	}
	s.unlock()
	where := ""
	if st != nil {
		where = st.setAsideBatch(b, err)
	}
	slog.Warn("a held batch could not be read back from disk, dropped", "facility", "delivery", "batch", b.id, "error", err.Error(), "file", where)
}

// scheduleRetryLocked is called when a send has failed: with a backoff set it
// counts the failure, fixes the earliest the spool may send again and arms a
// timer that retries then, returning the wait; with none it returns zero and
// leaves the retry to the tick.
func (s *telemetrySpool) scheduleRetryLocked() time.Duration {
	if s.backoff == nil {
		return 0
	}
	s.failures++
	d := s.backoff(s.failures)
	s.retryAt = s.now().Add(d)
	s.afterFunc(d, s.retry)
	return d
}

// stopLocked marks the shipper stopped: what was with the stream is queued
// again, to be sent from the head.
func (s *telemetrySpool) stopLocked() {
	s.sent = 0
	s.shipping = false
	close(s.idle)
}

// takeNoticeLocked is how many batches were dropped since the last notice,
// told once the queue drains.
func (s *telemetrySpool) takeNoticeLocked() int {
	if len(s.queue) > 0 {
		return 0
	}
	dropped := s.dropped
	s.dropped, s.dropping = 0, false
	return dropped
}

// retry is the tick's call, and the backoff timer's: clear the hold (once the
// backoff has run out), drop what has aged out, and ship the queue from its
// head. It does not wait on a server.
func (s *telemetrySpool) retry() {
	s.mu.Lock()
	if s.held && s.backoff != nil && s.now().Before(s.retryAt) {
		// The backoff's own timer ships the queue when it is time; the tick
		// does not cut it short.
		s.unlock()
		return
	}
	s.held = false
	started := s.expireLocked()
	s.shipLocked()
	s.unlock()
	if started {
		s.tellOverflowStart()
	}
}

// drain flushes the pending groups, ships the queue and waits until it is
// empty, the one-shot run's last word and a stopping outpost's: a batch still
// held when no server will take it, or when ctx ends, is an error. With a
// backoff set drain keeps sending, a failed send waited out as the shipper
// would, until ctx ends: a busy server at shutdown is waited for, not given up
// on, since the spool is memory and a batch left in it is gone.
func (s *telemetrySpool) drain(ctx context.Context) error {
	s.flush()
	for {
		s.mu.Lock()
		if len(s.queue) == 0 && !s.shipping {
			s.unlock()
			return s.waitDisk(ctx)
		}
		if !s.shipping {
			s.held = false
			s.shipLocked()
		}
		idle := s.idle
		s.unlock()
		select {
		case <-ctx.Done():
			return fmt.Errorf("outpost: %d telemetry batches not acked by a server: %w", s.pending(), ctx.Err())
		case <-idle:
		}
		s.mu.Lock()
		held, n, err, retryAt := s.held, len(s.queue), s.lastErr, s.retryAt
		backoff := s.backoff != nil
		s.unlock()
		if n == 0 {
			return s.waitDisk(ctx)
		}
		if held {
			if !backoff {
				return fmt.Errorf("outpost: %d telemetry batches not acked by a server: %w", n, err)
			}
			select {
			case <-ctx.Done():
				return fmt.Errorf("outpost: %d telemetry batches not acked by a server: %w", n, err)
			case <-time.After(time.Until(retryAt)):
			}
		}
	}
}

// pending is how many batches the spool holds.
func (s *telemetrySpool) pending() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.queue)
}

// lost counts items that never reached a batch, for cause, outside the
// lock: in the self-report's flow and on the ledger, so the next batch
// minted carries the boot's running total (#1692).
func (s *telemetrySpool) lost(cause delivery.Outcome, items map[delivery.Kind]int) {
	s.mu.Lock()
	s.flow.Lost(items)
	s.ledgerLocked().Lose(cause, items)
	s.unlock()
}

// ledgerLocked is the boot's ledger, started on first use for a spool a test
// built without one.
func (s *telemetrySpool) ledgerLocked() *delivery.Ledger {
	if s.ledger == nil {
		s.ledger = delivery.NewLedger(collection.NewBatchID())
	}
	return s.ledger
}

// takeFigures is the spool's part of the outpost's self-report (#1625, #1659):
// the batches it holds now, and the items settled since the last call, each
// counted once as it settles. An acked batch's items went in and out; a batch
// dropped (at a cap, aged out, refused by the bus) or never encoded went in
// alone. A batch held for a retry has not settled, so it counts in neither
// until its retry is acked or it is dropped: a retry is not loss.
func (s *telemetrySpool) takeFigures() spoolFigures {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := spoolFigures{batches: len(s.queue), flow: s.flow}
	s.flow = delivery.Counts{}
	return f
}

// takeOverflow reports, once, that batches were dropped since the last call:
// the run loop's cue that a transition it remembers as sent may never land,
// so it forgets what it sent and the next tick sends current state again.
func (s *telemetrySpool) takeOverflow() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	o := s.overflowed
	s.overflowed = false
	return o
}

// setMasks takes the worklist's tasks: from here on a group of each is masked
// of the task's secrets (taskMask) before it is queued. A task the worklist
// no longer carries is masked of nothing, as it collects nothing.
func (s *telemetrySpool) setMasks(tasks []collection.TaskSpec) {
	masks := make(map[string][]string, len(tasks))
	keeps := make(map[string][]string, len(tasks))
	for _, t := range tasks {
		if m := taskMask(t); len(m) > 0 {
			masks[t.ID] = m
			if k := taskKeep(t); len(k) > 0 {
				keeps[t.ID] = k
			}
		}
	}
	s.mu.Lock()
	s.masks, s.keeps = masks, keeps
	s.unlock()
}
