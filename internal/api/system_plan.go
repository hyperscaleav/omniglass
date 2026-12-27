package api

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/danielgtaylor/huma/v2"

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

// planScopes are the caller's scopes for every write a plan can make.
func planScopes(ctx context.Context, a *authenticator) storage.PlanScopes {
	use := a.secretBind(ctx)
	return storage.PlanScopes{
		LocationCreate: a.scopeFor(ctx, "location", "create"), LocationRead: a.scopeFor(ctx, "location", "read"),
		SystemCreate: a.scopeFor(ctx, "system", "create"), SystemRead: a.scopeFor(ctx, "system", "read"),
		SystemUpdate:    a.scopeFor(ctx, "system", "update"),
		ComponentCreate: a.scopeFor(ctx, "component", "create"), ComponentRead: a.scopeFor(ctx, "component", "read"),
		ComponentUpdate: a.scopeFor(ctx, "component", "update"),
		EndpointCreate:  a.scopeFor(ctx, "endpoint", "create"), SecretRead: use.Read, SecretBind: use.Bind,
		CanAdmin:         use.CanAdmin,
		SimulationUpdate: a.scopeFor(ctx, "simulation", "update"),
	}
}

// requireAlso refuses a call missing a permission a piece it creates needs,
// naming it, before anything is read: the gate stamps one permission per
// route, and the rest are this route's own (403).
func requireAlso(ctx context.Context, a *authenticator, what string, needs [][2]string) error {
	for _, n := range needs {
		if !a.allows(ctx, n[0], n[1]) {
			return huma.Error403Forbidden(fmt.Sprintf("%s also needs %s:%s", what, n[0], n[1]))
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

func containsNeed(needs [][2]string, res, action string) bool {
	for _, n := range needs {
		if n[0] == res && n[1] == action {
			return true
		}
	}
	return false
}
