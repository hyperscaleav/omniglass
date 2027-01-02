package storage

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"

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
// a component made in a system: joining the system is a change of access, and
// newJoins asks for it.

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
// the rows ids of table change place: they, the locations inside a location among
// them, the systems placed in those, and the components placed there or in any of
// those systems, since a role on a system reaches the components in it. A system
// that is a member of another is not taken with it: a role on the outer one does
// not reach it. It takes a component inside another even where it has a location
// of its own, since a grant on the outer one itself reaches it, which is where it
// differs from what a move brings a service to match (match_scope.go).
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

// newJoins are the components one write makes in a system, each asked about once
// all are made: a batch asks the same few questions however many rows it has.
type newJoins struct {
	made []newJoin
	row  int // the row of the request being made, for a batch
}

// newJoin is a component being made: where it is put, by its parent and its own
// location, and the system it joins.
type newJoin struct {
	parentID, locationID *string
	systemID             string
	row                  int // set by joining
}

// joining notes, before the write, that it makes a component in a system. The
// write then has to call refuseGains before it commits.
func (n *newJoins) joining(j newJoin) {
	j.row = n.row
	n.made = append(n.made, j)
}

// lockJoins takes the placement lock for a write that makes a component in a
// system, so nothing moves between the check and the commit. A caller who can
// gain nothing takes no lock. Call it before the write locks a name.
func lockJoins(ctx context.Context, tx pgx.Tx) error {
	rights, err := placeRightsOf(ctx)
	if err != nil || gainsNothing(rights) {
		return err
	}
	return lockPlacementWrite(ctx, tx)
}

// refuseGains refuses the write when joining its system gives the caller a right
// over a component they would not hold where it was put. It says which row did.
func (n *newJoins) refuseGains(ctx context.Context, tx pgx.Tx) (int, error) {
	if len(n.made) == 0 {
		return 0, nil
	}
	rights, err := placeRightsOf(ctx)
	if err != nil || gainsNothing(rights) {
		return 0, err
	}
	if err := noJIT(ctx, tx); err != nil {
		return 0, err
	}
	return gainsByJoining(ctx, tx, n.made)
}

// gainsByJoining is that check with nothing written, so a draft asks it too. A
// new component is reached through what it is inside, through its location, or
// through its system; it answers ErrPlaceRights and the row of the first that
// some right reaches through its system alone.
func gainsByJoining(ctx context.Context, q querier, joins []newJoin) (int, error) {
	rights, err := placeRightsOf(ctx)
	if err != nil {
		return 0, err
	}
	var systems, locations, parents, unplaced []string
	for _, j := range joins {
		systems = append(systems, j.systemID)
		if j.locationID != nil {
			locations = append(locations, *j.locationID)
		}
		if j.parentID != nil {
			parents = append(parents, *j.parentID)
			if j.locationID == nil {
				unplaced = append(unplaced, *j.parentID)
			}
		}
	}
	first := len(joins)
	for _, set := range rights.Components {
		var through, placed, inside, sits map[string]bool
		for _, ask := range []struct {
			into  *map[string]bool
			table scopeTable
			ids   []string
			set   scope.Set
		}{
			{&through, systemTable, systems, scope.Set{LocationIDs: set.LocationIDs}},
			{&placed, locationTable, locations, scope.Set{IDs: set.LocationIDs}},
			// A role on what is under a component, and not on it, reaches a new one there.
			{&inside, componentTable, parents, scope.Set{IDs: set.IDs}},
			// With no location of its own, it sits where the outer one does.
			{&sits, componentTable, unplaced, scope.Set{LocationIDs: set.LocationIDs, SystemIDs: set.SystemIDs}},
		} {
			if *ask.into, err = inScopeIDs(ctx, q, ask.table, slices.Compact(slices.Sorted(slices.Values(ask.ids))), ask.set); err != nil {
				return 0, err
			}
		}
		for i, j := range joins[:first] {
			held := j.locationID != nil && placed[*j.locationID] ||
				j.parentID != nil && (inside[*j.parentID] || j.locationID == nil && sits[*j.parentID])
			if !held && (through[j.systemID] || slices.Contains(set.SystemIDs, j.systemID)) {
				first = i
				break
			}
		}
	}
	if first < len(joins) {
		return joins[first].row, ErrPlaceRights
	}
	return 0, nil
}
