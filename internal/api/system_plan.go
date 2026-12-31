package api

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/template"
)

// The planned system create's shared pieces (#827, ADR-0827, ADR-3287): the
// caller's scopes for every write a plan makes, the extra permissions a route
// asks before anything is read, and the mapping of a planned-create refusal.
// POST /systems and its batch use them when given slots
// (system_slots_create.go): every piece (a system, a component, its endpoint,
// a declared value, a slot assignment) is the ordinary create in the caller's
// own scope, with its own audit row, in one transaction. A refused piece is
// mapped as its own route maps it, and nothing lands.

// planScopes are the caller's scopes for every write a plan can make: the
// rights of storage's one list (storage.PlanNeeds reads the same), each over
// where the caller holds it.
func planScopes(ctx context.Context, a *authenticator) storage.PlanScopes {
	return storage.NewPlanScopes(func(resource, action string, tier ...string) scope.Set {
		return a.scopeFor(ctx, resource, action, tier...)
	})
}

// slotsCreateIs names a create given slots where a refusal says what it takes.
const slotsCreateIs = "creating a system with components for its slots"

// planReachRefusal is the 403 for a right the caller holds that does not reach
// what the create makes (#3306): it names the right and what to do next. It
// speaks of rows that do not exist yet, so it tells of none that do.
func planReachRefusal(what string, r storage.PlanRight) error {
	over := "each component"
	if r.Resource == "system" {
		over = "the system"
	}
	return huma.Error403Forbidden(fmt.Sprintf("%s also needs %s over %s it creates, and your %s grants do not reach that far. Pick a location those grants cover, or ask for a wider one.", what, r, over, r))
}

// planOwnRowsText is what a create given slots does not need, and when it does
// (#4147), for a route's description.
const planOwnRowsText = "Filling the slots of the system it makes needs no update permission, except that making the connections the standard declares needs component:update and command:issue on both ends. A product whose driver matches records to components and systems also needs component:update and system:update over the location and everything below it, or the whole fleet with no location (403)."

// planNeedsText lists the permissions a create given slots needs beyond
// system:create, for a route's description, so it cannot fall behind the list.
func planNeedsText() string {
	var names []string
	for _, r := range storage.PlanNeeds(false) {
		if n := r.String(); n != "system:create" {
			names = append(names, n)
		}
	}
	last := len(names) - 1
	return strings.Join(names[:last], ", ") + " and " + names[last]
}

// requireAlso refuses a call missing a permission a piece it creates needs,
// naming it, before anything is read: the gate stamps one permission per
// route, and the rest are this route's own (403).
func requireAlso(ctx context.Context, a *authenticator, what string, needs []storage.PlanRight) error {
	for _, n := range needs {
		if !a.allows(ctx, n.Resource, n.Action) {
			return huma.Error403Forbidden(fmt.Sprintf("%s also needs %s", what, n))
		}
	}
	return nil
}

// mapPlanErr maps a planning or a planned-create failure: a request the
// standard's slots cannot satisfy is a 422 naming why, and a refused piece
// what its own route answers.
func mapPlanErr(err error) error {
	if errors.Is(err, template.ErrInvalid) {
		return huma.Error422UnprocessableEntity(strings.TrimPrefix(err.Error(), template.ErrInvalid.Error()+": "))
	}
	var pe *storage.PlanError
	if !errors.As(err, &pe) {
		return huma.Error500InternalServerError("create the system")
	}
	// A right that does not reach is named. One over a read is not: it answers
	// the 404 the slot assignment answers, through its stage below.
	var reach *storage.PlanReachError
	if errors.As(pe.Err, &reach) && reach.Right.Action != "read" {
		return planReachRefusal(slotsCreateIs, reach.Right)
	}
	switch pe.Stage {
	case "location":
		return mapLocationErr(pe.Err)
	case "component":
		return mapComponentErr(pe.Err)
	case "endpoint":
		return mapEndpointErr(pe.Err)
	case "slot":
		return mapSlotErr(pe.Err)
	case "property":
		return mapComponentPropertyErr(pe.Err)
	case "system-property":
		return mapSystemPropertyErr(pe.Err)
	}
	return mapSystemErr(pe.Err)
}

type createdComponentBody struct {
	Component   string `json:"component" doc:"The component's name"`
	ComponentID string `json:"component_id" doc:"The component's id, the stable address a link to it uses"`
	Slot        string `json:"slot,omitempty" doc:"The slot it fills in its system"`
	Product     string `json:"product" doc:"Its product"`
	Attached    bool   `json:"attached" doc:"Whether its endpoint attached from the inputs given; false lists it as still to attach"`
}

type slotChoiceBody struct {
	Product string              `json:"product" minLength:"1" doc:"The product that fills the slot: one of its pinned products when it pins any, else a product of a type it accepts"`
	Attach  []map[string]string `json:"attach,omitempty" doc:"Driver inputs per component of the slot, in order; an object with an address (host) attaches that component, the rest land unattached"`
}
