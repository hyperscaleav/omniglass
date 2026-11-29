package storage

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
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
