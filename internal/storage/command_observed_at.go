package storage

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// observedAsOf is the observation a settling command records (#4242): the one
// it was judged on, at the time of the read it was judged on. A property is
// stored only when it changes, so a value a read found unchanged still carries
// the time it last changed, which may be before the command was sent. Such a
// value takes the outpost's time of the later read instead. A value that
// changed, and one no read has found since issue, keep their own time. Only the
// time recorded changes, never the verdict.
func observedAsOf(ctx context.Context, q querier, ct *CommandType, ownerKind, arc, series string, id int64, issued time.Time, observed *CurrentValue) (*CurrentValue, error) {
	// A metric stores every reading, so its row's time is its read's time.
	if ct.TargetPropertyType == "" || !observed.TS.Before(issued) {
		return observed, nil
	}
	// An outpost's clock may date a change before the command that made it, so
	// whether the value changed since is the database's order of the rows.
	if changed, err := landedSince(ctx, q, ct, ownerKind, arc, id, observed); err != nil || changed {
		return observed, err
	}
	_, _, gate, err := commandGate(ctx, q, id)
	if err != nil {
		return nil, err
	}
	var at *time.Time
	instance, source := observerSeries(series)
	if gate.After != nil {
		if at, err = tableReadAt(ctx, q, ownerKind, arc, instance, ct.TargetPropertyType, issued); err != nil {
			return nil, err
		}
	}
	if at == nil {
		// The series' own stamp (#3091), which may stand up to observedEvery
		// behind the latest read. It counts only when it is from after issue.
		stamp := observed.ObservedAt
		if stamp == nil && strings.HasPrefix(series, "@") {
			if stamp, err = endpointStamp(ctx, q, arc, ct.TargetPropertyType, source); err != nil {
				return nil, err
			}
		}
		if stamp != nil && !stamp.Before(issued) {
			at = stamp
		}
	}
	if at == nil || !at.After(observed.TS) {
		return observed, nil
	}
	seen := *observed
	seen.TS = *at
	return &seen, nil
}

// landedSince is whether the observed row was written after the command's
// intended row, by id (throughSeen's one clock).
func landedSince(ctx context.Context, q querier, ct *CommandType, ownerKind, arc string, id int64, observed *CurrentValue) (bool, error) {
	col, err := ownerColumn(ownerKind)
	if err != nil {
		return false, err
	}
	var since bool
	if err := q.QueryRow(ctx, fmt.Sprintf(`select exists (select 1 from property p
		where p.owner_kind = $1 and p.%s = $2::uuid
		  and p.property_type_id = (select k.id from property_type_in_effect() k where k.name = $3)
		  and p.instance = $4 and p.provenance = 'observed' and p.ts = $5
		  and p.id > (select min(i.id) from property i where i.command_id = $6))`, col),
		ownerKind, arc, ct.TargetPropertyType, observed.Instance, observed.TS, id).Scan(&since); err != nil {
		return false, fmt.Errorf("storage: did command %d's target change: %w", id, err)
	}
	return since, nil
}

// tableReadAt is the outpost's time of the complete read that confirmedAt
// answers with, when that read arrived at or after since; nil when none did, or
// it was recorded without the outpost's time.
func tableReadAt(ctx context.Context, q querier, ownerKind, arc, instance, key string, since time.Time) (*time.Time, error) {
	if ownerKind != "component" {
		return nil, nil
	}
	var at *time.Time
	err := q.QueryRow(ctx, `select ti.last_outpost_read_at `+confirmingRowsSQL+` and ti.last_observed_at >= $4
		order by ti.last_observed_at desc limit 1`, arc, instance, key, since).Scan(&at)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("storage: read time of instance %s: %w", instance, err)
	}
	return at, nil
}

// endpointStamp is when an endpoint last observed a component's own value of
// key (the series `@<endpoint>` names), nil when no batch has stamped it.
func endpointStamp(ctx context.Context, q querier, arc, key, source string) (*time.Time, error) {
	var at *time.Time
	if err := q.QueryRow(ctx, `select `+observedLookupSQL("$1::uuid", "(select k.id from property_type_in_effect() k where k.name = $2)",
		"''", "'observed'", "$3::text", "null::uuid"), arc, key, source).Scan(&at); err != nil {
		return nil, fmt.Errorf("storage: when %s last observed %s: %w", source, key, err)
	}
	return at, nil
}
