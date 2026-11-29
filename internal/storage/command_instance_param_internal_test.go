package storage

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// A command type that acts on one instance names the param that carries it
// (ADR-2877 point 9): one its params_schema declares, requires and types as a
// string or an integer, since an instance is one name. Anything else is
// refused naming the param, and no declaration is always fine.
func TestCheckInstanceParam(t *testing.T) {
	t.Parallel()
	const outlet = `{"type": "object", "required": ["outlet"], "properties": {"outlet": {"type": "integer", "minimum": 1}}}`
	for _, tc := range []struct {
		name, schema, param string
		refused             string
	}{
		{"none declared", "", "", ""},
		{"none declared beside a schema", outlet, "", ""},
		{"an integer it requires", outlet, "outlet", ""},
		{"a string it requires", `{"type": "object", "required": ["port"], "properties": {"port": {"type": "string"}}}`, "port", ""},
		{"an untyped param it requires", `{"type": "object", "required": ["port"], "properties": {"port": {}}}`, "port", ""},
		{"no schema at all", "", "outlet", `instance_param "outlet" is not a param of this command type`},
		{"a param the schema lacks", outlet, "channel", `instance_param "channel" is not a param of this command type`},
		{"a param it does not require", `{"type": "object", "properties": {"outlet": {"type": "integer"}}}`, "outlet", `instance_param "outlet" must be a required param`},
		{"an object param", `{"type": "object", "required": ["outlet"], "properties": {"outlet": {"type": "object"}}}`, "outlet", `instance_param "outlet" must be a string or an integer`},
		{"a number param", `{"type": "object", "required": ["outlet"], "properties": {"outlet": {"type": "number"}}}`, "outlet", `instance_param "outlet" must be a string or an integer`},
		{"too long a name", outlet, strings.Repeat("o", 65), "instance_param is a param name of at most 64 characters"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := checkInstanceParam([]byte(tc.schema), tc.param)
			if tc.refused == "" {
				if err != nil {
					t.Fatalf("refused: %v", err)
				}
				return
			}
			if !errors.Is(err, ErrCommandTypeInvalid) || !strings.Contains(err.Error(), tc.refused) {
				t.Fatalf("err = %v, want ErrCommandTypeInvalid saying %q", err, tc.refused)
			}
		})
	}
}

// An issue's instance is its declared param's value, as the series names it:
// an integer as its digits however the JSON spells it (an integer schema
// admits 2.0 and 20e-1, and the device switches outlet 2 for each, as the
// hold set reads it, #1653), a string as itself. A value that names no
// instance (absent, empty, or not a string or a whole number) is refused.
func TestInstanceFromParams(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, params string
		want         string
		refused      bool
	}{
		{"an integer", `{"outlet": 3}`, "3", false},
		{"a string", `{"outlet": "a1"}`, "a1", false},
		{"a large integer", `{"outlet": 4096}`, "4096", false},
		{"an integer spelled with a point", `{"outlet": 2.0}`, "2", false},
		{"an integer spelled with an exponent", `{"outlet": 20e-1}`, "2", false},
		{"a number past exact range", `{"outlet": 1e400}`, "", true},
		{"absent", `{"other": 1}`, "", true},
		{"no params", ``, "", true},
		{"an empty string", `{"outlet": ""}`, "", true},
		{"a fraction", `{"outlet": 3.5}`, "", true},
		{"a boolean", `{"outlet": true}`, "", true},
		{"an object", `{"outlet": {"n": 3}}`, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := instanceFromParams(json.RawMessage(tc.params), "outlet")
			if tc.refused {
				if !errors.Is(err, ErrCommandParamsInvalid) {
					t.Fatalf("instance = %q, err = %v, want ErrCommandParamsInvalid", got, err)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("instance = %q (%v), want %q", got, err, tc.want)
			}
		})
	}
}
