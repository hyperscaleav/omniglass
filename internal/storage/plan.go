package storage

import (
	"context"
	"encoding/json"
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
// With CoversOwnRows the plan writes those over the rows it made itself, and
// the two update scopes hold only for what was there before it: a system a
// component joins, and what a matching component can link (#4147).
// A route fills it with NewPlanScopes, from the list of rights its own check
// reads, so a new scope here needs its entry in planRights.
type PlanScopes struct {
	LocationCreate, LocationRead           scope.Set
	SystemCreate, SystemRead, SystemUpdate scope.Set
	// ComponentCommand is command:issue, read only when a fill makes a
	// connection the standard declares (#3809).
	ComponentCommand                                scope.Set
	ComponentCreate, ComponentRead, ComponentUpdate scope.Set
	EndpointCreate, SecretRead, SecretBind          scope.Set
	SimulationUpdate, OutpostRead, SecretAdmin      scope.Set
	// CoversOwnRows is set by NewPlanScopes alone. Left false, the plan needs
	// both updates over the rows it makes too.
	CoversOwnRows bool
}

// PlanError says which piece of a plan failed, so a caller maps the cause
// the way that piece's own route maps it. Stage is location, system,
// component, endpoint, slot, property (a component's declared value) or
// system-property; Ref names the piece (a slot, a location key, a property).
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
	Locations  []*Location
	Systems    []PlannedSystemResult
	Components []*Component
}

// PlannedSystemResult is one system CreatePlan made and its components, in
// the order the plan named them.
type PlannedSystemResult struct {
	System     *System
	Components []*Component
}

// CreatePlan lands a plan whole, in one transaction: its locations parents first, each system then each of its components (with
// their endpoints, their declared values and their slot assignment) and the
// system's declared values, then the standalone components. Every piece is
// the ordinary create with the caller's own scope and its own audit row, so
// a refused piece refuses the whole plan, mapped as that piece's own route
// maps it (a PlanError names it), and nothing lands.
//
// The plan is retried whole on a deadlock abort (retryDeadlock): it takes
// rule rows and calc marks as a membership write does.
func (p *PG) CreatePlan(ctx context.Context, actorID string, plan Plan, sc PlanScopes) (*Planned, error) {
	ctx = WithTemplate(ctx, plan.Template)
	return retryDeadlock(ctx, func() (*Planned, error) { return p.createPlanOnce(ctx, actorID, plan, sc) })
}

func (p *PG) createPlanOnce(ctx context.Context, actorID string, plan Plan, sc PlanScopes) (*Planned, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin create plan: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	out, err := p.createPlanTx(ctx, tx, actorID, plan, sc)
	if err != nil {
		return nil, err
	}
	if err := commitWrite(ctx, tx); err != nil {
		return nil, fmt.Errorf("storage: commit create plan: %w", err)
	}
	return out, nil
}

func (p *PG) createPlanTx(ctx context.Context, tx pgx.Tx, actorID string, plan Plan, sc PlanScopes) (*Planned, error) {
	out := &Planned{}
	// Health is recomputed once, after the last piece, over everything the
	// plan staffed (#915): see healthDeferral.
	deferred := newHealthDeferral()
	// A place of the plan takes the label lock, so the outer systems' staffing
	// locks come before it.
	if err := lockOuterSystems(ctx, tx, plannedSpecs(plan.Systems, sc), sc.SystemRead); err != nil {
		return nil, err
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
		c, err := p.createPlannedComponentTx(ctx, tx, actorID, pc, sc, deferred)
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
	// A create inside a system takes system:update on it, from the plan's own
	// scopes like every other right the write uses.
	spec.MemberOfWrite = sc.SystemUpdate
	sys, err := p.createSystemTx(ctx, tx, actorID, spec, sc.SystemRead, sc.SystemCreate, sc.LocationRead, deferred)
	if err != nil {
		return PlannedSystemResult{}, &PlanError{Stage: "system", Err: err}
	}
	res := PlannedSystemResult{System: sys}
	for _, pc := range ps.Components {
		// A system's component sits where the system sits.
		pc.Component.LocationName = spec.LocationName
		c, err := p.createPlannedComponentTx(ctx, tx, actorID, pc, sc, deferred)
		if err != nil {
			return PlannedSystemResult{}, err
		}
		if pc.Slot != "" {
			opts := AssignOptions{Connections: ConnectionScopes{ComponentUpdate: sc.ComponentUpdate, ComponentCommand: sc.ComponentCommand}}
			if pc.RouteInstance != "" {
				opts.RouteInstance = &pc.RouteInstance
			}
			// The component was made just above, so putting it in the system
			// moves nothing. The connections the fill makes are dropped here:
			// both their ends are components this transaction creates, which
			// hold no port reading for a rule to be checked again on.
			if _, err := p.assignSlotTx(withNoRightsToGain(ctx), tx, actorID, sys.ID, pc.Slot, c.ID, opts, sc.SystemRead, sc.ownRow(sys.ID, sc.SystemUpdate), sc.ComponentRead, sc.ownRow(c.ID, sc.ComponentUpdate), deferred); err != nil {
				return PlannedSystemResult{}, &PlanError{Stage: "slot", Slot: pc.Slot, Err: err}
			}
		}
		res.Components = append(res.Components, c)
	}
	for _, v := range ps.Properties {
		if _, err := p.setPropertyTx(context.WithValue(ctx, deferredHealthKey{}, deferred), tx, actorID, "system", sys.ID, v.Name, "", v.Value, sc.SystemRead, sc.ownRow(sys.ID, sc.SystemUpdate)); err != nil {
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
// do. Health is recomputed once, after the last request, and the batch is
// retried whole on a deadlock abort, as CreatePlan is.
func (p *PG) BatchCreatePlannedSystems(ctx context.Context, actorID string, systems []PlannedSystem, sc PlanScopes, validateOnly bool) ([]PlannedSystemResult, error) {
	return retryDeadlock(ctx, func() ([]PlannedSystemResult, error) {
		deferred := newHealthDeferral()
		locked := false
		return batchCreate(ctx, p, "systems", systems, validateOnly, func(ctx context.Context, tx pgx.Tx, ps PlannedSystem) (PlannedSystemResult, error) {
			if !locked {
				if err := lockOuterSystems(ctx, tx, plannedSpecs(systems, sc), sc.SystemRead); err != nil {
					return PlannedSystemResult{}, err
				}
				locked = true
			}
			return p.createPlannedSystemTx(ctx, tx, actorID, ps, sc, deferred)
		}, func(ctx context.Context, tx pgx.Tx) error {
			if err := deferred.flush(ctx, p, tx); err != nil {
				return fmt.Errorf("storage: batch create systems health: %w", err)
			}
			return nil
		})
	})
}

// plannedSpecs is the planned systems' specs as their rows will write them, for
// lockOuterSystems: a create inside a system takes system:update on it.
func plannedSpecs(systems []PlannedSystem, sc PlanScopes) []SystemSpec {
	specs := make([]SystemSpec, len(systems))
	for i, ps := range systems {
		specs[i] = ps.System
		specs[i].MemberOfWrite = sc.SystemUpdate
	}
	return specs
}

// createPlannedComponentTx creates one planned component, its endpoints and
// its declared values.
func (p *PG) createPlannedComponentTx(ctx context.Context, tx pgx.Tx, actorID string, pc PlannedComponent, sc PlanScopes, deferred *healthDeferral) (*Component, error) {
	// The match and the system it joins reach rows the plan did not make, so
	// both keep the caller's own update scopes.
	pc.Component.Match = MatchUse{ComponentUpdate: sc.ComponentUpdate, SystemUpdate: sc.SystemUpdate}
	ctx = placeRightsGiven(ctx, sc.ComponentRead, sc.ComponentCreate, sc.LocationRead, sc.SystemRead, sc.SystemUpdate)
	joins := &newJoins{}
	c, err := p.createComponentTx(ctx, tx, actorID, pc.Component, sc.ComponentRead, sc.ComponentCreate, sc.LocationRead, sc.SystemRead, sc.SystemUpdate, joins)
	if err == nil {
		_, err = joins.refuseGains(ctx, tx)
	}
	if err != nil {
		return nil, &PlanError{Stage: "component", Slot: pc.Slot, Err: err}
	}
	for _, e := range pc.Endpoints {
		id := c.ID
		e = sc.endpoint(e)
		e.Component = &id
		if _, err := p.createEndpointTx(ctx, tx, actorID, e, sc.EndpointCreate); err != nil {
			return nil, &PlanError{Stage: "endpoint", Slot: pc.Slot, Err: err}
		}
	}
	for _, v := range pc.Properties {
		if _, err := p.setPropertyTx(context.WithValue(context.WithValue(ctx, deferredHealthKey{}, deferred), plannedKey{}, true), tx, actorID, "component", c.ID, v.Name, "", v.Value, sc.ComponentRead, sc.ownRow(c.ID, sc.ComponentUpdate)); err != nil {
			return nil, &PlanError{Stage: "property", Slot: pc.Slot, Ref: v.Name, Err: err}
		}
	}
	// What the properties wrote down to look again is looked at once they commit.
	if len(pc.Properties) > 0 {
		p.afterCommit(ctx, tx, p.settleRecordValues, false)
	}
	return c, nil
}
