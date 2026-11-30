package storage

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hyperscaleav/omniglass/internal/key"
)

// A disruptive command type can hold only for some values of one param (#2891,
// the architect's ruling of 2026-11-29 on ADR-2877 point 10): set-outlet cuts
// the outlet on off and reboot and holds what it feeds, but restores it on on
// and holds nothing. disruptive_when is {"param": <name>, "in": [<values>]}:
// a delivery holds when the issue's param is one of the values, and a
// disruptive type with no condition holds on every issue, as before.

// disruptiveWhen is a command type's hold condition.
type disruptiveWhen struct {
	Param string            `json:"param"`
	In    []json.RawMessage `json:"in"`
}

func parseDisruptiveWhen(raw json.RawMessage) (*disruptiveWhen, error) {
	if len(bytes.TrimSpace(raw)) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, nil
	}
	var w disruptiveWhen
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&w); err != nil {
		return nil, fmt.Errorf("%w: disruptive_when is {param, in}: %w", ErrCommandTypeInvalid, err)
	}
	return &w, nil
}

// checkDisruptiveWhen holds a command type's hold condition to the type: only
// on a disruptive type, naming a param its params_schema declares and
// requires, and values each one the param's own schema allows.
func checkDisruptiveWhen(schema []byte, disruptive bool, raw json.RawMessage) error {
	w, err := parseDisruptiveWhen(raw)
	if err != nil || w == nil {
		return err
	}
	if !disruptive {
		return fmt.Errorf("%w: disruptive_when is only for a disruptive type: it says which issues of one hold", ErrCommandTypeInvalid)
	}
	if w.Param == "" {
		return fmt.Errorf("%w: disruptive_when names no param", ErrCommandTypeInvalid)
	}
	if len(w.In) == 0 {
		return fmt.Errorf("%w: disruptive_when names no values (in); a type that never holds is not disruptive", ErrCommandTypeInvalid)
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
	prop, ok := s.Properties[w.Param]
	if !ok {
		return fmt.Errorf("%w: disruptive_when param %q is not a param of this command type (its params_schema declares no such property)", ErrCommandTypeInvalid, w.Param)
	}
	if !slices.Contains(s.Required, w.Param) {
		return fmt.Errorf("%w: disruptive_when param %q must be a required param, so every issue says whether it holds", ErrCommandTypeInvalid, w.Param)
	}
	for _, v := range w.In {
		if key.ValidateValue("json", v, prop) != nil {
			return fmt.Errorf("%w: disruptive_when value %s is not one param %q allows", ErrCommandTypeInvalid, v, w.Param)
		}
	}
	return nil
}

// disruptsWith reports whether one issue of a disruptive type holds: always
// with no condition, else when its param's value is one of the condition's,
// compared as JSON values (2 and 2.0 are one number).
func disruptsWith(raw json.RawMessage, params []byte) bool {
	w, err := parseDisruptiveWhen(raw)
	if err != nil {
		return true // a stored condition the gateway refused never lands; hold rather than not
	}
	if w == nil {
		return true
	}
	// Only a present value outside the list skips the hold: params that do
	// not parse or lack the param hold, since a hold not taken cuts power to
	// what nothing protects (the issue door refuses such params anyway).
	var m map[string]json.RawMessage
	if json.Unmarshal(params, &m) != nil {
		return true
	}
	got, ok := m[w.Param]
	if !ok {
		return true
	}
	var have any
	if json.Unmarshal(got, &have) != nil {
		return true
	}
	for _, v := range w.In {
		var want any
		if json.Unmarshal(v, &want) == nil && reflect.DeepEqual(have, want) {
			return true
		}
	}
	return false
}

// isDisruptiveWhenViolation reports the schema's backstop for a condition on a
// type that is not disruptive: a patch clearing disruptive under a condition
// trips it before the merged-row check.
func isDisruptiveWhenViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23514" && pgErr.ConstraintName == "command_type_disruptive_when_check"
}
