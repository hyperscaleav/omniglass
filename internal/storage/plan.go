package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
)

// The planned create (#827, ADR-0827): the transactional half of the
// planned-system primitive. A plan names locations, systems, the components
// that fill each system's slots (with their endpoints and declared values)
// and standalone components, and CreatePlan lands all of it in one
// transaction or none of it. Every piece is the ordinary create, under the
// caller's own scope, writing its own audit row, so the composite is exactly
// the writes an operator could make one at a time. The simulator's add
// (CreateSimSystem) and the creates from a template are its consumers; the
// pure half that decides what a system's slots take is internal/systemplan.

// Plan is what CreatePlan lands.
type Plan struct {
	// Template is the template the plan came from, written into every audit
	// row the plan writes as from_template (WithTemplate); empty for none.
	Template string
	// Standards are created from their templates, in order, unless a standard of that name
	// already exists (then the existing one is used as it is).
	Standards []StandardFromTemplate
	// Locations are created in order; a location's ParentKey names an earlier
	// place of the plan, else its Location.ParentName is used as given.
	Locations  []PlannedLocation
	Systems    []PlannedSystem
	Components []PlannedComponent
}

// PlannedLocation is one place of a plan.
type PlannedLocation struct {
	Key       string
	ParentKey string
	Location  LocationSpec
}

// PlannedSystem is one system of a plan and the components that fill its
// slots. LocationKey names a location of the plan to sit in, else the system's
// own LocationName is used.
type PlannedSystem struct {
	LocationKey string
	System      SystemSpec
	Components  []PlannedComponent
	Properties  []PlannedValue
}

// PlannedComponent is one component of a plan. Slot is the slot it is
// assigned in its system (empty for a standalone component). A component of
// a system sits where the system sits; a standalone one where its spec says,
// or in the location LocationKey names. Each endpoint's Component is filled in.
type PlannedComponent struct {
	Slot string
	// RouteInstance is the control processor output feeding it in its
	// slot (#3206), empty for none.
	RouteInstance string
	LocationKey   string
	Component     ComponentSpec
	Endpoints     []EndpointSpec
	Properties    []PlannedValue
}

// PlannedValue is a declared property value.
type PlannedValue struct {
	Name  string
	Value json.RawMessage
}

// PlanScopes are the caller's scopes for each kind of write a plan makes.
// ComponentRead and ComponentUpdate are the component end of a slot
// assignment (#510) and the scope a declared component value is written
// under; SystemUpdate is the scope a declared system value is written under.
type PlanScopes struct {
	LocationCreate, LocationRead                    scope.Set
	SystemCreate, SystemRead, SystemUpdate          scope.Set
	ComponentCreate, ComponentRead, ComponentUpdate scope.Set
	EndpointCreate, SecretRead, SecretBind          scope.Set
	CanAdmin                                        bool
	// CanCreateStandard says the caller holds standard:create, which creating a
	// standard the plan needs requires; without it that create is ErrPlanStandardForbidden.
	CanCreateStandard bool
}

// ErrPlanStandardForbidden is a plan whose standard must be created from its template, by a caller
// who may not create a standard.
var ErrPlanStandardForbidden = errors.New("storage: creating the standard from its template needs standard:create")

// PlanError says which piece of a plan failed, so a caller maps the cause
// the way that piece's own route maps it. Stage is standard, location, system,
// component, endpoint, slot, property (a component's declared value) or
// system-property; Ref names the piece (a slot, a
// location key, a standard, a property).
type PlanError struct {
	Stage string
	Slot  string
	Ref   string
	Err   error
}

func (e *PlanError) Error() string {
	switch {
	case e.Slot != "":
		return fmt.Sprintf("storage: plan %s for slot %s: %v", e.Stage, e.Slot, e.Err)
	case e.Ref != "":
		return fmt.Sprintf("storage: plan %s %s: %v", e.Stage, e.Ref, e.Err)
	}
	return fmt.Sprintf("storage: plan %s: %v", e.Stage, e.Err)
}

func (e *PlanError) Unwrap() error { return e.Err }

// Planned is what CreatePlan made, in plan order.
type Planned struct {
	CreatedStandards []*Standard
	Locations        []*Location
	Systems          []PlannedSystemResult
	Components       []*Component
}

// PlannedSystemResult is one system CreatePlan made and its components, in
// the order the plan named them.
type PlannedSystemResult struct {
	System     *System
	Components []*Component
}

// CreatePlan lands a plan whole, in one transaction: the standards it creates from templates,
// its locations parents first, each system then each of its components (with
// their endpoints, their declared values and their slot assignment) and the
// system's declared values, then the standalone components. Every piece is
// the ordinary create with the caller's own scope and its own audit row, so
// a refused piece refuses the whole plan, mapped as that piece's own route
// maps it (a PlanError names it), and nothing lands.
func (p *PG) CreatePlan(ctx context.Context, actorID string, plan Plan, sc PlanScopes) (*Planned, error) {
	ctx = WithTemplate(ctx, plan.Template)
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin create plan: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	out, err := p.createPlanTx(ctx, tx, actorID, plan, sc)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit create plan: %w", err)
	}
	return out, nil
}

func (p *PG) createPlanTx(ctx context.Context, tx pgx.Tx, actorID string, plan Plan, sc PlanScopes) (*Planned, error) {
	out := &Planned{}
	// Health is recomputed once, after the last piece, over everything the
	// plan staffed (#915): see healthDeferral.
	deferred := newHealthDeferral()
	for _, f := range plan.Standards {
		var exists bool
		if err := tx.QueryRow(ctx, `select exists (select 1 from standard_in_effect() standard where name = $1)`, f.Name).Scan(&exists); err != nil {
			return nil, fmt.Errorf("storage: plan standard %s: %w", f.Name, err)
		}
		if exists {
			continue
		}
		if !sc.CanCreateStandard {
			return nil, &PlanError{Stage: "standard", Ref: f.Name, Err: ErrPlanStandardForbidden}
		}
		st, err := p.createStandardFromTemplateTx(ctx, tx, actorID, f)
		if err != nil {
			return nil, &PlanError{Stage: "standard", Ref: f.Name, Err: err}
		}
		out.CreatedStandards = append(out.CreatedStandards, st)
	}

	locations := map[string]*Location{}
	for _, pl := range plan.Locations {
		spec := pl.Location
		if pl.ParentKey != "" {
			parent, ok := locations[pl.ParentKey]
			if !ok {
				return nil, &PlanError{Stage: "location", Ref: pl.Key, Err: fmt.Errorf("parent %q is not an earlier place of the plan", pl.ParentKey)}
			}
			id := parent.ID
			spec.ParentName = &id
		}
		l, err := p.createLocationTx(ctx, tx, actorID, spec, sc.LocationRead, sc.LocationCreate)
		if err != nil {
			return nil, &PlanError{Stage: "location", Ref: pl.Key, Err: err}
		}
		locations[pl.Key] = l
		out.Locations = append(out.Locations, l)
	}
	placeOf := func(key string, given *string) (*string, error) {
		if key == "" {
			return given, nil
		}
		l, ok := locations[key]
		if !ok {
			return nil, fmt.Errorf("location %q is not a location of the plan", key)
		}
		id := l.ID
		return &id, nil
	}

	for _, ps := range plan.Systems {
		loc, err := placeOf(ps.LocationKey, ps.System.LocationName)
		if err != nil {
			return nil, &PlanError{Stage: "system", Err: err}
		}
		ps.System.LocationName = loc
		res, err := p.createPlannedSystemTx(ctx, tx, actorID, ps, sc, deferred)
		if err != nil {
			return nil, err
		}
		out.Systems = append(out.Systems, res)
	}

	for _, pc := range plan.Components {
		loc, err := placeOf(pc.LocationKey, pc.Component.LocationName)
		if err != nil {
			return nil, &PlanError{Stage: "component", Err: err}
		}
		pc.Component.LocationName = loc
		c, err := p.createPlannedComponentTx(ctx, tx, actorID, pc, sc)
		if err != nil {
			return nil, err
		}
		out.Components = append(out.Components, c)
	}
	if err := deferred.flush(ctx, p, tx); err != nil {
		return nil, err
	}
	return out, nil
}

// createPlannedSystemTx creates one planned system (its location already
// resolved), then each of its components with their endpoints, declared
// values and slot assignment, then the system's declared values: the plan's
// per-system step, which a batch of systems runs once per request.
func (p *PG) createPlannedSystemTx(ctx context.Context, tx pgx.Tx, actorID string, ps PlannedSystem, sc PlanScopes, deferred *healthDeferral) (PlannedSystemResult, error) {
	spec := ps.System
	sys, err := p.createSystemTx(ctx, tx, actorID, spec, sc.SystemRead, sc.SystemCreate, sc.LocationRead, deferred)
	if err != nil {
		return PlannedSystemResult{}, &PlanError{Stage: "system", Err: err}
	}
	res := PlannedSystemResult{System: sys}
	for _, pc := range ps.Components {
		// A system's component sits where the system sits.
		pc.Component.LocationName = spec.LocationName
		c, err := p.createPlannedComponentTx(ctx, tx, actorID, pc, sc)
		if err != nil {
			return PlannedSystemResult{}, err
		}
		if pc.Slot != "" {
			var route *string
			if pc.RouteInstance != "" {
				route = &pc.RouteInstance
			}
			if err := p.assignSlotTx(ctx, tx, actorID, sys.ID, pc.Slot, c.ID, route, sc.SystemRead, sc.SystemUpdate, sc.ComponentRead, sc.ComponentUpdate, deferred); err != nil {
				return PlannedSystemResult{}, &PlanError{Stage: "slot", Slot: pc.Slot, Err: err}
			}
		}
		res.Components = append(res.Components, c)
	}
	for _, v := range ps.Properties {
		if _, err := p.setPropertyTx(ctx, tx, actorID, "system", sys.ID, v.Name, "", v.Value, sc.SystemRead, sc.SystemUpdate); err != nil {
			return PlannedSystemResult{}, &PlanError{Stage: "system-property", Ref: v.Name, Err: err}
		}
	}
	return res, nil
}

// BatchCreatePlannedSystems is the planned create of each system, in order,
// in one transaction (#3289): a batch of systems some of whose requests carry
// components for their slots. Each request is CreatePlan's per-system step
// under the caller's own scopes, a refused one a BatchError at its index
// (wrapping the PlanError that names the piece), and nothing lands unless all
// do. Health is recomputed once, after the last request.
func (p *PG) BatchCreatePlannedSystems(ctx context.Context, actorID string, systems []PlannedSystem, sc PlanScopes, validateOnly bool) ([]PlannedSystemResult, error) {
	deferred := newHealthDeferral()
	return batchCreate(ctx, p, "systems", systems, validateOnly, func(ctx context.Context, tx pgx.Tx, ps PlannedSystem) (PlannedSystemResult, error) {
		return p.createPlannedSystemTx(ctx, tx, actorID, ps, sc, deferred)
	}, func(ctx context.Context, tx pgx.Tx) error {
		if err := deferred.flush(ctx, p, tx); err != nil {
			return fmt.Errorf("storage: batch create systems health: %w", err)
		}
		return nil
	})
}

// createPlannedComponentTx creates one planned component, its endpoints and
// its declared values.
func (p *PG) createPlannedComponentTx(ctx context.Context, tx pgx.Tx, actorID string, pc PlannedComponent, sc PlanScopes) (*Component, error) {
	c, err := p.createComponentTx(ctx, tx, actorID, pc.Component, sc.ComponentRead, sc.ComponentCreate, sc.LocationRead, sc.SystemRead, sc.SystemUpdate)
	if err != nil {
		return nil, &PlanError{Stage: "component", Slot: pc.Slot, Err: err}
	}
	for _, e := range pc.Endpoints {
		id := c.ID
		e.Component, e.SecretRead, e.SecretBind, e.CanAdmin, e.ComponentRead = &id, sc.SecretRead, sc.SecretBind, sc.CanAdmin, sc.ComponentRead
		if _, err := p.createEndpointTx(ctx, tx, actorID, e, sc.EndpointCreate); err != nil {
			return nil, &PlanError{Stage: "endpoint", Slot: pc.Slot, Err: err}
		}
	}
	for _, v := range pc.Properties {
		if _, err := p.setPropertyTx(ctx, tx, actorID, "component", c.ID, v.Name, "", v.Value, sc.ComponentRead, sc.ComponentUpdate); err != nil {
			return nil, &PlanError{Stage: "property", Slot: pc.Slot, Ref: v.Name, Err: err}
		}
	}
	return c, nil
}
