package storage

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/jackc/pgx/v5"
)

// Who may widen a match scope (#3760). Whoever can send as a service chooses
// what its records say, and the records link to what matches at the service's
// location and below. So a write that gives a service more to match is one
// that lets it place data there, and it takes the permission placing data
// takes: component:update and system:update over all of what is added.

// MatchUse is the caller's update scopes, for a write that widens what a
// service's records can match. The zero value widens nothing.
type MatchUse struct {
	ComponentUpdate, SystemUpdate scope.Set
}

// ErrMatchScopeForbidden is a write that would let a service match more than
// the caller may update.
var ErrMatchScopeForbidden = errors.New("storage: the service would match more than you may update")

// MatchScopeError is ErrMatchScopeForbidden saying which permissions are
// missing and whether the service would match everything.
type MatchScopeError struct {
	Missing    []string
	Everywhere bool
}

func (e *MatchScopeError) Error() string {
	where, missing := "its new location and everything below it", strings.Join(e.Missing, " and ")
	if e.Everywhere {
		where = "the whole fleet, since it would have no location"
	}
	return fmt.Sprintf("this service links what it reports to matching components and systems, and this change lets it match in %s: it needs %s there", where, missing)
}

func (e *MatchScopeError) Unwrap() error { return ErrMatchScopeForbidden }

// matchReach is where one service's records can land: a location and below,
// the whole fleet, or nowhere (both empty).
type matchReach struct {
	place      string
	everywhere bool
}

// matchReaches reads the match scope of each service with match lines that is
// a component or sits inside it, as match_scope_holds reads it.
func matchReaches(ctx context.Context, tx pgx.Tx, componentID string) (map[string]matchReach, error) {
	rows, err := tx.Query(ctx, `
		with recursive sub(id) as (
			select $1::uuid
			union
			select c.id from component c join sub on c.parent_id = sub.id
		)
		select c.id::text, coalesce(component_chain_place(c.id)::text, ''), c.parent_id is null
		from sub join component c on c.id = sub.id join product p on p.id = c.product_id join driver d on d.id = p.driver_id
		where d.spec @? '$.provides[*].match[*]'`, componentID)
	if err != nil {
		return nil, fmt.Errorf("storage: read what services match: %w", err)
	}
	defer rows.Close()
	out := map[string]matchReach{}
	for rows.Next() {
		var id string
		var r matchReach
		var top bool
		if err := rows.Scan(&id, &r.place, &top); err != nil {
			return nil, fmt.Errorf("storage: read what services match: %w", err)
		}
		r.everywhere = top && r.place == ""
		out[id] = r
	}
	return out, rows.Err()
}

// productMatches reports whether a product's driver matches records, so a
// write that gives a component the product takes the placement lock first.
func productMatches(ctx context.Context, tx pgx.Tx, productID string) (bool, error) {
	var ok bool
	if err := tx.QueryRow(ctx, `select exists (select 1 from product p join driver d on d.id = p.driver_id
		where p.id = $1::uuid and d.spec @? '$.provides[*].match[*]')`, productID).Scan(&ok); err != nil {
		return false, fmt.Errorf("storage: whether a product matches records: %w", err)
	}
	return ok, nil
}

// guardMatchScope refuses a write that gives a service, the component itself
// or one inside it, more to match than it had in before, unless use covers
// what is added. It runs after the write, in its transaction, under the
// placement lock (lockPlacementWrite), so no other move or create can change
// the answer before the commit.
func guardMatchScope(ctx context.Context, tx pgx.Tx, componentID string, before map[string]matchReach, use MatchUse) error {
	after, err := matchReaches(ctx, tx, componentID)
	if err != nil {
		return err
	}
	for id, now := range after {
		was := before[id]
		if (now.place == "" && !now.everywhere) || was.everywhere || now == was {
			continue
		}
		if !now.everywhere && was.place != "" {
			var inside bool
			if err := tx.QueryRow(ctx, `select location_within($1::uuid, $2::uuid)`, now.place, was.place).Scan(&inside); err != nil {
				return fmt.Errorf("storage: whether a service matches less than it did: %w", err)
			}
			if inside {
				continue
			}
		}
		var missing []string
		for _, need := range []struct {
			permission string
			set        scope.Set
		}{{"component:update", use.ComponentUpdate}, {"system:update", use.SystemUpdate}} {
			ok := need.set.All
			if !ok && !now.everywhere {
				if ok, err = placeAdmits(ctx, tx, now.place, need.set); err != nil {
					return err
				}
			}
			if !ok {
				missing = append(missing, need.permission)
			}
		}
		if len(missing) > 0 {
			return &MatchScopeError{Missing: missing, Everywhere: now.everywhere}
		}
	}
	return nil
}
