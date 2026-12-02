package cli

import (
	"strings"
	"testing"
)

// A collection lists and an item gets (#2324): `system health list` is the bulk
// read of every system's health and `<noun> health get <name>` reads one, so a
// guessed `list` on the group works. The generator names a GET on a path whose
// last segment is not a parameter a list, which made the per-item health reads
// `list <name>` and left the bulk read as the bare `system health`.
func TestHealthReadsFollowTheListAndGetVerbs(t *testing.T) {
	root := Root("test")

	list, _, err := root.Find([]string{"system", "health", "list"})
	if err != nil || list.Name() != "list" || list.Parent().Name() != "health" {
		t.Fatalf("system health list: found %q, err %v; want the bulk read as the list verb", list.CommandPath(), err)
	}
	if err := list.Args(list, nil); err != nil {
		t.Errorf("system health list with no argument: %v, want the bulk read to take none", err)
	}
	if !strings.Contains(list.Long, "every system") {
		t.Errorf("system health list is not the bulk read: %q", list.Short)
	}

	for _, noun := range []string{"system", "location", "component"} {
		get, _, err := root.Find([]string{noun, "health", "get"})
		if err != nil || get.Name() != "get" || get.Parent().Name() != "health" {
			t.Errorf("%s health get: found %q, err %v; want the one-item read as the get verb", noun, get.CommandPath(), err)
			continue
		}
		if err := get.Args(get, nil); err == nil {
			t.Errorf("%s health get with no name: accepted, want it to need the name", noun)
		}
		if err := get.Args(get, []string{"x"}); err != nil {
			t.Errorf("%s health get x: %v", noun, err)
		}
	}

	// The one-item reads of a location and a component are no longer lists.
	for _, noun := range []string{"location", "component"} {
		if c, _, _ := root.Find([]string{noun, "health", "list"}); c != nil && c.Name() == "list" {
			t.Errorf("%s health list still exists; the item read is health get", noun)
		}
	}
}
