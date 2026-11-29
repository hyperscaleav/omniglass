package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hyperscaleav/omniglass/internal/key"
)

// Where a command's intended value comes from (#2891, the architect's rulings
// of 2026-11-29 on ADR-2877 point 10): by default the issue's body value; a
// type naming a value_param takes it from that param (set-outlet's state); a
// type carrying an intended_value opens that one value on every issue (a
// fixed command). The two are exclusive, each needs a target, and each is
// held to the target's schema, so an issue can never intend a value its
// target refuses.

// ErrCommandValueNamedTwice refuses an issue that sends a body value to a
// type whose intended value comes from a param or from the type itself: the
// type's source is the one way to say it, so a second, disagreeing value is
// refused rather than one of the two silently winning.
var ErrCommandValueNamedTwice = errors.New("storage: the command type carries its intended value")

// valueTarget is what a command type's intended value must fit: its target's
// lane ("property" or "metric", empty for no target), data type and
// validation fragment.
type valueTarget struct {
	Lane       string
	DataType   string
	Validation json.RawMessage
}

// accepts reports whether raw is a value the target accepts: its data type,
// and its validation where it has one.
func (t valueTarget) accepts(raw json.RawMessage) bool {
	return key.ValidateValue(t.DataType, raw, t.Validation) == nil
}

// jsonTypes is the JSON Schema type a param must declare to carry a value of
// the target's data type, where the target has no validation to enumerate
// against; nil for a json property, which takes any value. An int metric
// stores whole numbers, so only an integer param fits it.
func (t valueTarget) jsonTypes() []string {
	switch {
	case t.Lane == "metric" && t.DataType == "int":
		return []string{"integer"}
	case t.Lane == "metric":
		return []string{"number", "integer"}
	case t.DataType == "string":
		return []string{"string"}
	case t.DataType == "bool":
		return []string{"boolean"}
	}
	return nil
}

// checkValueParam holds a command type's value_param to its params_schema and
// its target: a param the schema declares and requires, not the instance
// param, on a type with a target, and one whose every value the target
// accepts. A target with validation (an enum, a pattern) needs the param to
// enumerate its values, each one the target accepts; one without needs the
// param typed as the target's data type. Empty declares nothing.
func checkValueParam(schema []byte, param, instanceParam string, target valueTarget) error {
	if param == "" {
		return nil
	}
	if len(param) > 64 {
		return fmt.Errorf("%w: value_param is a param name of at most 64 characters", ErrCommandTypeInvalid)
	}
	if target.Lane == "" {
		return fmt.Errorf("%w: value_param %q needs a target: the value it carries is the target's intended value", ErrCommandTypeInvalid, param)
	}
	if param == instanceParam {
		return fmt.Errorf("%w: value_param %q is the instance_param; one param names the instance, another the value", ErrCommandTypeInvalid, param)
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
		return fmt.Errorf("%w: value_param %q is not a param of this command type (its params_schema declares no such property)", ErrCommandTypeInvalid, param)
	}
	if !slices.Contains(s.Required, param) {
		return fmt.Errorf("%w: value_param %q must be a required param, so every issue names its value", ErrCommandTypeInvalid, param)
	}
	var p struct {
		Type json.RawMessage   `json:"type"`
		Enum []json.RawMessage `json:"enum"`
	}
	if err := json.Unmarshal(prop, &p); err != nil {
		return fmt.Errorf("%w: value_param %q: its schema is not an object: %w", ErrCommandTypeInvalid, param, err)
	}
	if len(p.Enum) > 0 {
		for _, v := range p.Enum {
			if !target.accepts(v) {
				return fmt.Errorf("%w: value_param %q may carry %s, which the target refuses", ErrCommandTypeInvalid, param, v)
			}
		}
		return nil
	}
	if len(bytes.TrimSpace(target.Validation)) > 0 {
		return fmt.Errorf("%w: value_param %q must enumerate its values (enum), each one the target's validation accepts", ErrCommandTypeInvalid, param)
	}
	want := target.jsonTypes()
	if want == nil {
		return nil
	}
	var typ string
	if len(p.Type) == 0 || json.Unmarshal(p.Type, &typ) != nil || !slices.Contains(want, typ) {
		return fmt.Errorf("%w: value_param %q must be typed %s, the target's data type (got type %s)", ErrCommandTypeInvalid, param, orList(want), orNone(p.Type))
	}
	return nil
}

// checkIntendedValue holds a command type's intended_value to its target: a
// value the target accepts, on a type with a target and no value_param. None
// declares nothing.
func checkIntendedValue(value json.RawMessage, valueParam string, target valueTarget) error {
	if len(bytes.TrimSpace(value)) == 0 {
		return nil
	}
	if !json.Valid(value) {
		return fmt.Errorf("%w: intended_value is not JSON", ErrCommandTypeInvalid)
	}
	if target.Lane == "" {
		return fmt.Errorf("%w: intended_value needs a target: it is the target's intended value", ErrCommandTypeInvalid)
	}
	if valueParam != "" {
		return fmt.Errorf("%w: intended_value and value_param are exclusive: the value comes from the type or from param %q, not both", ErrCommandTypeInvalid, valueParam)
	}
	if !target.accepts(value) {
		return fmt.Errorf("%w: intended_value %s is not a value the target accepts", ErrCommandTypeInvalid, value)
	}
	return nil
}

// checkCommandValue is both checks of a command type's value source, against
// the target its ids name (each nil for no target on that arm).
func checkCommandValue(ctx context.Context, q querier, schema []byte, valueParam, instanceParam string, intended json.RawMessage, propID, metricID *string) error {
	if valueParam == "" && len(bytes.TrimSpace(intended)) == 0 {
		return nil
	}
	target, err := loadValueTarget(ctx, q, propID, metricID)
	if err != nil {
		return err
	}
	if err := checkValueParam(schema, valueParam, instanceParam, target); err != nil {
		return err
	}
	return checkIntendedValue(intended, valueParam, target)
}

// loadValueTarget reads the target a command type's ids name.
func loadValueTarget(ctx context.Context, q querier, propID, metricID *string) (valueTarget, error) {
	var t valueTarget
	switch {
	case propID != nil:
		t.Lane = "property"
		if err := q.QueryRow(ctx, `select data_type, validation from property_type where id = $1::uuid`, *propID).Scan(&t.DataType, &t.Validation); err != nil {
			return t, fmt.Errorf("storage: load the command type's target: %w", err)
		}
	case metricID != nil:
		t.Lane = "metric"
		if err := q.QueryRow(ctx, `select data_type from metric_type where id = $1::uuid`, *metricID).Scan(&t.DataType); err != nil {
			return t, fmt.Errorf("storage: load the command type's target: %w", err)
		}
	}
	return t, nil
}

// checkStoredCommandValue checks the value source and the hold condition of
// the command type named name as it stands in this transaction: the merged
// row a patch wrote, read FOR UPDATE so a concurrent patch of another half is
// checked against it.
func checkStoredCommandValue(ctx context.Context, q querier, name string) error {
	var id string
	if err := q.QueryRow(ctx, `select id::text from command_type_in_effect() command_type where name = $1`, name).Scan(&id); err != nil {
		return fmt.Errorf("storage: load command type %q: %w", name, err)
	}
	return checkCommandTypeRow(ctx, q, id)
}

// checkCommandTypeRow is checkStoredCommandValue on the row id, locked.
func checkCommandTypeRow(ctx context.Context, q querier, id string) error {
	var schema []byte
	var valueParam, instanceParam string
	var intended, when json.RawMessage
	var disruptive bool
	var propID, metricID *string
	if err := q.QueryRow(ctx, `select params_schema, coalesce(value_param, ''), coalesce(instance_param, ''), intended_value,
			target_property_type_id::text, target_metric_type_id::text, disruptive, disruptive_when
		from command_type where id = $1::uuid for update`, id).
		Scan(&schema, &valueParam, &instanceParam, &intended, &propID, &metricID, &disruptive, &when); err != nil {
		return fmt.Errorf("storage: load command type %s: %w", id, err)
	}
	if err := checkDisruptiveWhen(schema, disruptive, when); err != nil {
		return err
	}
	return checkCommandValue(ctx, q, schema, valueParam, instanceParam, intended, propID, metricID)
}

// recheckCommandTypesTargeting holds every command type whose value source
// targets the property type id to its new schema (#2891): a property type
// patch that leaves one behind is refused, naming it.
func recheckCommandTypesTargeting(ctx context.Context, q querier, propertyTypeID string) error {
	rows, err := q.Query(ctx, `select id::text, name from command_type where target_property_type_id = $1::uuid
		and (value_param is not null or intended_value is not null) order by name`, propertyTypeID)
	if err != nil {
		return fmt.Errorf("storage: command types targeting %s: %w", propertyTypeID, err)
	}
	type row struct{ id, name string }
	var targeting []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.name); err != nil {
			rows.Close()
			return err
		}
		targeting = append(targeting, r)
	}
	rows.Close()
	for _, r := range targeting {
		if err := checkCommandTypeRow(ctx, q, r.id); err != nil {
			return fmt.Errorf("%w: command type %q targets it and would no longer fit: %w", ErrPropertyTypeInvalid, r.name, err)
		}
	}
	return nil
}

// valueFromParams reads an issue's intended value from the param its command
// type declares, as the params wrote it (#2891). A missing or null value is a
// params refusal (the schema's required list already refuses a missing one).
func valueFromParams(params json.RawMessage, param string) (json.RawMessage, error) {
	var m map[string]json.RawMessage
	if len(bytes.TrimSpace(params)) > 0 {
		if err := json.Unmarshal(params, &m); err != nil {
			return nil, fmt.Errorf("%w: params are not an object: %w", ErrCommandParamsInvalid, err)
		}
	}
	raw, ok := m[param]
	if !ok || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, fmt.Errorf("%w: %q carries the intended value and is missing", ErrCommandParamsInvalid, param)
	}
	return raw, nil
}

// intendedFor is an issue's intended value: the type's own, its value param's,
// or the body's, refusing a body value beside either of the first two.
func intendedFor(ct *CommandType, value, params json.RawMessage) (json.RawMessage, error) {
	body := len(bytes.TrimSpace(value)) > 0
	switch {
	case len(bytes.TrimSpace(ct.IntendedValue)) > 0:
		if body {
			return nil, fmt.Errorf("%w: %s always intends %s; leave value empty (got %s)", ErrCommandValueNamedTwice, ct.Name, ct.IntendedValue, value)
		}
		return ct.IntendedValue, nil
	case ct.ValueParam != "":
		if body {
			return nil, fmt.Errorf("%w: %s carries its intended value in its %q param; send it there and leave value empty (got %s)",
				ErrCommandValueNamedTwice, ct.Name, ct.ValueParam, value)
		}
		return valueFromParams(params, ct.ValueParam)
	}
	return value, nil
}

// isValueSourceViolation reports the schema's backstop for the two value
// sources on one row (command_type_value_source_check): a patch that sets one
// beside the other the row already holds trips it before the merged-row check.
func isValueSourceViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23514" && pgErr.ConstraintName == "command_type_value_source_check"
}

func orList(s []string) string {
	if len(s) == 2 {
		return s[0] + " or " + s[1]
	}
	return s[0]
}

func orNone(raw json.RawMessage) string {
	if len(raw) == 0 {
		return "none"
	}
	return string(raw)
}
