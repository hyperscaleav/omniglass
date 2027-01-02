package storage

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/jackc/pgx/v5"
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
	// ownRows is what the right must reach in a plan that does not cover its
	// own rows (PlanScopes.CoversOwnRows), where that differs from over.
	ownRows planRightOver
	set     func(*PlanScopes) *scope.Set
	tier    string // the tier the action is held at, empty for the plain one
}

// String is the permission as an operator writes it.
func (r PlanRight) String() string {
	if r.tier != "" {
		return r.Resource + ":" + r.Action + ":" + r.tier
	}
	return r.Resource + ":" + r.Action
}

// planRightOver is what a right must reach for the create to land.
type planRightOver int

const (
	// overNamed is a right over something outside the create that it names or
	// reaches (a location, a secret, a simulated address, the components and
	// systems a service's matching lines can link): asked only of a request
	// that reaches one, by the piece of the write that does, and never refused
	// for being absent, since the answer is about the thing itself.
	//
	// The two update rights are here (#4147). The rows a create makes are its
	// own, so filling their slots and setting the values they start with asks
	// no update (PlanScopes.ownRow). A row that was there already does.
	overNamed planRightOver = iota
	// overSystem is a right over the system being created.
	overSystem
	// overComponent is a right over each component being created.
	overComponent
	// overAttached is a right over each component created with an endpoint.
	overAttached
)

var planRights = []PlanRight{
	{Resource: "system", Action: "create", over: overSystem, set: func(s *PlanScopes) *scope.Set { return &s.SystemCreate }},
	{Resource: "system", Action: "read", over: overSystem, set: func(s *PlanScopes) *scope.Set { return &s.SystemRead }},
	{Resource: "system", Action: "update", ownRows: overSystem, set: func(s *PlanScopes) *scope.Set { return &s.SystemUpdate }},
	{Resource: "component", Action: "create", over: overComponent, set: func(s *PlanScopes) *scope.Set { return &s.ComponentCreate }},
	{Resource: "component", Action: "read", over: overComponent, set: func(s *PlanScopes) *scope.Set { return &s.ComponentRead }},
	{Resource: "component", Action: "update", ownRows: overComponent, set: func(s *PlanScopes) *scope.Set { return &s.ComponentUpdate }},
	{Resource: "endpoint", Action: "create", over: overAttached, set: func(s *PlanScopes) *scope.Set { return &s.EndpointCreate }},
	{Resource: "command", Action: "issue", set: func(s *PlanScopes) *scope.Set { return &s.ComponentCommand }},
	{Resource: "location", Action: "create", set: func(s *PlanScopes) *scope.Set { return &s.LocationCreate }},
	{Resource: "location", Action: "read", set: func(s *PlanScopes) *scope.Set { return &s.LocationRead }},
	{Resource: "secret", Action: "read", set: func(s *PlanScopes) *scope.Set { return &s.SecretRead }},
	{Resource: "secret", Action: "bind", set: func(s *PlanScopes) *scope.Set { return &s.SecretBind }},
	{Resource: "secret", Action: "bind", tier: "admin", set: func(s *PlanScopes) *scope.Set { return &s.SecretAdmin }},
	{Resource: "simulation", Action: "update", set: func(s *PlanScopes) *scope.Set { return &s.SimulationUpdate }},
	{Resource: "outpost", Action: "read", set: func(s *PlanScopes) *scope.Set { return &s.OutpostRead }},
}

// PlanNeeds are the permissions a create of a system with components must
// hold, whatever it names: those over the system and its components, and with
// attaches those over the components that attach.
func PlanNeeds(attaches bool) []PlanRight {
	return PlanScopes{CoversOwnRows: true}.Needs(attaches)
}

// Needs is PlanNeeds for a plan under sc: scopes that do not cover the plan's
// own rows need both updates over them too.
func (sc PlanScopes) Needs(attaches bool) []PlanRight {
	var out []PlanRight
	for _, r := range planRights {
		if !sc.CoversOwnRows && r.ownRows != overNamed {
			r.over = r.ownRows
		}
		if r.over == overSystem || r.over == overComponent || (attaches && r.over == overAttached) {
			out = append(out, r)
		}
	}
	return out
}

// NewPlanScopes is a caller's scopes for every write a plan can make, each
// right of the list resolved by scopeFor, with the tier it is held at when it has
// one.
// The plan covers its own rows (#4147): PlanNeeds asks no update over them.
func NewPlanScopes(scopeFor func(resource, action string, tier ...string) scope.Set) PlanScopes {
	sc := PlanScopes{CoversOwnRows: true}
	for _, r := range planRights {
		var tier []string
		if r.tier != "" {
			tier = []string{r.tier}
		}
		*r.set(&sc) = scopeFor(r.Resource, r.Action, tier...)
	}
	return sc
}

// NewSimPlanScopes is NewPlanScopes for a simulated system, which takes both
// updates over the system and the components it makes.
func NewSimPlanScopes(scopeFor func(resource, action string, tier ...string) scope.Set) PlanScopes {
	sc := NewPlanScopes(scopeFor)
	sc.CoversOwnRows = false
	return sc
}

// ownRow is the update scope the write uses over a row this same plan made: that
// one row, and nothing under it or beside it (#4147). It is held itself when the
// scopes do not cover the plan's own rows. Never pass it the id of a row that
// was there before the plan.
func (sc PlanScopes) ownRow(id string, held scope.Set) scope.Set {
	if !sc.CoversOwnRows || held.All {
		return held
	}
	return scope.Set{SelfIDs: []string{id}}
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
// is a BatchError at its position wrapping a PlanError, and the first one in
// order is the one refused. It reads only, and decides nothing but reach: a
// system it cannot place (a parent or a location that is unknown, or hidden
// from the caller) is left to the write, so that answer stays the write's own
// and tells nothing more.
//
// Every place is resolved first and each right asked once over all of them, so
// the statements follow the rights and not the rows of a batch.
func (p *PG) CheckPlanReach(ctx context.Context, systems []PlannedSystem, sc PlanScopes) error {
	if sc.reachEverything() {
		return nil
	}
	places, err := p.planPlaces(ctx, systems, sc)
	if err != nil {
		return err
	}
	reach, err := p.planReach(ctx, places, sc)
	if err != nil {
		return err
	}
	secrets, err := p.planSecrets(ctx, systems, places, sc)
	if err != nil {
		return err
	}
	for i, ps := range systems {
		place := places[i]
		if place.refused != nil {
			return &BatchError{Index: i, Err: &PlanError{Stage: "system", Err: place.refused}}
		}
		if !place.known || len(ps.Components) == 0 {
			continue
		}
		attaches := slices.ContainsFunc(ps.Components, func(pc PlannedComponent) bool { return len(pc.Endpoints) > 0 })
		refusal := reach.refusal(place, attaches)
		if refusal == nil {
			refusal = secrets.refusal(ctx, ps, place.own)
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
	for _, r := range sc.Needs(true) {
		if !r.set(&sc).All {
			return false
		}
	}
	return sc.SecretBind.All
}

// planPlace is where a planned system would land.
type planPlace struct {
	known    bool   // false when only the write can tell where it lands
	location string // where it sits: its own location, or that of the system it is made inside
	own      string // its own location, which its components share, if any
	refused  error  // set when the caller may not create a system there
}

// planPlaces works out where each planned system would land, in order. It gives
// the answer resolveSystemPlace gives for one system, for all of them at once.
// It says nothing about a system or a location the caller may not read.
func (p *PG) planPlaces(ctx context.Context, systems []PlannedSystem, sc PlanScopes) ([]planPlace, error) {
	var outerRefs, locationRefs []string
	for _, ps := range systems {
		if ps.System.MemberOf != nil {
			outerRefs = append(outerRefs, *ps.System.MemberOf)
		}
		if ps.System.LocationName != nil {
			locationRefs = append(locationRefs, *ps.System.LocationName)
		}
	}
	outers, err := p.planOuters(ctx, outerRefs, sc)
	if err != nil {
		return nil, err
	}
	found, err := refIDsMany(ctx, p.pool, locationTable, locationRefs)
	if err != nil {
		return nil, err
	}
	candidates := allRefIDs(found)
	readable, err := inScopeTreeMany(ctx, p.pool, locationTable, candidates, sc.LocationRead)
	if err != nil {
		return nil, err
	}
	// placeAdmits, for every location at once: those named, and those of the
	// systems others are made inside.
	places := candidates
	for _, o := range outers {
		if o.location != "" {
			places = append(places, o.location)
		}
	}
	admitted, err := inScopeTreeMany(ctx, p.pool, locationTable, places, planPlacesOf(sc.SystemCreate))
	if err != nil {
		return nil, err
	}

	// A system an earlier row makes is not there to look up, so the two rights
	// over it are judged on where it will be.
	var readsAt, writesAt map[string]bool
	if len(outerRefs) > 0 {
		if readsAt, err = inScopeTreeMany(ctx, p.pool, locationTable, places, planPlacesOf(sc.SystemRead)); err != nil {
			return nil, err
		}
		if writesAt, err = inScopeTreeMany(ctx, p.pool, locationTable, places, planPlacesOf(sc.SystemUpdate)); err != nil {
			return nil, err
		}
	}

	out := make([]planPlace, len(systems))
	made := map[string][]planPlace{} // the systems placed so far, by the name each was given
	minted := false                  // whether an earlier system's name is the platform's to choose
	for i, ps := range systems {
		spec := ps.System
		if spec.Name != "" && ValidateName("system", spec.Name) != nil {
			continue // the write refuses the name before it looks at any place
		}
		at := planPlace{known: true}
		// Where it sits with no location of its own, and whether the system it
		// goes inside was asked about.
		inherited := ""
		if !rootPlaceable(sc.SystemCreate, spec.LocationName != nil || spec.MemberOf != nil) {
			at = planPlace{refused: ErrSystemRootForbidden}
		} else if spec.MemberOf != nil {
			outer := outers[*spec.MemberOf]
			ups := made[*spec.MemberOf]
			switch {
			case outer.absent:
				// An earlier system of the plan may be the one. The write takes
				// the one it may update, among those it may read.
				known, readable := len(ups) > 0, false
				var writable []planPlace
				for _, up := range ups {
					known = known && up.known
					readable = readable || sc.SystemRead.All || readsAt[up.location]
					if sc.SystemUpdate.All || writesAt[up.location] {
						writable = append(writable, up)
					}
				}
				switch {
				case !known, !readable:
					at.known = false
				case len(writable) == 0:
					at = planPlace{refused: ErrOuterSystemForbidden}
				case len(writable) > 1:
					at.known = false // two of one name: the write says which
				default:
					inherited = writable[0].location
				}
			case len(ups) > 0, minted && outer.refused != nil:
				// The write will find the earlier system by this name too, and
				// which it takes, or that it can take neither, is its answer.
				at.known = false
			case outer.refused != nil:
				at = planPlace{refused: outer.refused}
			case outer.id == "":
				at.known = false // the write says why
			default:
				inherited = outer.location
			}
		}
		if at.known && at.refused == nil {
			at.location = inherited
			if spec.LocationName != nil {
				ids := inScopeOnly(found[*spec.LocationName], readable)
				if len(ids) != 1 {
					at = planPlace{} // the write says why
				} else {
					at.own, at.location = ids[0], ids[0]
				}
			}
		}
		if at.known && at.refused == nil && !sc.SystemCreate.All {
			if at.location == "" {
				at = planPlace{refused: ErrSystemRootForbidden}
			} else if !admitted[at.location] {
				at = planPlace{refused: ErrSystemRootForbidden}
			}
		}
		out[i] = at
		if spec.Name == "" {
			minted = true
		} else {
			made[spec.Name] = append(made[spec.Name], at)
		}
	}
	return out, nil
}

// planPlacesOf turns the scope of a right on systems or components into the
// scope of the locations it covers, so one query can ask which locations it
// reaches. placeAdmits asks the same of a single location.
func planPlacesOf(set scope.Set) scope.Set {
	if set.All {
		return set
	}
	return scope.Set{IDs: set.LocationIDs}
}

// planOuter is what the caller gets for the system another is made inside. At
// most one of id, refused and absent is set. With none set, only the write can
// say what is wrong.
type planOuter struct {
	id       string // the system, which the caller may put one inside
	location string // its location, which a system made in it takes
	refused  error  // the caller may read it but not put one inside it
	absent   bool   // no such system, or one the caller may not read
}

// planOuters looks up many outer systems at once. For each it gives the answer
// that resolveSystemPlace gives for one.
func (p *PG) planOuters(ctx context.Context, refs []string, sc PlanScopes) (map[string]planOuter, error) {
	found, err := refIDsMany(ctx, p.pool, systemTable, refs)
	if err != nil {
		return nil, err
	}
	candidates := allRefIDs(found)
	writable, err := inScopeTreeMany(ctx, p.pool, systemTable, candidates, sc.SystemUpdate)
	if err != nil {
		return nil, err
	}
	readable, err := inScopeTreeMany(ctx, p.pool, systemTable, candidates, sc.SystemRead)
	if err != nil {
		return nil, err
	}
	platform := ""
	if len(candidates) > 0 {
		id, err := platformSystemID(ctx, p.pool)
		if err != nil {
			return nil, err
		}
		if id != nil {
			platform = *id
		}
	}
	located := map[string]string{}
	rows, err := p.pool.Query(ctx, `select id::text, location_id::text from system where id = any($1::uuid[]) and location_id is not null`, candidates)
	if err != nil {
		return nil, fmt.Errorf("storage: read where the outer systems are: %w", err)
	}
	var sysID, locID string
	if _, err := pgx.ForEachRow(rows, []any{&sysID, &locID}, func() error {
		located[sysID] = locID
		return nil
	}); err != nil {
		return nil, fmt.Errorf("storage: read where the outer systems are: %w", err)
	}
	out := map[string]planOuter{}
	for _, ref := range refs {
		switch ids := inScopeOnly(found[ref], writable); {
		case len(ids) == 1 && ids[0] != platform:
			out[ref] = planOuter{id: ids[0], location: located[ids[0]]}
		case len(ids) > 0:
			out[ref] = planOuter{} // ambiguous, or the platform system
		case len(inScopeOnly(found[ref], readable)) > 0:
			out[ref] = planOuter{refused: ErrOuterSystemForbidden}
		default:
			out[ref] = planOuter{absent: true}
		}
	}
	return out, nil
}

// inScopeOnly keeps the ids that the in set marks as reachable.
func inScopeOnly(ids []string, in map[string]bool) []string {
	var out []string
	for _, id := range ids {
		if in[id] {
			out = append(out, id)
		}
	}
	return out
}

// planReaches holds one planReached for each right a planned create needs.
type planReaches []planReached

// planReached is how far one right reaches.
type planReached struct {
	right     PlanRight
	all       bool            // it reaches everything, so the maps are empty
	locations map[string]bool // the locations it reaches
}

// planReach finds how far each right reaches. It asks about all the places in
// one go, so a bigger batch does not run more queries.
func (p *PG) planReach(ctx context.Context, places []planPlace, sc PlanScopes) (planReaches, error) {
	var locations []string
	for _, at := range places {
		if at.known {
			if at.location != "" {
				locations = append(locations, at.location)
			}
		}
	}
	locations = distinctIDs(locations)
	var out planReaches
	for _, r := range sc.Needs(true) {
		if r.Resource == "system" && r.Action == "create" {
			continue // judged on the location, by planPlaces
		}
		set := *r.set(&sc)
		reached := planReached{right: r, all: set.All}
		if !set.All {
			var err error
			if reached.locations, err = inScopeTreeMany(ctx, p.pool, locationTable, locations, planPlacesOf(set)); err != nil {
				return nil, err
			}
		}
		out = append(out, reached)
	}
	return out, nil
}

// refusal names the first right that does not reach the new system or its
// components, and is nil when every right does. A right reaches a new system
// through where it sits, and a component made for a slot through its location.
func (rs planReaches) refusal(place planPlace, attaches bool) error {
	for _, r := range rs {
		var ok bool
		switch {
		case r.all, r.right.over == overAttached && !attaches:
			ok = true
		case r.right.over == overSystem:
			ok = r.locations[place.location]
		default:
			ok = r.locations[place.own]
		}
		if !ok {
			return &PlanError{Stage: "slot", Err: &PlanReachError{Right: r.right}}
		}
	}
	return nil
}

// planSecretCheck finds a secret that a planned endpoint names and the caller
// may see but not bind. It reads each driver once, and all the secrets of the
// batch together. Anything else wrong with an endpoint is left to the write.
type planSecretCheck struct {
	p       *PG
	sc      PlanScopes
	drivers map[string]planDriver
	secrets map[secretAsk]*heldSecret // nil where none applies
	rights  map[string]secretRight    // by the secret's id
}

// planDriver is a driver and its parsed spec, both nil when it cannot be used.
type planDriver struct {
	driver *Driver
	spec   *driver.Spec
}

// planSecrets reads what the check needs for the systems whose place is known.
// The components do not exist yet, so a secret is picked for the location they
// will have, as the write picks it.
func (p *PG) planSecrets(ctx context.Context, systems []PlannedSystem, places []planPlace, sc PlanScopes) (planSecretCheck, error) {
	c := planSecretCheck{p: p, sc: sc, drivers: map[string]planDriver{}, secrets: map[secretAsk]*heldSecret{}}
	if sc.SecretBind.All {
		return c, nil
	}
	var asks []secretAsk
	for i, ps := range systems {
		if !places[i].known {
			continue
		}
		for _, pc := range ps.Components {
			for _, e := range pc.Endpoints {
				d := c.driverOf(ctx, e)
				if d.spec == nil {
					continue
				}
				// Only the references are wanted here; refusal judges the inputs.
				_, _ = checkedInputs(d.driver, d.spec, e.Inputs, func(_ driver.Input, ref string) (string, error) {
					ask := secretAsk{ref, secretPlace{locationID: places[i].own}}
					if _, asked := c.secrets[ask]; !asked {
						c.secrets[ask] = nil
						asks = append(asks, ask)
					}
					return ref, nil
				})
			}
		}
	}
	found, err := p.secretsFor(ctx, p.pool, asks)
	if err != nil {
		return c, err
	}
	for i, s := range found {
		c.secrets[asks[i]] = s
	}
	found = slices.DeleteFunc(found, func(s *heldSecret) bool { return s == nil })
	c.rights, err = p.secretRights(ctx, p.pool, found, SecretUse{Read: sc.SecretRead, Bind: sc.SecretBind, Admin: sc.SecretAdmin})
	return c, err
}

// driverOf is the driver a planned endpoint attaches, read once.
func (c planSecretCheck) driverOf(ctx context.Context, e EndpointSpec) planDriver {
	if e.Driver == nil || e.Transport != "" {
		return planDriver{}
	}
	d, read := c.drivers[*e.Driver]
	if !read {
		if row, err := loadDriverRef(ctx, c.p.pool, *e.Driver); err == nil {
			if spec, err := attachableSpec(row); err == nil {
				d = planDriver{row, spec}
			}
		}
		c.drivers[*e.Driver] = d
	}
	return d
}

// refusal is the error for the first such secret in ps, nil when there is none.
func (c planSecretCheck) refusal(ctx context.Context, ps PlannedSystem, location string) error {
	if c.sc.SecretBind.All {
		return nil
	}
	for _, pc := range ps.Components {
		for _, e := range pc.Endpoints {
			d := c.driverOf(ctx, e)
			if d.spec == nil {
				continue
			}
			_, err := checkedInputs(d.driver, d.spec, e.Inputs, func(in driver.Input, ref string) (string, error) {
				s := c.secrets[secretAsk{ref, secretPlace{locationID: location}}]
				if s == nil {
					return "", pickedSecret(in, nil, secretRight{})
				}
				return s.id, pickedSecret(in, s, c.rights[s.id])
			})
			if errors.Is(err, ErrSecretForbidden) {
				return &PlanError{Stage: "endpoint", Slot: pc.Slot, Err: err}
			}
		}
	}
	return nil
}

// endpoint is a planned endpoint under the caller's scopes.
func (sc PlanScopes) endpoint(e EndpointSpec) EndpointSpec {
	e.SecretRead, e.SecretBind, e.SecretAdmin = sc.SecretRead, sc.SecretBind, sc.SecretAdmin
	e.ComponentRead, e.SimulationUpdate = sc.ComponentRead, sc.SimulationUpdate
	e.Choice = OutpostChoice{Outposts: sc.OutpostRead, Locations: sc.LocationRead, Components: sc.ComponentRead}
	return e
}
