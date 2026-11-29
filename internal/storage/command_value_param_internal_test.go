package storage

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// A command type whose intended value is one of its params names that param
// (#2891, the architect's ruling of 2026-11-29): one its params_schema
// declares and requires, other than its instance param, on a type with a
// target, and whose every value the target accepts: an enumerated param each
// member of which validates against the target, or, for a target with no
// validation, a param typed as the target's data type. Anything else is
// refused naming the param, and no declaration is always fine.
func TestCheckValueParam(t *testing.T) {
	t.Parallel()
	state := func(param string) string {
		return `{"type": "object", "required": ["outlet", "state"], "properties": {"outlet": {"type": "integer"}, "state": ` + param + `}}`
	}
	onOff := valueTarget{Lane: "property", DataType: "string", Validation: json.RawMessage(`{"enum": ["on", "off"]}`)}
	text := valueTarget{Lane: "property", DataType: "string"}
	flag := valueTarget{Lane: "property", DataType: "bool"}
	level := valueTarget{Lane: "metric", DataType: "float"}
	for _, tc := range []struct {
		name, schema, param string
		target              valueTarget
		refused             string
	}{
		{"none declared", "", "", valueTarget{}, ""},
		{"none declared beside a target", state(`{"type": "string"}`), "", onOff, ""},
		{"an enum the target admits", state(`{"type": "string", "enum": ["on", "off"]}`), "state", onOff, ""},
		{"an enum narrower than the target's", state(`{"enum": ["off"]}`), "state", onOff, ""},
		{"a typed string on an unvalidated string", state(`{"type": "string"}`), "state", text, ""},
		{"a boolean on a bool", state(`{"type": "boolean"}`), "state", flag, ""},
		{"a number on a metric", state(`{"type": "number", "minimum": 0}`), "state", level, ""},
		{"an enum of numbers on a metric", state(`{"enum": [0, 0.5, 1]}`), "state", level, ""},
		{"no target", state(`{"type": "string"}`), "state", valueTarget{}, `value_param "state" needs a target`},
		{"a param the schema lacks", state(`{"type": "string"}`), "mode", onOff, `value_param "mode" is not a param of this command type`},
		{"no schema at all", "", "state", onOff, `value_param "state" is not a param of this command type`},
		{"a param it does not require", `{"type": "object", "properties": {"state": {"enum": ["on"]}}}`, "state", onOff, `value_param "state" must be a required param`},
		{"the instance param", state(`{"type": "string"}`), "outlet", onOff, `value_param "outlet" is the instance_param`},
		{"an enum member the target refuses", state(`{"enum": ["on", "off", "cycle"]}`), "state", onOff, `value_param "state" may carry "cycle", which the target refuses`},
		{"an unenumerated param on a validated target", state(`{"type": "string"}`), "state", onOff, `value_param "state" must enumerate its values`},
		{"a number on a string", state(`{"type": "integer"}`), "state", text, `value_param "state" must be typed string`},
		{"an untyped param on an unvalidated target", state(`{}`), "state", text, `value_param "state" must be typed string`},
		{"a string on a metric", state(`{"type": "string"}`), "state", level, `value_param "state" must be typed number or integer`},
		{"an enum of text on a metric", state(`{"enum": ["high"]}`), "state", level, `value_param "state" may carry "high", which the target refuses`},
		{"a number on an integer metric", state(`{"type": "number"}`), "state", valueTarget{Lane: "metric", DataType: "int"}, `value_param "state" must be typed integer`},
		{"an integer on an integer metric", state(`{"type": "integer"}`), "state", valueTarget{Lane: "metric", DataType: "int"}, ""},
		{"an overlong name", state(`{"type": "string"}`), strings.Repeat("x", 65), onOff, "at most 64 characters"},
	} {
		err := checkValueParam([]byte(tc.schema), tc.param, "outlet", tc.target, nil)
		switch {
		case tc.refused == "" && err != nil:
			t.Errorf("%s: refused: %v", tc.name, err)
		case tc.refused != "" && (!errors.Is(err, ErrCommandTypeInvalid) || !strings.Contains(err.Error(), tc.refused)):
			t.Errorf("%s: err = %v, want a refusal containing %q", tc.name, err, tc.refused)
		}
	}
}

// valueFromParams is the intended value an issue carries in its value param,
// as the params wrote it (#2891); a missing one is a params refusal.
func TestValueFromParams(t *testing.T) {
	t.Parallel()
	got, err := valueFromParams(json.RawMessage(`{"outlet": 3, "state": "off"}`), "state")
	if err != nil || string(got) != `"off"` {
		t.Errorf("state off = %s (%v), want \"off\"", got, err)
	}
	got, err = valueFromParams(json.RawMessage(`{"level": 0.5}`), "level")
	if err != nil || string(got) != `0.5` {
		t.Errorf("level 0.5 = %s (%v), want 0.5", got, err)
	}
	if _, err := valueFromParams(json.RawMessage(`{"outlet": 3}`), "state"); !errors.Is(err, ErrCommandParamsInvalid) {
		t.Errorf("no state: err = %v, want a params refusal", err)
	}
	if _, err := valueFromParams(json.RawMessage(`{"state": null}`), "state"); !errors.Is(err, ErrCommandParamsInvalid) {
		t.Errorf("a null state: err = %v, want a params refusal", err)
	}
}

// A command type that always intends one value carries it as its
// intended_value (#2891, the architect's addition of 2026-11-29): only on a
// type with a target, never beside a value_param, and a value the target
// accepts. None is always fine.
func TestCheckIntendedValue(t *testing.T) {
	t.Parallel()
	onOff := valueTarget{Lane: "property", DataType: "string", Validation: json.RawMessage(`{"enum": ["on", "off"]}`)}
	level := valueTarget{Lane: "metric", DataType: "float"}
	for _, tc := range []struct {
		name, value, valueParam string
		target                  valueTarget
		refused                 string
	}{
		{"none", "", "", valueTarget{}, ""},
		{"none beside a value param", "", "state", onOff, ""},
		{"a value the target accepts", `"off"`, "", onOff, ""},
		{"a number on a metric", `0.5`, "", level, ""},
		{"no target", `"off"`, "", valueTarget{}, "intended_value needs a target"},
		{"beside a value param", `"off"`, "state", onOff, "intended_value and value_param are exclusive"},
		{"a value outside the target's enum", `"cycle"`, "", onOff, `intended_value "cycle" is not a value the target accepts`},
		{"text on a metric", `"high"`, "", level, `intended_value "high" is not a value the target accepts`},
		{"not JSON", `off`, "", onOff, "intended_value is not JSON"},
	} {
		err := checkIntendedValue(json.RawMessage(tc.value), tc.valueParam, tc.target)
		switch {
		case tc.refused == "" && err != nil:
			t.Errorf("%s: refused: %v", tc.name, err)
		case tc.refused != "" && (!errors.Is(err, ErrCommandTypeInvalid) || !strings.Contains(err.Error(), tc.refused)):
			t.Errorf("%s: err = %v, want a refusal containing %q", tc.name, err, tc.refused)
		}
	}
}
