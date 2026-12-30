package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestJSONFlagKeepsLargeNumbers pins #4231: a JSON flag sends a whole number
// too large for a float64 digit for digit, and every other value as before.
func TestJSONFlagKeepsLargeNumbers(t *testing.T) {
	t.Parallel()
	var sent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		sent = string(b)
		_, _ = w.Write([]byte("{}"))
	}))
	defer srv.Close()

	for given, want := range map[string]string{
		"9007199254740993":               "9007199254740993",
		"-9007199254740993":              "-9007199254740993",
		"123456789012345678901234567890": "123456789012345678901234567890",
		`{"a":{"b":9007199254740993}}`:   `{"a":{"b":9007199254740993}}`,
		`[1,[9007199254740993]]`:         `[1,[9007199254740993]]`,
		`[1.50,1e3,30]`:                  `[1.5,1000,30]`,
		// A decimal stays one: written out in full it would be refused.
		"1e20":                    "1e20",
		"9007199254740993.0":      "9007199254740993.0",
		`{"a":[1e20,1e21,-2e18]}`: `{"a":[1e20,1e+21,-2e18]}`,
		"1e400":                   `"1e400"`,
		"HDMI1":                   `"HDMI1"`,
		`"30"`:                    `"30"`,
		"true":                    "true",
		"false":                   "false",
		"null":                    "null",
		"30 31":                   `"30 31"`,
	} {
		root := Root("test")
		root.SetOut(io.Discard)
		root.SetErr(io.Discard)
		root.SetArgs([]string{"variable", "create", "--server", srv.URL, "--token", "x",
			"--name", "a", "--value-type", "json", "--owner-kind", "platform", "--value", given})
		if err := root.Execute(); err != nil {
			t.Fatalf("%s: %v", given, err)
		}
		if !strings.Contains(sent, `"value":`+want+`,`) {
			t.Errorf("--value %s sent %s, want value %s", given, sent, want)
		}
	}
}

// `mcp call --args` is the other flag that takes JSON.
func TestMCPArgsKeepLargeNumbers(t *testing.T) {
	t.Parallel()
	got, err := toolArgs(`{"value":{"a":[9007199254740993,1.50]}}`)
	if err != nil {
		t.Fatal(err)
	}
	if out, _ := json.Marshal(got); string(out) != `{"value":{"a":[9007199254740993,1.5]}}` {
		t.Errorf("toolArgs sends %s", out)
	}
	for _, empty := range []string{"", "  ", "null"} {
		if got, err := toolArgs(empty); err != nil || got != nil {
			t.Errorf("toolArgs(%q) = %v, %v", empty, got, err)
		}
	}
	for _, bad := range []string{"[1]", "3", `"x"`, "{"} {
		if _, err := toolArgs(bad); err == nil {
			t.Errorf("toolArgs(%q) is accepted", bad)
		}
	}
}
