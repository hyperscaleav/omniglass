package api

import (
	"slices"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// What comes through a relationship follows its type's behaviors, so the
// card's "Comes through" column says values and commands for manages and
// values alone for schedules (#3739).
func TestComesThroughFollowsTheTypesBehaviors(t *testing.T) {
	t.Parallel()
	for name, want := range map[string][]string{"manages": {"values", "commands"}, "schedules": {"values"}} {
		ty, ok := relationship.ByName(name)
		if !ok {
			t.Fatalf("no %s type", name)
		}
		if got := comesThrough(ty); !slices.Equal(got, want) {
			t.Errorf("%s comes through %v, want %v", name, got, want)
		}
	}
	if got := comesThrough(relationship.Type{}); got == nil || len(got) != 0 {
		t.Errorf("a type that passes nothing on = %#v, want an empty list, never null", got)
	}
}

// A refused link names each component or system once: both ends where both lack
// something, and any one of a record's matches where it has several.
func TestLinkRefusalNamesEachThingOnce(t *testing.T) {
	t.Parallel()
	const edit, send = "component:update", "command:issue"
	lack := func(end, kind, name string, perms ...string) (out []storage.MissingRight) {
		for _, p := range perms {
			out = append(out, storage.MissingRight{LinkRight: storage.LinkRight{End: end, Permission: p}, On: storage.MatchedThing{Kind: kind, Name: name}})
		}
		return out
	}
	up := func(name string, perms ...string) []storage.MissingRight {
		return lack("upstream", "component", name, perms...)
	}
	down := func(name string, perms ...string) []storage.MissingRight {
		return lack("downstream", "component", name, perms...)
	}
	for want, missing := range map[string][][]storage.MissingRight{
		"command:issue on sw too":                                               {up("sw", send)},
		"component:update and command:issue on sw too":                          {up("sw", edit, send)},
		"component:update and command:issue on both sw and cam":                 {up("sw", edit, send), down("cam", edit, send)},
		"command:issue on sw, and component:update on cam":                      {up("sw", send), down("cam", edit)},
		"component:update on ucc, and system:update on the system east":         {up("ucc", edit), lack("downstream", "system", "east", "system:update")},
		"component:update and command:issue on a or b":                          {down("a", edit, send), down("b", edit, send)},
		"command:issue on ucc, and component:update on a or command:issue on b": {up("ucc", send), down("a", edit), down("b", send)},
		"component:update and command:issue on twin too":                        {down("twin", edit, send), down("twin", edit, send)},
	} {
		if got := linkRefusal(&storage.LinkRightsError{Missing: slices.Concat(missing...)}).Error(); got != "you need "+want+". Ask for a grant that covers it." {
			t.Errorf("got %q, want it to say %q", got, want)
		}
	}
}
