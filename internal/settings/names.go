package settings

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
)

// A start-up message never shows a name the operator typed: it may be a value
// written in the wrong place, and so a secret. It shows a section's, a
// setting's or a field's own name, and points at anything else by its line.

// childType is the type under key in a value of type t (nil when unknown), and
// the field's own name when key is one, matched in any capitals as the decoder
// matches it. A map's keys are whatever the operator typed, so none is own.
func childType(t reflect.Type, key string) (reflect.Type, string) {
	switch {
	case t == nil:
	case t.Kind() == reflect.Map:
		return t.Elem(), ""
	case t.Kind() == reflect.Struct:
		for i := range t.NumField() {
			if f := t.Field(i); strings.EqualFold(jsonName(f), key) {
				return f.Type, jsonName(f)
			}
		}
	}
	return nil, ""
}

// fieldNames are the own names of a struct type's fields.
func fieldNames(t reflect.Type) []string {
	var out []string
	if t != nil && t.Kind() == reflect.Struct {
		for i := range t.NumField() {
			out = append(out, jsonName(t.Field(i)))
		}
	}
	return out
}

// place is how a message points at a typed name: its line, when it is known.
func place(line int) string {
	if line == 0 {
		return "a name here"
	}
	return fmt.Sprintf("line %d", line)
}

// didYouMean offers the real name a typed one is a near miss of, or nothing.
func didYouMean(typed string, names []string) string {
	best, at := "", 3
	for _, name := range slices.Sorted(slices.Values(names)) {
		// Under half the name, so a short one is not offered for any word.
		if d := distance(strings.ToLower(typed), name); d < at && 2*d < len(name) {
			best, at = name, d
		}
	}
	if best == "" {
		return ""
	}
	return ", did you mean " + best + "?"
}

// distance is the number of single-letter edits between two names.
func distance(a, b string) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := 1; i <= len(a); i++ {
		corner := row[0]
		row[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			corner, row[j] = row[j], min(row[j]+1, row[j-1]+1, corner+cost)
		}
	}
	return row[len(b)]
}
