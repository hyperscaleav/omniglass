package bus

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/delivery"
	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/key"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/transport"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
	ogv1 "github.com/hyperscaleav/omniglass/proto/og/v1"
	"github.com/nats-io/nats.go/jetstream"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// telemetryStream is the JetStream stream an earlier release captured every
// outpost's telemetry publish in. This release keeps only the boot drain of
// it (legacy_drain.go), which lands what it still holds through the handler
// below and deletes it.
//
// maxTelemetryDeliveries bounds how many times a stored batch is redelivered
// to the drain before nakOrTerm gives up on it: without a bound, a
// permanently-failing message would redeliver forever.
//
// ReceiptHorizon is how long a receipt is kept, far past an outpost's retry of
// a batch it could not ship, ADR-0311.
const (
	telemetryStream        = "OG_TELEMETRY"
	maxTelemetryDeliveries = 5
	ReceiptHorizon         = 24 * time.Hour
)

// telemetryAckWait is how long the drain's durable waits for an ack before it
// redelivers a stored batch. A landing that outlasts it keeps the wait reset by
// sending InProgress (landing), so only a landing gone silent is waited out. A
// var so a test can shorten it.
var telemetryAckWait = 30 * time.Second

// heartbeatEvery is how often a landing tells the stream it is still at
// work, given the ack wait it must stay inside: a third of it, so a beat
// that is late or lost still leaves two before the wait is spent. Pure.
func heartbeatEvery(ackWait time.Duration) time.Duration { return ackWait / 3 }

// telemetryNakDelay is the base of the backoff a transiently failed batch is
// redelivered after (the delay grows with each delivery). A var so a test can
// shorten it.
var telemetryNakDelay = 500 * time.Millisecond

// laneConfig is the drain durable's config over filters: one batch in flight,
// so an outpost's stored batches land in the order the stream stored them,
// which the property lane's transition guard relies on (ADR-0311).
func laneConfig(name string, filters []string) jetstream.ConsumerConfig {
	return jetstream.ConsumerConfig{
		Durable:        name,
		FilterSubjects: filters,
		AckPolicy:      jetstream.AckExplicitPolicy,
		AckWait:        telemetryAckWait,
		MaxDeliver:     maxTelemetryDeliveries,
		MaxAckPending:  1,
	}
}

// ingestLane is one durable the drain consumes.
type ingestLane struct {
	name string
	cons jetstream.Consumer
	cc   jetstream.ConsumeContext

	// mu, stopped and landing track the batches this lane is working on. The
	// pull loop's own "closed" signal can fire while a batch is mid-write, so
	// the stop waits on this count instead (#3388).
	mu      sync.Mutex
	stopped bool
	landing sync.WaitGroup
}

// begin records that a batch is being worked on; false once the lane has been
// told to stop, and the batch is then left in the stream for the next boot.
func (l *ingestLane) begin() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.stopped {
		return false
	}
	l.landing.Add(1)
	return true
}

// halt makes begin refuse from now on. A batch already begun still finishes.
func (l *ingestLane) halt() {
	l.mu.Lock()
	l.stopped = true
	l.mu.Unlock()
}

// consume runs cons's pull loop into the handler.
func (s *Server) consume(name string, cons jetstream.Consumer) error {
	lane := &ingestLane{name: name, cons: cons}
	cc, err := cons.Consume(func(msg jetstream.Msg) {
		if !lane.begin() {
			return
		}
		defer lane.landing.Done()
		s.handleTelemetry(msg)
	})
	if err != nil {
		return fmt.Errorf("consume %s: %w", name, err)
	}
	lane.cc = cc
	s.lanesMu.Lock()
	s.lanes = append(s.lanes, lane)
	s.lanesMu.Unlock()
	return nil
}

// laneStopWait bounds how long stopLanes, and the shutdown's wait for
// landings, wait.
const laneStopWait = 10 * time.Second

// laneStopPause is a test seam: called after the loops are told to stop and
// before the wait for them, so a test can let a loop unsubscribe first.
var laneStopPause func()

// stopLanes stops the drain's pull loop and returns once it has let go of its
// subscription, so no batch lands after it returns. ConsumeContext.Stop only
// signals the loop, which unsubscribes on its own goroutine; a batch the
// stream delivered in that gap landed after the stop had returned (#2947).
func (s *Server) stopLanes() {
	s.lanesMu.Lock()
	defer s.lanesMu.Unlock()
	for _, l := range s.lanes {
		l.halt()
		l.cc.Stop()
	}
	if laneStopPause != nil {
		laneStopPause()
	}
	expired := make(chan struct{})
	deadline := time.AfterFunc(laneStopWait, func() { close(expired) })
	defer deadline.Stop()
	for _, l := range s.lanes {
		select {
		case <-l.cc.Closed():
		case <-expired:
			slog.Warn("legacy drain still consuming after its stop", "facility", "ingest", "durable", l.name)
			continue
		}
		// The loop has let go, but a batch it handed over may still be
		// landing. Wait for it too.
		landed := make(chan struct{})
		go func() { l.landing.Wait(); close(landed) }()
		select {
		case <-landed:
		case <-expired:
			slog.Warn("legacy drain still landing a batch after its stop", "facility", "ingest", "durable", l.name)
		}
	}
	s.lanes = nil
}

// telemetryPrefix is the outpost telemetry subjects' common prefix.
var telemetryPrefix = strings.TrimSuffix(collection.TelemetryWildcard, "*")

// canonicalSubject is the subject an outpost published a batch on, whichever
// partition an earlier release's stream filed it under:
// og.v1.telemetry.<p>.<outpost> reads as og.v1.telemetry.<outpost>; any other
// subject is its own.
func canonicalSubject(subject string) string {
	rest, ok := strings.CutPrefix(subject, telemetryPrefix)
	if !ok {
		return subject
	}
	if _, outpost, ok := strings.Cut(rest, "."); ok {
		return collection.TelemetrySubject(outpost)
	}
	return subject
}

// maxBatchIDLen bounds a Nats-Msg-Id the receipt keys verbatim; a longer one
// is keyed by its digest, so a publisher cannot make a receipt key the index
// refuses.
const maxBatchIDLen = 128

// batchID is a batch's idempotency key (#311): the subject it arrived on and
// its Nats-Msg-Id. The subject is the publisher's (an outpost's grant reaches only
// its own), so no publisher can claim another's id and suppress its batch. A
// batch with no id (a publisher from before #453) is keyed by its stream
// sequence under the stream's creation epoch, which holds across its own
// redeliveries though not across a publisher's retry; "" only when neither
// can be read, and the batch then lands with no receipt.
func (s *Server) batchID(msg jetstream.Msg) string {
	if id := msg.Headers().Get(jetstream.MsgIDHeader); id != "" {
		if len(id) > maxBatchIDLen {
			sum := sha256.Sum256([]byte(id))
			id = "sha256:" + hex.EncodeToString(sum[:])
		}
		return canonicalSubject(msg.Subject()) + " " + id
	}
	meta, err := msg.Metadata()
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%s seq:%s/%d", canonicalSubject(msg.Subject()), s.streamEpoch, meta.Sequence.Stream)
}

// ack confirms a batch to the stream and waits for the stream to take it
// (the double ack): a batch whose ack is lost anyway is redelivered after
// telemetryAckWait, and its receipt makes the second landing a no-op.
func (s *Server) ack(msg jetstream.Msg) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := msg.DoubleAck(ctx)
	s.metrics.failure(writerclass.BusTelemetryAckFailureCount, "", err != nil)
	if err != nil {
		slog.Warn("telemetry ack not confirmed, the batch will be redelivered and held by its receipt", "subject", msg.Subject(), "error", err)
	}
}

// handleTelemetry is the ingest handler for one telemetry Event: decode, bind +
// confine the owner, apply reject-not-project, write the surviving typed
// samples, and ack. The ack discipline is deliberate: a permanent condition
// (undecodable payload, or an orphan the confinement fence drops) is terminated /
// acked so it is not redelivered; only a transient failure (DB, catalog read) is
// left for nakOrTerm, which redelivers (Nak) up to maxTelemetryDeliveries and then
// terminates the message so it does not loop forever.
func (s *Server) handleTelemetry(msg jetstream.Msg) {
	ctx, cancel := context.WithTimeout(context.Background(), landDeadline)
	defer cancel()
	subject := canonicalSubject(msg.Subject())

	var ev ogv1.TelemetryBatch
	if err := proto.Unmarshal(msg.Data(), &ev); err != nil {
		// No ledger can be read from it, so it records no receipt: its items
		// read as missing at the ledger's next read (#1641, ADR-1691); the
		// warning says why.
		slog.Warn(undecodableLog, "facility", "ingest", "subject", subject, "bytes", len(msg.Data()), "error", err.Error())
		s.drop(msg, nil) // undecodable: it will never succeed, stop redelivery
		return
	}
	id := s.batchID(msg)
	b := termed{id: id, ledger: ev.GetLedger()}

	// TRUST DECIDED BY SUBJECT, never by which fields are populated. The API lane
	// carries an owner the route already authorized; the outpost lane's owner is the
	// server's to resolve from the task's interface.
	if subject == collection.APITelemetrySubject {
		bind, ok := apiBinding(&ev)
		if !ok {
			s.drop(msg, delivery.BatchItems(&ev)) // malformed owner: it will never resolve, stop redelivery
			return
		}
		if err := s.landing(msg, func() error { return s.land(ctx, id, &ev, bind) }); err != nil {
			s.failed(msg, b, delivery.BatchItems(&ev), err)
			return
		}
		s.ack(msg)
		return
	}

	// The outpost published only its own telemetry subject (per-outpost grant), so the
	// outpost extracted from the subject is trusted, the same trust the heartbeat sink
	// relies on.
	outpost := collection.OutpostFromSubject(subject)
	b.outpost = outpost

	// An outpost does not get to assert its own owner. Populating owner on this lane is a
	// protocol error, not something to quietly ignore: ignoring it would leave a
	// field that looks authoritative and is not, so say so and stop redelivery.
	if ev.GetOwner() != nil {
		slog.Warn("outpost-lane batch asserted an owner, dropped", "outpost", outpost)
		s.term(msg, b, delivery.RefusedOwner, delivery.BatchItems(&ev))
		return
	}

	// An outpost's tick is its groups (#1582): every task-bound row rides in a
	// TaskGroup, so the batch's own task_id and sample lanes are the shape a
	// outpost no longer sends. Landing them would bind them to no task, and
	// ignoring them would drop data that looks delivered, so say so and stop
	// redelivery. The batch's self-logs are the only top-level rows it carries.
	if ev.GetTaskId() != "" || taskBound(&ev) > 0 {
		slog.Warn(topLevelTaskLog, "facility", "ingest", "outpost", outpost, "task", ev.GetTaskId())
		s.term(msg, b, delivery.RefusedTask, delivery.BatchItems(&ev))
		return
	}

	if err := s.landing(msg, func() error { return s.landOutpost(ctx, id, outpost, &ev) }); err != nil {
		s.failed(msg, b, delivery.BatchItems(&ev), err) // a refused write is dropped; a transient failure redelivered (bounded)
		return
	}
	s.ack(msg)
}

// landing runs land and, for as long as it runs, sends msg's InProgress every
// heartbeatEvery(telemetryAckWait), which resets the stream's ack wait without
// spending a delivery. A landing can wait minutes on the block lock behind a
// fold chunk (ADR-1529 decision 9); with no beat the stream redelivers the
// batch every ack wait, and once its deliveries are spent frees the one
// ack-pending slot, so the publisher's next batch lands ahead of this one
// (the order the property lane's transition guard relies on, ADR-0311). The
// beats stop before landing returns, so none follows the ack.
func (s *Server) landing(msg jetstream.Msg, land func() error) error {
	stop, done := make(chan struct{}), make(chan struct{})
	every := heartbeatEvery(telemetryAckWait)
	go func() {
		defer close(done)
		tick := time.NewTicker(every)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
				if err := msg.InProgress(); err != nil {
					slog.Warn("telemetry in-progress heartbeat not sent, the batch may be redelivered and held by its receipt", "subject", msg.Subject(), "error", err)
				}
			}
		}
	}()
	defer func() {
		close(stop)
		<-done
	}()
	return land()
}

// undecodableLog is the warning for a telemetry message that does not
// decode, which is Term'd.
const undecodableLog = "telemetry batch undecodable, dropped"

// declaredShortLog and declaredOverLog are the warnings for a batch that
// decoded to fewer, or more, items of a kind than its ledger declared
// (#1641): the shortfall is counted missing, an excess only warned.
const (
	declaredShortLog = "batch decoded fewer items than its ledger declared, counted missing"
	declaredOverLog  = "batch decoded more items than its ledger declared"
)

// topLevelTaskLog is the warning for an outpost-lane batch that carries a task or
// samples outside its groups (#1582), which is Term'd.
const topLevelTaskLog = "outpost-lane batch carried task rows outside its groups, dropped"

// refusedGroupLog is the warning for one group of an outpost's tick the Storage
// Gateway refused (#1582): that group is dropped and its siblings land.
const refusedGroupLog = "task group refused, dropped; its siblings landed"

// outpostSelfRefusedLog is the warning for an outpost's self-report the Storage
// Gateway refused (#1625): the report drops and the tick's groups land.
const outpostSelfRefusedLog = "outpost-self report refused, dropped; the tick's groups landed"

// outpostSelfOwnerLog is the warning for an outpost-self block one of whose samples
// names an identity (#1625): the report is the outpost's own, never about an
// owner it names, so the block drops and the tick's groups land.
const outpostSelfOwnerLog = "outpost-self report named an identity, dropped; the tick's groups landed"

// outpostSelfReport is the tick's outpost-self block as the report the gateway
// lands on outpost's platform component (#1625), each sample's time resolved
// against the batch's. It is nil for a tick with no block. named reports a
// block one of whose samples names an identity: such a block is no report of
// the outpost's own, so it is nil too. The keys are not filtered here: the
// gateway's outpost-self writer refuses a key that is not the outpost's. Pure.
func outpostSelfReport(ev *ogv1.TelemetryBatch, outpost string) (r *storage.OutpostSelfReport, named bool) {
	ms := ev.GetOutpostSelf().GetMetrics()
	if len(ms) == 0 {
		return nil, false
	}
	r = &storage.OutpostSelfReport{Outpost: outpost, Metrics: make([]storage.OutpostSelfSample, 0, len(ms))}
	for _, m := range ms {
		if m.GetIdentity() != nil {
			return nil, true
		}
		r.Metrics = append(r.Metrics, storage.OutpostSelfSample{Key: m.GetName(), Instance: m.GetInstance(),
			Value: m.GetValue(), TS: sampleTime(ev, m.GetTs())})
	}
	return r, false
}

// landOutpost lands one outpost tick (#1582): the outpost's self-logs, its self-report
// (#1625, on its platform component) and each task group under its own
// writer, in ONE LandBatch under the tick's receipt.
// Every group's task resolves in one read; a group whose task the outpost does
// not hold (another outpost's, unknown, a shared interface) is an orphan the
// fence drops (#1200) while its siblings land. A group the gateway refuses is
// warned and dropped, never the tick. Each resolved group carries the
// endpoint that delivered its task, which the batch stamps seen in its own
// transaction unless it refuses the group (#933, #1928). A returned error is
// the resolve's, the catalog's or the batch's (failed decides what it
// means).
//
// The batch carries the outpost's ledger, and every item the consumer lands no
// row for is counted on its Tally under its outcome (#1641): refused by its
// lane, unplaced by the fan-out, orphaned, an outpost-self block that names an
// identity, or declared by the ledger and absent from the batch. The
// gateway counts the rest.
func (s *Server) landOutpost(ctx context.Context, id, outpost string, ev *ogv1.TelemetryBatch) error {
	batch := storage.IngestBatch{BatchID: id, Outpost: outpost, OutpostLogs: outpostLogWrites(ev, outpost)}
	t := &batch.Tally
	if l := ev.GetLedger(); l != nil {
		stamp := delivery.FromProto(l)
		batch.Ledger = &stamp
		declaredShortfall(t, stamp, ev, outpost)
	}
	self, named := outpostSelfReport(ev, outpost)
	if named {
		slog.Warn(outpostSelfOwnerLog, "facility", "ingest", "outpost", outpost)
		t.Add(delivery.Metric, delivery.RefusedInvalid, len(ev.GetOutpostSelf().GetMetrics()))
	}
	batch.OutpostSelf = self

	views := make([]*ogv1.TelemetryBatch, 0, len(ev.GetGroups()))
	var tasks []string
	var tables []*storage.TableReadWrite  // parallel to views
	var listed []*storage.RecordReadWrite // parallel to views
	for _, g := range ev.GetGroups() {
		v := groupView(ev, g)
		table := tableReadOf(g, outpost)
		list := recordReadOf(g, outpost)
		if taskBound(v) == 0 && table == nil && list == nil {
			continue // nothing the group's task owns: no owner to resolve
		}
		views = append(views, v)
		tasks = append(tasks, g.GetTaskId())
		tables = append(tables, table)
		listed = append(listed, list)
	}
	var owners map[string]storage.TaskOwner
	var gone map[string]bool // tasks with no row at all, among those not resolved
	if len(tasks) > 0 {
		var err error
		if owners, err = s.store.ResolveTaskOwners(ctx, outpost, tasks); err != nil {
			return err
		}
		var unresolved []string
		for _, id := range tasks {
			if _, ok := owners[id]; !ok {
				unresolved = append(unresolved, id)
			}
		}
		if len(unresolved) > 0 {
			if gone, err = s.store.GoneTasks(ctx, unresolved); err != nil {
				return err
			}
		}
	}

	// The tick's resolved groups, and every identity they name on each
	// group's managing component, so the fan-out reads once for the whole tick (#1582).
	type resolvedGroup struct {
		view  *ogv1.TelemetryBatch
		owner storage.TaskOwner
		bind  ingestBinding
		table *storage.TableReadWrite
		list  *storage.RecordReadWrite
	}
	resolved := make([]resolvedGroup, 0, len(views))
	wants := map[string][]storage.IdentityKey{}
	var sampled []*ogv1.TelemetryBatch
	for i, v := range views {
		owner, ok := owners[v.GetTaskId()]
		if !ok {
			// The fence drops an orphan group by design, but never silently
			// (#1200), and only that group: its siblings are the outpost's own.
			s.recordOrphan(outpost, v.GetTaskId(), sampleCount(v), len(v.GetTaskLogs()))
			// A task whose row is gone was deleted by the operator: accounted
			// for. A task that exists but is not this outpost's is loss.
			outcome := delivery.Orphaned
			if gone[v.GetTaskId()] {
				outcome = delivery.TaskGone
			}
			tallySamples(t, v, outcome)
			t.Add(delivery.Log, outcome, len(v.GetTaskLogs()))
			continue
		}
		bind := outpostBinding(outpost, owner)
		if sampleCount(v) > 0 {
			sampled = append(sampled, v)
		}
		identityWants(wants, v, bind.ManagedBy)
		resolved = append(resolved, resolvedGroup{view: v, owner: owner, bind: bind, table: tables[i], list: listed[i]})
	}
	var reg collection.Catalog
	var identities map[string]*storage.IdentityResolution
	if len(sampled) > 0 {
		var err error
		if reg, batch.CommandTargeted, err = s.catalog.get(ctx, s.store, sampled...); err != nil {
			return err
		}
	}
	if len(wants) > 0 {
		var err error
		if identities, err = s.resolveIdentities(ctx, wants); err != nil {
			return err
		}
	}

	for _, r := range resolved {
		v := r.view
		group := storage.IngestGroup{TaskID: v.GetTaskId(), Writer: r.bind.Writer, LogLines: taskLogWrites(v, r.owner),
			SeenEndpoint: r.owner.EndpointID, TableRead: r.table, RecordRead: r.list}
		if sampleCount(v) > 0 || identifiedLogs(v) > 0 {
			rows := s.deriveSamples(v, r.bind, reg, identities, t)
			group.Metrics, group.Properties, group.Events = rows.Metrics, rows.Properties, rows.Events
			group.Fanned, group.Unmatched, group.Records = rows.Fanned, rows.Unmatched, rows.Records
			group.LogLines = append(group.LogLines, rows.Strays...)
		}
		batch.Groups = append(batch.Groups, group)
	}

	res, err := s.store.LandBatch(ctx, batch)
	if err != nil {
		return err
	}
	s.settled(ev, res)
	refused := make(map[int]bool, len(res.Refused))
	for _, r := range res.Refused {
		refused[r.Index] = true
		cause := ""
		if r.Err != nil {
			cause = r.Err.Error()
		}
		if r.Index == storage.OutpostSelfIndex {
			slog.Warn(outpostSelfRefusedLog, "facility", "ingest", "outpost", outpost, "error", cause)
			continue
		}
		slog.Warn(refusedGroupLog, "facility", "ingest", "outpost", outpost, "task", r.TaskID, "error", cause)
	}
	if res.Landed {
		var l landing // the groups that landed, parallel to batch.Groups
		for i, r := range resolved {
			if !refused[i] {
				l.lanes(r.view)
				s.polls.Add(r.owner.Transport, r.view.GetTaskId(), 1, float64(sampleCount(r.view)))
			}
		}
		s.committed(l)
	}
	return nil
}

// declaredShortfall counts on t, as missing, each item stamp declared that
// ev does not carry, and warns of each kind ev carries more of than it
// declared (#1641).
func declaredShortfall(t *delivery.Tally, stamp delivery.Stamp, ev *ogv1.TelemetryBatch, outpost string) {
	short, over := stamp.Kinds.Against(delivery.BatchItems(ev))
	for _, k := range delivery.Kinds {
		if n := short[k]; n > 0 {
			slog.Warn(declaredShortLog, "facility", "ingest", "outpost", outpost, "boot", stamp.Boot, "seq", stamp.Seq, "kind", string(k), "missing", n)
			t.Add(k, delivery.Missing, n)
		}
		if n := over[k]; n > 0 {
			slog.Warn(declaredOverLog, "facility", "ingest", "outpost", outpost, "boot", stamp.Boot, "seq", stamp.Seq, "kind", string(k), "over", n)
		}
	}
}

// maxTableRows bounds the rows one table read may name: the most records a
// paged poll may gather (driver.HardMaxPagedRecords), past which no outpost reads.
const maxTableRows = driver.HardMaxPagedRecords

// tableReadOf is a group's complete table read (#2886) as the gateway
// records it (at its arrival), or nil when it carries none.
// A read naming more rows than any read may, or a row name no instance may
// be (empty, untrimmed, too long, a control character), is not the
// outpost's word on its table: it is dropped with a warning, its samples
// still landing, and the table's latest read stands.
func tableReadOf(g *ogv1.TaskGroup, outpost string) *storage.TableReadWrite {
	tr := g.GetTableRead()
	if tr == nil {
		return nil
	}
	rows := tr.GetInstances()
	if len(rows) > maxTableRows {
		slog.Warn(tableReadRefusedLog, "facility", "ingest", "outpost", outpost, "task", g.GetTaskId(), "rows", len(rows), "error", "more rows than a read may hold")
		return nil
	}
	for _, r := range rows {
		if err := driver.ValidIdentity(driver.Identity{Key: "instance", Value: r}); err != nil {
			slog.Warn(tableReadRefusedLog, "facility", "ingest", "outpost", outpost, "task", g.GetTaskId(), "error", "a row's instance "+err.Error())
			return nil
		}
	}
	return &storage.TableReadWrite{Instances: rows}
}

// recordReadOf is a group's complete read of a service's record list (#3633)
// as the gateway records it, or nil when it carries none. A read naming more
// records than any read may, or a key or value no record may have, is not the
// outpost's word on the list: it is dropped with a warning, its samples still
// landing, and each record stays as it was.
func recordReadOf(g *ogv1.TaskGroup, outpost string) *storage.RecordReadWrite {
	rr := g.GetRecordRead()
	if rr == nil {
		return nil
	}
	values := rr.GetValues()
	if len(values) > maxTableRows {
		slog.Warn(recordReadRefusedLog, "facility", "ingest", "outpost", outpost, "task", g.GetTaskId(), "records", len(values), "error", "more records than a read may hold")
		return nil
	}
	for _, v := range values {
		if err := driver.ValidIdentity(driver.Identity{Key: rr.GetKey(), Value: v}); err != nil {
			slog.Warn(recordReadRefusedLog, "facility", "ingest", "outpost", outpost, "task", g.GetTaskId(), "error", "a record's value "+err.Error())
			return nil
		}
	}
	if rr.GetKey() == "" {
		slog.Warn(recordReadRefusedLog, "facility", "ingest", "outpost", outpost, "task", g.GetTaskId(), "error", "no key")
		return nil
	}
	return &storage.RecordReadWrite{Key: rr.GetKey(), Values: values}
}

const recordReadRefusedLog = "record read refused: it is not a read's, each record stays as it was"

const tableReadRefusedLog = "table read refused: the rows it names are not a read's, the table's latest read stands"

// groupView is one task group read as the single-task batch every derivation
// already takes: the group's task, rows and ts (its observation time, so a
// sample naming no ts of its own takes the group's), on the tick's outpost.
func groupView(ev *ogv1.TelemetryBatch, g *ogv1.TaskGroup) *ogv1.TelemetryBatch {
	return &ogv1.TelemetryBatch{
		TaskId:     g.GetTaskId(),
		OutpostId:  ev.GetOutpostId(),
		Ts:         g.GetTs(),
		Metrics:    g.GetMetrics(),
		Properties: g.GetProperties(),
		Events:     g.GetEvents(),
		TaskLogs:   g.GetTaskLogs(),
	}
}

// outpostBinding is a resolved task group's binding on the outpost lane. The outpost's
// writer is bound to the task's endpoint: the only instance an outpost-probe key
// lands under (ADR-0161). The task's component is the managing component a fanned
// sample's identity resolves against, and only it (#1282): the outpost is
// already confined to it.
func outpostBinding(outpost string, owner storage.TaskOwner) ingestBinding {
	w := storage.OutpostWriter(owner.ComponentID, owner.EndpointName)
	w.Outpost = owner.OutpostID
	return ingestBinding{
		LogOutpost:        outpost,
		SampleOwner:       &owner,
		Arc:               componentArc(owner),
		Writer:            w,
		ManagedBy:         owner.ComponentID,
		ManagedByEndpoint: owner.EndpointName,
	}
}

// apiBinding builds the binding for a batch that arrived on the API push lane. The
// route already authorized the caller against this owner, so the batch lands on
// it: unlike the outpost lane, a push has one owner, not two.
//
// It returns false for a batch whose owner is missing or not addressable, which the
// caller terminates rather than redelivers: a malformed owner will never resolve.
// Only a component can own a push (#3633): a value about a system comes from a
// service, which is a component, as a record its relationship lands. Any other
// owner is refused, as the route refuses it with a 422 before it gets here.
//
// o.GetRef() is copied through as-is, dual-accept per ADR-0062 (the push
// route's own input is documented "by name or id"): the route that publishes
// this wire message resolves the caller's owner and sends its id
// (internal/api/telemetry.go), so in practice this is always already a uuid,
// but nothing here assumes that. Downstream (InsertMetricSamples et al.)
// resolves either form the same way TaskOwner.ComponentID's outpost-lane sibling
// does.
func apiBinding(ev *ogv1.TelemetryBatch) (ingestBinding, bool) {
	o := ev.GetOwner()
	if o == nil || o.GetKind() == "" || o.GetRef() == "" {
		return ingestBinding{}, false
	}
	switch o.GetKind() {
	case "component":
		owner := storage.TaskOwner{ComponentID: o.GetRef()}
		// The component the route authorized is the managing component an identified
		// sample resolves against (#1282): the webhook token's one endpoint's
		// component, its endpoint the batch's source, or the service a push's
		// token names, whose records (#3633) land only through that
		// service's own relationships.
		return ingestBinding{
			LogComponent:      o.GetRef(),
			SampleOwner:       &owner,
			Arc:               componentArc(owner),
			Writer:            storage.PushWriter(),
			ManagedBy:         o.GetRef(),
			ManagedByEndpoint: ev.GetSource(),
		}, true
	}
	slog.Warn("push batch refused: only a component can own a push, batch dropped",
		"kind", o.GetKind(), "ref", o.GetRef())
	return ingestBinding{}, false
}

// sampleArc is the owner arc a batch's samples land on: an owner_kind and
// the owner's id (or a name ADR-0062 resolves). It is the binding's, never a
// lane derivation's own guess (#422).
type sampleArc struct {
	Kind string
	ID   string
}

// componentArc is the arc of a task's (or a component push's) samples: the
// component the owner names.
func componentArc(owner storage.TaskOwner) sampleArc {
	return sampleArc{Kind: "component", ID: owner.ComponentID}
}

// ingestBinding is the resolved destination for one batch: where its log lines
// land and where its samples land. They differ by lane, which is the whole
// reason this is explicit rather than a single owner. On the outpost lane, log
// lines are the outpost's self-logs (outpost_log) while samples are owned by the
// task's component. On the push lane, both land under the component the API
// authorized. At most one
// of LogOutpost / LogComponent is set per lane; a nil SampleOwner means the
// batch's samples must not be written (no samples, or an orphan task). Arc is
// the owner arc the samples land on, set with SampleOwner; SampleOwner itself
// carries the observing endpoint, if any. Writer is who the samples speak
// for, which the Storage Gateway holds every key to (ADR-0161): the outpost bound
// to its task's endpoint, or the push lane.
type ingestBinding struct {
	LogComponent string
	LogOutpost   string
	SampleOwner  *storage.TaskOwner
	Arc          sampleArc
	Writer       storage.KeyWriter
	// ManagedBy is the component an identified sample's identity resolves
	// against (its id) and ManagedByEndpoint the endpoint it arrived through
	// (#1282); empty where no identity may fan out.
	ManagedBy         string
	ManagedByEndpoint string
}

// sampleCount is how many catalog-resolved observations a batch carries across
// its three typed lanes. Zero means no catalog to read.
func sampleCount(ev *ogv1.TelemetryBatch) int {
	return len(ev.GetMetrics()) + len(ev.GetProperties()) + len(ev.GetEvents())
}

// taskBound is how much of a batch belongs to its task: its samples and the
// log lines the task collected (#1145). Zero means a self-log batch: no owner
// to resolve.
func taskBound(ev *ogv1.TelemetryBatch) int {
	return sampleCount(ev) + len(ev.GetTaskLogs())
}

// land writes one single-owner batch to its sinks: the raw log lines and the
// three typed lanes (#594: the lane is the array, so each validates against
// its own catalog). The push lane calls it; an outpost's tick lands its groups
// through landOutpost (#1582). Both derive through deriveSamples, so neither
// lane can drift from the other's semantics (reject-not-project, per-lane
// validation, the transition-only state guard).
//
// It deliberately knows nothing about JetStream: no message, no ack, no nak. The
// caller owns delivery semantics and decides what a returned error means, which is
// what lets a synchronous API caller reuse it. A returned error is always transient
// (a catalog read or a sink write); anything permanent is dropped in place, since
// re-delivering it would not help.
//
// The batch lands as ONE unit under id, its receipt (#311, ADR-0311): every sink
// in one transaction, so a failure part way writes nothing a redelivery would
// write again, and an id that already landed writes nothing at all, so a
// redelivery after a lost ack, a consumer that died after its commit, or a
// publisher's retry past the stream's duplicate window lands each row once.
func (s *Server) land(ctx context.Context, id string, ev *ogv1.TelemetryBatch, bind ingestBinding) error {
	batch := storage.IngestBatch{BatchID: id, Writer: bind.Writer}
	// The push lane's ledger (#1696), the server's own boot's; a batch from
	// a publisher before it carries none and its receipt no ledger.
	if l := ev.GetLedger(); l != nil {
		stamp := delivery.FromProto(l)
		batch.Ledger = &stamp
		declaredShortfall(&batch.Tally, stamp, ev, "")
	}
	// The raw log sink, routed by lane: an outpost's self-logs to outpost_log, a push's
	// component-owned lines to log_line (#589). The storage layer refuses any
	// other binding, so a future lane cannot quietly widen the log owner.
	if bind.LogOutpost != "" {
		batch.OutpostLogs = outpostLogWrites(ev, bind.LogOutpost)
	} else if bind.LogComponent != "" {
		batch.LogLines = logLineWrites(ev, bind.LogComponent)
	}
	// A task's collected log lines (#1145), on the outpost lane alone: they land
	// on the task's component, owner-bound server-side from the task as every
	// sample is, so an outpost can land a line only for a component its own task
	// collects for. An orphan batch (no resolved owner) lands none.
	if bind.LogOutpost != "" && bind.SampleOwner != nil {
		batch.LogLines = append(batch.LogLines, taskLogWrites(ev, *bind.SampleOwner)...)
	}
	if bind.SampleOwner != nil && (sampleCount(ev) > 0 || identifiedLogs(ev) > 0) {
		// The catalog is kept between batches and rebuilt only when the
		// catalogs change (#1279): one fingerprint read, not three catalogs.
		// The command-targeted property names ride with it (#1299). A name
		// the kept catalog lacks reads the catalogs at once (#1928). A batch of
		// log lines alone reads none.
		var reg collection.Catalog
		if sampleCount(ev) > 0 {
			var targeted map[string]bool
			var err error
			if reg, targeted, err = s.catalog.get(ctx, s.store, ev); err != nil {
				return err
			}
			batch.CommandTargeted = targeted
		}
		wants := map[string][]storage.IdentityKey{}
		identityWants(wants, ev, bind.ManagedBy)
		identities, err := s.resolveIdentities(ctx, wants)
		if err != nil {
			return err
		}
		rows := s.deriveSamples(ev, bind, reg, identities, &batch.Tally)
		batch.Metrics, batch.Properties, batch.Events = rows.Metrics, rows.Properties, rows.Events
		batch.Fanned, batch.Unmatched, batch.Records = rows.Fanned, rows.Unmatched, rows.Records
		batch.LogLines = append(batch.LogLines, rows.Strays...)
	}
	// The endpoint delivered this batch, whatever the sinks kept of it: an
	// instanced series, an unchanged property the guard skipped, a sample a
	// outpost's clock dated ahead, or a copy of a batch that already landed. Its
	// freshness is the server's receipt (#933), stamped by the batch's own
	// transaction (#1928). A push names no endpoint, so it stamps its
	// component heard instead (#3633), unless its source names a transport,
	// which is an endpoint of the component with a stamp of its own.
	if bind.SampleOwner != nil && taskBound(ev) > 0 {
		batch.SeenEndpoint = bind.SampleOwner.EndpointID
	}
	if bind.LogComponent != "" {
		if _, isEndpoint := transport.ByName(ev.GetSource()); !isEndpoint {
			batch.PushedBy = bind.LogComponent
		}
	}
	res, err := s.store.LandBatch(ctx, batch)
	if err != nil {
		return err
	}
	s.settled(ev, res)
	if res.Landed {
		s.committed(batchLanding(ev))
	}
	return nil
}

// sampleRows is what one task's (or one push's) samples derive to: its own
// rows on its arc, and the fan-out's.
type sampleRows struct {
	Metrics    []storage.MetricSampleWrite
	Properties []storage.PropertySampleWrite
	Events     []storage.EventWrite
	Fanned     *storage.FannedRows
	Unmatched  []storage.UnmatchedRecordWrite
	Records    []storage.ServiceRecordWrite
	// Strays are the log lines that named a record and landed nowhere else
	// (#3739): the managing component keeps them as its own.
	Strays []storage.LogLineWrite
}

// deriveSamples derives one batch's samples under bind. Each lane derives
// against its own catalog (#594): the array the sample rode says which table
// it lands in, and the catalog row says what a valid value looks like. All
// three survive the SAME owner binding and reject-not-project; the split is
// only the sink, not a second trust decision. The property lane is
// transition-only: a value equal to its series' latest is not written, the
// guard held in the insert itself (LandBatch), so a restart that re-emits an
// unchanged verdict adds no row, under any dispatch (#455).
//
// An identified sample is the managing component's report about another owner (#1282):
// it is split off here and lands only through the fan-out, never on the
// managing component, placed by identities, the batch's (or its tick's) one read.
// Every sample that derives no row is counted in t under its outcome
// (#1641); nil counts nothing.
func (s *Server) deriveSamples(ev *ogv1.TelemetryBatch, bind ingestBinding, reg collection.Catalog, identities map[string]*storage.IdentityResolution, t *delivery.Tally) sampleRows {
	own, fanned := splitIdentified(ev)
	rows := sampleRows{
		Metrics:    deriveMetrics(own, bind.Arc, *bind.SampleOwner, reg, bind.Writer, t),
		Properties: deriveProperties(own, bind.Arc, *bind.SampleOwner, reg, bind.Writer, t),
		Events:     deriveEvents(own, bind.Arc, *bind.SampleOwner, reg, bind.Writer, t),
	}
	if fanned != nil {
		var strays []fanStray
		var kept keptRows
		rows.Fanned, kept, rows.Unmatched, rows.Records, strays = s.fanOut(fanned, bind, reg, identities[bind.ManagedBy], t)
		rows.Metrics = append(rows.Metrics, kept.Metrics...)
		rows.Properties = append(rows.Properties, kept.Properties...)
		rows.Events = append(rows.Events, kept.Events...)
		for _, st := range strays {
			var w storage.LogLineWrite
			if st.task {
				w = taskLineWrite(fanned, st.line, *bind.SampleOwner)
			} else {
				w = pushLineWrite(fanned, st.line, bind.LogComponent)
			}
			// A line a component reads stays under its record (#3820).
			if st.record != "" {
				w.Instance = recordInstance(st.record, st.line.GetInstance())
				w.Record = &storage.KeptRecord{}
			}
			rows.Strays = append(rows.Strays, w)
		}
	}
	return rows
}

// identityWants adds what one batch's identified samples name to wants,
// under the managing component they resolve on, once each: a tick gathers every group's
// so its fan-out reads once (#1582). A batch with no managing component, or no
// identified sample, adds nothing.
func identityWants(wants map[string][]storage.IdentityKey, ev *ogv1.TelemetryBatch, managedBy string) {
	if managedBy == "" {
		return
	}
	_, fanned := splitIdentified(ev)
	if fanned == nil {
		return
	}
	have := make(map[storage.IdentityKey]bool, len(wants[managedBy]))
	for _, k := range wants[managedBy] {
		have[k] = true
	}
	for _, k := range identityKeys(fanned) {
		if !have[k] {
			have[k] = true
			wants[managedBy] = append(wants[managedBy], k)
		}
	}
}

// resolveIdentities is the fan-out's one read: every record wanted, resolved
// against its own service's live manages relationships (#1282, #3633).
// Nothing wanted reads nothing. A returned error is the read's, transient.
func (s *Server) resolveIdentities(ctx context.Context, wants map[string][]storage.IdentityKey) (map[string]*storage.IdentityResolution, error) {
	if len(wants) == 0 {
		return nil, nil
	}
	return s.store.ResolveRecordOwners(ctx, wants)
}

// fanOut derives a batch's samples about records from res, what their
// service's records are about: the rows that land on systems (nil when none),
// the rows the service keeps under its records (#3820), the unmatched records,
// which no relationship names, and the fields of each record that some driver
// compares (#3760). A batch with no service to resolve against lands none of
// them, nor does one whose service resolved nothing: those count unidentified
// in t (#1641).
func (s *Server) fanOut(fanned *ogv1.TelemetryBatch, bind ingestBinding, reg collection.Catalog, res *storage.IdentityResolution, t *delivery.Tally) (*storage.FannedRows, keptRows, []storage.UnmatchedRecordWrite, []storage.ServiceRecordWrite, []fanStray) {
	n := sampleCount(fanned)
	// A line the fan-out cannot place stays with its managing component,
	// whatever the reason (#3739): a log line is raw arrival, never dropped
	// for its record.
	all := fanStrays(fanned)
	if bind.ManagedBy == "" {
		slog.Warn("identified samples on a batch with no managing component, dropped", "facility", "ingest", "samples", n)
		tallySamples(t, fanned, delivery.Unidentified)
		return nil, keptRows{}, nil, nil, all
	}
	if res == nil {
		// The managing component is no component any longer, or nothing the batch named
		// is a valid identity: nothing to land and nothing to keep.
		slog.Warn("identified samples dropped: no managing component to resolve them on, or no valid identity",
			"facility", "ingest", "managed_by", bind.ManagedBy, "samples", n)
		tallySamples(t, fanned, delivery.Unidentified)
		return nil, keptRows{}, nil, nil, all
	}
	plan := planFanOut(fanned, bind.ManagedBy, res.ManagedByName, bind.ManagedByEndpoint, res.Owners, res.KeyIDs, reg, time.Now().UTC(), t)
	var rows *storage.FannedRows
	if len(plan.rows.Metrics)+len(plan.rows.Properties)+len(plan.rows.Events)+len(plan.rows.LogLines) > 0 {
		rows = &plan.rows
	}
	if len(plan.unmatched) > 0 {
		heard := 0
		for _, u := range plan.unmatched {
			heard += int(u.Count)
		}
		s.unmatchedWarn.note(bind.ManagedBy, res.ManagedByName, heard, len(plan.unmatched), time.Now())
	}
	if plan.invalid > 0 {
		slog.Warn("samples naming no valid identity dropped", "facility", "ingest", "managed_by", res.ManagedByName, "samples", plan.invalid)
	}
	return rows, plan.kept, plan.unmatched, plan.records, plan.strays
}

// tallySamples counts every sample of ev, by its lane's kind, under o.
func tallySamples(t *delivery.Tally, ev *ogv1.TelemetryBatch, o delivery.Outcome) {
	t.Add(delivery.Metric, o, len(ev.GetMetrics()))
	t.Add(delivery.Property, o, len(ev.GetProperties()))
	t.Add(delivery.Event, o, len(ev.GetEvents()))
}

// failed answers a batch whose landing failed. A write the gateway refuses
// outright (storage.IsRefusedWrite: its owner gone, its key's writer class
// refusing the writer, a value Postgres refuses as data or by a CHECK) is Term'd at once,
// since one batch in flight means every batch behind it waits on it; any
// other failure is redelivered, bounded (nakOrTerm). A refused batch's items
// read refused-batch.
func (s *Server) failed(msg jetstream.Msg, b termed, items map[delivery.Kind]int, err error) {
	// A database that is away is no fault of the batch: on a request it is
	// answered busy, which the outpost does not count toward the bound that
	// abandons a batch (#3300).
	if u, ok := msg.(interface{ unavailable() error }); ok && storage.DatabaseUnavailable(err) {
		slog.Warn("telemetry batch not landed, the database is unavailable", "subject", msg.Subject(), "error", err.Error())
		_ = u.unavailable()
		return
	}
	if storage.IsRefusedWrite(err) {
		s.term(msg, b, delivery.RefusedBatch, items)
		slog.Warn("telemetry batch refused, dropped", "subject", msg.Subject(), "error", err.Error())
		return
	}
	s.nakOrTerm(msg, b, items)
}

// nakOrTerm redelivers a telemetry message that failed for a transient reason
// (a Nak with a delay that grows with each delivery, so a database that is
// briefly away is waited out rather than raced), unless it has already been
// delivered maxTelemetryDeliveries times (or its delivery count can't be
// read), in which case it is Term'd: deleted from the OG_TELEMETRY work queue
// rather than left to redeliver forever. A message that only ever Nak's never
// leaves a work-queue-retention stream on its own, so this is what actually
// bounds the redelivery loop; ConsumerConfig.MaxDeliver is the JetStream-side
// backstop for the same bound. With one batch in flight, the redelivery comes
// before anything behind it. A batch Term'd for unreadable metadata reads
// refused-metadata, one Term'd at the bound abandoned.
func (s *Server) nakOrTerm(msg jetstream.Msg, b termed, items map[delivery.Kind]int) {
	meta, err := msg.Metadata()
	if err != nil {
		s.term(msg, b, delivery.RefusedMetadata, items)
		slog.Warn("telemetry message dropped: could not read delivery metadata", "subject", msg.Subject(), "error", err)
		return
	}
	bound := uint64(maxTelemetryDeliveries)
	if m, ok := msg.(interface{ maxAttempts() uint64 }); ok {
		bound = m.maxAttempts() // a request's own bound (ingest_request.go)
	}
	if meta.NumDelivered >= bound {
		s.term(msg, b, delivery.Abandoned, items)
		slog.Warn("telemetry message dropped after repeated failures", "subject", msg.Subject(), "delivered", meta.NumDelivered)
		return
	}
	_ = msg.NakWithDelay(time.Duration(meta.NumDelivered) * telemetryNakDelay)
}

// termed is what the consumer knows of a batch it may Term whole: its id,
// the outpost that sent it ("" on the API lane), and the ledger it carried (the
// push lane's, under the server's boot, on the API lane; nil from a publisher
// that stamps none).
type termed struct {
	id, outpost string
	ledger      *ogv1.DeliveryLedger
}

// term Terms a batch whole and records its Term receipt (#1691): every item
// its ledger declared, under cause, so the loss table names why the batch
// never landed instead of reading it missing. A batch with no id or no ledger
// has nothing to record against. The receipt is best effort: one that fails
// to record is warned and the batch is Term'd anyway, its items then reading
// missing, since holding it would stall every batch behind it.
func (s *Server) term(msg jetstream.Msg, b termed, cause delivery.Outcome, items map[delivery.Kind]int) {
	if b.id != "" && b.ledger != nil {
		stamp := delivery.FromProto(b.ledger)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := s.store.RecordTermedBatch(ctx, storage.TermedBatch{BatchID: b.id, Outpost: b.outpost, Ledger: stamp, Outcome: stamp.Kinds.Under(cause)})
		cancel()
		if err != nil {
			slog.Warn("telemetry Term receipt not recorded, its items read missing", "facility", "ingest", "subject", msg.Subject(), "cause", string(cause), "error", err.Error())
		}
	}
	s.drop(msg, items)
}

// logLineWrites turns a push batch's raw log lines into component-owned
// log_line writes (ADR-0066, narrowed by #589): the component is the owner the
// API authorized. Pure: no I/O and no catalog (a log line is untyped by
// design). Each line's own ts and source win when set, else the batch's; empty
// severity/facility/correlation stay "" and the storage layer maps them to NULL.
func logLineWrites(ev *ogv1.TelemetryBatch, component string) []storage.LogLineWrite {
	logs := ev.GetLogs()
	if len(logs) == 0 {
		return nil
	}
	out := make([]storage.LogLineWrite, 0, len(logs))
	for _, l := range logs {
		// A line naming a record is the fan-out's to place (#3739): it lands
		// on what the record is about, or comes back here as its managing component's own.
		if l.GetIdentity() != nil {
			continue
		}
		out = append(out, pushLineWrite(ev, l, component))
	}
	return out
}

// pushLineWrite is one push line as the component's own log line.
func pushLineWrite(ev *ogv1.TelemetryBatch, l *ogv1.LogLine, component string) storage.LogLineWrite {
	return storage.LogLineWrite{
		OwnerKind:     "component",
		OwnerID:       component,
		Instance:      l.GetInstance(),
		Source:        lineSource(ev, l),
		Severity:      l.GetSeverity(),
		Facility:      l.GetFacility(),
		Message:       l.GetMessage(),
		Attributes:    l.GetAttributes(),
		Labels:        l.GetLabels(),
		CorrelationID: l.GetCorrelationId(),
		TS:            lineTime(ev, l),
	}
}

// taskLogWrites turns an outpost-lane batch's task_logs (#1145) into log_line
// writes on the task's component: its collecting endpoint is the line's
// instance, and a line naming no source takes the endpoint's transport. Pure,
// and the same ts resolution as a push's lines; the severity table and the
// caps are the Storage Gateway's, held on every log_line write.
func taskLogWrites(ev *ogv1.TelemetryBatch, owner storage.TaskOwner) []storage.LogLineWrite {
	logs := ev.GetTaskLogs()
	if len(logs) == 0 {
		return nil
	}
	out := make([]storage.LogLineWrite, 0, len(logs))
	for _, l := range logs {
		if l.GetIdentity() != nil { // the fan-out's to place (#3739)
			continue
		}
		out = append(out, taskLineWrite(ev, l, owner))
	}
	return out
}

// taskLineWrite is one collected line as its task's component's own log line.
func taskLineWrite(ev *ogv1.TelemetryBatch, l *ogv1.LogLine, owner storage.TaskOwner) storage.LogLineWrite {
	source := l.GetSource()
	if source == "" {
		source = owner.Transport
	}
	return storage.LogLineWrite{
		OwnerKind:     "component",
		OwnerID:       owner.ComponentID,
		Instance:      owner.EndpointName,
		Source:        source,
		Severity:      l.GetSeverity(),
		Facility:      l.GetFacility(),
		Message:       l.GetMessage(),
		Attributes:    l.GetAttributes(),
		Labels:        l.GetLabels(),
		CorrelationID: l.GetCorrelationId(),
		TS:            lineTime(ev, l),
	}
}

// outpostLogWrites turns an outpost-lane batch's raw log lines into outpost_log writes:
// the outpost's self-logs (ADR-0066), owned by the publishing outpost the subject
// authenticated. Pure, and the same per-line ts and source resolution as
// logLineWrites, so the two lanes cannot drift on the fallbacks.
func outpostLogWrites(ev *ogv1.TelemetryBatch, outpost string) []storage.OutpostLogWrite {
	logs := ev.GetLogs()
	// The server's own collection has no outpost row to own a self-log, and
	// writes its lines to the server's log instead (#3513).
	if len(logs) == 0 || storage.IsServerToken(outpost) {
		return nil
	}
	out := make([]storage.OutpostLogWrite, 0, len(logs))
	for _, l := range logs {
		out = append(out, storage.OutpostLogWrite{
			Outpost:       outpost,
			Source:        lineSource(ev, l),
			Severity:      l.GetSeverity(),
			Facility:      l.GetFacility(),
			Message:       l.GetMessage(),
			Attributes:    l.GetAttributes(),
			Labels:        l.GetLabels(),
			CorrelationID: l.GetCorrelationId(),
			TS:            lineTime(ev, l),
		})
	}
	return out
}

// lineTime resolves one log line's timestamp: its own ts wins, else the batch
// ts; when neither is set it stays zero so the storage layer stamps now()
// (GetTs().AsTime() on a nil timestamp is the 1970 epoch, not the zero time,
// and would slip past that guard).
func lineTime(ev *ogv1.TelemetryBatch, l *ogv1.LogLine) time.Time {
	switch {
	case l.GetTs() != nil:
		return l.GetTs().AsTime()
	case ev.GetTs() != nil:
		return ev.GetTs().AsTime()
	}
	return time.Time{}
}

// lineSource resolves one log line's source: its own wins, else the batch's (a
// push declares it once for the batch; an outpost's self-logs set it per line).
func lineSource(ev *ogv1.TelemetryBatch, l *ogv1.LogLine) string {
	if s := l.GetSource(); s != "" {
		return s
	}
	return ev.GetSource()
}

// The per-lane derivations (#594). Each turns one typed lane of a decoded
// TelemetryBatch + its resolved owner into the rows to persist. Pure: no I/O.
// reject-not-project is per lane: a sample whose name is not registered in the
// lane's OWN catalog is dropped, even when another catalog knows the name. The
// owner is stamped identically on every lane from the binding: the arc it
// resolved (the task's component on the outpost lane, the authorized component or
// system on the push lane), source=the endpoint's name (its observer,
// ADR-2877), instance=what the sample names, else the empty instance (the
// component's own value, #2885), but the endpoint's name for a probe key;
// provenance is observed (the insert path fixes that). A sample whose type's
// writer class does not admit the batch's writer is dropped too (ADR-0161; the
// gateway refuses it again, so this keeps one stray row from failing a whole
// batch). A validation failure is permanent, so it is dropped in place (with a
// warning: the outpost lane has no reply channel), never returned as an error the
// caller would redeliver.

// deriveMetrics maps the metric lane to metric rows: the name must be a
// registered metric_type. The value is a double by wire type, so there is no
// shape to validate beyond the name.
func deriveMetrics(ev *ogv1.TelemetryBatch, arc sampleArc, owner storage.TaskOwner, reg collection.Catalog, w storage.KeyWriter, t *delivery.Tally) []storage.MetricSampleWrite {
	var out []storage.MetricSampleWrite
	for _, dp := range ev.GetMetrics() {
		mt, ok := reg.MetricIn(dp.GetNamespace(), dp.GetName())
		if !ok {
			t.Add(delivery.Metric, delivery.RefusedUnregistered, 1)
			continue // reject-not-project: not a metric_type name
		}
		instance, refused := laneInstance(mt.WriterClass, dp.GetName(), dp.GetInstance(), owner, w)
		if refused != "" {
			t.Add(delivery.Metric, refused, 1)
			continue
		}
		bare, _ := reg.Metric(dp.GetName())
		out = append(out, storage.MetricSampleWrite{
			OwnerKind:    arc.Kind,
			OwnerID:      arc.ID,
			Namespace:    dp.GetNamespace(),
			BareInEffect: bareInEffect(dp.GetNamespace(), mt.Namespace, bare.Namespace),
			Key:          dp.GetName(),
			Instance:     instance,
			Value:        dp.GetValue(),
			Source:       laneSource(ev, owner),
			TS:           sampleTime(ev, dp.GetTs()),
		})
	}
	return out
}

// deriveProperties maps the property lane to property rows: the name must be a
// registered property_type, the value must be canonical JSON of the type's
// data_type, and when the type declares a validation schema the value must
// satisfy it (key.ValidateValue, the same validator every registered key obeys).
func deriveProperties(ev *ogv1.TelemetryBatch, arc sampleArc, owner storage.TaskOwner, reg collection.Catalog, w storage.KeyWriter, t *delivery.Tally) []storage.PropertySampleWrite {
	var out []storage.PropertySampleWrite
	for _, dp := range ev.GetProperties() {
		pt, ok := reg.PropertyIn(dp.GetNamespace(), dp.GetName())
		if !ok {
			t.Add(delivery.Property, delivery.RefusedUnregistered, 1)
			continue // reject-not-project: not a property_type name
		}
		instance, refused := laneInstance(pt.WriterClass, dp.GetName(), dp.GetInstance(), owner, w)
		if refused != "" {
			t.Add(delivery.Property, refused, 1)
			continue
		}
		raw := json.RawMessage(dp.GetValueJson())
		if err := key.ValidateValue(pt.DataType, raw, pt.Validation); err != nil {
			slog.Warn("property sample refused: value fails the type's validation",
				"name", dp.GetName(), "error", err)
			t.Add(delivery.Property, delivery.RefusedInvalid, 1)
			continue
		}
		bare, _ := reg.Property(dp.GetName())
		out = append(out, storage.PropertySampleWrite{
			OwnerKind:    arc.Kind,
			OwnerID:      arc.ID,
			Namespace:    dp.GetNamespace(),
			BareInEffect: bareInEffect(dp.GetNamespace(), pt.Namespace, bare.Namespace),
			Key:          dp.GetName(),
			Instance:     instance,
			Value:        propertyText(raw),
			Source:       laneSource(ev, owner),
			TS:           sampleTime(ev, dp.GetTs()),
		})
	}
	return out
}

// deriveEvents maps the event lane to caught occurrences: the name must be a
// registered event_type, a payload must be valid JSON satisfying the type's
// payload_schema when one is declared, and an entry carrying neither message
// nor payload says nothing (dropped, as the old oneof wire dropped a valueless
// sample). A component published the occurrence natively (an xAPI event, an
// SNMP trap): origin caught, the platform did not derive it. Raw log lines are
// a separate ingest lane, not this path (ADR-0066).
func deriveEvents(ev *ogv1.TelemetryBatch, arc sampleArc, owner storage.TaskOwner, reg collection.Catalog, w storage.KeyWriter, t *delivery.Tally) []storage.EventWrite {
	var out []storage.EventWrite
	for _, dp := range ev.GetEvents() {
		et, ok := reg.EventIn(dp.GetNamespace(), dp.GetName())
		if !ok {
			t.Add(delivery.Event, delivery.RefusedUnregistered, 1)
			continue // reject-not-project: not an event_type name
		}
		instance, refused := laneInstance(et.WriterClass, dp.GetName(), dp.GetInstance(), owner, w)
		if refused != "" {
			t.Add(delivery.Event, refused, 1)
			continue
		}
		payload := dp.GetPayload()
		if dp.GetMessage() == "" && len(payload) == 0 {
			t.Add(delivery.Event, delivery.RefusedEmpty, 1)
			continue // an occurrence with no content says nothing
		}
		if len(payload) > 0 {
			// data_type json pins no base type, so the payload_schema (or nothing)
			// governs; the JSON well-formedness check always runs.
			if err := key.ValidateValue("json", payload, et.PayloadSchema); err != nil {
				slog.Warn("event sample refused: payload fails the event_type's schema",
					"name", dp.GetName(), "error", err)
				t.Add(delivery.Event, delivery.RefusedInvalid, 1)
				continue
			}
		}
		out = append(out, storage.EventWrite{
			OwnerKind:  arc.Kind,
			OwnerID:    arc.ID,
			Namespace:  dp.GetNamespace(),
			Key:        dp.GetName(),
			Instance:   instance,
			Origin:     "caught",
			Message:    dp.GetMessage(),
			Attributes: payload,
			Source:     laneSource(ev, owner),
			TS:         sampleTime(ev, dp.GetTs()),
		})
	}
	return out
}

// bareInEffect reports whether a sample naming namespace resolved to the row
// its bare name reaches on the lane, so the event and calc rules reading the
// key judge it (#1433). The write still names the namespace, which the Gateway
// reads exactly: a row deleted since this catalog was read refuses the sample
// rather than the bare name landing it elsewhere (#1457). bare is the
// namespace of the lane's bare-name row, empty when the bare name reaches none.
func bareInEffect(namespace, resolved, bare string) bool {
	return namespace != "" && resolved == bare
}

// laneInstance resolves a sample's instance discriminator, or refuses the
// sample, naming the refusal's outcome (#1641); refused is empty for a
// sample it admits. The wire value wins where supplied (a driver naming its
// own, one series per port; a push naming a value of the key), else the empty
// instance: an un-instanced driver emit is the component's own value, its
// observer the endpoint laneSource names (ADR-2877 point 2, #2885). Only an
// outpost-probe key takes its endpoint as its instance (below).
//
// Two refusals come first (ADR-0161). A sample whose type's writer class does
// not admit the batch's writer is dropped: a push of a calc rule's output, a
// outpost lane carrying a key a stored driver may no longer emit. And an outpost-probe
// key is the outpost's account of the endpoint whose task it ran, so on the outpost
// lane its instance is that endpoint's name: empty is filled with it, and any
// other (another outpost's endpoint on the same component, a name no endpoint
// holds) is refused, never written into a series the console reads as that
// endpoint's.
func laneInstance(class writerclass.Class, name, instance string, owner storage.TaskOwner, w storage.KeyWriter) (string, delivery.Outcome) {
	if !writerclass.Admits(class, w.Kind, name) {
		slog.Warn("sample refused: its writer class does not admit the lane",
			"name", name, "class", class, "writer", w.Kind)
		return "", delivery.RefusedWriter
	}
	if class == writerclass.OutpostProbe && w.Kind == writerclass.Outpost {
		if owner.EndpointName == "" || (instance != "" && instance != owner.EndpointName) {
			slog.Warn("outpost-probe sample refused: an outpost writes one only under its task's endpoint",
				"name", name, "instance", instance, "endpoint", owner.EndpointName)
			return "", delivery.RefusedInstance
		}
		return owner.EndpointName, ""
	}
	return instance, ""
}

// laneSource resolves a batch's source, the observer of its values
// (ADR-2877): the batch's own wins (a push sender's, the webhook receiver's
// endpoint), else the task's endpoint by name, the same precedence as
// laneInstance and for the same reason. An endpoint is named by its
// transport (ADR-1133), so this is the transport a task stamped before, now
// read as the endpoint liveness tests; with no endpoint name, the transport.
func laneSource(ev *ogv1.TelemetryBatch, owner storage.TaskOwner) string {
	if s := ev.GetSource(); s != "" {
		return s
	}
	if owner.EndpointName != "" {
		return owner.EndpointName
	}
	return owner.Transport
}

// propertyText maps a validated canonical-JSON property value to the text form
// the property sink stores (to_jsonb over text): a JSON string lands unquoted,
// any other shape lands as its compact JSON text, so the stored encoding is
// unchanged from the pre-lane wire and the transition guard keeps comparing
// like with like.
func propertyText(raw json.RawMessage) string {
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err == nil {
		return buf.String()
	}
	return string(raw)
}

// sampleTime resolves the timestamp for one sample on any lane, the #594 ts
// rule: a supplied per-sample ts survives verbatim, the batch ts fills an
// absent one, and zero means the insert path stamps ingest time.
func sampleTime(ev *ogv1.TelemetryBatch, ts *timestamppb.Timestamp) time.Time {
	if ts != nil {
		return ts.AsTime()
	}
	if ev.GetTs() != nil {
		return ev.GetTs().AsTime()
	}
	return time.Time{}
}
