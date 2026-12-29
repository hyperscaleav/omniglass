package storage

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
)

// OutpostChoice is what decides which outposts a caller may name (#4190,
// ADR-4190): their outpost, location and component read. Whoever reads outposts
// fleet-wide names any outpost. Anyone else names one that already serves a
// location or a component they can open. The zero value may name none.
type OutpostChoice struct {
	Outposts, Locations, Components scope.Set
}

// AnyOutpost is the choice of a caller that reads outposts fleet-wide, for the
// writes the server makes itself.
var AnyOutpost = OutpostChoice{Outposts: scope.Set{All: true}}

// chooseOutpost resolves the outpost a write names (a name or a user id) to the
// user id the placement arc stores. It is the one check of every write that
// takes an outpost: an outpost the caller may not name is ErrOutpostNotFound, the
// answer for one that does not exist, so the answer says nothing of which. held
// is the outpost the row already names, if any: leaving it there is no choice.
//
// It must run before the write stores anything, so that the choice itself never
// makes the outpost one that serves the place.
func chooseOutpost(ctx context.Context, q querier, ref, held *string, may OutpostChoice) (*string, error) {
	if ref == nil {
		return nil, nil
	}
	col := "name"
	if isUUID(*ref) {
		col = "user_id"
	}
	var id string
	if err := q.QueryRow(ctx, `select user_id::text from outpost where `+col+` = $1`, *ref).Scan(&id); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrOutpostNotFound
		}
		return nil, fmt.Errorf("storage: resolve outpost %q: %w", *ref, err)
	}
	if may.Outposts.All || (held != nil && *held == id) {
		return &id, nil
	}
	serves, err := outpostServes(ctx, q, id, may.Locations, may.Components)
	if err != nil {
		return nil, err
	}
	if !serves {
		return nil, ErrOutpostNotFound
	}
	return &id, nil
}

// outpostServes reports whether an outpost serves a location or a component in
// the read scopes given. It serves one when it is the outpost the placement
// cascade resolves that location or component to (its own binding, the nearest
// above it, or the platform's), or when an endpoint on such a component is
// pinned to it. A binding a nearer one covers does not count.
//
// The pin is looked at first, since it is one index away. The cascade is asked
// only of the caller's own places, and only when a binding names the outpost.
func outpostServes(ctx context.Context, q querier, outpostID string, locations, components scope.Set) (bool, error) {
	args := []any{outpostID}
	lf := newNamedReadFilter(locationTable, locations, len(args)+1, "loc_vis")
	args = append(args, lf.Args...)
	cf := newNamedReadFilter(componentTable, components, len(args)+1, "comp_vis")
	args = append(args, cf.Args...)
	bound := func(places string) string {
		return `(exists (select 1 from outpost_binding where outpost_id = $1::uuid) and exists (` + places + `))`
	}
	var serves bool
	err := q.QueryRow(ctx, joinReadFilters(lf, cf)+`
		select exists (
			select 1 from endpoint e join component c on c.id = e.component
			where e.outpost_id = $1::uuid and `+cf.Pred("c.id")+`)
		or `+bound(`select 1 from location_placement_for(array(select l.id from location l where `+lf.Pred("l.id")+`)) lp
			where lp.outpost_id = $1::uuid`)+`
		or `+bound(`select 1 from component_placement_for(array(select c.id from component c where `+cf.Pred("c.id")+`)) cp
			where cp.outpost_id = $1::uuid`), args...).Scan(&serves)
	if err != nil {
		return false, fmt.Errorf("storage: read whether an outpost serves the caller's places: %w", err)
	}
	return serves, nil
}
