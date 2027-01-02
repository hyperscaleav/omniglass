package storage

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/jackc/pgx/v5"
)

// ErrScopeWiring is a scope resolved for a resource that cannot be checked
// against the table at hand (#754): an unregistered resource, or one registered
// on another tier. It is neither a not-found nor a forbidden, because nothing
// about the caller's grants decided it: the code passed the wrong set, and every
// non-all caller would otherwise be denied by an empty or foreign set that reads
// exactly like a legitimately empty grant. No entity mapper names it, so it
// reaches the caller as a 500, and checkScopeWiring logs it.
var ErrScopeWiring = errors.New("storage: scope resolved for a resource that cannot be checked against this table")

// checkScopeWiring is the resolve paths' assertion that set may be checked
// against tier: scope.Covers(set.Resource, tier), the relationship Resolve's own
// applicableKinds encodes. An all set holds everywhere, and a hand-built set
// (no Resource) carries no resolution to check.
func checkScopeWiring(set scope.Set, tier string) error {
	if set.All || set.Resource == "" || scope.Covers(set.Resource, tier) {
		return nil
	}
	slog.Error("a scope was resolved for a resource that cannot be checked against this table; register the resource's tier in internal/scope or pass the set resolved for this one",
		"facility", "scope", "resolved_for", set.Resource, "table", tier)
	return fmt.Errorf("%w: resolved for %q, checked against %q", ErrScopeWiring, set.Resource, tier)
}

// uuidRoots keeps only the scope roots that are syntactically valid uuids. A
// malformed root (for example a grant mis-scoped to an entity name rather than its
// id) is dropped, so it contributes nothing to the scope, rather than erroring the
// whole `id = any($1::uuid[])` query. Grant creation validates the target up
// front; this is the defense-in-depth that keeps a bad grant from 500-ing a list.
func uuidRoots(ids []string) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if _, err := uuid.Parse(id); err == nil {
			out = append(out, id)
		}
	}
	return out
}

// The scoped-tree primitive: the recursive ABAC walks shared by every fleet
// entity. A location and a component are parent_id trees; a system nests in
// nothing (parentOf), so a walk over systems is the rows it starts from. The
// entity-specific columns and scanning stay in each entity's
// file; only the membership and subtree-expansion SQL lives here, so the
// over-permit-safe scope filter is written once and reused.

// scopeTable is an allow-listed tree table. The value is a compile-time
// constant, never user input, so interpolating it into the recursive CTEs is
// injection-safe.
type scopeTable string

const (
	locationTable  scopeTable = "location"
	systemTable    scopeTable = "system"
	componentTable scopeTable = "component"
)

// parentOf is what a row of alias nests under, for a walk shared by the three
// tables. A system has no parent: a system in another is a membership, which
// reaches nobody (ADR-4588), so no walk goes from one to the other.
func (t scopeTable) parentOf(alias string) string {
	if t == systemTable {
		return "null::uuid"
	}
	return alias + ".parent_id"
}

// scopeKindTable maps a grant scope_kind to its tree table for validating a scope
// target. Only the tree tiers are addressable; "all" has no target and "group" is
// not built yet, so both report false.
func scopeKindTable(kind string) (scopeTable, bool) {
	switch kind {
	case "location":
		return locationTable, true
	case "system":
		return systemTable, true
	case "component":
		return componentTable, true
	}
	return "", false
}

// inScopeTree reports whether targetID falls within a resolved scope on tbl: an
// all scope always holds; otherwise the target is in scope when itself or an
// ancestor is an inclusive scope root, OR a STRICT ancestor is an excluded root
// (a subtree_excl_root grant covers a root's descendants but not the root itself,
// for the modify actions), OR the target is itself a self root (a self grant
// matches exactly the one row, no descendant walk). Inclusive and excluded roots
// are disjoint; a broader inclusive ancestor still admits an id that is another
// grant's excluded root (inclusive wins). The ancestor walk is cheaper than
// expanding every root's subtree; the CYCLE clause guards a corrupted parent edge.
// A system or component target is also in scope when it sits in a place the set
// reaches (placedCTEs).
func inScopeTree(ctx context.Context, q querier, tbl scopeTable, targetID string, set scope.Set) (bool, error) {
	if set.All {
		return true, nil
	}
	roots := uuidRoots(set.IDs)
	selfIDs := uuidRoots(set.SelfIDs)
	places := placedRoots(tbl, set)
	if len(roots) == 0 && len(selfIDs) == 0 && places.empty() {
		return false, nil
	}
	excluded := uuidRoots(set.ExcludeRootIDs)
	inclusive := subtractRoots(roots, excluded)
	args := []any{targetID, inclusive, excluded, selfIDs}
	placed, placedArm := "", ""
	if !places.empty() {
		ctes, binds := placedCTEs(tbl, places, 5, "placed")
		placed, args = ", "+ctes, append(args, binds...)
		placedArm = " or $1::uuid in (select id from placed)"
	}
	var ok bool
	err := q.QueryRow(ctx, `
		with recursive anc(id, parent_id) as (
			select t.id, `+tbl.parentOf("t")+` from `+string(tbl)+` t where t.id = $1
			union all
			select t.id, `+tbl.parentOf("t")+` from `+string(tbl)+` t join anc on t.id = anc.parent_id
		) cycle id set is_cycle using path`+placed+`
		select $1::uuid = any($4::uuid[])
		    or exists(select 1 from anc where id = any($2::uuid[]))
		    or exists(select 1 from anc where id = any($3::uuid[]) and id <> $1)`+placedArm,
		args...).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("storage: scope check on %s: %w", tbl, err)
	}
	return ok, nil
}

// rootPlaceable reports whether create could admit a root system or component
// at all, before any reference resolves: an all scope places anywhere, and
// otherwise only a location named under a location grant could (#1498), which
// placeAdmits then decides once that location has resolved. A false answer
// refuses the root without resolving anything, so nothing the body names is
// looked up for a create that no grant admits. The create and its :renderLabel
// draft both ask this pair, so the draft admits exactly the roots the create
// does (#3006).
func rootPlaceable(create scope.Set, locationNamed bool) bool {
	return create.All || (locationNamed && len(create.LocationIDs) > 0)
}

// placeAdmits reports whether a root system or component created at
// locationID is inside create: an all scope places anywhere, and otherwise the
// location must sit at or under one of the set's cross-tier location roots
// (#1498). Both subtree ops keep their root for create, so the root location
// itself is a valid place; a self grant contributes no root at all.
func placeAdmits(ctx context.Context, q querier, locationID string, create scope.Set) (bool, error) {
	if create.All {
		return true, nil
	}
	return inScopeTree(ctx, q, locationTable, locationID, scope.Set{IDs: create.LocationIDs})
}

// InScopeIDs reports, for a batch of candidate row ids of a tree resource
// (location/system/component), which are inside a resolved scope: an all scope
// admits every candidate, a non-tree resource or empty candidate set admits none.
// It is the batch companion to inScopeTree, used to compute per-row UI action
// affordances (create/update/delete on a row) without a query per row per action:
// one query per action scope answers the whole page. It applies the same
// inclusive-subtree plus exclude-root-descendants logic the enforcement uses, so
// the UI hint can never disagree with the gateway's per-action decision.
func (p *PG) InScopeIDs(ctx context.Context, resource string, ids []string, set scope.Set) (map[string]bool, error) {
	tbl, ok := scopeKindTable(resource)
	if !ok {
		return map[string]bool{}, nil // a non-tree resource: nothing in scope
	}
	return inScopeIDs(ctx, p.pool, tbl, ids, set)
}

// inScopeIDs is InScopeIDs over a querier and a known tree table, so a caller
// already inside a transaction (a name resolve, #1133) narrows a whole candidate
// set in one statement rather than an inScopeTree per candidate.
func inScopeIDs(ctx context.Context, q querier, tbl scopeTable, ids []string, set scope.Set) (map[string]bool, error) {
	out := make(map[string]bool, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	if set.All {
		for _, id := range ids {
			out[id] = true
		}
		return out, nil
	}
	roots := uuidRoots(set.IDs)
	candidates := uuidRoots(ids)
	selfIDs := uuidRoots(set.SelfIDs)
	places := placedRoots(tbl, set)
	if len(candidates) == 0 || (len(roots) == 0 && len(selfIDs) == 0 && places.empty()) {
		return out, nil
	}
	excluded := uuidRoots(set.ExcludeRootIDs)
	inclusive := subtractRoots(roots, excluded)
	args := []any{inclusive, excluded, candidates, selfIDs}
	placed, placedArm := "", ""
	if !places.empty() {
		ctes, binds := placedCTEs(tbl, places, 5, "placed")
		placed, args = ", "+ctes, append(args, binds...)
		placedArm = " or id in (select id from placed)"
	}
	rows, err := q.Query(ctx, `
		with recursive sub(id) as (
			select id from `+string(tbl)+` where id = any($1::uuid[])
			union all
			select t.id from `+string(tbl)+` t join sub on `+tbl.parentOf("t")+` = sub.id
		) cycle id set sub_cyc using sub_path,
		subx(id, is_root) as (
			select id, true from `+string(tbl)+` where id = any($2::uuid[])
			union all
			select t.id, false from `+string(tbl)+` t join subx on `+tbl.parentOf("t")+` = subx.id
		) cycle id set subx_cyc using subx_path`+placed+`
		select id from `+string(tbl)+`
		where id = any($3::uuid[])
		  and (id in (select id from sub) or id in (select id from subx where not is_root) or id = any($4::uuid[])`+placedArm+`)`,
		args...)
	if err != nil {
		return nil, fmt.Errorf("storage: in-scope ids on %s: %w", tbl, err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("storage: scan in-scope id: %w", err)
		}
		out[id] = true
	}
	return out, rows.Err()
}

// subtractRoots returns the ids in a that are not in b, a set difference over the
// small scope-root slices.
func subtractRoots(a, b []string) []string {
	if len(b) == 0 {
		return a
	}
	drop := make(map[string]bool, len(b))
	for _, id := range b {
		drop[id] = true
	}
	out := make([]string, 0, len(a))
	for _, id := range a {
		if !drop[id] {
			out = append(out, id)
		}
	}
	return out
}

// scopedListSQL builds the list query for tbl selecting cols, ordered by name,
// over read, with scopedListArgs' binds. An all scope selects every row and
// binds nothing; any other is a read filter over the table's own rows
// (newReadFilter), bound from $1.
func scopedListSQL(tbl scopeTable, cols string, read scope.Set) string {
	f := newReadFilter(tbl, read, 1)
	where := ""
	if !read.All {
		where = ` where ` + f.Pred("id")
	}
	return f.With + `select ` + cols + ` from ` + string(tbl) + where + ` order by name, id`
}

// scopedListArgs is the bind values scopedListSQL takes for read over tbl, in
// order, and false when no well-formed root of any kind survives (nothing is in
// scope). An all scope binds nothing.
func scopedListArgs(tbl scopeTable, read scope.Set) ([]any, bool) {
	f := newReadFilter(tbl, read, 1)
	return f.Args, read.All || f.cte != ""
}

// placeRoots are the places a scope reaches the contents of (ADR-4464), as
// they apply to one table: locations, for what is placed there and in the
// systems there, and systems, for the components in them.
type placeRoots struct{ locations, systems []string }

func (r placeRoots) empty() bool { return len(r.locations)+len(r.systems) == 0 }

// placedRoots is the set's places that a row of tbl can sit in, filtered to
// well-formed uuids: a system sits in a location, a component in a location and
// in systems, and a location in neither.
func placedRoots(tbl scopeTable, set scope.Set) placeRoots {
	switch tbl {
	case systemTable:
		return placeRoots{locations: uuidRoots(set.LocationIDs)}
	case componentTable:
		return placeRoots{locations: uuidRoots(set.LocationIDs), systems: uuidRoots(set.SystemIDs)}
	}
	return placeRoots{}
}

// placedCTEs is the one place that turns "a role on a place covers what is in
// it" into rows (ADR-4464): recursive CTE bodies, without the leading "with
// recursive", ending in name(id), the rows of tbl that sit in roots, and the
// values they bind from $first. Its helpers are name_loc and name_sys, so two
// can share one WITH. tbl is systemTable or componentTable (placedRoots gives
// no other table a root).
//
//   - A location covers the locations below it, and the systems placed in them.
//     A system in one of those systems is covered by where it is placed itself.
//   - A component is covered when it is placed in one of those locations or is in
//     one of those systems, primary or not, wherever it is placed. It is covered
//     by a system root when it is in that very system.
//   - A component inside another, with no location of its own, sits where the
//     outer one does. One with a location of its own is covered by that location
//     and not through the outer one.
//
// componentPlaceChains and systemPlaceChains walk the same edges up from a row
// (notification_batch.go); TestWhoIsToldIsWhoCanRead holds the two together.
func placedCTEs(tbl scopeTable, roots placeRoots, first int, name string) (string, []any) {
	var (
		ctes []string
		args []any
	)
	bind := func(ids []string) string {
		args = append(args, ids)
		return `any($` + strconv.Itoa(first+len(args)-1) + `::uuid[])`
	}
	systems := name + "_sys"
	if tbl == systemTable {
		systems = name
	}
	if len(roots.locations) > 0 {
		loc := name + "_loc"
		ctes = append(ctes, loc+`(id) as (
			select id from location where id = `+bind(roots.locations)+`
			union
			select t.id from location t join `+loc+` on t.parent_id = `+loc+`.id
		)`, systems+`(id) as (
			select id from system where location_id in (select id from `+loc+`)
		)`)
	}
	if tbl == systemTable {
		return strings.Join(ctes, ", "), args
	}
	const members = `select m.upstream_component_id from membership_relationship m where m.upstream_component_id is not null and m.downstream_system_id `
	var in []string
	if len(roots.locations) > 0 {
		in = append(in, `select id from component where location_id in (select id from `+name+`_loc)`,
			members+`in (select id from `+systems+`)`)
	}
	if len(roots.systems) > 0 {
		in = append(in, members+`= `+bind(roots.systems))
	}
	ctes = append(ctes, name+`(id) as (
			(`+strings.Join(in, `
			union
			`)+`)
			union
			select t.id from component t join `+name+` on t.parent_id = `+name+`.id where t.location_id is null
		)`)
	return strings.Join(ctes, ", "), args
}

// arcFilter is a scope over rows owned by a component, a system or a location
// (a secret, a variable): one read filter for each kind of owner, so an owner is
// in scope here exactly when it is on its own list. A platform-owned row, with
// no owner of any kind, never matches; the caller lets those through for a read
// of everything alone.
type arcFilter struct{ component, system, location readFilter }

// newArcFilter renders set over the three kinds of owner, bound from $first.
func newArcFilter(set scope.Set, first int) arcFilter { return arcFilterNamed(set, first, "own") }

// arcFilterNamed is newArcFilter with its expansions named under prefix, for a
// query that carries two of them.
func arcFilterNamed(set scope.Set, first int, prefix string) arcFilter {
	var f arcFilter
	f.component = newNamedReadFilter(componentTable, set, first, prefix+"_comp")
	f.system = newNamedReadFilter(systemTable, set, first+len(f.component.Args), prefix+"_sys")
	f.location = newNamedReadFilter(locationTable, set, first+len(f.component.Args)+len(f.system.Args), prefix+"_loc")
	return f
}

// With is the leading WITH, empty when none is needed.
func (f arcFilter) With() string { return joinReadFilters(f.component, f.system, f.location) + " " }

// Args is the bind values, in order.
func (f arcFilter) Args() []any {
	return slices.Concat(f.component.Args, f.system.Args, f.location.Args)
}

// Pred is the WHERE fragment over an owned row's table alias (e.g. "s").
func (f arcFilter) Pred(alias string) string {
	return `(` + f.component.Pred(alias+".component_id") + ` or ` + f.system.Pred(alias+".system_id") + ` or ` + f.location.Pred(alias+".location_id") + `)`
}

// adminFilter keeps an admin-sensitive row of an owned table to a caller who
// holds the admin tier over its owner (ADR-4501). A platform-owned row has no
// owner of any kind, so only an admin scope over everything admits it.
type adminFilter struct{ owned arcFilter }

// newAdminFilter renders admin over the three kinds of owner, bound from $first.
func newAdminFilter(admin scope.Set, first int) adminFilter {
	return adminFilter{arcFilterNamed(admin, first, "admin")}
}

// With adds the filter's expansions to the query's own leading WITH RECURSIVE
// (blank when it has none).
func (f adminFilter) With(with string) string {
	with, own := strings.TrimSpace(with), strings.TrimSpace(f.owned.With())
	if with == "" || own == "" {
		return with + own + " "
	}
	return with + ", " + strings.TrimPrefix(own, "with recursive ") + " "
}

// Args is the bind values, in order.
func (f adminFilter) Args() []any { return f.owned.Args() }

// Pred is the WHERE fragment over the row's table alias (e.g. "s").
func (f adminFilter) Pred(alias string) string {
	return `(not ` + alias + `.admin_sensitive or ` + f.owned.Pred(alias) + `)`
}

// readFilter is a read scope over one tree tier rendered as SQL, for a query
// that reads rows hanging off that tier (an alarm or a streak on a component)
// rather than the tier's own rows. With is a leading recursive CTE (empty
// when none is needed), Args its bind values in order, and Pred a WHERE
// fragment over a column holding the tier's id. It admits exactly the rows
// inScopeTree does, whatever action the set was resolved for.
type readFilter struct {
	With string
	Args []any
	pred func(col string) string
	// cte is With's one recursive expansion without its leading "with
	// recursive", so two filters over different tiers can share one WITH
	// (joinReadFilters); empty when the filter needs none.
	cte string
}

// Pred is the WHERE fragment admitting col when its row is in scope.
func (f readFilter) Pred(col string) string { return f.pred(col) }

// inScopeTreeMany is inScopeTree for many targets in one statement: each id
// of ids that set admits, by the same rules.
func inScopeTreeMany(ctx context.Context, q querier, tbl scopeTable, ids []string, set scope.Set) (map[string]bool, error) {
	out := make(map[string]bool, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	if set.All {
		for _, id := range ids {
			out[id] = true
		}
		return out, nil
	}
	roots := uuidRoots(set.IDs)
	selfIDs := uuidRoots(set.SelfIDs)
	places := placedRoots(tbl, set)
	if len(roots) == 0 && len(selfIDs) == 0 && places.empty() {
		return out, nil
	}
	excluded := uuidRoots(set.ExcludeRootIDs)
	inclusive := subtractRoots(roots, excluded)
	args := []any{ids, inclusive, excluded, selfIDs}
	placed, placedArm := "", ""
	if !places.empty() {
		ctes, binds := placedCTEs(tbl, places, 5, "placed")
		placed, args = ", "+ctes, append(args, binds...)
		placedArm = ` union select id::text from placed where id = any($1::uuid[])`
	}
	rows, err := q.Query(ctx, `
		with recursive anc(target, id, parent_id, depth) as (
			select t.id, t.id, `+tbl.parentOf("t")+`, 0 from `+string(tbl)+` t where t.id = any($1::uuid[])
			union all
			select anc.target, t.id, `+tbl.parentOf("t")+`, anc.depth + 1 from `+string(tbl)+` t join anc on t.id = anc.parent_id
		) cycle id set is_cycle using path`+placed+`
		select target::text from anc
		where (depth = 0 and id = any($4::uuid[])) or id = any($2::uuid[]) or (depth > 0 and id = any($3::uuid[]))`+placedArm,
		args...)
	if err != nil {
		return nil, fmt.Errorf("storage: scope check on %s: %w", tbl, err)
	}
	var id string
	if _, err := pgx.ForEachRow(rows, []any{&id}, func() error { out[id] = true; return nil }); err != nil {
		return nil, fmt.Errorf("storage: scope check on %s: %w", tbl, err)
	}
	return out, nil
}

// newReadFilter renders read over tbl, binding its roots from $first: an
// all scope admits every row, a scope with no well-formed root admits none,
// and a rooted scope admits each subtree root's descendants, with the root
// itself unless the set leaves it out, each self root, and on the system or
// component tier each row that sits in a place the set reaches (placedCTEs).
func newReadFilter(tbl scopeTable, read scope.Set, first int) readFilter {
	return newNamedReadFilter(tbl, read, first, "vis")
}

// newNamedReadFilter is newReadFilter with its expansion named cte, so a query
// reading rows that hang off two tiers (a relationship's downstream is a
// component or a system) can filter each in its own tier's read scope.
func newNamedReadFilter(tbl scopeTable, read scope.Set, first int, cte string) readFilter {
	if read.All {
		return readFilter{pred: func(string) string { return "true" }}
	}
	roots, selfIDs, places := uuidRoots(read.IDs), uuidRoots(read.SelfIDs), placedRoots(tbl, read)
	if len(roots) == 0 && len(selfIDs) == 0 && places.empty() {
		return readFilter{pred: func(string) string { return "false" }}
	}
	excluded := uuidRoots(read.ExcludeRootIDs)
	t := string(tbl)
	r, s := strconv.Itoa(first), strconv.Itoa(first+1)
	args := []any{subtractRoots(roots, excluded), selfIDs}
	start := `id = any($` + r + `::uuid[])`
	if len(excluded) > 0 {
		args = append(args, excluded)
		start += ` or ` + tbl.parentOf(t) + ` = any($` + strconv.Itoa(first+2) + `::uuid[])`
	}
	body := cte + `(id) as (
			select id from ` + t + ` where ` + start + `
			union all
			select t.id from ` + t + ` t join ` + cte + ` on ` + tbl.parentOf("t") + ` = ` + cte + `.id
		) cycle id set is_cycle using path `
	placed := ""
	if !places.empty() {
		placed = cte + "_placed"
		ctes, binds := placedCTEs(tbl, places, first+len(args), placed)
		body += `, ` + ctes + ` `
		args = append(args, binds...)
	}
	return readFilter{
		With: `with recursive ` + body,
		Args: args,
		cte:  body,
		pred: func(col string) string {
			p := `(` + col + ` in (select id from ` + cte + `) or ` + col + ` = any($` + s + `::uuid[])`
			if placed != "" {
				p += ` or ` + col + ` in (select id from ` + placed + `)`
			}
			return p + `)`
		},
	}
}

// joinReadFilters is the one leading WITH for several named filters (each
// built with its own cte name and its own argument positions), empty when none
// needs an expansion.
func joinReadFilters(fs ...readFilter) string {
	var ctes []string
	for _, f := range fs {
		if f.cte != "" {
			ctes = append(ctes, f.cte)
		}
	}
	if len(ctes) == 0 {
		return ""
	}
	return `with recursive ` + strings.Join(ctes, ", ")
}

// ComponentNames answers each component id's current name (see Gateway). An id
// that is not a component, or not a uuid, is left out.
func (p *PG) ComponentNames(ctx context.Context, ids []string) (map[string]string, error) {
	out := make(map[string]string, len(ids))
	valid := uuidRoots(ids)
	if len(valid) == 0 {
		return out, nil
	}
	rows, err := p.pool.Query(ctx, `select id::text, name from component where id = any($1::uuid[])`, valid)
	if err != nil {
		return nil, fmt.Errorf("storage: component names: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, fmt.Errorf("storage: scan component name: %w", err)
		}
		out[id] = name
	}
	return out, rows.Err()
}

// EntityLabels answers the label of each component or system id that has one
// (see Gateway). An id with no label, or that is neither, is left out.
func (p *PG) EntityLabels(ctx context.Context, ids []string) (map[string]string, error) {
	out := make(map[string]string, len(ids))
	valid := uuidRoots(ids)
	if len(valid) == 0 {
		return out, nil
	}
	rows, err := p.pool.Query(ctx, `select id::text, label from component where id = any($1::uuid[]) and coalesce(label, '') <> ''
		union all select id::text, label from system where id = any($1::uuid[]) and coalesce(label, '') <> ''`, valid)
	if err != nil {
		return nil, fmt.Errorf("storage: entity labels: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, label string
		if err := rows.Scan(&id, &label); err != nil {
			return nil, fmt.Errorf("storage: scan an entity label: %w", err)
		}
		out[id] = label
	}
	return out, rows.Err()
}
