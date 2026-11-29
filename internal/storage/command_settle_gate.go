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

func (g settleGate) empty() bool { return g.After == nil && len(bytes.TrimSpace(g.Through)) == 0 }

// gatedVerdict judges a gated command. Pure. confirmed is when the instance
// was last confirmed to hold its value: the table's last complete read for a
// delay, else the observation's own time; throughSeen is whether the through
// value was observed since issue. A failed verdict with a reason is a
// timeout the reason names; one without is a mismatch the caller words.
func gatedVerdict(g settleGate, match bool, confirmed *time.Time, throughSeen bool, issued time.Time, window int, now time.Time) (Settlement, string) {
	notBefore := issued
	if g.After != nil {
		notBefore = issued.Add(time.Duration(*g.After) * time.Second)
	}
	isConfirmed := confirmed != nil && !confirmed.Before(notBefore)
	through := len(bytes.TrimSpace(g.Through)) > 0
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
// (an snmp walk, or a records poll with no identity), the one kind of read
// that confirms a value which has not changed (table_instance).
const tableReadEmitSQL = `exists (select 1 from driver d where jsonb_path_exists(d.spec,
	'$.polls[*] ? ((exists(@.records) || exists(@.request.walk)) && !(exists(@.identity))).emits[*] ? (@.name == $k)',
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
		return fmt.Errorf("%w: settle_after_seconds needs a target read as a table (an snmp walk or a records poll with no identity), which %q is not: "+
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

// commandGate loads what an issued command was stamped with.
func commandGate(ctx context.Context, q querier, id int64) (time.Time, settleGate, error) {
	var issued time.Time
	var g settleGate
	if err := q.QueryRow(ctx, `select ts, settle_after_seconds, settle_through from command where id = $1`, id).Scan(&issued, &g.After, &g.Through); err != nil {
		return issued, g, fmt.Errorf("storage: settle gate of command %d: %w", id, err)
	}
	return issued, g, nil
}

// confirmedAt is when a complete table read last saw a component's instance
// live on any of its endpoints, nil when none has.
func confirmedAt(ctx context.Context, q querier, ownerKind, arc, instance string) (*time.Time, error) {
	if ownerKind != "component" {
		return nil, nil
	}
	var at *time.Time
	if err := q.QueryRow(ctx, `select max(ti.last_observed_at) from endpoint e join table_instance ti on ti.endpoint_id = e.id
		where e.component = $1::uuid and ti.instance = $2 and ti.missing_since is null and ti.ended_at is null`, arc, instance).Scan(&at); err != nil {
		return nil, fmt.Errorf("storage: confirmation of instance %s: %w", instance, err)
	}
	return at, nil
}

// throughSeen is whether the through value was observed at the instance
// since issue, from any observer.
func throughSeen(ctx context.Context, q querier, ct *CommandType, ownerKind, arc, instance string, through json.RawMessage, since time.Time) (bool, error) {
	col, err := ownerColumn(ownerKind)
	if err != nil {
		return false, err
	}
	var seen bool
	if err := q.QueryRow(ctx, fmt.Sprintf(`select exists (select 1 from property p
		where p.owner_kind = $1 and p.%s = $2::uuid and p.instance = $3 and p.provenance = 'observed'
		  and p.property_type_id = (select k.id from property_type_in_effect() k where k.name = $4)
		  and p.value = $5::jsonb and p.ts >= $6)`, col), ownerKind, arc, instance, ct.TargetPropertyType, string(through), since).Scan(&seen); err != nil {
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
