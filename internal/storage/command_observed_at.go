package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// observedAsOf is the observation a settling command records (#4242): the one
// it was judged on, at a time the server can vouch for. A property is stored
// only when it changes, so a value a read found unchanged still carries the time
// it last changed, which may be before the command was sent. Where a table read
// that arrived after issue saw it, it takes that read's time instead; with no
// such read, a row dated after issue takes the last read's. Whether a
// read came after the command is the server's to say (its row order and its
// arrival times), never a comparison with an outpost's clock, which may run
// ahead or behind. Only the time recorded changes, never the verdict.
func observedAsOf(ctx context.Context, q querier, ct *CommandType, ownerKind, arc string, id int64, issued, now time.Time, observed *CurrentValue) (*CurrentValue, error) {
	// A metric stores every reading, so its row's time is its read's time.
	if ct.TargetPropertyType == "" {
		return noLaterThan(observed, now), nil
	}
	_, _, gate, err := commandGate(ctx, q, id)
	if err != nil {
		return nil, err
	}
	// Only a settle delay makes a command wait on a table read; for any other
	// value the server records no arrival, so the row's time stands.
	if gate.After == nil && !observed.TS.After(issued) {
		return observed, nil
	}
	changed, err := landedSince(ctx, q, ct, ownerKind, arc, id, observed)
	if err != nil {
		return nil, err
	}
	if changed {
		return noLaterThan(observed, now), nil
	}
	if gate.After != nil {
		at, arrived, err := tableReadAt(ctx, q, ownerKind, arc, observed.Instance, ct.TargetPropertyType, observed.Source)
		if err != nil {
			return nil, err
		}
		if at != nil && (!arrived.Before(issued) || observed.TS.After(issued)) {
			return atTime(observed, *at), nil
		}
	}
	// Written before the command, so read before it, whatever its clock says.
	return noLaterThan(observed, issued), nil
}

// noLaterThan is observed dated no later than limit. Pure.
func noLaterThan(observed *CurrentValue, limit time.Time) *CurrentValue {
	if !observed.TS.After(limit) {
		return observed
	}
	return atTime(observed, limit)
}

// atTime is a copy of observed dated at, leaving the shared read as it was. Pure.
func atTime(observed *CurrentValue, at time.Time) *CurrentValue {
	seen := *observed
	seen.TS = at
	return &seen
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

// tableReadAt is when the latest complete read of source's endpoint that saw
// the instance was taken, and when it arrived; at is nil when there is none, or
// it was recorded without the outpost's time. at is the outpost's time, but
// never later than the arrival. source is the endpoint that reported the value,
// so another endpoint's read never dates it.
func tableReadAt(ctx context.Context, q querier, ownerKind, arc, instance, key, source string) (at *time.Time, arrived time.Time, err error) {
	if ownerKind != "component" {
		return nil, arrived, nil
	}
	err = q.QueryRow(ctx, `select case when ti.last_outpost_read_at is not null then least(ti.last_outpost_read_at, ti.last_observed_at) end, ti.last_observed_at `+
		confirmingRowsSQL+` and e.name = $4 order by ti.last_observed_at desc limit 1`, arc, instance, key, source).Scan(&at, &arrived)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, arrived, nil
	}
	if err != nil {
		return nil, arrived, fmt.Errorf("storage: read time of instance %s: %w", instance, err)
	}
	return at, arrived, nil
}
