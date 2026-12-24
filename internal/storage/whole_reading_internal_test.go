package storage

import (
	"encoding/json"
	"testing"
)

// wholeReading is what a component reports for a key as one thing (#4039): its
// own reading, or its only instance's, never one port of many.
func TestWholeReading(t *testing.T) {
	t.Parallel()
	v := func(instance, source, value, managedBy string) CurrentValue {
		return CurrentValue{Instance: instance, Source: source, Value: json.RawMessage(value), managedBy: managedBy}
	}
	for _, tc := range []struct {
		name   string
		want   string
		values []CurrentValue
		value  string // "" for none
		source string
		drift  bool
	}{
		{"nothing reported", "", nil, "", "", false},
		{"one value", "", []CurrentValue{v("", "https", `"SN1"`, "")}, `"SN1"`, "https", false},
		{"one instance", "", []CurrentValue{v("main", "https", `"SN1"`, "")}, `"SN1"`, "https", false},
		{"one per port", "", []CurrentValue{v("ge1", "snmp", `"02:01"`, ""), v("ge2", "snmp", `"02:02"`, "")}, "", "", false},
		{"its own beside its ports", "", []CurrentValue{v("ge1", "snmp", `"02:01"`, ""), v("", "snmp", `"02:00"`, "")}, `"02:00"`, "snmp", false},
		{"a typed value nothing disagrees with", `"SN1"`, []CurrentValue{v("", "https", `"SN1"`, "")}, `"SN1"`, "https", false},
		{"a typed value one observer disagrees with", `"SN1"`, []CurrentValue{v("", "https", `"SN1"`, ""), v("", "ucc/https", `"SN2"`, "c1")}, `"SN2"`, "ucc/https", true},
		// The platform read it last, but the component says the same itself.
		{"read by itself and through a platform", "", []CurrentValue{v("", "ucc/https", `"SN1"`, "c1"), v("", "https", `"SN1"`, "")}, `"SN1"`, "https", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var want json.RawMessage
			if tc.want != "" {
				want = json.RawMessage(tc.want)
			}
			got := wholeReading(want, tc.values)
			if tc.value == "" {
				if got != nil {
					t.Fatalf("got %+v, want none", got)
				}
				return
			}
			if got == nil || string(got.Value) != tc.value || got.source != tc.source || got.Drift != tc.drift {
				t.Fatalf("got %+v, want %s from %s, drift %v", got, tc.value, tc.source, tc.drift)
			}
		})
	}
}
