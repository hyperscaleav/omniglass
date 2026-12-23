package storage

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hyperscaleav/omniglass/internal/metrictime"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/tail"
)

// MetricSampleWrite is one observed metric to persist. OwnerKind picks the
// arc; OwnerID is the fleet address (component/system/location/outpost name).
// Instance discriminates many values of one key on one owner (default "").
type MetricSampleWrite struct {
	OwnerKind string
	OwnerID   string
	// Namespace is the catalog namespace Key is read in (#1433): empty walks
	// the search path (the operator's row, then the platform's); set, Key is
	// read in that namespace only, and no such row there refuses the write.
	// A row so qualified is judged by no event rule and marks no calc rule
	// (both address a key by its bare name, which reaches another row) unless
	// BareInEffect says the bare name reaches it too.
	Namespace string
	// BareInEffect says the row Namespace names is also the one the bare Key
	// reaches (#1457), so the rules reading Key judge the sample as a bare
	// one, while the write still reads Key in Namespace exactly: a row
	// deleted since the caller looked refuses the sample instead of the
	// search path landing it on another namespace's row.
	BareInEffect bool
	Key          string
	Instance     string
	Value        float64
	Source       string
	TS           time.Time
	// Record is set on a row a service keeps under one of its records
	// (#3820, KeptRecord); nil on every other row.
	Record *KeptRecord
}

// MetricSample is a stored observed/derived metric row (read side).
type MetricSample struct {
	TS         time.Time
	OwnerKind  string
	Key        string
	Instance   string
	Value      float64
	Provenance string
	Source     string
}

// ErrUnknownOwnerKind guards the owner-arc column mapping.
var ErrUnknownOwnerKind = errors.New("storage: unknown sample owner_kind")

// ownerColumn maps an owner kind to its arc column, so a bad kind fails in Go
// (an explicit error) rather than as a NULL that trips the CHECK opaquely.
func ownerColumn(kind string) (string, error) {
	switch kind {
	case "component":
		return "component_id", nil
	case "system":
		return "system_id", nil
	case "location":
		return "location_id", nil
	case "outpost":
		return "outpost_id", nil
	default:
		return "", ErrUnknownOwnerKind
	}
}

// InsertMetricSamples writes observed metric rows in one transaction, for w:
// an outpost's lane (OutpostWriter) or the push lane (PushWriter). Each row sets
// exactly its owner arc column (the CHECK enforces the rest) and provenance
// observed. Callers apply reject-not-project (collection.Catalog) before
// calling; this is the durable write, and it refuses the whole batch, writing
// nothing, when a key's writer class does not admit w (ADR-0161).
func (p *PG) InsertMetricSamples(ctx context.Context, w KeyWriter, evs []MetricSampleWrite) error {
	if len(evs) == 0 {
		return nil
	}
	write := func() error {
		return p.sampleWrite(ctx, "insert samples", func(ctx context.Context, tx pgx.Tx) error { return p.writeMetricSamples(ctx, tx, w, evs) })
	}
	err := write()
	if isPartitionRoutingMiss(err) {
		if perr := p.landMetricDays(ctx, evs); perr != nil {
			return perr
		}
		err = write()
	}
	return err
}

// sampleWriteAttempts bounds how often a sample-write transaction is retried
// after Postgres aborts it as a deadlock (40P01). The calc tick and the
// ingest can lock two marks in opposite orders (calc_eval.go's lock order);
// the abort comes before anything commits, so the whole batch is retried,
// after a short jittered pause, rather than lost.
const sampleWriteAttempts = 4

// sampleWrite runs one sample-write transaction, retrying it whole on a
// deadlock abort. The write reads the ctx it is handed, which carries the
// attempt's onCommit hooks.
func (p *PG) sampleWrite(ctx context.Context, what string, write func(context.Context, pgx.Tx) error) error {
	var err error
	for attempt := 1; ; attempt++ {
		err = p.sampleWriteOnce(ctx, what, write)
		if err == nil || !isDeadlock(err) || attempt == sampleWriteAttempts {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(time.Duration(attempt)*10*time.Millisecond + time.Duration(rand.Int64N(int64(20*time.Millisecond)))):
		}
	}
}

// sampleWriteOnce runs the write in a READ COMMITTED transaction
// (trendTxOptions): the metric insert reads the trend's announced mark after
// taking the trend lock, and must see the mark a compaction moved before the
// lock was granted.
func (p *PG) sampleWriteOnce(ctx context.Context, what string, write func(context.Context, pgx.Tx) error) error {
	tx, err := p.pool.BeginTx(ctx, trendTxOptions)
	if err != nil {
		return fmt.Errorf("storage: begin %s: %w", what, err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	hooks := &commitHooks{}
	// The attempt asks once which of its components a record links to (#3820),
	// not once for each sample it evaluates.
	wctx, finishDue := p.collectDue(withLinkMemo(context.WithValue(ctx, commitHooksKey{}, hooks)), tx)
	if err := write(wctx, tx); err != nil {
		return err
	}
	// The due marks of the component event rules the write's samples feed, in
	// the write's own transaction (#3309).
	if err := finishDue(); err != nil {
		return err
	}
	if err := p.tail.Commit(func() error { return tx.Commit(ctx) }, hooks.landed); err != nil {
		return fmt.Errorf("storage: commit %s: %w", what, err)
	}
	for _, fn := range hooks.fns {
		fn()
	}
	return nil
}

// commitHooks is what one sample-write attempt does only once it commits
// (#1567): a log line about what the attempt wrote or dropped. An attempt a
// deadlock or a missing partition aborts is run again whole, and a line it
// logged before the abort would be logged again by the attempt that lands.
//
// landed is the rows the attempt kept, published to the tail as its commit
// (ADR-1830): an attempt that rolls back publishes none of them.
type commitHooks struct {
	fns    []func()
	landed []tail.Row
}

type commitHooksKey struct{}

// onCommit runs fn once the sample-write attempt ctx belongs to commits, and
// never if it does not; outside a sampleWrite it runs fn at once.
func onCommit(ctx context.Context, fn func()) {
	if h, ok := ctx.Value(commitHooksKey{}).(*commitHooks); ok {
		h.fns = append(h.fns, fn)
		return
	}
	fn()
}

// landedRows records rows the sample-write attempt ctx belongs to kept, for
// the tail to publish once it commits. Outside a sampleWrite nothing is
// recorded: only a commit the tail fences can publish without a seam.
func landedRows(ctx context.Context, rows ...tail.Row) {
	if h, ok := ctx.Value(commitHooksKey{}).(*commitHooks); ok {
		for _, r := range rows {
			// The row as a read finds it: Postgres keeps microseconds.
			r.TS, r.ReceivedAt = r.TS.Truncate(time.Microsecond), r.ReceivedAt.Truncate(time.Microsecond)
			h.landed = append(h.landed, r)
		}
	}
}

// isDeadlock reports a transaction Postgres aborted to break a deadlock.
func isDeadlock(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "40P01"
}

// retryDeadlock runs an operator write's transaction (write, which begins and
// commits its own) again, whole, after Postgres aborts it as a deadlock, as
// sampleWrite does for a sample write: a write that takes event rule rows
// and calc marks (a retype) can cross a calc tick that holds a mark while it
// waits on a rule (calc_eval.go's lock order), and the operator's edit should
// not fail for it. Every write a person makes on the list in Locking runs
// under it. The abort comes before anything commits, so nothing is
// written twice.
func retryDeadlock[T any](ctx context.Context, write func() (T, error)) (T, error) {
	for attempt := 1; ; attempt++ {
		v, err := write()
		if err == nil || !(isDeadlock(err) || errors.Is(err, errFillSlotBusy)) || attempt == sampleWriteAttempts {
			return v, err
		}
		select {
		case <-ctx.Done():
			return v, err
		case <-time.After(time.Duration(attempt)*10*time.Millisecond + time.Duration(rand.Int64N(int64(20*time.Millisecond)))):
		}
	}
}

// sampleLineage is a calculated sample's producer: the calc rule, by id (so
// the write never marks its own rule pending, ADR-0069) and by name and
// version (the row's source_rule and source_rule_version). It rides a calc
// rule's KeyWriter; nil is an observed sample.
type sampleLineage struct {
	ruleID   string
	ruleName string
	version  int
}

// provenanceArgs is a row's provenance, source_rule, source_rule_version and
// source_rule_id.
func (l *sampleLineage) provenanceArgs() (string, any, any, any) {
	if l == nil {
		return "observed", nil, nil, nil
	}
	return "calculated", l.ruleName, l.version, l.ruleID
}

func (l *sampleLineage) rule() string {
	if l == nil {
		return ""
	}
	return l.ruleID
}

// metricSet is one writer's metric samples in a multi-set write: a task
// group's, in an ingest batch of many (#1582).
type metricSet struct {
	w   KeyWriter
	evs []MetricSampleWrite
}

// writeMetricSamples is the metric lane's sample-write path for one writer,
// in the caller's transaction (writeMetricSets).
func (p *PG) writeMetricSamples(ctx context.Context, tx pgx.Tx, w KeyWriter, evs []MetricSampleWrite) error {
	return p.writeMetricSets(ctx, tx, []metricSet{{w: w, evs: evs}})
}

// writeMetricSets is the metric lane's sample-write path, in the caller's
// transaction: the ingest's observed batch, or a calc rule's calculated
// output (a calc rule's writer, its lineage set). Every set's rows are held to
// their keys' writer class under that set's writer (ADR-0161); the sets share
// one row identity (writeIdentity), so all of them land as one batch: a tick
// of many task groups costs the statements of one (#1582). A landing
// evaluates no event rule (#3309): it marks the series a rule reads due, in this
// transaction (noteDue), for the pipeline to evaluate, except the bench's
// reference that evaluates each sample in the batch's order after it lands
// (#919). A series the batch carries once lands with the others in
// one statement, a series it carries more than once one row at a time
// (ADR-1274). The calc rules reading the keys are marked pending on each
// owner (#996), never the rule that produced the batch.
func (p *PG) writeMetricSets(ctx context.Context, tx pgx.Tx, sets []metricSet) (err error) {
	// A write outside a sampleWrite (a calc drain's output) writes the due
	// marks of the series it landed itself, once its lanes have landed.
	ctx, finishDue := p.collectDue(ctx, tx)
	defer func() {
		if err == nil {
			err = finishDue()
		}
	}()
	w, err := sharedWriter(writeMetric, sets, func(s metricSet) KeyWriter { return s.w })
	if err != nil {
		return err
	}
	// Where the rows a service keeps under its records are evaluated (#3820).
	var kept []*KeptRecord
	for _, set := range sets {
		for _, ev := range set.evs {
			if ev.Record != nil {
				kept = append(kept, ev.Record)
			}
		}
	}
	if ctx, err = withKeptRoutes(ctx, tx, keptIDs(kept...)); err != nil {
		return err
	}
	var evs []MetricSampleWrite
	var arcs []string
	marks := newCalcMarks()
	// Every owner the sets name, resolved together (ownerArcs); a reference
	// that resolves to nothing is the error ownerArcValue names, per sample.
	var refs []arcRef
	for _, set := range sets {
		for _, ev := range set.evs {
			if _, err := ownerColumn(ev.OwnerKind); err == nil {
				refs = append(refs, arcRef{ev.OwnerKind, ev.OwnerID})
			}
		}
	}
	resolved, rerr := p.ownerArcs(ctx, tx, refs)
	if rerr != nil {
		resolved = nil
	}
	for _, set := range sets {
		setEvs := cleanMetricWrites(set.evs)
		rows := make([]keyedWrite, len(setEvs))
		for i, ev := range setEvs {
			if _, err := ownerColumn(ev.OwnerKind); err != nil {
				return fmt.Errorf("storage: sample %s/%s: %w", ev.OwnerID, ev.Key, err)
			}
			// The arc stores the owner's primary key. Resolving here rather than in the
			// insert means an unknown owner is a named error instead of a NULL that
			// trips the arc CHECK opaquely, and the writer check holds the row to
			// the owner it will land on.
			arc, ok := resolved[arcRef{ev.OwnerKind, ev.OwnerID}]
			if !ok {
				var err error
				if arc, err = p.ownerArcValue(ctx, tx, ev.OwnerKind, ev.OwnerID); err != nil {
					return fmt.Errorf("storage: sample %s/%s: %w", ev.OwnerID, ev.Key, err)
				}
			}
			arcs = append(arcs, arc)
			rows[i] = keyedWrite{namespace: ev.Namespace, key: ev.Key, instance: ev.Instance, ownerKind: ev.OwnerKind, owner: arc}
			if as, ok := keptAsIn(ctx, ev.Record, evalSeries{kind: ev.OwnerKind, owner: arc, instance: ev.Instance, source: ev.Source}); ok && ev.judgedBare() {
				marks.addSeries(as, storedSeries{owner: arc, instance: ev.Instance, source: ev.Source, shared: keptShared(ctx, ev.Record)}, ev.Key, sampleTime(ev.TS), ev.Value)
			}
		}
		if err := admitWrites(ctx, tx, writeMetric, set.w, rows); err != nil {
			return err
		}
		evs = append(evs, setEvs...)
	}
	if err := noteKeptRecords(ctx, tx, keptRecordsOf(evs, arcs, func(e MetricSampleWrite) (*KeptRecord, string) { return e.Record, e.Instance })); err != nil {
		return err
	}
	keys := sampleKeys(bareWrites(evs), func(e MetricSampleWrite) string { return e.Key })
	eval, err := p.ingestRuleEvaluator(ctx, tx, keys)
	if err != nil {
		return err
	}
	// Marked before any sample lands, so the batch takes the pending rows'
	// locks before any series or health lock (the calc tick's order).
	if err := p.markCalcPending(ctx, tx, marks, w.rule()); err != nil {
		return err
	}
	provenance, sourceRule, sourceVersion, sourceRuleID := w.provenanceArgs()
	clock := sampleClock{q: tx}
	stamps := make([]time.Time, len(evs))
	for i, ev := range evs {
		ts := ev.TS
		if ts.IsZero() {
			ts = time.Now().UTC()
		}
		if stamps[i], err = clock.cap(ctx, ev.Key, ev.Instance, ts); err != nil {
			return err
		}
		stamps[i] = metrictime.MetricTime(stamps[i])
	}
	// laneDays is the metric lane's window, read once and only by a batch
	// that needs it: one with a sample a day old or a late sample to merge.
	var lane int
	laneDays := func() (int, error) {
		if lane == 0 {
			s, err := p.platformSettings(ctx, tx)
			if err != nil {
				return 0, err
			}
			lane = s.Retention.MetricDays
		}
		return lane, nil
	}
	// An observed sample older than its series' window is dropped and logged
	// (#1529): the prune would take its row, and the block that covered its
	// day, at once. A calculated sample is the platform's own, dated now.
	if provenance == "observed" {
		if evs, arcs, stamps, err = dropTooOldSamples(ctx, tx, evs, arcs, stamps, laneDays); err != nil {
			return err
		}
	}
	// A series the batch carries once lands with every other such series in
	// one statement (#1274). A series it carries more than once keeps the
	// per-sample order below, insert then judge, so judging a sample never
	// sees a later sample of its own series from the same batch.
	carried := make(map[string]int, len(evs))
	for i, ev := range evs {
		carried[metricSeriesKey(ev, arcs[i])]++
	}
	once := make([]int, 0, len(evs))
	for i, ev := range evs {
		if carried[metricSeriesKey(ev, arcs[i])] == 1 {
			once = append(once, i)
		}
	}
	// metricInsertSQL lands metric samples in one statement: $1..$7 are the
	// samples' ts, owner kinds, owner ids, type names, instances, values and
	// sources, in the batch's order, with $14 their namespaces (empty for the
	// search path, #1433); $8 the provenance, $9..$11 a calculated
	// sample's rule lineage, $12 the collecting outpost (null for none), $13 a
	// fanned sample's managing component (upstream_component_id, #1282; null for none).
	//
	// A sample dated before an hour the calc folds have announced closed
	// (#3103) dirties its owner's key at that hour (calc_fold_dirty), so a fold
	// that kept the hour's partial folds it again. The fold mark and the trend's
	// are read from one row under the trend lock (metric_fold_announced, the
	// later of the two), so an on-time sample, before neither, costs the insert
	// the one read it always paid; the trend's own mark is read only for a
	// sample late to the folds. The generation is an upsert, so two
	// transactions landing late samples of one owner's key in one hour take
	// its row in turn, each statement in (owner, type, hour) order; only late
	// samples take it, and a deadlock between two batches is retried whole
	// like any other (sampleWriteAttempts).
	//
	// A sample dated in an hour the trend compaction has announced (#1276: a
	// late sample, a spool replayed past the horizon) is late. A late observed
	// sample marks its series' hour dirty in the same statement, so a
	// compaction recomputes the hour once it is folded; a calculated series
	// has no trend (ADR-1534), and an on-time sample marks nothing. The
	// announced mark is read by metric_trend_announced(), which first takes
	// the trend lock shared until the transaction ends: the compaction's drain
	// (drainTrendWrites) waits for every insert holding it. The statement
	// yields each late sample's raw row, observed or calculated, for the block
	// merge (mergeLateBlocks, #1529, #1534): a block day closes only after its
	// every hour has, so a sample of a folded day is always late, and an
	// on-time batch yields nothing.
	//
	// Each sample's series is found by its key, or started in the same statement
	// when the batch is its first sample. A series another transaction started
	// and has not committed is not seen: the insert of the series then waits on
	// it and conflicts, the sample finds no series, and the statement fails on
	// series_id's NOT NULL, as it does for an unknown type name. The ingest
	// redelivers such a batch (IsRefusedWrite), which finds the series committed.
	const metricInsertSQL = `with u as (
		select u.ts, u.owner_kind, u.owner::uuid as owner, coalesce(mt.id, qt.id) as type_id, u.instance, u.value, u.source, u.ord
		from unnest($1::timestamptz[], $2::text[], $3::text[], $4::text[], $5::text[], $6::float8[], $7::text[], $14::text[])
			with ordinality as u(ts, owner_kind, owner, key, instance, value, source, ns, ord)
		left join metric_type_in_effect() mt on mt.name = u.key and u.ns = ''
		left join metric_type qt on qt.namespace = u.ns and qt.name = u.key and u.ns <> ''
	),
	k as (select distinct type_id, owner_kind, owner, instance, source from u where type_id is not null),
	known as (
		select s.id, s.owner_id, s.metric_type_id, s.instance, s.source
		from k join metric_series s on s.owner_id = k.owner and s.metric_type_id = k.type_id
			and s.instance = k.instance and s.provenance = $8::text and s.source = k.source
			and s.collector_outpost_id is not distinct from $12::uuid
			and s.upstream_component_id is not distinct from $13::uuid
	),
	fresh as (
		insert into metric_series (metric_type_id, owner_kind, component_id, system_id, location_id, outpost_id,
			instance, provenance, source, collector_outpost_id, upstream_component_id)
		select k.type_id, k.owner_kind,
			case when k.owner_kind = 'component' then k.owner end,
			case when k.owner_kind = 'system' then k.owner end,
			case when k.owner_kind = 'location' then k.owner end,
			case when k.owner_kind = 'outpost' then k.owner end,
			k.instance, $8::text, k.source, $12::uuid, $13::uuid
		from k
		where not exists (select 1 from known n where n.owner_id = k.owner and n.metric_type_id = k.type_id
			and n.instance = k.instance and n.source = k.source)
		on conflict do nothing
		returning id, owner_id, metric_type_id, instance, source
	),
	series as (select * from known union all select * from fresh),
	landed as (
		insert into metric (series_id, ts, value, source_rule, source_rule_version, source_rule_id)
		select s.id, u.ts, u.value, $9::text, $10::bigint, $11::uuid
		from u left join series s on s.owner_id = u.owner and s.metric_type_id = u.type_id
			and s.instance = u.instance and s.source = u.source
		order by u.ord
		returning series_id, ts, id, value),
	fold_late as (
		select l.series_id, l.ts, l.id, l.value from landed l
		where l.ts < (select metric_fold_announced())),
	late as (
		select l.series_id, l.ts, l.id, l.value from fold_late l
		where l.ts < (select metric_trend_announced())),
	hour_dirtied as (
		insert into metric_trend_dirty (series_id, hour)
		select distinct series_id, date_bin('1 hour', ts, timestamptz '2000-01-01 00:00:00+00') from late
		where $8::text = 'observed'
		on conflict do nothing),
	fold_dirtied as (
		insert into calc_fold_dirty (owner_id, type_id, hour, gen)
		select d.owner_id, d.metric_type_id, d.hour, nextval('calc_fold_dirty_gen')
		from (select distinct s.owner_id, s.metric_type_id, date_bin('1 hour', l.ts, timestamptz '2000-01-01 00:00:00+00') as hour
			from fold_late l join series s on s.id = l.series_id
			where $8::text in ('observed', 'calculated') order by 1, 2, 3) d
		on conflict (owner_id, type_id, hour) do update set gen = excluded.gen, dirtied_at = excluded.dirtied_at)
	select series_id, ts, id, value from late`
	// insert lands the samples at idx in one statement, in their order, so the
	// rows take ids in the order the batch carried them (metricInsertSQL: each
	// sample's series is found, or started, in the same statement). An unknown
	// type name finds no series and fails the insert on series_id's NOT NULL,
	// a failure the ingest redelivers rather than refuses (IsRefusedWrite).
	// Each late sample's raw row joins late. A closure, so the write stays
	// inside this admitted write path.
	collector := w.collector()
	late := lateSamples{rule: sourceRule, version: sourceVersion, ruleID: sourceRuleID}
	insert := func(idx []int) error {
		if len(idx) == 0 {
			return nil
		}
		ts := make([]time.Time, len(idx))
		kinds := make([]string, len(idx))
		owners := make([]string, len(idx))
		keys := make([]string, len(idx))
		instances := make([]string, len(idx))
		values := make([]float64, len(idx))
		sources := make([]string, len(idx))
		namespaces := make([]string, len(idx))
		for j, i := range idx {
			ts[j], kinds[j], owners[j], keys[j] = stamps[i], evs[i].OwnerKind, arcs[i], evs[i].Key
			instances[j], values[j], sources[j], namespaces[j] = evs[i].Instance, evs[i].Value, evs[i].Source, evs[i].Namespace
		}
		rows, err := tx.Query(ctx, metricInsertSQL,
			ts, kinds, owners, keys, instances, values, sources, provenance, sourceRule, sourceVersion, sourceRuleID, collector, w.managedBy(), namespaces)
		if err == nil {
			for rows.Next() {
				var id, series int64
				var at time.Time
				var v float64
				if err = rows.Scan(&series, &at, &id, &v); err != nil {
					break
				}
				late.series, late.ts, late.id, late.value = append(late.series, series), append(late.ts, at), append(late.id, id), append(late.value, v)
			}
			rows.Close()
			if err == nil {
				err = rows.Err()
			}
		}
		if err != nil {
			named := make([]string, 0, len(idx))
			for _, i := range idx {
				named = append(named, evs[i].OwnerID+"/"+evs[i].Key)
			}
			return fmt.Errorf("storage: insert samples %s: %w", strings.Join(named, ", "), err)
		}
		return nil
	}
	if err := insert(once); err != nil {
		return err
	}
	var sampledComps, sampledKeys, ownSystems, ownKeys []string
	for i, ev := range evs {
		ts := stamps[i]
		// A row a service keeps under a record is evaluated as the component
		// the record leads to, or not at all (keptAs).
		as, judged := keptAsIn(ctx, ev.Record, evalSeries{kind: ev.OwnerKind, owner: arcs[i], instance: ev.Instance, source: ev.Source, by: managedByID(w)})
		judged = judged && ev.judgedBare()
		if as.kind == "component" && judged {
			sampledComps, sampledKeys = append(sampledComps, as.owner), append(sampledKeys, ev.Key)
		}
		// A calc rule's output is marked by the rule that wrote it
		// (writeCalcOutput, writeCalcOutputs); marking it here too would
		// write a second due row for one value (ADR-3650).
		if ev.OwnerKind == "system" && ev.judgedBare() && w.calc == nil {
			ownSystems, ownKeys = append(ownSystems, arcs[i]), append(ownKeys, ev.Key)
		}
		if carried[metricSeriesKey(ev, arcs[i])] > 1 {
			if err := insert([]int{i}); err != nil {
				return err
			}
		}
		// A qualified row is one no rule addresses: each reads the key by its
		// bare name, which reaches another row (#1433).
		if judged {
			noteDue(ctx, rules.LaneMetric, as.kind, as.owner, ev.Key, as.instance, as.source, ts, ev.Value)
			if err := eval.observe(ctx, tx, rules.LaneMetric, as.kind, as.owner, ev.Key, as.instance, as.source, as.by, ts, ev.Value); err != nil {
				return err
			}
		}
		landedRows(ctx, tail.Row{Lane: tail.LaneMetric, OwnerKind: ev.OwnerKind, OwnerID: arcs[i], Key: ev.Key, Instance: ev.Instance, TS: ts, Number: ev.Value})
	}
	// A member's sample of a key a standard rule reads marks its system due
	// (#3207), once however many land before the sweep.
	if err := p.noteSampledDue(ctx, tx, sampledComps, sampledKeys, nil); err != nil {
		return err
	}
	// A sample on a system itself marks the rules reading it there (#3655).
	if err := p.noteSystemSampledDue(ctx, tx, ownSystems, ownKeys); err != nil {
		return err
	}
	if len(late.series) > 0 {
		days, err := laneDays()
		if err != nil {
			return err
		}
		if err := mergeLateBlocks(ctx, tx, late, days); err != nil {
			return err
		}
	}
	return eval.stampJudged(ctx, tx)
}

// tooOldSlack is how far back a sample's stamp may be before the batch asks
// whether it is older than its series' window: a window is at least a day.
const tooOldSlack = 23 * time.Hour

// dropTooOldSamples drops each sample of evs (arcs and stamps beside it)
// older than its series' window (its type's retention_days, else laneDays(),
// the metric lane's), logging one line a series with how many it dropped and
// the oldest's age once the batch commits (onCommit), and returns the rest
// in their order. The window is the prune's, so the prune would take the row
// at once.
func dropTooOldSamples(ctx context.Context, tx pgx.Tx, evs []MetricSampleWrite, arcs []string, stamps []time.Time, laneDays func() (int, error)) ([]MetricSampleWrite, []string, []time.Time, error) {
	var cand []int
	var ts []time.Time
	var keys, nss []string
	now, err := dbNow(ctx, tx)
	if err != nil {
		return nil, nil, nil, err
	}
	horizon := now.Add(-tooOldSlack)
	for i, at := range stamps {
		if at.Before(horizon) {
			cand, ts, keys, nss = append(cand, i), append(ts, at), append(keys, evs[i].Key), append(nss, evs[i].Namespace)
		}
	}
	if len(cand) == 0 {
		return evs, arcs, stamps, nil
	}
	lane, err := laneDays()
	if err != nil {
		return nil, nil, nil, err
	}
	rows, err := tx.Query(ctx, `select u.ord, extract(epoch from now() - u.ts)
		from unnest($1::timestamptz[], $2::text[], $4::text[]) with ordinality as u(ts, key, ns, ord)
		left join metric_type_in_effect() mt on mt.name = u.key and u.ns = ''
		left join metric_type qt on qt.namespace = u.ns and qt.name = u.key and u.ns <> ''
		where coalesce(mt.id, qt.id) is not null
			and u.ts < now() - make_interval(days => coalesce(mt.retention_days, qt.retention_days, $3::int))
		order by u.ord`, ts, keys, lane, nss)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("storage: hold the samples to their windows: %w", err)
	}
	type dropped struct {
		n      int
		oldest time.Duration
	}
	drop := map[int]bool{}
	bySeries := map[string]*dropped{}
	for rows.Next() {
		var ord int
		var age float64
		if err := rows.Scan(&ord, &age); err != nil {
			rows.Close()
			return nil, nil, nil, fmt.Errorf("storage: hold the samples to their windows: %w", err)
		}
		i := cand[ord-1]
		drop[i] = true
		k := metricSeriesKey(evs[i], arcs[i])
		d := bySeries[k]
		if d == nil {
			d = &dropped{}
			bySeries[k] = d
		}
		d.n++
		d.oldest = max(d.oldest, time.Duration(age*float64(time.Second)))
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, nil, fmt.Errorf("storage: hold the samples to their windows: %w", err)
	}
	if len(drop) == 0 {
		return evs, arcs, stamps, nil
	}
	keptEvs, keptArcs, keptStamps := evs[:0:0], arcs[:0:0], stamps[:0:0]
	logged := map[string]bool{}
	for i, ev := range evs {
		if !drop[i] {
			keptEvs, keptArcs, keptStamps = append(keptEvs, ev), append(keptArcs, arcs[i]), append(keptStamps, stamps[i])
			continue
		}
		k := metricSeriesKey(ev, arcs[i])
		if logged[k] {
			continue
		}
		logged[k] = true
		d := bySeries[k]
		onCommit(ctx, func() {
			slog.Warn("metric samples older than their series' window were dropped; the rest of the batch lands",
				"facility", "ingest", "owner_kind", ev.OwnerKind, "owner", ev.OwnerID, "key", ev.Key, "instance", ev.Instance,
				"samples", d.n, "age", d.oldest.Truncate(time.Second).String())
		})
	}
	return keptEvs, keptArcs, keptStamps, nil
}

// LatestMetric returns the most recent observed metric row for a component and
// key, or nil if none. Read helper for the component reachability panel and
// tests. Observed only (ADR-0161): a calculated or intended row beside the
// series is never read as the observation.
// componentRef is resolved once (name or uuid, ADR-0062) rather than left for
// the query to re-derive an id from a name a second row might now share (#627).
// An unknown component folds into the same nil-no-error "nothing yet" result
// the old inline subquery gave (it resolved to no id, which matched no metric
// row), as LatestProperty does: a panel asking about a component with no
// readings shows none rather than an error. ErrAmbiguousName, which could not
// have occurred before scoped uniqueness exists, is not folded in: it is new
// information a caller that reaches this world needs.
func (p *PG) LatestMetric(ctx context.Context, componentRef, key string) (*MetricSample, error) {
	c, err := scopedByName(ctx, p.pool, componentConfig, componentRef)
	if errors.Is(err, ErrComponentNotFound) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	lane, err := p.metricLane(ctx, p.pool)
	if err != nil {
		return nil, err
	}
	var dp MetricSample
	err = p.pool.QueryRow(ctx, `
		select n.ts, s.owner_kind, mt.name, s.instance, n.value, s.provenance, `+sourceRendered("s")+`
		from `+ownerMetricSeriesSQL("'component'", "$1::uuid", "", false)+` s
		join metric_type_in_effect() mt on mt.id = s.metric_type_id
		cross join lateral (`+metricNewestSQL("s.id", lane)+`) n
		where s.owner_id = $1::uuid and s.owner_kind = 'component' and mt.name = $2 and s.provenance = 'observed'
		order by n.ts desc, n.id desc
		limit 1`, c.ID, key).Scan(&dp.TS, &dp.OwnerKind, &dp.Key, &dp.Instance, &dp.Value, &dp.Provenance, &dp.Source)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	} else if err != nil {
		return nil, fmt.Errorf("storage: latest metric %s/%s: %w", componentRef, key, err)
	}
	return &dp, nil
}

// LatestMetricInstance returns the most recent observed metric row for a
// component series (key + instance), or nil if none. The reachability panel's
// probe timings (icmp-rtt-avg, tcp-connect-time) are per-interface instance, so
// a layer's detail must resolve one interface's latest value, not the newest
// across every interface as LatestMetric does; the probe states themselves
// live in the property lane (LatestProperty, #1592). Observed only (ADR-0161):
// the panel reads each as the outpost's own observation, so no other provenance
// stands in for it.
func (p *PG) LatestMetricInstance(ctx context.Context, componentRef, key, instance string) (*MetricSample, error) {
	// See LatestMetric: an unknown component folds into nil-no-error, matching
	// the old inline subquery's silent no-match.
	c, err := scopedByName(ctx, p.pool, componentConfig, componentRef)
	if errors.Is(err, ErrComponentNotFound) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	lane, err := p.metricLane(ctx, p.pool)
	if err != nil {
		return nil, err
	}
	var dp MetricSample
	err = p.pool.QueryRow(ctx, `
		select n.ts, s.owner_kind, mt.name, s.instance, n.value, s.provenance, `+sourceRendered("s")+`
		from `+metricSeriesOfSQL("= $1::uuid", "", false)+` s
		join metric_type_in_effect() mt on mt.id = s.metric_type_id
		cross join lateral (`+metricNewestSQL("s.id", lane)+`) n
		where s.owner_id = $1::uuid and s.owner_kind = 'component' and mt.name = $2 and s.instance = $3
		  and s.provenance = 'observed'
		order by n.ts desc, n.id desc
		limit 1`, c.ID, key, instance).Scan(&dp.TS, &dp.OwnerKind, &dp.Key, &dp.Instance, &dp.Value, &dp.Provenance, &dp.Source)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	} else if err != nil {
		return nil, fmt.Errorf("storage: latest metric %s/%s[%s]: %w", componentRef, key, instance, err)
	}
	return &dp, nil
}

// ListMetricSeries returns one series' raw samples newest first: the samples
// behind the latest value the effective read serves (#794), whether a day's
// raw rows or its blocks hold them (the series read, #1572). Raw with a hard
// cap; downsampling waits for a measured need, not a speculative one. The
// caller resolves the owner in scope first (the same non-disclosing pattern
// every lane read shares) and passes the resolved reference.
func (p *PG) ListMetricSeries(ctx context.Context, ownerKind, ownerRef, key string, window time.Duration, limit int) ([]MetricSample, error) {
	r := SeriesRange{Limit: limit}
	if window > 0 {
		r.Window = window
	}
	return p.ListMetricSeriesRange(ctx, ownerKind, ownerRef, key, r)
}

// SeriesRange bounds one raw series read (#3111). The window is Window back
// from now, or the explicit [From, To] (both inclusive) when From is set;
// unset, the whole retained series. After resumes a newest-first read where the
// previous page ended: its rows at or before After.TS, past the After.Skip rows
// already served at that very instant. Limit caps the page.
type SeriesRange struct {
	Window time.Duration
	From   time.Time
	To     time.Time
	After  *SeriesAfter
	Limit  int
}

// SeriesAfter is a newest-first read's resume point: the oldest instant the
// last page reached and how many of that instant's rows it already served, so
// samples sharing one instant (two instances, a lineage) page without a loss or
// a repeat.
type SeriesAfter struct {
	TS   time.Time
	Skip int
}

// NextAfter is where a page that came back full resumes: the oldest instant it
// reached, and how many rows it served at that instant (counting any the page
// before it served there). Nil when the page is short, the end of the range.
func NextAfter(page []MetricSample, prev *SeriesAfter, limit int) *SeriesAfter {
	if len(page) == 0 || len(page) < limit {
		return nil
	}
	last := page[len(page)-1].TS
	skip := 0
	if prev != nil && prev.TS.Equal(last) {
		skip = prev.Skip
	}
	for i := len(page) - 1; i >= 0 && page[i].TS.Equal(last); i-- {
		skip++
	}
	return &SeriesAfter{TS: last, Skip: skip}
}

// ListMetricSeriesRange is ListMetricSeries over an explicit range with a
// resume point (#3111): the raw samples of [From, To] newest first, a page at a
// time, so a caller walks a range of any age within retention to its start.
func (p *PG) ListMetricSeriesRange(ctx context.Context, ownerKind, ownerRef, key string, r SeriesRange) ([]MetricSample, error) {
	if _, err := ownerColumn(ownerKind); err != nil {
		return nil, err
	}
	arc, err := p.ownerArcValue(ctx, p.pool, ownerKind, ownerRef)
	if err != nil {
		return nil, err
	}
	settings, err := p.platformSettings(ctx, p.pool)
	if err != nil {
		return nil, err
	}
	// Every provenance, as the series view shows it: the hot tier's observed
	// and calculated samples, through the series read, and the declared
	// tier's intended rows. Newest first, an instant's samples of one series
	// in reverse lineage and landing order.
	args := []any{arc, key, r.Limit, ownerKind, settings.Retention.MetricDays}
	arg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	from, to := "'-infinity'::timestamptz", "'infinity'::timestamptz"
	switch {
	case !r.From.IsZero():
		from = arg(r.From) + "::timestamptz"
	case r.Window > 0:
		from = "now() - make_interval(secs => " + arg(r.Window.Seconds()) + ")"
	}
	// to is exclusive in the read; the range's end is inclusive, a microsecond
	// being the timestamp's resolution. A resume point narrows it to its own
	// instant, past the rows already served there.
	skip := "0"
	var ends []string
	if !r.To.IsZero() {
		ends = append(ends, arg(r.To)+"::timestamptz")
	}
	if r.After != nil {
		ends = append(ends, arg(r.After.TS)+"::timestamptz")
		skip = arg(r.After.Skip) + "::bigint"
	}
	switch len(ends) {
	case 1:
		to = "(" + ends[0] + " + interval '1 microsecond')"
	case 2:
		to = "(least(" + ends[0] + ", " + ends[1] + ") + interval '1 microsecond')"
	}
	rows, err := p.pool.Query(ctx, `
		select x.ts, s.owner_kind, mt.name, s.instance, x.value, s.provenance, `+sourceRendered("s")+`
		from `+ownerMetricSeriesSQL("$4", "$1::uuid", "", true)+` s
		join metric_type_in_effect() mt on mt.id = s.metric_type_id
		cross join lateral (
			`+metricReadSQL("s.id", "greatest("+from+", s.valid_from)", "least("+to+", s.valid_to)", "$5")+`
			union all
			select d.ts, d.value, null, null, null, d.id, false from metric_declared d where d.series_id = s.id and d.ts >= `+from+` and d.ts < `+to+`) x
		where s.owner_id = $1::uuid and s.owner_kind = $4 and mt.name = $2
		order by x.ts desc, s.id desc, `+metricLineageOrder("x", true)+`
		limit $3 offset `+skip, args...)
	if err != nil {
		return nil, fmt.Errorf("storage: list metric series %s/%s: %w", ownerRef, key, err)
	}
	defer rows.Close()
	var out []MetricSample
	for rows.Next() {
		var dp MetricSample
		if err := rows.Scan(&dp.TS, &dp.OwnerKind, &dp.Key, &dp.Instance, &dp.Value, &dp.Provenance, &dp.Source); err != nil {
			return nil, fmt.Errorf("storage: scan metric series: %w", err)
		}
		out = append(out, dp)
	}
	return out, rows.Err()
}

// metricSeriesKey names a sample's series within one batch: its owner, key,
// instance and source, the observer metric_series_key holds apart (ADR-2877;
// the batch's writer fixes the provenance, and its collector and managing component are
// the batch's). Two endpoints observing one component's own value (the empty
// instance, #2885) are two series, so they land in the one statement.
func metricSeriesKey(ev MetricSampleWrite, arc string) string {
	return ev.OwnerKind + "\x00" + arc + "\x00" + ev.Namespace + "\x00" + ev.Key + "\x00" + ev.Instance + "\x00" + ev.Source
}

// judgedBare reports whether the rules addressing the sample's key by its
// bare name judge it: a bare sample, or one flagged BareInEffect (#1457).
func (w MetricSampleWrite) judgedBare() bool { return w.Namespace == "" || w.BareInEffect }

// sampleTime is a sample's time as the marking compares it: its own, or now
// for one a write stamps itself.
func sampleTime(ts time.Time) time.Time {
	if ts.IsZero() {
		return time.Now().UTC()
	}
	return ts
}
