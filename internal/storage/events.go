package storage

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/tail"
	"github.com/hyperscaleav/omniglass/internal/valueorigin"
)

// EventWrite is one occurrence to persist. It shares the owner-arc shape of a
// sample (OwnerKind picks the arc column, OwnerID is the fleet address). Key is
// the event_type name. Origin is how the occurrence arrived (caught/caused/derived/
// scheduled); empty defaults to caught (the natively-published path). Message is the
// occurrence's human-readable line; Attributes carries its structured payload (json),
// nil when absent. It is NOT a log line: raw log text lands on the log_line lane
// instead (ADR-0066), and only a derivation rule turns one into an event.
type EventWrite struct {
	OwnerKind string
	OwnerID   string
	// Namespace is read as MetricSampleWrite.Namespace; an event has no rule
	// judging it at write, so only the row it lands on differs.
	Namespace  string
	Key        string
	Instance   string
	Origin     string
	Message    string
	Attributes []byte
	Source     string
	TS         time.Time
	// Record is set on a row a service keeps under one of its records
	// (#3820, KeptRecord); nil on every other row.
	Record *KeptRecord
}

// Event is a stored occurrence row (read side).
type Event struct {
	ID        int64
	TS        time.Time
	OwnerKind string
	// Owner is the owning row's NAME, populated by the system-scoped read
	// (#793), where one list mixes owners; the single-owner reads leave it
	// empty because the caller already knows.
	Owner       string
	Key         string
	EventTypeID string
	Instance    string
	Origin      string
	Message     string
	Attributes  []byte
	Provenance  string
	Source      string
	// DerivedByRule names the event rule that derived the occurrence (#949),
	// by the name it had when the event was written, as the row keeps it in
	// source_rule: a historical record that a rename (#977) does not
	// rewrite, and that outlives the rule; "" for an occurrence no rule
	// derived. AlarmID is the alarm a rule's fire event
	// opened or its clear event resolved, nil for most events.
	DerivedByRule string
	// DerivedByRuleID is the deriving rule's uuid while the rule exists; nil
	// once it is deleted (the name above stays), and for any other event.
	DerivedByRuleID *string
	AlarmID         *string
	// UpstreamID is the managing component the occurrence came through (#3739), its
	// component uuid; "" for one the owner reported itself. Set by the view read.
	UpstreamID string
	// OwnerID is the owning row's uuid, populated beside Owner by the
	// system-scoped read, where names repeat across one list's owners.
	OwnerID string
	// ValueOrigin is where the occurrence came from (#2864): the rule that
	// derived it, the command that caused it, or the driver poll or listener
	// and managing component that caught it. Origin above is how it arrived.
	ValueOrigin valueorigin.Origin
}

// eventLineageCols reads an event's rule and alarm, the trailing columns
// both event reads scan into Event.DerivedByRule and Event.AlarmID.
const eventLineageCols = `case when event.origin = 'derived' then event.source_rule end, event.derived_by_rule_id::text, event.alarm_id::text`

// InsertEvents writes observed occurrence rows in one transaction, for w: a
// outpost's lane (OutpostWriter) or the push lane (PushWriter). Each row sets
// exactly its owner arc column (the CHECK enforces the rest) and provenance
// observed. Callers apply reject-not-project (collection.Catalog) before
// calling; this is the durable write, refusing the whole batch when an event
// type's writer class does not admit w (ADR-0161: collection-failed is the
// outpost's alone). Mirrors InsertMetricSamples.
func (p *PG) InsertEvents(ctx context.Context, w KeyWriter, evs []EventWrite) error {
	if len(evs) == 0 {
		return nil
	}
	return p.sampleWrite(ctx, "insert events", func(ctx context.Context, tx pgx.Tx) error { return p.writeEvents(ctx, tx, w, evs) })
}

// eventSet is one writer's events in a multi-set write (metricSet).
type eventSet struct {
	w   KeyWriter
	evs []EventWrite
}

// writeEvents is the caught-occurrence write path for one writer, in the
// caller's transaction (writeEventSets).
func (p *PG) writeEvents(ctx context.Context, tx pgx.Tx, w KeyWriter, evs []EventWrite) error {
	return p.writeEventSets(ctx, tx, []eventSet{{w: w, evs: evs}})
}

// writeEventSets is the caught-occurrence write path, in the caller's
// transaction: InsertEvents' own, or an ingest batch's (LandBatch), each set
// held to its event types' writer class under its own writer before anything
// lands, every set sharing one row identity. The rows land in one statement,
// in their order, however many owners and groups carry them (#1582).
func (p *PG) writeEventSets(ctx context.Context, tx pgx.Tx, sets []eventSet) error {
	w, err := sharedWriter(writeEvent, sets, func(s eventSet) KeyWriter { return s.w })
	if err != nil {
		return err
	}
	// The arc points at the primary key, so each owner reference resolves to a
	// uuid before it is stored, and before the writer check holds the row to
	// it.
	var evs []EventWrite
	var arcs []string
	for _, set := range sets {
		setEvs := cleanEventWrites(set.evs)
		rows := make([]keyedWrite, len(setEvs))
		for i, ev := range setEvs {
			if _, err := ownerColumn(ev.OwnerKind); err != nil {
				return fmt.Errorf("storage: event %s/%s: %w", ev.OwnerID, ev.Key, err)
			}
			arc, err := p.ownerArcValue(ctx, tx, ev.OwnerKind, ev.OwnerID)
			if err != nil {
				return err
			}
			arcs = append(arcs, arc)
			rows[i] = keyedWrite{namespace: ev.Namespace, key: ev.Key, instance: ev.Instance, ownerKind: ev.OwnerKind, owner: arc}
		}
		if err := admitWrites(ctx, tx, writeEvent, set.w, rows); err != nil {
			return err
		}
		evs = append(evs, setEvs...)
	}
	if len(evs) == 0 {
		return nil
	}
	if err := noteKeptRecords(ctx, tx, keptRecordsOf(evs, arcs, func(e EventWrite) (*KeptRecord, string) { return e.Record, e.Instance })); err != nil {
		return err
	}
	clock := sampleClock{q: tx}
	ts := make([]time.Time, len(evs))
	kinds := make([]string, len(evs))
	keys := make([]string, len(evs))
	instances := make([]string, len(evs))
	origins := make([]string, len(evs))
	messages := make([]string, len(evs))
	// attributes is jsonb: the raw JSON travels as text (nil stays SQL NULL)
	// so pgx does not encode a []byte as bytea, and text that is no JSON
	// fails the statement as a data exception (IsRefusedWrite).
	attrs := make([]*string, len(evs))
	sources := make([]string, len(evs))
	namespaces := make([]string, len(evs))
	for i, ev := range evs {
		at := ev.TS
		if at.IsZero() {
			at = time.Now().UTC()
		}
		if ts[i], err = clock.cap(ctx, ev.Key, at, ev.Record != nil); err != nil {
			return err
		}
		if len(ev.Attributes) > 0 {
			a := string(ev.Attributes)
			attrs[i] = &a
		}
		origins[i] = ev.Origin
		if origins[i] == "" {
			origins[i] = "caught"
		}
		kinds[i], keys[i], instances[i], messages[i], sources[i], namespaces[i] = ev.OwnerKind, ev.Key, ev.Instance, ev.Message, ev.Source, ev.Namespace
	}
	// Each row's id is drawn in its own CTE row beside its ordinal and the
	// insert writes that id, so the ids come back paired with the batch's
	// order by construction, not by trusting the sequence to follow the
	// insert's row order.
	rows, err := tx.Query(ctx, `with u as (
			select * from unnest($1::timestamptz[], $2::text[], $3::text[], $4::text[], $5::text[], $6::text[], $7::text[], $8::text[], $9::text[], $11::text[])
				with ordinality as u(ts, kind, owner, key, instance, origin, message, attrs, source, ns, ord)
		), a as (
			select u.ord, nextval(pg_get_serial_sequence('event', 'id')) as id from u
		), ins as (
			insert into event (id, ts, owner_kind, component_id, system_id, location_id, outpost_id, event_type_id, instance, origin, message, attributes, provenance, source, upstream_component_id)
			overriding system value
			select a.id, u.ts, u.kind,
				case when u.kind = 'component' then u.owner::uuid end,
				case when u.kind = 'system' then u.owner::uuid end,
				case when u.kind = 'location' then u.owner::uuid end,
				case when u.kind = 'outpost' then u.owner::uuid end,
				coalesce(et.id, qt.id), u.instance, u.origin, u.message, u.attrs::jsonb, 'observed', u.source, $10::uuid
			from u
			join a on a.ord = u.ord
			left join event_type_in_effect() et on et.name = u.key and u.ns = ''
			left join event_type qt on qt.namespace = u.ns and qt.name = u.key and u.ns <> ''
			returning id
		)
		select a.id from a join ins on ins.id = a.id order by a.ord`,
		ts, kinds, arcs, keys, instances, origins, messages, attrs, sources, w.managedBy(), namespaces)
	var ids []int64
	if err == nil {
		ids, err = pgx.CollectRows(rows, pgx.RowTo[int64])
	}
	if err != nil {
		named := make([]string, 0, len(evs))
		for _, ev := range evs {
			named = append(named, ev.OwnerID+"/"+ev.Key)
		}
		return fmt.Errorf("storage: insert events %s: %w", strings.Join(named, ", "), err)
	}
	if len(ids) != len(evs) {
		return fmt.Errorf("storage: insert events: %d rows landed for a batch of %d", len(ids), len(evs))
	}
	for i, id := range ids {
		var attributes []byte
		if attrs[i] != nil {
			attributes = []byte(*attrs[i])
		}
		landedRows(ctx, tail.Row{Lane: tail.LaneEvent, OwnerKind: kinds[i], OwnerID: arcs[i], Key: keys[i], Instance: instances[i],
			TS: ts[i], ID: id, Origin: origins[i], Message: messages[i], Attributes: attributes, UpstreamID: managedByID(w)})
	}
	return nil
}

// EventFilter narrows an event read (#2437): by the event_type name, the
// rendered source, and a case-insensitive substring of the message. Empty fields
// filter nothing.
type EventFilter struct {
	Key    string
	Source string
	Text   string
}

// where renders the filter as SQL conditions over the event table, appending its
// arguments after args (the query's own).
func (f EventFilter) where(args []any) (string, []any) {
	cond := ""
	if f.Key != "" {
		args = append(args, f.Key)
		cond += fmt.Sprintf(" and event.event_type_id = (select et.id from "+catalogRows("event_type", "")+" et where et.name = $%d)", len(args))
	}
	if f.Source != "" {
		args = append(args, f.Source)
		cond += fmt.Sprintf(" and (%s) = $%d", sourceRendered("event"), len(args))
	}
	if f.Text != "" {
		args = append(args, f.Text)
		cond += fmt.Sprintf(" and strpos(lower(event.message), lower($%d)) > 0", len(args))
	}
	return cond, args
}

// ListComponentEvents returns a component's recent occurrences, newest first,
// bounded by window and limit. The window is counted back from the DATABASE's
// clock (tsSince, #719); a zero window is every occurrence there is. Read helper for the component event log panel.
// componentRef is resolved once (name or uuid, ADR-0062); an unknown
// component folds into the same nil-no-error empty result the old inline
// subquery's silent no-match gave (see ListComponentLogs).
func (p *PG) ListComponentEvents(ctx context.Context, componentRef string, rng HistoryRange, limit int, filter EventFilter) ([]Event, error) {
	c, err := scopedByName(ctx, p.pool, componentConfig, componentRef)
	if errors.Is(err, ErrComponentNotFound) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	bound, args := rng.predicate("ts", c.ID, limit)
	fcond, args := filter.where(args)
	rows, err := p.pool.Query(ctx, fmt.Sprintf(`
		select id, ts, owner_kind,
			(select et.name from event_type et where et.id = event.event_type_id), event.event_type_id, instance, origin, message, attributes, provenance, `+sourceRendered("event")+`,
			`+eventLineageCols+`
		from `+componentEventsSQL("= $1::uuid")+` event
		where %s%s
		order by ts desc
		limit $2`, bound, fcond), args...)
	if err != nil {
		return nil, fmt.Errorf("storage: list events %s: %w", componentRef, err)
	}
	defer rows.Close()

	var out []Event
	for rows.Next() {
		var e Event
		var rule *string
		if err := rows.Scan(&e.ID, &e.TS, &e.OwnerKind, &e.Key, &e.EventTypeID, &e.Instance, &e.Origin, &e.Message, &e.Attributes, &e.Provenance, &e.Source,
			&rule, &e.DerivedByRuleID, &e.AlarmID); err != nil {
			return nil, fmt.Errorf("storage: scan event %s: %w", componentRef, err)
		}
		if rule != nil {
			e.DerivedByRule = *rule
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: iterate events %s: %w", componentRef, err)
	}
	rows.Close()
	return out, p.fillEventOrigins(ctx, "component", c.ID, out)
}

// ListSystemEvents returns the system's own events AND its members', one list
// newest first (#793): the workspace's Events tab. The caller resolves the
// system in scope first (the non-disclosing-404 pattern every lane read
// shares); membership is the membership_relationship join, so a component shared with
// another system appears in both systems' lists, which is what sharing means.
// compRead, the caller's component:read set, decides which members' events it
// names (#3040, the rule the system's members, health and alarms follow): it is
// injected into the query, so an event on a member the caller cannot read is
// never fetched. The system's own events need no second check. A member's
// events are read as the member reads them (componentEventsSQL, #3820): a
// service member's own, never what it keeps under a record, and a member's
// record events through its relationships, held to the reader's scope of that
// member.
func (p *PG) ListSystemEvents(ctx context.Context, systemID string, rng HistoryRange, limit int, filter EventFilter, compRead scope.Set) ([]Event, error) {
	if err := checkScopeWiring(compRead, "component"); err != nil {
		return nil, err
	}
	bound, args := rng.predicate("ts", systemID, limit)
	fcond, args := filter.where(args)
	f := newReadFilter(componentTable, compRead, len(args)+1)
	args = append(args, f.Args...)
	rows, err := p.pool.Query(ctx, f.With+fmt.Sprintf(`
		select event.id, ts, owner_kind,
			coalesce(
				(select s.name from system s where s.id = event.system_id),
				(select c.name from component c where c.id = event.component_id), ''),
			coalesce(event.system_id, event.component_id)::text,
			(select et.name from event_type et where et.id = event.event_type_id), event.event_type_id,
			instance, origin, message, attributes, provenance, `+sourceRendered("event")+`, `+eventLineageCols+`
		from (select `+eventCols+` from event where system_id = $1::uuid
			union all
			select * from `+componentEventsSQL(systemMembersSQL)+` m) event
		where (event.system_id = $1::uuid or %s)
		  and %s%s
		order by ts desc
		limit $2`, f.Pred("event.component_id"), bound, fcond), args...)
	if err != nil {
		return nil, fmt.Errorf("storage: list system events %s: %w", systemID, err)
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var e Event
		var key, typeID, rule *string
		var ownerID *string
		if err := rows.Scan(&e.ID, &e.TS, &e.OwnerKind, &e.Owner, &ownerID, &key, &typeID, &e.Instance, &e.Origin, &e.Message, &e.Attributes, &e.Provenance, &e.Source,
			&rule, &e.DerivedByRuleID, &e.AlarmID); err != nil {
			return nil, fmt.Errorf("storage: scan system event: %w", err)
		}
		if key != nil {
			e.Key = *key
		}
		if typeID != nil {
			e.EventTypeID = *typeID
		}
		if rule != nil {
			e.DerivedByRule = *rule
		}
		if ownerID != nil {
			e.OwnerID = *ownerID
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	return out, p.fillEventOrigins(ctx, "system", systemID, out)
}
