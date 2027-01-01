package storage

import (
	"slices"
	"testing"
)

func TestValuesRead(t *testing.T) {
	t.Parallel()
	const base = `{"polls":[{"name":"status","schedule":{"every":"30s"},"emits":[{"name":"a"},{"name":"b"}]}],"listeners":[{"emits":[{"name":"c"}]}]}`
	for _, tc := range []struct {
		name, spec string
		same       bool
	}{
		{"polled less often", `{"polls":[{"name":"status","schedule":{"every":"60s"},"emits":[{"name":"b"},{"name":"a"}]}],"listeners":[{"emits":[{"name":"c"}]}]}`, true},
		{"one value read by another function", `{"polls":[{"name":"s2","emits":[{"name":"a"},{"name":"b"},{"name":"c"}]}]}`, true},
		{"a poll's value dropped", `{"polls":[{"name":"status","emits":[{"name":"a"}]}],"listeners":[{"emits":[{"name":"c"}]}]}`, false},
		{"a listener dropped", `{"polls":[{"name":"status","emits":[{"name":"a"},{"name":"b"}]}]}`, false},
		{"a value added", `{"polls":[{"name":"status","emits":[{"name":"a"},{"name":"b"},{"name":"d"}]}],"listeners":[{"emits":[{"name":"c"}]}]}`, false},
		{"a poll now reads a table", `{"polls":[{"name":"status","records":"rows","emits":[{"name":"a"},{"name":"b"}]}],"listeners":[{"emits":[{"name":"c"}]}]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			was, ok := valuesRead([]byte(base))
			is, ok2 := valuesRead([]byte(tc.spec))
			if !ok || !ok2 {
				t.Fatal("a spec did not read")
			}
			if got := slices.Equal(was, is); got != tc.same {
				t.Errorf("same values = %v, want %v (%v then %v)", got, tc.same, was, is)
			}
		})
	}
}
