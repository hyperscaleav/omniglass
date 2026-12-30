package storage

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/jackc/pgx/v5"
)

// Moving something needs the rights you would have over it after the move
// (#4446). Where a row sits decides which grants reach it, so every write that
// changes where a location, a system or a component sits, or which system it is
// under, asks watchPlaces before it writes and gained after, and is refused
// when the caller would hold a right over anything that moves that they do not
// hold now. TestEveryWriteThatChangesAPlaceIsWatched holds each such write to
// it. Making a row in a place moves nothing, so a create does not ask, but for
// a component made inside a system: joining the system is a change of access.

// ErrPlaceRights is a move that would give the caller rights over what moves.
// It names no row and no permission: some of what comes along may be out of
// the caller's sight.
var ErrPlaceRights = errors.New("this change would give you rights you do not hold now over something that moves. Someone who holds the same rights at both ends can make it")

// placeRightsKey is the context key of the caller's rights.
type placeRightsKey struct{}

// WithPlaceRights carries what the caller's own grants give them, asked for
// only by a write that changes a place. Like the real actor, it is the
// request's and not one route's, so the sign-in check sets it for every route
// and a new one cannot leave it out.
func WithPlaceRights(ctx context.Context, rights func() (scope.Rights, error)) context.Context {
	return context.WithValue(ctx, placeRightsKey{}, rights)
}

// placeRightsGiven settles the rights of a write called outside a request (a
// seed, a test): one given every scope over everything gains nothing by a
// move. Any other caller has to carry WithPlaceRights, or watchPlaces refuses.
func placeRightsGiven(ctx context.Context, given ...scope.Set) context.Context {
	if ctx.Value(placeRightsKey{}) != nil {
		return ctx
	}
	for _, set := range given {
		if !set.All {
			return ctx
		}
	}
	return withNoRightsToGain(ctx)
}

// withNoRightsToGain is for a write whose move cannot give anyone a right: the
// caller holds everything, or the row that is put in a place was made in the
// same write.
func withNoRightsToGain(ctx context.Context) context.Context {
	return WithPlaceRights(ctx, func() (scope.Rights, error) { return scope.Rights{MoveComponents: scope.Set{All: true}}, nil })
}

// placeRightsOf is what WithPlaceRights carried, and fails when nothing did.
func placeRightsOf(ctx context.Context) (scope.Rights, error) {
	resolve, ok := ctx.Value(placeRightsKey{}).(func() (scope.Rights, error))
	if !ok {
		slog.Error("a write that changes a place was called without its caller's rights; wrap the context with WithPlaceRights", "facility", "scope")
		return scope.Rights{}, fmt.Errorf("%w: no rights to compare for a move", ErrScopeWiring)
	}
	rights, err := resolve()
	if err != nil {
		return scope.Rights{}, fmt.Errorf("storage: resolve the caller's rights for a move: %w", err)
	}
	return rights, nil
}

// gainsNothing reports whether no change of place can give the caller a right.
func gainsNothing(rights scope.Rights) bool {
	return len(rights.Locations)+len(rights.Systems)+len(rights.Components) == 0
}

// placeWatch is what a caller does not hold over what is about to move.
type placeWatch struct{ lacks []lackedRight }

// lackedRight is the rows of one tier that one scope does not admit.
type lackedRight struct {
	table scopeTable
	set   scope.Set
	ids   []string
}

// watchPlaces reads, before a write changes where the rows ids of table sit,
// which of the caller's rights do not reach everything that moves with them.
// The write holds the placement lock (lockPlacementWrite) from before this read
// to its commit, so no other move changes the answer. A caller whose rights
// are all over everything costs no read. Anyone else's reads go through all that
// moves, once for each different scope, while the write holds the placement
// lock: a move of a whole campus is one person's rare write, and
// TestQueryCostOfMovingALocationFullOfComponents measures it.
func watchPlaces(ctx context.Context, tx pgx.Tx, table scopeTable, ids ...string) (*placeWatch, error) {
	rights, err := placeRightsOf(ctx)
	if err != nil {
		return nil, err
	}
	w := &placeWatch{}
	if gainsNothing(rights) || len(ids) == 0 {
		return w, nil
	}
	// The scope reads are recursive walks Postgres prices high in a large fleet:
	// compiling each costs more than running it.
	if err := noJIT(ctx, tx); err != nil {
		return nil, err
	}
	moving, err := movesWith(ctx, tx, table, ids)
	if err != nil {
		return nil, err
	}
	for _, tier := range []struct {
		table scopeTable
		sets  []scope.Set
	}{{locationTable, rights.Locations}, {systemTable, rights.Systems}, {componentTable, rights.Components}} {
		for _, set := range tier.sets {
			held, err := inScopeIDs(ctx, tx, tier.table, moving[tier.table], set)
			if err != nil {
				return nil, err
			}
			lacks := lackedRight{table: tier.table, set: set}
			for _, id := range moving[tier.table] {
				if !held[id] {
					lacks.ids = append(lacks.ids, id)
				}
			}
			if len(lacks.ids) > 0 {
				w.lacks = append(w.lacks, lacks)
			}
		}
	}
	return w, nil
}

// gained refuses the write, once it is made, when a right the caller lacked
// over something that moved now reaches it.
func (w *placeWatch) gained(ctx context.Context, tx pgx.Tx) error {
	for _, lacks := range w.lacks {
		reached, err := inScopeIDs(ctx, tx, lacks.table, lacks.ids, lacks.set)
		if err != nil {
			return err
		}
		if len(reached) > 0 {
			return ErrPlaceRights
		}
	}
	return nil
}

// movesWith is every row a grant can come to reach, or stop reaching, when
// the rows ids of table change place: they and what is inside them, the systems
// placed in a location among them, and the components placed there or in any of
// those systems, since a role on a system reaches the components in it. It takes
// a system or a component inside another even where it has a location of its own,
// since a grant on the outer one itself reaches it, which is where it differs
// from what a move brings a service to match (match_scope.go).
func movesWith(ctx context.Context, tx pgx.Tx, table scopeTable, ids []string) (map[scopeTable][]string, error) {
	start := map[scopeTable][]string{locationTable: {}, systemTable: {}, componentTable: {}}
	start[table] = ids
	rows, err := tx.Query(ctx, `
		with recursive loc(id) as (
			select unnest($1::uuid[])
			union
			select l.id from location l join loc on l.parent_id = loc.id
		), sys(id) as (
			(select unnest($2::uuid[]) union select s.id from system s join loc on s.location_id = loc.id)
			union
			select s.id from system s join sys on s.parent_id = sys.id
		), comp(id) as (
			(select unnest($3::uuid[])
			 union
			 select c.id from component c join loc on c.location_id = loc.id
			 union
			 select m.upstream_component_id from sys join membership_relationship m on m.downstream_system_id = sys.id
				where m.upstream_component_id is not null)
			union
			select c.id from component c join comp on c.parent_id = comp.id
		)
		select 'location', id::text from loc
		union all select 'system', id::text from sys
		union all select 'component', id::text from comp`,
		start[locationTable], start[systemTable], start[componentTable])
	if err != nil {
		return nil, fmt.Errorf("storage: read what moves: %w", err)
	}
	out := map[scopeTable][]string{}
	var of, id string
	if _, err := pgx.ForEachRow(rows, []any{&of, &id}, func() error {
		out[scopeTable(of)] = append(out[scopeTable(of)], id)
		return nil
	}); err != nil {
		return nil, fmt.Errorf("storage: read what moves: %w", err)
	}
	return out, nil
}
