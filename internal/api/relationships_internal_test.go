package api

import (
	"slices"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/relationship"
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
