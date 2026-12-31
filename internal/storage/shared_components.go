package storage

import (
	"context"
	"errors"
	"fmt"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/jackc/pgx/v5"
)

// A component in more than one system belongs to everyone who works on one of
// them (ADR-4464). Any of them may edit it, send it commands, and take it out of
// their own system. Deleting or moving it changes the other systems too, so that
// takes the right to do it on every system it is in. Every write that deletes or
// moves a component asks here; TestEveryWriteThatDeletesOrMovesAComponentAsks
// holds each to it.

// ErrSharedComponent refuses a move that brings along a component that is also
// in a system the caller does not hold that right on. ErrSharedDelete and
// ErrSharedMove are the same refusal for the one component the caller asked to
// delete or move. None names a system: the caller may not be able to open it.
var (
	ErrSharedComponent = errors.New("a component that would move too is in more than one system, and you do not have the right to move it on every one of them. Someone who does can make this change")
	ErrSharedDelete    = errors.New("this component is in more than one system, and you do not have the right to delete it on every one of them. You can still take it out of your own system")
	ErrSharedMove      = errors.New("this component is in more than one system, and you do not have the right to move it on every one of them. You can still take it out of your own system")
)

// ErrMoveBeyondReach is a move to a place the caller's right to move does not
// reach. Moving takes the right at both ends.
var ErrMoveBeyondReach = errors.New("you do not have the right to move things there. Someone who holds it at both ends can make this move")

// sharedBeyondReach is which of components are in more than one system, with one
// of those outside set, the scope of the right to delete or move a component.
// What counts is the systems the right covers the components of, so a grant on
// the component itself, or on where it is placed, is not enough. It is one
// statement, however many components there are.
func sharedBeyondReach(ctx context.Context, q querier, components []string, set scope.Set) (map[string]bool, error) {
	out := map[string]bool{}
	if set.All || len(components) == 0 {
		return out, nil
	}
	f := newReadFilter(systemTable, scope.Set{LocationIDs: set.LocationIDs, SelfIDs: set.SystemIDs}, 2)
	ids, err := queryIDs(ctx, q, f.With+`select distinct m.upstream_component_id::text from membership_relationship m
		where m.upstream_component_id = any($1::uuid[]) and not `+f.Pred("m.downstream_system_id")+`
		  and exists (select 1 from membership_relationship o
			where o.upstream_component_id = m.upstream_component_id and o.downstream_system_id <> m.downstream_system_id)`,
		append([]any{uuidRoots(components)}, f.Args...)...)
	if err != nil {
		return nil, fmt.Errorf("storage: read the systems a component is in: %w", err)
	}
	for _, id := range ids {
		out[id] = true
	}
	return out, nil
}

// refuseShared refuses a delete or a move of the component id, and of those it
// brings along, when any is in a system that set, the scope of that right, does
// not cover. refusal is the answer when it is id itself.
func refuseShared(ctx context.Context, q querier, id string, along []string, set scope.Set, refusal error) error {
	beyond, err := sharedBeyondReach(ctx, q, append([]string{id}, along...), set)
	if err != nil {
		return err
	}
	if beyond[id] {
		return refusal
	}
	if len(beyond) > 0 {
		return ErrSharedComponent
	}
	return nil
}

// refuseSharedAlong is that check for the components a system or a location
// brings with it when it moves: brings reads them, and the right is the caller's
// own to move components. A caller who may move them all costs no read.
func refuseSharedAlong(ctx context.Context, tx pgx.Tx, brings func() (components, systems []string, err error)) error {
	rights, err := placeRightsOf(ctx)
	if err != nil {
		return err
	}
	if rights.MoveComponents.All {
		return nil
	}
	components, _, err := brings()
	if err != nil {
		return err
	}
	beyond, err := sharedBeyondReach(ctx, tx, components, rights.MoveComponents)
	if err == nil && len(beyond) > 0 {
		return ErrSharedComponent
	}
	return err
}

// SharedBeyondReach is sharedBeyondReach for a page of components, so the
// console can leave out a delete the server would refuse (see Gateway).
func (p *PG) SharedBeyondReach(ctx context.Context, components []string, set scope.Set) (map[string]bool, error) {
	return sharedBeyondReach(ctx, p.pool, components, set)
}

// requireRightAtNewPlace refuses a move, once it is made, that takes the row id
// of table out of the caller's right to move it. A grant on the row itself, or on
// one it is inside, goes with it wherever it is placed. A right that comes from
// where the row sits has to hold at the new place too: location is the one the
// move named, nil when it named none and empty when it cleared it.
func requireRightAtNewPlace(ctx context.Context, tx pgx.Tx, table scopeTable, id string, location *string, action scope.Set) error {
	if action.All {
		return nil
	}
	own := action
	own.LocationIDs, own.SystemIDs = nil, nil
	ok, err := inScopeTree(ctx, tx, table, id, own)
	if err != nil || ok {
		return err
	}
	if location != nil && *location != "" {
		ok, err = placeAdmits(ctx, tx, *location, action)
	} else {
		ok, err = inScopeTree(ctx, tx, table, id, action)
	}
	if err == nil && !ok {
		return ErrMoveBeyondReach
	}
	return err
}
