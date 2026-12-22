package storage

import (
	"maps"
	"slices"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/relationship"
)

// A type added to the catalog with no read of its own would list nothing.
func TestEveryRelationshipTypeHasItsRead(t *testing.T) {
	t.Parallel()
	got, want := slices.Sorted(maps.Keys(relationshipReads)), slices.Sorted(slices.Values(relationship.Names()))
	if !slices.Equal(got, want) {
		t.Errorf("reads for %v, want the catalog's %v", got, want)
	}
}
