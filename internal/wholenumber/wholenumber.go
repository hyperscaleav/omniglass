// Package wholenumber holds the one rule for a whole number too large to work
// with. A JSON number read into a Go `any` is a float64, as it is in a browser
// and in a rule, and that holds every whole number only up to Limit. A larger
// one changes without a word (#4420, #4231).
package wholenumber

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strconv"
)

// Limit is the largest whole number a float64 holds with no neighbor sharing
// its spelling, the console's limit too (web/src/lib/whole_number.ts).
const Limit = 1<<53 - 1

// long matches a run of digits long enough to pass Limit, so a document
// without one is not read a second time.
var long = regexp.MustCompile(`[0-9]{16}`)

// MayHold reports whether a JSON document could hold a number past Limit.
func MayHold(doc []byte) bool { return long.Match(doc) }

// TooLarge reports a whole number past Limit, either side of zero. A number
// written with a point or an exponent is a decimal and is never too large.
func TooLarge(n string) bool {
	digits := n
	if len(digits) > 0 && digits[0] == '-' {
		digits = digits[1:]
	}
	if digits == "" {
		return false
	}
	for _, c := range []byte(digits) {
		if c < '0' || c > '9' {
			return false
		}
	}
	v, err := strconv.ParseInt(digits, 10, 64)
	return err != nil || v > Limit
}

// Changes reports a whole number that reading into a float64 and writing out in
// full would change. One past Limit that keeps its digits (100000000000000000000,
// what the server writes for 1e20) is not changed, so it can be sent back.
func Changes(n string) bool {
	if !TooLarge(n) {
		return false
	}
	f, err := strconv.ParseFloat(n, 64)
	return err != nil || strconv.FormatFloat(f, 'f', -1, 64) != n
}

// Decode is json.Unmarshal into an any, except that a number stays a
// json.Number, which marshals as it was written, when a float64 would not do: a
// whole number past Limit, or a decimal (1e20) that would be written back as a
// whole number past it. Every other number is a float64 as before, and what
// Unmarshal refuses is refused.
func Decode(doc []byte) (any, error) { return decode(doc, true) }

// DecodeWhole is Decode that keeps only a number written as a whole number past
// Limit, so every decimal is stored as it always was.
func DecodeWhole(doc []byte) (any, error) { return decode(doc, false) }

func decode(doc []byte, keepSpelling bool) (any, error) {
	var v any
	if err := json.Unmarshal(doc, &v); err != nil {
		return v, err
	}
	d := json.NewDecoder(bytes.NewReader(doc))
	d.UseNumber()
	if err := d.Decode(&v); err != nil {
		return nil, err
	}
	return narrow(v, keepSpelling), nil
}

// narrow makes every number that a float64 can stand for the float64 Unmarshal
// gives.
func narrow(v any, keepSpelling bool) any {
	switch t := v.(type) {
	case json.Number:
		if TooLarge(t.String()) {
			return t
		}
		f, _ := t.Float64() // Unmarshal already read it
		if out, _ := json.Marshal(f); keepSpelling && TooLarge(string(out)) {
			return t
		}
		return f
	case map[string]any:
		for k, e := range t {
			t[k] = narrow(e, keepSpelling)
		}
	case []any:
		for i, e := range t {
			t[i] = narrow(e, keepSpelling)
		}
	}
	return v
}
