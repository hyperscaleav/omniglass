package storage

import (
	"context"
	"fmt"
	"slices"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/jackc/pgx/v5"
)

// The fleet projection: the read behind the fleet canvas.
//
// The canvas paints one square per component across the whole fleet, which is
// the reason this exists rather than the console composing /locations,
// /systems and /components itself. A five-figure component list fetched to draw
// squares is a page that never loads; a dot needs an id, a verdict, and two
// flags, so that is all this carries. Everything an operator can only see after
// clicking (product, tags, properties, the slot chain) is deliberately absent
// and is the drill-down read's job.
//
// The shape is FLAT on purpose: locations carry their parent id rather than
// nesting, and systems carry the id of the location they are at. The client
// builds the tree, and more to the point it builds the BANDS, which is what
// lets the fleet be
// grouped by something other than place later without a second endpoint. The
// server says what exists and how it is placed; the view model decides how it
// is gathered.
//
// A row whose location the caller may not read still says where it is: Above
// names every location over it, by name and label alone (ADR-3888).
//
// Scope is injected per tier, in the query, through the same scopedListSQL
// primitive every other tree read uses. The three sets are separate arguments
// rather than one, because they answer three different permissions: a user
// who may read the place tree but not its components gets the shape of their
// fleet with no contents, which is a legitimate view and not an error.

// FleetLocation is one node of the place tree as the canvas needs it.
type FleetLocation struct {
	ID    string
	Name  string
	Label string
	// Both forms of the type reference: the name is what the band's chip reads,
	// the uuid is the stable handle a rename cannot move out from under a
	// client (TestReferencesCarryBothForms). Carried per location, which is tens
	// of rows, never per dot, which is thousands.
	LocationType   string
	LocationTypeID string
	ParentID       *string
	Verdict        string
	// Above is set only when the caller may not read the location's parent
	// (see FleetAbove).
	Above []FleetAbove
}

// FleetAbove is one location above a row of the fleet view (ADR-3888). The run
// is given only where the location directly above the row is one the caller may
// not read: outermost first, from the nearest location above it they may read
// (or from the top of the tree) down to the one the row sits at. ID is set on a
// location the caller may read, and empty on one they may not, which is then its
// name and its label and nothing else.
type FleetAbove struct {
	ID    string
	Name  string
	Label string
}

// FleetComponent is a component the caller may read that no system in the view
// draws and whose own location does not place it: the location is one the caller
// may not read, or the component has none and sits where the nearest component
// above it with one is (LocationInherited, componentPlaces). Nothing here names
// that other component.
type FleetComponent struct {
	ID                string
	LocationID        string
	LocationInherited bool
	// Above is set only when the caller may not read the location (see FleetAbove).
	Above []FleetAbove
}

// FleetDot is one component's presence in one system: the whole payload behind
// a single square.
type FleetDot struct {
	ComponentID string
	Name        string
	Verdict     string
	// Primary is true in the component's own primary system, the one cluster
	// that draws it solid. Shared is true when it belongs to more than one
	// system at all. Together they are the ring-and-ghost rule: a shared box is
	// drawn once as owned and as an outline everywhere else, so an operator can
	// see every system that depends on it without the fleet counting one
	// physical device several times.
	Primary bool
	Shared  bool
}

// FleetSystem is one system and the dots inside it.
type FleetSystem struct {
	ID    string
	Name  string
	Label string
	// LocationID is where the system is (systemPlaceSQL): its own location or,
	// where LocationInherited, that of the nearest system above it that has one,
	// the system having none of its own. Nil when no system above it has one.
	LocationID        *string
	LocationInherited bool
	Verdict           string
	Dots              []FleetDot
	// Above is set only when the caller may not read the system's location (see
	// FleetAbove).
	Above []FleetAbove
}

// FleetView is the whole projection.
type FleetView struct {
	Locations []FleetLocation
	Systems   []FleetSystem
	// Components is, for a caller who may read every location, only the ones whose
	// location is not their own.
	Components []FleetComponent
	// OpenAlarms is the count of alarms open on the components the caller may
	// read, wherever those components sit. Nil when the caller may read no
	// component: the number is unknown to them, which is not the same as zero.
	OpenAlarms *int
}

// latestHealth is the current recorded health for an owner column, the same
// read subtreeSystemHealth makes: the rollup's calculated rows alone (health is
// a platform key, ADR-0161), the highest id wins, not the newest ts,
// because a health row's ts is taken before its identity is assigned and two
// concurrent writes can land with the two inverted (#356). An owner with
// nothing recorded reads healthy: nothing has been claimed about it.
func latestHealth(ownerCol, table string) string {
	return recordedHealth(ownerCol, table, `'healthy'`)
}

// latestComponentHealth is latestHealth for a component, whose silence is
// two different facts (#1454): a component something has observed and found
// clean reads healthy, and one nothing has ever observed reads unknown, since
// healthy there would be a false green. See componentObservedSQL.
func latestComponentHealth(table string) string {
	return recordedHealth("component_id", table, `case when `+componentObservedSQL(table+`.id`)+` then 'healthy' else 'unknown' end`)
}

func recordedHealth(ownerCol, table, fallback string) string {
	return `coalesce((select v.value #>> '{}' from property v
		where v.` + ownerCol + ` = ` + table + `.id
		  and v.property_type_id = (select id from property_type where namespace = 'builtin' and name = 'health')
		  and v.instance = '' and v.provenance = 'calculated'
		order by v.id desc limit 1), ` + fallback + `)`
}

// componentObservedSQL is the boolean expression for "something has observed
// this component" (#1454), given an expression for its uuid: an alarm was ever
// raised on it (cleared ones count, the history outlives the fix), one of its
// endpoints has delivered a batch (endpoint_live, #933), or it has pushed its
// own data (component_push_live, #3633). Until then there is nothing to call
// it healthy on. An alarm a lab seeded in the past (a
// non-empty source, #2727) observed nothing, so it does not count.
func componentObservedSQL(idExpr string) string {
	return `(exists (select 1 from alarm oa where oa.component_id = ` + idExpr + ` and oa.source = '')
		or exists (select 1 from endpoint oe join endpoint_live ol on ol.endpoint_id = oe.id where oe.component = ` + idExpr + `)
		or exists (select 1 from component_push_live op where op.component_id = ` + idExpr + `))`
}

// Every derived column is aliased, the type subquery above all: scopedListSQL
// appends `order by name`, and an unaliased `select t.name from location_type`
// puts a second output column called name in scope, which makes that ORDER BY
// ambiguous rather than merely wrong (SQLSTATE 42702).
var fleetLocationCols = `id, name, coalesce(label, '') as label,
	(select t.name from location_type t where t.id = location.location_type) as location_type_name,
	location.location_type as location_type_id,
	parent_id, ` + latestHealth("location_id", "location") + ` as verdict`

var fleetSystemCols = `id, name, coalesce(label, '') as label, ` + systemPlaceSQL("system") + ` as place,
	location_id is null as unplaced, ` + latestHealth("system_id", "system") + ` as verdict`

// FleetProjection reads the whole in-scope fleet as the canvas draws it.
func (p *PG) FleetProjection(ctx context.Context, locRead, sysRead, compRead scope.Set) (*FleetView, error) {
	view := &FleetView{Locations: []FleetLocation{}, Systems: []FleetSystem{}}

	locs, err := p.fleetLocations(ctx, locRead)
	if err != nil {
		return nil, err
	}
	view.Locations = locs

	if view.OpenAlarms, err = p.fleetOpenAlarms(ctx, compRead, sysRead); err != nil {
		return nil, err
	}

	systems, err := p.fleetSystems(ctx, sysRead)
	if err != nil {
		return nil, err
	}
	view.Systems = systems
	if view.Components, err = p.fleetLooseComponents(ctx, locRead, sysRead, compRead); err != nil {
		return nil, err
	}
	if err := p.fleetPlacesAbove(ctx, view); err != nil {
		return nil, err
	}
	if len(systems) == 0 {
		return view, nil
	}

	ids := make([]string, 0, len(systems))
	for i := range systems {
		ids = append(ids, systems[i].ID)
	}
	dots, err := p.fleetDots(ctx, ids, compRead)
	if err != nil {
		return nil, err
	}
	for i := range view.Systems {
		view.Systems[i].Dots = dots[view.Systems[i].ID]
		if view.Systems[i].Dots == nil {
			view.Systems[i].Dots = []FleetDot{}
		}
	}
	return view, nil
}

// fleetLooseComponents reads the components the caller may read that are in no
// system they may read and whose own location does not place them (see
// FleetComponent), all three scopes injected into the one statement. One with no
// location anywhere above it is left out.
func (p *PG) fleetLooseComponents(ctx context.Context, locRead, sysRead, compRead scope.Set) ([]FleetComponent, error) {
	if compRead.Empty() {
		return nil, nil
	}
	cf := newNamedReadFilter(componentTable, compRead, 1, "vis_comp")
	sf := newNamedReadFilter(systemTable, sysRead, 1+len(cf.Args), "vis_sys")
	lf := newNamedReadFilter(locationTable, locRead, 1+len(cf.Args)+len(sf.Args), "vis_loc")
	args := append(append(append([]any{}, cf.Args...), sf.Args...), lf.Args...)
	rows, err := p.pool.Query(ctx, joinReadFilters(cf, sf, lf)+` select c.id::text, coalesce(c.location_id::text, '') from component c
		where `+cf.Pred("c.id")+` and case when c.location_id is null then c.parent_id is not null else not `+lf.Pred("c.location_id")+` end
		  and not exists (select 1 from membership_relationship m where m.upstream_component_id = c.id and `+sf.Pred("m.downstream_system_id")+`)
		order by c.name, c.id`, args...)
	if err != nil {
		return nil, fmt.Errorf("storage: fleet loose components: %w", err)
	}
	defer rows.Close()
	var found []FleetComponent
	var unplaced []string
	for rows.Next() {
		var c FleetComponent
		if err := rows.Scan(&c.ID, &c.LocationID); err != nil {
			return nil, fmt.Errorf("storage: scan fleet component: %w", err)
		}
		if c.LocationID == "" {
			unplaced = append(unplaced, c.ID)
		}
		found = append(found, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: fleet loose components: %w", err)
	}
	inherited, err := p.InheritedLocations(ctx, unplaced)
	if err != nil {
		return nil, err
	}
	var out []FleetComponent
	for _, c := range found {
		if c.LocationID == "" {
			c.LocationID, c.LocationInherited = inherited[c.ID]
		}
		if c.LocationID != "" {
			out = append(out, c)
		}
	}
	return out, nil
}

// InheritedLocations answers where each of components that has no location of its
// own is: the location of the nearest component above it that has one, at any
// depth (componentPlaces). It is for ids the caller may read already. The answer is
// the location alone and never which component it came from, since the caller may
// not be able to open that one (ADR-3888). An id with none above it gets no
// entry.
func (p *PG) InheritedLocations(ctx context.Context, components []string) (map[string]string, error) {
	at, err := componentPlaces(ctx, p.pool, components)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(at))
	for id, by := range at {
		if by.Inherited {
			out[id] = by.LocationID
		}
	}
	return out, nil
}

// fleetPlacesAbove fills Above on every row of the view whose location (or, for a
// location, whose parent) is not in the view, which holds every location the
// caller may read, in one walk (locationsAbove).
func (p *PG) fleetPlacesAbove(ctx context.Context, view *FleetView) error {
	readable := make(map[string]bool, len(view.Locations))
	for i := range view.Locations {
		readable[view.Locations[i].ID] = true
	}
	var from []string
	hidden := func(id *string) bool { return id != nil && !readable[*id] }
	for i := range view.Locations {
		if at := view.Locations[i].ParentID; hidden(at) {
			from = append(from, *at)
		}
	}
	for i := range view.Systems {
		if at := view.Systems[i].LocationID; hidden(at) {
			from = append(from, *at)
		}
	}
	for i := range view.Components {
		if at := &view.Components[i].LocationID; hidden(at) {
			from = append(from, *at)
		}
	}
	if len(from) == 0 {
		return nil
	}
	places, err := p.locationsAbove(ctx, from)
	if err != nil {
		return err
	}
	above := func(at *string) []FleetAbove {
		return placesAbove(at, readable, true, places)
	}
	for i := range view.Locations {
		if l := &view.Locations[i]; hidden(l.ParentID) {
			l.Above = above(l.ParentID)
		}
	}
	for i := range view.Systems {
		if s := &view.Systems[i]; hidden(s.LocationID) {
			s.Above = above(s.LocationID)
		}
	}
	for i := range view.Components {
		if c := &view.Components[i]; hidden(&c.LocationID) {
			c.Above = above(&c.LocationID)
		}
	}
	return nil
}

// locationAbove is one location of a walk up the tree: how it reads, and the
// location above it (nil at the top).
type locationAbove struct {
	FleetAbove
	parent *string
}

// locationsAbove walks up from all of ids at once and reads each location on the
// way once, however many rows sit under it: its name, its label and its parent,
// and no other column.
func (p *PG) locationsAbove(ctx context.Context, ids []string) (map[string]locationAbove, error) {
	// union, not union all: a location reached from two rows is one row here, and
	// a corrupted parent loop ends.
	rows, err := p.pool.Query(ctx, `
		with recursive up(id, parent_id, name, label) as (
			select id, parent_id, name, coalesce(label, '') from location where id = any($1::uuid[])
			union
			select l.id, l.parent_id, l.name, coalesce(l.label, '') from location l join up on l.id = up.parent_id
		)
		select id::text, parent_id::text, name, label from up`, distinctIDs(ids))
	if err != nil {
		return nil, fmt.Errorf("storage: locations above: %w", err)
	}
	defer rows.Close()
	places := map[string]locationAbove{}
	for rows.Next() {
		var l locationAbove
		if err := rows.Scan(&l.ID, &l.parent, &l.Name, &l.Label); err != nil {
			return nil, fmt.Errorf("storage: scan a location above: %w", err)
		}
		places[l.ID] = l
	}
	return places, rows.Err()
}

// LocationPaths answers the whole run of locations down to each of ids,
// outermost first and the location itself last, for a row that says where it is
// (ADR-3888). read is the caller's location read: a location outside it is its
// name and label with no ID. It is one walk and one scope check for the whole
// page, and an id of no location gets no entry.
func (p *PG) LocationPaths(ctx context.Context, ids []string, read scope.Set) (map[string][]FleetAbove, error) {
	out := make(map[string][]FleetAbove, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	places, err := p.locationsAbove(ctx, ids)
	if err != nil {
		return nil, err
	}
	seen := make([]string, 0, len(places))
	for id := range places {
		seen = append(seen, id)
	}
	readable, err := p.InScopeIDs(ctx, "location", seen, read)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		if _, ok := places[id]; ok && out[id] == nil {
			out[id] = placesAbove(&id, readable, false, places)
		}
	}
	return out, nil
}

// placesAbove is the run of locations down to at itself, outermost first, from
// the top of the tree, or with toReadable from the nearest readable one above
// at. A location not in readable gives up its id here, so none leaves the
// gateway.
func placesAbove(at *string, readable map[string]bool, toReadable bool, places map[string]locationAbove) []FleetAbove {
	var out []FleetAbove
	seen := map[string]bool{}
	for at != nil && !seen[*at] {
		id := *at
		seen[id] = true
		l, ok := places[id]
		if !ok {
			break
		}
		if !readable[id] {
			l.ID = ""
		}
		out = append(out, l.FleetAbove)
		if toReadable && readable[id] {
			break
		}
		at = l.parent
	}
	slices.Reverse(out)
	return out
}

// fleetOpenAlarms counts the open alarms on the components the read scope
// admits, and the systems' own (#3204) that sysRead admits, in one statement
// with both scopes injected into it (the same expansions the dots use), so an
// alarm the caller cannot read is never counted and the count agrees with the
// fleet queue. An empty component scope is nil rather than zero.
func (p *PG) fleetOpenAlarms(ctx context.Context, read, sysRead scope.Set) (*int, error) {
	if read.Empty() {
		return nil, nil
	}
	cf := newNamedReadFilter(componentTable, read, 1, "vis_comp")
	sf := newNamedReadFilter(systemTable, sysRead, 1+len(cf.Args), "vis_sys")
	args := append(append([]any{}, cf.Args...), sf.Args...)
	var n int
	if err := p.pool.QueryRow(ctx, joinReadFilters(cf, sf)+` select count(*) from alarm a where a.cleared_at is null
		and ((a.component_id is not null and `+cf.Pred("a.component_id")+`) or (a.system_id is not null and `+sf.Pred("a.system_id")+`))`, args...).Scan(&n); err != nil {
		return nil, fmt.Errorf("storage: fleet open alarms: %w", err)
	}
	return &n, nil
}

// scopedTreeQuery runs a read over one scoped tree table through the same
// scopedListSQL the scoped-CRUD primitive uses, so this projection cannot drift
// from the scope semantics every other tree read has. It returns nil rows (not
// an error) when the caller's scope selects nothing at all: an empty canvas is a
// legitimate answer, and refusing would tell a floor viewer their fleet exists.
func (p *PG) scopedTreeQuery(ctx context.Context, tbl scopeTable, cols string, read scope.Set) (pgx.Rows, error) {
	if read.Empty() {
		return nil, nil
	}
	args, ok := scopedListArgs(tbl, read)
	if !ok {
		return nil, nil
	}
	return p.pool.Query(ctx, scopedListSQL(tbl, cols, read), args...)
}

func (p *PG) fleetLocations(ctx context.Context, read scope.Set) ([]FleetLocation, error) {
	rows, err := p.scopedTreeQuery(ctx, locationTable, fleetLocationCols, read)
	if err != nil {
		return nil, fmt.Errorf("storage: fleet locations: %w", err)
	}
	if rows == nil {
		return []FleetLocation{}, nil
	}
	defer rows.Close()
	out := []FleetLocation{}
	for rows.Next() {
		var l FleetLocation
		if err := rows.Scan(&l.ID, &l.Name, &l.Label, &l.LocationType, &l.LocationTypeID, &l.ParentID, &l.Verdict); err != nil {
			return nil, fmt.Errorf("storage: scan fleet location: %w", err)
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func (p *PG) fleetSystems(ctx context.Context, read scope.Set) ([]FleetSystem, error) {
	rows, err := p.scopedTreeQuery(ctx, systemTable, fleetSystemCols, read)
	if err != nil {
		return nil, fmt.Errorf("storage: fleet systems: %w", err)
	}
	if rows == nil {
		return []FleetSystem{}, nil
	}
	defer rows.Close()
	out := []FleetSystem{}
	for rows.Next() {
		var s FleetSystem
		var unplaced bool
		if err := rows.Scan(&s.ID, &s.Name, &s.Label, &s.LocationID, &unplaced, &s.Verdict); err != nil {
			return nil, fmt.Errorf("storage: scan fleet system: %w", err)
		}
		s.LocationInherited = unplaced && s.LocationID != nil
		out = append(out, s)
	}
	return out, rows.Err()
}

// fleetDots reads every membership of the given systems whose component the
// caller may read, as dots keyed by system id.
//
// The component scope is injected as a subquery over the SAME read filter
// every derived component read uses (newReadFilter), rather than filtered out in Go afterwards: a
// component the caller cannot read must never be fetched, let alone counted
// into a cluster (the unscoped-gateway-list class, #458).
func (p *PG) fleetDots(ctx context.Context, systemIDs []string, read scope.Set) (map[string][]FleetDot, error) {
	out := map[string][]FleetDot{}
	if read.Empty() {
		return out, nil
	}
	cols := `m.downstream_system_id, c.id, c.name, ` + latestComponentHealth("c") + `,
		m.is_primary,
		(select count(*) from membership_relationship peer where peer.upstream_component_id = m.upstream_component_id) > 1`
	from := ` from membership_relationship m join component c on c.id = m.upstream_component_id
		where m.downstream_system_id = any($1::uuid[])`
	order := ` order by c.name`

	var (
		sql  string
		args []any
	)
	if read.All {
		sql = `select ` + cols + from + order
		args = []any{systemIDs}
	} else {
		f := newReadFilter(componentTable, read, 2)
		if f.With == "" {
			return out, nil // every scope root is malformed: nothing is in scope
		}
		sql = f.With + ` select ` + cols + from + ` and ` + f.Pred("c.id") + order
		args = append([]any{systemIDs}, f.Args...)
	}

	rows, err := p.pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("storage: fleet dots: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var systemID string
		var d FleetDot
		if err := rows.Scan(&systemID, &d.ComponentID, &d.Name, &d.Verdict, &d.Primary, &d.Shared); err != nil {
			return nil, fmt.Errorf("storage: scan fleet dot: %w", err)
		}
		out[systemID] = append(out[systemID], d)
	}
	return out, rows.Err()
}
