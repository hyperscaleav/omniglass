package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/scope"
)

// Placement is a cascaded value (#3514): an operator sets the outpost once for
// the platform, a place or a component, and every endpoint under it uses that
// outpost unless it says otherwise. An outpost binding is the stored fact. It
// sits on the cascade's exclusive owner arc, with no system band (a system is a
// set of parts, and each part is collected where it is). The one resolver is
// the SQL function endpoint_placement_for (and component_placement_for and
// location_placement_for under it; the views of the same names are their
// every-row calls): the endpoint's own pin, else the deepest binding up its component tree, else the
// deepest binding up the location tree, else the platform binding, else the
// server. It is worked out on every read; nothing is stored on the endpoint.
//
// Deleting an outpost deletes its bindings (the foreign key cascades), so the
// endpoints below fall back to what resolves above, never to a dangling name.

var (
	// ErrOutpostBindingNotFound is a removal of a binding the owner does not
	// have.
	ErrOutpostBindingNotFound = errors.New("storage: outpost binding not found")
	// ErrOutpostBindingForbidden is a write at the platform tier without
	// platform:update.
	ErrOutpostBindingForbidden = errors.New("storage: action not permitted on this outpost binding")
)

// Placement sources: where a collector answer came from.
const (
	PlacementPin       = "pin"
	PlacementDriver    = "driver"
	PlacementComponent = "component"
	PlacementLocation  = "location"
	PlacementPlatform  = "platform"
	PlacementDefault   = "default"
)

// OutpostBinding is the stored binding: one per owner. Outpost is nil when the
// binding says the server collects.
type OutpostBinding struct {
	ID        string
	OwnerKind string
	OwnerID   *string
	OwnerName string
	Outpost   *string
	OutpostID *string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Placement is a resolved collector and where the answer came from. Outpost is
// nil when the server collects. SourceKind is one of the Placement constants;
// SourceID and SourceName name the component or place a binding sits on, and
// are empty for a pin, the platform and the default.
type Placement struct {
	Outpost    *string
	OutpostID  *string
	SourceKind string
	SourceID   *string
	SourceName string
	// SourceLabel is the owner's label, falling back to its name, as other
	// reads label an owner. Empty where SourceName is.
	SourceLabel string
}

// PlacementCandidate is one binding that reaches a component: the winner or a
// shadowed one. Band orders the tiers as the cascade does (0 platform, 1
// location, 3 component; there is no system band) and Depth is the distance up
// that tier's tree.
type PlacementCandidate struct {
	BindingID string
	OwnerKind string
	OwnerID   *string
	OwnerName string
	// OwnerLabel is the owner's label, falling back to its name.
	OwnerLabel string
	Band       int
	Depth      int
	Outpost    *string
	OutpostID  *string
	Winner     bool
}

// ResolvedPlacement is a component's effective placement with every binding
// that reaches it, winner first, so the surface can teach the override.
type ResolvedPlacement struct {
	Placement
	Candidates []PlacementCandidate
}

const outpostBindingCols = `b.id, b.owner_kind, coalesce(b.component_id, b.location_id)::text,
	coalesce(c.name, l.name, ''), n.name, b.outpost_id::text, b.created_at, b.updated_at`

const outpostBindingFrom = `from outpost_binding b
	left join component c on c.id = b.component_id
	left join location l on l.id = b.location_id
	left join outpost n on n.user_id = b.outpost_id`

func scanOutpostBinding(row pgx.Row) (*OutpostBinding, error) {
	var b OutpostBinding
	if err := row.Scan(&b.ID, &b.OwnerKind, &b.OwnerID, &b.OwnerName, &b.Outpost, &b.OutpostID, &b.CreatedAt, &b.UpdatedAt); err != nil {
		return nil, err
	}
	return &b, nil
}

func auditOutpostBinding(b *OutpostBinding) map[string]any {
	return map[string]any{
		"owner_kind": b.OwnerKind,
		"owner_id":   b.OwnerID,
		"owner_name": b.OwnerName,
		"outpost":    b.Outpost,
		"outpost_id": b.OutpostID,
	}
}

// bindingOwnerID resolves the owner a binding names, with the read-then-action
// split the owner's own tier gives every write: out of read scope is the
// tier's not-found, readable but outside the write scope is its forbidden. The
// platform names no row and needs platform:update (canPlatform). Returns the
// owner's id, nil for the platform.
func (p *PG) bindingOwnerID(ctx context.Context, q querier, kind, owner string, read, action scope.Set, canPlatform bool) (*string, error) {
	switch kind {
	case "platform":
		if !canPlatform {
			return nil, ErrOutpostBindingForbidden
		}
		return nil, nil
	case "location", "component":
		id, err := p.resolveTargetID(ctx, q, kind, owner, read, action)
		if err != nil {
			return nil, err
		}
		return &id, nil
	}
	return nil, ErrUnknownOwnerKind
}

// reachedEndpointsSQL selects the id, effective collector and transport of the
// endpoints a binding at an owner reaches. $1 is the owner's id; the platform
// reaches every endpoint and takes none. Pinned endpoints are in it, and do not
// change collector, so the diff leaves them out.
func reachedEndpointsSQL(kind string) string {
	const sel = `select e.id::text, pl.outpost_id::text, e.transport from endpoint e `
	switch kind {
	case "location":
		return `with recursive sub(id) as (
				select $1::uuid union all select l.id from location l join sub on l.parent_id = sub.id
			) cycle id set cyc using path
			` + sel + placementForSQL("e", "pl", `select e2.id from endpoint e2 join component c2 on c2.id = e2.component where c2.location_id in (select id from sub)`) + ` join component c on c.id = e.component
			where c.location_id in (select id from sub)`
	case "component":
		return `with recursive sub(id) as (
				select $1::uuid union all select c.id from component c join sub on c.parent_id = sub.id
			) cycle id set cyc using path
			` + sel + placementForSQL("e", "pl", `select id from endpoint where component in (select id from sub)`) + ` where e.component in (select id from sub)`
	}
	return sel + placementJoinSQL("e", "pl")
}

// placementReachSet is the collectors of the endpoints a binding reaches, as of one moment
// in a transaction.
type placementReachSet struct {
	ids        []string
	collector  map[string]*string // endpoint id -> its outpost id, nil for the server
	transports map[string]string
}

// placementReach reads the endpoints a binding at the owner reaches.
func placementReach(ctx context.Context, tx pgx.Tx, kind string, ownerID *string) (*placementReachSet, error) {
	var args []any
	if ownerID != nil {
		args = append(args, *ownerID)
	}
	rows, err := tx.Query(ctx, reachedEndpointsSQL(kind), args...)
	if err != nil {
		return nil, fmt.Errorf("storage: read the endpoints a binding reaches: %w", err)
	}
	defer rows.Close()
	r := &placementReachSet{collector: map[string]*string{}, transports: map[string]string{}}
	for rows.Next() {
		var id, tr string
		var outpost *string
		if err := rows.Scan(&id, &outpost, &tr); err != nil {
			return nil, fmt.Errorf("storage: scan a reached endpoint: %w", err)
		}
		r.ids = append(r.ids, id)
		r.collector[id], r.transports[id] = outpost, tr
	}
	return r, rows.Err()
}

// announceMoved announces the collectors of the endpoints whose collector
// changed between two reads of the same reach: the one each left and the one
// each landed on, so their worklists change at once.
func announceMoved(ctx context.Context, tx pgx.Tx, before, after *placementReachSet) error {
	var outposts []*string
	var transports []string
	for _, id := range after.ids {
		was, now := before.collector[id], after.collector[id]
		if _, held := before.collector[id]; held && sameOptional(was, now) {
			continue
		}
		outposts = append(outposts, was, now)
		transports = append(transports, before.transports[id], after.transports[id])
	}
	for _, id := range before.ids {
		if _, still := after.collector[id]; !still {
			outposts = append(outposts, before.collector[id])
			transports = append(transports, before.transports[id])
		}
	}
	if len(outposts) == 0 {
		return nil
	}
	return announceOutpostsOf(ctx, tx, `select * from unnest($2::uuid[], $3::text[])`, outposts, transports)
}

// SetOutpostBinding sets the outpost an owner's placement binding names: the
// platform (owner empty), a location or a component (owner by name or uuid).
// outpost is an outpost's name, or nil for the server. One binding per owner,
// so it creates the binding or changes the one there, and the audit row says
// which. The owner resolves with the read-then-action split of its own tier,
// the platform needs canPlatform (platform:update), and the write announces
// every collector whose endpoints moved. The outpost must be one the caller may
// name (chooseOutpost), or the one the binding names already; any other, and the
// server's own token, is ErrOutpostNotFound.
func (p *PG) SetOutpostBinding(ctx context.Context, actorID, kind, owner string, outpost *string, may OutpostChoice, read, action scope.Set, canPlatform bool, use SecretUse) (*OutpostBinding, error) {
	return retryDeadlock(ctx, func() (*OutpostBinding, error) {
		return p.setOutpostBindingOnce(ctx, actorID, kind, owner, outpost, may, read, action, canPlatform, use)
	})
}

func (p *PG) setOutpostBindingOnce(ctx context.Context, actorID, kind, owner string, outpost *string, may OutpostChoice, read, action scope.Set, canPlatform bool, use SecretUse) (*OutpostBinding, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin set outpost binding: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := lockPlacementWrite(ctx, tx); err != nil {
		return nil, err
	}

	ownerID, err := p.bindingOwnerID(ctx, tx, kind, owner, read, action, canPlatform)
	if err != nil {
		return nil, err
	}
	before, err := bindingAt(ctx, tx, kind, ownerID, true)
	if err != nil && !errors.Is(err, ErrOutpostBindingNotFound) {
		return nil, err
	}
	var held *string
	if before != nil {
		held = before.OutpostID
	}
	outpostID, err := chooseOutpost(ctx, tx, outpost, held, may)
	if err != nil {
		return nil, err
	}
	reachBefore, err := placementReach(ctx, tx, kind, ownerID)
	if err != nil {
		return nil, err
	}
	comp, loc := bindingArc(kind, ownerID)
	var id string
	var inserted bool
	switch kind {
	case "platform":
		err = tx.QueryRow(ctx, `
			insert into outpost_binding (owner_kind, outpost_id) values ('platform', $1)
			on conflict (owner_kind) where owner_kind = 'platform' do update set outpost_id = excluded.outpost_id, updated_at = now()
			returning id::text, xmax = 0`, outpostID).Scan(&id, &inserted)
	case "location":
		err = tx.QueryRow(ctx, `
			insert into outpost_binding (owner_kind, location_id, outpost_id) values ('location', $1, $2)
			on conflict (location_id) where owner_kind = 'location' do update set outpost_id = excluded.outpost_id, updated_at = now()
			returning id::text, xmax = 0`, loc, outpostID).Scan(&id, &inserted)
	default:
		err = tx.QueryRow(ctx, `
			insert into outpost_binding (owner_kind, component_id, outpost_id) values ('component', $1, $2)
			on conflict (component_id) where owner_kind = 'component' do update set outpost_id = excluded.outpost_id, updated_at = now()
			returning id::text, xmax = 0`, comp, outpostID).Scan(&id, &inserted)
	}
	if err != nil {
		return nil, fmt.Errorf("storage: set outpost binding: %w", err)
	}
	after, err := scanOutpostBinding(tx.QueryRow(ctx, `select `+outpostBindingCols+` `+outpostBindingFrom+` where b.id = $1`, id))
	if err != nil {
		return nil, fmt.Errorf("storage: read outpost binding: %w", err)
	}
	verb := "update"
	var old any
	if inserted {
		verb = "create"
	} else if before != nil {
		old = auditOutpostBinding(before)
	}
	if err := writeAuditRes(ctx, tx, actorID, verb, "outpost_binding", after.ID, old, auditOutpostBinding(after)); err != nil {
		return nil, err
	}
	reachAfter, err := placementReach(ctx, tx, kind, ownerID)
	if err != nil {
		return nil, err
	}
	if err := p.guardMovedSecrets(ctx, tx, reachBefore, reachAfter, use); err != nil {
		return nil, err
	}
	if err := claimMovedSimAddresses(ctx, tx, reachBefore, reachAfter); err != nil {
		return nil, err
	}
	if err := announceMoved(ctx, tx, reachBefore, reachAfter); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit set outpost binding: %w", err)
	}
	return after, nil
}

// DeleteOutpostBinding removes an owner's placement binding, so the endpoints
// below it use what resolves above. The scope split and the platform gate are
// SetOutpostBinding's. A binding the owner does not have is
// ErrOutpostBindingNotFound.
func (p *PG) DeleteOutpostBinding(ctx context.Context, actorID, kind, owner string, read, action scope.Set, canPlatform bool, use SecretUse) error {
	_, err := retryDeadlock(ctx, func() (struct{}, error) {
		return struct{}{}, p.deleteOutpostBindingOnce(ctx, actorID, kind, owner, read, action, canPlatform, use)
	})
	return err
}

func (p *PG) deleteOutpostBindingOnce(ctx context.Context, actorID, kind, owner string, read, action scope.Set, canPlatform bool, use SecretUse) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin delete outpost binding: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := lockPlacementWrite(ctx, tx); err != nil {
		return err
	}

	ownerID, err := p.bindingOwnerID(ctx, tx, kind, owner, read, action, canPlatform)
	if err != nil {
		return err
	}
	before, err := bindingAt(ctx, tx, kind, ownerID, true)
	if err != nil {
		return err
	}
	reachBefore, err := placementReach(ctx, tx, kind, ownerID)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `delete from outpost_binding where id = $1`, before.ID); err != nil {
		return fmt.Errorf("storage: delete outpost binding: %w", err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "delete", "outpost_binding", before.ID, auditOutpostBinding(before), nil); err != nil {
		return err
	}
	reachAfter, err := placementReach(ctx, tx, kind, ownerID)
	if err != nil {
		return err
	}
	if err := p.guardMovedSecrets(ctx, tx, reachBefore, reachAfter, use); err != nil {
		return err
	}
	if err := claimMovedSimAddresses(ctx, tx, reachBefore, reachAfter); err != nil {
		return err
	}
	if err := announceMoved(ctx, tx, reachBefore, reachAfter); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit delete outpost binding: %w", err)
	}
	return nil
}

// bindingArc is the arc columns for an owner: the component and location ids,
// one of them set for its kind.
func bindingArc(kind string, id *string) (comp, loc *string) {
	switch kind {
	case "component":
		return id, nil
	case "location":
		return nil, id
	}
	return nil, nil
}

// bindingAt reads the binding at an owner, locking it when lock is set.
// ErrOutpostBindingNotFound when there is none.
func bindingAt(ctx context.Context, q querier, kind string, ownerID *string, lock bool) (*OutpostBinding, error) {
	comp, loc := bindingArc(kind, ownerID)
	sql := `select ` + outpostBindingCols + ` ` + outpostBindingFrom + `
		where b.owner_kind = $1 and b.component_id is not distinct from $2::uuid and b.location_id is not distinct from $3::uuid`
	if lock {
		sql += ` for update of b`
	}
	b, err := scanOutpostBinding(q.QueryRow(ctx, sql, kind, comp, loc))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrOutpostBindingNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("storage: read outpost binding: %w", err)
	}
	return b, nil
}

// ListOutpostBindings lists the bindings the caller may read: the platform's
// when canPlatform (platform:read), a location's inside locationRead, a
// component's inside componentRead. Ordered platform, then places, then
// components, by owner name.
func (p *PG) ListOutpostBindings(ctx context.Context, locationRead, componentRead scope.Set, canPlatform bool) ([]OutpostBinding, error) {
	var out []OutpostBinding
	if canPlatform {
		rows, err := p.listBindingsOfKind(ctx, "platform", scope.Set{})
		if err != nil {
			return nil, err
		}
		out = append(out, rows...)
	}
	for _, kind := range []string{"location", "component"} {
		read := locationRead
		if kind == "component" {
			read = componentRead
		}
		rows, err := p.listBindingsOfKind(ctx, kind, read)
		if err != nil {
			return nil, err
		}
		out = append(out, rows...)
	}
	return out, nil
}

// listBindingsOfKind reads one owner kind's bindings with the read scope
// injected in the same statement (the tier's read filter, the one every scoped
// read uses: subtree roots, self roots and, for a component, the ones placed
// under a location root), so an out-of-scope owner never leaves the database.
// The platform's row has no owner to scope and is read only on its grant.
func (p *PG) listBindingsOfKind(ctx context.Context, kind string, read scope.Set) ([]OutpostBinding, error) {
	sel := `select ` + outpostBindingCols + ` ` + outpostBindingFrom + ` where b.owner_kind = $1`
	order := ` order by coalesce(c.name, l.name, ''), b.id`
	args := []any{kind}
	with := ""
	switch kind {
	case "location":
		f := newReadFilter(locationTable, read, 2)
		with, args, sel = f.With, append(args, f.Args...), sel+` and `+f.Pred("b.location_id")
	case "component":
		f := newReadFilter(componentTable, read, 2)
		with, args, sel = f.With, append(args, f.Args...), sel+` and `+f.Pred("b.component_id")
	}
	rows, err := p.pool.Query(ctx, with+sel+order, args...)
	if err != nil {
		return nil, fmt.Errorf("storage: list outpost bindings: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (OutpostBinding, error) {
		b, err := scanOutpostBinding(r)
		if err != nil {
			return OutpostBinding{}, err
		}
		return *b, nil
	})
	if err != nil {
		return nil, fmt.Errorf("storage: list outpost bindings: %w", err)
	}
	return out, nil
}

// resolvePlacementSQL walks the two trees up from a component ($1): its
// component chain and the location chain from its own location (a child does
// not inherit its parent's place), tags each owner with its cascade band and
// depth, and joins the bindings there. It only explains: it lists every
// binding that reaches the component, highest band then nearest first. The
// winner is not picked here but by component_placement_for, the resolver
// routing uses, which ResolvePlacement reads, so the two cannot disagree.
// Platform is band 0, location 1, component 3: the cascade's numbering with
// the system band left out.
const resolvePlacementSQL = `
with recursive
target as (
    select id, location_id from component where id = $1::uuid
),
comp_chain(id, depth) as (
    select id, 0 from target
    union all
    select c.parent_id, cc.depth + 1
    from component c join comp_chain cc on c.id = cc.id
    where c.parent_id is not null
) cycle id set comp_cyc using comp_path,
loc_chain(id, depth) as (
    select location_id, 0 from target where location_id is not null
    union all
    select l.parent_id, lc.depth + 1
    from location l join loc_chain lc on l.id = lc.id
    where l.parent_id is not null
) cycle id set loc_cyc using loc_path,
owners(owner_kind, owner_id, band, depth) as (
                select 'platform',  null::uuid, 0, 0
    union all   select 'location',  id,         1, depth from loc_chain
    union all   select 'component', id,         3, depth from comp_chain
)
select b.id::text, o.owner_kind, o.owner_id::text, coalesce(c.name, l.name, ''),
       coalesce(nullif(btrim(c.label), ''), nullif(btrim(l.label), ''), c.name, l.name, ''), o.band, o.depth,
       n.name, b.outpost_id::text
from outpost_binding b
join owners o on o.owner_kind = b.owner_kind
 and o.owner_id is not distinct from coalesce(b.component_id, b.location_id)
left join component c on o.owner_kind = 'component' and c.id = o.owner_id
left join location  l on o.owner_kind = 'location'  and l.id = o.owner_id
left join outpost   n on n.user_id = b.outpost_id
order by o.band desc, o.depth asc`

// ResolvePlacement resolves a component's effective placement down the cascade
// (platform, then the place tree, then the component tree, the system band
// skipped) and lists every binding that reaches it, the winner and the ones it
// shadows. With none, the server collects by default. The component must be
// within the read scope; one outside is the non-disclosing ErrComponentNotFound.
// An endpoint's own pin is not here: it is the endpoint's, and it beats these.
func (p *PG) ResolvePlacement(ctx context.Context, componentID string, read scope.Set) (*ResolvedPlacement, error) {
	in, err := inScopeTree(ctx, p.pool, componentTable, componentID, read)
	if err != nil {
		return nil, err
	}
	if !in {
		return nil, ErrComponentNotFound
	}
	out := &ResolvedPlacement{}
	var sourceComp, sourceLoc *string
	if err := p.pool.QueryRow(ctx, `
		select cp.outpost_id::text, (select n.name from outpost n where n.user_id = cp.outpost_id), cp.source_kind,
			cp.source_component_id::text, cp.source_location_id::text,
			coalesce(sc.name, sl.name, ''), coalesce(nullif(btrim(sc.label), ''), nullif(btrim(sl.label), ''), sc.name, sl.name, '')
		from component_placement_for(array[$1::uuid]) cp
		left join component sc on sc.id = cp.source_component_id
		left join location sl on sl.id = cp.source_location_id`, componentID).Scan(
		&out.OutpostID, &out.Outpost, &out.SourceKind, &sourceComp, &sourceLoc, &out.SourceName, &out.SourceLabel); err != nil {
		return nil, fmt.Errorf("storage: read component placement: %w", err)
	}
	out.SourceID = firstString(sourceComp, sourceLoc)
	rows, err := p.pool.Query(ctx, resolvePlacementSQL, componentID)
	if err != nil {
		return nil, fmt.Errorf("storage: resolve placement: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var c PlacementCandidate
		if err := rows.Scan(&c.BindingID, &c.OwnerKind, &c.OwnerID, &c.OwnerName, &c.OwnerLabel, &c.Band, &c.Depth, &c.Outpost, &c.OutpostID); err != nil {
			return nil, fmt.Errorf("storage: scan placement candidate: %w", err)
		}
		out.Candidates = append(out.Candidates, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	markWinner(out)
	return out, nil
}

// firstString is the first non-nil of a and b.
func firstString(a, b *string) *string {
	if a != nil {
		return a
	}
	return b
}

// markWinner flags the candidate the resolver's answer names: the one whose
// owner is the source the resolver reported (the platform has no source id).
// The resolver decides, and the walk only explains, so a candidate the
// resolver did not pick is never marked, whatever order the walk lists.
func markWinner(r *ResolvedPlacement) {
	for i := range r.Candidates {
		c := &r.Candidates[i]
		if c.OwnerKind != r.SourceKind {
			continue
		}
		if c.OwnerKind == PlacementPlatform || (c.OwnerID != nil && r.SourceID != nil && *c.OwnerID == *r.SourceID) {
			c.Winner = true
			return
		}
	}
}

// resolveLocationPlacementSQL walks the location tree up from a location ($1)
// and lists the location bindings that reach it, with the platform's, as
// resolvePlacementSQL does for a component. It only explains: the winner it
// names is the one location_placement (the routing view) gives, which
// ResolveLocationPlacement reads, so the two cannot disagree.
const resolveLocationPlacementSQL = `
with recursive
loc_chain(id, depth) as (
    select $1::uuid, 0
    union all
    select l.parent_id, lc.depth + 1
    from location l join loc_chain lc on l.id = lc.id
    where l.parent_id is not null
) cycle id set loc_cyc using loc_path,
owners(owner_kind, owner_id, band, depth) as (
                select 'platform',  null::uuid, 0, 0
    union all   select 'location',  id,         1, depth from loc_chain
)
select b.id::text, o.owner_kind, o.owner_id::text, coalesce(l.name, ''),
       coalesce(nullif(btrim(l.label), ''), l.name, ''), o.band, o.depth,
       n.name, b.outpost_id::text
from outpost_binding b
join owners o on o.owner_kind = b.owner_kind
 and o.owner_id is not distinct from b.location_id
left join location l on o.owner_kind = 'location' and l.id = o.owner_id
left join outpost n on n.user_id = b.outpost_id
order by o.band desc, o.depth asc`

// ResolveLocationPlacement is a location's effective placement: which outpost
// collects the unpinned endpoints of the components placed at it, from the
// nearest location binding at or above it, else the platform binding, else the
// server. The answer is read from location_placement_for, the function
// component_placement_for and every routing query build on, and the candidates list every binding that
// reaches the location, the winner first. The location must be within the read
// scope; one outside is the non-disclosing ErrLocationNotFound. A component
// binding on a component there is the component's own, and shows on its read.
func (p *PG) ResolveLocationPlacement(ctx context.Context, locationID string, read scope.Set) (*ResolvedPlacement, error) {
	in, err := inScopeTree(ctx, p.pool, locationTable, locationID, read)
	if err != nil {
		return nil, err
	}
	if !in {
		return nil, ErrLocationNotFound
	}
	out := &ResolvedPlacement{}
	var sourceID *string
	if err := p.pool.QueryRow(ctx, `
		select lp.outpost_id::text, (select n.name from outpost n where n.user_id = lp.outpost_id),
			lp.source_kind, lp.source_location_id::text, coalesce(sl.name, ''), coalesce(nullif(btrim(sl.label), ''), sl.name, '')
		from location_placement_for(array[$1::uuid]) lp left join location sl on sl.id = lp.source_location_id`, locationID).Scan(&out.OutpostID, &out.Outpost, &out.SourceKind, &sourceID, &out.SourceName, &out.SourceLabel); err != nil {
		return nil, fmt.Errorf("storage: read location placement: %w", err)
	}
	out.SourceID = sourceID
	rows, err := p.pool.Query(ctx, resolveLocationPlacementSQL, locationID)
	if err != nil {
		return nil, fmt.Errorf("storage: resolve location placement: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var c PlacementCandidate
		if err := rows.Scan(&c.BindingID, &c.OwnerKind, &c.OwnerID, &c.OwnerName, &c.OwnerLabel, &c.Band, &c.Depth, &c.Outpost, &c.OutpostID); err != nil {
			return nil, fmt.Errorf("storage: scan placement candidate: %w", err)
		}
		out.Candidates = append(out.Candidates, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	markWinner(out)
	return out, nil
}

// attachEndpointPlacements reads each endpoint's effective placement (its pin,
// else its bindings) from endpoint_placement and sets Placement on it. One
// query for the whole set.
func attachEndpointPlacements(ctx context.Context, q querier, its ...*Endpoint) error {
	if len(its) == 0 {
		return nil
	}
	ids := make([]string, len(its))
	byID := make(map[string]*Endpoint, len(its))
	for i, it := range its {
		ids[i] = it.ID
		byID[it.ID] = it
	}
	rows, err := q.Query(ctx, `
		select p.endpoint_id::text, p.outpost_id::text, n.name, p.source_kind,
			coalesce(p.source_component_id, p.source_location_id)::text, coalesce(c.name, l.name, ''),
			coalesce(nullif(btrim(c.label), ''), nullif(btrim(l.label), ''), c.name, l.name, '')
		from endpoint_placement_for($1::uuid[]) p
		left join outpost n on n.user_id = p.outpost_id
		left join component c on c.id = p.source_component_id
		left join location l on l.id = p.source_location_id
		`, ids)
	if err != nil {
		return fmt.Errorf("storage: read endpoint placement: %w", err)
	}
	defer rows.Close()
	var byDriver []string
	for rows.Next() {
		var id string
		var pl Placement
		if err := rows.Scan(&id, &pl.OutpostID, &pl.Outpost, &pl.SourceKind, &pl.SourceID, &pl.SourceName, &pl.SourceLabel); err != nil {
			return fmt.Errorf("storage: scan endpoint placement: %w", err)
		}
		if it := byID[id]; it != nil {
			it.Placement = &pl
			if pl.SourceKind == PlacementDriver {
				byDriver = append(byDriver, id)
			}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(byDriver) == 0 {
		return err
	}
	// A placement set by a driver names the driver. It is read in its own
	// statement so the common read carries no join for it.
	named, err := q.Query(ctx, `
		select e.id::text, d.id::text, d.name, coalesce(nullif(btrim(d.label), ''), d.name)
		from endpoint e join driver d on d.id = e.driver_id where e.id = any($1::uuid[])`, byDriver)
	if err != nil {
		return fmt.Errorf("storage: read the driver behind a placement: %w", err)
	}
	defer named.Close()
	for named.Next() {
		var id, driverID, name, label string
		if err := named.Scan(&id, &driverID, &name, &label); err != nil {
			return fmt.Errorf("storage: scan the driver behind a placement: %w", err)
		}
		pl := byID[id].Placement
		pl.SourceID, pl.SourceName, pl.SourceLabel = &driverID, name, label
	}
	return named.Err()
}

// Collector is the outpost that collects the endpoint: its effective
// placement's outpost when the placement is read, else its pin. Nil is the
// server's (or no outpost at all for a push endpoint).
func (e *Endpoint) Collector() *string {
	if e.Placement != nil {
		return e.Placement.Outpost
	}
	return e.Outpost
}

// bindingCollector is the outpost the driver and the bindings give an endpoint
// that has no pin of its own, on the component it will sit on (nil: no
// component, so only the platform binding applies). driverID is the driver it
// is attached through, if any: one that declares the server makes it the
// server's whatever the bindings say (#3555). Nil is the server. The sim
// address claim reads it so an endpoint that inherits an outpost is checked
// against that outpost's addresses.
func bindingCollector(ctx context.Context, q querier, component, driverID *string) (*string, error) {
	var out *string
	var err error
	if driverID != nil {
		var server bool
		if err := q.QueryRow(ctx, `select exists (select 1 from driver where id = $1 and collector = 'server')`, *driverID).Scan(&server); err != nil {
			return nil, fmt.Errorf("storage: read a driver's collector: %w", err)
		}
		if server {
			return nil, nil
		}
	}
	if component == nil {
		err = q.QueryRow(ctx, `select outpost_id::text from outpost_binding where owner_kind = 'platform'`).Scan(&out)
	} else {
		err = q.QueryRow(ctx, `select outpost_id::text from component_placement_for(array[$1::uuid])`, *component).Scan(&out)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("storage: read the placement a binding gives: %w", err)
	}
	return out, nil
}

// guardMovedSecrets is the credential half of a placement write (#3514). A
// write that changes which collector an endpoint resolves to sends the secrets
// attached to that endpoint to the new collector, so it takes the right to bind
// each of them (secret:bind, in scope), the same check an endpoint edit makes
// when it moves the endpoint. The moved set is read, not guessed: the endpoints
// whose effective collector differs between the snapshot taken before the
// write and the one after, inside the same transaction. A write that moves
// nothing carrying a secret asks nothing more. A refusal returns an error and
// the caller's transaction rolls the write back, so nothing changes.
func (before *placementReachSet) movedTo(after *placementReachSet) []string {
	var moved []string
	for _, id := range after.ids {
		if was, held := before.collector[id]; held && sameOptional(was, after.collector[id]) {
			continue
		}
		moved = append(moved, id)
	}
	return moved
}

// claimMovedSimAddresses is the simulated-address half of a placement write
// (lab only, #2557). A driver endpoint whose collector changed lands on a new
// outpost, and a simulated address another component's endpoint already holds
// there is refused, as an endpoint edit that moves it would be. It runs after
// the secret guard, inside the write's transaction, so a refusal rolls the
// whole write back. Only a landing on an outpost can collide: the server holds
// no simulated address.
func claimMovedSimAddresses(ctx context.Context, tx pgx.Tx, before, after *placementReachSet) error {
	moved := before.movedTo(after)
	if len(moved) == 0 {
		return nil
	}
	rows, err := tx.Query(ctx, `
		select e.component::text, e.params, pl.outpost_id::text
		from endpoint e `+placementForSQL("e", "pl", `select unnest($1::uuid[])`)+`
		where e.id = any($1::uuid[]) and e.driver_id is not null and pl.outpost_id is not null
		order by e.id`, moved)
	if err != nil {
		return fmt.Errorf("storage: read the driver endpoints a placement write moves: %w", err)
	}
	type landing struct {
		component *string
		params    []byte
		outpost   string
	}
	var lands []landing
	for rows.Next() {
		var l landing
		if err := rows.Scan(&l.component, &l.params, &l.outpost); err != nil {
			rows.Close()
			return fmt.Errorf("storage: scan a moved driver endpoint: %w", err)
		}
		lands = append(lands, l)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, l := range lands {
		if err := claimSimAddress(ctx, tx, l.outpost, l.component, l.params); err != nil {
			return err
		}
	}
	return nil
}

func (p *PG) guardMovedSecrets(ctx context.Context, tx pgx.Tx, before, after *placementReachSet, use SecretUse) error {
	if p.placementHook != nil {
		p.placementHook()
	}
	moved := before.movedTo(after)
	if len(moved) == 0 {
		return nil
	}
	rows, err := tx.Query(ctx, `
		select e.id::text, coalesce(c.name || '/', '') || e.name, e.driver_id::text, e.inputs
		from endpoint e left join component c on c.id = e.component
		where e.id = any($1::uuid[]) and e.driver_id is not null
		order by 2`, moved)
	if err != nil {
		return fmt.Errorf("storage: read the attached endpoints a placement write moves: %w", err)
	}
	type attached struct {
		name, driverID string
		inputs         map[string]string
	}
	var found []attached
	for rows.Next() {
		var id, name, driverID string
		var raw []byte
		if err := rows.Scan(&id, &name, &driverID, &raw); err != nil {
			rows.Close()
			return fmt.Errorf("storage: scan an attached endpoint: %w", err)
		}
		a := attached{name: name, driverID: driverID, inputs: map[string]string{}}
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &a.inputs); err != nil {
				rows.Close()
				return fmt.Errorf("storage: stored inputs of endpoint %q: %w", name, err)
			}
		}
		found = append(found, a)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	specs := map[string]*driver.Spec{}
	var held []string
	for _, a := range found {
		if specs[a.driverID] == nil {
			d, err := loadDriverRef(ctx, tx, a.driverID)
			if err != nil {
				return err
			}
			sp, err := driver.Parse(d.Spec)
			if err != nil {
				return fmt.Errorf("storage: stored spec for driver %q does not parse: %w", d.Name, err)
			}
			specs[a.driverID] = sp
		}
		for _, in := range specs[a.driverID].Inputs {
			if in.Kind == "secret" && a.inputs[in.Name] != "" {
				held = append(held, a.inputs[in.Name])
			}
		}
	}
	secrets, err := p.movedSecrets(ctx, tx, distinctIDs(held), use)
	if err != nil {
		return err
	}
	for _, a := range found {
		for _, in := range specs[a.driverID].Inputs {
			ref := a.inputs[in.Name]
			if in.Kind != "secret" || ref == "" {
				continue
			}
			name, may, err := secrets.mayMove(ctx, tx, ref)
			if err != nil {
				return err
			}
			if !may {
				return fmt.Errorf("%w: this write moves endpoint %q to a different collector, which sends it secret %q (input %q), and that takes the right to bind the secret (secret:bind)",
					ErrSecretForbidden, a.name, name, in.Name)
			}
		}
	}
	return nil
}

// placementReachOf reads the effective collector of the named endpoints, in
// the shape placementReach returns, for a write that moves a known set (an
// outpost's delete). An endpoint that no longer exists is simply absent.
func placementReachOf(ctx context.Context, tx pgx.Tx, ids []string) (*placementReachSet, error) {
	r := &placementReachSet{collector: map[string]*string{}, transports: map[string]string{}}
	if len(ids) == 0 {
		return r, nil
	}
	rows, err := tx.Query(ctx, `select e.id::text, pl.outpost_id::text, e.transport from endpoint e `+
		placementForSQL("e", "pl", `select unnest($1::uuid[])`)+` where e.id = any($1::uuid[])`, ids)
	if err != nil {
		return nil, fmt.Errorf("storage: read the placement of endpoints: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, tr string
		var outpost *string
		if err := rows.Scan(&id, &outpost, &tr); err != nil {
			return nil, fmt.Errorf("storage: scan an endpoint placement: %w", err)
		}
		r.ids = append(r.ids, id)
		r.collector[id], r.transports[id] = outpost, tr
	}
	return r, rows.Err()
}

// placementLockKey is the one advisory-lock key every write that can change
// where an endpoint is collected serializes on (#3514).
const placementLockKey = "placement/write"

// lockPlacementWrite takes, for the rest of the transaction, the lock a
// placement-changing write holds from before its first placement read to its
// commit. Such a write judges the move from snapshots (the collectors before
// and after) and reads other writers' work at READ COMMITTED, so two of them
// together can each see the other's side as it was and both pass the secret
// guard; one lock makes the second read what the first committed. The writes
// are a binding set or delete at any owner, a component or location move, an
// outpost delete, and an endpoint edit that sets or clears a pin.
//
// Order: the label lock first, then this key, both before any row lock. A
// component move already takes the label lock before it writes (#2552), and a
// label cascade holds it and then waits on rows, so taking the two always in
// that order, ahead of every row, keeps the lock graph acyclic (see Locking in
// label_recompute.go and the row-lock-before-advisory-lock catalog entry). It
// is reentrant, so a later label lock in the same transaction costs nothing.
func lockPlacementWrite(ctx context.Context, q txQuerier) error {
	if err := lockLabelRecompute(ctx, q); err != nil {
		return err
	}
	return lockAdvisory(ctx, q, placementLockKey)
}
