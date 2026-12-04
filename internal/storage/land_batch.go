package storage

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection/probekeys"
	"github.com/hyperscaleav/omniglass/internal/delivery"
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
	// Unbound is what the batch heard of identities its conduit has no
	// binding for (#1282), upserted into the conduit's inbox in the batch's
	// transaction, so a redelivery counts nothing twice.
	Unbound []UnboundIdentityWrite
	// Fanned is the batch's values a conduit fans out to the owners its
	// identity bindings name (#1282, ADR-1282), landed in the same
	// transaction under the fan-out writer. Nil on a batch that names no
	// bound identity, which then costs exactly what it did before.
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
}

// ErrFanoutStale marks a batch whose fanned rows name an owner the
// conduit no longer binds: transient, so the ingest redelivers it and
// resolves the bindings again, never a refusal that would drop the batch.
var ErrFanoutStale = errors.New("storage: a fanned row's owner is no longer bound; resolve again")

// FannedRows are a batch's fanned values, each row on its bound owner's
// arc, at the empty instance, naming the conduit in its source, all for
// Writer (a FanoutWriter).
type FannedRows struct {
	Writer     KeyWriter
	Metrics    []MetricSampleWrite
	Properties []PropertySampleWrite
	Events     []EventWrite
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

// landBatch makes one attempt at the batch. isolate tries each group in a
// savepoint of its own and, when any is refused, rolls the attempt back with
// what it learned (groupsRefused); drop names the groups a pass before
// learned are refused, which this one drops with that refusal unread.
func (p *PG) landBatch(ctx context.Context, b IngestBatch, isolate bool, drop map[int]error) (LandResult, error) {
	var res LandResult
	err := p.sampleWrite(ctx, "land batch", func(ctx context.Context, attempt pgx.Tx) error {
		res = LandResult{}
		coalesced := 0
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
		if err := p.lockGroups(ctx, bt, live); err != nil {
			return err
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
		if err := stampEndpointsSeen(ctx, bt, b.seenEndpoints(res.Refused)); err != nil {
			return err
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

// recordTableReads records the batch's table reads (#2886, #2887), all of
// them in at most three statements whatever the batch holds (#3114). A
// complete read is the table (its task's endpoint and function) read now,
// the batch's arrival, and fresh: a row it saw that the table did not hold,
// or held missing or ended, is live again, last observed then; each row it
// lacks that was live is missing since then (ADR-2877 point 4), last
// observed the read before; and an open rule alarm on a row now missing, or
// back, gets its hold or resume line (recordAlarmHolds, #2888). A row the
// read saw that was already live is not written: while live, a row's last
// observed time is its table's latest read (lastObservedSQL, ADR-3114), so a
// steady table writes its one table_read row and nothing else. A failed read
// changes no row and marks the table stale from the first such read, until
// the next complete one, unless a complete read of the same table follows it
// in the batch. Arrival orders the reads: the outpost lane lands one
// publisher's batches in order, and an outpost's own clock may run ahead (a
// read it future-dated would otherwise outrank every later one).
func recordTableReads(ctx context.Context, tx pgx.Tx, reads []tableRead) error {
	var (
		ords, refused, rowOrds, failOrds []int32
		tasks, digests, rows, failTasks  []string
	)
	for i, r := range reads {
		if r.read == nil {
			failOrds, failTasks = append(failOrds, int32(i)), append(failTasks, r.task)
			continue
		}
		ords, tasks = append(ords, int32(i)), append(tasks, r.task)
		refused, digests = append(refused, int32(r.read.Refused)), append(digests, r.read.RefusedDigest)
		for _, in := range r.read.Instances {
			rowOrds, rows = append(rowOrds, int32(i)), append(rows, in)
		}
	}
	if len(tasks) > 0 {
		if _, err := tx.Exec(ctx, recordCompleteReadsSQL, ords, tasks, refused, digests, rowOrds, rows); err != nil {
			return fmt.Errorf("storage: land batch: record %d complete table reads: %w", len(tasks), err)
		}
	}
	if len(failTasks) > 0 {
		if _, err := tx.Exec(ctx, markTablesStaleSQL, failOrds, failTasks, ords, tasks); err != nil {
			return fmt.Errorf("storage: land batch: mark the tables of %d failed reads stale: %w", len(failTasks), err)
		}
	}
	if len(tasks) > 0 {
		if err := recordAlarmHolds(ctx, tx, tasks); err != nil {
			return err
		}
	}
	return nil
}

// recordCompleteReadsSQL records a batch's complete table reads in one
// statement (recordTableReads): $1..$4 are each read's position in the
// batch, task, refused count and refused digest; $5 and $6 the rows the
// reads saw, each with its read's position. Of two reads of one table the
// later stands. Every CTE reads the table as it was before the statement,
// so prev is each table's read before this one, and the three writes touch
// disjoint rows: the rows new to the table, the rows back from missing or
// ended, and the live rows the read lacks. A live row the read saw is not
// touched, not even locked.
const recordCompleteReadsSQL = `with r as (
		select distinct on (k.endpoint_id, k.spec->>'function') r.ord, k.endpoint_id, k.spec->>'function' as function_name, r.refused, r.digest
		from unnest($1::int[], $2::text[], $3::int[], $4::text[]) as r(ord, task, refused, digest)
		join task k on k.id = r.task
		where coalesce(k.spec->>'function', '') <> ''
		order by k.endpoint_id, k.spec->>'function', r.ord desc),
	prev as (
		select tr.endpoint_id, tr.function_name, tr.read_at from table_read tr
		join r on r.endpoint_id = tr.endpoint_id and r.function_name = tr.function_name),
	t as (
		insert into table_read (endpoint_id, function_name, read_at, refused_instances, refused_digest)
		select endpoint_id, function_name, now(), refused, digest from r
		on conflict (endpoint_id, function_name) do update set read_at = excluded.read_at, stale_since = null,
			refused_instances = excluded.refused_instances, refused_digest = excluded.refused_digest
		returning endpoint_id),
	seen as (
		select distinct r.endpoint_id, r.function_name, i.instance
		from r join unnest($5::int[], $6::text[]) as i(ord, instance) on i.ord = r.ord),
	appeared as (
		insert into table_instance (endpoint_id, function_name, instance, last_observed_at)
		select s.endpoint_id, s.function_name, s.instance, now() from seen s
		where not exists (select 1 from table_instance ti
			where ti.endpoint_id = s.endpoint_id and ti.function_name = s.function_name and ti.instance = s.instance)
		on conflict (endpoint_id, function_name, instance) do nothing
		returning 1),
	returned as (
		update table_instance ti set last_observed_at = now(), missing_since = null, ended_at = null, end_reason = null
		from seen s
		where ti.endpoint_id = s.endpoint_id and ti.function_name = s.function_name and ti.instance = s.instance
		  and (ti.missing_since is not null or ti.ended_at is not null)
		returning 1),
	gone as (
		update table_instance ti set missing_since = now(), last_observed_at = p.read_at
		from prev p
		where ti.endpoint_id = p.endpoint_id and ti.function_name = p.function_name
		  and ti.missing_since is null and ti.ended_at is null
		  and not exists (select 1 from seen s
			where s.endpoint_id = ti.endpoint_id and s.function_name = ti.function_name and s.instance = ti.instance)
		returning 1)
	select (select count(*) from t), (select count(*) from appeared), (select count(*) from returned), (select count(*) from gone)`

// markTablesStaleSQL marks stale, in one statement, the table of each
// failed read ($1 its position in the batch, $2 its task) that no complete
// read of the same table follows in the batch ($3 and $4, the complete
// reads' positions and tasks): a complete read after a failure is the
// table's word, one before it is not. A table already stale is not written.
const markTablesStaleSQL = `update table_read tr set stale_since = now()
	from (select distinct k.endpoint_id, k.spec->>'function' as function_name
		from unnest($1::int[], $2::text[]) as f(ord, task) join task k on k.id = f.task
		where not exists (select 1 from unnest($3::int[], $4::text[]) as c(ord, task) join task ck on ck.id = c.task
			where c.ord > f.ord and ck.endpoint_id = k.endpoint_id and ck.spec->>'function' = k.spec->>'function')) f
	where tr.endpoint_id = f.endpoint_id and tr.function_name = f.function_name and tr.stale_since is null`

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
// share one, a conduit's fanned rows another) in one writer call, every log
// line in one, every unbound identity in one. coalesced is the property rows
// the transition guard held back as unchanged.
func (p *PG) landGroups(ctx context.Context, tx pgx.Tx, groups []landGroup) (coalesced int, err error) {
	var props []propertySet
	var metrics []metricSet
	var events []eventSet
	var lines []LogLineWrite
	var unbound []UnboundIdentityWrite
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
		}
		lines = append(lines, g.LogLines...)
		unbound = append(unbound, g.Unbound...)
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
	if len(unbound) > 0 {
		if err := writeUnboundIdentities(ctx, tx, mergeUnbound(unbound)); err != nil {
			return 0, err
		}
	}
	return coalesced, nil
}

// lockGroups takes the live groups' rule rows, calc marks and property
// transition locks before any lane writes: the event rule rows reading any
// of their sample keys FOR SHARE (newRuleEvaluator's lock), then every sample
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
	mark := func(w KeyWriter, ownerKind, ownerID string, lane rules.Lane, judged bool, key string) (string, error) {
		arc, err := p.ownerArcValue(ctx, tx, ownerKind, ownerID)
		if err != nil {
			return "", fmt.Errorf("storage: land batch: owner %s/%s: %w", ownerKind, ownerID, err)
		}
		keys[key] = true
		if !judged {
			return arc, nil
		}
		m := marks[w.rule()]
		if m == nil {
			m = newCalcMarks()
			marks[w.rule()] = m
		}
		m.add(ownerKind, arc, lane, key)
		return arc, nil
	}
	lane := func(w KeyWriter, ps []PropertySampleWrite, ms []MetricSampleWrite) error {
		for _, ev := range cleanPropertyWrites(ps) {
			arc, err := mark(w, ev.OwnerKind, ev.OwnerID, rules.LaneProperty, ev.judgedBare(), ev.Key)
			if err != nil {
				return err
			}
			props, propArcs = append(props, ev), append(propArcs, arc)
		}
		for _, ev := range ms {
			if _, err := mark(w, ev.OwnerKind, ev.OwnerID, rules.LaneMetric, ev.judgedBare(), ev.Key); err != nil {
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
	sorted := slices.Sorted(maps.Keys(keys))
	byKey, err := loadEventRules(ctx, tx, sorted)
	if err != nil {
		return fmt.Errorf("storage: land batch: lock event rules: %w", err)
	}
	for _, k := range sorted {
		tx.ruleKeys[k] = true
		tx.rules[k] = byKey[k]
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
