package storage_test

import (
	"context"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// relate makes a relationship of a type between two components, as the lab
// seed does, on an instance of the upstream ("" for none). A signal carries
// media.
func relate(t testing.TB, gw storage.Gateway, relType, downstream, upstream, instance string) *storage.Relationship {
	t.Helper()
	spec := storage.RelationshipSpec{Type: relType, UpstreamKind: "component", Upstream: upstream, UpstreamInstance: instance,
		DownstreamKind: "component", Downstream: downstream, By: relationship.BySeed}
	if relType == "signal" {
		spec.Carries = "media"
	}
	r, err := gw.CreateRelationship(context.Background(), "", spec, allRelScopes())
	if err != nil {
		t.Fatalf("make a %s relationship from %s to %s: %v", relType, upstream, downstream, err)
	}
	return r
}

// unrelate ends every live relationship of a type between two components.
func unrelate(t testing.TB, gw storage.Gateway, relType, downstream, upstream string) {
	t.Helper()
	ctx := context.Background()
	l, err := gw.ListRelationships(ctx, storage.RelationshipFilter{Type: relType, UpstreamKind: "component", Upstream: upstream,
		DownstreamKind: "component", Downstream: downstream}, allRelScopes())
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Relationships) == 0 {
		t.Fatalf("no live %s relationship from %s to %s", relType, upstream, downstream)
	}
	for _, r := range l.Relationships {
		if err := gw.EndRelationship(ctx, "", r.ID, allRelScopes()); err != nil {
			t.Fatal(err)
		}
	}
}
