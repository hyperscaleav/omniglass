package storage

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/transport"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Component-layer sentinel errors, mirroring the location/system sets.
var (
	ErrComponentNotFound       = errors.New("storage: component not found")
	ErrComponentForbidden      = errors.New("storage: action not permitted on this component")
	ErrComponentOccupied       = errors.New("storage: component has child components")
	ErrComponentHasEndpoints   = errors.New("storage: component still owns endpoints")
	ErrComponentExists         = errors.New("storage: component name already exists")
	ErrParentComponentNotFound = errors.New("storage: parent component not found")
	ErrProductNotFound         = errors.New("storage: product not found")
	ErrComponentCycle          = errors.New("storage: cannot move a component under itself or a descendant")

	// ErrComponentExistsUnderParent / ErrComponentExistsInLocation /
	// ErrComponentExistsUnplaced name which placement bucket a 23505 collided
	// in (#627 scopes name uniqueness to placement, not the whole fleet: a
	// name is unique under a given parent, or at a given location when
	// unparented, or in the unplaced/root bucket, but not across all three at
	// once). Each wraps ErrComponentExists via %w, so errors.Is(err,
	// ErrComponentExists) still matches any of them generically; a caller
	// that wants the specific bucket (a later task's 409 message) checks the
	// specific sentinel instead.
	ErrComponentExistsUnderParent = fmt.Errorf("storage: a component with this name already exists under this parent: %w", ErrComponentExists)
	ErrComponentExistsInLocation  = fmt.Errorf("storage: a component with this name already exists at this location: %w", ErrComponentExists)
	ErrComponentExistsUnplaced    = fmt.Errorf("storage: an unplaced component with this name already exists: %w", ErrComponentExists)

	// ErrComponentRootForbidden and ErrParentComponentForbidden split the
	// create's 403 by its cause (#1499), so the API can say what would have
	// admitted the row rather than a bare "forbidden". Each wraps
	// ErrComponentForbidden, so errors.Is on the generic one still matches.
	//
	// ErrComponentRootForbidden is a create that names no parent and holds no
	// grant that admits a root: neither an all-scoped component:create nor a
	// location grant reaching the location it names. It mentions no row.
	//
	// ErrParentComponentForbidden is a parent the caller can READ but not
	// write under (a create's component:create, a move's component:move). It
	// is only ever returned once the parent resolved inside the caller's
	// component:read (resolveCreateParentRef), so naming it discloses nothing;
	// a parent outside read is ErrParentComponentNotFound, the same as one that
	// does not exist (#1964).
	ErrComponentRootForbidden   = fmt.Errorf("storage: a root component needs an all-scoped create grant or a location the create grants reach: %w", ErrComponentForbidden)
	ErrParentComponentForbidden = fmt.Errorf("storage: the parent component is readable but outside the write scope: %w", ErrComponentForbidden)
)

// ComponentHasEndpointsError is the delete refusal for a component that still
// owns endpoints (#138). It is the second occupancy condition beside child
// components, kept a distinct sentinel because the 409 must say which one held
// the delete, and it carries the count so the message can name how many. It
// unwraps to ErrComponentHasEndpoints, not ErrComponentOccupied: that one's text
// is "has child components", which would be false here.
type ComponentHasEndpointsError struct{ Count int }

func (e *ComponentHasEndpointsError) Error() string {
	return fmt.Sprintf("%s (%d)", ErrComponentHasEndpoints, e.Count)
}

func (e *ComponentHasEndpointsError) Unwrap() error { return ErrComponentHasEndpoints }

// Component is a leaf of the fleet: name-addressable, nestable via parent_id,
// belonging to a primary system and located at a location. Its shape (the
// properties it declares) comes from the product it is an instance of.
type Component struct {
	ID       string
	Name     string
	Label    string
	ParentID *string
	// PrimarySystem is the name of the component's default system, and SystemCount
	// how many it belongs to in total. Both are derived from its memberships
	// (membership_relationship) rather than stored: a component can be in several
	// systems, so there is no single pointer to keep. The name rather than an id, because a name is the address
	// the API speaks.
	PrimarySystem   *string
	PrimarySystemID *string
	SystemCount     int
	// PrimarySystemLabel, ParentLabel and LocationLabel are the labels of the
	// rows those names are of, "" where a row has none or there is no row.
	PrimarySystemLabel string
	ParentLabel        string
	LocationLabel      string
	// ReportsOnOthers is whether the component is, or was, the upstream end of a
	// manages or schedules relationship (#3739).
	ReportsOnOthers bool
	// ParentName and LocationName are how the API addresses this component's
	// placement. The *ID fields beside them are internal: a uuid is identity, never
	// a reference that leaves the process.
	ParentName   *string
	LocationName *string
	LocationID   *string
	ProductID    *string
	// ProductHandle is the product's kebab name, projected for display beside the id.
	ProductHandle *string
	// NameGenerated marks a name the platform picked (a stem+ordinal generator,
	// #627) rather than one an operator typed. False for every row that
	// existed before the generator landed; the gateway sets it explicitly on
	// insert once that generator writes.
	NameGenerated bool
	// Ordinal is the number the generator allocated for this row's name
	// (#681), stored rather than re-read out of the name by whoever needs it.
	// nil means the platform owns no number here: an operator typed the name,
	// or renamed the row and took the pen (:rename nulls this in the same
	// statement it clears NameGenerated). The two always agree, which the
	// recompute-and-compare invariant test pins.
	//
	// It is a storage fact, not a wire field: the bare render and, from #657
	// slice 2, a label rule's .Ordinal both read it server-side, and the
	// console already learns who holds the pen from NameGenerated.
	Ordinal *int
	// LabelGenerated is the LABEL's pen (#682), the same shape
	// NameGenerated is for the name: true means the platform owns
	// label and re-renders it from the resolved label rule on every
	// write that can change one of the rule's inputs. Setting the label by
	// hand clears it; clearing the field returns it.
	LabelGenerated bool
	// Path, PathSegments, and Renders are the dotted address and its two
	// display-only compact forms (#627 Task 15), attached by attachComponentPaths
	// after every GET or LIST fetch (see scopedConfig.attachPaths). Zero-value
	// (empty) on a row this gateway returns from a write path (create, update,
	// move, rename, resetName): those responses carry Name/NameGenerated fresh,
	// and the console's own query-invalidation refetch picks up Path moments
	// later, so leaving it empty here trades one render frame of staleness for
	// not doubling every write's query count.
	Path         string
	PathSegments []string
	Renders      Renders
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// ComponentSpec is the create input. ParentName nil makes a root component;
// SystemName / LocationName optionally bind it to a system and place it;
// ProductName optionally names the product (catalog SKU) it is an instance of.
type ComponentSpec struct {
	Name         string
	Label        string
	ParentName   *string
	SystemName   *string
	LocationName *string
	ProductName  *string
	// ExpectedName is the create form's precondition (#702, and its review): the
	// NAME the form previewed and locked its name field on. Nil is no
	// precondition, which is every caller that did not preview.
	//
	// The name rather than the ordinal, because the name is the claim: it carries
	// the stem, the suppression and the number in one value, so an edit to the
	// type that mints it invalidates the claim by construction where a number
	// would have passed. See confirmDraftedName.
	//
	// It is a precondition and NOT the name field. This never becomes the row's
	// name: the pen is Name above, and a create posting this has left it empty,
	// so the row stays name_generated. Posting it beside a typed name is refused
	// rather than ignored (ErrNameExpectedOnTypedName).
	ExpectedName *string
	// Match is the caller's update scopes, asked for when the component is a
	// service whose driver matches records (guardMatchScope, #3760).
	Match MatchUse
}

// ComponentPatch is the update input: nil fields unchanged.
//
// ProductName does NOT follow the clear convention: the #614 floor made
// product_id required (every component is an instance of a product, the
// "productless component" this comment used to describe no longer exists),
// so nil is unchanged and a name reclassifies, but an explicit empty string
// reclassifies to generic-device rather than clearing (see UpdateComponent's
// product_id CASE). The API refuses an empty-string product outright (422)
// before this is ever reached.
//
// There is deliberately no Name here. A rename is RenameComponent, its own act
// under its own permission, because it breaks the references an operator stored
// outside this system. There is deliberately no LocationName or ParentName
// here either (#627 Task 13): a placement change is its own act, MoveComponent,
// gated by component:move rather than component:update; see that function's
// doc comment for why.
type ComponentPatch struct {
	Label       *string
	ProductName *string
	// Match is the caller's update scopes, asked for when the new product's
	// driver matches records (guardMatchScope, #3760).
	Match MatchUse
}

// ComponentMove is the :move input: nil fields unchanged, an explicit empty
// string clears (an unplaced component, a root component), a name resolves to
// its id. ParentName is cycle-guarded and scope-injected like a location
// reparent: the new parent must be inside the caller's move scope and must not
// be the component itself or one of its own descendants. Clearing ParentName
// to root requires an all-scoped move grant (see MoveComponent's doc comment
// for why).
type ComponentMove struct {
	LocationName *string
	ParentName   *string
	// Secrets is the caller's secret scopes: a move that changes which
	// collector an endpoint resolves to sends the secrets attached to it
	// there, so it takes secret:bind over each (#3514). The zero value binds
	// nothing.
	Secrets SecretUse
	// Match is the caller's update scopes, asked for when the move gives a
	// service more to match (guardMatchScope, #3760).
	Match MatchUse
}

// --- component CRUD (read/delete via the generic helpers) --------------------

const componentCols = `id, name, coalesce(label, ''), parent_id,
	-- The primary membership, both forms: the name and label for display and the id
	-- as the canonical handle. The arc points at the primary key, so the join is by
	-- id. A name and its label are read together, as one array, in one probe.
	(select array[s.name, coalesce(s.label, '')] from system s join membership_relationship m on m.downstream_system_id = s.id
	  where m.upstream_component_id = component.id and m.is_primary) as primary_system,
	(select m.downstream_system_id from membership_relationship m where m.upstream_component_id = component.id and m.is_primary) as primary_system_id,
	(select count(*) from membership_relationship m where m.upstream_component_id = component.id) as system_count,
	location_id, product_id,
	-- The names the API addresses these by. The ids stay for the scope walks and
	-- tree joins, which are internal; a name is what leaves the process.
	(select array[p.name, coalesce(p.label, '')] from component p where p.id = component.parent_id) as parent_name,
	(select array[l.name, coalesce(l.label, '')] from location l where l.id = component.location_id) as location_name,
	(select pr.name from product pr where pr.id = component.product_id) as product_handle,
	name_generated, ordinal, label_generated,
	created_at, updated_at,
	-- Whether it manages or schedules anything, or did, ended relationships too:
	-- the fact a page needs to ask what it reported on others (#3739). One probe
	-- on each table's upstream index; these are the types that route values.
	-- Written as a range and an order, not "=" or exists (#3983): one service
	-- often holds nearly every link, so Postgres expects a match at once and
	-- reads the whole table for a component with none. It cannot guess that way
	-- from a range, and only an index that starts with the upstream gives the
	-- order without reading every link.
	(coalesce((select true from manages_relationship o
	    where o.upstream_component_id >= component.id and o.upstream_component_id <= component.id
	    order by o.upstream_component_id limit 1), false)
	  or coalesce((select true from schedules_relationship o
	    where o.upstream_component_id >= component.id and o.upstream_component_id <= component.id
	    order by o.upstream_component_id limit 1), false)) as reports_on_others`

func scanComponent(row pgx.Row) (*Component, error) {
	var c Component
	var system, parent, location []string
	if err := row.Scan(&c.ID, &c.Name, &c.Label, &c.ParentID, &system, &c.PrimarySystemID, &c.SystemCount,
		&c.LocationID, &c.ProductID, &parent, &location, &c.ProductHandle, &c.NameGenerated, &c.Ordinal, &c.LabelGenerated, &c.CreatedAt, &c.UpdatedAt, &c.ReportsOnOthers); err != nil {
		return nil, err
	}
	c.PrimarySystem, c.PrimarySystemLabel = nameAndLabel(system)
	c.ParentName, c.ParentLabel = nameAndLabel(parent)
	c.LocationName, c.LocationLabel = nameAndLabel(location)
	return &c, nil
}

// nameAndLabel is a related row's name and label from the array a read shape
// selects them as: nil and "" with no such row.
func nameAndLabel(ref []string) (name *string, label string) {
	if len(ref) != 2 {
		return nil, ""
	}
	return &ref[0], ref[1]
}

var componentConfig = scopedConfig[Component]{
	table: componentTable, cols: componentCols, resource: "component",
	scan: scanComponent, idOf: func(c *Component) string { return c.ID },
	notFound: ErrComponentNotFound, forbidden: ErrComponentForbidden, occupied: ErrComponentOccupied,
	attachPaths: attachComponentPaths,
}

// beforeComponentDelete is what a component's delete checks and lets go of before
// its row goes. An outpost's platform component goes only with its outpost
// (#1625). A service that keeps history of what the caller may not edit is
// refused (#3820), before anything the caller could clear out of the way for
// nothing. A component that still owns endpoints is occupied too (#138): the FK
// would SET NULL their component and strand them, and their tasks, in the
// all-scope-only bucket, so the delete is refused instead of cascaded (#528 owns
// cascade). Its systems' rules read it whether it fills a slot or not (#3696), so
// each is marked due while its memberships still say which they are.
func (p *PG) beforeComponentDelete(ctx context.Context, tx pgx.Tx, actorID string, before *Component, action scope.Set, edits Edits) error {
	if err := refusePlatformComponent(ctx, tx, before.ID); err != nil {
		return err
	}
	// A slot it fills is left with the delete (#3755): its admin may not be
	// able to update the system that holds the slot. The lock order is the
	// one an assignment uses: the position lock of each slot it fills, then
	// the member-write locks, then its row. The fills are read again under
	// the member-write locks (releaseFills), so a fill that lands on a
	// membership it already has, once the assignment commits, is seen too.
	if err := lockFillSlots(ctx, tx, "upstream_component_id", before.ID); err != nil {
		return err
	}
	if err := lockMemberWrite(ctx, tx, before.ID); err != nil {
		return err
	}
	if err := lockAdvisory(ctx, tx, recordServiceLock(before.ID)); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `select 1 from component where id = $1 for update`, before.ID); err != nil {
		return fmt.Errorf("storage: lock component %s for delete: %w", before.ID, err)
	}
	// Under the member-write lock, so no system it is in is missed.
	if err := refuseShared(ctx, tx, before.ID, nil, action, ErrSharedDelete); err != nil {
		return err
	}
	if err := lockLostWithService(ctx, tx, before.ID); err != nil {
		return err
	}
	if err := refuseHistoryOutside(ctx, tx, before.ID, edits); err != nil {
		return err
	}
	if err := refuseOwnedEndpoints(ctx, tx, before.ID); err != nil {
		return err
	}
	if err := p.releaseFills(ctx, tx, actorID, "upstream_component_id", before.ID); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `select downstream_system_id::text from membership_relationship where upstream_component_id = $1::uuid order by 1`, before.ID)
	if err != nil {
		return fmt.Errorf("storage: systems of component %s: %w", before.ID, err)
	}
	systems, err := scanNames(rows, "systems of a component")
	if err != nil {
		return err
	}
	if err := p.noteServiceGone(ctx, tx, before.ID); err != nil {
		return err
	}
	if err := p.rerunRules(ctx, tx, dataChange{kind: changedMembers, systems: systems}); err != nil {
		return err
	}
	// Its connections go with its row, and with them what was on those ports.
	var peers, ports []string
	if err := tx.QueryRow(ctx, portsOfPeersSQL, before.ID).Scan(&peers, &ports); err != nil {
		return fmt.Errorf("storage: read what component %s is connected to: %w", before.ID, err)
	}
	return p.rerunRules(ctx, tx, dataChange{kind: changedPorts, components: peers, ports: ports})
}

// refuseOwnedEndpoints is a *ComponentHasEndpointsError when any endpoint still
// names componentID as its owner. The count is the whole fleet's, not the
// caller's endpoint scope: occupancy is a fact about the row, and a scoped count
// would let a narrow caller delete a component out from under endpoints they
// cannot see.
func refuseOwnedEndpoints(ctx context.Context, q querier, componentID string) error {
	var n int
	if err := q.QueryRow(ctx, `select count(*) from endpoint where component = $1`, componentID).Scan(&n); err != nil {
		return fmt.Errorf("storage: count component endpoints: %w", err)
	}
	if n > 0 {
		return &ComponentHasEndpointsError{Count: n}
	}
	return nil
}

// attachComponentPaths fills every c's Path/.PathSegments/.Renders (#627
// Task 15): PathsOf's reverse walk for the addresses, whatever the page
// size (#643), and RenderDash/RenderBare's compact forms per row. The bare
// render's abbreviation comes from the component's own product's
// component_type, resolved through the same inherited-from-parent chain
// generateNameForProduct walks (resolveTypeFacts), so a component's bare
// render always compacts with the type its own name was minted against. A
// component with no product (unreachable through the API, which requires one,
// but not through a direct-gateway caller) or whose type resolves no abbrev
// anywhere in its chain gets "" and RenderBare's own no-abbrev fallback.
//
// The other half of the substitution, the ordinal, comes off the ROW (#681),
// not out of the name: the type is asked what to write, the row is asked
// whether there is a number to write at all. #654 had to resolve the stem
// here beside the abbrev so the render could confirm the segment was one that
// type minted; the column answers that directly now, so the stem is no longer
// read at all.
//
// full gates the abbrev resolution (review finding 3, task-15-review.md #2):
// componentTypeIDForProduct plus resolveTypeFacts' own ancestor walk (up to
// maxComponentTypeDepth levels) are two more queries, for renders.bare, a
// field no console surface reads (only renders.dash, which needs no abbrev
// at all). scopedList calls this with full=false; scopedGet, the one-row
// case where the extra cost is a single request's, not the whole fleet's,
// passes true. Resolved once per DISTINCT product across the page, not once
// per row: full is only ever true for a single row today, so that changes
// nothing observable now, and it stops the N+1 from returning the day a
// caller passes many rows with full=true.
// Path/PathSegments/Renders.Dash are computed either way, since those cost
// nothing beyond the walk the page already pays for.
func attachComponentPaths(ctx context.Context, q querier, cs []*Component, full bool) error {
	if len(cs) == 0 {
		return nil
	}
	ids := make([]string, 0, len(cs))
	for _, c := range cs {
		ids = append(ids, c.ID)
	}
	paths, err := PathsOf(ctx, q, componentTable, ids)
	if err != nil {
		return err
	}
	abbrevs := make(map[string]string) // product id -> its type's abbrev, resolved once
	for _, c := range cs {
		segs := paths[c.ID]
		c.PathSegments = segs
		c.Path = strings.Join(segs, ".")
		var abbrev string
		if full && c.ProductID != nil {
			a, done := abbrevs[*c.ProductID]
			if !done {
				if typeID, err := componentTypeIDForProduct(ctx, q, *c.ProductID); err == nil {
					if _, _, resolved, _, _, err := resolveTypeFacts(ctx, q, typeID); err == nil {
						a = resolved
					}
				}
				abbrevs[*c.ProductID] = a
			}
			abbrev = a
		}
		c.Renders = Renders{Dash: RenderDash(segs), Bare: RenderBare(segs, c.Ordinal, abbrev)}
	}
	return nil
}

func (p *PG) ListComponents(ctx context.Context, read scope.Set) ([]Component, error) {
	return scopedList(ctx, p, componentConfig, read)
}

func (p *PG) GetComponent(ctx context.Context, name string, read scope.Set) (*Component, error) {
	return scopedGet(ctx, p, componentConfig, name, read)
}

func (p *PG) DeleteComponent(ctx context.Context, actorID, name string, read, action scope.Set, edits Edits) error {
	cfg := componentConfig
	cfg.beforeDelete = func(ctx context.Context, p *PG, tx pgx.Tx, actorID string, before *Component) error {
		return p.beforeComponentDelete(ctx, tx, actorID, before, action, edits)
	}
	// Its variables go with it, re-evaluating what they reached, which can
	// cross a batch's locks: retried whole on a deadlock abort.
	_, err := retryDeadlock(ctx, func() (struct{}, error) {
		return struct{}{}, scopedDelete(ctx, p, cfg, actorID, name, read, action)
	})
	if err == nil {
		p.settleRecordValues()
	}
	return err
}

// ComponentNameTaken reports whether name is already used within the placement
// a create would actually land in (#627: the unique constraint is scoped to
// placement, not global, so availability has to be checked against the same
// bucket the constraint enforces or the advisory would false-positive on a
// name that is free in the operator's own room). parentRef wins over
// locationRef, mirroring CreateComponent's own placement resolution: a parent
// makes it a child (component_parent_name_key), no parent but a location makes
// it a room-level component (component_location_name_key), and neither is the
// unplaced/root bucket (component_orphan_name_key). Gated at the API by
// component:update.
//
// The AVAILABILITY is bucket-wide: a sibling the caller cannot read still
// takes the name, because the unique constraint it predicts is. The REFERENCE
// that selects the bucket is not (#3008): the parent resolves within read (the
// caller's component:read) and the location within locationRead, through
// resolvePlacementRef, so a reference the caller cannot read answers the
// not-found a reference to nothing answers, and the advisory is not a probe
// of which names exist outside the caller's read (ADR-1343, ADR-1964). An
// ambiguity is judged within that read scope, so its candidates are rows the
// caller may already read and are named.
//
// The advisory serves a CREATE form. A rename form asks :rename with
// validate_only instead, which resolves the row being renamed in the rename's
// own scopes and never names its placement at all (ADR-3008).
func (p *PG) ComponentNameTaken(ctx context.Context, name string, parentRef, locationRef *string, read, locationRead scope.Set) (bool, error) {
	var exists bool
	switch {
	case parentRef != nil && *parentRef != "":
		parent, err := resolvePlacementRef(ctx, p.pool, componentConfig, *parentRef, read)
		if err != nil {
			return false, err
		}
		if err := p.pool.QueryRow(ctx, `select exists(select 1 from component where parent_id = $1 and name = $2)`, parent.ID, name).Scan(&exists); err != nil {
			return false, fmt.Errorf("storage: component name taken: %w", err)
		}
	case locationRef != nil && *locationRef != "":
		loc, err := resolvePlacementRef(ctx, p.pool, locationConfig, *locationRef, locationRead)
		if err != nil {
			return false, err
		}
		if err := p.pool.QueryRow(ctx, `select exists(select 1 from component where parent_id is null and location_id = $1 and name = $2)`, loc.ID, name).Scan(&exists); err != nil {
			return false, fmt.Errorf("storage: component name taken: %w", err)
		}
	default:
		if err := p.pool.QueryRow(ctx, `select exists(select 1 from component where parent_id is null and location_id is null and name = $1)`, name).Scan(&exists); err != nil {
			return false, fmt.Errorf("storage: component name taken: %w", err)
		}
	}
	return exists, nil
}

// CreateComponent inserts a component under an optional parent, bound to an
// optional system and location, writing the audit row in the same transaction.
// A root component requires an all create scope, or a location in the create
// scope's cross-tier roots (#1498, placeAdmits); a child requires the parent in
// the create scope. spec.Name empty is not an error: it is the operator
// handing the pen to the platform (#627 Task 14), which mints
// "<resolved-stem>-<n>" from the classified product's component_type once
// placement and product are both resolved, below.
//
// locationRead and systemUpdate are the PLACEMENT's scopes, not the
// component's: create says who may write a component, these say which rows the
// component may be placed against. locationRead is the same set the draft render
// takes for the same reference (#700), because the label this stamps is rendered
// from the location and naming one is a read of it.
//
// systemRead and systemUpdate are BOTH taken for the one system reference
// (#707, and its review). A system named here is not decoration on this row, it
// is a MEMBERSHIP insert into membership_relationship, the same row PUT
// /systems/{name}/members/{component} writes under the system:update permission
// and the system:update scope, so what the bind requires is the update set. What
// decides the REFUSAL is the read set: a caller that cannot see the row gets the
// non-disclosing not-found, and a caller that can gets a forbidden naming the
// authority it is missing rather than a denial that the row exists. Two sets, two
// different questions. See resolvePlacementWriteRef.
func (p *PG) CreateComponent(ctx context.Context, actorID string, spec ComponentSpec, read, create, locationRead, systemRead, systemUpdate scope.Set) (*Component, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin create component: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	ctx = placeRightsGiven(ctx, read, create, locationRead, systemRead, systemUpdate)
	joins := &newJoins{}
	c, err := p.createComponentTx(ctx, tx, actorID, spec, read, create, locationRead, systemRead, systemUpdate, joins)
	if err != nil {
		return nil, err
	}
	if _, err := joins.refuseGains(ctx, tx); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit create component: %w", err)
	}
	return c, nil
}

// resolveComponentParent is resolveCreateParentRef on the component tier, with
// the parent-specific sentinels a create, a draft and a move answer: inside
// write, the parent; readable but outside write, ErrParentComponentForbidden
// (403, naming the scope); unreadable or nowhere, ErrParentComponentNotFound
// (404), one answer for both (#1964).
func resolveComponentParent(ctx context.Context, q querier, ref string, read, write scope.Set) (*Component, error) {
	parent, err := resolveCreateParentRef(ctx, q, componentConfig, ref, "component", read, write)
	switch {
	case errors.Is(err, ErrComponentNotFound):
		return nil, ErrParentComponentNotFound
	case errors.Is(err, ErrComponentForbidden):
		return nil, ErrParentComponentForbidden
	}
	return parent, err
}

// productToMake is the id of the product ref names, and whether it matches records.
func productToMake(ctx context.Context, tx pgx.Tx, ref string) (id string, matches bool, err error) {
	err = tx.QueryRow(ctx, `select id, `+productMatchesSQL+` from `+refRows("product", ref)+` product where `+catalogRefCol(ref)+` = $1`, ref).Scan(&id, &matches)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, ErrProductNotFound
	} else if err != nil {
		return "", false, fmt.Errorf("storage: resolve product %q: %w", ref, err)
	}
	return id, matches, nil
}

// createComponentTx is CreateComponent inside a transaction the caller owns, so a composite write (adding
// a simulated system) can create it alongside the rest and commit once. joins
// takes the system it is made in: the owner of the transaction calls refuseGains
// before it commits.
func (p *PG) createComponentTx(ctx context.Context, tx pgx.Tx, actorID string, spec ComponentSpec, read, create, locationRead, systemRead, systemUpdate scope.Set, joins *newJoins) (*Component, error) {

	// An operator-typed name is validated now, before any other resolve, so a
	// bad slug fails fast (the existing behavior). A generated name is
	// validated too, but later (inside generateComponentName itself, the one
	// place every generation call site funnels through): an empty or bad
	// stem is only knowable once placement and product resolve below, and an
	// invariant a comment merely asserts, rather than a callee enforces, is
	// exactly the shape that let "-1" through review the first time.
	if spec.Name != "" {
		if err := ValidateName("component", spec.Name); err != nil {
			return nil, err
		}
	}

	var parentID *string
	if spec.ParentName == nil {
		// A root is placed by its location alone: with neither an all scope
		// nor a location named under a location grant there is nothing that
		// could admit it, so it is refused before any reference resolves.
		if !rootPlaceable(create, spec.LocationName != nil) {
			return nil, ErrComponentRootForbidden
		}
	} else {
		// The three-way split on the parent (#1964): inside create it is
		// used, readable but outside create is the 403 that names the scope,
		// and unreadable answers what a parent that does not exist answers.
		parent, err := resolveComponentParent(ctx, tx, *spec.ParentName, read, create)
		if err != nil {
			return nil, err
		}
		// An outpost's platform component takes no child (#1625).
		if err := refusePlatformComponent(ctx, tx, parent.ID); err != nil {
			return nil, err
		}
		parentID = &parent.ID
	}

	// A system named at create becomes a MEMBERSHIP rather than a column on the
	// component: the relation lives in membership_relationship, and this is simply the first
	// one. Resolved here so an unknown name is a 422 before anything is written,
	// and its id is what the membership insert below binds (#627): the
	// component's own name is not yet even the row's final resolved handle at
	// that point, and re-deriving the system's id from *spec.SystemName a
	// second time would risk landing on a different row entirely once names
	// scope to placement.
	var sysID string
	if spec.SystemName != nil {
		// A cross-tier bind, so neither the caller's create scope (resolved for
		// "component", which can never match a system's own ancestor chain) nor
		// existence alone decides it (#700): what decides is a scope resolved for
		// the system tier. Which one depends on the question. What the bind
		// REQUIRES is system:update, because the insert below is a membership
		// write (#707). What the refusal MAY SAY is decided by system:read, so a
		// system the caller can GET is refused by name of the missing authority
		// and one it cannot is refused as absent.
		sys, err := resolvePlacementWriteRef(ctx, tx, systemConfig, *spec.SystemName, systemRead, systemUpdate)
		if errors.Is(err, ErrSystemForbidden) {
			return nil, ErrSystemBindForbidden
		}
		if err != nil {
			return nil, err // ErrSystemNotFound -> 422
		}
		sysID = sys.ID
	}
	var locationID *string
	if spec.LocationName != nil {
		// The same guard on the other placement fact: a component's map reads
		// its location's LABEL, so the location resolves in the caller's own
		// location:read scope.
		loc, err := resolvePlacementRef(ctx, tx, locationConfig, *spec.LocationName, locationRead)
		if err != nil {
			return nil, err // ErrLocationNotFound -> 422
		}
		if spec.ParentName == nil {
			if ok, err := placeAdmits(ctx, tx, loc.ID, create); err != nil {
				return nil, err
			} else if !ok {
				return nil, ErrComponentRootForbidden
			}
		}
		locationID = &loc.ID
	}

	// product is a catalog, not a scoped tree: resolve by id (product id is its
	// pk/name) with a plain lookup, not scopedByName. An unknown id is
	// ErrProductNotFound -> 422 (the FK below is the belt-and-suspenders).
	var productID *string
	matches := false
	if spec.ProductName != nil {
		var pid string
		var err error
		if pid, matches, err = productToMake(ctx, tx, *spec.ProductName); err != nil {
			return nil, err
		}
		productID = &pid
	}

	// A service that matches records has a scope from the moment it is made, so
	// its placement is held still until the guard below has read it. So is the
	// place of the system it is made in, for a caller who could gain by it.
	if matches {
		if err := lockPlacementWrite(ctx, tx); err != nil {
			return nil, err
		}
	}
	if spec.SystemName != nil {
		if err := lockJoins(ctx, tx); err != nil {
			return nil, err
		}
	}

	// name empty means "generate one": resolved now, after placement and
	// product are both known, since the stem comes from the product's
	// component_type and the ordinal from siblings at this exact placement.
	// The effective product id is resolved here even when spec.ProductName was
	// nil (the same generic-device fallback the insert below applies at the
	// SQL level) because the generator needs to know which component_type it
	// is minting from; the API layer requires an explicit product on create,
	// so this fallback only matters to a caller that writes the gateway
	// directly, exactly like the insert's own COALESCE.
	name := spec.Name
	generated := name == ""
	// nil unless the platform picked the name: an operator-typed name has no
	// ordinal the platform owns, and the column says so by being absent (#681).
	var ordinal *int
	if generated {
		genProductID := productID
		if genProductID == nil {
			id, err := genericDeviceProductID(ctx, tx)
			if err != nil {
				return nil, err
			}
			genProductID = &id
		}
		genName, n, err := generateNameForProduct(ctx, tx, *genProductID, parentID, locationID, nil)
		if err != nil {
			return nil, err
		}
		name, ordinal = genName, &n
	}
	// The form's precondition, checked under the lock that allocated the number
	// and before anything is written (#702): a create that would land a name the
	// operator was never shown is refused with the name it would have landed, not
	// silently renamed.
	if err := confirmDraftedName(spec.ExpectedName, ordinal, name); err != nil {
		return nil, err
	}

	// product is required (the floor: every component is an instance of a
	// product), so an unclassified write here defaults to the generic device
	// the product_type_backfill migration guarantees exists. The API layer
	// requires an explicit product on create (a stricter operator-facing
	// gate naming the generics); this default only ever fires below it, for a
	// caller that writes the gateway directly (seed, devseed, tests).
	// An empty label is the operator handing the LABEL's pen to the
	// platform, exactly as an empty name hands over the name's (#682). The row
	// is inserted with no label and stamped below, once it exists and its
	// classification is resolvable.
	c, err := scanComponent(tx.QueryRow(ctx, `
		insert into component (name, label, parent_id, location_id, product_id, name_generated, ordinal, label_generated)
		values ($1, $2, $3, $4, coalesce($5::uuid, (select id from product where namespace = 'builtin' and name = 'generic-device')), $6, $7, $8)
		returning `+componentCols,
		name, labelOrNull(spec.Label), parentID, locationID, productID, generated, ordinal, strings.TrimSpace(spec.Label) == ""))
	if err != nil {
		return nil, mapComponentWriteErr(err)
	}
	if matches {
		if err := guardMatchScope(ctx, tx, c.ID, nil, spec.Match); err != nil {
			return nil, err
		}
	}
	// The membership after the row exists, both ids already in hand (sysID
	// above, c.ID from the insert just returned). Re-read so the returned
	// component carries the primary it just gained.
	if spec.SystemName != nil {
		joins.joining(newJoin{parentID: parentID, locationID: locationID, systemID: sysID})
		if _, err := addMemberTx(ctx, tx, sysID, c.ID); err != nil {
			return nil, err
		}
		if c, err = scanComponent(tx.QueryRow(ctx,
			`select `+componentCols+` from component where id = $1`, c.ID)); err != nil {
			return nil, fmt.Errorf("storage: re-read component after membership: %w", err)
		}
	}
	// The stamp runs AFTER the membership, not before it (#685). A label can
	// read its primary system's type, and the membership above is what decides
	// which system that is: stamping first rendered every create-with-a-system
	// against no system at all, wrote that, and left the row stale until some
	// later write happened to touch it. This is also why the membership path
	// below does not need a cascade of its own for a create.
	if c, err = p.stampComponentLabel(ctx, tx, c); err != nil {
		return nil, err
	}
	if err := writeAuditRes(ctx, tx, actorID, "create", "component", c.ID, nil, c); err != nil {
		return nil, err
	}
	if spec.SystemName != nil {
		// The system's rules read every component in it (#3696).
		if err := p.rerunRules(ctx, tx, dataChange{kind: changedMembers, systems: []string{sysID}}); err != nil {
			return nil, err
		}
	}
	return c, nil
}

// componentIsDescendant reports whether candidateID is targetID or a descendant
// of it: the cycle guard for a reparent, which must not move a component under
// itself or one of its own children. The recursive walk down parent_id mirrors
// locationIsDescendant on the component tree.
func (p *PG) componentIsDescendant(ctx context.Context, q querier, targetID, candidateID string) (bool, error) {
	var ok bool
	err := q.QueryRow(ctx, `
		with recursive sub(id) as (
			select id from component where id = $1
			union all
			select c.id from component c join sub on c.parent_id = sub.id
		) cycle id set is_cycle using path
		select exists(select 1 from sub where id = $2)`,
		targetID, candidateID).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("storage: component descendant check: %w", err)
	}
	return ok, nil
}

// UpdateComponent patches a component by name with the three-way scope split
// and in-transaction audit. Only product is classification here; a product
// swap does not move the component's own health any more: that is purely
// its active alarms (#626). It changes its typed-slot classification for the
// NEXT assignment, and what kind of thing its systems' rules read it as (#3756).
//
// Placement (a relocate or a reparent) is NOT here (#627 Task 13): it is its
// own act, MoveComponent, gated by component:move. See that function's doc
// comment.
//
// A product change re-judges the component's event rules and marks its calc
// rules, which can cross a calc tick's locks (calc_eval.go's lock order), so
// the write is retried whole on a deadlock abort (retryDeadlock).
func (p *PG) UpdateComponent(ctx context.Context, actorID, name string, patch ComponentPatch, read, action scope.Set) (*Component, error) {
	return retryDeadlock(ctx, func() (*Component, error) {
		return p.updateComponentOnce(ctx, actorID, name, patch, read, action)
	})
}

// updateComponentOnce is one attempt at UpdateComponent's transaction.
func (p *PG) updateComponentOnce(ctx context.Context, actorID, name string, patch ComponentPatch, read, action scope.Set) (*Component, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin update component: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	before, err := resolveScoped(ctx, tx, componentConfig, name, read, action)
	if err != nil {
		return nil, err
	}
	// An outpost's platform component stays the outpost product (#1625); its label
	// is the operator's like any row's.
	if patch.ProductName != nil {
		if err := refusePlatformComponent(ctx, tx, before.ID); err != nil {
			return nil, err
		}
	}
	// A product reference arrives as a handle or a uuid; the column stores the
	// uuid. An unknown one resolves to nothing and is reported by name.
	var patchProductID *string
	matches := false
	if patch.ProductName != nil && *patch.ProductName != "" {
		var pid string
		err := tx.QueryRow(ctx, `select id, `+productMatchesSQL+` from `+refRows("product", *patch.ProductName)+` product where `+catalogRefCol(*patch.ProductName)+` = $1`, *patch.ProductName).Scan(&pid, &matches)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrProductNotFound
		} else if err != nil {
			return nil, fmt.Errorf("storage: resolve product %q: %w", *patch.ProductName, err)
		}
		patchProductID = &pid
	}
	// A product whose driver matches records gives the component a match
	// scope, guarded below. The placement lock comes before any row lock.
	var reachedBefore map[string]matchReach
	if matches {
		if err := lockPlacementWrite(ctx, tx); err != nil {
			return nil, err
		}
		if reachedBefore, err = matchReaches(ctx, tx, before.ID); err != nil {
			return nil, err
		}
	}
	// A product patch that leaves the component still platform-owned (#627
	// Task 14) may no longer fit its old stem: an interactive-display's
	// "display-1" reclassified to a mic-type product needs a mic stem, not
	// its old one. before.NameGenerated is the read of record; an
	// operator-typed name (RenameComponent clears the flag forever) is never
	// touched by a reclassify. Computed before the write below so both land
	// in the same UPDATE and the same audit image.
	//
	// ordinalPatch travels with namePatch and is non-nil exactly when it is:
	// a recomputed name and the number it was minted from are one fact, so
	// they land in one UPDATE and one audit image (#681).
	//
	// The guard is the STEM the mint reads actually moving, not the product
	// field being present in the patch (#691), and not the product id changing
	// either. A presence test re-mints on a save that re-states the product a
	// component already has, and an id test re-mints on a swap between two
	// products of one component_type; neither changes an input to the mint, so
	// neither should touch the name, and re-minting anyway MOVES it whenever a
	// lower ordinal was freed in the meantime ("display-2" becomes "display-1")
	// under component:update, with no rename requested and possibly no
	// component:rename grant held. That is ADR-0101's derivation, and the
	// second clause is where this tier's guard parts company with the system
	// tier's: a component reaches its stem THROUGH a product, one hop further
	// than a system_type, so the classification an operator picks is not the
	// fact the name is minted from.
	var (
		namePatch    *string
		ordinalPatch *int
	)
	if patch.ProductName != nil && before.NameGenerated {
		finalProductID := patchProductID
		if finalProductID == nil {
			// An explicit empty string reclassifies to generic-device, the
			// same fallback the product_id CASE below applies at the SQL
			// level; the generator needs the id as a plain Go value to find
			// generic-device's own component_type.
			id, err := genericDeviceProductID(ctx, tx)
			if err != nil {
				return nil, err
			}
			finalProductID = &id
		}
		moved, err := productStemMoved(ctx, tx, before.ProductID, *finalProductID)
		if err != nil {
			return nil, err
		}
		if moved {
			newName, newOrdinal, err := generateNameForProduct(ctx, tx, *finalProductID, before.ParentID, before.LocationID, &before.ID)
			if err != nil {
				return nil, err
			}
			namePatch, ordinalPatch = &newName, &newOrdinal
		}
	}
	// A product patch moves the component out of its product's event rule
	// bindings and into the new product's, so the rules either binds are
	// re-judged below against the bindings before (#3252).
	//
	// The move serializes with a binding write on either product, and on the
	// component (newRuleEvaluator's lock order): the component's row first,
	// then its old and new products' rows FOR SHARE, so no binding of either
	// can land, move or go between this read and the rebind below.
	var (
		bindingsBefore []bindingRow
		priorProduct   string
	)
	if patch.ProductName != nil {
		if err := tx.QueryRow(ctx, `select product_id::text from component where id = $1::uuid for no key update`, before.ID).
			Scan(&priorProduct); err != nil {
			return nil, fmt.Errorf("storage: lock component %s: %w", before.Name, err)
		}
		nextProduct := ""
		if patchProductID != nil {
			nextProduct = *patchProductID
		} else if nextProduct, err = genericDeviceProductID(ctx, tx); err != nil {
			return nil, err
		}
		if err := lockProductRows(ctx, tx, "share", priorProduct, nextProduct); err != nil {
			return nil, err
		}
		if bindingsBefore, err = readBindingsOn(ctx, tx, before.ID, priorProduct); err != nil {
			return nil, err
		}
	}
	setLabel, labelVal := labelPatch(patch.Label)
	after, err := scanComponent(tx.QueryRow(ctx, `
		update component set
			name         = coalesce($5, name),
			ordinal      = coalesce($6::integer, ordinal),
			-- label is two-state here, and the two states are carried by two
			-- parameters rather than by overloading one: $8 says whether the
			-- caller named the field at all, $2 is the value, and Go has already
			-- decided that an empty or whitespace-only value is SQL NULL
			-- (labelOrNull, ADR-0118). A single coalesce($2, label) cannot
			-- express the difference between "leave it" and "clear it", which is
			-- exactly the write an operator makes when they hand the pen back
			-- ($7 below, acted on by the stamp after this statement, #682).
			label = case when $8::boolean then $2 else label end,
			label_generated = $7,
			-- product_id has no clear state: the floor makes it NOT NULL, so unlike
			-- a three-state placement field there is no empty-string-means-null
			-- branch here to attempt (that used to be the case before the #614
			-- floor, and would now fail loudly on the column's NOT NULL). A nil
			-- field is unchanged; an explicit empty string reclassifies to
			-- generic-device, the same fallback CreateComponent applies to an
			-- unclassified create, rather than attempting a write the column can
			-- no longer accept. Anything else names a product by handle or uuid,
			-- resolved to its id (an unknown one lands as NULL and is caught
			-- below). The API refuses an empty-string product before this is ever
			-- reached (422), so this branch only matters to a caller that writes
			-- the gateway directly.
			product_id   = case
				when $3::text is null then product_id
				when $3 = '' then (select id from product where namespace = 'builtin' and name = 'generic-device')
				else $4::uuid
			end,
			updated_at   = now()
		where id = $1
		returning `+componentCols,
		before.ID, labelVal, patch.ProductName, patchProductID, namePatch, ordinalPatch,
		labelPen(before.LabelGenerated, patch.Label), setLabel))
	if err != nil {
		return nil, mapComponentWriteErr(err)
	}
	if matches {
		if err := guardMatchScope(ctx, tx, after.ID, reachedBefore, patch.Match); err != nil {
			return nil, err
		}
	}
	// A reclassify changes the type, product and vendor facts a rule reads, and
	// clearing the label hands the pen back; both land here, after the row is
	// final, so the audit image below carries the label it just changed (#682).
	if after, err = p.stampComponentLabel(ctx, tx, after); err != nil {
		return nil, err
	}
	if namePatch != nil {
		if err := announceOutpostsOf(ctx, tx, pathDependentOutpostsSQL, after.ID); err != nil {
			return nil, err
		}
	}
	if err := writeAuditRes(ctx, tx, actorID, "update", "component", after.ID, before, after); err != nil {
		return nil, err
	}
	// A product swap does not move the component's own health (see the doc comment
	// above): that is its own active alarms, unaffected by what it is
	// classified as. The next AssignSlot is where a changed product matters.
	// It does move which event rules are bound to it (#941, #3252): a rule it
	// came into judges its newest sample now, and one it left ends its
	// conditions here, so neither waits on a sample a transition-only input
	// may never send.
	// And it moves which component calc rules select it (#1015). The three
	// steps keep the lock order a sample write takes: the event rule rows,
	// then the calc marks, then the series and health locks the judging takes.
	if before.ProductID == nil || after.ProductID == nil || *before.ProductID != *after.ProductID {
		var rs ruleReselect
		if patch.ProductName != nil {
			if rs, err = lockMoveReselect(ctx, tx, after.ID, priorProduct, bindingsBefore); err != nil {
				return nil, err
			}
		}
		if err := p.markComponentCalcRules(ctx, tx, after.ID); err != nil {
			return nil, err
		}
		if err := p.applyReselect(ctx, tx, actorID, rs, after.ID); err != nil {
			return nil, err
		}
		// Its systems' rules read what kind of thing it is (#3756).
		if err := p.markSystemsOf(ctx, tx, `select $1::uuid`, after.ID); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit update component: %w", err)
	}
	return after, nil
}

// MoveComponent relocates and/or reparents a component by name, the same
// three-way scope split as UpdateComponent, in its own transaction with its
// own DISTINCT audit verb ("move", not "update"). Its own act, not a PATCH
// field (#627 Task 13): splitting placement out of the single four-column
// UPDATE UpdateComponent used to run turns one operator gesture that touched
// both product and placement together into two transactions and two audit
// rows if a caller wants both, the same tradeoff RenameComponent already
// established for name-plus-other-field edits, and is deliberate here for the
// same reason rename earned its own act: a placement change is an
// authorization act, not a label edit, so it deserves its own grant
// (component:move) and its own audit trail entry, not a side effect that
// rides along with a label or product PATCH.
//
// The ADR this closes: a PATCH that cleared parent_id used to lift a row out
// of every subtree scope with no check at all (UpdateComponent's old reparent
// branch only guarded the non-empty case), while CREATING the same root
// component already required an all-scoped grant. Clearing ParentName to root
// here now requires action.All too, closing that gap. Health is unaffected: a
// component's own verdict is purely its active alarms (#626), so neither a
// relocate nor a reparent has ever moved it, and this move continues that.
//
// A move changes what the component (and, by a reparent, its subtree)
// resolves its variables to, so it evaluates them again by the rules that
// read any, as a variable write does (ownersMoved, #3255); that can cross a
// batch's locks, so the move is retried whole on a deadlock abort.
func (p *PG) MoveComponent(ctx context.Context, actorID, name string, move ComponentMove, read, action, locationRead scope.Set) (*Component, error) {
	ctx = placeRightsGiven(ctx, read, action, locationRead)
	return retryDeadlock(ctx, func() (*Component, error) {
		return p.moveComponentOnce(ctx, actorID, name, move, read, action, locationRead)
	})
}

// moveComponentOnce is one attempt at MoveComponent's transaction.
func (p *PG) moveComponentOnce(ctx context.Context, actorID, name string, move ComponentMove, read, action, locationRead scope.Set) (*Component, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin move component: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := lockPlacementWrite(ctx, tx); err != nil {
		return nil, err
	}

	before, err := resolveScoped(ctx, tx, componentConfig, name, read, action)
	if err != nil {
		return nil, err
	}
	// An outpost's platform component stays unplaced in the platform system
	// (#1625).
	if err := refusePlatformComponent(ctx, tx, before.ID); err != nil {
		return nil, err
	}
	// The location arrives as a name, the column holds an id: resolve the set
	// branch to its id while leaving nil (unchanged) and "" (clear) intact, the
	// same three-state the system relocate uses.
	locationPatch := move.LocationName
	if move.LocationName != nil && *move.LocationName != "" {
		// resolvePlacementRef, exactly as the create binds it (#700): the
		// destination is cross-tier, so action (resolved for "component") can
		// never match it, and the stamp below re-renders this component's label
		// from the DESTINATION's, so a relocate hands back a location's label
		// the same way a create into it does. The caller's location:read scope
		// is what decides whether it may.
		loc, err := resolvePlacementRef(ctx, tx, locationConfig, *move.LocationName, locationRead)
		if err != nil {
			return nil, err // ErrLocationNotFound -> mapped to 422 by the API
		}
		locationPatch = &loc.ID
	}
	// A move INTO a location takes the label lock before it writes (#2552): the
	// foreign key's KEY SHARE on the location does not conflict with a relabel's
	// NO KEY UPDATE, so without it the stamp below could read the location's
	// pre-edit label while the cascade's scan snapshot predates this row.
	// Queued behind the cascade, the stamp reads the committed label; ahead of it,
	// the cascade's scan sees the row. Taken before this transaction locks any
	// row, so it closes no cycle with a cascade (see Locking in label_recompute.go).
	if locationPatch != nil && *locationPatch != "" {
		if err := lockLabelRecompute(ctx, tx); err != nil {
			return nil, err
		}
	}
	// The parent is a reparent within the component tree: resolve within the
	// caller's action scope (resolveComponentParent, the create's own split),
	// which requires the new parent inside that scope, judges ambiguity inside
	// it too, and refuses a parent outside read as if it did not exist; then
	// cycle-guard against moving the component under itself or a descendant.
	// nil leaves the parent untouched.
	parentPatch := move.ParentName
	if move.ParentName != nil {
		if *move.ParentName == "" {
			// Clearing to root: the same authorization CreateComponent already
			// enforces for a root component. See the doc comment above: the old
			// UpdateComponent patch had no such guard on this branch at all.
			if !action.All {
				return nil, ErrComponentForbidden
			}
		} else {
			parent, err := resolveComponentParent(ctx, tx, *move.ParentName, read, action)
			if err != nil {
				return nil, err
			}
			// Nor does it take a child.
			if err := refusePlatformComponent(ctx, tx, parent.ID); err != nil {
				return nil, err
			}
			descendant, err := p.componentIsDescendant(ctx, tx, before.ID, parent.ID)
			if err != nil {
				return nil, err
			}
			if descendant {
				return nil, ErrComponentCycle
			}
			parentPatch = &parent.ID
		}
	}
	// A still-platform-owned name (#627 Task 14) is scoped to the OLD
	// placement's siblings; a move changes that bucket, so the ordinal (and
	// with it the whole name) may no longer be what a fresh generate would
	// pick. The stem does not move: it is resolved from before.ProductID's
	// component_type chain, which a placement change does not touch, so the
	// re-mint below re-resolves the same stem and only the number shifts. An
	// operator-typed name (RenameComponent clears the flag forever) is left
	// exactly where the operator put it.
	//
	// effLocationID/effParentID decode the same three-state patches the
	// UPDATE's own CASE expressions apply (nil unchanged, "" clear, else
	// set), computed here in Go because the generator needs the DESTINATION
	// scope to scan siblings in, not the component's placement as it reads
	// right now.
	//
	// The guard is the BUCKET actually moving, not merely the row being
	// platform-named (#696), the same shape MoveSystem carries and the same
	// defect ADR-0101 refused on the reclassify path: a :move that re-states
	// the placement the component already has (a pre-filled move form's shape,
	// and this verb requires at least one field, so re-stating the current one
	// is the ordinary path) changes no input to the mint, and re-minting
	// anyway MOVES the name whenever a lower ordinal was freed in the meantime,
	// under component:move with no rename requested. The comparison is on the
	// bucket rather than on the two pointers because a parent WINS over a
	// location: relocating a parented component leaves it in the same parent
	// bucket, so its name must not move either.
	var (
		namePatch    *string
		ordinalPatch *int
	)
	if before.NameGenerated {
		effLocationID := before.LocationID
		if locationPatch != nil {
			if *locationPatch == "" {
				effLocationID = nil
			} else {
				v := *locationPatch
				effLocationID = &v
			}
		}
		effParentID := before.ParentID
		if parentPatch != nil {
			if *parentPatch == "" {
				effParentID = nil
			} else {
				v := *parentPatch
				effParentID = &v
			}
		}
		from := componentNameScope(before.ParentID, before.LocationID)
		to := componentNameScope(effParentID, effLocationID)
		if from.bucket != to.bucket {
			productID := ""
			if before.ProductID != nil {
				productID = *before.ProductID
			}
			newName, newOrdinal, err := generateNameForProduct(ctx, tx, productID, effParentID, effLocationID, &before.ID)
			if err != nil {
				return nil, err
			}
			namePatch, ordinalPatch = &newName, &newOrdinal
		}
	}
	// A move changes which placement bindings reach the component and its
	// subtree (#3514), so the collectors its endpoints leave and land on both
	// hear, as of before the write and after it.
	reachBefore, err := placementReach(ctx, tx, "component", &before.ID)
	if err != nil {
		return nil, err
	}
	// It also changes what a service, this one or one inside it, can match.
	reachedBefore, err := matchReaches(ctx, tx, before.ID)
	if err != nil {
		return nil, err
	}
	// And which services can match it and what moves with it.
	matchedBefore, err := servicesOverComponent(ctx, tx, before.ID)
	if err != nil {
		return nil, err
	}
	if !action.All {
		brings, err := componentBrings(ctx, tx, before.ID)
		if err != nil {
			return nil, err
		}
		if err := refuseShared(ctx, tx, before.ID, brings, action, ErrSharedMove); err != nil {
			return nil, err
		}
	}
	watch, err := watchPlaces(ctx, tx, componentTable, before.ID)
	if err != nil {
		return nil, err
	}
	after, err := scanComponent(tx.QueryRow(ctx, `
		update component set
			name        = coalesce($4, name),
			-- The number the new name was minted from, recorded with it: a move
			-- changes the bucket, so the old bucket's ordinal is no more true of
			-- the row than the old name was (#681).
			ordinal     = coalesce($5::integer, ordinal),
			location_id = case
				when $2::text is null then location_id
				when $2 = '' then null
				else $2::uuid
			end,
			parent_id   = case
				when $3::text is null then parent_id
				when $3 = '' then null
				else $3::uuid
			end,
			updated_at  = now()
		where id = $1
		returning `+componentCols,
		before.ID, locationPatch, parentPatch, namePatch, ordinalPatch))
	if err != nil {
		return nil, mapComponentWriteErr(err)
	}
	if err := guardMatchScope(ctx, tx, after.ID, reachedBefore, move.Match); err != nil {
		return nil, err
	}
	matchedAfter, err := servicesOverComponent(ctx, tx, after.ID)
	if err != nil {
		return nil, err
	}
	// A service that moves with it never matches itself or what moves with
	// it, and where it matches is guardMatchScope's, above.
	moved, err := componentBrings(ctx, tx, after.ID)
	if err != nil {
		return nil, err
	}
	for _, id := range moved {
		delete(matchedAfter, id)
	}
	if err := guardMatchedMove(ctx, tx, matchedBefore, matchedAfter, func() ([]string, []string, error) {
		return moved, nil, nil
	}, move.Match); err != nil {
		return nil, err
	}
	if err := watch.gained(ctx, tx); err != nil {
		return nil, err
	}
	if err := requireRightAtNewPlace(ctx, tx, componentTable, after.ID, locationPatch, action); err != nil {
		return nil, err
	}
	// A move re-mints the ordinal, which a rule reads, so a platform-owned
	// label follows it (#682).
	if after, err = p.stampComponentLabel(ctx, tx, after); err != nil {
		return nil, err
	}
	reachAfter, err := placementReach(ctx, tx, "component", &after.ID)
	if err != nil {
		return nil, err
	}
	if err := p.guardMovedSecrets(ctx, tx, reachBefore, reachAfter, move.Secrets); err != nil {
		return nil, err
	}
	if err := claimMovedSimAddresses(ctx, tx, reachBefore, reachAfter); err != nil {
		return nil, err
	}
	if err := announceMoved(ctx, tx, reachBefore, reachAfter); err != nil {
		return nil, err
	}
	// A reparent changes the ancestor chain the whole subtree resolves its
	// component secrets along; a relocation changes only this component's
	// location chain, since a child does not inherit its parent's location.
	// A re-minted name reaches its path dependents.
	switch {
	case !sameOptional(before.ParentID, after.ParentID):
		if err := announceOutpostsOf(ctx, tx, subtreeComponentOutpostsSQL, after.ID); err != nil {
			return nil, err
		}
	case !sameOptional(before.LocationID, after.LocationID):
		if err := announceOutpostsOf(ctx, tx, componentOutpostsSQL, after.ID); err != nil {
			return nil, err
		}
	}
	if namePatch != nil {
		if err := announceOutpostsOf(ctx, tx, pathDependentOutpostsSQL, after.ID); err != nil {
			return nil, err
		}
	}
	if !sameOptional(before.ParentID, after.ParentID) || !sameOptional(before.LocationID, after.LocationID) {
		if err := p.ownersMoved(ctx, tx, []string{after.ID}, nil); err != nil {
			return nil, err
		}
	}
	if err := writeAuditRes(ctx, tx, actorID, "move", "component", after.ID, before, after); err != nil {
		return nil, err
	}
	// No RecomputeHealth: see the doc comment above.
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit move component: %w", err)
	}
	return after, nil
}

// RenameComponent moves a component's name, scoped exactly as UpdateComponent is
// (the same read-then-action split, so an unreadable target is a non-disclosing
// not-found and a readable-but-unactionable one is forbidden).
//
// It is a separate gateway function, not a branch of the patch, because a rename is
// a separate act: every reference an operator stored outside this system (a
// bookmark, a runbook step, an integration's config) addresses the component by
// name, and moving it breaks them. Inside the system nothing breaks, because every
// arc stores the uuid, which is also why the audit row keys on that uuid: a trail
// keyed on the thing that just changed is a trail the change orphans.
//
// Health is not recomputed. The chain runs component -> systems-it-staffs ->
// locations-over-those-systems and every link of it is an id, so a name move
// changes no verdict.
//
// name_generated is always cleared to false here, whether or not it was
// already (#627 Task 14): an operator who types a specific name is claiming
// the pen, and a rename is the one act whose entire point is an
// operator-chosen name. A later move or product reclassify then leaves this
// name alone, since it is no longer platform-owned; :resetName is how an
// operator hands the pen back.
//
// ordinal goes to NULL in the same statement (#681). The platform allocated a
// number for a name that no longer exists, and there is no number it owns for
// the one the operator chose, whatever digits that name happens to contain.
// This is what makes #654's guarantee structural rather than defensive: the
// bare render cannot restamp "rack-3" as "dsp3" because after this write there
// is no ordinal to stamp, so nothing downstream has to recognise the case.
func (p *PG) RenameComponent(ctx context.Context, actorID, name, newName string, read, action scope.Set, validateOnly bool) (*Component, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin rename component: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	before, err := resolveScoped(ctx, tx, componentConfig, name, read, action)
	if err != nil {
		return nil, err
	}
	// An outpost's platform component keeps its outpost's name (#1625).
	if err := refusePlatformComponent(ctx, tx, before.ID); err != nil {
		return nil, err
	}
	if err := ValidateName("component", newName); err != nil {
		return nil, err
	}
	after, err := scanComponent(tx.QueryRow(ctx,
		`update component set name = $2, name_generated = false, ordinal = null, updated_at = now() where id = $1 returning `+componentCols,
		before.ID, newName))
	if err != nil {
		return nil, mapComponentWriteErr(err)
	}
	// A rename changes .Name and nulls .Ordinal, both of which a rule reads, so
	// a platform-owned label is re-rendered against the new pair (#682). The
	// LABEL's pen is untouched here: a rename is a claim on the name, and an
	// operator who wants the label too says so by typing one.
	if after, err = p.stampComponentLabel(ctx, tx, after); err != nil {
		return nil, err
	}
	// A path dependent's task carries this component's name as its upstream.
	if err := announceOutpostsOf(ctx, tx, pathDependentOutpostsSQL, after.ID); err != nil {
		return nil, err
	}
	if err := writeAuditRes(ctx, tx, actorID, "rename", "component", after.ID, before, after); err != nil {
		return nil, err
	}
	// validateOnly is the dry run (:rename validate_only): every check above,
	// the unique index included, has run against the real rows, and the
	// deferred rollback writes nothing, audit row and outpost notice included.
	if validateOnly {
		return after, nil
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit rename component: %w", err)
	}
	return after, nil
}

// ResetComponentName hands the pen back to the platform (#627 Task 14): it
// regenerates the component's name from its CURRENT type and placement, the
// exact rule CreateComponent applies when no name is given, and marks the
// result name_generated again, recording the ordinal it was minted from
// (#681) exactly as a generated create does. It does not matter whether the name was
// already platform-owned or an operator had typed one: either way the
// answer is a fresh "<stem>-<n>". Scoped exactly as RenameComponent (the
// same read-then-action split), because it is the same act from the
// permission's point of view: it changes the name, gated by
// component:rename, no new token.
//
// The audit verb is "reset", distinct from "rename": the row records what
// actually happened (the platform picked the name, not the caller), the
// same reasoning that gave move its own verb apart from update.
func (p *PG) ResetComponentName(ctx context.Context, actorID, name string, read, action scope.Set) (*Component, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin reset component name: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	before, err := resolveScoped(ctx, tx, componentConfig, name, read, action)
	if err != nil {
		return nil, err
	}
	// An outpost's platform component keeps its outpost's name (#1625).
	if err := refusePlatformComponent(ctx, tx, before.ID); err != nil {
		return nil, err
	}
	productID := ""
	if before.ProductID != nil {
		productID = *before.ProductID
	}
	newName, newOrdinal, err := generateNameForProduct(ctx, tx, productID, before.ParentID, before.LocationID, &before.ID)
	if err != nil {
		return nil, err
	}
	after, err := scanComponent(tx.QueryRow(ctx,
		`update component set name = $2, name_generated = true, ordinal = $3, updated_at = now() where id = $1 returning `+componentCols,
		before.ID, newName, newOrdinal))
	if err != nil {
		return nil, mapComponentWriteErr(err)
	}
	// Same pair as a rename, in the other direction: a fresh name and a freshly
	// allocated ordinal, so a platform-owned label follows (#682).
	if after, err = p.stampComponentLabel(ctx, tx, after); err != nil {
		return nil, err
	}
	// A path dependent's task carries this component's name as its upstream.
	if err := announceOutpostsOf(ctx, tx, pathDependentOutpostsSQL, after.ID); err != nil {
		return nil, err
	}
	if err := writeAuditRes(ctx, tx, actorID, "reset", "component", after.ID, before, after); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit reset component name: %w", err)
	}
	return after, nil
}

// ComponentEndpoint is one placement-bound connection owned by a component: the
// unit the reachability panel iterates. Params is the raw endpoint jsonb (target,
// port, and settings); OutpostName is the probing outpost (nullable). The verdict,
// layer signals, and history are read separately per (component, key, endpoint).
type ComponentEndpoint struct {
	// ID is the endpoint's uuid, the address its custom methods take
	// (POST /endpoints/{id}:retry, #1059).
	ID        string
	Name      string
	Label     string
	Transport string
	// Driver is the name of the driver that reads the endpoint; empty when
	// none does (a probe).
	Driver      string
	OutpostName string
	// Placement is where OutpostName came from (the pin, else a binding), so a
	// console can say where it was set (#3514).
	Placement *Placement
	Params    []byte
	// LastSeenAt is when an ingest batch the endpoint's task delivered last
	// landed, by the server's clock, to within liveStampEvery; nil when
	// none has (#933).
	LastSeenAt *time.Time
	// HoldsSession is whether the endpoint is configured to hold a session:
	// a standing listen task, or a driver that declares a session block
	// (ADR-0150 point 3, ADR-0155). Teardown publishes no state, so a session
	// nobody holds keeps its last session-state; the reachability read serves
	// a session only while this holds (#1059).
	HoldsSession bool
}

// ComponentEndpointNames is a component's endpoint names, sorted, read by the
// component's id in one statement (the endpoint table's component index). The
// caller has already resolved the component through scope, so no scope is
// injected here.
func (p *PG) ComponentEndpointNames(ctx context.Context, componentID string) ([]string, error) {
	rows, err := p.pool.Query(ctx, `select name from endpoint where component = $1::uuid order by name`, componentID)
	if err != nil {
		return nil, fmt.Errorf("storage: endpoint names of %s: %w", componentID, err)
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, fmt.Errorf("storage: endpoint names of %s: %w", componentID, err)
		}
		names = append(names, n)
	}
	return names, rows.Err()
}

// ListComponentEndpoints returns a component's endpoints ordered by the label
// an operator reads with the unlabelled last (#613), the rows the reachability
// read composes over. It is the panel where two endpoints of one transport sit
// beside each other, so it is the projection the label matters most on. It is not scope-injected: the caller
// gates on the component being in read scope (GetComponent) first, then reads its
// endpoints by the verified reference (name or uuid, ADR-0062), resolved once
// here rather than left as a name a second row could now share (#627). An
// unknown component folds into the same nil-no-error empty result the old
// inline subquery's silent no-match gave: devseed's seedReachability uses
// this as its own sentinel read, calling it BEFORE the component it names is
// known to exist yet, on the first run.
func (p *PG) ListComponentEndpoints(ctx context.Context, componentRef string) ([]ComponentEndpoint, error) {
	c, err := scopedByName(ctx, p.pool, componentConfig, componentRef)
	if errors.Is(err, ErrComponentNotFound) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	rows, err := p.pool.Query(ctx, `
		select i.id::text, i.name, coalesce(i.label, ''), i.transport, coalesce((select d.name from driver d where d.id = i.driver_id), ''), coalesce((select n.name from outpost n where n.user_id = pl.outpost_id), ''), i.params, l.last_seen_at,
			i.transport <> all($2::text[]) and (exists (select 1 from task t where t.endpoint_id = i.id and t.mode = 'listen' and t.enabled)
				or exists (select 1 from driver d where d.id = i.driver_id and d.spec ? 'session')),
			`+endpointPlacementCols+`
		from endpoint i
		`+placementForSQL("i", "pl", `select id from endpoint where component = $1::uuid`)+`
		left join endpoint_live l on l.endpoint_id = i.id
		where i.component = $1::uuid
		order by i.label nulls last, i.name asc`, c.ID, pushTransports())
	if err != nil {
		return nil, fmt.Errorf("storage: list endpoints for %s: %w", componentRef, err)
	}
	defer rows.Close()
	var out []ComponentEndpoint
	for rows.Next() {
		var it ComponentEndpoint
		var pl Placement
		if err := rows.Scan(&it.ID, &it.Name, &it.Label, &it.Transport, &it.Driver, &it.OutpostName, &it.Params, &it.LastSeenAt, &it.HoldsSession,
			&pl.OutpostID, &pl.Outpost, &pl.SourceKind, &pl.SourceID, &pl.SourceName, &pl.SourceLabel); err != nil {
			return nil, fmt.Errorf("storage: scan endpoint for %s: %w", componentRef, err)
		}
		it.Placement = &pl
		out = append(out, it)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: iterate endpoints for %s: %w", componentRef, err)
	}
	return out, nil
}

func mapComponentWriteErr(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			switch pgErr.ConstraintName {
			case idxComponentParentName:
				return ErrComponentExistsUnderParent
			case idxComponentLocationName:
				return ErrComponentExistsInLocation
			case idxComponentOrphanName:
				return ErrComponentExistsUnplaced
			}
			return ErrComponentExists
		case "23503":
			switch pgErr.ConstraintName {
			case "component_location_id_fkey":
				return ErrLocationNotFound
			case "component_product_id_fkey":
				return ErrProductNotFound
			}
		}
	}
	return fmt.Errorf("storage: component write: %w", err)
}

// pushTransports names the push transports (#1024): their listeners run on
// the server and hold no session.
func pushTransports() []string {
	var out []string
	for _, t := range transport.All() {
		if t.Push {
			out = append(out, t.Name)
		}
	}
	return out
}
