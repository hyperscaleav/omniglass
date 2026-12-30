package api

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"
)

func TestLargeNumberFields(t *testing.T) {
	t.Parallel()
	type line struct {
		Count int             `json:"count"`
		Ratio float64         `json:"ratio"`
		Raw   json.RawMessage `json:"raw"`
		Value any             `json:"value,omitempty"`
	}
	type doc struct {
		line
		Lines []line           `json:"lines"`
		By    map[string]*line `json:"by"`
		List  []any            `json:"list"`
	}
	const big = "9007199254740993"
	cases := []struct {
		name, body string
		want       []string
	}{
		{"a typed field keeps its own reading", `{"count":` + big + `,"ratio":` + big + `,"raw":{"a":` + big + `}}`, nil},
		{"an any field", `{"value":` + big + `}`, []string{"body.value"}},
		{"deep in one", `{"value":{"a":[1,-` + big + `]}}`, []string{"body.value.a[1]"}},
		{"in a list, a map and a list of any", `{"lines":[{},{"value":` + big + `}],"by":{"x":{"value":` + big + `}},"list":[` + big + `]}`,
			[]string{"body.lines[1].value", "body.by.x.value", "body.list[0]"}},
		{"the field name in another case", `{"VALUE":` + big + `}`, []string{"body.VALUE"}},
		{"an earlier duplicate key still counts", `{"value":` + big + `,"value":1}`, []string{"body.value"}},
		{"an unknown field is Huma's to refuse", `{"nope":` + big + `}`, nil},
		{"text is text", `{"value":"` + big + `"}`, nil},
		{"a decimal is a decimal", `{"value":[9007199254740993.0,1e20,1.5]}`, nil},
		{"not JSON", `{"value":` + big, nil},
	}
	for _, c := range cases {
		if got := largeNumberFields([]byte(c.body), reflect.TypeFor[doc]()); !slices.Equal(got, c.want) {
			t.Errorf("%s: largeNumberFields = %q, want %q", c.name, got, c.want)
		}
	}
	if got := largeNumberFields([]byte(`{"a":`+big+`}`), nil); !slices.Equal(got, []string{"body.a"}) {
		t.Errorf("a body with no type: %q", got)
	}
}

// A number input is stored as text, so it keeps the digits it was sent with.
func TestInputScalarKeepsLargeNumbers(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"9007199254740993": "9007199254740993", "-9007199254740993": "-9007199254740993",
		"10161": "10161", "1e3": "1000", "1.50": "1.5", `"x"`: "x",
	} {
		var s inputScalar
		if err := json.Unmarshal([]byte(in), &s); err != nil || string(s) != want {
			t.Errorf("input %s = %q (%v), want %q", in, s, err, want)
		}
	}
}

// A push reads its own values, records included, so none of it is refused.
func TestPushIsNotRefusedForLargeNumbers(t *testing.T) {
	t.Parallel()
	const body = `[{"properties":[{"value":9007199254740993}],"events":[{"payload":{"id":9007199254740993}}]}]`
	if got := largeNumberFields([]byte(body), reflect.TypeFor[[]pushRecord]()); got != nil {
		t.Errorf("a push record is refused at %v", got)
	}
}
