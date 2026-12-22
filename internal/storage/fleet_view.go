package storage

import (
	"context"
	"fmt"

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
// nesting, and systems carry their location id. The client builds the tree, and
// more to the point it builds the BANDS, which is what lets the fleet be
// grouped by something other than place later without a second endpoint. The
// server says what exists and how it is placed; the view model decides how it
// is gathered.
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
	ID         string
	Name       string
	Label      string
	LocationID *string
	Verdict    string
	Dots       []FleetDot
}

// FleetView is the whole projection.
type FleetView struct {
	Locations []FleetLocation
	Systems   []FleetSystem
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

var fleetSystemCols = `id, name, coalesce(label, '') as label, location_id, ` +
	latestHealth("system_id", "system") + ` as verdict`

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
		if err := rows.Scan(&s.ID, &s.Name, &s.Label, &s.LocationID, &s.Verdict); err != nil {
			return nil, fmt.Errorf("storage: scan fleet system: %w", err)
		}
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
		where m.downstream_system_id = any($1::uuid[]) and c.adding_since is null`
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
