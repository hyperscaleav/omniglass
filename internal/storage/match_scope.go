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
	// Services is a change to what services match by: a driver's match lines
	// or a product's driver. Brought is a move that brings components and
	// systems under a service that matches.
	Services, Brought bool
}

func (e *MatchScopeError) Error() string {
	missing := strings.Join(e.Missing, " and ")
	if e.Brought {
		return fmt.Sprintf("a service that links what it reports to matching components and systems matches where this moves to, so this move lets it match what comes with it: it needs %s over all of that", missing)
	}
	where := "its new location and everything below it"
	if e.Everywhere {
		where = "the whole fleet, since it would have no location"
	}
	if e.Services {
		where = "the location of each of its services and everything below it"
		if e.Everywhere {
			where = "the whole fleet, since one of its services has no location"
		}
		return fmt.Sprintf("this lets services link what they report to matching components and systems in %s: it needs %s there", where, missing)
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
// a component or sits inside it, as inMatchScopeSQL reads it.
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

// driverMatchLinesSQL is a driver's match lines, with what each provides
// entry that has them says: the record key and what it links. It is read
// before and after an edit to tell whether they changed.
const driverMatchLinesSQL = `jsonb_path_query_array(spec, '$.provides[*] ? (exists (@.match))')`

// productMatchesSQL is whether the product of the row being read has a driver
// that matches records, so a write that gives a component the product takes the
// placement lock first. It is read with the product's id, at no statement more.
const productMatchesSQL = `exists (select 1 from driver d where d.id = product.driver_id and d.spec @? '$.provides[*].match[*]')`

// ErrComponentMatchesNothing is a component whose driver matches no records,
// asked to link matches automatically or not (#3889).
var ErrComponentMatchesNothing = errors.New("storage: the component's driver matches no records")

// ProductsThatMatchRecords is the ids of the products whose driver matches
// records: whether one of their components links them automatically means
// something there and nowhere else (#3889). It reads each driver once,
// whatever the fleet's size.
func (p *PG) ProductsThatMatchRecords(ctx context.Context) (map[string]bool, error) {
	rows, err := p.pool.Query(ctx, `select p.id::text from driver d join product p on p.driver_id = d.id where d.spec @? '$.provides[*].match[*]'`)
	if err != nil {
		return nil, fmt.Errorf("storage: read the products that match records: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("storage: read the products that match records: %w", err)
	}
	out := make(map[string]bool, len(ids))
	for _, id := range ids {
		out[id] = true
	}
	return out, nil
}

func matchesRecords(ctx context.Context, q querier, componentID string) (bool, error) {
	var ok bool
	if err := q.QueryRow(ctx, `select coalesce((select `+productMatchesSQL+` from component c join product on product.id = c.product_id where c.id = $1), false)`,
		componentID).Scan(&ok); err != nil {
		return false, fmt.Errorf("storage: whether a component's driver matches records: %w", err)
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
		missing, err := missingUpdate(ctx, tx, now, use)
		if err != nil {
			return err
		}
		if len(missing) > 0 {
			return &MatchScopeError{Missing: missing, Everywhere: now.everywhere}
		}
	}
	return nil
}

// missingUpdate names the update permissions use lacks over all a reach
// covers: the whole fleet takes update everywhere, and a location takes it
// there and below.
func missingUpdate(ctx context.Context, tx pgx.Tx, reach matchReach, use MatchUse) ([]string, error) {
	var missing []string
	for _, need := range []struct {
		permission string
		set        scope.Set
	}{{"component:update", use.ComponentUpdate}, {"system:update", use.SystemUpdate}} {
		ok := need.set.All
		if !ok && !reach.everywhere {
			var err error
			if ok, err = placeAdmits(ctx, tx, reach.place, need.set); err != nil {
				return nil, err
			}
		}
		if !ok {
			missing = append(missing, need.permission)
		}
	}
	return missing, nil
}

// guardServicesMatch refuses a write that lets the services it names match
// where they are, a driver's match lines or a product's driver, unless use
// covers each service's reach. Update over the whole fleet covers every one
// at no read at all.
func guardServicesMatch(ctx context.Context, tx pgx.Tx, where string, arg any, use MatchUse) error {
	if use.ComponentUpdate.All && use.SystemUpdate.All {
		return nil
	}
	rows, err := tx.Query(ctx, `select distinct coalesce(component_chain_place(c.id)::text, ''), c.parent_id is null
		from component c join product p on p.id = c.product_id where `+where, arg)
	if err != nil {
		return fmt.Errorf("storage: read where the services match: %w", err)
	}
	var reaches []matchReach
	for rows.Next() {
		var r matchReach
		var top bool
		if err := rows.Scan(&r.place, &top); err != nil {
			rows.Close()
			return fmt.Errorf("storage: read where the services match: %w", err)
		}
		r.everywhere = top && r.place == ""
		if r.place != "" || r.everywhere {
			reaches = append(reaches, r)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("storage: read where the services match: %w", err)
	}
	for _, r := range reaches {
		missing, err := missingUpdate(ctx, tx, r, use)
		if err != nil {
			return err
		}
		if len(missing) > 0 {
			return &MatchScopeError{Missing: missing, Everywhere: r.everywhere, Services: true}
		}
	}
	return nil
}

// matchingServicesOver is the services with match lines that match at a
// location or above it, so that what is placed there is theirs to match.
// A service that matches everywhere is not one: nothing a move does adds to
// it.
const matchingServicesOver = `select c.id from component c join product p on p.id = c.product_id join driver d on d.id = p.driver_id
	where d.spec @? '$.provides[*].match[*]' and component_chain_place(c.id) is not null
		and location_within($1::uuid, component_chain_place(c.id))`

// servicesOver reads the services that match at a location, by matchingServicesOver.
func servicesOver(ctx context.Context, tx pgx.Tx, location *string) (map[string]bool, error) {
	out := map[string]bool{}
	if location == nil || *location == "" {
		return out, nil
	}
	rows, err := tx.Query(ctx, matchingServicesOver, *location)
	if err != nil {
		return nil, fmt.Errorf("storage: read the services that match here: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("storage: read the services that match here: %w", err)
	}
	for _, id := range ids {
		out[id] = true
	}
	return out, nil
}

// guardMatchedMove refuses a move that brings things under a service that
// matches, unless use covers what comes in: before and after are the services
// that matched at the moved row's place, and a service in after alone is one
// the move widens. components and systems are what the move brings, read only
// when it widens one.
func guardMatchedMove(ctx context.Context, tx pgx.Tx, before, after map[string]bool, brought func() (components, systems []string, err error), use MatchUse) error {
	widens := false
	for id := range after {
		if !before[id] {
			widens = true
			break
		}
	}
	if !widens || (use.ComponentUpdate.All && use.SystemUpdate.All) {
		return nil
	}
	components, systems, err := brought()
	if err != nil {
		return err
	}
	var missing []string
	for _, need := range []struct {
		permission string
		tbl        scopeTable
		ids        []string
		set        scope.Set
	}{{"component:update", componentTable, components, use.ComponentUpdate}, {"system:update", systemTable, systems, use.SystemUpdate}} {
		if len(need.ids) == 0 || need.set.All {
			continue
		}
		in, err := inScopeIDs(ctx, tx, need.tbl, need.ids, need.set)
		if err != nil {
			return err
		}
		for _, id := range need.ids {
			if !in[id] {
				missing = append(missing, need.permission)
				break
			}
		}
	}
	if len(missing) > 0 {
		return &MatchScopeError{Missing: missing, Brought: true}
	}
	return nil
}

// placedUnder is the components and systems placed at a location or below it:
// where each is, by its own chain or by its primary system.
func placedUnder(ctx context.Context, tx pgx.Tx, location string) (components, systems []string, err error) {
	const sub = `with recursive sub(id) as (select $1::uuid union select l.id from location l join sub on l.parent_id = sub.id) `
	if components, err = queryIDs(ctx, tx, sub+`select c.id::text from component c where component_place(c.id) in (select id from sub)`, location); err != nil {
		return nil, nil, err
	}
	if systems, err = queryIDs(ctx, tx, sub+`select s.id::text from system s where system_place(s.id) in (select id from sub)`, location); err != nil {
		return nil, nil, err
	}
	return components, systems, nil
}

// systemBrings is what moves with a system: it, the systems inside it, and
// the components whose primary system is one of them and that have no
// location of their own.
func systemBrings(ctx context.Context, tx pgx.Tx, system string) (components, systems []string, err error) {
	const sub = `with recursive sub(id) as (select $1::uuid union select s.id from system s join sub on s.parent_id = sub.id) `
	if systems, err = queryIDs(ctx, tx, sub+`select id::text from sub`, system); err != nil {
		return nil, nil, err
	}
	if components, err = queryIDs(ctx, tx, sub+`select m.upstream_component_id::text from membership_relationship m join sub on sub.id = m.downstream_system_id
		where m.is_primary and m.upstream_component_id is not null and component_chain_place(m.upstream_component_id) is null`, system); err != nil {
		return nil, nil, err
	}
	return components, systems, nil
}

// servicesOverSystem is servicesOver at where a system is.
func servicesOverSystem(ctx context.Context, tx pgx.Tx, system string) (map[string]bool, error) {
	var place *string
	if err := tx.QueryRow(ctx, `select system_place($1)::text`, system).Scan(&place); err != nil {
		return nil, fmt.Errorf("storage: read where the system is: %w", err)
	}
	return servicesOver(ctx, tx, place)
}

// servicesOverComponent is servicesOver at where a component is.
func servicesOverComponent(ctx context.Context, tx pgx.Tx, component string) (map[string]bool, error) {
	var place *string
	if err := tx.QueryRow(ctx, `select component_place($1)::text`, component).Scan(&place); err != nil {
		return nil, fmt.Errorf("storage: read where the component is: %w", err)
	}
	return servicesOver(ctx, tx, place)
}

// componentBrings is what moves with a component: it, and the components
// inside it that have no location of their own, all the way down.
func componentBrings(ctx context.Context, tx pgx.Tx, component string) ([]string, error) {
	return queryIDs(ctx, tx, `with recursive sub(id) as (
			select $1::uuid
			union
			select c.id from component c join sub on c.parent_id = sub.id where c.location_id is null
		) select id::text from sub`, component)
}
