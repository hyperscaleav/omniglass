package api

import (
	"slices"
	"strings"
	"testing"
)

func TestZeroByteFields(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, body string
		want       []string
	}{
		{"clean", `{"label":"ab"}`, nil},
		{"value", `{"label":"a\u0000b"}`, []string{"body.label"}},
		{"nested and listed", `{"requests":[{"label":"ok"},{"tags":{"room":"\u0000"}}]}`, []string{"body.requests[1].tags.room"}},
		{"key", `{"tags":{"a\u0000":1}}`, []string{`body.tags.a\u0000`}},
		{"bare string", `"\u0000"`, []string{"body"}},
		{"escaped backslash is text", `{"label":"a\\u0000b"}`, nil},
		{"an earlier duplicate key still counts", `{"t":{"a":"\u0000"},"t":{}}`, []string{"body.t.a"}},
		{"not JSON", `{"label":"\u0000"`, nil},
		{"capped", "[" + strings.Repeat(`"\u0000",`, 20) + `1]`, []string{
			"body[0]", "body[1]", "body[2]", "body[3]", "body[4]", "body[5]", "body[6]", "body[7]", "body[8]", "body[9]"}},
	}
	for _, c := range cases {
		if got := zeroByteFields([]byte(c.body)); !slices.Equal(got, c.want) {
			t.Errorf("%s: zeroByteFields = %q, want %q", c.name, got, c.want)
		}
	}
}
