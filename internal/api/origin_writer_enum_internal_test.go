package api

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/valueorigin"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// enumTag is the values a body's field names in its enum tag, sorted.
func enumTag[T any](t *testing.T, field string) []string {
	t.Helper()
	f, ok := reflect.TypeFor[T]().FieldByName(field)
	if !ok {
		t.Fatalf("no field %s", field)
	}
	return slices.Sorted(slices.Values(strings.Split(f.Tag.Get("enum"), ",")))
}

// The API spells its enums in struct tags, which Huma reads for the OpenAPI, so
// each is checked against the code that decides the values: a kind or a class
// added in one place and not the other fails (#4196).
func TestValueOriginKindEnumIsTheRegistry(t *testing.T) {
	t.Parallel()
	var want []string
	for _, k := range valueorigin.Kinds() {
		want = append(want, string(k))
	}
	slices.Sort(want)
	if got := enumTag[valueOriginBody](t, "Kind"); !slices.Equal(got, want) {
		t.Errorf("the kind enum is %v, the registry %v", got, want)
	}
}

// An event type can be in any writer class. A metric or property type is never
// in the two that hold only events.
func TestWriterClassEnumsAreTheRegistry(t *testing.T) {
	t.Parallel()
	var events, samples []string
	for _, c := range writerclass.Classes() {
		events = append(events, string(c))
		if c != writerclass.CommandLifecycle && c != writerclass.AlarmLifecycle {
			samples = append(samples, string(c))
		}
	}
	slices.Sort(events)
	slices.Sort(samples)
	for _, tc := range []struct {
		body      string
		got, want []string
	}{
		{"event type", enumTag[eventTypeBody](t, "WriterClass"), events},
		{"metric type", enumTag[metricTypeBody](t, "WriterClass"), samples},
		{"property type", enumTag[propertyBody](t, "WriterClass"), samples},
	} {
		if !slices.Equal(tc.got, tc.want) {
			t.Errorf("the %s writer_class enum is %v, the registry %v", tc.body, tc.got, tc.want)
		}
	}
}
