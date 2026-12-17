package storage

import (
	"maps"
	"slices"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/relationship"
)

// An open type with no read of its own would list nothing.
func TestEveryRelationshipTypeHasItsRead(t *testing.T) {
	t.Parallel()
	got := slices.Sorted(maps.Keys(relationshipReads))
	want := slices.DeleteFunc(relationship.Names(), func(name string) bool { return !relationship.Open(name) })
	if !slices.Equal(got, want) {
		t.Errorf("reads for %v, want the catalog's open types %v", got, want)
	}
}
