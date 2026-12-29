package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// ErrCommandInstanceNamedTwice refuses an issue that names an instance beside
// the param its command type carries the instance in (ADR-2877 point 9): the
// param is the one way to name it, so a second, disagreeing name is refused
// rather than one of the two silently winning.
var ErrCommandInstanceNamedTwice = errors.New("storage: the command type carries its instance in a param")

// checkInstanceParam holds a command type's instance_param to its
// params_schema (ADR-2877 point 9): the param it names must be one the schema
// declares and requires, so every issue of the type names an instance, and
// typed (if it is typed) a string or an integer, the shapes an instance name
// takes. Empty declares nothing. A param name is a key, bounded like one.
func checkInstanceParam(schema []byte, param string) error {
	if param == "" {
		return nil
	}
	if len(param) > 64 {
		return fmt.Errorf("%w: instance_param is a param name of at most 64 characters", ErrCommandTypeInvalid)
	}
	var s struct {
		Required   []string                   `json:"required"`
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if len(bytes.TrimSpace(schema)) > 0 {
		if err := json.Unmarshal(schema, &s); err != nil {
			return fmt.Errorf("%w: params_schema is not an object schema: %w", ErrCommandTypeInvalid, err)
		}
	}
	prop, ok := s.Properties[param]
	if !ok {
		return fmt.Errorf("%w: instance_param %q is not a param of this command type (its params_schema declares no such property)", ErrCommandTypeInvalid, param)
	}
	if !slices.Contains(s.Required, param) {
		return fmt.Errorf("%w: instance_param %q must be a required param, so every issue names its instance", ErrCommandTypeInvalid, param)
	}
	var typed struct {
		Type json.RawMessage `json:"type"`
	}
	if err := json.Unmarshal(prop, &typed); err != nil {
		return fmt.Errorf("%w: instance_param %q: its schema is not an object: %w", ErrCommandTypeInvalid, param, err)
	}
	if len(typed.Type) > 0 {
		var name string
		if json.Unmarshal(typed.Type, &name) != nil || (name != "string" && name != "integer") {
			return fmt.Errorf("%w: instance_param %q must be a string or an integer, the shapes an instance name takes (got type %s)", ErrCommandTypeInvalid, param, typed.Type)
		}
	}
	return nil
}

// instanceFromParams reads an issue's instance from the param its command
// type declares (ADR-2877 point 9), as the series names it: a string as
// itself, a whole number as its integer digits however the JSON spells it
// (outlet 3 is instance "3", and so is 3.0, which an integer schema admits),
// read as the hold set reads a power command's outlet (wholeDigits, #1653),
// so the instance and the outlet held are one. A value naming no instance is
// a params refusal.
func instanceFromParams(params json.RawMessage, param string) (string, error) {
	raw, ok := paramsMap(params)[param]
	if !ok {
		return "", fmt.Errorf("%w: %q names the instance and is missing", ErrCommandParamsInvalid, param)
	}
	switch v := raw.(type) {
	case string:
		if v != "" {
			return v, nil
		}
		return "", fmt.Errorf("%w: %q names the instance and is empty", ErrCommandParamsInvalid, param)
	case json.Number:
		if d := wholeDigits(v); isIntegerDigits(d) {
			return d, nil
		}
	}
	return "", fmt.Errorf("%w: %q names the instance and must be a string or a whole number (got %v)", ErrCommandParamsInvalid, param, raw)
}

// isIntegerDigits reports whether s is an integer written as its digits,
// which wholeDigits writes a whole number as and any other number never is.
func isIntegerDigits(s string) bool {
	_, err := strconv.ParseInt(s, 10, 64)
	return err == nil
}

// ErrCommandInstanceUnknown is a command whose instance names no row the
// table read of its target holds (the architect's ruling of 2026-11-30 on
// #2910): the table's rows, not a fixed range in the params schema, say
// which instances a component has.
var ErrCommandInstanceUnknown = errors.New("storage: the command's instance names no row of its target's table")

// ErrCommandInstanceNoReading is a command whose instance names a row of its
// target's table that holds no value of the target (#4177): a switch port that
// gives no power has no poe-state, so there is nothing to set on it.
var ErrCommandInstanceNoReading = errors.New("storage: the command's instance has no value for what it sets")

// maxListedRows is how many of a table's rows a refusal names before it
// counts the rest.
const maxListedRows = 20

// checkInstanceRow holds a command's instance to the rows the table reads of
// its target key on the component hold, live or missing (a missing row is
// the remedy case: switch it back on), that have a value of that key (#4177):
// a row with none (a switch port that gives no power has no poe-state) has
// nothing to set. An ended row is refused as an unknown one; a later read
// that sees it revives it. A component no complete read of such a table has
// landed on yet has no known rows, so nothing is refused; nor is a target no
// table read emits (a static instance, a pushed one).
func checkInstanceRow(ctx context.Context, q querier, ownerKind, arc string, ct *CommandType, instance string) error {
	key, param := ct.TargetPropertyType+ct.TargetMetricType, ct.InstanceParam
	if ownerKind != "component" || key == "" || instance == "" {
		return nil
	}
	var (
		rows  []string
		reads bool
	)
	if err := q.QueryRow(ctx, `select coalesce(array_agg(distinct ti.instance) filter (where ti.ended_at is null), '{}'), count(tr.endpoint_id) > 0
		from table_read tr join endpoint e on e.id = tr.endpoint_id
		left join table_instance ti on ti.endpoint_id = tr.endpoint_id and ti.function_name = tr.function_name
		where e.component = $1::uuid and `+tableEmitsKeySQL("e", "tr", "$2")+``, arc, key).Scan(&rows, &reads); err != nil {
		return fmt.Errorf("storage: the rows of %s's table: %w", key, err)
	}
	if !reads {
		return nil
	}
	held := slices.Contains(rows, instance)
	if held {
		// The accepted issue asks only about the row it names.
		has, err := rowsWithValue(ctx, q, ct, arc, []string{instance})
		if err != nil || len(has) > 0 {
			return err
		}
	}
	valued, err := rowsWithValue(ctx, q, ct, arc, rows)
	if err != nil {
		return err
	}
	if held {
		have := "no row has one"
		if len(valued) > 0 {
			have = "the rows with one are " + listedRows(valued)
		}
		return fmt.Errorf("%w: %s %q has no %s reading, so there is nothing to set on it; %s", ErrCommandInstanceNoReading, param, instance, key, have)
	}
	if len(valued) == 0 && len(rows) > 0 {
		return fmt.Errorf("%w: %s %q names no row of the %s table, and no row of it has a reading", ErrCommandInstanceUnknown, param, instance, key)
	}
	rows = valued
	return fmt.Errorf("%w: %s %q names no row of the %s table, which holds %s", ErrCommandInstanceUnknown, param, instance, key, listedRows(rows))
}

// rowsWithValue is those of a component's rows that have an observed value of
// the command type's target: one probe per row asked, stopping at its first
// value, so the cost does not follow the length of the rows' history.
func rowsWithValue(ctx context.Context, q querier, ct *CommandType, arc string, rows []string) ([]string, error) {
	key := ct.TargetPropertyType + ct.TargetMetricType
	held := `select 1 from property v where v.owner_kind = 'component' and v.component_id = $1::uuid
		and v.property_type_id = (select k.id from property_type_in_effect() k where k.name = $2)
		and v.instance = r.instance and v.provenance = 'observed'`
	if ct.TargetMetricType != "" {
		held = `select 1 from metric_series s where ` +
			metricSeriesWhere("s", "'component'", "$1::uuid", "(select k.id from metric_type_in_effect() k where k.name = $2)") +
			` and s.instance = r.instance and s.provenance = 'observed'`
	}
	var out []string
	if err := q.QueryRow(ctx, `select coalesce(array_agg(r.instance), '{}') from unnest($3::text[]) r(instance)
		cross join lateral (select 1 from (`+held+`) one limit 1) h`, arc, key, rows).Scan(&out); err != nil {
		return nil, fmt.Errorf("storage: the rows with a %s value: %w", key, err)
	}
	return out, nil
}

// listedRows is a table's rows as a refusal names them: in the order a
// reader counts (2 before 10), the first maxListedRows, then how many more.
// Pure.
func listedRows(rows []string) string {
	if len(rows) == 0 {
		return "no rows"
	}
	sorted := slices.Clone(rows)
	slices.SortFunc(sorted, naturalCompare)
	if len(sorted) <= maxListedRows {
		return strings.Join(sorted, ", ")
	}
	return strings.Join(sorted[:maxListedRows], ", ") + fmt.Sprintf(" and %d more", len(sorted)-maxListedRows)
}
