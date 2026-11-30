package storage

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// A disruptive command type can hold only for some values of one param
// (#2891, the architect's ruling of 2026-11-29): disruptive_when names a
// param its params_schema declares and requires and the values (in) that
// hold, each one the param's schema allows, and only on a disruptive type.
// No condition is always fine, and a disruptive type without one holds on
// every issue as before.
func TestCheckDisruptiveWhen(t *testing.T) {
	t.Parallel()
	const schema = `{"type": "object", "required": ["outlet", "state"], "properties": {
		"outlet": {"type": "integer"}, "state": {"type": "string", "enum": ["on", "off", "reboot"]}, "note": {"type": "string"}}}`
	for _, tc := range []struct {
		name, schema string
		disruptive   bool
		when         string
		refused      string
	}{
		{"none", schema, true, "", ""},
		{"none on a type that is not disruptive", schema, false, "", ""},
		{"off and reboot", schema, true, `{"param": "state", "in": ["off", "reboot"]}`, ""},
		{"one value", schema, true, `{"param": "state", "in": ["off"]}`, ""},
		{"on a type that is not disruptive", schema, false, `{"param": "state", "in": ["off"]}`, "disruptive_when is only for a disruptive type"},
		{"a param the schema lacks", schema, true, `{"param": "mode", "in": ["off"]}`, `disruptive_when param "mode" is not a param`},
		{"a param it does not require", schema, true, `{"param": "note", "in": ["x"]}`, `disruptive_when param "note" must be a required param`},
		{"a value the param refuses", schema, true, `{"param": "state", "in": ["off", "cycle"]}`, `disruptive_when value "cycle" is not one param "state" allows`},
		{"no values", schema, true, `{"param": "state", "in": []}`, "disruptive_when names no values"},
		{"no param", schema, true, `{"in": ["off"]}`, "disruptive_when names no param"},
		{"not an object", schema, true, `["off"]`, "disruptive_when is {param, in}"},
	} {
		err := checkDisruptiveWhen([]byte(tc.schema), tc.disruptive, json.RawMessage(tc.when))
		switch {
		case tc.refused == "" && err != nil:
			t.Errorf("%s: refused: %v", tc.name, err)
		case tc.refused != "" && (!errors.Is(err, ErrCommandTypeInvalid) || !strings.Contains(err.Error(), tc.refused)):
			t.Errorf("%s: err = %v, want a refusal containing %q", tc.name, err, tc.refused)
		}
	}
}

// disruptsWith is whether one issue's params meet its type's condition: its
// param's value is one of the condition's, compared as JSON values (2 and 2.0
// are one number). No condition always disrupts, and so do params that do not
// parse or lack the param: only a present value outside the list skips the
// hold, since a hold not taken cuts power to what nothing protects.
func TestDisruptsWith(t *testing.T) {
	t.Parallel()
	when := json.RawMessage(`{"param": "state", "in": ["off", "reboot"]}`)
	for _, tc := range []struct {
		when, params string
		want         bool
	}{
		{"", `{"state": "on"}`, true},
		{string(when), `{"outlet": 2, "state": "off"}`, true},
		{string(when), `{"outlet": 2, "state": "reboot"}`, true},
		{string(when), `{"outlet": 2, "state": "on"}`, false},
		{string(when), `{"outlet": 2}`, true},
		{string(when), `not json`, true},
		{string(when), ``, true},
		{`{"param": "level", "in": [2]}`, `{"level": 2.0}`, true},
		{`{"param": "level", "in": [2]}`, `{"level": "2"}`, false},
	} {
		if got := disruptsWith(json.RawMessage(tc.when), []byte(tc.params)); got != tc.want {
			t.Errorf("when %s, params %s: disrupts = %v, want %v", tc.when, tc.params, got, tc.want)
		}
	}
}
