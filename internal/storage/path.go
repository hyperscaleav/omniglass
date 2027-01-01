package storage

import (
	"context"
	"fmt"
	"strings"
)

// A dotted address is a lookup (#627 Task 12): `boi.17c.415a.$comp.display-1`
// descends the location tree from a root (`boi`, `17c`, `415a`) and then, via
// the `$comp` accessor, switches into the component plane and descends that
// tree instead. This file is the PARSER only: pure syntax, no database, no
// scope. It turns a ref string into an Address or a reason it cannot. The
// walk that turns an Address into a uuid lives beside scopedByName in
// scopedcrud.go, because it has to run inside a transaction and needs a
// querier; nothing here does.
//
// A bare name (no "." and no "$") is deliberately NOT an address: ParseAddress
// returns (nil, nil) for one, and the caller falls through to the existing
// bare-name resolution (loadByRef / resolveMatches), which is what keeps a
// bare name's ambiguity behavior (#627 Task 10/11) exactly as it was. A uuid
// is the same: never dotted, never accessor-bearing, always (nil, nil).

// AddressKind is the plane an address's terminal segment names.
type AddressKind int

const (
	// AddressLocation is the default plane: an address with no accessor
	// names a location, root-first down the location tree.
	AddressLocation AddressKind = iota
	// AddressComponent is reached via the $comp accessor.
	AddressComponent
	// AddressSystem is reached via the $sys accessor.
	AddressSystem
	// AddressSlot is reached via $slot, valid only within a system path.
	// No scopedConfig resolves a slot today (slots are not one of the three
	// scoped-CRUD tree entities), so ParseAddress accepts the grammar and
	// resolvePath's kind-mismatch check refuses it the same way it would
	// refuse any other plane asked of the wrong table: as ErrPathNotFound,
	// not a parse failure. The accessor is reserved now so a future caller
	// that does resolve slots does not have to renegotiate the grammar.
	AddressSlot
)

func (k AddressKind) String() string {
	switch k {
	case AddressLocation:
		return "location"
	case AddressComponent:
		return "component"
	case AddressSystem:
		return "system"
	case AddressSlot:
		return "slot"
	default:
		return "unknown"
	}
}

// Address is a parsed dotted reference.
//
//	boi.17c.415a.$comp.display-1           Root=[boi 17c 415a] Kind=component Tail=[display-1]
//	boi.17c.415a.$comp.dsp-1.dante-card-1  Root=[boi 17c 415a] Kind=component Tail=[dsp-1 dante-card-1]
//	boi.17c.$sys.av                        Root=[boi 17c]      Kind=system    Tail=[av]
//	boi.17c.$sys.av.$slot.primary-dsp      Root=[boi 17c]      Kind=slot      Tail=[av]     Slot=primary-dsp
//	$comp.display-1                        Root=[]             Kind=component Tail=[display-1] (unplaced)
//
// Root is always the location-tree prefix, root segment first, and may be
// empty (an address that opens directly on an accessor addresses an unplaced
// row: component_orphan_name_key / system_orphan_name_key). Tail is the
// target-plane descent after the accessor: its first element resolves
// against the plane's location bucket (or orphan bucket, when Root is
// empty), each element after that against the plane's parent bucket. Every
// segment, in Root and in Tail and in Slot, has already passed the entity
// name rule by the time ParseAddress returns one: a percent-encoded slash
// arrives at the handler already decoded (the #627 preflight probe), so
// validating here is what keeps it from ever reaching a query.
type Address struct {
	Root []string
	Kind AddressKind
	Tail []string
	Slot string
}

const (
	accessorComp = "$comp"
	accessorSys  = "$sys"
	accessorSlot = "$slot"
)

// isAccessor reports whether seg is one of the three reserved plane switches.
// entityNameRe already excludes "$" from every legal name (name.go), so any
// segment starting with "$" is either one of these three or malformed;
// isAccessorLike below is what tells the two apart.
func isAccessor(seg string) bool {
	return seg == accessorComp || seg == accessorSys || seg == accessorSlot
}

// isAccessorLike reports whether seg was clearly MEANT as an accessor (it
// starts with "$") even if it is not one of the three recognized ones, so
// `$loc` reports "not a valid accessor" rather than failing the entity name
// rule with a message about lowercase letters that would misdirect the
// caller entirely.
func isAccessorLike(seg string) bool {
	return strings.HasPrefix(seg, "$")
}

// ErrInvalidAddress is a dotted-address syntax failure caught before any
// query runs: an empty segment, an accessor in the wrong place or an
// unrecognized one, or a segment that fails the entity name rule (the
// decoded-percent-slash case the #627 preflight probe found). Msg is the
// caller-facing reason; mapRefErr surfaces it verbatim in a 422.
type ErrInvalidAddress struct {
	Msg string
}

func (e *ErrInvalidAddress) Error() string { return "storage: " + e.Msg }

func invalidAddress(format string, args ...any) error {
	return &ErrInvalidAddress{Msg: fmt.Sprintf(format, args...)}
}

// ParseAddress parses ref into an Address, or reports (nil, nil) when ref is
// not an address at all (a uuid, or a bare name with no "." and no "$"): both
// fall through to the existing bare-name/uuid resolution untouched by #627's
// address grammar. A non-nil error is always an *ErrInvalidAddress.
func ParseAddress(ref string) (*Address, error) {
	if ref == "" || isUUID(ref) {
		return nil, nil
	}
	if !strings.ContainsAny(ref, ".$") {
		return nil, nil
	}

	segs := strings.Split(ref, ".")
	for _, s := range segs {
		if s == "" {
			return nil, invalidAddress(
				"empty segment in address %q: an accessor like $comp must be quoted in a shell", ref)
		}
	}

	addr := &Address{}
	i := 0
	for ; i < len(segs); i++ {
		if isAccessorLike(segs[i]) {
			break
		}
		if err := validateEntityName(segs[i]); err != nil {
			return nil, invalidAddress("invalid segment %d (%q) in address %q: %s", i, segs[i], ref, err)
		}
		addr.Root = append(addr.Root, segs[i])
	}
	if i == len(segs) {
		// No accessor: a pure location-tree path, possibly nested. Still a
		// complete address (deterministic: location_root_name_key and
		// location_parent_name_key each guarantee at most one row per hop).
		addr.Kind = AddressLocation
		return addr, nil
	}

	switch segs[i] {
	case accessorComp:
		addr.Kind = AddressComponent
	case accessorSys:
		addr.Kind = AddressSystem
	default:
		return nil, invalidAddress(
			"%q is not a valid accessor in address %q: expected $comp or $sys", segs[i], ref)
	}
	i++
	if i == len(segs) {
		return nil, invalidAddress("address %q ends with %s and no name after it", ref, segs[i-1])
	}

	for ; i < len(segs); i++ {
		if segs[i] == accessorSlot {
			if addr.Kind != AddressSystem {
				return nil, invalidAddress(
					"%q is only valid within a system path, in address %q", accessorSlot, ref)
			}
			if i != len(segs)-2 {
				return nil, invalidAddress(
					"%q must be followed by exactly one slot name, in address %q", accessorSlot, ref)
			}
			slot := segs[i+1]
			if err := validateEntityName(slot); err != nil {
				return nil, invalidAddress("invalid slot name %q in address %q: %s", slot, ref, err)
			}
			addr.Kind = AddressSlot
			addr.Slot = slot
			return addr, nil
		}
		if isAccessorLike(segs[i]) {
			return nil, invalidAddress("%q is not valid mid-path, in address %q", segs[i], ref)
		}
		if err := validateEntityName(segs[i]); err != nil {
			return nil, invalidAddress("invalid segment %d (%q) in address %q: %s", i, segs[i], ref, err)
		}
		addr.Tail = append(addr.Tail, segs[i])
	}
	return addr, nil
}

// ErrAddressNotAccepted is returned for a ref that looks like #627's address
// grammar (dot-joined, or opening on an accessor) sent to a catalog whose
// names stay a single global kebab token: outpost, tag, and the four telemetry
// lane types (metric_type, property_type, event_type, command_type). Those
// tables sit outside the three scoped tree entities the grammar addresses,
// so a dotted ref here is refused up front rather than silently missing
// every row and falling through to a plain 404 that never says why.
type ErrAddressNotAccepted struct {
	Kind string
	Ref  string
}

func (e *ErrAddressNotAccepted) Error() string {
	return fmt.Sprintf("storage: a %s name is a single token, not an address (got %q)", e.Kind, e.Ref)
}

// RejectAddressForm refuses ref for kind when it looks like an address
// (contains "." or "$") rather than a plain name or a uuid. Call it before
// any lookup on a catalog outside the three tree entities: outpost, tag, and
// the four lane types. A ref that is not address-shaped, including any
// ordinary kebab name or a uuid, passes through untouched.
func RejectAddressForm(kind, ref string) error {
	if ref == "" || isUUID(ref) {
		return nil
	}
	if !strings.ContainsAny(ref, ".$") {
		return nil
	}
	return &ErrAddressNotAccepted{Kind: kind, Ref: ref}
}

// PathOf computes id's own dotted address, accessor included, as the exact
// inverse of resolvePath (#627 Task 15): parsing the string PathOf returns
// (dot-joined) and resolving it through resolvePath lands back on id, because
// both directions agree on the one rule that makes the round trip lossless:
// an address's Root binds only against a PLANE ROOT's own location_id
// (resolvePlaneRoot requires parent_id IS NULL), never a descendant's own
// location_id column. A nested component or system can carry its own
// location_id (CreateComponent and MoveComponent both allow one; it is a
// descriptive field, projected on the wire as `location`), but that value
// plays no part in its address: only walking up to the row with no parent
// and reading THAT row's location_id reproduces what a forward resolve would
// accept back.
//
// For tbl == locationTable, PathOf returns the location's own ancestor
// chain, root first, with no accessor (AddressLocation's own shape). For
// componentTable/systemTable, it returns the location chain the row's own
// plane-root sits at (empty when that root is unplaced/orphan), the
// accessor ($comp or $sys), and the row's own ancestor chain within its
// tree, root first, ending with its own name.
func PathOf(ctx context.Context, q querier, tbl scopeTable, id string) ([]string, error) {
	own, err := ancestorNames(ctx, q, tbl, id)
	if err != nil {
		return nil, err
	}
	if tbl == locationTable {
		return own, nil
	}
	locID, err := planeRootLocationID(ctx, q, tbl, id)
	if err != nil {
		return nil, err
	}
	var root []string
	if locID != nil {
		root, err = ancestorNames(ctx, q, locationTable, *locID)
		if err != nil {
			return nil, err
		}
	}
	accessor := accessorComp
	if tbl == systemTable {
		accessor = accessorSys
	}
	segs := make([]string, 0, len(root)+1+len(own))
	segs = append(segs, root...)
	segs = append(segs, accessor)
	segs = append(segs, own...)
	return segs, nil
}

// PathsOf computes the dotted address of every id in ids, in a constant
// number of queries rather than PathOf's two or three per id: one walk of
// the whole page's own chains, and for componentTable/systemTable one
// plane-root lookup plus one walk of the DISTINCT plane-root locations.
// This is the entry point a LIST uses (#643); PathOf stays the single-row
// one, and its doc comment above stays the spec of the address shape both
// produce. The composition here is deliberately PathOf's, step for step,
// because TestPathsOfMatchesPathOfRowForRow holds the two to being
// indistinguishable row for row.
//
// The returned map is keyed by id: repeats in ids collapse, and an id with
// no row in tbl gets no entry at all (reading the map for one yields nil,
// which is also what PathOf's location branch returns for a row that is not
// there; its plane-root branch, which reads a single row, errors instead).
func PathsOf(ctx context.Context, q querier, tbl scopeTable, ids []string) (map[string][]string, error) {
	own, err := ancestorNamesBatch(ctx, q, tbl, ids)
	if err != nil {
		return nil, err
	}
	if tbl == locationTable {
		return own, nil
	}
	locIDs, err := planeRootLocationIDs(ctx, q, tbl, ids)
	if err != nil {
		return nil, err
	}
	rootIDs := make([]string, 0, len(locIDs))
	for _, locID := range locIDs {
		if locID != nil {
			rootIDs = append(rootIDs, *locID)
		}
	}
	// One walk for every plane root's location, however many rows share a
	// room (ancestorNamesBatch de-duplicates the seeds itself, and a page of
	// components from one room is the common case).
	roots, err := ancestorNamesBatch(ctx, q, locationTable, rootIDs)
	if err != nil {
		return nil, err
	}
	accessor := accessorComp
	if tbl == systemTable {
		accessor = accessorSys
	}
	out := make(map[string][]string, len(own))
	for id, chain := range own {
		var root []string
		if locID := locIDs[id]; locID != nil {
			root = roots[*locID]
		}
		segs := make([]string, 0, len(root)+1+len(chain))
		segs = append(segs, root...)
		segs = append(segs, accessor)
		segs = append(segs, chain...)
		out[id] = segs
	}
	return out, nil
}

// ancestorNames walks id's own parent_id chain within tbl, from id up to the
// row whose parent_id is null, returning the chain's names root first (id's
// own name last). Every one of the three tree tables shares this exact
// self-referencing shape, so one recursive CTE serves all three: PathOf
// above runs it once against the target's own tree and, for a component or
// system, a second time against the location tree its plane root sits in.
func ancestorNames(ctx context.Context, q querier, tbl scopeTable, id string) ([]string, error) {
	rows, err := q.Query(ctx, `
		with recursive anc(id, name, parent_id, depth) as (
			select t.id, t.name, `+tbl.parentOf("t")+`, 0 from `+string(tbl)+` t where t.id = $1
			union all
			select t.id, t.name, `+tbl.parentOf("t")+`, anc.depth + 1
			from `+string(tbl)+` t join anc on t.id = anc.parent_id
		) cycle id set is_cycle using path
		select name from anc order by depth desc`, id)
	if err != nil {
		return nil, fmt.Errorf("storage: walk %s ancestor names for %q: %w", tbl, id, err)
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, fmt.Errorf("storage: scan %s ancestor name for %q: %w", tbl, id, err)
		}
		names = append(names, n)
	}
	return names, rows.Err()
}

// ancestorNamesBatch is ancestorNames for a whole page: the same recursive
// CTE, seeded with every id at once and carrying the seed through the
// recursion as origin, so one round trip returns every chain keyed by the id
// it was walked for. Each chain comes back in the same order the single-row
// walk returns (root first, the seed's own name last), because the rows are
// ordered by depth descending within each origin.
//
// The CYCLE clause is the single-row query's, unchanged and unfiltered:
// PostgreSQL tracks the cycle path per derivation path, so several origins
// sharing one CTE does not weaken it, and adding a `where not is_cycle` the
// single-row walk does not have would make the two disagree on malformed
// data (exactly what the equivalence test exists to catch).
//
// Empty ids costs no query at all, and repeated ids are walked once: the
// plane-root location set in particular repeats heavily (every component in
// one room names the same location).
func ancestorNamesBatch(ctx context.Context, q querier, tbl scopeTable, ids []string) (map[string][]string, error) {
	out := make(map[string][]string)
	seeds := distinctIDs(ids)
	if len(seeds) == 0 {
		return out, nil
	}
	rows, err := q.Query(ctx, `
		with recursive anc(origin, id, name, parent_id, depth) as (
			select t.id, t.id, t.name, `+tbl.parentOf("t")+`, 0 from `+string(tbl)+` t where t.id = any($1::uuid[])
			union all
			select anc.origin, t.id, t.name, `+tbl.parentOf("t")+`, anc.depth + 1
			from `+string(tbl)+` t join anc on t.id = anc.parent_id
		) cycle id set is_cycle using path
		select origin, name from anc order by origin, depth desc`, seeds)
	if err != nil {
		return nil, fmt.Errorf("storage: walk %s ancestor names for %d ids: %w", tbl, len(seeds), err)
	}
	defer rows.Close()
	for rows.Next() {
		var origin, name string
		if err := rows.Scan(&origin, &name); err != nil {
			return nil, fmt.Errorf("storage: scan %s ancestor name: %w", tbl, err)
		}
		out[origin] = append(out[origin], name)
	}
	return out, rows.Err()
}

// planeRootLocationIDs is planeRootLocationID for a whole page: the same
// walk to the row with no parent, seeded with every id at once, returning
// each id's plane root's own location_id (nil for an unplaced root). The
// DISTINCT ON picks each origin's deepest row, which is the single-row
// query's `order by depth desc limit 1` applied per origin. An id with no
// row in tbl gets no entry, where the single-row version returns pgx's
// no-rows error.
func planeRootLocationIDs(ctx context.Context, q querier, tbl scopeTable, ids []string) (map[string]*string, error) {
	out := make(map[string]*string)
	seeds := distinctIDs(ids)
	if len(seeds) == 0 {
		return out, nil
	}
	rows, err := q.Query(ctx, `
		with recursive anc(origin, id, parent_id, location_id, depth) as (
			select t.id, t.id, `+tbl.parentOf("t")+`, t.location_id, 0 from `+string(tbl)+` t where t.id = any($1::uuid[])
			union all
			select anc.origin, t.id, `+tbl.parentOf("t")+`, t.location_id, anc.depth + 1
			from `+string(tbl)+` t join anc on t.id = anc.parent_id
		) cycle id set is_cycle using path
		select distinct on (origin) origin, location_id from anc order by origin, depth desc`, seeds)
	if err != nil {
		return nil, fmt.Errorf("storage: resolve %s plane-root locations for %d ids: %w", tbl, len(seeds), err)
	}
	defer rows.Close()
	for rows.Next() {
		var origin string
		var locID *string
		if err := rows.Scan(&origin, &locID); err != nil {
			return nil, fmt.Errorf("storage: scan %s plane-root location: %w", tbl, err)
		}
		out[origin] = locID
	}
	return out, rows.Err()
}

// componentPlace is where a component is, and whether that is the location of a
// component above it rather than its own.
type componentPlace struct {
	LocationID string
	Inherited  bool
}

// componentPlaces finds where each of ids is: its own location or, when it has
// none, that of the nearest component above it that has one. The rule is the SQL
// function component_chain_place, for a whole page in one walk. An id with no
// location anywhere above it gets no entry.
func componentPlaces(ctx context.Context, q querier, ids []string) (map[string]componentPlace, error) {
	out := make(map[string]componentPlace)
	seeds := distinctIDs(ids)
	if len(seeds) == 0 {
		return out, nil
	}
	rows, err := q.Query(ctx, `
		with recursive up(origin, id, parent_id, location_id) as (
			select id, id, parent_id, location_id from component where id = any($1::uuid[])
			union all
			select up.origin, c.id, c.parent_id, c.location_id
			from component c join up on c.id = up.parent_id
			where up.location_id is null
		) cycle id set is_cycle using path
		select origin::text, location_id::text, id <> origin from up where location_id is not null`, seeds)
	if err != nil {
		return nil, fmt.Errorf("storage: resolve where %d components are: %w", len(seeds), err)
	}
	defer rows.Close()
	for rows.Next() {
		var origin string
		var at componentPlace
		if err := rows.Scan(&origin, &at.LocationID, &at.Inherited); err != nil {
			return nil, fmt.Errorf("storage: scan where a component is: %w", err)
		}
		out[origin] = at
	}
	return out, rows.Err()
}

// distinctIDs drops repeats, keeping first-seen order so a query's bind
// values stay deterministic (a stable plan, and a readable one in a log).
func distinctIDs(ids []string) []string {
	out := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

// planeRootLocationID resolves id's plane root's own location_id: the row
// reached by walking parent_id up from id to the one row in tbl with no
// parent, then reading THAT row's location_id. tbl must be componentTable or
// systemTable (a location has no location_id column of its own; PathOf never
// calls this for locationTable).
func planeRootLocationID(ctx context.Context, q querier, tbl scopeTable, id string) (*string, error) {
	var locID *string
	err := q.QueryRow(ctx, `
		with recursive anc(id, parent_id, location_id, depth) as (
			select t.id, `+tbl.parentOf("t")+`, t.location_id, 0 from `+string(tbl)+` t where t.id = $1
			union all
			select t.id, `+tbl.parentOf("t")+`, t.location_id, anc.depth + 1
			from `+string(tbl)+` t join anc on t.id = anc.parent_id
		) cycle id set is_cycle using path
		select location_id from anc order by depth desc limit 1`, id).Scan(&locID)
	if err != nil {
		return nil, fmt.Errorf("storage: resolve %s plane-root location for %q: %w", tbl, id, err)
	}
	return locID, nil
}
