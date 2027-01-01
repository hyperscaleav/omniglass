package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/jackc/pgx/v5"
)

// A table row's lifecycle (#2887, ADR-2877 point 4). recordTableReads keeps
// a row live while its table's latest complete read saw it and missing since
// the first complete read without it; this file ends rows. A row ends when
// its table's expiry passes after it was last observed (a missing row only:
// a live one was observed by the latest read), when its driver stops
// reading the table, or when an operator ends it early (EndInstance). A row
// that returns is live again (recordTableReads clears the end), its series
// the one it had.
//
// Expiry is a periodic sweep (EndTableInstances), never an evaluation on
// read: an end is a transition later work acts on (an alarm on the instance
// clears with the end's reason, #2888; retention drops an ended row's
// series), and an evaluation on read would leave nothing to act on. The
// sweep stamps the expiry's own instant, so the record is exact whenever
// the sweep runs; between that instant and the sweep (a minute at most,
// tableInstanceSweepEvery in internal/bus) the row still reads missing.

// The end reasons a table_instance row carries (its end_reason check).
const (
	EndReasonExpired   = "expired"
	EndReasonOperator  = "operator"
	EndReasonTableGone = "table_gone"
)

// TableInstanceEnds is what one sweep ended: the missing rows past their
// table's expiry, and the rows of tables their driver no longer reads.
type TableInstanceEnds struct {
	Expired   int64
	TableGone int64
	// Released counts the rule series on an ended instance the sweep let
	// go of (#2888): each firing ended and its alarm cleared with the end's
	// reason.
	Released int64
}

// What a poll of a stored driver spec reads, as jsonpath filters over the poll.
// They name the spec's fields as text, so every query that asks uses these
// two, and TestARowReadUnderARecordKeyStaysLive holds them to the spec
// (driver.Poll.ReadsTable and driver.Poll.ReadsIdentifiedTable).
const (
	pollReadsTable           = `(exists(@.records) || exists(@.request.walk)) && !(exists(@.record_key))`
	pollReadsIdentifiedTable = `exists(@.record_key) && exists(@.instance)`
)

// readsTableSQL is whether the driver row d (an alias) still reads the
// table its poll fn (a SQL expression) names: a poll of that name reading
// records with no record key, or walking (driver.Poll.ReadsTable, the same
// predicate driverEmitsSQL holds a row's liveness to).
func readsTableSQL(d, fn string) string {
	return fmt.Sprintf(`jsonb_path_exists(%[1]s.spec, '$.polls[*] ? (@.name == $f && `+pollReadsTable+`)',
		jsonb_build_object('f', %[2]s))`, d, fn)
}

// EndTableInstances is the lifecycle's sweep as of now: every row not yet
// ended of a table its endpoint's driver no longer reads ends now
// (table_gone), and every missing row whose table's expiry has passed since
// it was last observed ends at that instant (expired). Each table's expiry
// is its poll's (driver.Poll.ExpiryOr). Idempotent: an ended row is never
// ended again.
func (p *PG) EndTableInstances(ctx context.Context, now time.Time) (TableInstanceEnds, error) {
	var out TableInstanceEnds
	n, err := p.endRows(ctx, `update table_instance ti set ended_at = $1, end_reason = '`+EndReasonTableGone+`'
		from table_read tr join endpoint e on e.id = tr.endpoint_id left join driver d on d.id = e.driver_id
		where ti.endpoint_id = tr.endpoint_id and ti.function_name = tr.function_name and ti.ended_at is null
		  and (d.id is null or not `+readsTableSQL("d", "tr.function_name")+`)
		returning e.component::text, e.name, ti.instance`, now)
	if err != nil {
		return out, fmt.Errorf("storage: end the rows of tables no longer read: %w", err)
	}
	out.TableGone = n

	// The tables holding a missing row, each with its poll as declared, so
	// its expiry is parsed by the one rule the spec validates by.
	rows, err := p.pool.Query(ctx, `select t.endpoint_id, t.function_name,
			coalesce(jsonb_path_query_first(d.spec, '$.polls[*] ? (@.name == $f)', jsonb_build_object('f', t.function_name)), '{}'::jsonb)
		from (select distinct endpoint_id, function_name from table_instance
			where missing_since is not null and ended_at is null) t
		join endpoint e on e.id = t.endpoint_id join driver d on d.id = e.driver_id`)
	if err != nil {
		return out, fmt.Errorf("storage: read the tables holding a missing row: %w", err)
	}
	type table struct {
		endpoint, function string
		expiry             time.Duration
	}
	var tables []table
	for rows.Next() {
		var (
			t    table
			poll []byte
		)
		if err := rows.Scan(&t.endpoint, &t.function, &poll); err != nil {
			rows.Close()
			return out, fmt.Errorf("storage: read the tables holding a missing row: %w", err)
		}
		var pl driver.Poll
		_ = json.Unmarshal(poll, &pl) // a poll that does not decode takes the default
		t.expiry = pl.ExpiryOr()
		tables = append(tables, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, fmt.Errorf("storage: read the tables holding a missing row: %w", err)
	}
	for _, t := range tables {
		n, err := p.endRows(ctx, `update table_instance ti set ended_at = ti.last_observed_at + $3 * interval '1 microsecond', end_reason = '`+EndReasonExpired+`'
			from endpoint e where e.id = ti.endpoint_id and ti.endpoint_id = $1 and ti.function_name = $2 and ti.missing_since is not null and ti.ended_at is null
			  and ti.last_observed_at + $3 * interval '1 microsecond' <= $4
			returning e.component::text, e.name, ti.instance`,
			t.endpoint, t.function, t.expiry.Microseconds(), now)
		if err != nil {
			return out, fmt.Errorf("storage: end the expired rows of %s/%s: %w", t.endpoint, t.function, err)
		}
		out.Expired += n
	}
	// What the rules hold on an instance now ended lets go, its alarm
	// clearing with the end's reason (#2888): this pass's ends, and any an
	// earlier pass or an operator's end left unreleased.
	released, err := p.releaseEndedInstances(ctx, "", "", "")
	if err != nil {
		return out, err
	}
	out.Released = released
	// After the releases: this pass's ends, and any a server stopped before
	// it ran the rules of.
	if err := p.rerunEndedRows(ctx, ""); err != nil {
		return out, err
	}
	return out, nil
}

// endRows runs one statement that ends table rows, returning each row's
// component, endpoint and instance, and writes down in the same transaction
// what was lost with them.
func (p *PG) endRows(ctx context.Context, update string, args ...any) (int64, error) {
	var n int64
	err := p.sampleWrite(ctx, "end table rows", func(ctx context.Context, tx pgx.Tx) error {
		ended, err := scanEndedRows(tx.Query(ctx, update, args...))
		if err != nil {
			return err
		}
		n = int64(len(ended))
		return p.noteRowsLost(ctx, tx, ended)
	})
	return n, err
}

// The presences a table instance reads as (ADR-2877 point 4): live while
// its table's latest complete read saw it, missing since the first one
// without it, ended after its expiry, by an operator, or when its table
// went away.
const (
	PresenceLive    = "live"
	PresenceMissing = "missing"
	PresenceEnded   = "ended"
)

// ErrTableInstanceNotFound is an instance no table of the component's
// endpoints has a row for.
var ErrTableInstanceNotFound = errors.New("storage: no table row of the component has that instance")

// ErrTableReadNotFound is a table read (an endpoint and its poll) the
// component's endpoints do not read.
var ErrTableReadNotFound = errors.New("storage: the component has no table read by that endpoint and poll")

// InstanceTableRef names one table read of a component: the endpoint and
// the poll that reads the table.
type InstanceTableRef struct {
	Endpoint string
	Poll     string
}

// EndedInstance is an instance an operator ended (EndInstance): the time and
// reason of its end, and when it was last observed (the latest of its rows,
// one per table reading it).
type EndedInstance struct {
	Instance       string
	EndedAt        time.Time
	EndReason      string
	LastObservedAt time.Time
}

// presenceSQL is the presence of a table_instance row ti (an alias) beside
// its table_read tr: ended, else live when its table's latest complete read
// saw it, else missing.
func presenceSQL(ti, tr string) string {
	return fmt.Sprintf(`(case when %[1]s.ended_at is not null then '`+PresenceEnded+`'
		when %[1]s.last_observed_at >= %[2]s.read_at then '`+PresenceLive+`' else '`+PresenceMissing+`' end)`, ti, tr)
}

// EndInstance ends an instance of a component early, an operator's write
// (ADR-2877 point 4): every row not yet ended of a table one of the
// component's endpoints reads under that instance (an instance names the
// row, whichever observer reads it) ends now, by an operator, and the end is
// audited in the same transaction as an update of the component (verb
// end_instance), its images the instance's presence before and after. The
// component resolves within read and action, so one outside read is its
// non-disclosing not-found and one outside action its forbidden. An
// instance no table of the component has is ErrTableInstanceNotFound; one
// already ended is returned as it is, with no second audit row. A later
// complete read that sees the row makes it live again. With table, only that
// table read's row ends (the architect's ruling of 2026-11-30 on #2910), and
// only the alarms held on the keys its poll emits release; a table read the
// component does not have is ErrTableReadNotFound.
func (p *PG) EndInstance(ctx context.Context, actorID, componentRef, instance string, table *InstanceTableRef, read, action scope.Set) (*EndedInstance, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin end instance: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	compID, err := p.resolveTargetID(ctx, tx, "component", componentRef, read, action)
	if err != nil {
		return nil, err
	}
	var tEndpoint, tPoll *string
	if table != nil {
		var ok bool
		if err := tx.QueryRow(ctx, `select exists (select 1 from table_read tr join endpoint e on e.id = tr.endpoint_id
			where e.component = $1::uuid and e.name = $2 and tr.function_name = $3)`, compID, table.Endpoint, table.Poll).Scan(&ok); err != nil {
			return nil, fmt.Errorf("storage: end instance %s: %w", instance, err)
		}
		if !ok {
			return nil, ErrTableReadNotFound
		}
		tEndpoint, tPoll = &table.Endpoint, &table.Poll
	}
	// The instance's rows, locked, with each one's presence: its before-image.
	rows, err := tx.Query(ctx, `select `+presenceSQL("ti", "tr")+`, ti.last_observed_at, ti.missing_since, ti.ended_at, ti.end_reason
		from table_instance ti
		join table_read tr on tr.endpoint_id = ti.endpoint_id and tr.function_name = ti.function_name
		join endpoint e on e.id = ti.endpoint_id
		where e.component = $1::uuid and ti.instance = $2
		  and ($3::text is null or (e.name = $3 and ti.function_name = $4))
		order by ti.last_observed_at desc
		for update of ti`, compID, instance, tEndpoint, tPoll)
	if err != nil {
		return nil, fmt.Errorf("storage: end instance %s: %w", instance, err)
	}
	var (
		presences    []string
		lastObserved time.Time
		missingSince *time.Time
		endedAt      *time.Time
		endReason    *string
	)
	for rows.Next() {
		var (
			pr     string
			last   time.Time
			miss   *time.Time
			end    *time.Time
			reason *string
		)
		if err := rows.Scan(&pr, &last, &miss, &end, &reason); err != nil {
			rows.Close()
			return nil, fmt.Errorf("storage: end instance %s: %w", instance, err)
		}
		if len(presences) == 0 {
			lastObserved, endedAt, endReason = last, end, reason
		}
		if miss != nil && (missingSince == nil || miss.Before(*missingSince)) {
			missingSince = miss
		}
		presences = append(presences, pr)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: end instance %s: %w", instance, err)
	}
	if len(presences) == 0 {
		return nil, ErrTableInstanceNotFound
	}
	before := instancePresence(presences)
	if before == PresenceEnded {
		out := &EndedInstance{Instance: instance, LastObservedAt: lastObserved}
		if endedAt != nil {
			out.EndedAt = *endedAt
		}
		if endReason != nil {
			out.EndReason = *endReason
		}
		return out, tx.Commit(ctx)
	}
	var (
		now       time.Time
		endpoints []string
	)
	if err := tx.QueryRow(ctx, `with ended as (
			update table_instance ti set ended_at = now(), end_reason = '`+EndReasonOperator+`'
			from endpoint e where e.id = ti.endpoint_id and e.component = $1::uuid and ti.instance = $2 and ti.ended_at is null
			  and ($3::text is null or (e.name = $3 and ti.function_name = $4))
			returning ti.ended_at, e.name)
		select coalesce(max(ended_at), now()), coalesce(array_agg(distinct name), '{}') from ended`, compID, instance, tEndpoint, tPoll).Scan(&now, &endpoints); err != nil {
		return nil, fmt.Errorf("storage: end instance %s: %w", instance, err)
	}
	image := func(presence string) map[string]any {
		m := map[string]any{"instance": instance, "presence": presence, "last_observed_at": lastObserved, "missing_since": missingSince}
		if table != nil {
			m["endpoint"], m["poll"] = table.Endpoint, table.Poll
		}
		return m
	}
	after := image(PresenceEnded)
	after["ended_at"], after["end_reason"] = now, EndReasonOperator
	var ended []endedRow
	for _, e := range endpoints {
		ended = append(ended, endedRow{component: compID, endpoint: e, instance: instance})
	}
	if err := p.noteRowsLost(ctx, tx, ended); err != nil {
		return nil, err
	}
	if err := writeAuditRes(ctx, tx, actorID, "end_instance", "component", compID, image(before), after); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit end instance: %w", err)
	}
	// The rules held on the instance let go, its alarms clearing with the
	// operator's end, audited as the operator (#2888). After the end's
	// commit, in transactions of their own, under the rule paths' lock order
	// (the end holds the instance's rows, which an ingest judging the
	// instance takes after its series lock); a release that fails is the
	// expiry sweep's to retry, the end standing.
	if _, err := p.releaseEndedInstances(ctx, actorID, compID, instance); err != nil {
		slog.Warn("an ended instance's rules could not be released; the expiry sweep retries them",
			"facility", "rules", "component", compID, "instance", instance, "error", err.Error())
	}
	if err := p.rerunEndedRows(ctx, compID); err != nil {
		slog.Warn("the rules of an ended instance could not be run; the expiry sweep retries them",
			"facility", "rules", "component", compID, "instance", instance, "error", err.Error())
	}
	return &EndedInstance{Instance: instance, EndedAt: now, EndReason: EndReasonOperator, LastObservedAt: lastObserved}, nil
}

// instancePresence is an instance's presence across its rows (one per table
// reading it): live when any row is, else missing when any is, else ended.
// Pure.
func instancePresence(rows []string) string {
	switch {
	case slices.Contains(rows, PresenceLive):
		return PresenceLive
	case slices.Contains(rows, PresenceMissing):
		return PresenceMissing
	}
	return PresenceEnded
}

// PruneEndedInstances is retention for ended table instances (#2887,
// ADR-2877 point 7): up to limit rows ended before before are dropped with
// the series they held, so a churning table does not grow without bound.
// A row's series are its component's observed series at its instance whose
// source is its endpoint. The lanes' own prunes keep every series' newest
// row, so this is the only way an ended instance's rows go. It waits on the
// raw samples (the metric lane's window takes them, a day at a time), never
// on the derived tiers: a series' trend hours are kept for the trend
// window, two years by default, and its blocks have no prune at all, so
// waiting on either would keep an ended row for years or for ever, the
// unbounded growth this exists to stop. An ended instance's trend hours and
// blocks go with its series (their cascade): an instance that ended is
// history the raw and property windows have already outlived. It never
// drops a row while another table of the same endpoint still holds the
// instance unended. It drops the row's observed property rows and their
// observed stamps (#3091), its metric series, the due marks of its series
// (a released firing parks one, #3249), and the row, and returns the rows
// dropped.
func (p *PG) PruneEndedInstances(ctx context.Context, before time.Time, limit int) (int64, error) {
	if limit <= 0 {
		return 0, fmt.Errorf("storage: prune ended instances: limit %d, want at least 1", limit)
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("storage: begin prune ended instances: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tag, err := tx.Exec(ctx, `with gone as (
			select ti.endpoint_id, ti.function_name, ti.instance, e.component, e.name as source
			from table_instance ti join endpoint e on e.id = ti.endpoint_id
			where ti.ended_at is not null and ti.ended_at < $1
			  and not exists (select 1 from table_instance o where o.endpoint_id = ti.endpoint_id and o.instance = ti.instance
				and o.function_name <> ti.function_name and o.ended_at is null)
			  and not exists (select 1 from metric_series s where s.owner_id = e.component and s.instance = ti.instance
				and s.source = e.name and s.provenance = 'observed'
				and exists (`+metricNewestRawSQL("s.id")+`))
			order by ti.ended_at
			limit $2
			for update of ti skip locked),
		props as (
			delete from property x using gone g
			where x.component_id = g.component and x.instance = g.instance and x.source = g.source and x.provenance = 'observed'),
		stamps as (
			delete from property_observed o using gone g
			where o.component_id = g.component and o.instance = g.instance and o.observer = g.source and o.provenance = 'observed'),
		lost as (`+dropLostSQL("component")+`),
		series as (
			delete from metric_series s using gone g
			where s.owner_id = g.component and s.instance = g.instance and s.source = g.source and s.provenance = 'observed'),
		due as (
			delete from component_event_due d using gone g
			where d.component_id = g.component and d.instance = g.instance and d.source = g.source)
		delete from table_instance ti using gone g
		where ti.endpoint_id = g.endpoint_id and ti.function_name = g.function_name and ti.instance = g.instance`, before, limit)
	if err != nil {
		return 0, fmt.Errorf("storage: prune ended instances: %w", err)
	}
	n := tag.RowsAffected()
	if left := int64(limit) - n; left > 0 {
		m, err := pruneDeletedEndpointInstances(ctx, tx, before, int(left))
		if err != nil {
			return 0, err
		}
		n += m
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("storage: commit prune ended instances: %w", err)
	}
	return n, nil
}

// recordDeletedEndpointInstances notes, before an endpoint's delete cascades
// its table rows away, each instance the endpoint read (#2903): the series it
// wrote are the component's observed series at the instance with the
// endpoint's name as source, and retention finds them here once the rows that
// would have ended are gone. An instance's end is the latest its rows ended,
// or now for one still held by any of them. An endpoint with no component
// read none.
func recordDeletedEndpointInstances(ctx context.Context, tx pgx.Tx, endpointID string) error {
	if _, err := tx.Exec(ctx, `insert into deleted_endpoint_instance (component_id, instance, source, ended_at)
		select e.component, ti.instance, e.name, max(coalesce(ti.ended_at, now()))
		from table_instance ti join endpoint e on e.id = ti.endpoint_id
		where e.id = $1::uuid and e.component is not null
		group by e.component, ti.instance, e.name
		on conflict (component_id, instance, source) do update set ended_at = excluded.ended_at`, endpointID); err != nil {
		return fmt.Errorf("storage: record the deleted endpoint's instances: %w", err)
	}
	return nil
}

// pruneDeletedEndpointInstances is PruneEndedInstances' other half (#2903):
// the instances a deleted endpoint read, ended at its delete, go the way an
// ended instance does, once the raw samples of their series are gone and the
// end is before the cutoff, with their observed properties, series, due marks
// and what was written down as lost of them.
// An instance a same-named endpoint recreated on the component reads live
// has taken its series up again, so the record waits (the new endpoint's
// own rows end it); one it never reads stays a record and ages out.
// Returns the instances dropped.
func pruneDeletedEndpointInstances(ctx context.Context, tx pgx.Tx, before time.Time, limit int) (int64, error) {
	tag, err := tx.Exec(ctx, `with gone as (
			select d.component_id, d.instance, d.source
			from deleted_endpoint_instance d
			where d.ended_at < $1
			  and not exists (select 1 from table_instance ti join endpoint e on e.id = ti.endpoint_id
				where e.component = d.component_id and e.name = d.source and ti.instance = d.instance and ti.ended_at is null)
			  and not exists (select 1 from metric_series s where s.owner_id = d.component_id and s.instance = d.instance
				and s.source = d.source and s.provenance = 'observed'
				and exists (`+metricNewestRawSQL("s.id")+`))
			order by d.ended_at
			limit $2
			for update of d skip locked),
		lost as (`+dropLostSQL("component_id")+`),
		props as (
			delete from property x using gone g
			where x.component_id = g.component_id and x.instance = g.instance and x.source = g.source and x.provenance = 'observed'),
		stamps as (
			delete from property_observed o using gone g
			where o.component_id = g.component_id and o.instance = g.instance and o.observer = g.source and o.provenance = 'observed'),
		series as (
			delete from metric_series s using gone g
			where s.owner_id = g.component_id and s.instance = g.instance and s.source = g.source and s.provenance = 'observed'),
		due as (
			delete from component_event_due d using gone g
			where d.component_id = g.component_id and d.instance = g.instance and d.source = g.source)
		delete from deleted_endpoint_instance d using gone g
		where d.component_id = g.component_id and d.instance = g.instance and d.source = g.source`, before, limit)
	if err != nil {
		return 0, fmt.Errorf("storage: prune deleted endpoint instances: %w", err)
	}
	return tag.RowsAffected(), nil
}
