package storage

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection/probekeys"
	"github.com/hyperscaleav/omniglass/internal/delivery"
	"github.com/hyperscaleav/omniglass/internal/logline"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// IngestBatch is everything one ingest batch writes, landed as one unit
// (#311, ADR-0311): an outpost's self-logs, a component's log lines, and the
// three typed sample lanes, all for Writer.
//
// BatchID is the batch's idempotency key: the publishing subject and the
// batch's Nats-Msg-Id, or its stream sequence when it carries none. A batch
// id lands once; the same id again (a JetStream redelivery, an outpost's retry
// past the stream's duplicate window) writes nothing. Empty lands the batch
// with no receipt: atomic, but not idempotent.
//
// Properties are the transition-only lane: a value equal to its series'
// latest is not written (the guard is the insert's own condition, held per
// series by a lock, writePropertySamples).
type IngestBatch struct {
	BatchID     string
	Writer      KeyWriter
	OutpostLogs []OutpostLogWrite
	LogLines    []LogLineWrite
	Metrics     []MetricSampleWrite
	Events      []EventWrite
	Properties  []PropertySampleWrite
	// CommandTargeted is the property type names some command type targets,
	// as the caller last read them (CommandTargetedProperties), so the
	// property lane need not read them in the batch's transaction (#1299).
	// Nil reads them there. Read only, so a caller may share one set across
	// batches.
	CommandTargeted map[string]bool
	// Unmatched is what the batch heard of records no relationship names
	// (#1282), kept in the service's unmatched records in the batch's
	// transaction, so a redelivery counts nothing twice.
	Unmatched []UnmatchedRecordWrite
	// Records is each record the batch named and its fields a driver
	// compares (#3760), kept only where one changed.
	Records []ServiceRecordWrite
	// Fanned is the batch's values that land on the systems and components a
	// service manages (#1282, ADR-1282), landed in the same transaction
	// under the fan-out writer. Nil on a batch that names no placed record,
	// which then costs nothing more.
	Fanned *FannedRows
	// Groups is an outpost's tick (#1582): each task's rows under its own
	// writer, all landed in the batch's one transaction under its one
	// receipt. A group a row of which is refused (IsRefusedWrite) is dropped
	// on its own and reported in LandResult.Refused; its siblings land.
	Groups []IngestGroup
	// OutpostSelf is an outpost's report of itself (#1625), landed on the outpost's
	// platform component under the outpost-self writer, beside the tick's
	// groups and dropped on its own like one of them (its refusal carries
	// OutpostSelfIndex). Nil on every batch but an outpost's tick.
	OutpostSelf *OutpostSelfReport
	// Outpost is the outpost whose tick this is, recorded on the receipt so a read
	// can name a boot's outpost (#1641). Empty on the push lane.
	Outpost string
	// Ledger is the delivery ledger the outpost stamped the batch with (#1641),
	// or on the push lane the server's (#1696), recorded on the receipt with
	// the batch's outcome. Nil from a publisher that stamps none, which
	// records no outcome.
	Ledger *delivery.Stamp
	// Tally is what the consumer counted before the batch reached the
	// gateway (#1641): the items it refused, orphaned, could not place, or
	// found missing. The gateway adds what it stored, coalesced and refused,
	// and records the sum as the receipt's outcome.
	Tally delivery.Tally
	// SeenEndpoint is the endpoint that delivered the batch's top-level
	// rows, stamped seen in the batch's transaction (#933, #1928), as each
	// group's IngestGroup.SeenEndpoint is. Empty on the push lane.
	SeenEndpoint string
	// PushedBy is the component that pushed the batch (#3633), stamped
	// heard in the batch's transaction. A copy of a batch that already
	// landed stamps nothing. Empty on an outpost's batch.
	PushedBy string
}

// ErrFanoutStale marks a batch whose records were placed by relationships
// that changed before it landed: one it used has ended, or a record it held
// as unmatched has one now. It is transient, so the ingest redelivers the
// batch and resolves its records again, never a refusal that would drop it.
var ErrFanoutStale = errors.New("storage: a relationship the batch used has changed; resolve again")

// FannedRows are the values a batch lands on what a service manages, each
// row on its own system or component and naming the service in its source,
// all for Writer (a FanoutWriter).
type FannedRows struct {
	Writer KeyWriter
	// Relationships is the id of every manages relationship that placed a
	// row. The landing checks each is still live, so a relationship that ended
	// after the batch was resolved lands nothing.
	Relationships []string
	Metrics       []MetricSampleWrite
	Properties    []PropertySampleWrite
	Events        []EventWrite
	// LogLines are the log lines placed on a component the managing component manages
	// (#3739), each naming the managing component in UpstreamID. A line about a system
	// is not here: a system keeps no log of its own, so it stays on the managing component.
	LogLines []LogLineWrite
}

// keptOfGroups is the relationships the groups' kept rows name (keptIDs).
func keptOfGroups(groups []landGroup) []string {
	var recs []*KeptRecord
	for _, g := range groups {
		for _, ev := range g.Metrics {
			if ev.Record != nil {
				recs = append(recs, ev.Record)
			}
		}
		for _, ev := range g.Properties {
			if ev.Record != nil {
				recs = append(recs, ev.Record)
			}
		}
		for _, ev := range g.Events {
			if ev.Record != nil {
				recs = append(recs, ev.Record)
			}
		}
	}
	return keptIDs(recs...)
}

// noteLandedRecords notes, in one statement for the batch, every record its
// rows are kept under (noteKeptRecords), before any lane writes: the lanes of
// one push name the same records, and nearly always ones already noted.
func (p *PG) noteLandedRecords(ctx context.Context, bt *batchTx, live []landGroup) error {
	type keptRow struct {
		rec      *KeptRecord
		instance string
	}
	var rows []keptRow
	var arcs []string
	add := func(rec *KeptRecord, ownerKind, ownerID, instance string) error {
		if rec == nil {
			return nil
		}
		arc, err := p.ownerArcValue(ctx, bt, ownerKind, ownerID)
		if err != nil {
			return fmt.Errorf("storage: land batch: owner %s/%s: %w", ownerKind, ownerID, err)
		}
		rows, arcs = append(rows, keptRow{rec, logline.Clean(instance)}), append(arcs, arc)
		return nil
	}
	for _, g := range live {
		for _, ev := range g.Properties {
			if err := add(ev.Record, ev.OwnerKind, ev.OwnerID, ev.Instance); err != nil {
				return err
			}
		}
		for _, ev := range g.Metrics {
			if err := add(ev.Record, ev.OwnerKind, ev.OwnerID, ev.Instance); err != nil {
				return err
			}
		}
		for _, ev := range g.Events {
			if err := add(ev.Record, ev.OwnerKind, ev.OwnerID, ev.Instance); err != nil {
				return err
			}
		}
		for _, l := range g.LogLines {
			if err := add(l.Record, l.OwnerKind, l.OwnerID, l.Instance); err != nil {
				return err
			}
		}
	}
	if err := noteKeptRecords(ctx, bt, keptRecordsOf(rows, arcs, func(r keptRow) (*KeptRecord, string) { return r.rec, r.instance })); err != nil {
		return err
	}
	bt.notedRecords = true
	return nil
}

// fannedKeyed is every fanned row as the writer check reads it.
func (f *FannedRows) keyed() []keyedWrite {
	var out []keyedWrite
	for _, r := range f.Metrics {
		out = append(out, keyedWrite{namespace: r.Namespace, key: r.Key, ownerKind: r.OwnerKind, owner: r.OwnerID})
	}
	for _, r := range f.Properties {
		out = append(out, keyedWrite{namespace: r.Namespace, key: r.Key, ownerKind: r.OwnerKind, owner: r.OwnerID})
	}
	for _, r := range f.Events {
		out = append(out, keyedWrite{namespace: r.Namespace, key: r.Key, ownerKind: r.OwnerKind, owner: r.OwnerID})
	}
	return out
}

// LandBatch writes one ingest batch in ONE transaction: its receipt, then
// every sink. It reports Landed false, writing nothing, when the batch id
// already landed. A refused or failed row among the batch's top-level rows
// fails the whole batch, so no sink's rows are left behind for a redelivery
// to write a second time, log lines included (a log line has no natural key a
// retry could dedupe on, so the transaction is the only thing that can make
// it exactly once). A refused row in one of its Groups (#1582) drops that
// group alone, named in Refused; the rest of the batch and its receipt land,
// so the redelivery of a tick lands nothing twice and loses no sibling's rows.
//
// The receipt goes first: two deliveries of one batch at once serialize on
// its key, and the second sees the first's commit and lands nothing. Then
// the batch takes the instance-cap lock of every component its complete
// table reads land on (lockInstanceCaps), counts and admits their new rows
// (capTableReads), every owner the batch names resolves in one statement,
// every group is held to its writer, and the batch takes its locks in the
// platform's order for a sample write, held for the batch as a whole
// (lockGroups): the event rule
// rows reading any of its keys, then every lane's calc marks, then the
// property lane's transition locks, and only then, lane by lane, the series
// and health locks judging takes. Each lane then lands every group's rows in
// the statements one group's would take. A deadlock abort retries the whole
// batch (sampleWrite).
//
// A refusal Postgres decides only as the rows land (a value its column will
// not take) is known only after the statement that carried every group's
// rows failed, so the batch is tried again, each group in a savepoint of its
// own, only to learn which groups Postgres refuses, and rolled back whole.
// The batch then lands a third time without them, in the statements and the
// lock order of any batch: what the refused groups would have marked or
// locked (a calc rule's pending mark on their owners) is never taken.
func (p *PG) LandBatch(ctx context.Context, b IngestBatch) (LandResult, error) {
	res, err := p.landRetryingDays(ctx, b, false, nil)
	var lanes *groupLanesRefused
	if errors.As(err, &lanes) {
		res, err = p.landRetryingDays(ctx, b, true, nil)
		var found *groupsRefused
		if errors.As(err, &found) {
			res, err = p.landRetryingDays(ctx, b, false, found.drop())
		}
	}
	if errors.As(err, &lanes) {
		err = lanes.err
	}
	if err == nil && res.Landed {
		// A complete read may have marked records missing. The presence is
		// written after the landing commits; a failure here is the clock
		// pass's to make good, so it never fails a landed batch.
		if services := recordReadServices(recordReads(b.groups(), res.Refused)); len(services) > 0 {
			if serr := p.syncRecordPresence(ctx, services, nil); serr != nil {
				slog.Warn("record presence write failed", "facility", "ingest", "error", serr.Error())
			}
		}
	}
	return res, err
}

// landRetryingDays lands the batch, and on a metric sample whose day has no
// partition (the roll is late, or an outpost's clock is far out) makes the days
// the batch needs and lands it again, once (#420). A batch that misses again
// is the ingest's to redeliver.
func (p *PG) landRetryingDays(ctx context.Context, b IngestBatch, isolate bool, drop map[int]error) (LandResult, error) {
	res, err := p.landBatch(ctx, b, isolate, drop)
	if isPartitionRoutingMiss(err) {
		if perr := p.landMetricDays(ctx, b.allMetrics()); perr != nil {
			return LandResult{}, errors.Join(err, perr)
		}
		res, err = p.landBatch(ctx, b, isolate, drop)
	}
	return res, err
}

// groupLanesRefused is a refusal a lane met landing many groups' rows in one
// statement: some group's, not knowably which, so LandBatch lands the batch
// again with each group isolated.
type groupLanesRefused struct{ err error }

func (e *groupLanesRefused) Error() string { return e.err.Error() }
func (e *groupLanesRefused) Unwrap() error { return e.err }

// groupsRefused is what the isolated pass learned, returned as an error so
// its transaction rolls back whole: the groups Postgres refuses, which the
// batch's last pass drops before it takes a lock.
type groupsRefused struct{ refused []GroupRefusal }

func (e *groupsRefused) Error() string {
	return fmt.Sprintf("storage: land batch: %d groups refused", len(e.refused))
}

// drop is the refused groups by index, each with its refusal.
func (e *groupsRefused) drop() map[int]error {
	out := make(map[int]error, len(e.refused))
	for _, r := range e.refused {
		out[r.Index] = r.Err
	}
	return out
}

// landHookKey carries, on a landing's context, a write the evaluation
// candidate landing the batch adds to its transaction (#3340: a durable due
// mark per series), run once the lanes have landed and before the stamp,
// so it commits with the samples or not at all.
type landHookKey struct{}

// landBatch makes one attempt at the batch. isolate tries each group in a
// savepoint of its own and, when any is refused, rolls the attempt back with
// what it learned (groupsRefused); drop names the groups a pass before
// learned are refused, which this one drops with that refusal unread.
func (p *PG) landBatch(ctx context.Context, b IngestBatch, isolate bool, drop map[int]error) (LandResult, error) {
	var res LandResult
	err := p.sampleWrite(ctx, "land batch", func(ctx context.Context, attempt pgx.Tx) error {
		res = LandResult{}
		coalesced := 0
		// A landing that evaluates its samples' event rules (the bench's
		// reference, eventsEvaluated) raises and clears alarms one sample at a
		// time. Each recompute waits for the one at the end, so the landing
		// takes its health locks once, in their order (#3367).
		var deferred *healthDeferral
		if ingestEventsOf(ctx) == eventsEvaluated {
			ctx, deferred = deferHealth(ctx)
		}
		// Each attempt (a deadlock retries the whole batch) resolves its owners
		// and reads its clock afresh, once, for every lane and group (#1274).
		bt := newBatchTx(attempt)
		bt.targeted = b.CommandTargeted
		if b.BatchID != "" {
			first, err := insertReceipt(ctx, bt, b)
			if err != nil {
				return err
			}
			if !first {
				// Landed before: a redelivery or a retry, which writes nothing
				// but was still delivered.
				return stampEndpointsSeen(ctx, bt, b.seenEndpoints(nil))
			}
		}
		groups, err := capTableReads(ctx, bt, b.groups())
		if err != nil {
			return err
		}
		var selfOutpost string
		if b.OutpostSelf != nil && len(b.OutpostSelf.Metrics) > 0 {
			selfOutpost = b.OutpostSelf.Outpost
		}
		if err := p.preloadArcs(ctx, bt, groups, b.OutpostLogs, selfOutpost); err != nil {
			return err
		}
		if g, refused, ok := b.outpostSelfGroup(bt); refused != nil {
			res.Refused = append(res.Refused, GroupRefusal{Index: OutpostSelfIndex, Err: refused})
		} else if ok {
			groups = append(groups, g)
		}
		// The services' rows before any mark, series or relationship (Locking,
		// #3820).
		if err := lockRecordServices(ctx, bt, groups); err != nil {
			return err
		}
		if err := fanGroups(ctx, bt, groups); err != nil {
			return err
		}
		if err := confirmBareInEffect(ctx, bt, groups); err != nil {
			return err
		}
		if err := primeKeyWriters(ctx, bt, groups); err != nil {
			return err
		}
		live := make([]landGroup, 0, len(groups))
		for _, g := range groups {
			if err, ok := drop[g.index]; ok && !g.whole {
				res.Refused = append(res.Refused, GroupRefusal{Index: g.index, TaskID: g.TaskID, Err: err})
				continue
			}
			err := p.admitGroup(ctx, bt, g)
			switch {
			case err == nil:
				live = append(live, g)
			case g.whole || !IsRefusedWrite(err):
				return err
			default:
				res.Refused = append(res.Refused, GroupRefusal{Index: g.index, TaskID: g.TaskID, Err: err})
			}
		}
		// Where the rows a service keeps under its records are evaluated
		// (#3820), read once for every lane of the batch.
		if ctx, err = withKeptRoutes(ctx, bt, keptOfGroups(live)); err != nil {
			return err
		}
		if err := p.lockGroups(ctx, bt, live); err != nil {
			return err
		}
		// Landed group by group, each group notes its own, so one that cannot be
		// noted refuses only itself.
		if !isolate {
			if err := p.noteLandedRecords(ctx, bt, live); err != nil {
				return err
			}
		}
		if isolate {
			n, err := p.landIsolated(ctx, bt, live, &res)
			if err != nil {
				return err
			}
			if len(res.Refused) > 0 {
				return &groupsRefused{refused: res.Refused}
			}
			coalesced = n
		} else {
			n, err := p.landGroups(ctx, bt, live)
			if err != nil {
				if IsRefusedWrite(err) && slices.ContainsFunc(live, func(g landGroup) bool { return !g.whole }) {
					return &groupLanesRefused{err: err}
				}
				return err
			}
			coalesced = n
		}
		if len(b.OutpostLogs) > 0 {
			if err := p.writeOutpostLogs(ctx, bt, b.OutpostLogs); err != nil {
				return err
			}
		}
		res.Outcome = b.outcome(groups, live, res.Refused, coalesced)
		if b.Ledger != nil {
			if err := recordBatchOutcome(ctx, bt, b.BatchID, res.Outcome); err != nil {
				return err
			}
		}
		if err := recordTableReads(ctx, bt, tableReads(groups, res.Refused)); err != nil {
			return err
		}
		if err := noteRecordsRead(ctx, bt, recordReads(groups, res.Refused)); err != nil {
			return err
		}
		if hook, ok := ctx.Value(landHookKey{}).(func(context.Context, pgx.Tx) error); ok {
			if err := hook(ctx, bt); err != nil {
				return err
			}
		}
		if err := stampEndpointsSeen(ctx, bt, b.seenEndpoints(res.Refused)); err != nil {
			return err
		}
		if b.PushedBy != "" {
			if err := p.stampPushed(ctx, bt, b.PushedBy); err != nil {
				return err
			}
		}
		// The last health work of the landing, after every row it locks.
		if deferred != nil {
			if err := deferred.flush(ctx, p, attempt); err != nil {
				return err
			}
		}
		res.Landed = true
		return nil
	})
	if err != nil {
		return LandResult{}, err
	}
	slices.SortFunc(res.Refused, func(a, b GroupRefusal) int { return a.Index - b.Index })
	return res, nil
}

// seenEndpoints is the endpoints the batch stamps seen: its own and each
// group's, once, in batch order, but a refused group's.
func (b IngestBatch) seenEndpoints(refused []GroupRefusal) []string {
	skip := make(map[int]bool, len(refused))
	for _, r := range refused {
		skip[r.Index] = true
	}
	var out []string
	seen := map[string]bool{}
	add := func(id string) {
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	add(b.SeenEndpoint)
	for i, g := range b.Groups {
		if !skip[i] {
			add(g.SeenEndpoint)
		}
	}
	return out
}

// tableRead is one group's account of the table its task reads: a
// complete read (read set), or a read that failed, faulted or was capped
// (read nil), which the outpost sends as the task's collection-failed and
// no table read.
type tableRead struct {
	task string
	read *TableReadWrite
}

// tableReads is the table reads the batch records (its groups as the
// instance cap left them, capTableReads), in batch order: each group's but a
// refused group's. A complete read is its table's word, so it replaces every
// account of its task before it in the batch (of a run now beside a
// scheduled run, the later stands); a failed one is applied after whatever
// came before it, so a failure following a complete read in one batch marks
// the table stale without erasing the read. A group with no table read is a
// failed read when it carries a collection-failed (ADR-2877 point 4), which
// marks the task's table stale if it has one; any other group says nothing
// of it.
func tableReads(groups []landGroup, refused []GroupRefusal) []tableRead {
	skip := make(map[int]bool, len(refused))
	for _, r := range refused {
		skip[r.Index] = true
	}
	var out []tableRead
	for _, g := range groups {
		if g.whole || skip[g.index] || g.TaskID == "" {
			continue
		}
		read := g.TableRead
		if read == nil && !g.collectionFailed() {
			continue
		}
		if read != nil {
			out = slices.DeleteFunc(out, func(r tableRead) bool { return r.task == g.TaskID })
		}
		out = append(out, tableRead{task: g.TaskID, read: read})
	}
	return out
}

// collectionFailed reports whether the group carries its task's
// collection-failed, the outpost's account of a read that did not complete.
func (g IngestGroup) collectionFailed() bool {
	return slices.ContainsFunc(g.Events, func(e EventWrite) bool { return e.Key == probekeys.CollectionFailed })
}

// recordTableReads records each table read (#2886, #2887). A complete read
// is the table (its task's endpoint and function) read now, the batch's
// arrival, and fresh: each row it saw is live, last observed then, a row it
// saw that was missing or ended live again; each row it lacks that was live
// is missing since then (ADR-2877 point 4), its last observed time the read
// before, and an open rule alarm on a row now missing, or back, gets its
// hold or resume line (recordAlarmHolds, #2888). A failed read changes no
// row and marks the table stale from the first such read, until the next
// complete one. Arrival orders the reads:
// the outpost lane lands one publisher's batches in order, and an outpost's
// own clock may run ahead (a read it future-dated would otherwise outrank
// every later one).
func recordTableReads(ctx context.Context, tx pgx.Tx, reads []tableRead) error {
	for _, r := range reads {
		if r.read == nil {
			if _, err := tx.Exec(ctx, `update table_read tr set stale_since = coalesce(tr.stale_since, now())
				from task k where k.id = $1 and tr.endpoint_id = k.endpoint_id and tr.function_name = k.spec->>'function'`, r.task); err != nil {
				return fmt.Errorf("storage: land batch: mark the table of task %s stale: %w", r.task, err)
			}
			continue
		}
		instances := r.read.Instances
		if instances == nil {
			instances = []string{}
		}
		if _, err := tx.Exec(ctx, `with t as (
				insert into table_read (endpoint_id, function_name, read_at, refused_instances, refused_digest)
				select k.endpoint_id, k.spec->>'function', now(), $3, $4 from task k
					where k.id = $1 and coalesce(k.spec->>'function', '') <> ''
				on conflict (endpoint_id, function_name) do update set read_at = excluded.read_at, stale_since = null,
					refused_instances = excluded.refused_instances, refused_digest = excluded.refused_digest
				returning endpoint_id, function_name, read_at)
			insert into table_instance (endpoint_id, function_name, instance, last_observed_at)
			select t.endpoint_id, t.function_name, i.instance, t.read_at from t,
				(select distinct instance from unnest($2::text[]) as u(instance)) i
			on conflict (endpoint_id, function_name, instance) do update set last_observed_at = excluded.last_observed_at,
				missing_since = null, ended_at = null, end_reason = null`,
			r.task, instances, r.read.Refused, r.read.RefusedDigest); err != nil {
			return fmt.Errorf("storage: land batch: record table read of task %s: %w", r.task, err)
		}
		if _, err := tx.Exec(ctx, `update table_instance ti set missing_since = tr.read_at
			from task k join table_read tr on tr.endpoint_id = k.endpoint_id and tr.function_name = k.spec->>'function'
			where k.id = $1 and ti.endpoint_id = tr.endpoint_id and ti.function_name = tr.function_name
			  and ti.last_observed_at < tr.read_at and ti.missing_since is null and ti.ended_at is null`, r.task); err != nil {
			return fmt.Errorf("storage: land batch: mark the rows the read of task %s lacks missing: %w", r.task, err)
		}
		if err := recordAlarmHolds(ctx, tx, r.task); err != nil {
			return err
		}
	}
	return nil
}

// stampEndpointsSeen stamps ids seen as the batch's last statement before
// its commit (#1928), so a tick costs one transaction, not a second one for
// the stamp. The stamp skips a row another batch is stamping rather than
// wait on it (liveStamp), and is taken after every lock the batch's lanes
// take, so it adds no wait to them.
func stampEndpointsSeen(ctx context.Context, tx pgx.Tx, ids []string) error {
	if err := endpointLive.stamp(ctx, tx, ids, liveStampEvery); err != nil {
		return fmt.Errorf("storage: land batch: stamp endpoints seen: %w", err)
	}
	return nil
}

// landIsolated lands each group in a savepoint of its own: a refusal rolls
// back its group's savepoint alone and is recorded in res; any other failure
// fails the batch. A pass that records a refusal is rolled back whole
// (landBatch), so nothing it wrote, marked or logged survives it.
//
// coalesced is the property rows the groups that landed held back as
// unchanged (writePropertySets).
func (p *PG) landIsolated(ctx context.Context, bt *batchTx, live []landGroup, res *LandResult) (coalesced int, err error) {
	// Read once on the batch, so no savepoint reads them again.
	if _, err := bt.clock(ctx); err != nil {
		return 0, err
	}
	if _, err := commandTargetedProperties(ctx, bt); err != nil {
		return 0, err
	}
	for _, g := range live {
		sp, err := bt.Begin(ctx)
		if err != nil {
			return 0, fmt.Errorf("storage: land batch: open a group's savepoint: %w", err)
		}
		n, err := p.landGroups(ctx, bt.savepoint(sp), []landGroup{g})
		if err == nil {
			if err := sp.Commit(ctx); err != nil {
				return 0, fmt.Errorf("storage: land batch: release a group's savepoint: %w", err)
			}
			coalesced += n
			continue
		}
		if rerr := sp.Rollback(ctx); rerr != nil {
			return 0, errors.Join(err, rerr)
		}
		if g.whole || !IsRefusedWrite(err) {
			return 0, err
		}
		res.Refused = append(res.Refused, GroupRefusal{Index: g.index, TaskID: g.TaskID, Err: err})
	}
	return coalesced, nil
}

// landGroups lands the groups' rows lane by lane, each lane in the statements
// one group's rows would take: the sets of each row identity (an outpost's tasks
// share one, a service's fanned rows another) in one writer call, every log
// line in one, every unmatched record in one. coalesced is the property rows
// the transition guard held back as unchanged.
func (p *PG) landGroups(ctx context.Context, tx pgx.Tx, groups []landGroup) (coalesced int, err error) {
	var props []propertySet
	var metrics []metricSet
	var events []eventSet
	var lines []LogLineWrite
	var unmatched []UnmatchedRecordWrite
	var records []ServiceRecordWrite
	for _, g := range groups {
		if len(g.Properties) > 0 {
			props = append(props, propertySet{w: g.Writer, evs: g.Properties})
		}
		if len(g.Metrics) > 0 {
			metrics = append(metrics, metricSet{w: g.Writer, evs: g.Metrics})
		}
		if len(g.Events) > 0 {
			events = append(events, eventSet{w: g.Writer, evs: g.Events})
		}
		if f := g.Fanned; f != nil {
			if len(f.Properties) > 0 {
				props = append(props, propertySet{w: f.Writer, evs: f.Properties})
			}
			if len(f.Metrics) > 0 {
				metrics = append(metrics, metricSet{w: f.Writer, evs: f.Metrics})
			}
			if len(f.Events) > 0 {
				events = append(events, eventSet{w: f.Writer, evs: f.Events})
			}
			lines = append(lines, f.LogLines...)
		}
		lines = append(lines, g.LogLines...)
		unmatched = append(unmatched, g.Unmatched...)
		records = append(records, g.Records...)
	}
	for _, sets := range byWriteIdentity(props, func(s propertySet) KeyWriter { return s.w }) {
		n, err := p.writePropertySets(ctx, tx, sets, true)
		if err != nil {
			return 0, err
		}
		coalesced += n
	}
	for _, sets := range byWriteIdentity(metrics, func(s metricSet) KeyWriter { return s.w }) {
		if err := p.writeMetricSets(ctx, tx, sets); err != nil {
			return 0, err
		}
	}
	for _, sets := range byWriteIdentity(events, func(s eventSet) KeyWriter { return s.w }) {
		if err := p.writeEventSets(ctx, tx, sets); err != nil {
			return 0, err
		}
	}
	if len(lines) > 0 {
		if err := p.writeLogLines(ctx, tx, lines); err != nil {
			return 0, err
		}
	}
	if len(unmatched) > 0 {
		if err := writeUnmatchedRecords(ctx, tx, mergeUnmatched(unmatched)); err != nil {
			return 0, err
		}
	}
	if err := writeServiceRecords(ctx, tx, records); err != nil {
		return 0, err
	}
	return coalesced, nil
}

// lockGroups takes the live groups' calc marks and property transition locks
// before any lane writes, and, for the bench's reference landing that evaluates
// at ingest, the event rule rows reading any of their sample keys FOR SHARE
// (newRuleEvaluator's lock; a landing that leaves its rules to the pipeline
// takes none, #3309), then every sample
// lane's marks (markCalcPending), the order rule_eval.go and calc_eval.go
// state for a sample write, then every property series' transition lock in
// one sorted order, own rows and fanned ones together, so two batches whose
// series cross never take them in opposite orders. The batch records what it
// took, and each lane, finding them held, skips its own take of them
// (newRuleEvaluator, markCalcPending, lockPropertySeries) and judges by the
// rule rows read here, taking only its series and health locks after them
// (#1928).
// Taken lane by lane instead, the property lane's judging would hold an
// owner's health lock while the metric lane waited on a rule row, the reverse
// of a rule edit's order (the row FOR UPDATE, then health), and the two would
// deadlock.
func (p *PG) lockGroups(ctx context.Context, tx *batchTx, live []landGroup) error {
	if tx.sp {
		return errors.New("storage: land batch: the batch's locks are taken in its own transaction, not a savepoint")
	}
	keys := map[string]bool{}
	marks := map[string]*calcMarks{}
	var props []PropertySampleWrite
	var propArcs []string
	// A qualified row marks nothing: a calc rule reads a key by its bare
	// name, which reaches another row (#1433). Its event rule rows are only
	// over-locked, a superset taken first.
	mark := func(w KeyWriter, rec *KeptRecord, ownerKind, ownerID string, lane rules.Lane, judged bool, key, instance, source string, ts time.Time, value float64) (string, error) {
		arc, err := p.ownerArcValue(ctx, tx, ownerKind, ownerID)
		if err != nil {
			return "", fmt.Errorf("storage: land batch: owner %s/%s: %w", ownerKind, ownerID, err)
		}
		keys[key] = true
		// A row a service keeps under a record marks the rules of the
		// component the record leads to, or none (keptAs), as its lane will.
		as, ok := keptAsIn(ctx, rec, evalSeries{kind: ownerKind, owner: arc, instance: instance, source: source})
		if !judged || !ok {
			return arc, nil
		}
		m := marks[w.rule()]
		if m == nil {
			m = newCalcMarks()
			marks[w.rule()] = m
		}
		if lane == rules.LaneMetric {
			m.addSeries(as, storedSeries{owner: arc, instance: instance, source: source, shared: keptShared(ctx, rec)}, key, sampleTime(ts), value)
		} else {
			m.add(as.kind, as.owner, lane, key)
		}
		return arc, nil
	}
	lane := func(w KeyWriter, ps []PropertySampleWrite, ms []MetricSampleWrite) error {
		for _, ev := range cleanPropertyWrites(ps) {
			arc, err := mark(w, ev.Record, ev.OwnerKind, ev.OwnerID, rules.LaneProperty, ev.judgedBare(), ev.Key, ev.Instance, ev.Source, time.Time{}, 0)
			if err != nil {
				return err
			}
			props, propArcs = append(props, ev), append(propArcs, arc)
		}
		for _, ev := range ms {
			if _, err := mark(w, ev.Record, ev.OwnerKind, ev.OwnerID, rules.LaneMetric, ev.judgedBare(), ev.Key, ev.Instance, ev.Source, ev.TS, ev.Value); err != nil {
				return err
			}
		}
		return nil
	}
	for _, g := range live {
		if err := lane(g.Writer, g.Properties, g.Metrics); err != nil {
			return err
		}
		if f := g.Fanned; f != nil {
			if err := lane(f.Writer, f.Properties, f.Metrics); err != nil {
				return err
			}
		}
	}
	if len(keys) == 0 {
		return nil
	}
	// A landing evaluates no event rule and so takes no rule row (#3309): only
	// the reference that evaluates at ingest locks them, once, for every lane.
	if ingestEventsOf(ctx) == eventsEvaluated {
		sorted := slices.Sorted(maps.Keys(keys))
		byKey, err := loadEventRules(ctx, tx, sorted)
		if err != nil {
			return fmt.Errorf("storage: land batch: lock event rules: %w", err)
		}
		for _, k := range sorted {
			tx.ruleKeys[k] = true
			tx.rules[k] = byKey[k]
		}
	}
	for _, rule := range slices.Sorted(maps.Keys(marks)) {
		if err := p.markCalcPending(ctx, tx, marks[rule], rule); err != nil {
			return err
		}
		tx.marked[rule] = marks[rule]
	}
	if len(props) == 0 {
		return nil
	}
	if err := lockPropertySeries(ctx, tx, props, propArcs); err != nil {
		return err
	}
	for _, k := range propertySeriesLockKeys(props, propArcs) {
		tx.series[k] = true
	}
	return nil
}

// confirmBareInEffect holds each qualified sample's BareInEffect flag to the
// catalog as this transaction reads it (#1457): the flag comes from the ingest
// catalog the consumer keeps between batches (ADR-1279), which may predate the
// operator's row that now shadows the named one, so a sample of builtin/K flagged
// as the row K reaches is judged by K's rules only while it still is. A flag
// the catalog no longer bears out is cleared; one never set is never set
// here, so a stale catalog can only make a sample judged by fewer rules.
func confirmBareInEffect(ctx context.Context, q querier, groups []landGroup) error {
	// Every flagged row, a group's own and its fanned ones alike, as a
	// pointer the check can clear.
	type flagged struct {
		table, namespace, key string
		flag                  *bool
	}
	var rows []flagged
	add := func(ms []MetricSampleWrite, ps []PropertySampleWrite) {
		for i := range ms {
			if ms[i].Namespace != "" && ms[i].BareInEffect {
				rows = append(rows, flagged{"metric_type", ms[i].Namespace, ms[i].Key, &ms[i].BareInEffect})
			}
		}
		for i := range ps {
			if ps[i].Namespace != "" && ps[i].BareInEffect {
				rows = append(rows, flagged{"property_type", ps[i].Namespace, ps[i].Key, &ps[i].BareInEffect})
			}
		}
	}
	for gi := range groups {
		add(groups[gi].Metrics, groups[gi].Properties)
		if f := groups[gi].Fanned; f != nil {
			add(f.Metrics, f.Properties)
		}
	}
	if len(rows) == 0 {
		return nil
	}
	type ref struct{ table, namespace string }
	keys := map[ref][]string{}
	for _, r := range rows {
		k := ref{r.table, r.namespace}
		keys[k] = append(keys[k], r.key)
	}
	reached := map[string]bool{}
	for r, names := range keys {
		res, err := q.Query(ctx, `select e.name from `+r.table+`_in_effect() e where e.namespace = $1 and e.name = any($2)`, r.namespace, names)
		if err != nil {
			return fmt.Errorf("storage: land batch: confirm the rows %s/%v reach: %w", r.namespace, names, err)
		}
		held, err := pgx.CollectRows(res, pgx.RowTo[string])
		if err != nil {
			return fmt.Errorf("storage: land batch: confirm the rows %s/%v reach: %w", r.namespace, names, err)
		}
		for _, name := range held {
			reached[r.table+"\x00"+r.namespace+"\x00"+name] = true
		}
	}
	for _, r := range rows {
		if !reached[r.table+"\x00"+r.namespace+"\x00"+r.key] {
			*r.flag = false
		}
	}
	return nil
}

// IsRefusedWrite reports whether a write failed for a reason no retry
// changes: its owner is gone or ambiguous, its key's writer class refuses the
// writer, or Postgres refused its data (a data exception, a CHECK). A row no metric partition
// covers is not refused (#420): its partition is made and the write retried,
// so a late roll delays a batch and never drops it. The
// ingest drops such a batch on its first delivery instead of redelivering it,
// since a series' batches land in order and every batch behind it would wait
// out redeliveries that cannot succeed. Any other integrity violation is not
// a refusal: a foreign key, a not-null type lookup or a unique key can fail
// because a row the batch references was deleted under it (a metric type, a
// calc rule), and the redelivery re-derives against the catalog as it is
// then and lands the rest.
func IsRefusedWrite(err error) bool {
	var ambiguous *ErrAmbiguousName
	if isOwnerNotFound(err) || errors.Is(err, ErrKeyWriterRefused) || errors.As(err, &ambiguous) {
		return true
	}
	if isPartitionRoutingMiss(err) {
		return false
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return strings.HasPrefix(pgErr.Code, "22") || pgErr.Code == "23514"
	}
	return false
}

// pruneReceiptsBatch is how many receipts one prune statement deletes, so a
// long backlog is many short statements rather than one long lock.
const pruneReceiptsBatch = 10000

// PruneTelemetryReceipts deletes the receipts of batches landed before
// before, at most batch per statement (zero takes pruneReceiptsBatch), and
// returns how many it deleted. A receipt only has to outlive every copy of
// its batch that could still arrive: the server prunes past a horizon well
// beyond the stream's redelivery and the outpost's retry (ADR-0311).
func (p *PG) PruneTelemetryReceipts(ctx context.Context, before time.Time, batch int) (int64, error) {
	if batch <= 0 {
		batch = pruneReceiptsBatch
	}
	var total int64
	for {
		tag, err := p.pool.Exec(ctx, `delete from telemetry_receipt where batch_id in (
			select batch_id from telemetry_receipt where landed_at < $1 limit $2)`, before, batch)
		if err != nil {
			return total, fmt.Errorf("storage: prune telemetry receipts: %w", err)
		}
		total += tag.RowsAffected()
		if tag.RowsAffected() < int64(batch) {
			return total, nil
		}
	}
}
