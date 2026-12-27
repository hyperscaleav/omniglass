package storage

import (
	"reflect"
	"strings"
	"testing"
)

func TestTargetHost(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"10.0.0.5:80": "10.0.0.5",
		"10.0.0.5":    "10.0.0.5",
		"[::1]:161":   "::1",
		"host.lan:22": "host.lan",
		"":            "",
	} {
		if got := TargetHost(in); got != want {
			t.Errorf("TargetHost(%q) = %q, want %q", in, got, want)
		}
	}
}

// Who answers at an address is decided over every device, so a caller who
// cannot see that one is not told the next in line answers instead (ADR-4076).
func TestFoldAliasesNamesAnOwnerTheCallerCannotSee(t *testing.T) {
	t.Parallel()
	devs := []SimDevice{
		{ComponentID: "1", Name: "panel", Label: "Front panel", Address: "127.60.0.2"},
		{ComponentID: "2", Name: "aimed", Address: "127.60.0.2"},
		{ComponentID: "3", Name: "also-aimed", Address: "127.60.0.2"},
		{ComponentID: "4", Name: "bare"},
		{ComponentID: "5", Name: "bare-too"},
	}
	panel := SimAlias{ComponentID: "1", Name: "panel", Label: "Front panel"}
	for name, c := range map[string]struct {
		visible string
		want    []SimDevice
	}{
		"all": {"12345", []SimDevice{
			{ComponentID: "1", Name: "panel", Label: "Front panel", Address: "127.60.0.2", Aliases: []SimAlias{{ComponentID: "2", Name: "aimed"}, {ComponentID: "3", Name: "also-aimed"}}},
			{ComponentID: "4", Name: "bare"}, {ComponentID: "5", Name: "bare-too"}}},
		"the owner hidden": {"23", []SimDevice{
			{ComponentID: "2", Name: "aimed", Address: "127.60.0.2", AnsweredBy: &panel},
			{ComponentID: "3", Name: "also-aimed", Address: "127.60.0.2", AnsweredBy: &panel}}},
		"an alias hidden": {"13", []SimDevice{
			{ComponentID: "1", Name: "panel", Label: "Front panel", Address: "127.60.0.2", Aliases: []SimAlias{{ComponentID: "3", Name: "also-aimed"}}}}},
		"none": {"", []SimDevice{}},
	} {
		got := foldAliases(devs, func(id string) bool { return strings.Contains(c.visible, id) })
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
	}
}
