package storage

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/jackc/pgx/v5"
)

// ErrAmbiguousName is what a bare-name reference resolves to once more than one
// row shares that name (#627 relaxes name uniqueness from global to scoped): the
// reference is refused rather than one row being picked and the other hidden.
// Kind is the entity table ("component", "system", "location"); Ref is the
// reference as the caller sent it; Candidates is every matching row's id, in
// the order loadByRef's ORDER BY resolved them. Through scopedByNameInScope
// (the path a plain GET takes) Candidates never names a row the caller could
// not otherwise read: the id list is built AFTER the scope filter, not before.
//
// Addresses is each candidate's dotted address, index for index with Candidates,
// the spelling that resolves on the same route (#1134). It is set only where the
// resolver could render them (resolveRef); a redacted error carries neither.
type ErrAmbiguousName struct {
	Kind       string
	Ref        string
	Candidates []string
	Addresses  []string
}

func (e *ErrAmbiguousName) Error() string {
	return fmt.Sprintf("storage: %q is ambiguous for %s (matches %s)", e.Ref, e.Kind, strings.Join(e.Candidates, ", "))
}

// The partial-unique index names the #627 migration creates, one per placement
// bucket per tree entity. Postgres reports the violated index's name as
// pgconn.PgError.ConstraintName on a 23505, so each entity's write mapper
// switches on these to report which specific bucket collided, rather than
// folding every placement into one generic duplicate sentinel. Declared once
// here rather than as string literals in three files.
const (
	idxLocationParentName = "location_parent_name_key"
	idxLocationRootName   = "location_root_name_key"

	idxComponentParentName   = "component_parent_name_key"
	idxComponentLocationName = "component_location_name_key"
	idxComponentOrphanName   = "component_orphan_name_key"

	idxSystemParentName   = "system_parent_name_key"
	idxSystemLocationName = "system_location_name_key"
	idxSystemOrphanName   = "system_orphan_name_key"
)

// The generic scoped-CRUD helpers: the read, resolve, and delete paths that are
// identical for every scoped tree entity (location, system, component), given
// the entity's table, columns, scan, and sentinels. Each entity keeps only its
// own create/update (which differ by the foreign keys they resolve). Go methods
// cannot take type parameters, so these are package functions over *PG.
//
// scopedConfig is the per-entity knob set.
type scopedConfig[T any] struct {
	table     scopeTable                // the tree table
	cols      string                    // the select column list, in scan order
	resource  string                    // the audit resource label
	scan      func(pgx.Row) (*T, error) // row -> entity
	idOf      func(*T) string           // entity -> id
	notFound  error                     // 404 sentinel (absent or out of read scope)
	forbidden error                     // 403 sentinel (readable, out of action scope)
	occupied  error                     // 409 sentinel (delete refused: has children)
	// beforeDelete runs inside the delete's transaction, after the occupancy
	// check has passed and BEFORE the row is gone, receiving the entity as it
	// was. It is where a delete takes down the rows some OTHER table's
	// ON DELETE CASCADE would otherwise take down silently, so that the
	// consequences of losing them (a promoted default membership, a restamped
	// label) run in the gateway where they can be seen, rather than in the
	// database where nothing can hook them. Before rather than after because
	// the hook needs those rows in hand: once the cascade has fired there is
	// nothing left to read them from. Optional; nil for entities whose removal
	// takes nothing else with it.
	beforeDelete func(ctx context.Context, p *PG, tx pgx.Tx, before *T) error
	// afterDelete runs inside the delete's transaction, after the row is gone and
	// before the commit, receiving the entity as it was. It exists for the ripples
	// a delete causes elsewhere: removing a degraded system improves the health of
	// the location it sat in, and that improvement is an edge worth recording. In
	// the transaction so the ripple cannot commit apart from the delete that caused
	// it. Optional; nil for entities whose removal ripples nowhere.
	afterDelete func(ctx context.Context, p *PG, q txQuerier, before *T) error
	// attachPaths fills each v's Path/PathSegments/Renders from the database
	// (#627 Task 15), after scan, scoped deliberately to the two read entry
	// points (scopedGet and scopedList below): the wire's "read struct" is
	// the GET and LIST response, not every internal resolve a create or move
	// runs along the way (a parent-name lookup mid-create has no reason to
	// also compute that parent's own full path). Optional; nil for an entity
	// this task's grammar does not address (none of the three tree entities
	// leave it nil today).
	//
	// One batch hook, not a row hook and a page hook (#643): scopedList
	// passes the whole page and scopedGet a one-element slice, so both read
	// paths run the identical code and a GET's render cannot drift from the
	// same row's render in a LIST. The implementation walks the page's
	// addresses in a constant number of queries (PathsOf), which is the
	// point: the per-row walk this replaced cost two to three queries per
	// row of an unpaginated LIST.
	//
	// full is false on scopedList's call and true on scopedGet's (review
	// finding 3, task-15-review.md #2): a component's bare render needs its
	// product's resolved component_type abbrev, which costs two more queries
	// per distinct product (componentTypeIDForProduct plus resolveTypeFacts'
	// own ancestor walk, up to maxComponentTypeDepth levels) for a field
	// (renders.bare) no console surface reads (only renders.dash). A single
	// GET still computes it in full; attachComponentPaths is the only
	// implementation that reads full today, the location/system ones ignore
	// it (neither has a bare-render abbrev source at all).
	attachPaths func(ctx context.Context, q querier, vs []*T, full bool) error
}

// sameOptional reports whether two optional columns hold the same value, absence
// included. It is how an update path tells a field that MOVED from one that was
// merely written again with the value it already had, which is what keeps a patch
// from firing a recompute (and a transition) over nothing.
func sameOptional(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// scopedList returns the entities in the caller's read scope, ordered by name,
// via the scoped-tree subtree filter.
func scopedList[T any](ctx context.Context, p *PG, cfg scopedConfig[T], read scope.Set) ([]T, error) {
	if read.Empty() {
		return nil, nil
	}
	args, ok := scopedListArgs(cfg.table, read)
	if !ok {
		return nil, nil // every scope root is malformed: nothing is in scope
	}
	rows, err := p.pool.Query(ctx, scopedListSQL(cfg.table, cfg.cols, read), args...)
	if err != nil {
		return nil, fmt.Errorf("storage: list %s: %w", cfg.table, err)
	}
	defer rows.Close()
	var out []T
	for rows.Next() {
		v, err := cfg.scan(rows)
		if err != nil {
			return nil, fmt.Errorf("storage: scan %s: %w", cfg.table, err)
		}
		out = append(out, *v)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if cfg.attachPaths != nil && len(out) > 0 {
		// Pointers into out, so the hook fills the rows the caller gets back
		// rather than copies of them, and one call for the whole page: the
		// walk behind it is a constant number of queries in page size.
		vs := make([]*T, len(out))
		for i := range out {
			vs[i] = &out[i]
		}
		if err := cfg.attachPaths(ctx, p.pool, vs, false); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// loadByRef runs the reference lookup shared by every scopedByName variant: a
// well-formed uuid matches on id (a primary key, never ambiguous), a dotted
// address (#627 Task 12) resolves structurally to a uuid via resolvePath and
// then matches on id the same way, and anything else matches on name
// (possibly more than one row, #627 Task 10/11 scopes name uniqueness to
// placement rather than holding it global). Ordered by id so a caller that
// later caps the result with a LIMIT gets a stable "first" row.
func loadByRef[T any](ctx context.Context, q querier, cfg scopedConfig[T], ref string) ([]*T, error) {
	col := "name"
	switch {
	case isUUID(ref):
		col = "id"
	default:
		addr, err := ParseAddress(ref)
		if err != nil {
			return nil, err
		}
		if addr != nil {
			resolved, err := resolvePath(ctx, q, cfg, addr, ref)
			if err != nil {
				return nil, err
			}
			ref = resolved
			col = "id"
		}
	}
	rows, err := q.Query(ctx, `select `+cfg.cols+` from `+string(cfg.table)+` where `+col+` = $1 order by id`, ref)
	if err != nil {
		return nil, fmt.Errorf("storage: load %s %q: %w", cfg.table, ref, err)
	}
	defer rows.Close()

	var matches []*T
	for rows.Next() {
		v, err := cfg.scan(rows)
		if err != nil {
			return nil, fmt.Errorf("storage: scan %s %q: %w", cfg.table, ref, err)
		}
		matches = append(matches, v)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: load %s %q: %w", cfg.table, ref, err)
	}
	return matches, nil
}

// ErrPathNotFound is returned when a dotted address (#627 Task 12) fails to
// resolve structurally: some segment along the walk does not exist, or the
// address's terminal plane does not match the entity being resolved (a
// location address handed to the component resolver, say). Both collapse to
// this one sentinel rather than two, because which of them happened is not a
// distinction worth leaking.
//
// Unwrap returns cfg.notFound (ErrComponentNotFound, ErrSystemNotFound, or
// ErrLocationNotFound), the SAME sentinel the bare-name and uuid forms
// produce for an absent or out-of-scope row. This is load-bearing, not
// decoration: loadByRef calls ParseAddress on every non-uuid ref
// unconditionally, so a dotted value reaching a request BODY field (a
// create's parent/location/system, say, none of which carry a pattern tag)
// gets path resolution whether the feature intended it there or not. A
// caller resolving that reference (resolveComponentParent, for example)
// already does `errors.Is(err, ErrComponentNotFound)` to convert a generic
// miss into the field-specific ErrParentComponentNotFound; without Unwrap that
// fold silently stopped firing for
// every dotted body reference, producing a 404 that names the entity being
// PATCHED rather than the reference that failed to resolve. With it, the
// same thirteen existing folds (components.go, systems.go, locations.go,
// secrets.go, variables.go, slot_declarations.go, outposts.go) run unchanged
// for all three reference forms: name, uuid, and address. mapRefErr's own
// *ErrPathNotFound case (matched via errors.As on the concrete type, which
// does not consult Unwrap) still fires first and wins for the path-PARAMETER
// case, where nothing upstream substitutes a more specific sentinel, so the
// direct non-disclosing 404 is unchanged there.
type ErrPathNotFound struct {
	Kind string
	Ref  string
	// notFound is cfg.notFound, carried through so a caller's existing
	// errors.Is(err, cfg.notFound) still fires. Unexported: nothing
	// constructs this sentinel outside resolvePath, and Unwrap is the
	// contract, not the field.
	notFound error
}

func (e *ErrPathNotFound) Error() string {
	return fmt.Sprintf("storage: %q does not resolve for %s", e.Ref, e.Kind)
}

func (e *ErrPathNotFound) Unwrap() error { return e.notFound }

// addressKindTable maps an Address's terminal plane to the tree table that
// resolves it: the same three tables scopeTable already allow-lists, plus
// AddressSlot, which resolves to none (no scopedConfig addresses a slot
// today), so it always falls to the not-ok branch and reports ErrPathNotFound
// like any other kind mismatch.
func addressKindTable(k AddressKind) (scopeTable, bool) {
	switch k {
	case AddressLocation:
		return locationTable, true
	case AddressComponent:
		return componentTable, true
	case AddressSystem:
		return systemTable, true
	default:
		return "", false
	}
}

// resolveTreeRoot finds a root row (parent_id IS NULL) by name in tbl:
// location_root_name_key's shape, the first segment of every address's
// location-tree walk. Returns "" (not an error) when no row matches, so the
// caller can fold "does not exist" into ErrPathNotFound uniformly with every
// other kind of structural miss.
func resolveTreeRoot(ctx context.Context, q querier, tbl scopeTable, name string) (string, error) {
	var id string
	err := q.QueryRow(ctx, `select id from `+string(tbl)+` where parent_id is null and name = $1`, name).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("storage: resolve %s root %q: %w", tbl, name, err)
	}
	return id, nil
}

// resolveTreeChild finds a direct child by (parent_id, name) in tbl: every
// root-tree segment after the first (location_parent_name_key), and every
// plane-tail segment after the first (component_parent_name_key /
// system_parent_name_key).
func resolveTreeChild(ctx context.Context, q querier, tbl scopeTable, parentID, name string) (string, error) {
	var id string
	err := q.QueryRow(ctx, `select id from `+string(tbl)+` where parent_id = $1 and name = $2`, parentID, name).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("storage: resolve %s child %q: %w", tbl, name, err)
	}
	return id, nil
}

// resolvePlaneRoot finds the top-level row of a plane switch ($comp/$sys):
// component_location_name_key / system_location_name_key when locID is
// non-nil (the address gave at least one location segment before the
// accessor), component_orphan_name_key / system_orphan_name_key when it is
// nil (the accessor came first, addressing an unplaced row directly).
func resolvePlaneRoot(ctx context.Context, q querier, tbl scopeTable, locID *string, name string) (string, error) {
	var id string
	var err error
	if locID != nil {
		err = q.QueryRow(ctx,
			`select id from `+string(tbl)+` where parent_id is null and location_id = $1 and name = $2`,
			*locID, name).Scan(&id)
	} else {
		err = q.QueryRow(ctx,
			`select id from `+string(tbl)+` where parent_id is null and location_id is null and name = $1`,
			name).Scan(&id)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("storage: resolve %s plane root %q: %w", tbl, name, err)
	}
	return id, nil
}

// resolvePath turns a parsed dotted address (#627 Task 12) into the uuid it
// names, by walking the location tree from a root and, if the address
// switches plane, descending the component or system tree from there. Each
// hop is a deterministic single-row match: the placement-scoped unique
// indexes (component_parent_name_key and its seven siblings, #627 Task 10)
// guarantee at most one row per (parent, name) or (location, name) pair, so
// this walk carries no ambiguity to detect, unlike a bare name. What it can
// hit is a structural miss (some segment does not exist) or a kind mismatch
// (the address's terminal plane is not cfg's table), and both report the
// same ErrPathNotFound.
//
// Deliberately NOT scope-aware: it is pure tree structure, run before any
// scope check, the same way a caller-supplied uuid carries no scope
// information of its own. loadByRef uses the uuid this returns exactly as it
// would use one the caller typed directly, so the existing resolveRef
// machinery still applies the caller's read/action scope to the row the
// address named, same as any other reference (architect ruling 2, #627:
// scope decides before ambiguity does; an address has no ambiguity to
// decide, but it gets the same non-disclosing treatment on a scope miss).
func resolvePath[T any](ctx context.Context, q querier, cfg scopedConfig[T], addr *Address, ref string) (string, error) {
	notFound := func() (string, error) {
		return "", &ErrPathNotFound{Kind: string(cfg.table), Ref: ref, notFound: cfg.notFound}
	}

	tbl, ok := addressKindTable(addr.Kind)
	if !ok || tbl != cfg.table {
		return notFound()
	}

	var locID *string
	for _, seg := range addr.Root {
		var id string
		var err error
		if locID == nil {
			id, err = resolveTreeRoot(ctx, q, locationTable, seg)
		} else {
			id, err = resolveTreeChild(ctx, q, locationTable, *locID, seg)
		}
		if err != nil {
			return "", err
		}
		if id == "" {
			return notFound()
		}
		locID = &id
	}

	if addr.Kind == AddressLocation {
		if locID == nil {
			return notFound()
		}
		return *locID, nil
	}

	if len(addr.Tail) == 0 {
		return notFound()
	}
	id, err := resolvePlaneRoot(ctx, q, tbl, locID, addr.Tail[0])
	if err != nil {
		return "", err
	}
	if id == "" {
		return notFound()
	}
	for _, seg := range addr.Tail[1:] {
		next, err := resolveTreeChild(ctx, q, tbl, id, seg)
		if err != nil {
			return "", err
		}
		if next == "" {
			return notFound()
		}
		id = next
	}
	return id, nil
}

// resolveMatches turns a candidate row set into the single-row-or-refuse
// contract every scopedByName variant shares: zero is the entity's notFound
// sentinel, exactly one is the resolved row, and two or more is
// ErrAmbiguousName, refusing the reference rather than silently taking
// whichever row sorted first and hiding the rest.
func resolveMatches[T any](cfg scopedConfig[T], ref string, matches []*T) (*T, error) {
	switch len(matches) {
	case 0:
		return nil, cfg.notFound
	case 1:
		return matches[0], nil
	default:
		candidates := make([]string, len(matches))
		for i, v := range matches {
			candidates[i] = cfg.idOf(v)
		}
		return nil, &ErrAmbiguousName{Kind: string(cfg.table), Ref: ref, Candidates: candidates}
	}
}

// loadByRefWithin resolves ref (uuid, dotted address, or bare name) exactly
// as loadByRef does, then splits the result into the full match set and the
// subset satisfying member, a caller-supplied predicate over a row's id.
// This is resolveRef's own shape (load, narrow, judge ambiguity within the
// narrower set), generalized past scope.Set/inScopeTree: a caller here
// narrows by membership in some OTHER relation (a slot's current occupants,
// a system's current members) rather than by tree scope, so ambiguity is
// judged within that relation instead of fleet-wide (#627 review round 3,
// closing #645: a same-named row that never touched this relation was never
// actually a candidate for THIS call, only for a coarser, relation-blind
// resolve).
//
// Returning both sets, not just the narrowed one, is deliberate: a caller
// that wants to distinguish "no such row anywhere" from "a real row, just
// not a member of this relation" (UnassignSlot's ErrAssignmentMissing,
// RemoveMember's ErrMemberNotFound, both more specific and more honest than
// a bare not-found) checks len(all) once the narrowed set comes back empty,
// rather than losing that distinction the moment resolveMatches folds an
// empty slice down to one generic sentinel.
func loadByRefWithin[T any](ctx context.Context, q querier, cfg scopedConfig[T], ref string, member func(id string) (bool, error)) (all, within []*T, err error) {
	all, err = loadByRef(ctx, q, cfg, ref)
	if err != nil {
		return nil, nil, err
	}
	within = make([]*T, 0, len(all))
	for _, v := range all {
		ok, err := member(cfg.idOf(v))
		if err != nil {
			return nil, nil, err
		}
		if ok {
			within = append(within, v)
		}
	}
	return all, within, nil
}

// refPolicy is resolveRef's policy axis: what to report when a bare-name
// reference matches at least one row, but none of the matches fall inside
// the given scope.
type refPolicy int

const (
	// refPolicyHide reports the SAME non-disclosing notFound whether the
	// reference is absent or merely out of scope: the read-path posture
	// (architect ruling 2, #627), where a caller must never learn that an
	// out-of-scope row exists at all, not even via a different status.
	refPolicyHide refPolicy = iota
	// refPolicyForbid preserves a write path's pre-existing notFound-versus-
	// forbidden split: absent anywhere is cfg.notFound, present only outside
	// scope is cfg.forbidden. This is not a new disclosure the way a read's
	// uuid would be (the caller supplied the reference itself, in the same
	// request), and several routes' tested contracts already distinguish
	// the two (interfaces_scope_test.go:82).
	refPolicyForbid
)

// resolveRef is the single primitive behind every bare-name/uuid resolve
// against a scoped tree entity. It used to be three near-identical
// functions (scopedByName, scopedByNameInScope, resolveScopedRef), which is
// exactly how architect ruling 2 (#627, "scope decides before ambiguity
// does") landed on two of them and missed the rest, and how this task's own
// review-response round then chased nine more call sites one at a time:
// three copies means the next ruling gets applied two or three times.
// scopedByName's old scope-blind, existence-only behavior is not a separate
// code path here, it is what this degenerates to when set.All is true:
// inScopeTree's own short-circuit (scopetree.go) treats every row as in
// scope, so refPolicyHide and refPolicyForbid become indistinguishable and
// every match is a candidate, which is scopedByName's exact contract.
//
// resource names the resource the caller's set was actually RESOLVED for
// (e.g. what a.scopeFor(ctx, "component", "read") was called with at the
// API layer), which is not always cfg.resource: interface and task cascade
// through the component tier, and secret/variable/field/telemetry cascade
// through all three tree tiers (scope.Covers, mirroring Resolve's own
// applicableKinds). Unless set.All, resource must Cover cfg.resource: a
// scope resolved for one tier checked against a DIFFERENT tier's table is
// comparing incompatible id spaces (inScopeTree walks the target's own
// ancestor chain, so the ids can never match), which silently denies every
// non-all caller on a read/write path or leaks a candidate fleet-wide on
// an advisory one, rather than being caught. This exact mismatch shipped
// twice in this task's own history (CreateComponent's system/location
// binds, ResolveTags' forSystem filter) before this guard existed; it is
// deliberately a panic, not a returned error, because a tier mismatch is a
// caller bug to fix in code, not a runtime condition to route around.
//
// What this guard is NOT: proof that every call site's resource label is
// correct today. Each one passes a label its own author already reasoned to
// match cfg (a hardcoded literal beside a hardcoded config, or ownerKind
// pulled from inside the switch arm that already selected that same
// config), so resource == cfg.resource (or Covers admits it) by
// construction at every current site; the guard cannot fire on any input
// the current code produces, and a green suite running with it live proves
// nothing beyond that. It is forward insurance for the NEXT call site that
// copies a pattern without updating the label, not a validator of this
// round's own hand-traced re-derivation (that trace's real check was
// behavioral: the full test suite exercising actual read/write outcomes).
// scope.Covers also documents a blind spot this guard inherits: within the
// secret/variable/field/telemetry family it cannot tell a right tier from a
// wrong one, only a right family from a wrong one.
func resolveRef[T any](ctx context.Context, q querier, cfg scopedConfig[T], ref, resource string, set scope.Set, policy refPolicy) (*T, error) {
	if !set.All && !scope.Covers(resource, cfg.resource) {
		panic(fmt.Sprintf("storage: resolveRef: a scope resolved for %q cannot be checked against %q (resolving %q)", resource, cfg.resource, ref))
	}
	if err := checkScopeWiring(set, cfg.resource); err != nil {
		return nil, err
	}
	matches, err := loadByRef(ctx, q, cfg, ref)
	if err != nil {
		return nil, err
	}
	if policy == refPolicyForbid && len(matches) == 0 {
		return nil, cfg.notFound
	}
	inScope := make([]*T, 0, len(matches))
	for _, v := range matches {
		ok, err := inScopeTree(ctx, q, cfg.table, cfg.idOf(v), set)
		if err != nil {
			return nil, err
		}
		if ok {
			inScope = append(inScope, v)
		}
	}
	if policy == refPolicyForbid && len(inScope) == 0 {
		return nil, cfg.forbidden
	}
	got, err := resolveMatches(cfg, ref, inScope)
	var ambig *ErrAmbiguousName
	if errors.As(err, &ambig) && len(ambig.Candidates) > 0 {
		addrs, aerr := addressesOf(ctx, q, cfg.table, ambig.Candidates)
		if aerr != nil {
			return nil, aerr
		}
		ambig.Addresses = make([]string, len(ambig.Candidates))
		for i, id := range ambig.Candidates {
			ambig.Addresses[i] = addrs[id]
		}
	}
	return got, err
}

// scopedByName resolves an entity by REFERENCE, which is either its uuid or
// its name, with NO scope check: callers that need one layer it on
// afterward (a create's placement resolve, for example, checks the resolved
// row against a create/action scope of its own right after), or have no
// caller scope that could ever apply (a cross-tier existence-only bind, say;
// not the *NameTaken advisories, whose reference resolves within the caller's
// read scope, #3008). A thin wrapper over resolveRef with an All set: every row is a candidate, matching scopedByName's original contract
// exactly (see resolveRef's doc for why this is a degenerate case, not a
// separate implementation to keep in sync).
//
// The uuid is tried first, and that ordering is only unambiguous because a name
// can never be uuid-shaped (ValidateName refuses the form). Without that
// rule the same reference would resolve differently depending on which entity
// happened to exist, making the answer a property of the data rather than of the
// request.
//
// A well-formed uuid that matches nothing is an ordinary not-found rather than a
// fallback to a name lookup that would also miss: falling through would turn one
// clear miss into two and report the second.
//
// Ambiguity here is fleet-wide: every row sharing the name, in or out of any
// scope. That is the right answer for the callers above (a create's placement
// reference is not itself a caller-scoped read), and the wrong one for a plain
// GET, which is why scopedGet and resolveScoped do NOT call this directly; see
// scopedByNameInScope.
func scopedByName[T any](ctx context.Context, q querier, cfg scopedConfig[T], ref string) (*T, error) {
	return resolveRef(ctx, q, cfg, ref, cfg.resource, scope.Set{All: true}, refPolicyHide)
}

// scopedByNameInScope resolves a reference the same way scopedByName does, but
// narrows the candidate rows to the caller's read scope BEFORE deciding whether
// the reference is ambiguous, rather than after (architect ruling, #627: "scope
// decides before ambiguity does"). Two consequences follow. First, a name that
// is ambiguous fleet-wide but unique within the caller's own scope resolves
// cleanly: an operator scoped to room-b, where exactly one "display-1" exists,
// is not refused just because room-a holds an unrelated same-named row they
// cannot even read. Second, an ErrAmbiguousName's Candidates list can never
// name an id the caller is not allowed to read: disclosing that a row exists
// out of scope, even only as a uuid in a 409, is the same leak the
// non-disclosing 404 exists to prevent. A uuid reference still narrows to at
// most one row (a primary key), so this only ever changes the bare-name path.
// resource is the resource read was resolved for (see resolveRef).
func scopedByNameInScope[T any](ctx context.Context, q querier, cfg scopedConfig[T], ref, resource string, read scope.Set) (*T, error) {
	return resolveRef(ctx, q, cfg, ref, resource, read, refPolicyHide)
}

// foldPathNotFound replaces an *ErrPathNotFound with the bare cfg.notFound
// sentinel it wraps. It exists for a reason its name alone does not suggest,
// worth stating because every call site is a reference carried in a request
// BODY, not a path parameter: #627 Task 12's resolvePath treats an
// address-shaped body reference (a create's parent/location/system, none of
// which carry a pattern tag) exactly like it treats a path parameter, and
// mapRefErr's *ErrPathNotFound case is matched by errors.As on the concrete
// type, which fires unconditionally and BEFORE the caller's own entity mapper
// ever runs its switch (the switch that already knows a component-create's
// missing location is 422, not the 404 a bare GET /locations/{name} would
// give). Folding here, at the seams every body reference already routes
// through, replaces the concrete *ErrPathNotFound with the bare sentinel
// BEFORE it leaves the gateway, so mapRefErr's ErrPathNotFound case no longer
// matches it and the caller's existing switch decides the status, same as it
// already does for the bare-name and uuid forms of the same reference.
//
// It is its own function because #697 separated the two jobs withoutCandidates
// used to do together: a bind that resolves in the caller's own read scope
// keeps this one and drops the redaction.
func foldPathNotFound(err error) error {
	var notFound *ErrPathNotFound
	if errors.As(err, &notFound) {
		return notFound.Unwrap()
	}
	return err
}

// withoutCandidates redacts an *ErrAmbiguousName's Candidates, and folds an
// *ErrPathNotFound the same way foldPathNotFound does, for a resolution path
// that has no caller scope to filter by AT ALL: the member- or
// occupant-scoped resolve a removal makes (RemoveMember, SetPrimaryMember,
// UnassignSlot), whose candidates the system's own read already names,
// redacted as defense in depth; and ResolveTags' forSystem, a tier mismatch with no scope of the
// referenced tier in hand. The reference is still refused as ambiguous; the
// response just never names uuids the caller might have no scope to read, since
// nothing on those paths can tell which ones it may.
//
// A bind that DOES resolve within the caller's own read scope on the referenced
// tier is not one of these and must not route through here (#697): every
// candidate it found is already a row that caller proved it may read, and an
// ambiguity that names nothing tells an operator their input is ambiguous while
// handing them nothing to disambiguate with. See resolvePlacementRef.
func withoutCandidates(err error) error {
	var ambig *ErrAmbiguousName
	if errors.As(err, &ambig) {
		return &ErrAmbiguousName{Kind: ambig.Kind, Ref: ambig.Ref}
	}
	return foldPathNotFound(err)
}

// resolveScopedRef resolves a create- or action-time placement or owner
// reference: ambiguity is judged within the given scope, same ordering as
// scopedByNameInScope (ruling 2, #627), but this preserves the
// notFound-versus-forbidden split a write already makes, which
// scopedByNameInScope's single non-disclosing notFound would otherwise
// collapse. A reference matching no row anywhere is cfg.notFound; one
// matching a row only outside the given scope is cfg.forbidden, not
// notFound, because the caller supplied this reference itself in the same
// request (it is not a new disclosure the way a read's uuid would be, and
// several routes' tested contracts already distinguish "no such row" from
// "that row is not yours to use here"). A genuine collision within scope is
// ErrAmbiguousName, whose Candidates never name a row outside the given
// scope, same guarantee as scopedByNameInScope. resource is the resource set
// was resolved for (see resolveRef).
func resolveScopedRef[T any](ctx context.Context, q querier, cfg scopedConfig[T], ref, resource string, set scope.Set) (*T, error) {
	return resolveRef(ctx, q, cfg, ref, resource, set, refPolicyForbid)
}

// resolveCreateParentRef resolves the parent a create, a draft or a move names
// for a row on the same tier: under the write scope first (a create's
// <resource>:create, a move's <resource>:move), and, only when that refuses,
// under the caller's read scope to decide which refusal the caller may be told
// (ADR-1343, applied to every tier and to the draft and the move by #1964).
//
//   - Inside write: the parent. Ambiguity is judged inside write (ruling 2 of
//     #627), so an *ErrAmbiguousName's Candidates never name a row outside it.
//   - Outside write but inside read: cfg.forbidden. The caller can already GET
//     the row, so saying it exists discloses nothing, and the caller learns
//     its grant, not its spelling, is what is wrong (#1499).
//   - Outside read, or nowhere at all: cfg.notFound, one answer for both, so a
//     write permission cannot be used to probe names the caller cannot read.
//
// The read set grants nothing: it only picks the refusal. A name readable more
// than once (and creatable nowhere) is cfg.forbidden too, without candidates:
// none of them is a parent this caller may use, so naming them would only
// invite a retry refused the same way. Each caller maps the two sentinels to
// its own parent-specific pair.
func resolveCreateParentRef[T any](ctx context.Context, q querier, cfg scopedConfig[T], ref, resource string, read, write scope.Set) (*T, error) {
	parent, err := resolveScopedRef(ctx, q, cfg, ref, resource, write)
	if err == nil {
		return parent, nil
	}
	if !errors.Is(err, cfg.notFound) && !errors.Is(err, cfg.forbidden) {
		return nil, err
	}
	_, rerr := scopedByNameInScope(ctx, q, cfg, ref, resource, read)
	var ambig *ErrAmbiguousName
	switch {
	case rerr == nil, errors.As(rerr, &ambig):
		return nil, cfg.forbidden
	case errors.Is(rerr, cfg.notFound):
		return nil, cfg.notFound
	default:
		return nil, rerr
	}
}

// resolvePlacementRef resolves a write's CROSS-TIER placement reference (a
// component's or a system's location, a component's system) within the caller's
// READ scope on the referenced tier. It is the one seam the create and the move
// paths share for it, so the four of them cannot drift apart, and it is the
// gateway-side twin of what the draft-render route already does (#699, #700).
//
// # Why the read scope, and whose
//
// The caller's create/action scope is the WRONG SET here, and not merely a
// stricter one: it is resolved for the entity being written ("component",
// "system"), and a location's scope tree is its own unrelated ancestor chain, so
// checking it against the location table can never match and would deny every
// non-all caller outright (the tier-mismatch defect a review caught, which is
// why these binds were scope-blind in the first place; resolveRef now answers
// such a set with ErrScopeWiring, #754). What resolves correctly
// is a scope resolved FOR the referenced tier, and the action it is resolved for
// is read: the caller is not writing the location, it is naming one, and since
// ADR-0100 put placement into the label data map the answer CONTAINS that row's
// label. So the question the bind has to ask is the one a read asks, and the API
// layer injects location:read / system:read exactly as :renderLabel does.
//
// # Why the non-disclosing not-found rather than a forbidden
//
// resolveScopedRef's notFound-versus-forbidden split, taken alone, is wrong for
// any reference a caller cannot read: a same-tier parent now resolves through
// resolveCreateParentRef, which asks read before it may answer forbidden
// (ADR-1343, ADR-1964). It is wrong here too: a 403 that separates "no such location"
// from "a location you may not see" is precisely the disclosure this guard
// closes, one level up, and the draft route answers the same non-disclosing
// cfg.notFound (GetLocation/GetSystem) for both cases. Sharing that one refusal
// is what keeps a preview and the create it previews from disagreeing.
//
// # Why it folds a path miss but keeps the candidate list
//
// foldPathNotFound survives the change of policy for the reason that has
// nothing to do with scope: these references arrive in a request BODY, and an
// *ErrPathNotFound leaving the gateway would be mapped by mapRefErr's blanket
// 404 before the entity's own mapper could call a create's missing location the
// 422 it is.
//
// The redaction does not survive it (#697). It was load-bearing while this bind
// resolved fleet-wide: a candidate list could name a row the caller holds no
// grant to read, and disclosing that such a row exists, even only as a uuid in a
// 409, is the leak the non-disclosing not-found exists to prevent. Narrowing to
// the caller's read scope removes the leak at the source, because resolveRef
// filters the match set through inScopeTree BEFORE it judges ambiguity, so every
// candidate is a row this caller may read. What the redaction cost, once it was
// no longer buying anything, was the whole point of the error: two floors named
// "1" answered "ambiguous (matches )", which tells an operator their input is
// ambiguous and hands them nothing to disambiguate with. The candidates are
// uuids, and a uuid is a spelling this same reference accepts (loadByRef tries
// id first), so the answer is actionable and not merely descriptive.
func resolvePlacementRef[T any](ctx context.Context, q querier, cfg scopedConfig[T], ref string, read scope.Set) (*T, error) {
	v, err := scopedByNameInScope(ctx, q, cfg, ref, cfg.resource, read)
	if err != nil {
		return nil, foldPathNotFound(err)
	}
	return v, nil
}

// resolveBucketRef resolves the reference a :checkName advisory names to pick
// its placement bucket (#3008): within read, exactly as resolvePlacementRef
// does, or, when read cannot see it, because the caller can read a row placed
// by it. That second arm is the console's rename Check, which sends the row's
// own stored parent or location: a grant on that row alone (a system grant reads
// no location, a component grant on a child reads none of its ancestors) cannot
// read the reference, but reading the row already told the caller where it sits,
// so admitting it discloses nothing. placed is the tier whose rows are placed by
// the reference (the tier itself for a parent, a component or a system for a
// location), col the column that places them (parent_id or location_id), and
// placedRead the caller's read scope on that tier.
//
// Every refusal is the in-read refusal, unchanged: a reference no readable row
// is placed by answers the not-found a reference to nothing answers, byte for
// byte, and a fleet-wide ambiguity the read scope cannot see is that same
// not-found rather than a candidate list.
func resolveBucketRef[T any](ctx context.Context, q querier, cfg scopedConfig[T], ref string, read scope.Set, placed scopeTable, col string, placedRead scope.Set) (*T, error) {
	v, err := resolvePlacementRef(ctx, q, cfg, ref, read)
	if err == nil || !errors.Is(err, cfg.notFound) {
		return v, err
	}
	row, ferr := scopedByName(ctx, q, cfg, ref)
	if ferr != nil {
		return nil, err
	}
	ok, qerr := readableRowPlacedBy(ctx, q, placed, col, cfg.idOf(row), placedRead)
	if qerr != nil {
		return nil, qerr
	}
	if !ok {
		return nil, err
	}
	return row, nil
}

// readableRowPlacedBy reports whether read admits a row of tbl whose col
// (parent_id or location_id, a constant of the caller's, never a request
// value) is id: the list query's own scope filter (scopedListSQL), asked for
// one matching row.
func readableRowPlacedBy(ctx context.Context, q querier, tbl scopeTable, col, id string, read scope.Set) (bool, error) {
	if col != "parent_id" && col != "location_id" {
		return false, fmt.Errorf("storage: readable row placed by: unknown column %q", col)
	}
	args, ok := scopedListArgs(tbl, read)
	if !ok {
		return false, nil
	}
	args = append(args, id)
	var exists bool
	err := q.QueryRow(ctx, `select exists(select 1 from (`+scopedListSQL(tbl, "id, "+col, read)+`) r where r.`+col+` = $`+fmt.Sprint(len(args))+`::uuid)`, args...).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("storage: readable row placed by: %w", err)
	}
	return exists, nil
}

// resolvePlacementWriteRef is resolvePlacementRef for a cross-tier reference the
// caller WRITES THROUGH rather than only reads: a component's system, whose bind
// inserts a membership row. It resolves in the read scope and then requires the
// action scope, which is resolveScoped's read-then-action split applied one tier
// over.
//
// # Why the split, when one scope would do
//
// Resolving in the ACTION set alone is what a bind that only needed the action
// set would do, and it collapses two different facts into one answer: a system
// the caller cannot see and a system the caller reads every day but may not
// write both come back as cfg.notFound, which the create then reports as "system
// not found". For the second one that is a lie about existence, and an operator
// who can GET the row reads it as a bug in the platform rather than as the
// missing grant it is.
//
// The split says the true thing in both cases without disclosing anything new.
// Out of the READ scope is still the non-disclosing not-found, because that
// caller cannot learn the row exists (the guard #700 added, unchanged). Inside
// the read scope but outside the action scope is cfg.forbidden, and the caller
// already proved it may read that row, so naming the missing authority discloses
// nothing it could not get from a GET.
//
// The candidate list on an ambiguous reference keeps #697's property for the
// same reason resolveScoped does: ambiguity is judged inside the READ set, so
// every uuid in it is a row this caller may read.
func resolvePlacementWriteRef[T any](ctx context.Context, q querier, cfg scopedConfig[T], ref string, read, action scope.Set) (*T, error) {
	v, err := resolveScoped(ctx, q, cfg, ref, read, action)
	if err != nil {
		return nil, foldPathNotFound(err)
	}
	return v, nil
}

// scopedGet resolves an entity by name within the caller's read scope; absent,
// out of scope, or ambiguous only outside the caller's scope is the same
// non-disclosing notFound (scopedByNameInScope narrows to read scope first).
// read is always resolved for cfg's own resource: scopedGet is one
// entity-generic helper called once per tree entity with its own matching
// scope, never a cross-tier reference, so no mismatch can occur here.
func scopedGet[T any](ctx context.Context, p *PG, cfg scopedConfig[T], name string, read scope.Set) (*T, error) {
	v, err := scopedByNameInScope(ctx, p.pool, cfg, name, cfg.resource, read)
	if err != nil {
		return nil, err
	}
	if cfg.attachPaths != nil {
		if err := cfg.attachPaths(ctx, p.pool, []*T{v}, true); err != nil {
			return nil, err
		}
	}
	return v, nil
}

// resolveScoped loads an entity by name and enforces the read-then-action scope
// split: out of read scope (or ambiguous only outside it) is notFound
// (non-disclosing), readable but out of action scope is forbidden. Same
// same-tier guarantee as scopedGet. Either set resolved for a resource cfg's
// tier cannot contain (the action set is often resolved for another resource,
// alarm:acknowledge or command:issue on the component table) is ErrScopeWiring
// before any query, never a refusal: an empty set from a missing registration
// would otherwise deny every scoped caller as if their grants were empty (#754).
func resolveScoped[T any](ctx context.Context, q querier, cfg scopedConfig[T], name string, read, action scope.Set) (*T, error) {
	if err := checkScopeWiring(action, cfg.resource); err != nil {
		return nil, err
	}
	v, err := scopedByNameInScope(ctx, q, cfg, name, cfg.resource, read)
	if err != nil {
		return nil, err
	}
	actionable, err := inScopeTree(ctx, q, cfg.table, cfg.idOf(v), action)
	if err != nil {
		return nil, err
	}
	if !actionable {
		return nil, cfg.forbidden
	}
	return v, nil
}

// resolveTargetID is resolveScoped made owner-generic: given the tier a
// mutation's target sits on, it applies the read-then-action split and returns
// the row's own id. It is the seam every route that acts THROUGH a tree entity
// resolves its target with (an alarm on a component, a slot or a membership on
// a system, a declared property on any of the three), so all of them make the
// split in one place rather than each carrying its own copy of the ordering
// (#736).
//
// The id it returns is also the value the property arc stores for the three
// tree kinds (ownerContract.arcMatch is "id" for each), so a property write
// resolves its owner exactly once here instead of scope-checking it and then
// re-resolving the same reference for the arc.
//
// outpost is on the arc but has no scope tree of its own (its refusals are
// all-or-nothing, ErrOutpostForbidden, decided before a resolve is reached), so it
// resolves by existence through ownerArcValue and ignores both sets, matching
// what ownerInScope already does for it. That resolve accepts a uuid as well as
// a name, where the pair it replaces on this path did not: ownerInScope's outpost
// arm existence-checked `where name = $1` only, so an outpost property addressed by
// uuid was reported absent by the guard before ownerArcValue ever got to resolve
// it. No route reaches an outpost property today (the three property surfaces are
// component, system, and location), so this fixes nothing an operator could hit
// and is recorded because it is a behaviour change and not a refactor.
func (p *PG) resolveTargetID(ctx context.Context, q querier, ownerKind, ref string, read, action scope.Set) (string, error) {
	switch ownerKind {
	case "component":
		v, err := resolveScoped(ctx, q, componentConfig, ref, read, action)
		if err != nil {
			return "", err
		}
		return v.ID, nil
	case "system":
		v, err := resolveScoped(ctx, q, systemConfig, ref, read, action)
		if err != nil {
			return "", err
		}
		return v.ID, nil
	case "location":
		v, err := resolveScoped(ctx, q, locationConfig, ref, read, action)
		if err != nil {
			return "", err
		}
		return v.ID, nil
	case "outpost":
		return p.ownerArcValue(ctx, q, ownerKind, ref)
	}
	return "", ErrUnknownOwnerKind
}

// ResolveActionTarget is resolveTargetID on the Gateway, for the routes that
// resolve their own target at the API layer rather than inside a gateway write:
// the alarm verbs, which address a component and then act on a row hanging off
// it, and the system-slot declarations, whose write methods address their owner
// by kind and id and take no scope of their own (a standard is not scope-scoped
// at all, so the system arc has nowhere else to be checked).
//
// It returns the id rather than the entity because that is what those callers
// need and all they should have: a route that wanted the row would be doing a
// READ through a write's authority, which is the confusion this whole change is
// unpicking.
//
// read must be the caller's own <kind>:read. That is not a convention, it is the
// condition that makes the 403 safe: the truthful refusal names a row, so it may
// only ever be reached by a caller who could have read that row anyway. A wider
// set here (the action's own, a neighbouring tier's) turns this into the
// disclosure the non-disclosing 404 exists to prevent.
func (p *PG) ResolveActionTarget(ctx context.Context, ownerKind, ref string, read, action scope.Set) (string, error) {
	return p.resolveTargetID(ctx, p.pool, ownerKind, ref, read, action)
}

// scopedDelete removes an entity by name with the read/action split, refuses
// while it has child rows (occupancy), and writes the audit row in the same
// transaction.
func scopedDelete[T any](ctx context.Context, p *PG, cfg scopedConfig[T], actorID, name string, read, action scope.Set) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin delete %s: %w", cfg.table, err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	before, err := resolveScoped(ctx, tx, cfg, name, read, action)
	if err != nil {
		return err
	}
	// The caller addressed the entity by uuid or by name; everything below keys on
	// the row's own primary key, the audit row included.
	beforeID := cfg.idOf(before)
	var childCount int
	if err := tx.QueryRow(ctx, `select count(*) from `+string(cfg.table)+` where parent_id = $1`, beforeID).Scan(&childCount); err != nil {
		return fmt.Errorf("storage: count %s children: %w", cfg.table, err)
	}
	if childCount > 0 {
		return cfg.occupied
	}
	if cfg.beforeDelete != nil {
		if err := cfg.beforeDelete(ctx, p, tx, before); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `delete from `+string(cfg.table)+` where id = $1`, beforeID); err != nil {
		// A row that something else still references is refused, like a row with
		// children, and must reach the caller as a conflict rather than an opaque
		// server error. It is a distinct sentinel from occupied: the child count
		// above proved there are no children, so a restrict FK from anywhere else
		// (a component staffing a system slot, say) landed here, and this path
		// cannot tell which one. Reporting "has children" would be false.
		if isReferencedViolation(err) {
			return ErrReferenced
		}
		return fmt.Errorf("storage: delete %s: %w", cfg.table, err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "delete", cfg.resource, beforeID, before, nil); err != nil {
		return err
	}
	if cfg.afterDelete != nil {
		if err := cfg.afterDelete(ctx, p, tx, before); err != nil {
			return err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit delete %s: %w", cfg.table, err)
	}
	return nil
}
