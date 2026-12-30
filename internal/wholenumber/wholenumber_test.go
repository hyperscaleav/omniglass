package wholenumber

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestTooLarge(t *testing.T) {
	t.Parallel()
	for n, want := range map[string]bool{
		"0": false, "-0": false, "9007199254740991": false, "-9007199254740991": false,
		"9007199254740992": true, "-9007199254740992": true, "9223372036854775808": true,
		"123456789012345678901234567890": true,
		// A decimal is read as it always was.
		"9007199254740993.0": false, "1e20": false, "1.5": false,
		"": false, "-": false, "abc": false,
	} {
		if got := TooLarge(n); got != want {
			t.Errorf("TooLarge(%q) = %v, want %v", n, got, want)
		}
	}
}

func TestDecode(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"9007199254740993":            "9007199254740993",
		"-9007199254740993":           "-9007199254740993",
		`{"a":[9007199254740993,1]}`:  `{"a":[9007199254740993,1]}`,
		`[9007199254740991,1.50,1e3]`: `[9007199254740991,1.5,1000]`,
		`"9007199254740993"`:          `"9007199254740993"`,
		`[1e20,9007199254740993.0]`:   `[1e20,9007199254740993.0]`,
		`[0.1234567890123456789,1]`:   `[0.12345678901234568,1]`,
		`{"a":30,"b":null,"c":true}`:  `{"a":30,"b":null,"c":true}`,
	} {
		v, err := Decode([]byte(in))
		if err != nil {
			t.Fatalf("Decode(%s): %v", in, err)
		}
		out, err := json.Marshal(v)
		if err != nil || string(out) != want {
			t.Errorf("Decode(%s) marshals %s (%v), want %s", in, out, err, want)
		}
	}
	for _, bad := range []string{"", "HDMI1", "30 31", "1e400", `{"a":9007199254740993`} {
		if v, err := Decode([]byte(bad)); err == nil {
			t.Errorf("Decode(%q) = %v, want an error", bad, v)
		}
	}
}

// DecodeWhole keeps a large whole number and nothing else: a decimal is stored
// as it always was.
func TestDecodeWhole(t *testing.T) {
	t.Parallel()
	v, err := DecodeWhole([]byte(`[-9007199254740993,1e20,9007199254740993.0,1.50]`))
	if err != nil {
		t.Fatal(err)
	}
	const want = `[-9007199254740993,100000000000000000000,9007199254740992,1.5]`
	if out, err := json.Marshal(v); err != nil || string(out) != want {
		t.Errorf("marshals %s (%v), want %s", out, err, want)
	}
}

func TestChanges(t *testing.T) {
	t.Parallel()
	for n, want := range map[string]bool{
		"9007199254740991": false, "9007199254740992": false, "9007199254740993": true,
		"100000000000000000000": false, "-1000000000000000000000": false, "1152921504606847000": false,
		"1152921504606846976": true, "123456789012345678901234567890": true,
		"1" + strings.Repeat("0", 400): true, "1.5": false, "1e20": false,
	} {
		if got := Changes(n); got != want {
			t.Errorf("Changes(%q) = %v, want %v", n, got, want)
		}
	}
}
