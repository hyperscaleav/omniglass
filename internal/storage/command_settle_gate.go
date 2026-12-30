package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hyperscaleav/omniglass/internal/key"
)

// A settle gate (#2891, the architect's rulings of 2026-11-29, option A): a
// command can wait before an observation counts, and can require a value it
// passes through on the way to its intended one (set-outlet's reboot intends
// on through off). A property is stored only when it changes, so the time a
// value was last seen to hold is not on its row: for a target read as a table
// it is the instance's last complete read (table_instance.last_observed_at,
// stamped on the read's arrival by the database clock the command's issue
// time comes from). A command with a gate settles when its value matches, a
// complete read confirmed the instance at or after issue plus the delay, and
// its through value, if any, was observed since issue. Past the window it
// never settles on an old matching value, and times out saying what was
// missing.

// settleGate is what an issued command was stamped with: its delay, in
// seconds after issue, and the value it must pass through.
type settleGate struct {
	After   *int
	Through json.RawMessage
}

func (g settleGate) through() bool { return len(bytes.TrimSpace(g.Through)) > 0 }
func (g settleGate) empty() bool   { return g.After == nil && !g.through() }

// reasonNeverRun is the reason for a command whose value matches but that no
// outpost reported running; the settle-check words it by how far the command
// got (timeoutReason).
const reasonNeverRun = "the outpost never reported running it, so no read could confirm it"

// gatedVerdict judges a gated command. Pure. confirmed is when the instance
// was last confirmed to hold its value: the table's last complete read for a
// delay, else the observation's own time; ran is when the outpost reported
// running the command, which a delayed command waits for (a read before it
// may be older than the command, and settling then means it is never sent,
// #4176); throughSeen is whether the through value was observed since issue. A failed verdict with a reason is a
// timeout the reason names; one without is a mismatch the caller words.
func gatedVerdict(g settleGate, match bool, confirmed, ran *time.Time, throughSeen bool, issued time.Time, window int, now time.Time) (Settlement, string) {
	notBefore := issued
	if g.After != nil {
		notBefore = issued.Add(time.Duration(*g.After) * time.Second)
	}
	if ran != nil && ran.After(notBefore) {
		notBefore = *ran
	}
	isConfirmed := confirmed != nil && !confirmed.Before(notBefore) && (g.After == nil || ran != nil)
	through := g.through()
	if match && isConfirmed && (!through || throughSeen) {
		return SettlementSettled, ""
	}
	if window > 0 && now.Sub(issued) < time.Duration(window)*time.Second {
		return SettlementPending, ""
	}
	switch {
	case through && !throughSeen:
		return SettlementFailed, fmt.Sprintf("no %s observed since issue, so the cycle it passes through was not seen", g.Through)
	case !match:
		return SettlementFailed, ""
	case g.After != nil && ran == nil:
		return SettlementFailed, reasonNeverRun
	case g.After != nil:
		return SettlementFailed, fmt.Sprintf("not confirmed by a complete read %d s or more after issue", *g.After)
	}
	return SettlementFailed, "not observed since issue"
}

// checkSettleAfter holds a delay to its window: 0 or more, and below it.
func checkSettleAfter(field string, after *int, window int) error {
	if after == nil {
		return nil
	}
	if *after < 0 {
		return fmt.Errorf("%w: %s must be 0 or more (got %d)", ErrCommandTypeInvalid, field, *after)
	}
	if *after >= window {
		return fmt.Errorf("%w: %s must be below the settle window (%d s; got %d)", ErrCommandTypeInvalid, field, window, *after)
	}
	return nil
}

// valueMapEntry is what a value param's value maps to: the value it intends,
// one it passes through on the way, and its own delay.
type valueMapEntry struct {
	Intended           json.RawMessage `json:"intended"`
	Through            json.RawMessage `json:"through,omitempty"`
	SettleAfterSeconds *int            `json:"settle_after_seconds,omitempty"`
}

func parseValueMap(raw json.RawMessage) (map[string]valueMapEntry, error) {
	if len(bytes.TrimSpace(raw)) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, nil
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("%w: value_map is an object of {intended, through, settle_after_seconds} by value: %w", ErrCommandTypeInvalid, err)
	}
	out := make(map[string]valueMapEntry, len(m))
	for k, v := range m {
		var e valueMapEntry
		dec := json.NewDecoder(bytes.NewReader(v))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&e); err != nil {
			return nil, fmt.Errorf("%w: value_map %q is {intended, through, settle_after_seconds}: %w", ErrCommandTypeInvalid, k, err)
		}
		out[k] = e
	}
	return out, nil
}

// checkValueMap holds a value map to its type: only beside a value param,
// every key a value the param allows, every entry intending a value the
// target accepts, passing through another it accepts, and waiting less than
// the window.
func checkValueMap(raw json.RawMessage, valueParam string, paramProp json.RawMessage, target valueTarget, window int) error {
	m, err := parseValueMap(raw)
	if err != nil || m == nil {
		return err
	}
	if valueParam == "" {
		return fmt.Errorf("%w: value_map needs a value_param: it maps that param's values", ErrCommandTypeInvalid)
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		e := m[k]
		if key.ValidateValue("json", json.RawMessage(strconv.Quote(k)), paramProp) != nil {
			return fmt.Errorf("%w: value_map key %q is not a value param %q allows", ErrCommandTypeInvalid, k, valueParam)
		}
		if len(bytes.TrimSpace(e.Intended)) == 0 {
			return fmt.Errorf("%w: value_map %q names no intended value", ErrCommandTypeInvalid, k)
		}
		if !target.accepts(e.Intended) {
			return fmt.Errorf("%w: value_map %q intends %s, which the target refuses", ErrCommandTypeInvalid, k, e.Intended)
		}
		if len(bytes.TrimSpace(e.Through)) > 0 {
			if target.Lane != "property" {
				return fmt.Errorf("%w: value_map %q passes through a value only on a property target, whose readings are stored as they change", ErrCommandTypeInvalid, k)
			}
			if !target.accepts(e.Through) {
				return fmt.Errorf("%w: value_map %q passes through %s, which the target refuses", ErrCommandTypeInvalid, k, e.Through)
			}
			if sameValue(e.Through, e.Intended) {
				return fmt.Errorf("%w: value_map %q passes through its own intended value, which no cycle shows", ErrCommandTypeInvalid, k)
			}
		}
		if err := checkSettleAfter(fmt.Sprintf("value_map %q settle_after_seconds", k), e.SettleAfterSeconds, window); err != nil {
			return err
		}
	}
	return nil
}

// valueMapDelays reports whether any entry of a value map waits.
func valueMapDelays(raw json.RawMessage) bool {
	m, _ := parseValueMap(raw)
	for _, e := range m {
		if e.SettleAfterSeconds != nil {
			return true
		}
	}
	return false
}

// tableReadEmitSQL is whether some driver reads the key named $1 as a table
// (an snmp walk, or a records poll with no record key), the one kind of read
// that confirms a value which has not changed (table_instance).
const tableReadEmitSQL = `exists (select 1 from driver d where jsonb_path_exists(d.spec,
	'$.polls[*] ? (` + pollReadsTable + `).emits[*] ? (@.name == $k)',
	jsonb_build_object('k', $1::text)))`

// checkTableRead refuses a delay on a target no driver reads as a table:
// only a complete table read confirms a value that has not changed, so on any
// other key a delay could never be met.
func checkTableRead(ctx context.Context, q querier, target string) error {
	var ok bool
	if err := q.QueryRow(ctx, `select `+tableReadEmitSQL, target).Scan(&ok); err != nil {
		return fmt.Errorf("storage: is %s read as a table: %w", target, err)
	}
	if !ok {
		return fmt.Errorf("%w: settle_after_seconds needs a target read as a table (an snmp walk or a records poll with no record key), which %q is not: "+
			"a property is stored only when it changes, so only a complete table read confirms that a value still holds", ErrCommandTypeInvalid, target)
	}
	return nil
}

// paramProp is one param's own schema in a params_schema, nil when absent.
func paramProp(schema []byte, param string) json.RawMessage {
	var s struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if json.Unmarshal(schema, &s) != nil {
		return nil
	}
	return s.Properties[param]
}

// commandGate loads what an issued command was stamped with, when the outpost
// reported running it, and whether that outpost lists the commands it ran
// with its readings.
func commandGate(ctx context.Context, q querier, id int64) (issued time.Time, ran *time.Time, listed bool, g settleGate, err error) {
	if err := q.QueryRow(ctx, `select ts, executed_at, run_listed_by is not null, settle_after_seconds, settle_through from command where id = $1`, id).Scan(&issued, &ran, &listed, &g.After, &g.Through); err != nil {
		return issued, nil, false, g, fmt.Errorf("storage: settle gate of command %d: %w", id, err)
	}
	return issued, ran, listed, g, nil
}

// confirmingRowsSQL is the live table rows that confirm key at a component's
// instance ($1 the component, $2 the instance, $3 the key).
const confirmingRowsSQL = `from endpoint e join table_instance ti on ti.endpoint_id = e.id
		join driver d on d.id = e.driver_id
	where e.component = $1::uuid and ti.instance = $2 and ti.missing_since is null and ti.ended_at is null
	  and jsonb_path_exists(d.spec, '$.polls[*] ? (@.name == $f && ` + pollReadsTable + `).emits[*] ? (@.name == $k)',
		jsonb_build_object('f', ti.function_name, 'k', $3::text))`

// confirmedAt is when a complete read of a table that emits key last saw a
// component's instance live on any of its endpoints, nil when none has. A
// row of another table with the same name (a phase 3 beside outlet 3)
// confirms nothing about the key.
func confirmedAt(ctx context.Context, q querier, ownerKind, arc, instance, key string) (*time.Time, error) {
	if ownerKind != "component" {
		return nil, nil
	}
	var at *time.Time
	if err := q.QueryRow(ctx, `select max(ti.last_observed_at) `+confirmingRowsSQL, arc, instance, key).Scan(&at); err != nil {
		return nil, fmt.Errorf("storage: confirmation of instance %s: %w", instance, err)
	}
	return at, nil
}

// throughSeen is whether the through value was observed at the instance
// since issue, from any observer: a row written after the command's intended
// row, ordered by the database's id rather than the observer's ts, which an
// outpost stamps by its own clock (#667's one-clock rule). The value the
// instance held at issue counts too: a property is stored only when it
// changes, so a reboot of an outlet already off writes no off after its
// issue, and the off it held is the off the cycle passes through. The newest
// observation before the intended row is that held value; an older one
// (the on before an outlet went off) is not.
func throughSeen(ctx context.Context, q querier, ct *CommandType, ownerKind, arc, instance string, through json.RawMessage, commandID int64) (bool, error) {
	col, err := ownerColumn(ownerKind)
	if err != nil {
		return false, err
	}
	var seen bool
	if err := q.QueryRow(ctx, fmt.Sprintf(`with k as (select k.id from property_type_in_effect() k where k.name = $4),
		  intended as (select min(i.id) as id from property i where i.command_id = $6),
		  observed as (select p.id, p.value from property p
			where p.owner_kind = $1 and p.%s = $2::uuid and p.instance = $3 and p.provenance = 'observed'
			  and p.property_type_id = (select id from k))
		select exists (select 1 from observed o where o.value = $5::jsonb and o.id > (select id from intended))
			or coalesce((select o.value = $5::jsonb from observed o where o.id < (select id from intended) order by o.id desc limit 1), false)`, col),
		ownerKind, arc, instance, ct.TargetPropertyType, string(through), commandID).Scan(&seen); err != nil {
		return false, fmt.Errorf("storage: was %s seen at %s: %w", through, instance, err)
	}
	return seen, nil
}

// isSettleGateViolation reports the schema's backstops for a delay at or past
// the window and a value map with no value param, which a patch can trip
// before the merged-row check.
func isSettleGateViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23514" &&
		(pgErr.ConstraintName == "command_type_settle_after_check" || pgErr.ConstraintName == "command_type_value_map_check")
}

// recheckDelayedCommandTypes holds every operator's command type that delays
// its settlement to a target some driver still reads as a table, after a
// driver write in this transaction: the driver that read it cannot stop.
func recheckDelayedCommandTypes(ctx context.Context, q querier) (string, error) {
	rows, err := q.Query(ctx, `select ct.name, coalesce(pt.name, mt.name, '') from command_type ct
		left join property_type pt on pt.id = ct.target_property_type_id
		left join metric_type mt on mt.id = ct.target_metric_type_id
		where not ct.official and (ct.settle_after_seconds is not null
			or jsonb_path_exists(coalesce(ct.value_map, '{}'::jsonb), '$.*.settle_after_seconds'))
		order by ct.name`)
	if err != nil {
		return "", fmt.Errorf("storage: delayed command types: %w", err)
	}
	type row struct{ name, target string }
	var delayed []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.name, &r.target); err != nil {
			rows.Close()
			return "", err
		}
		delayed = append(delayed, r)
	}
	rows.Close()
	for _, r := range delayed {
		var ok bool
		if err := q.QueryRow(ctx, `select `+tableReadEmitSQL, r.target).Scan(&ok); err != nil {
			return "", fmt.Errorf("storage: is %s read as a table: %w", r.target, err)
		}
		if !ok {
			return fmt.Sprintf("command type %q delays its settlement on %q, which no driver would read as a table", r.name, r.target), nil
		}
	}
	return "", nil
}
