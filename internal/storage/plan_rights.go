package storage

import (
	"context"
	"errors"
	"fmt"

	"github.com/hyperscaleav/omniglass/internal/scope"
)

// The rights a planned system create takes (#3306): one list, read by the
// check before the write and by the write. The write runs under the
// PlanScopes that NewPlanScopes fills from this list and from nothing else,
// so a right missing here is an empty scope, which the write refuses: the
// check cannot fall behind the write without a create failing.

// PlanRight is one permission a planned create takes, and what it must reach.
type PlanRight struct {
	Resource string
	Action   string
	over     planRightOver
	set      func(*PlanScopes) *scope.Set
}

// String is the permission as an operator writes it.
func (r PlanRight) String() string { return r.Resource + ":" + r.Action }

// planRightOver is what a right must reach for the create to land.
type planRightOver int

const (
	// overNamed is a right over something the request names (a location, a
	// secret, a simulated address): asked only of a request that names one,
	// and never refused for being absent, since the answer is about the thing
	// named.
	overNamed planRightOver = iota
	// overSystem is a right over the system being created.
	overSystem
	// overComponent is a right over each component being created.
	overComponent
	// overAttached is a right over each component created with an endpoint.
	overAttached
)

var planRights = []PlanRight{
	{"system", "create", overSystem, func(s *PlanScopes) *scope.Set { return &s.SystemCreate }},
	{"system", "read", overSystem, func(s *PlanScopes) *scope.Set { return &s.SystemRead }},
	{"system", "update", overSystem, func(s *PlanScopes) *scope.Set { return &s.SystemUpdate }},
	{"component", "create", overComponent, func(s *PlanScopes) *scope.Set { return &s.ComponentCreate }},
	{"component", "read", overComponent, func(s *PlanScopes) *scope.Set { return &s.ComponentRead }},
	{"component", "update", overComponent, func(s *PlanScopes) *scope.Set { return &s.ComponentUpdate }},
	{"endpoint", "create", overAttached, func(s *PlanScopes) *scope.Set { return &s.EndpointCreate }},
	{"location", "create", overNamed, func(s *PlanScopes) *scope.Set { return &s.LocationCreate }},
	{"location", "read", overNamed, func(s *PlanScopes) *scope.Set { return &s.LocationRead }},
	{"secret", "read", overNamed, func(s *PlanScopes) *scope.Set { return &s.SecretRead }},
	{"secret", "bind", overNamed, func(s *PlanScopes) *scope.Set { return &s.SecretBind }},
	{"simulation", "update", overNamed, func(s *PlanScopes) *scope.Set { return &s.SimulationUpdate }},
}

// PlanNeeds are the permissions a create of a system with components must
// hold, whatever it names: those over the system and its components, and with
// attaches those over the components that attach.
func PlanNeeds(attaches bool) []PlanRight {
	var out []PlanRight
	for _, r := range planRights {
		if r.over == overSystem || r.over == overComponent || (attaches && r.over == overAttached) {
			out = append(out, r)
		}
	}
	return out
}

// NewPlanScopes is a caller's scopes for every write a plan can make, each
// right of the list resolved by scopeFor. secretAdmin is the bind admin tier.
func NewPlanScopes(scopeFor func(resource, action string) scope.Set, secretAdmin bool) PlanScopes {
	sc := PlanScopes{CanAdmin: secretAdmin}
	for _, r := range planRights {
		*r.set(&sc) = scopeFor(r.Resource, r.Action)
	}
	return sc
}

// PlanReachError refuses a planned create because a right the caller holds
// does not reach what it would create. It names the right alone: the row does
// not exist yet, and its place was resolved in the caller's own read scope.
type PlanReachError struct{ Right PlanRight }

func (e *PlanReachError) Error() string {
	return fmt.Sprintf("storage: %s does not reach what this create makes", e.Right)
}

// Unwrap is what the write's own slot assignment answers: not found for a row
// outside the read scope, forbidden for one outside any other.
func (e *PlanReachError) Unwrap() error {
	switch {
	case e.Right.Resource == "system" && e.Right.Action == "read":
		return ErrSystemNotFound
	case e.Right.Resource == "system":
		return ErrSystemForbidden
	case e.Right.Action == "read":
		return ErrComponentNotFound
	}
	return ErrComponentForbidden
}

// CheckPlanReach refuses, before any write, planned systems a right of sc does
// not reach (#3306): the scope half of the check a create given slots makes
// first, over the same list and the same scopes as the write. A refused system
// is a BatchError at its position wrapping a PlanError. It reads only, and
// decides nothing but reach: a system it cannot place (a parent or a location
// that is unknown, or hidden from the caller) is left to the write, so that
// answer stays the write's own and tells nothing more.
func (p *PG) CheckPlanReach(ctx context.Context, systems []PlannedSystem, sc PlanScopes) error {
	if sc.reachEverything() {
		return nil
	}
	made := map[string]planPlace{}
	places := map[[2]string]planPlace{}
	judged := map[string]error{}
	for i, ps := range systems {
		if ps.System.Name != "" && ValidateName("system", ps.System.Name) != nil {
			continue // the write refuses the name before it looks at any place
		}
		place, err := p.planPlaceOf(ctx, ps.System, sc, made, places)
		if err != nil {
			return &BatchError{Index: i, Err: &PlanError{Stage: "system", Err: err}}
		}
		if name := ps.System.Name; name != "" {
			if _, twice := made[name]; twice {
				made[name] = planPlace{} // two of one name: the write judges what names it
			} else {
				made[name] = place
			}
		}
		if !place.known || len(ps.Components) == 0 {
			continue
		}
		attaches := false
		for _, pc := range ps.Components {
			attaches = attaches || len(pc.Endpoints) > 0
		}
		// Many rows of a batch land in one place, and the answer is the place's.
		key := fmt.Sprint(place, attaches)
		refusal, done := judged[key]
		if !done {
			if refusal, err = p.planRefusal(ctx, place, attaches, sc); err != nil {
				return err
			}
			judged[key] = refusal
		}
		if refusal == nil {
			refusal = p.planSecretRefusal(ctx, ps, sc)
		}
		if refusal != nil {
			return &BatchError{Index: i, Err: refusal}
		}
	}
	return nil
}

// reachEverything reports whether no right over what is created, nor over a
// secret it names, is bounded, so there is nothing to check.
func (sc PlanScopes) reachEverything() bool {
	for _, r := range PlanNeeds(true) {
		if !r.set(&sc).All {
			return false
		}
	}
	return sc.SecretBind.All
}

// planPlace is where a planned system would land: the nearest parent that
// exists already, the locations that place it (its own and those of parents
// the same plan creates), and its own location, which its components share.
// known is false when it cannot be told before the write.
type planPlace struct {
	known     bool
	parentID  string
	locations []string
	own       string
}

// planPlaceOf places one planned system. The only errors are refusals of the
// caller's system:create; made holds the systems placed before it, by name.
func (p *PG) planPlaceOf(ctx context.Context, spec SystemSpec, sc PlanScopes, made map[string]planPlace, places map[[2]string]planPlace) (planPlace, error) {
	key := [2]string{"", ""}
	if spec.ParentName != nil {
		key[0] = "/" + *spec.ParentName
	}
	if spec.LocationName != nil {
		key[1] = "/" + *spec.LocationName
	}
	if at, ok := places[key]; ok {
		return at, nil
	}
	parent, loc, err := resolveSystemPlace(ctx, p.pool, spec, sc.SystemRead, sc.SystemCreate, sc.LocationRead)
	switch {
	case errors.Is(err, ErrSystemForbidden):
		return planPlace{}, err
	case errors.Is(err, ErrParentSystemNotFound):
		// An earlier system of the plan may be the parent.
		up := made[*spec.ParentName]
		if !up.known {
			return planPlace{}, nil
		}
		at := planPlace{known: true, parentID: up.parentID, locations: up.locations}
		if spec.LocationName != nil {
			own, err := resolvePlacementRef(ctx, p.pool, locationConfig, *spec.LocationName, sc.LocationRead)
			if err != nil {
				return planPlace{}, nil // the write says why
			}
			at.own = own.ID
			at.locations = append([]string{own.ID}, up.locations...)
		}
		return at, nil
	case err != nil:
		return planPlace{}, nil // the write says why
	}
	at := planPlace{known: true}
	if parent != nil {
		at.parentID = parent.ID
	}
	if loc != nil {
		at.own, at.locations = loc.ID, []string{loc.ID}
	}
	places[key] = at
	return at, nil
}

// planRefusal is the first right that does not reach a system landing at
// place or the components created with it, nil when all do. The refusal and a
// failed read are told apart: the second is the error.
func (p *PG) planRefusal(ctx context.Context, place planPlace, attaches bool, sc PlanScopes) (refusal, err error) {
	for _, r := range PlanNeeds(attaches) {
		if r.Resource == "system" && r.Action == "create" {
			continue // judged on the parent or the location, by resolveSystemPlace
		}
		set := *r.set(&sc)
		reaches := p.reachesNewComponent
		if r.over == overSystem {
			reaches = p.reachesNewSystem
		}
		ok, err := reaches(ctx, place, set)
		if err != nil {
			return nil, err
		}
		if !ok {
			return &PlanError{Stage: "slot", Err: &PlanReachError{Right: r}}, nil
		}
	}
	return nil, nil
}

// reachesNewSystem reports whether set would hold a system created at place,
// as inScopeTree judges the row once it exists: through its parent, or
// through a location that places it.
func (p *PG) reachesNewSystem(ctx context.Context, place planPlace, set scope.Set) (bool, error) {
	if set.All {
		return true, nil
	}
	for _, l := range place.locations {
		if ok, err := placeAdmits(ctx, p.pool, l, set); ok || err != nil {
			return ok, err
		}
	}
	if place.parentID == "" {
		return false, nil
	}
	// The new system sits strictly under the parent, so an excluded root that
	// is the parent admits it, and a self root never does.
	return inScopeTree(ctx, p.pool, systemTable, place.parentID, scope.Set{IDs: set.IDs, LocationIDs: set.LocationIDs, Resource: set.Resource})
}

// reachesNewComponent is reachesNewSystem for a component created for a slot:
// it has no parent, so only a location places it.
func (p *PG) reachesNewComponent(ctx context.Context, place planPlace, set scope.Set) (bool, error) {
	if set.All {
		return true, nil
	}
	if place.own == "" {
		return false, nil
	}
	return placeAdmits(ctx, p.pool, place.own, set)
}

// planSecretRefusal is the refusal of a secret an attach names that the caller
// may see but not bind, as the attach itself judges it. Any other fault of the
// attach is left to the write.
func (p *PG) planSecretRefusal(ctx context.Context, ps PlannedSystem, sc PlanScopes) error {
	if sc.SecretBind.All {
		return nil
	}
	for _, pc := range ps.Components {
		for _, e := range pc.Endpoints {
			if e.Driver == nil {
				continue
			}
			if _, err := p.resolveAttach(ctx, p.pool, sc.endpoint(e)); errors.Is(err, ErrSecretForbidden) {
				return &PlanError{Stage: "endpoint", Slot: pc.Slot, Err: err}
			}
		}
	}
	return nil
}

// endpoint is a planned endpoint under the caller's scopes.
func (sc PlanScopes) endpoint(e EndpointSpec) EndpointSpec {
	e.SecretRead, e.SecretBind, e.CanAdmin = sc.SecretRead, sc.SecretBind, sc.CanAdmin
	e.ComponentRead, e.SimulationUpdate = sc.ComponentRead, sc.SimulationUpdate
	return e
}
