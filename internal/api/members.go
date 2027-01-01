package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// systemMemberBody is one binding of a component to a system. Primary marks the
// membership that answers a question asked without a system in hand; it is a
// default for context-free callers, not a resolution rule.
type systemMemberBody struct {
	System         string `json:"system" doc:"Name of the system, or a dotted address (e.g. boi.17c.$sys.av)"`
	SystemLabel    string `json:"system_label,omitempty" doc:"The system's label; absent when it has none"`
	SystemID       string `json:"system_id,omitempty" doc:"The system's uuid, the address to navigate by: a bare name is unique only within its placement, so a shared component's memberships can name two systems that share a name. Absent where the caller may not read the system (system:read), who sees its name and label alone"`
	Component      string `json:"component" doc:"Name of the component, or a dotted address (e.g. boi.17c.415a.$comp.display-1)"`
	ComponentLabel string `json:"component_label,omitempty" doc:"The component's label; absent when it has none"`
	ComponentID    string `json:"component_id,omitempty" doc:"The component's uuid. Absent where the caller cannot open the component, which is its name and label alone"`
	Primary        *bool  `json:"primary,omitempty" doc:"Whether this membership is the component's default when no system is given. Absent where the caller cannot open the component"`
	SystemCount    int    `json:"system_count,omitempty" doc:"How many systems this component belongs to in total, including any the caller may not read; more than one means it is shared. Absent where the caller cannot open the component"`
	// The component's verdict, not the system's: a system's view polls its
	// members' health here (#940), one request for the system.
	ComponentHealth string `json:"component_health,omitempty" doc:"Absent where the caller cannot open the component. The component's own recorded health (healthy, degraded, or outage), the one its active alarms make; never the system's"`
}

func toSystemMemberBody(m storage.Member) systemMemberBody {
	b := systemMemberBody{System: m.SystemID, SystemLabel: m.SystemLabel, SystemID: m.SystemUUID, Component: m.ComponentID, ComponentLabel: m.ComponentLabel, ComponentID: m.ComponentUUID, SystemCount: m.SystemCount, ComponentHealth: m.ComponentHealth}
	if m.ComponentUUID != "" {
		b.Primary = &m.IsPrimary
	}
	return b
}

func toSystemMemberBodies(ms []storage.Member) []systemMemberBody {
	out := make([]systemMemberBody, 0, len(ms))
	for _, m := range ms {
		out = append(out, toSystemMemberBody(m))
	}
	return out
}

type systemMembersInput struct {
	Name string `path:"name" doc:"Name of the system, or a dotted address (e.g. boi.17c.$sys.av)"`
}

type componentMembershipsInput struct {
	Name string `path:"name" doc:"Name of the component, or a dotted address (e.g. boi.17c.415a.$comp.display-1)"`
}

type systemMemberPathInput struct {
	Name      string `path:"name" doc:"Name of the system, or a dotted address (e.g. boi.17c.$sys.av)"`
	Component string `path:"component" doc:"Name of the component, or a dotted address (e.g. boi.17c.415a.$comp.display-1)"`
}

type listSystemMembersOutput struct {
	Body struct {
		System  string             `json:"system"`
		Members []systemMemberBody `json:"members"`
	}
}

type listComponentMembershipsOutput struct {
	Body struct {
		Component   string             `json:"component"`
		Memberships []systemMemberBody `json:"memberships"`
	}
}

// ErrComponentEndNeedsUpdate is the 403 a membership or slot-assignment write
// returns when the caller holds no component:update at all (#510). Binding a
// component into a system, unbinding it, re-defaulting it and staffing it all
// write onto the component (its primary membership, its label, the system band
// of every cascade it reads), so the write costs a write on both ends: the
// system's system:update and the component's component:update. It names the
// permission, as ErrSystemBindNeedsUpdate does for the create that writes the
// same row from the other end, because a refusal an operator cannot act on sends
// them to an administrator with no ask.
const ErrComponentEndNeedsUpdate = "a membership or a slot assignment writes onto its component as well as its system (the component's primary membership, its label, the system band of its cascade), so it requires component:update as well as system:update. Ask for component:update over the component."

// ErrComponentEndOutOfScope is the 403 for the scope half of the same gate: the
// caller holds component:update, but not over this component. It is reached
// only for a component the caller may read, a member or occupant included
// (one outside its component:read is the 404 a missing name gets, #3040), so
// naming the scope discloses nothing a GET would not.
const ErrComponentEndOutOfScope = "this component is outside the component:update scope your grants resolve to; a membership or a slot assignment writes onto its component as well as its system, so both must be in scope. Ask for a component:update grant covering it."

// requireComponentEndPermission is the permission half of the component end
// (#510): every route that names a component in a membership or an assignment
// enforces component:update beside its system:update gate, and publishes it as
// the route's conditional permission (the condition being the component the
// path always names). The scope half is the gateway's.
func requireComponentEndPermission(ctx context.Context, a *authenticator) error {
	if !a.allows(ctx, "component", "update") {
		return huma.Error403Forbidden(ErrComponentEndNeedsUpdate)
	}
	return nil
}

// registerMemberRoutes wires membership: which components are in a system, which
// systems a component is in, and the writes that bind and unbind. The two reads
// are the same relation from either end, and the component-side one is the answer
// a single pointer could never give, since a shared device is in several systems
// at once.
func registerMemberRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-system-members",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/systems/{name}/members",
		Summary:     "List the components in a system",
		Description: "The components bound into this system, ordered by name. Membership is what a slot attaches to: every component staffing a slot here is a member, and a member may also carry no slot at all (a power conditioner is in the system without filling a declared slot). A service that fills a slot through its link is no member and is not listed here: the system's slots name it. Each member carries its own health, so a system's view can poll its members' health here rather than reading the whole fleet. Every member is listed: one outside the caller's component:read is its name and label alone, with no component_id, health or count. Gated by system:read; an out-of-scope system is a non-disclosing 404.",
	}, "system", "read"), func(ctx context.Context, in *systemMembersInput) (*listSystemMembersOutput, error) {
		ms, err := gw.ListMembers(ctx, in.Name, a.scopeFor(ctx, "system", "read"), a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, mapMemberErr(err)
		}
		out := &listSystemMembersOutput{}
		out.Body.System = in.Name
		out.Body.Members = toSystemMemberBodies(ms)
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-component-memberships",
		Method:      http.MethodGet,
		Path:        "/components/{name}/memberships",
		Summary:     "List the systems a component is in",
		Description: "The systems this component is bound into, ordered by name. A component may belong to several: a rack DSP serving three rooms is a member of all three, and each of them depends on it. Exactly one membership may be marked primary, the default for a question asked without a system in hand. Every system is listed: one outside the caller's system:read is named by its name and label alone, with no system_id. Gated by component:read; an out-of-scope component is a non-disclosing 404.",
	}, "component", "read"), func(ctx context.Context, in *componentMembershipsInput) (*listComponentMembershipsOutput, error) {
		ms, err := gw.ComponentMemberships(ctx, in.Name, a.scopeFor(ctx, "component", "read"), a.scopeFor(ctx, "system", "read"))
		if err != nil {
			return nil, mapMemberErr(err)
		}
		out := &listComponentMembershipsOutput{}
		out.Body.Component = in.Name
		out.Body.Memberships = toSystemMemberBodies(ms)
		return out, nil
	})

	huma.Register(api, a.conditionalGated(a.gated(huma.Operation{
		OperationID:   "add-system-member",
		Extensions:    mcpExposed(),
		Method:        http.MethodPut,
		Path:          "/systems/{name}/members/{component}",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Put a component in a system",
		Description:   "Binds this component into the system. Idempotent. A component's first membership becomes its primary with nobody asking, so a component in exactly one system never has to think about the concept; a later membership does not take that default away. Gated by system:update, and also needs component:update, because the binding writes onto the component (its primary, its label, the system band of its cascade): each end resolves in its own tier's read scope and must be inside its update scope, so an end outside the read scope is a non-disclosing 404 and one readable but not writable a 403. A role on a system reaches the components in it, so a bind that would give you a right over the component that you do not hold now is refused (403).",
	}, "system", "update"), "component", "update"), func(ctx context.Context, in *systemMemberPathInput) (*struct{}, error) {
		if err := requireComponentEndPermission(ctx, a); err != nil {
			return nil, err
		}
		if err := gw.AddMember(ctx, actorID(ctx), in.Name, in.Component,
			a.scopeFor(ctx, "system", "read"), a.scopeFor(ctx, "system", "update"),
			a.scopeFor(ctx, "component", "read"), a.scopeFor(ctx, "component", "update")); err != nil {
			return nil, mapMemberErr(err)
		}
		return nil, nil
	})

	huma.Register(api, a.conditionalGated(a.gated(removes(removalHard, huma.Operation{
		OperationID:   "remove-system-member",
		Method:        http.MethodDelete,
		Path:          "/systems/{name}/members/{component}",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Take a component out of a system",
		Description:   "Unbinds this component from the system. Refused with a 409 while it still fills a slot here, since removing it would leave the system staffed by a non-member: unassign the slot first. A component that was not a member is a 404, and so is a member outside the caller's component:read, answered as a component that does not exist. Gated by system:update, and also needs component:update, because unbinding moves the component's primary and restamps its label; read and update scopes drive the system's 404 versus 403 split, and a readable member outside the component:update scope is a 403. A component with no location of its own sits where its primary system does. An unbind that leaves it in one other system moves it, and is refused (403) if that would give you a right over it that you do not hold now.",
	}), "system", "update"), "component", "update"), func(ctx context.Context, in *systemMemberPathInput) (*struct{}, error) {
		if err := requireComponentEndPermission(ctx, a); err != nil {
			return nil, err
		}
		if err := gw.RemoveMember(ctx, actorID(ctx), in.Name, in.Component,
			a.scopeFor(ctx, "system", "read"), a.scopeFor(ctx, "system", "update"),
			a.scopeFor(ctx, "component", "read"), a.scopeFor(ctx, "component", "update")); err != nil {
			return nil, mapMemberErr(err)
		}
		return nil, nil
	})

	huma.Register(api, a.conditionalGated(a.gated(huma.Operation{
		OperationID:   "set-primary-member",
		Method:        http.MethodPost,
		Path:          "/systems/{name}/members/{component}:setPrimary",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Make this the component's default system",
		Description:   "Moves the component's default to this membership. The default answers questions asked without a system in hand; it does not decide anything that names a system explicitly. A component that was not a member here is a 404, and so is a member outside the caller's component:read, answered as a component that does not exist. Gated by system:update, and also needs component:update, because the default decides which system's band every cascade on the component reads; read and update scopes drive the system's 404 versus 403 split, and a readable member outside the component:update scope is a 403. A component with no location of its own sits where its primary system does, so a new primary moves it. When it is in more than one system, that takes component:update on the components of every one of them (403 otherwise, naming none).",
	}, "system", "update"), "component", "update"), func(ctx context.Context, in *systemMemberPathInput) (*struct{}, error) {
		if err := requireComponentEndPermission(ctx, a); err != nil {
			return nil, err
		}
		if err := gw.SetPrimaryMember(ctx, actorID(ctx), in.Name, in.Component,
			a.scopeFor(ctx, "system", "read"), a.scopeFor(ctx, "system", "update"),
			a.scopeFor(ctx, "component", "read"), a.scopeFor(ctx, "component", "update")); err != nil {
			return nil, mapMemberErr(err)
		}
		return nil, nil
	})
}

type memberSystemBody struct {
	Name  string `json:"name" doc:"Name of the system"`
	Label string `json:"label,omitempty" doc:"The system's label; absent when it has none"`
	ID    string `json:"id,omitempty" doc:"The system's uuid. Absent where the caller may not read it (system:read), who sees its name and label alone"`
	Slot  string `json:"slot,omitempty" doc:"The slot it fills in the outer system; absent when it fills none"`
}

type listMemberSystemsOutput struct {
	Body struct {
		System  string             `json:"system"`
		Members []memberSystemBody `json:"members"`
	}
}

type memberSystemPathInput struct {
	Name   string `path:"name" doc:"Name of the outer system, or a dotted address (e.g. boi.17c.$sys.av)"`
	Member string `path:"member" doc:"Name of the system in it, or a dotted address"`
}

// registerMemberSystemRoutes wires the systems in a system (#4569).
func registerMemberSystemRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-member-systems",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/systems/{name}/member-systems",
		Summary:     "List the systems in a system",
		Description: "The systems that are in this one, ordered by name, each with the slot it fills. One that fills no slot has no slot field and never affects this system's health. One outside the caller's system:read is its name and label alone. Gated by system:read; an out-of-scope system is a non-disclosing 404.",
	}, "system", "read"), func(ctx context.Context, in *systemMembersInput) (*listMemberSystemsOutput, error) {
		ms, err := gw.ListMemberSystems(ctx, in.Name, a.scopeFor(ctx, "system", "read"))
		if err != nil {
			return nil, mapMemberSystemErr(err)
		}
		out := &listMemberSystemsOutput{}
		out.Body.System = in.Name
		out.Body.Members = make([]memberSystemBody, 0, len(ms))
		for _, m := range ms {
			out.Body.Members = append(out.Body.Members, memberSystemBody{Name: m.Name, Label: m.Label, ID: m.ID, Slot: m.Slot})
		}
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID:   "add-member-system",
		Extensions:    mcpExposed(),
		Method:        http.MethodPut,
		Path:          "/systems/{name}/member-systems/{member}",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Put a system in a system, with no slot",
		Description:   "Puts the system member in this one without filling a slot, so it is listed here and never affects this system's health. It keeps its own location, tags, variables and service hours. Idempotent. Gated by system:update on both systems, as filling a slot with a system is: one outside the read scope is a non-disclosing 404, one readable but not writable a 403 that names it. Refused with a 409 when this system is already inside the member.",
	}, "system", "update"), func(ctx context.Context, in *memberSystemPathInput) (*struct{}, error) {
		if err := gw.AddMemberSystem(ctx, actorID(ctx), in.Name, in.Member,
			a.scopeFor(ctx, "system", "read"), a.scopeFor(ctx, "system", "update")); err != nil {
			return nil, mapMemberSystemErr(err)
		}
		return nil, nil
	})

	huma.Register(api, a.gated(removes(removalHard, huma.Operation{
		OperationID:   "remove-member-system",
		Method:        http.MethodDelete,
		Path:          "/systems/{name}/member-systems/{member}",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Take a system out of a system",
		Description:   "Takes the system member out of this one. Refused with a 409 while it fills a slot here: unassign the slot first. One that is not in this system is a 404. Gated by system:update on both systems.",
	}), "system", "update"), func(ctx context.Context, in *memberSystemPathInput) (*struct{}, error) {
		if err := gw.RemoveMemberSystem(ctx, actorID(ctx), in.Name, in.Member,
			a.scopeFor(ctx, "system", "read"), a.scopeFor(ctx, "system", "update")); err != nil {
			return nil, mapMemberSystemErr(err)
		}
		return nil, nil
	})
}

func mapMemberSystemErr(err error) error {
	var need *storage.SystemUpdateNeeded
	var loop *storage.SystemLoopError
	switch {
	case errors.As(err, &need):
		return huma.Error403Forbidden(need.Error())
	case errors.As(err, &loop):
		return huma.Error409Conflict(loop.Error())
	case errors.Is(err, storage.ErrSystemMemberNotFound):
		return huma.Error404NotFound("that system is not in this one")
	case errors.Is(err, storage.ErrSystemMemberOccupied):
		return huma.Error409Conflict("that system still fills a slot here; unassign the slot first")
	}
	return mapMemberErr(err)
}

func mapMemberErr(err error) error {
	if placeErr, ok := mapPlaceErr(err); ok {
		return placeErr
	}
	if platErr, ok := mapPlatformErr(err); ok {
		return platErr
	}
	if refErr, ok := mapRefErr(err); ok {
		return refErr
	}
	switch {
	case errors.Is(err, storage.ErrMemberNotFound):
		return huma.Error404NotFound("component is not a member of this system")
	case errors.Is(err, storage.ErrMemberOccupied):
		return huma.Error409Conflict("component still fills a slot in this system; unassign the slot first")
	case errors.Is(err, storage.ErrSystemNotFound):
		return huma.Error404NotFound("system not found")
	case errors.Is(err, storage.ErrComponentNotFound):
		return huma.Error404NotFound("component not found")
	// The component end's scope half (#510), before the system's own forbidden:
	// both are 403s, but only this one can say which grant to ask for.
	case errors.Is(err, storage.ErrComponentForbidden):
		return huma.Error403Forbidden(ErrComponentEndOutOfScope)
	case errors.Is(err, storage.ErrSystemForbidden):
		return huma.Error403Forbidden("forbidden")
	default:
		return err
	}
}
