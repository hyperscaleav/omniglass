package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/scope"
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
}

// readsTableSQL is whether the driver row d (an alias) still reads the
// table its poll fn (a SQL expression) names: a poll of that name reading
// records with no identity, or walking (driver.Poll.ReadsTable, the same
// predicate driverEmitsSQL holds a row's liveness to).
func readsTableSQL(d, fn string) string {
	return fmt.Sprintf(`jsonb_path_exists(%[1]s.spec, '$.polls[*] ? (@.name == $f && (exists(@.records) || exists(@.request.walk)) && !(exists(@.identity)))',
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
	tag, err := p.pool.Exec(ctx, `update table_instance ti set ended_at = $1, end_reason = '`+EndReasonTableGone+`'
		from table_read tr join endpoint e on e.id = tr.endpoint_id left join driver d on d.id = e.driver_id
		where ti.endpoint_id = tr.endpoint_id and ti.function_name = tr.function_name and ti.ended_at is null
		  and (d.id is null or not `+readsTableSQL("d", "tr.function_name")+`)`, now)
	if err != nil {
		return out, fmt.Errorf("storage: end the rows of tables no longer read: %w", err)
	}
	out.TableGone = tag.RowsAffected()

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
		tag, err := p.pool.Exec(ctx, `update table_instance set ended_at = last_observed_at + $3 * interval '1 microsecond', end_reason = '`+EndReasonExpired+`'
			where endpoint_id = $1 and function_name = $2 and missing_since is not null and ended_at is null
			  and last_observed_at + $3 * interval '1 microsecond' <= $4`,
			t.endpoint, t.function, t.expiry.Microseconds(), now)
		if err != nil {
			return out, fmt.Errorf("storage: end the expired rows of %s/%s: %w", t.endpoint, t.function, err)
		}
		out.Expired += tag.RowsAffected()
	}
	return out, nil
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
// complete read that sees the row makes it live again.
func (p *PG) EndInstance(ctx context.Context, actorID, componentRef, instance string, read, action scope.Set) (*EndedInstance, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin end instance: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	compID, err := p.resolveTargetID(ctx, tx, "component", componentRef, read, action)
	if err != nil {
		return nil, err
	}
	// The instance's rows, locked, with each one's presence: its before-image.
	rows, err := tx.Query(ctx, `select `+presenceSQL("ti", "tr")+`, ti.last_observed_at, ti.missing_since, ti.ended_at, ti.end_reason
		from table_instance ti
		join table_read tr on tr.endpoint_id = ti.endpoint_id and tr.function_name = ti.function_name
		join endpoint e on e.id = ti.endpoint_id
		where e.component = $1::uuid and ti.instance = $2
		order by ti.last_observed_at desc
		for update of ti`, compID, instance)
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
	var now time.Time
	if err := tx.QueryRow(ctx, `with ended as (
			update table_instance ti set ended_at = now(), end_reason = '`+EndReasonOperator+`'
			from endpoint e where e.id = ti.endpoint_id and e.component = $1::uuid and ti.instance = $2 and ti.ended_at is null
			returning ti.ended_at)
		select coalesce(max(ended_at), now()) from ended`, compID, instance).Scan(&now); err != nil {
		return nil, fmt.Errorf("storage: end instance %s: %w", instance, err)
	}
	image := func(presence string) map[string]any {
		return map[string]any{"instance": instance, "presence": presence, "last_observed_at": lastObserved, "missing_since": missingSince}
	}
	after := image(PresenceEnded)
	after["ended_at"], after["end_reason"] = now, EndReasonOperator
	if err := writeAuditRes(ctx, tx, actorID, "end_instance", "component", compID, image(before), after); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit end instance: %w", err)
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
