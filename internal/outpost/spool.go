package outpost

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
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
// long, an outpost holds while the stream will not take them. Past any of them
// the oldest batch is dropped, so an outpost behind a long outage keeps the newest
// stretch of what it collected, and says how much it dropped. The age cap sits
// well inside the server's receipt horizon (24 hours, ADR-0311): a batch the
// stream stored but whose ack was lost cannot come back after its receipt is
// pruned and land twice.
const (
	maxSpoolBatches = 10000
	maxSpoolBytes   = 16 << 20
	maxSpoolAge     = 12 * time.Hour
)

// spoolWindow is how many batches the spool keeps with the stream at once:
// it ships about spoolWindow batches per round trip rather than one, in
// order, since one connection delivers its publishes in the order they were
// made. spoolPublishTimeout bounds the wait for one batch's ack.
const (
	spoolWindow         = 32
	spoolPublishTimeout = 5 * time.Second
)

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

// ackWait blocks until the stream has answered one batch: nil is its word
// that it stored the batch, or already held a copy under its id.
type ackWait func(ctx context.Context) error

// publishFunc starts publishing one encoded batch to subject under id and
// returns at once, the ackWait being the stream's answer: so the spool can
// keep a window of batches with the stream. An error from starting is the
// publish's own (a batch too large for the bus, a connection that is gone).
type publishFunc func(subject string, data []byte, id string) (ackWait, error)

// jetStreamPublish is the outpost's publishFunc: a JetStream publish under the
// batch's id whose ack the spool waits on (collection.StartBatch).
func jetStreamPublish(js jetstream.JetStream) publishFunc {
	return func(subject string, data []byte, id string) (ackWait, error) {
		f, err := collection.StartBatch(js, subject, data, id)
		if err != nil {
			return nil, err
		}
		return func(ctx context.Context) error {
			select {
			case <-f.Ok():
				return nil
			case err := <-f.Err():
				return err
			case <-ctx.Done():
				return ctx.Err()
			}
		}, nil
	}
}

// refused reports whether a publish failed for a reason no retry changes:
// the batch is larger than the bus takes, or its subject is malformed. Such
// a batch is dropped and told, never held: held at the head, it would block
// every batch behind it until an overflow pushed it out.
func refused(err error) bool {
	return errors.Is(err, nats.ErrMaxPayload) || errors.Is(err, nats.ErrBadSubject)
}

// spooledBatch is one encoded batch, the Nats-Msg-Id it was minted with, its
// delivery seq, its items per kind, and when it was queued.
type spooledBatch struct {
	id     string
	seq    uint64
	data   []byte
	kinds  map[delivery.Kind]int
	queued time.Time
}

// telemetrySpool is the outpost's every telemetry publish (#453, #454): a batch
// is minted an id and queued, and a shipper ships the queue in order, keeping
// up to spoolWindow batches with the stream and removing each once acked. A
// batch the stream has not acked stays queued and ships on the next tick
// under the same id, so a retry of a batch the stream stored but whose ack was
// lost is a duplicate (the stream's window, then the server's receipt, keeps
// it from landing twice). It is bounded by count, bytes and age, dropping the
// oldest batch past any of them and telling the drop once, the self-log
// buffer's shape (logs.go).
//
// A send only queues and returns: no caller (a session's goroutine, the
// tick) ever waits on the stream. The shipper is a goroutine that runs while
// there is something to ship. After a failed publish the spool holds: sends
// only queue, so an outpost that cannot reach the bus pays one failed attempt per
// tick rather than one per batch, and the tick's retry ships the queue again
// from its head. The batches that were with the stream behind the failure are
// sent again under their ids, so any copy the stream already stored is a
// duplicate.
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
	window     int
	now        func() time.Time
	flushEvery time.Duration                       // the longest a group waits for its batch
	flushBytes int                                 // the pending group bytes that flush at once
	afterFunc  func(time.Duration, func()) stopper // the flush timer, a test's to fake
	tally      *collection.RequestTally            // counts each batch acknowledged or dropped (#1639); nil counts nothing

	mu         sync.Mutex
	masks      map[string][]string // each task's secrets, masked out of its groups (setMasks)
	keeps      map[string][]string // each task's names a secret must not mask part of (setMasks)
	queue      []spooledBatch      // queue[:sent] are with the stream: never dropped
	sent       int
	bytes      int
	shipping   bool                  // a shipper goroutine is running
	idle       chan struct{}         // closed when the running shipper stops
	held       bool                  // a publish failed since the last tick: sends only queue
	lastErr    error                 // the publish error that held the spool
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
		maxAge: maxSpoolAge, window: spoolWindow, now: time.Now,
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
	s.mu.Unlock()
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
	s.mu.Unlock()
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
// landed more than once records the same rows. A group within budget is g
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
		return &ogv1.TaskGroup{TaskId: g.GetTaskId(), Ts: g.GetTs(), TableRead: g.GetTableRead()}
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
	if len(s.queue) > 0 {
		resolved = s.queue[0].seq - 1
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
	if s.enqueueLocked(spooledBatch{id: collection.NewBatchID(), seq: stamp.Seq, data: data, kinds: kinds, queued: s.now()}) {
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
	s.mu.Unlock()
	if started {
		s.tellOverflowStart()
	}
}

// flush ships the pending groups now, as one batch.
func (s *telemetrySpool) flush() {
	s.mu.Lock()
	started := s.flushLocked()
	s.mu.Unlock()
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
	s.mu.Unlock()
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
// (#1692), reporting whether this drop began an overflow.
func (s *telemetrySpool) dropLocked(i int, cause delivery.Outcome) bool {
	s.bytes -= len(s.queue[i].data)
	s.flow.Lost(s.queue[i].kinds)
	s.ledgerLocked().Drop(cause, s.queue[i].seq, s.queue[i].kinds)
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
	for s.sent < len(s.queue) && (len(s.queue)+1 > s.maxBatches || s.bytes+len(b.data) > s.maxBytes) {
		if s.dropLocked(s.sent, delivery.SpoolOverflow) {
			started = true
		}
	}
	s.queue = append(s.queue, b)
	s.bytes += len(b.data)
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

// flight is one batch with the stream: the ackWait to its answer, or the
// error that kept it from starting.
type flight struct {
	wait ackWait
	err  error
}

// ship is the shipper: it keeps up to window batches with the stream, in
// queue order, and removes the head as each is acked. A batch the bus
// refuses outright is dropped and told; any other failure holds the spool
// until the next tick, and the batches with the stream behind it are sent
// again then, under their ids.
func (s *telemetrySpool) ship() {
	var inflight []flight
	for {
		s.mu.Lock()
		for !s.held && len(inflight) < s.window && s.sent < len(s.queue) {
			b := s.queue[s.sent]
			s.sent++
			s.mu.Unlock()
			wait, err := s.publish(s.subject, b.data, b.id)
			s.mu.Lock()
			inflight = append(inflight, flight{wait: wait, err: err})
			if err != nil {
				break
			}
		}
		if len(inflight) == 0 {
			// Tell the drops before the shipper stops: stopping wakes drain, and
			// an outpost that drains then exits must not lose the notice. The lock
			// is released to log, so a batch queued meanwhile is shipped by the
			// next pass, which tells nothing and stops.
			if dropped := s.takeNoticeLocked(); dropped > 0 {
				s.mu.Unlock()
				slog.Warn("telemetry spool overflow, oldest batches dropped", "facility", "delivery", "dropped", dropped)
				continue
			}
			s.stopLocked()
			s.mu.Unlock()
			return
		}
		s.mu.Unlock()

		f := inflight[0]
		inflight = inflight[1:]
		err := f.err
		if err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), spoolPublishTimeout)
			err = f.wait(ctx)
			cancel()
		}

		s.mu.Lock()
		if err == nil || refused(err) {
			// The head was with the stream, so nothing dropped it: it is
			// still queue[0].
			s.bytes -= len(s.queue[0].data)
			if err == nil {
				s.flow.Delivered(s.queue[0].kinds)
				s.ledgerLocked().Stored(s.queue[0].seq)
			} else {
				s.flow.Lost(s.queue[0].kinds)
				s.ledgerLocked().Drop(delivery.BusRefused, s.queue[0].seq, s.queue[0].kinds)
			}
			size := len(s.queue[0].data)
			s.queue[0] = spooledBatch{}
			s.queue = s.queue[1:]
			s.sent--
			if err != nil {
				s.dropped++
				s.overflowed = true
				s.tally.BatchDropped()
			} else {
				s.tally.BatchAcknowledged()
			}
			s.mu.Unlock()
			if err != nil {
				slog.Warn("telemetry batch refused by the bus, dropped", "facility", "delivery", "bytes", size, "error", err.Error())
			}
			continue
		}
		wasHeld := s.held
		s.held = true
		s.lastErr = err
		n := len(s.queue)
		s.stopLocked()
		s.mu.Unlock()
		if !wasHeld {
			slog.Warn("telemetry publish not acked, holding batches for the next tick", "facility", "delivery", "held", n, "error", err.Error())
		}
		return
	}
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

// retry is the tick's call: clear the hold, drop what has aged out, and ship
// the queue from its head. It does not wait on the stream.
func (s *telemetrySpool) retry() {
	s.mu.Lock()
	s.held = false
	started := s.expireLocked()
	s.shipLocked()
	s.mu.Unlock()
	if started {
		s.tellOverflowStart()
	}
}

// drain flushes the pending groups, ships the queue and waits until it is
// empty, the one-shot run's last word and a stopping outpost's: a batch still
// held when the stream will not take it, or when ctx ends, is an error.
func (s *telemetrySpool) drain(ctx context.Context) error {
	s.flush()
	for {
		s.mu.Lock()
		if len(s.queue) == 0 && !s.shipping {
			s.mu.Unlock()
			return nil
		}
		if !s.shipping {
			s.held = false
			s.shipLocked()
		}
		idle := s.idle
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return fmt.Errorf("outpost: %d telemetry batches not acked by the stream: %w", s.pending(), ctx.Err())
		case <-idle:
		}
		s.mu.Lock()
		held, n, err := s.held, len(s.queue), s.lastErr
		s.mu.Unlock()
		if n == 0 {
			return nil
		}
		if held {
			return fmt.Errorf("outpost: %d telemetry batches not acked by the stream: %w", n, err)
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
	s.mu.Unlock()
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
	s.mu.Unlock()
}
