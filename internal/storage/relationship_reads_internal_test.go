package storage

import (
	"maps"
	"slices"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/relationship"
)

// A type with no read of its own would list nothing.
func TestEveryRelationshipTypeHasItsRead(t *testing.T) {
	t.Parallel()
	got := slices.Sorted(maps.Keys(relationshipReads))
	want := relationship.Names()
	if !slices.Equal(got, want) {
		t.Errorf("reads for %v, want the catalog's types %v", got, want)
	}
}
