package storagetest

import (
	"context"

	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// Link is what a component depends on, for a test that only needs the
// dependency: a connection of Kind from Upstream's Port, or, for
// storage.DependencyHost, a host link.
type Link struct{ Upstream, Kind, Port string }

// LinkScopes is every right a link takes, over the same components.
func LinkScopes(all scope.Set) storage.RelationshipScopes {
	return storage.RelationshipScopes{ComponentRead: all, ComponentUpdate: all, ComponentCommand: all, SystemRead: all, SystemUpdate: all}
}

// Connect makes the link that says comp depends on l.Upstream, and
// returns the connection; a host link is not one and returns nil.
func Connect(ctx context.Context, gw storage.Gateway, actor, comp string, l Link, all scope.Set) (*storage.Relationship, error) {
	if l.Kind == storage.DependencyHost {
		_, err := gw.CreateComponentDependency(ctx, actor, comp, storage.ComponentDependencySpec{Upstream: l.Upstream, Kind: l.Kind}, all, all)
		return nil, err
	}
	return gw.CreateRelationship(ctx, actor, storage.RelationshipSpec{
		Type: relationship.TypeConnection, Kind: l.Kind, Upstream: l.Upstream, UpstreamInstance: l.Port,
		DownstreamKind: relationship.KindComponent, Downstream: comp, By: relationship.ByHand,
	}, LinkScopes(all))
}

// Disconnect ends the link of the kind from upstream to comp.
func Disconnect(ctx context.Context, gw storage.Gateway, actor, comp, kind, upstream string, all scope.Set) error {
	if kind == storage.DependencyHost {
		return gw.DeleteComponentDependency(ctx, actor, comp, kind, upstream, all, all)
	}
	l, err := gw.ListRelationships(ctx, storage.RelationshipFilter{Type: relationship.TypeConnection,
		UpstreamKind: relationship.KindComponent, Upstream: upstream, DownstreamKind: relationship.KindComponent, Downstream: comp}, LinkScopes(all))
	if err != nil {
		return err
	}
	for _, r := range l.Relationships {
		if r.Kind == kind {
			return gw.EndRelationship(ctx, actor, r.ID, LinkScopes(all))
		}
	}
	return storage.ErrRelationshipNotFound
}
