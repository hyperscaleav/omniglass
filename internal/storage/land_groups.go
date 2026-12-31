package storage

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/internal/delivery"
	"github.com/jackc/pgx/v5"
)

// IngestGroup is one task's share of an ingest batch (#1582): the rows one
// tick of an outpost collected for one task, under the writer the task resolves
// to (OutpostWriter, its Outpost set). A batch carries many, and lands them all in
// one transaction; a group a row of which is refused (IsRefusedWrite) is
// dropped on its own, its siblings land.
type IngestGroup struct {
	// TaskID is the task the group's rows were collected for, reported back
	// on a refusal so the caller can name it.
	TaskID     string
	Writer     KeyWriter
	Metrics    []MetricSampleWrite
	Properties []PropertySampleWrite
	Events     []EventWrite
	LogLines   []LogLineWrite
	Fanned     *FannedRows
	Unmatched  []UnmatchedRecordWrite
	Records    []ServiceRecordWrite
	// SeenEndpoint is the endpoint that delivered the group's task, stamped
	// seen (endpoint_live) in the batch's transaction unless the group is
	// refused (#933, #1928). Empty stamps nothing.
	SeenEndpoint string
	// TableRead is a complete read of the table the group's task reads
	// (#2886): which rows it saw, recorded in the batch's transaction unless
	// the group is refused, so a row instance is live while its table's
	// latest complete read saw it, and missing once one lacks it (#2887).
	// Nil records no read; a group with none that carries its task's
	// collection-failed is a read that did not complete, which marks the
	// task's table stale and changes none of its rows.
	TableRead *TableReadWrite
	// RecordRead is a complete read of the list of records the group's task
	// reads from its service (#3633): every record it listed. The landing
	// marks each record of the service on that key that the read left out as
	// missing. Nil when the task lists none or its read was not complete.
	RecordRead *RecordReadWrite
	// CommandsRun is the ids of the commands the outpost had run before it
	// took the group's reading (#4335), which say a command it names was run
	// first. Empty from an outpost that sends none.
	CommandsRun []int64
}

// TableReadWrite is one complete table read: the instance of every row it
// saw, none for an empty table. Its time is its arrival, the batch
// transaction's clock, since an outpost's clock may run ahead or step back
// and the outpost lane lands each publisher's batches in order.
type TableReadWrite struct {
	Instances []string
	// ReadAt is when the outpost took the read, by its own clock, zero when it
	// did not say. It is shown, never used to order reads (#4242).
	ReadAt time.Time
	// Refused is how many new rows the read named past the instance cap
	// (MaxInstancesPerKey, #2887), left out of Instances; the landing sets
	// it (capTableReads).
	Refused int
	// RefusedDigest names those rows (refusedDigest), so the cap's fault is
	// told when they change.
	RefusedDigest string
}

// GroupRefusal is one group a batch dropped: its position in
// IngestBatch.Groups, its task, and the refusal (IsRefusedWrite holds).
type GroupRefusal struct {
	Index  int
	TaskID string
	Err    error
}

// LandResult is what LandBatch did with a batch. Landed is false, with
// nothing written, when the batch id already landed (a redelivery). Refused
// is every group the batch dropped for a refusal, in their order; the rest of
// the batch, and its receipt, landed.
type LandResult struct {
	Landed  bool
	Refused []GroupRefusal
	// Outcome is the batch's items by kind and outcome (#1641): the
	// caller's IngestBatch.Tally plus what the committed pass stored,
	// coalesced and refused. Empty when nothing landed.
	Outcome delivery.Tally
}

// landGroup is one group as landBatch walks it. whole marks the batch's
// top-level rows (IngestBatch.Writer and its lanes): a refusal there fails
// the batch, as it always has, rather than dropping a group. index is the
// group's position in IngestBatch.Groups, -1 for the top level.
type landGroup struct {
	IngestGroup
	index int
	whole bool
	// capRefused is the rows the instance cap left out of the group
	// (capTableReads), each refused at its instance.
	capRefused delivery.Tally
}

// groups is the batch as the groups it lands: its top-level rows first, when
// it carries any, then each of Groups in its order.
func (b IngestBatch) groups() []landGroup {
	out := make([]landGroup, 0, len(b.Groups)+1)
	top := IngestGroup{Writer: b.Writer, Metrics: b.Metrics, Properties: b.Properties, Events: b.Events,
		LogLines: b.LogLines, Fanned: b.Fanned, Unmatched: b.Unmatched, Records: b.Records}
	if top.carries() {
		out = append(out, landGroup{IngestGroup: top, index: -1, whole: true})
	}
	for i, g := range b.Groups {
		out = append(out, landGroup{IngestGroup: g, index: i})
	}
	return out
}

// carries reports whether the group has any row to land.
func (g IngestGroup) carries() bool {
	f := g.Fanned != nil && (len(g.Fanned.Metrics)+len(g.Fanned.Properties)+len(g.Fanned.Events)+len(g.Fanned.LogLines) > 0)
	return f || len(g.Metrics)+len(g.Properties)+len(g.Events)+len(g.LogLines)+len(g.Unmatched)+len(g.Records) > 0
}

// allMetrics is every metric sample the batch carries, its groups' and
// fanned rows' and its outpost-self report's included: the days a partition
// miss has to make.
func (b IngestBatch) allMetrics() []MetricSampleWrite {
	var out []MetricSampleWrite
	if b.OutpostSelf != nil {
		out = append(out, b.OutpostSelf.writes("")...)
	}
	for _, g := range b.groups() {
		out = append(out, g.Metrics...)
		if g.Fanned != nil {
			out = append(out, g.Fanned.Metrics...)
		}
	}
	return out
}

// ownerRefs is every owner reference a group's rows name, as kind and
// reference.
func (g IngestGroup) ownerRefs() [][2]string {
	var out [][2]string
	add := func(kind, ref string) { out = append(out, [2]string{kind, ref}) }
	for _, r := range g.Metrics {
		add(r.OwnerKind, r.OwnerID)
	}
	for _, r := range g.Properties {
		add(r.OwnerKind, r.OwnerID)
	}
	for _, r := range g.Events {
		add(r.OwnerKind, r.OwnerID)
	}
	for _, l := range g.LogLines {
		add(l.OwnerKind, l.OwnerID)
	}
	if f := g.Fanned; f != nil {
		for _, r := range f.keyed() {
			add(r.ownerKind, r.owner)
		}
	}
	return out
}

// preloadArcs resolves, in one statement, the primary key of every owner the
// batch names by id (and every outpost it names by name) that the batch has not
// resolved yet, so a tick of many groups, each on its own component, costs
// one read for its owners however many groups it carries (#1582). An owner
// the read does not find is left to ownerArcValue, which names the miss.
// selfOutpost is the outpost whose self-report the batch carries (#1625), "" for
// none: the same read resolves its platform component (outpostSelfArc).
func (p *PG) preloadArcs(ctx context.Context, bt *batchTx, groups []landGroup, outpostLogs []OutpostLogWrite, selfOutpost string) error {
	ids := map[string][]string{}
	var outpostNames, selfOutposts []string
	if _, ok := bt.arcs[outpostSelfArc(selfOutpost)]; selfOutpost != "" && !ok {
		if IsServerToken(selfOutpost) {
			// The server's collection has no outpost row: its figures land
			// on this server's platform component (#3513).
			if id := p.serverComponentID(); id != "" {
				bt.arcs[outpostSelfArc(selfOutpost)] = id
			}
		} else {
			selfOutposts = append(selfOutposts, selfOutpost)
		}
	}
	seen := map[string]bool{}
	want := func(kind, ref string) {
		k := kind + "\x00" + ref
		if ref == "" || seen[k] {
			return
		}
		seen[k] = true
		if _, ok := bt.arcs[k]; ok {
			return
		}
		switch {
		case isUUID(ref) && (kind == "component" || kind == "system" || kind == "location" || kind == "outpost"):
			ids[kind] = append(ids[kind], ref)
		case kind == "outpost":
			outpostNames = append(outpostNames, ref)
		}
	}
	for _, g := range groups {
		for _, r := range g.ownerRefs() {
			want(r[0], r[1])
		}
	}
	for _, l := range outpostLogs {
		want("outpost", l.Outpost)
	}
	if len(ids)+len(outpostNames)+len(selfOutposts) == 0 {
		return nil
	}
	rows, err := bt.Query(ctx, `select 'component', id::text, id::text from component where id = any($1::uuid[])
		union all select 'system', id::text, id::text from system where id = any($2::uuid[])
		union all select 'location', id::text, id::text from location where id = any($3::uuid[])
		union all select 'outpost', user_id::text, user_id::text from outpost where user_id = any($4::uuid[])
		union all select 'outpost', name, user_id::text from outpost where name = any($5::text[])
		union all select 'platform', name, platform_component_id::text from outpost
			where name = any($6::text[]) and platform_component_id is not null`,
		ids["component"], ids["system"], ids["location"], ids["outpost"], outpostNames, selfOutposts)
	if err != nil {
		return fmt.Errorf("storage: land batch: resolve owners: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var kind, ref, arc string
		if err := rows.Scan(&kind, &ref, &arc); err != nil {
			return fmt.Errorf("storage: land batch: resolve owners: %w", err)
		}
		bt.arcs[kind+"\x00"+ref] = arc
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("storage: land batch: resolve owners: %w", err)
	}
	return nil
}

// fanGroups is the fence on what services report about others, read once for
// the whole batch however many groups and services it carries. The ingest
// worked out where each record goes before this transaction began, so it is
// read again here: every relationship that placed a row must still be live on
// its service and lead from the record the row names to that row's owner (read
// by its id), and no record
// held as unmatched may have a live relationship now. Anything else is stale,
// not refused (ErrFanoutStale): refusing would drop the service's own rows and
// every other owner's, and keeping a placed record as unmatched would lose its
// value. The batch fails for now, writing nothing, and its redelivery works
// out its records afresh. What each service manages is held on a copy of the
// group's fan-out writer (the caller's rows are untouched), and each owner's
// arc is known without a read of its own (a live relationship's end exists, by
// its foreign key).
func fanGroups(ctx context.Context, bt *batchTx, groups []landGroup) error {
	var ids []string
	for _, g := range groups {
		if g.Fanned != nil {
			ids = append(ids, g.Fanned.Relationships...)
		}
	}
	type route struct {
		upstream, owner string
		record          IdentityKey
	}
	live := make(map[string]route, len(ids))
	if len(ids) > 0 {
		rows, err := bt.Query(ctx, `select r.id::text, r.upstream_component_id::text,
				case when downstream_system_id is not null then 'system' else 'component' end,
				coalesce(downstream_component_id, downstream_system_id)::text,
				coalesce(t.name, ''), r.value
			from `+recordRows+` r left join property_type t on t.id = r.key_id
			where r.id = any($1::uuid[]) and r.ended_at is null`, ids)
		if err != nil {
			return fmt.Errorf("storage: read the batch's relationships: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var id, kind, owner string
			var r route
			if err := rows.Scan(&id, &r.upstream, &kind, &owner, &r.record.Key, &r.record.Value); err != nil {
				return fmt.Errorf("storage: read the batch's relationships: %w", err)
			}
			r.owner = fanEvalKey(kind, owner)
			live[id] = r
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("storage: read the batch's relationships: %w", err)
		}
	}
	for i, g := range groups {
		if g.Fanned == nil {
			continue
		}
		f := *g.Fanned
		type placed struct {
			owner  string
			record IdentityKey
		}
		owners, about := make(map[string]bool, len(f.Relationships)), make(map[placed]bool, len(f.Relationships))
		for _, id := range f.Relationships {
			r, ok := live[id]
			if !ok || r.upstream != f.Writer.Component {
				return fmt.Errorf("%w: relationship %s", ErrFanoutStale, id)
			}
			owners[r.owner], about[placed{r.owner, r.record}] = true, true
		}
		f.Writer.fanOwners = owners
		// A row is about what its own record's link names, or about no more
		// than the record: that one's row was read by its service
		// (ResolveRecordOwners, placeRecords), and that it is still unplaced
		// is unmatchedStillUnplaced's.
		for _, r := range f.subjects() {
			own := fanEvalKey(r.kind, r.id)
			switch {
			case r.record == nil:
				return fmt.Errorf("%w: a row on %s/%s names no record", ErrFanoutStale, r.kind, r.id)
			case r.kind == ownerRecord && r.id == r.record.ID:
				owners[own] = true
			case !about[placed{own, r.record.IdentityKey}]:
				return fmt.Errorf("%w: %s/%s", ErrFanoutStale, r.kind, r.id)
			}
		}
		for _, l := range f.LogLines {
			if l.UpstreamID != f.Writer.Component {
				return fmt.Errorf("%w: log line on component/%s", ErrFanoutStale, l.OwnerID)
			}
		}
		for k := range owners {
			bt.arcs[k] = k[strings.IndexByte(k, 0)+1:]
		}
		groups[i].Fanned = &f
	}
	return unmatchedStillUnplaced(ctx, bt, groups)
}

// unmatchedStillUnplaced is the other half of the fence: a relationship made
// after the batch was resolved places a record the batch would keep as
// unmatched, and the batch is resolved again instead (ErrFanoutStale).
func unmatchedStillUnplaced(ctx context.Context, bt *batchTx, groups []landGroup) error {
	var on, keys, values []string
	for _, g := range groups {
		for _, u := range g.Unmatched {
			on, keys, values = append(on, u.ManagedByID), append(keys, u.Key), append(values, u.Value)
		}
	}
	if len(on) == 0 {
		return nil
	}
	var placed bool
	if err := bt.QueryRow(ctx, `select exists (select 1 from unnest($1::uuid[], $2::text[], $3::text[]) as u(service, key, value)
		join property_type_in_effect() t on t.name = u.key
		join `+recordRows+` r on r.upstream_component_id = u.service and r.key_id = t.id
			and r.value = u.value and r.ended_at is null)`, on, keys, values).Scan(&placed); err != nil {
		return fmt.Errorf("storage: read the unmatched records' relationships: %w", err)
	}
	if placed {
		return fmt.Errorf("%w: an unmatched record has a relationship now", ErrFanoutStale)
	}
	return nil
}

// primeKeyWriters reads the writer class of every key the batch's groups
// carry, own rows and fanned ones, in one statement per lane, into the
// batch's memo (batchTx.writers), so admitGroup and the lanes answer from it:
// a tick whose groups each bring keys of their own (many drivers, each its own
// metric and property names) costs what a tick of one group does (#1582).
func primeKeyWriters(ctx context.Context, bt *batchTx, groups []landGroup) error {
	var metrics, props []keyedWrite
	for _, g := range groups {
		sets := []IngestGroup{g.IngestGroup}
		if f := g.Fanned; f != nil {
			sets = append(sets, IngestGroup{Metrics: f.Metrics, Properties: f.Properties})
		}
		for _, s := range sets {
			metrics = append(metrics, metricKeyed(s.Metrics)...)
			props = append(props, propertyKeyed(s.Properties)...)
		}
	}
	for _, l := range []struct {
		lane writeLane
		keys []keyedWrite
	}{{writeMetric, metrics}, {writeProperty, props}} {
		if len(l.keys) == 0 {
			continue
		}
		if _, err := keyWriters(ctx, bt, l.lane, l.keys); err != nil {
			return err
		}
	}
	return nil
}

// admitGroup holds every row of one group to its writer before anything of
// the batch lands: each owner resolved, each key's writer class and each
// outpost's binding checked (admitWrites), each log line on a component. The
// lanes check them again as they write, from the batch's memos, at no cost; a
// refusal here drops the group before its rows could fail its siblings'.
func (p *PG) admitGroup(ctx context.Context, tx pgx.Tx, g landGroup) error {
	type lane struct {
		lane writeLane
		what string
		w    KeyWriter
		rows []keyedWrite
	}
	lanes := []lane{
		{writeProperty, "property sample", g.Writer, propertyKeyed(g.Properties)},
		{writeMetric, "sample", g.Writer, metricKeyed(g.Metrics)},
		{writeEvent, "event", g.Writer, eventKeyed(g.Events)},
	}
	if f := g.Fanned; f != nil {
		lanes = append(lanes,
			lane{writeProperty, "property sample", f.Writer, propertyKeyed(f.Properties)},
			lane{writeMetric, "sample", f.Writer, metricKeyed(f.Metrics)},
			lane{writeEvent, "event", f.Writer, eventKeyed(f.Events)})
	}
	for _, l := range lanes {
		if len(l.rows) == 0 {
			continue
		}
		for i, r := range l.rows {
			if _, err := ownerColumn(r.ownerKind); err != nil {
				return fmt.Errorf("storage: %s %s/%s: %w", l.what, r.owner, r.key, err)
			}
			arc, err := p.ownerArcValue(ctx, tx, r.ownerKind, r.owner)
			if err != nil {
				return fmt.Errorf("storage: %s %s/%s: %w", l.what, r.owner, r.key, err)
			}
			l.rows[i].owner = arc
		}
		if err := admitWrites(ctx, tx, l.lane, l.w, l.rows); err != nil {
			return err
		}
	}
	var fannedLines []LogLineWrite
	if g.Fanned != nil {
		fannedLines = g.Fanned.LogLines
	}
	for _, ln := range slices.Concat(g.LogLines, fannedLines) {
		if err := logLineOwner(ln); err != nil {
			return err
		}
		if _, err := p.ownerArcValue(ctx, tx, ln.OwnerKind, ln.OwnerID); err != nil {
			return fmt.Errorf("storage: log line %s: %w", ln.OwnerID, err)
		}
	}
	return nil
}

// propertyKeyed is property rows as the writer check reads them, their text
// cleaned as the lane cleans it.
func propertyKeyed(evs []PropertySampleWrite) []keyedWrite {
	out := make([]keyedWrite, 0, len(evs))
	for _, ev := range cleanPropertyWrites(evs) {
		out = append(out, keyedWrite{namespace: ev.Namespace, key: ev.Key, instance: ev.Instance, ownerKind: ev.OwnerKind, owner: ev.OwnerID})
	}
	return out
}

// metricKeyed is metric rows as the writer check reads them.
func metricKeyed(evs []MetricSampleWrite) []keyedWrite {
	out := make([]keyedWrite, 0, len(evs))
	for _, ev := range cleanMetricWrites(evs) {
		out = append(out, keyedWrite{namespace: ev.Namespace, key: ev.Key, instance: ev.Instance, ownerKind: ev.OwnerKind, owner: ev.OwnerID})
	}
	return out
}

// eventKeyed is event rows as the writer check reads them.
func eventKeyed(evs []EventWrite) []keyedWrite {
	out := make([]keyedWrite, 0, len(evs))
	for _, ev := range cleanEventWrites(evs) {
		out = append(out, keyedWrite{namespace: ev.Namespace, key: ev.Key, instance: ev.Instance, ownerKind: ev.OwnerKind, owner: ev.OwnerID})
	}
	return out
}

// byWriteIdentity splits sets by the row identity their writers stamp
// (writeIdentity), in the order each identity first appears: each part is
// one lane writer call. Pure.
func byWriteIdentity[S any](sets []S, writer func(S) KeyWriter) [][]S {
	at := map[string]int{}
	var out [][]S
	for _, s := range sets {
		id := writer(s).writeIdentity()
		i, ok := at[id]
		if !ok {
			i = len(out)
			at[id] = i
			out = append(out, nil)
		}
		out[i] = append(out[i], s)
	}
	return out
}

// mergeUnmatched folds rows naming one record (service, key and value) into
// one, in the order each first appears: counts summed, the first and last
// heard the earliest and latest, the carried keys their union. One upsert
// cannot touch a row twice, and a tick's groups can each hear the same
// unmatched record. Pure.
func mergeUnmatched(us []UnmatchedRecordWrite) []UnmatchedRecordWrite {
	at := map[[3]string]int{}
	out := make([]UnmatchedRecordWrite, 0, len(us))
	for _, u := range us {
		k := [3]string{u.ManagedByID, u.Key, u.Value}
		i, ok := at[k]
		if !ok {
			at[k] = len(out)
			u.Keys = slices.Clone(u.Keys)
			out = append(out, u)
			continue
		}
		m := &out[i]
		m.Count += u.Count
		m.FirstAt = earliest(m.FirstAt, u.FirstAt)
		if u.LastAt.After(m.LastAt) {
			m.LastAt = u.LastAt
		}
		for _, key := range u.Keys {
			if !slices.Contains(m.Keys, key) {
				m.Keys = append(m.Keys, key)
			}
		}
	}
	return out
}

// earliest is the earlier of a and b, a zero time standing for neither.
func earliest(a, b time.Time) time.Time {
	if a.IsZero() || (!b.IsZero() && b.Before(a)) {
		return b
	}
	return a
}
