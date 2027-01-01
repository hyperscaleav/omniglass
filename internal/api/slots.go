package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/updatemask"
)

// The slot surface, in three parts. Declaration: what a standard says every
// conforming system needs filled, and what one system declares ad-hoc.
// Resolution: the per-system read that merges both arcs with who fills each slot
// today. Staffing: assign and unassign a component, refused when the component
// is not a typed match, its product's component_type outside every type the slot
// accepts, or (if the slot pins products) its product not one of them (#626).
//
// The refusal is the point of the model, so it is never bare: a shortfall is a
// 422 that NAMES both parties, what the component actually is (or which product
// it is) and what the slot wants, because "no" that does not say why leaves the
// operator nothing to do. Capability retired with the family (#626): once
// assigned, an occupant satisfies its slot as long as its own verdict is not
// outage (internal/health); a merely degraded occupant still counts, nothing
// more.
//
// Gating follows the owner: the standard arc rides standard:read/update/delete,
// the system arc rides system:read/update. Every system arc route resolves its
// owner within the caller's scope first, so an out-of-scope target is a
// non-disclosing 404 rather than a forbidden or a silent write.

type systemSlotBody struct {
	Name              string   `json:"name" doc:"The slot's name within its owner (the address)"`
	Label             string   `json:"label" doc:"The slot's human label"`
	Quorum            int      `json:"quorum" doc:"How many working members the slot needs. 0 makes the slot optional: the system does not need it, so neither an empty slot nor a fault in it raises an alarm on the system"`
	Capacity          *int     `json:"capacity,omitempty" doc:"The most components the slot will accept; null means no upper bound beyond quorum"`
	PositionLabels    []string `json:"position_labels" doc:"Human labels for each position within the slot, by index; empty when unlabeled"`
	AcceptedTypes     []string `json:"accepted_types" doc:"The component_types a filling component's product must be classified within (self or a descendant); empty accepts any type"`
	PinnedProducts    []string `json:"pinned_products" doc:"If set, a filling component's product must be one of these; empty accepts any product of an accepted type"`
	Holds             string   `json:"holds" enum:"components,systems" doc:"What fills the slot: components, or systems. Any system the caller may update can fill it, not only one that sits inside this system. A system in a slot counts as satisfying unless it has an outage-level alarm"`
	AcceptedStandards []string `json:"accepted_standards" doc:"For a slot that holds systems: the standards a filling system must be built to; empty accepts any system, built to a standard or not"`
	Alternate         string   `json:"alternate,omitempty" doc:"The choice/alternate this slot joins, addressed as \"choice-name/alternate-name\" (#626); absent when the slot is unconditional. The same form the write body takes, so a read round-trips into a write"`
	ExpectedInput     string   `json:"expected_input,omitempty" doc:"The input a display or projector slot is expected to show (for example hdmi1), a declaration a system event rule reads as slot.<name>.expected_input; absent when none is declared. A system may override it"`
}

func toSystemSlotBody(r *storage.SystemSlot) systemSlotBody {
	types, products, labels := r.AcceptedTypes, r.PinnedProducts, r.PositionLabels
	if types == nil {
		types = []string{}
	}
	if products == nil {
		products = []string{}
	}
	if labels == nil {
		labels = []string{}
	}
	return systemSlotBody{
		Name:              r.Name,
		Label:             r.Label,
		Quorum:            r.Quorum,
		Capacity:          r.Capacity,
		PositionLabels:    labels,
		AcceptedTypes:     types,
		PinnedProducts:    products,
		Holds:             slotHoldsOf(r.Holds),
		AcceptedStandards: nonNil(r.AcceptedStandards),
		Alternate:         r.Alternate,
		ExpectedInput:     r.ExpectedInput,
	}
}

// effectiveSlotBody is one resolved slot for a system: the declaration, where it
// came from, and its staffing today. assigned and understaffed are served rather
// than left to the client so every surface reads staffing the same way.
type effectiveSlotBody struct {
	Name                string   `json:"name"`
	Label               string   `json:"label"`
	Quorum              int      `json:"quorum" doc:"How many working members the slot needs in this system: the system's override when it has one, else the declaration's. 0 makes the slot optional"`
	Capacity            *int     `json:"capacity,omitempty" doc:"The most components the slot will accept; null means no upper bound beyond quorum"`
	PositionLabels      []string `json:"position_labels" doc:"Human labels for each position within the slot, by index; empty when unlabeled"`
	AcceptedTypes       []string `json:"accepted_types" doc:"The component_types a filling component's product must be classified within (self or a descendant); empty accepts any type"`
	PinnedProducts      []string `json:"pinned_products" doc:"If set, a filling component's product must be one of these; empty accepts any product of an accepted type"`
	AcceptedTypeIDs     []string `json:"accepted_type_ids" doc:"accepted_types' ids, index for index: what the assignment check compares, since an operator's type may share a shipped type's name"`
	PinnedProductIDs    []string `json:"pinned_product_ids" doc:"pinned_products' ids, index for index"`
	Holds               string   `json:"holds" enum:"components,systems" doc:"What fills the slot: components, or systems. Any system the caller may update can fill it, not only one that sits inside this system. A system in a slot counts as satisfying unless it has an outage-level alarm"`
	AcceptedStandards   []string `json:"accepted_standards" doc:"For a slot that holds systems: the standards a filling system must be built to; empty accepts any system, built to a standard or not"`
	AcceptedStandardIDs []string `json:"accepted_standard_ids" doc:"accepted_standards' ids, index for index"`
	Alternate           string   `json:"alternate,omitempty" doc:"The choice/alternate this slot joins, addressed as \"choice-name/alternate-name\" (#626); absent when the slot is unconditional. The same form the write body takes, so a read round-trips into a write"`
	FromStandard        bool     `json:"from_standard" doc:"True when the slot is inherited from the system's standard; false when declared on the system"`
	ExpectedInput       string   `json:"expected_input,omitempty" doc:"The input this slot is expected to show in this system: the system's override when it has one, else the declaration's; absent when neither declares one"`
	// The declaration's own value and whether this system overrides it
	// (#3206), so a surface can say the room differs from its standard.
	ExpectedInputDefault    string `json:"expected_input_default,omitempty" doc:"The declaration's own expected input, whatever this system overrides it to"`
	ExpectedInputOverridden bool   `json:"expected_input_overridden,omitempty" doc:"True when this system overrides the slot's expected input"`
	// The declaration's quorum and whether this system overrides it (#3656):
	// quorum above is the one in force here.
	QuorumDefault     int               `json:"quorum_default" doc:"The declaration's own quorum, whatever this system overrides it to"`
	QuorumOverridden  bool              `json:"quorum_overridden,omitempty" doc:"True when this system overrides the slot's quorum"`
	RouteInstances    []string          `json:"route_instances" doc:"assigned_to's route instance, index for index: the control processor output feeding each occupant (for example out1), empty where none is set. A system event rule reads it as slot.<name>.route_instance"`
	AssignedTo        []string          `json:"assigned_to" doc:"The members filling this slot in this system that the caller may read, by name: components (component:read) in a slot that holds components, systems (system:read) in one that holds systems; assigned and understaffed count every one"`
	UnopenedOccupants []NameRef         `json:"unopened_occupants,omitempty" doc:"The components or child systems in the slot that the caller cannot open, by name and label alone (ADR-4472), in position order; absent when there are none. A service is in services instead"`
	Services          []slotServiceBody `json:"services,omitempty" doc:"The services that fill the slot through their link to the system, in position order: each a component whose product's kind is service, such as a UCC platform, and no member of the system. One the caller may not read is named here too, with no component_id (ADR-3869). Absent when the slot has none"`
	// Positions is index-for-index with AssignedTo: Positions[i] is
	// AssignedTo[i]'s own 1-based position. A gap left by an unassign is
	// never compacted (#626), so the array is not assumed dense; a caller
	// reordering occupants (the console's drag-to-reorder) must read the
	// real position here rather than assume AssignedTo[i] sits at i+1.
	Positions []int `json:"positions" doc:"AssignedTo's own 1-based position, index for index; not necessarily i+1, since an unassign leaves a gap rather than compacting"`
	Assigned  int   `json:"assigned" doc:"How many components fill the slot, including any the caller may not read. A service that never reported this system's record does not count yet"`
	// Understaffed counts assignment rows against quorum regardless of
	// health, so it can disagree with the health read's short for the same
	// slot at the same instant when an assigned component's own verdict is
	// outage: this answers "did enough components sign up", short answers
	// "is enough of it actually occupying the slot". Both are correct under
	// their own definition.
	Understaffed int `json:"understaffed" doc:"How many more assignment rows the slot wants before quorum, health-blind; zero when enough are assigned regardless of their own health. See the health read's short for the occupancy-aware figure"`
}

// slotServiceBody is a service in a slot of a system it serves (#3756).
type slotServiceBody struct {
	Component      string `json:"component" doc:"The service's name"`
	ComponentLabel string `json:"component_label,omitempty" doc:"What an operator reads for it; absent when it has no label"`
	ComponentID    string `json:"component_id,omitempty" doc:"Its uuid, the address to navigate by. Absent where the caller may not read the service (component:read), who sees its name and label alone"`
	Presence       string `json:"presence,omitempty" enum:"live,missing,never_reported,unknown" doc:"What the service says of this system's record, as on their relationship; absent where the caller may not read the service: live while it lists the system, missing once it no longer does, never_reported before it has (the service does not count as in the slot yet), unknown while the service is not heard"`
}

func slotServiceBodies(ss []storage.SlotService) []slotServiceBody {
	out := make([]slotServiceBody, len(ss))
	for i, s := range ss {
		out[i] = slotServiceBody{Component: s.Name, ComponentLabel: s.Label, ComponentID: s.ID, Presence: s.Presence}
	}
	return out
}

func toEffectiveSlotBody(e *storage.EffectiveSlot) effectiveSlotBody {
	types, products, to, labels := e.AcceptedTypes, e.PinnedProducts, e.AssignedTo, e.PositionLabels
	if types == nil {
		types = []string{}
	}
	if products == nil {
		products = []string{}
	}
	if to == nil {
		to = []string{}
	}
	if labels == nil {
		labels = []string{}
	}
	positions := e.Positions
	if positions == nil {
		positions = []int{}
	}
	routes := e.RouteInstances
	if routes == nil {
		routes = []string{}
	}
	return effectiveSlotBody{
		Name:                    e.Name,
		Label:                   e.Label,
		Quorum:                  e.Quorum,
		Capacity:                e.Capacity,
		PositionLabels:          labels,
		AcceptedTypes:           types,
		PinnedProducts:          products,
		AcceptedTypeIDs:         nonNil(e.AcceptedTypeIDs),
		PinnedProductIDs:        nonNil(e.PinnedProductIDs),
		AcceptedStandardIDs:     nonNil(e.AcceptedStandardIDs),
		Holds:                   slotHoldsOf(e.Holds),
		AcceptedStandards:       nonNil(e.AcceptedStandards),
		Alternate:               e.Alternate,
		FromStandard:            e.FromStandard,
		ExpectedInput:           e.ExpectedInput,
		ExpectedInputDefault:    e.ExpectedInputDefault,
		ExpectedInputOverridden: e.ExpectedInputOverridden,
		QuorumDefault:           e.QuorumDefault,
		QuorumOverridden:        e.QuorumOverridden,
		RouteInstances:          routes,
		Positions:               positions,
		AssignedTo:              to,
		UnopenedOccupants:       nameRefs(e.Unopened),
		Services:                slotServiceBodies(e.Services),
		Assigned:                e.Assigned(),
		Understaffed:            e.Understaffed(),
	}
}

type listStandardSlotsOutput struct {
	Body struct {
		Slots []systemSlotBody `json:"slots"`
	}
}

type systemSlotOutput struct {
	Body systemSlotBody
}

type listSystemSlotsOutput struct {
	Body struct {
		System string              `json:"system"`
		Slots  []effectiveSlotBody `json:"slots"`
	}
}

// slotSpecBody is the declaration payload, shared by the standard and system
// arcs: the slot is addressed by the path, so the body carries only how it
// presents and what it requires.
//
// Every field is patched under the mask (#666, AIP-134): with no update_mask,
// the fields this body populated are the ones that change, so an omitted field
// keeps whatever the slot already declares. Naming a field in update_mask is
// what writes it regardless, which is the only way to CLEAR one, since a
// cleared field and an omitted field carry the same empty value on the wire.
type slotSpecBody struct {
	UpdateMask        []string `json:"update_mask,omitempty" doc:"Which fields this write changes (AIP-134). Omit it and the fields present in the body change and nothing else; name a field here and it is written even when the body leaves it empty, which is how a field is CLEARED; send [\"*\"] for full replacement, where every field the body omits goes back to its default. A field this resource does not patch is a 422 naming it"`
	Label             string   `json:"label,omitempty" doc:"The slot's human label; defaults to the slot name on first declare"`
	Quorum            *int     `json:"quorum,omitempty" minimum:"0" doc:"How many working members the slot needs; 1 on first declare. 0 makes the slot optional: neither an empty slot nor a fault in it raises an alarm on the system"`
	Capacity          *int     `json:"capacity,omitempty" minimum:"1" doc:"The most components the slot will accept; must be at least quorum, and unbounded on first declare. Name capacity in update_mask with no value here to clear it back to unbounded"`
	PositionLabels    []string `json:"position_labels,omitempty" doc:"Human labels for each position within the slot, by index; replaces the label set wholesale when written. An empty list is not a populated field, so clearing the labels means naming position_labels in update_mask"`
	AcceptedTypes     []string `json:"accepted_types,omitempty" doc:"The component_types a filling component's product must be classified within (self or a descendant); replaces the accepted set wholesale when written, and an empty set accepts any type. Clearing it means naming accepted_types in update_mask"`
	PinnedProducts    []string `json:"pinned_products,omitempty" doc:"If set, a filling component's product must be one of these; replaces the pinned set wholesale when written, and an empty set accepts any product of an accepted type. Clearing it means naming pinned_products in update_mask"`
	Holds             string   `json:"holds,omitempty" enum:"components,systems" doc:"What fills the slot: components (the default on first declare) or systems. It changes only while the slot is empty; a slot that holds systems takes no accepted_types or pinned_products"`
	AcceptedStandards []string `json:"accepted_standards,omitempty" doc:"For a slot that holds systems: the standards, by name or uuid, a filling system must be built to; replaces the set wholesale when written, and an empty set accepts any system. Clearing it means naming accepted_standards in update_mask"`
	// Alternate is *string, not string, because the empty string is the
	// explicit DETACH here rather than an absent value: a slot's alternate
	// silently detaching on an unrelated edit (#626) took a shipped
	// standard's systems from healthy to degraded with no audit trail and no
	// way back except raw SQL, so a set pointer always means the caller said
	// something about this field.
	Alternate *string `json:"alternate,omitempty" doc:"The choice/alternate this slot joins, addressed as \"choice-name/alternate-name\" (#626). An empty string detaches the slot, making it unconditional; an unknown choice or alternate is a 422"`
	// ExpectedInput is a declaration a system event rule reads (#3206).
	ExpectedInput string `json:"expected_input,omitempty" doc:"The input a display or projector slot is expected to show (for example hdmi1), which a system event rule reads as slot.<name>.expected_input. Clearing it means naming expected_input in update_mask"`
	// AllowMissing is AIP-134's allow_missing with this route's own default:
	// absent declares, as the route always has (#4208).
	AllowMissing *bool `json:"allow_missing,omitempty" doc:"Whether a slot that is not there is declared by this write. Absent or true declares it; false only revises, so a slot withdrawn meanwhile is a 404 and is not brought back"`
}

// resolveSlotWrite turns the body's update_mask into the write set the write
// obeys, refusing a mask this resource cannot honor with the field named.
//
// The implied mask (an absent update_mask) is read off the SPEC the write is
// about to store, not off the body field by field, so "which fields did the
// caller send" is defined once for both layers instead of once per layer,
// where the two definitions would drift.
func resolveSlotWrite(body slotSpecBody, spec storage.SystemSlotSpec) (storage.SystemSlotSpec, error) {
	write, err := updatemask.Resolve(body.UpdateMask, storage.SlotPatchFields, spec.Populated())
	if err != nil {
		return spec, err
	}
	spec.Write = write
	return spec, nil
}

type standardSlotPathInput struct {
	ID   string `path:"id" doc:"The standard, by name or uuid" example:"meeting-room"`
	Slot string `path:"slot" doc:"The slot name"`
}

type setStandardSlotInput struct {
	ID   string `path:"id" doc:"The standard, by name or uuid" example:"meeting-room"`
	Slot string `path:"slot" doc:"The slot name"`
	Body slotSpecBody
}

type systemSlotPathInput struct {
	Name string `path:"name" doc:"The system's name, or a dotted address (e.g. boi.17c.$sys.av)"`
	Slot string `path:"slot" doc:"The slot name"`
}

type setSystemSlotInput struct {
	Name string `path:"name" doc:"The system's name, or a dotted address (e.g. boi.17c.$sys.av)"`
	Slot string `path:"slot" doc:"The slot name"`
	Body slotSpecBody
}

type slotAssignmentPathInput struct {
	Name      string `path:"name" doc:"The system's name, or a dotted address (e.g. boi.17c.$sys.av)"`
	Slot      string `path:"slot" doc:"The slot name"`
	Component string `path:"component" doc:"The component's name, or a dotted address (e.g. boi.17c.415a.$comp.display-1)"`
}

// slotChildPathInput addresses a child system's place in a slot of its
// parent (#3657).
type slotChildPathInput struct {
	Name  string `path:"name" doc:"The parent system's name, or a dotted address (e.g. boi.17c.$sys.av)"`
	Slot  string `path:"slot" doc:"The slot name: one that holds systems"`
	Child string `path:"child" doc:"The system that fills the slot: its name (looked up among this system's children first), uuid or dotted address" example:"codec-a"`
}

// setAssignmentRouteInput is the assignment's :setRoute verb (#3206).
type setAssignmentRouteInput struct {
	Name      string `path:"name" doc:"The system's name, or a dotted address (e.g. boi.17c.$sys.av)"`
	Slot      string `path:"slot" doc:"The slot name"`
	Component string `path:"component" doc:"The component's name, or a dotted address (e.g. boi.17c.415a.$comp.display-1)"`
	Body      *struct {
		RouteInstance string `json:"route_instance,omitempty" doc:"The control processor output feeding this component in this slot (for example out1), which a system event rule reads as slot.<name>.route_instance; empty or absent clears it"`
	} `required:"false"`
}

// slotOverrideInput sets a system's override of a slot: its expected input
// and its quorum, each set or withdrawn on its own (#3656).
type slotOverrideInput struct {
	Name string `path:"name" doc:"The system's name, or a dotted address (e.g. boi.17c.$sys.av)"`
	Slot string `path:"slot" doc:"The slot name: one the system's standard declares, or the system's own"`
	Body struct {
		ExpectedInput *string  `json:"expected_input,omitempty" doc:"The input this slot is expected to show in this system, overriding the declaration's (for example hdmi3 where the room's projector is cabled differently); absent leaves it as it is"`
		Quorum        *int     `json:"quorum,omitempty" minimum:"0" doc:"How many working members the slot needs in this system, overriding the declaration's; at most the slot's capacity, and 0 makes the slot optional here; absent leaves it as it is"`
		Withdraw      []string `json:"withdraw,omitempty" enum:"expected_input,quorum" doc:"The fields whose override this write withdraws, returning each to the declaration's; withdrawing one leaves the others"`
	}
}

// swapSlotPositionsInput is the :swapPositions verb's input: the slot,
// addressed the same way every other slot route addresses it, and the two
// 1-based positions to exchange. Position stays an ordering attribute of a
// fill rather than a second address for one (identity_shape.go's
// declaration that slot_fill is id-only stays true): the verb
// is slot-level, not a per-position resource.
type swapSlotPositionsInput struct {
	Name string `path:"name" doc:"The system's name, or a dotted address (e.g. boi.17c.$sys.av)"`
	Slot string `path:"slot" doc:"The slot name"`
	Body struct {
		// Named position/with, not a/b: a and b generate CLI flags --a and
		// --b, which say nothing about what they take (cligen derives a
		// flag per body field, so the field name IS the flag name).
		Position int `json:"position" minimum:"1" doc:"One of the two positions to exchange"`
		With     int `json:"with" minimum:"1" doc:"The other position to exchange with"`
	}
}

// registerSlotRoutes wires the two arcs of the slot surface.
func registerSlotRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	registerStandardSlotRoutes(api, a, gw)
	registerSystemSlotRoutes(api, a, gw)
}

// registerStandardSlotRoutes wires the standard's slot declarations, the
// system-side counterpart of its property contract and gated with it: read at
// the standard:read viewer floor, writes at standard:update / standard:delete.
func registerStandardSlotRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-standard-slots",
		Method:      http.MethodGet,
		Path:        "/standards/{namespace}/{id}/slots",
		Summary:     "List a standard's declared slots",
		Description: "Lists the slots this standard declares (every conforming system inherits them live), in the order they were declared, each with its quorum and the component_types (accepted_types) and, if pinned, the products a filling component must match. An unknown standard is a 404, never an empty list. Gated by standard:read.",
	}, "standard", "read"), func(ctx context.Context, in *standardPathInput) (*listStandardSlotsOutput, error) {
		slots, err := gw.ListSystemSlots(ctx, "standard", in.ID)
		if errors.Is(err, storage.ErrUnknownStandard) {
			return nil, huma.Error404NotFound("standard not found")
		}
		if err != nil {
			return nil, mapSlotErr(err)
		}
		out := &listStandardSlotsOutput{}
		out.Body.Slots = make([]systemSlotBody, 0, len(slots))
		for i := range slots {
			out.Body.Slots = append(out.Body.Slots, toSystemSlotBody(&slots[i]))
		}
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "set-standard-slot",
		Method:      http.MethodPatch,
		Path:        "/standards/{namespace}/{id}/slots/{slot}",
		Summary:     "Declare a slot on a standard",
		Description: "Declares a slot every conforming system needs filled, or revises it in place (the slot is addressed by name, so the write is idempotent and declaring is this same route). Partial by default: the fields present in the body change and the rest of the declaration is left alone. update_mask overrides that, writing exactly the fields it names, which is how a field is cleared, and [\"*\"] replaces the whole declaration. An unknown standard, type, or product is a 422, as is a mask naming a field this resource does not patch. A name a conforming system already declares itself is a 409, since a slot name must mean one slot in a system, and so is a capacity below what a conforming system already holds; either names the conflicting system only if the caller may read it. Gated by standard:update.",
	}, "standard", "update"), func(ctx context.Context, in *setStandardSlotInput) (*systemSlotOutput, error) {
		altID, err := resolveAlternateBody(ctx, gw, "standard", in.ID, in.Body)
		if err != nil {
			return nil, mapSlotErr(err)
		}
		spec, err := resolveSlotWrite(in.Body, slotSpec(in.Slot, in.Body, altID))
		if err != nil {
			return nil, mapSlotErr(err)
		}
		r, err := gw.SetSystemSlot(ctx, actorID(ctx), "standard", in.ID, spec)
		if err != nil {
			return nil, mapSlotErr(redactRefusalSystem(ctx, a, gw, err))
		}
		return &systemSlotOutput{Body: toSystemSlotBody(r)}, nil
	})

	huma.Register(api, a.gated(removes(removalHard, huma.Operation{
		OperationID:   "delete-standard-slot",
		Method:        http.MethodDelete,
		Path:          "/standards/{namespace}/{id}/slots/{slot}",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Withdraw a slot from a standard",
		Description:   "Removes the slot from the standard, and with it every assignment conforming systems made to it. A slot the standard does not declare is a 404. Gated by standard:delete.",
	}), "standard", "delete"), func(ctx context.Context, in *standardSlotPathInput) (*struct{}, error) {
		if err := gw.DeleteSystemSlot(ctx, actorID(ctx), "standard", in.ID, in.Slot); err != nil {
			return nil, mapSlotErr(err)
		}
		return nil, nil
	})
}

// registerSystemSlotRoutes wires the per-system resolved read, the ad-hoc
// declarations, and staffing. Every one resolves the system within the caller's
// read scope and then requires its update scope, so a system outside the read
// scope is a non-disclosing 404 and one the caller can read but not write is a 403.
func registerSystemSlotRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-system-slots",
		Method:      http.MethodGet,
		Path:        "/systems/{name}/slots",
		Summary:     "List a system's effective slots",
		Description: "Every slot this system needs filled: those its standard declares (from_standard true) plus those declared directly on it, each with the types it accepts (and products it pins, if any), the components filling it, and how many more it wants before quorum (understaffed). A one-off system shows only its own. assigned_to and positions cover only the occupants the caller can open (component:read, or system:read for a child system), and unopened_occupants gives the name and label of the rest; assigned and understaffed count every component filling the slot, the same for everyone who may read the system. Gated by system:read; an out-of-scope system is a non-disclosing 404.",
	}, "system", "read"), func(ctx context.Context, in *systemPathInput) (*listSystemSlotsOutput, error) {
		slots, err := gw.EffectiveSlots(ctx, in.Name, a.scopeFor(ctx, "system", "read"), a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, mapSlotErr(err)
		}
		out := &listSystemSlotsOutput{}
		out.Body.System = in.Name
		out.Body.Slots = make([]effectiveSlotBody, 0, len(slots))
		for i := range slots {
			out.Body.Slots = append(out.Body.Slots, toEffectiveSlotBody(&slots[i]))
		}
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "set-system-slot",
		Method:      http.MethodPatch,
		Path:        "/systems/{name}/slots/{slot}",
		Summary:     "Declare a slot on a system",
		Description: "Declares a slot directly on this system (how a one-off system gets slots at all, and how a conforming one adds what its standard does not cover), or revises it in place. Partial by default: the fields present in the body change and the rest of the declaration is left alone. update_mask overrides that, writing exactly the fields it names, which is how a field is cleared, and [\"*\"] replaces the whole declaration. A name the system's standard already declares is a 409: a system slot never shadows an inherited one, since a slot name must mean one slot in a system. Gated by system:update; read and update scopes drive the 404 versus 403 split.",
	}, "system", "update"), func(ctx context.Context, in *setSystemSlotInput) (*systemSlotOutput, error) {
		sysID, err := requireSystemInScope(ctx, a, gw, in.Name)
		if err != nil {
			return nil, err
		}
		altID, err := resolveAlternateBody(ctx, gw, "system", sysID, in.Body)
		if err != nil {
			return nil, mapSlotErr(err)
		}
		spec, err := resolveSlotWrite(in.Body, slotSpec(in.Slot, in.Body, altID))
		if err != nil {
			return nil, mapSlotErr(err)
		}
		r, err := gw.SetSystemSlot(ctx, actorID(ctx), "system", sysID, spec)
		if err != nil {
			return nil, mapSlotErr(err)
		}
		return &systemSlotOutput{Body: toSystemSlotBody(r)}, nil
	})

	huma.Register(api, a.gated(removes(removalHard, huma.Operation{
		OperationID:   "delete-system-slot",
		Method:        http.MethodDelete,
		Path:          "/systems/{name}/slots/{slot}",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Withdraw a slot from a system",
		Description:   "Removes a slot declared on this system, and with it every assignment to it. A slot the system does not declare itself is a 404 (a slot inherited from its standard is withdrawn on the standard, not here). Gated by system:update; read and update scopes drive the 404 versus 403 split.",
	}), "system", "update"), func(ctx context.Context, in *systemSlotPathInput) (*struct{}, error) {
		sysID, err := requireSystemInScope(ctx, a, gw, in.Name)
		if err != nil {
			return nil, err
		}
		if err := gw.DeleteSystemSlot(ctx, actorID(ctx), "system", sysID, in.Slot); err != nil {
			return nil, mapSlotErr(err)
		}
		return nil, nil
	})

	huma.Register(api, a.conditionalGated(a.gated(huma.Operation{
		OperationID:   "assign-system-slot",
		Method:        http.MethodPut,
		Path:          "/systems/{name}/slots/{slot}/assignments/{component}",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Assign a component to a slot",
		Description:   "Puts this component in the slot for this system. Refused with a 422 naming both parties when the component is not a typed match: its product's component_type outside every type the slot accepts, or (if the slot pins products) its product not one of them. A slot with no accepted types takes any type. The component becomes a member of the system. A service does not (a component whose product's kind is service, such as a UCC platform): it fills the slot through its link, a live manages relationship from one of its records to this system, and one with no such link is refused with a 409 that says so. Idempotent. Gated by system:update, and also needs component:update, because staffing a slot writes onto the component: each end resolves in its own tier's read scope and must be inside its update scope, so an end outside the read scope is a non-disclosing 404 and one readable but not writable a 403. A role on a system reaches the components in it, so an assignment that would give you a right over the component that you do not hold now is refused (403). Where the system's standard declares a connection between this position and another filled one, the fill makes it, which also needs component:update and command:issue on both ends; a right missing is a 403 that names the component and the right, with nothing written.",
	}, "system", "update"), "component", "update"), func(ctx context.Context, in *slotAssignmentPathInput) (*struct{}, error) {
		if err := requireComponentEndPermission(ctx, a); err != nil {
			return nil, err
		}
		if err := gw.AssignSlotWith(ctx, actorID(ctx), in.Name, in.Slot, in.Component, storage.AssignOptions{Connections: connectionScopes(ctx, a)},
			a.scopeFor(ctx, "system", "read"), a.scopeFor(ctx, "system", "update"),
			a.scopeFor(ctx, "component", "read"), a.scopeFor(ctx, "component", "update")); err != nil {
			return nil, mapSlotErr(err)
		}
		return nil, nil
	})

	huma.Register(api, a.conditionalGated(a.gated(huma.Operation{
		OperationID:   "set-system-slot-route",
		Method:        http.MethodPost,
		Path:          "/systems/{name}/slots/{slot}/assignments/{component}:setRoute",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Set the route feeding a component in a slot",
		Description:   "Records which control processor output feeds this component in this slot of this system (for example out1), the route_instance a system event rule reads to compare what the processor routes with what the display shows; an empty route_instance clears it. Output numbering is per installation, so it is the system's assignment that carries it. A component that does not fill the slot is a 404. Gated by system:update, and also needs component:update, as assigning does: an occupant outside the caller's component:read is a 404, a readable one outside component:update a 403.",
	}, "system", "update"), "component", "update"), func(ctx context.Context, in *setAssignmentRouteInput) (*struct{}, error) {
		if err := requireComponentEndPermission(ctx, a); err != nil {
			return nil, err
		}
		route := ""
		if in.Body != nil {
			route = in.Body.RouteInstance
		}
		if err := gw.SetAssignmentRoute(ctx, actorID(ctx), in.Name, in.Slot, in.Component, route,
			a.scopeFor(ctx, "system", "read"), a.scopeFor(ctx, "system", "update"),
			a.scopeFor(ctx, "component", "read"), a.scopeFor(ctx, "component", "update")); err != nil {
			return nil, mapSlotErr(err)
		}
		return nil, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID:   "override-system-slot",
		Method:        http.MethodPost,
		Path:          "/systems/{name}/slots/{slot}:override",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Override a slot's expected input or quorum in a system",
		Description:   "Sets how this system differs from the slot's declaration (the standard's, or the system's own): its expected_input (a projector cabled to hdmi3 while the standard expects hdmi1) or its quorum (a confidence monitor that should never take this one system down: 0, which makes the slot optional). Each field present is set, each named in withdraw goes back to the declaration's, and every other field is left as it is, so setting one never drops another. An override survives a change of the declaration's default; the system's rules evaluate by it and its health is recomputed. A quorum below 0 or above the slot's capacity is a 422. Audited. Gated by system:update; read and update scopes drive the 404 versus 403 split, and an unknown slot is a 404.",
	}, "system", "update"), func(ctx context.Context, in *slotOverrideInput) (*struct{}, error) {
		if err := gw.SetSlotOverride(ctx, actorID(ctx), in.Name, in.Slot, storage.SlotOverrideSpec{ExpectedInput: in.Body.ExpectedInput,
			Quorum: in.Body.Quorum, Withdraw: in.Body.Withdraw},
			a.scopeFor(ctx, "system", "read"), a.scopeFor(ctx, "system", "update")); err != nil {
			return nil, mapSlotErr(err)
		}
		return nil, nil
	})

	huma.Register(api, a.conditionalGated(a.gated(removes(removalHard, huma.Operation{
		OperationID:   "unassign-system-slot",
		Method:        http.MethodDelete,
		Path:          "/systems/{name}/slots/{slot}/assignments/{component}",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Unassign a component from a slot",
		Description:   "Takes this component out of the slot, leaving the slot understaffed until another fills it. It stays a member of the system, and a service keeps its link. A component that was not filling the slot is a 404, and so is an occupant outside the caller's component:read, answered as a component that does not exist. Gated by system:update, and also needs component:update, as assigning does; read and update scopes drive the system's 404 versus 403 split, and a readable occupant outside the component:update scope is a 403.",
	}), "system", "update"), "component", "update"), func(ctx context.Context, in *slotAssignmentPathInput) (*struct{}, error) {
		if err := requireComponentEndPermission(ctx, a); err != nil {
			return nil, err
		}
		if err := gw.UnassignSlot(ctx, actorID(ctx), in.Name, in.Slot, in.Component,
			a.scopeFor(ctx, "system", "read"), a.scopeFor(ctx, "system", "update"),
			a.scopeFor(ctx, "component", "read"), a.scopeFor(ctx, "component", "update")); err != nil {
			return nil, mapSlotErr(err)
		}
		return nil, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID:   "assign-system-slot-child",
		Method:        http.MethodPut,
		Path:          "/systems/{name}/slots/{slot}/system-assignments/{child}",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Put a system in a slot",
		Description:   "Puts a system in a slot that holds systems, which makes it a member of this system. Any system the caller may update fills a slot on any other. The child counts as satisfying the slot unless it has an outage-level open alarm, so the shipped system rules raise on the parent when the child is in outage; its own health never moves the parent's directly. Refused with a 409 naming both systems when this system is the child, or the child already holds this system: through systems that are its members or that it is the parent of, at any depth. Refused with a 409 when either system is the platform system, which takes no system as a member and joins none. Refused with a 422 when the slot holds components, or when the slot names standards and the child is built to none of them (a slot naming no standards takes any child). A child fills at most one slot on its parent: one already in another slot is a 409. Idempotent. Audited. Gated by system:update, needed on both systems: each resolves in the caller's system:read scope, so one outside it is a non-disclosing 404, and one readable but outside system:update a 403.",
	}, "system", "update"), func(ctx context.Context, in *slotChildPathInput) (*struct{}, error) {
		if err := gw.AssignChildSystem(ctx, actorID(ctx), in.Name, in.Slot, in.Child,
			a.scopeFor(ctx, "system", "read"), a.scopeFor(ctx, "system", "update")); err != nil {
			return nil, mapSlotErr(err)
		}
		return nil, nil
	})

	huma.Register(api, a.gated(removes(removalHard, huma.Operation{
		OperationID:   "unassign-system-slot-child",
		Method:        http.MethodDelete,
		Path:          "/systems/{name}/slots/{slot}/system-assignments/{child}",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Take a system out of a slot",
		Description:   "Takes a system out of the slot, leaving the slot short until another fills it. Taking it out of its last slot on this system ends its membership, so it is no longer inside this system; add it as a member again if it should stay. A system that was not filling the slot is a 404. Audited. Gated by system:update, needed on both systems, as assigning does.",
	}), "system", "update"), func(ctx context.Context, in *slotChildPathInput) (*struct{}, error) {
		if err := gw.UnassignChildSystem(ctx, actorID(ctx), in.Name, in.Slot, in.Child,
			a.scopeFor(ctx, "system", "read"), a.scopeFor(ctx, "system", "update")); err != nil {
			return nil, mapSlotErr(err)
		}
		return nil, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID:   "swap-slot-positions",
		Method:        http.MethodPost,
		Path:          "/systems/{name}/slots/{slot}:swapPositions",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Exchange two occupants' positions within a slot",
		Description:   "Exchanges the positions of whichever components currently hold position and with within this slot: an ordering change only, it does not affect who is assigned or the system's health. Either position missing an occupant, or held by one outside the caller's component:read, is a 404. Gated by system:update; read and update scopes drive the 404 versus 403 split.",
	}, "system", "update"), func(ctx context.Context, in *swapSlotPositionsInput) (*struct{}, error) {
		// No requireSystemInScope here: unlike set/delete-system-slot,
		// SwapPositions takes a scope argument and resolves it itself
		// (ownerInScope, the same as AssignSlot and UnassignSlot), so a
		// second check ahead of it would only duplicate the gate.
		if err := gw.SwapPositions(ctx, actorID(ctx), in.Name, in.Slot, in.Body.Position, in.Body.With,
			a.scopeFor(ctx, "system", "read"), a.scopeFor(ctx, "system", "update"),
			a.scopeFor(ctx, "component", "read")); err != nil {
			return nil, mapSlotErr(err)
		}
		return nil, nil
	})
}

// slotSpec fills the declaration spec from the path and body, field for field:
// nothing is defaulted here, because a default applied on the way in is
// indistinguishable from a value the caller sent, and the implied mask is
// exactly that distinction (the slot-name default for an absent label
// lives in SetSystemSlot, on the value, where it applies only to a write that
// actually writes the field). altID is the already-resolved AlternateID
// (resolveAlternateBody), not read from body directly: resolution needs the
// gateway and the owner, neither of which this function has, and keeping it a
// pure function here keeps slotSpec testable without a database.
func slotSpec(name string, body slotSpecBody, altID *string) storage.SystemSlotSpec {
	return storage.SystemSlotSpec{
		Name:              name,
		Label:             body.Label,
		Quorum:            body.Quorum,
		Capacity:          body.Capacity,
		PositionLabels:    body.PositionLabels,
		AcceptedTypes:     body.AcceptedTypes,
		PinnedProducts:    body.PinnedProducts,
		Holds:             body.Holds,
		AcceptedStandards: body.AcceptedStandards,
		MustExist:         body.AllowMissing != nil && !*body.AllowMissing,
		AlternateID:       altID,
		ExpectedInput:     body.ExpectedInput,
	}
}

// resolveAlternateBody turns a request body's optional "choice/alternate"
// wire reference into the id storage.SystemSlotSpec.AlternateID expects,
// nil when the caller omitted the field (SetSystemSlot then leaves whatever
// is already declared alone, the fix for #626's silent-detach-on-edit
// defect: every route that declares a slot used to construct AlternateID
// from nothing, which always wrote NULL over it). An unknown or malformed
// reference is storage.ErrSlotRefNotFound, mapped to 422 by mapSlotErr the
// same way a bad accepted type or pinned product is.
func resolveAlternateBody(ctx context.Context, gw storage.Gateway, ownerKind, ownerID string, body slotSpecBody) (*string, error) {
	if body.Alternate == nil {
		return nil, nil
	}
	id, err := gw.ResolveAlternate(ctx, ownerKind, ownerID, *body.Alternate)
	if err != nil {
		return nil, err
	}
	return &id, nil
}

// requireSystemInScope resolves the system a declaration is about to land on
// and returns its id. The declaration methods address their owner by kind and
// id and take no scope (a standard is not scope-scoped at all), so the system
// arc gets its ABAC check here, at the only route that can reach it. The id is
// returned rather than discarded so the caller can pass it straight on to the
// gateway calls that follow, instead of handing back the caller's raw reference
// for a second, redundant resolve: once names are no longer unique (#627), a
// second name-based resolve is not just wasted work, it is a second surface
// that can raise storage.ErrAmbiguousName with no mapping, on a reference the
// first resolve already proved unambiguous.
//
// It resolves through ResolveActionTarget with BOTH sets rather than through
// GetSystem with the update set alone (#736). Passing an action scope into a
// parameter that means read is what made a system the caller reads every day
// but may not write come back as "system not found": a lie about existence that
// an operator looking straight at the row reads as a broken platform rather than
// as the missing grant it is. The read set is the caller's own system:read, not
// a convenient wider one, which is the condition that keeps the 403 from
// disclosing a row the caller could not otherwise see.
func requireSystemInScope(ctx context.Context, a *authenticator, gw storage.Gateway, name string) (string, error) {
	id, err := gw.ResolveActionTarget(ctx, "system", name,
		a.scopeFor(ctx, "system", "read"), a.scopeFor(ctx, "system", "update"))
	if err != nil {
		return "", mapSystemErr(err)
	}
	return id, nil
}

// requireComponentInScope is its component-arc twin, used by the alarm routes,
// and returns the component's id for the same reason. action names the
// permission whose scope decides the write (component:update for raising and
// clearing); the read half is always the caller's own component:read.
//
// The read-only caller (the alarm LIST) passes "read" for both, which is the
// same set twice and therefore the plain non-disclosing read it always was: a
// route with nothing to act on has no third branch to pick.
//
// Both helpers also got cheaper on the way through, which is worth stating so it
// is not mistaken for an accident: GetSystem / GetComponent resolve through
// scopedGet, which runs attachPaths to fill the row's path and renders, and a
// component's full render costs a componentTypeIDForProduct lookup plus
// resolveTypeFacts' ancestor walk. Every caller here wanted an id. The resolve
// they use now does not build a render nobody reads.
func requireComponentInScope(ctx context.Context, a *authenticator, gw storage.Gateway, name, action string) (string, error) {
	id, err := gw.ResolveActionTarget(ctx, "component", name,
		a.scopeFor(ctx, "component", "read"), a.scopeFor(ctx, "component", action))
	if err != nil {
		return "", mapComponentErr(err)
	}
	return id, nil
}

// slotCollisionMessage renders a slot-name collision (#503, ADR-0503) as the
// 409 every path that meets one answers, whichever write it was: it names the
// slot and both owners, and the recovery, so the same sentence serves a
// declaration, a standard change and a staffing write alike. A collision whose
// system the caller may not read (redactRefusalSystem) says so instead of
// naming it.
func slotCollisionMessage(err error) (string, bool) {
	var c *storage.SlotNameCollision
	if !errors.As(err, &c) {
		return "", false
	}
	if c.System == "" {
		return fmt.Sprintf("slot %q would mean two slots in a conforming system you cannot read: its standard %q declares it, and so does that system itself. A slot is addressed by its name within a system, so the name must mean one slot there; ask someone who can read the system to withdraw or rename its slot, or rename this one",
			c.Slot, c.Standard), true
	}
	return fmt.Sprintf("slot %q would mean two slots in system %q: its standard %q declares it, and so does the system itself. A slot is addressed by its name within a system, so the name must mean one slot there; withdraw or rename one of the two first",
		c.Slot, c.System, c.Standard), true
}

// redactRefusalSystem drops from a standard-arc refusal every system the
// caller may not read. A standard-arc declaration checks conforming systems
// across the fleet, and standard:update can be held beside a grant that reads
// no system at all, so the refusal must not tell that caller which system
// exists, what it declares, or how it is staffed (#503 review, #1216). A
// slot-name collision keeps its one system only if readable; a capacity
// shortfall names the worst-exceeding system the caller can read, or none
// and no count, so repeated probes cannot tally another scope's staffing.
// Any other error passes through.
func redactRefusalSystem(ctx context.Context, a *authenticator, gw storage.Gateway, err error) error {
	var c *storage.SlotNameCollision
	if errors.As(err, &c) && c.SystemID != "" {
		if _, gerr := gw.GetSystem(ctx, c.SystemID, a.scopeFor(ctx, "system", "read")); gerr != nil {
			redacted := *c
			redacted.System = ""
			return &redacted
		}
		return err
	}
	var short *storage.CapacityShortfall
	if errors.As(err, &short) && len(short.Exceeding) > 0 {
		e, rerr := firstReadable(ctx, a, gw, short.Exceeding)
		if rerr != nil {
			return rerr
		}
		redacted := *short
		redacted.System, redacted.Have = e.System, e.Have
		return &redacted
	}
	var quorum *storage.QuorumOverrideShortfall
	if errors.As(err, &quorum) && len(quorum.Exceeding) > 0 {
		e, rerr := firstReadable(ctx, a, gw, quorum.Exceeding)
		if rerr != nil {
			return rerr
		}
		redacted := *quorum
		redacted.System, redacted.Quorum = e.System, e.Have
		return &redacted
	}
	return err
}

// firstReadable is the first of a refusal's systems the caller may read, or
// the zero value when it may read none. A failed scope check fails closed: a
// 500 names nothing, where a guessed redaction would tell a caller who reads
// every system that it reads none of them.
func firstReadable(ctx context.Context, a *authenticator, gw storage.Gateway, exceeding []storage.CapacityExcess) (storage.CapacityExcess, error) {
	ids := make([]string, len(exceeding))
	for i, e := range exceeding {
		ids[i] = e.SystemID
	}
	readable, err := gw.InScopeIDs(ctx, "system", ids, a.scopeFor(ctx, "system", "read"))
	if err != nil {
		return storage.CapacityExcess{}, err
	}
	for _, e := range exceeding {
		if readable[e.SystemID] {
			return e, nil
		}
	}
	return storage.CapacityExcess{}, nil
}

// mapSlotErr translates the slot sentinels into HTTP status. The one that
// matters is the shortfall: a component that cannot fill a slot is a 422 that
// names both parties in operator vocabulary, what the component actually is
// (or which product it is) and what the slot wants, so the operator can act
// on the refusal rather than guess. A bare refusal would say nothing.
func mapSlotErr(err error) error {
	if placeErr, ok := mapPlaceErr(err); ok {
		return placeErr
	}
	if platErr, ok := mapPlatformErr(err); ok {
		return platErr
	}
	if refErr, ok := mapRefErr(err); ok {
		return refErr
	}
	// A mask this resource cannot honor is a request fault that names the
	// field, the same shape as a shortfall: the caller stated an intent the
	// resource has no field for, and a silent no-op would leave them
	// believing a write landed.
	var wiring *storage.ConnectionRightsError
	if errors.As(err, &wiring) {
		return connectionRefusal(wiring)
	}
	var maskErr *updatemask.Error
	if errors.As(err, &maskErr) {
		return huma.Error422UnprocessableEntity(maskErr.Error())
	}
	if msg, ok := slotCollisionMessage(err); ok {
		return huma.Error409Conflict(msg)
	}
	var typeShort *storage.TypeShortfall
	if errors.As(err, &typeShort) {
		return huma.Error422UnprocessableEntity(typeShort.Refusal())
	}
	var pinShort *storage.ProductPinShortfall
	if errors.As(err, &pinShort) {
		return huma.Error422UnprocessableEntity(pinShort.Refusal())
	}
	// So does a service's: it fills a slot through a link, and has none here.
	var unlinked *storage.ServiceNotLinked
	if errors.As(err, &unlinked) {
		return huma.Error409Conflict(unlinked.Refusal())
	}
	// A double-staffing or capacity-shortfall refusal depends on OTHER rows
	// (what else is currently assigned), so it is a 409, not a 422: the
	// declaration or assignment request is not invalid on its own, it
	// conflicts with the fleet's current state.
	var staffed *storage.ComponentStaffedShortfall
	if errors.As(err, &staffed) {
		return huma.Error409Conflict(fmt.Sprintf(
			"component %q already fills %q in %q; a component fills at most one slot per system",
			staffed.Component, staffed.HeldSlot, staffed.System))
	}
	var capShort *storage.CapacityShortfall
	if errors.As(err, &capShort) {
		if capShort.System == "" {
			return huma.Error409Conflict(fmt.Sprintf(
				"slot %q is filled beyond %d components in a conforming system you cannot read; capacity cannot be lowered to %d until someone who can read it unassigns the excess",
				capShort.Slot, capShort.Want, capShort.Want))
		}
		return huma.Error409Conflict(fmt.Sprintf(
			"slot %q in system %q is filled by %d components; capacity cannot be lowered to %d",
			capShort.Slot, capShort.System, capShort.Have, capShort.Want))
	}
	var quorumShort *storage.QuorumOverrideShortfall
	if errors.As(err, &quorumShort) {
		if quorumShort.System == "" {
			return huma.Error409Conflict(fmt.Sprintf(
				"slot %q has its quorum overridden above %d in a system you cannot read; capacity cannot be lowered to %d until someone who can read it withdraws or lowers that override",
				quorumShort.Slot, quorumShort.Want, quorumShort.Want))
		}
		return huma.Error409Conflict(fmt.Sprintf(
			"slot %q in system %q has its quorum overridden to %d; capacity cannot be lowered to %d",
			quorumShort.Slot, quorumShort.System, quorumShort.Quorum, quorumShort.Want))
	}
	var holdsShort *storage.SlotHoldsShortfall
	if errors.As(err, &holdsShort) {
		return huma.Error422UnprocessableEntity(fmt.Sprintf(
			"slot %q holds %s; %q is a %s", holdsShort.Slot, holdsShort.Holds, holdsShort.Member, holdsShort.Kind))
	}
	var loop *storage.SystemLoopError
	if errors.As(err, &loop) {
		return huma.Error409Conflict(loop.Error())
	}
	var stdShort *storage.StandardShortfall
	if errors.As(err, &stdShort) {
		return huma.Error422UnprocessableEntity(strings.TrimPrefix(stdShort.Error(), "storage: "))
	}
	var childAssigned *storage.ChildSystemAssigned
	if errors.As(err, &childAssigned) {
		return huma.Error409Conflict(strings.TrimPrefix(childAssigned.Error(), "storage: "))
	}
	var capFull *storage.CapacityFullShortfall
	if errors.As(err, &capFull) {
		return huma.Error409Conflict(fmt.Sprintf(
			"slot %q in system %q already holds %d of its %d-component capacity",
			capFull.Slot, capFull.System, capFull.Have, capFull.Capacity))
	}
	switch {
	case errors.Is(err, storage.ErrEntityNameIsUUID):
		return huma.Error422UnprocessableEntity("slot name may not be a uuid")
	case errors.Is(err, storage.ErrInvalidEntityName):
		return huma.Error422UnprocessableEntity("slot name must be lowercase letters, digits, and hyphens, starting with a letter or digit")
	case errors.Is(err, storage.ErrSlotNotFound):
		return huma.Error404NotFound("slot not found")
	case errors.Is(err, storage.ErrChildAssignmentMissing):
		return huma.Error404NotFound("system is not filling this slot")
	case errors.Is(err, storage.ErrAssignmentMissing):
		return huma.Error404NotFound("component is not filling this slot")
	case errors.Is(err, storage.ErrSlotExists):
		return huma.Error409Conflict("a slot with this name is already declared here")
	case errors.Is(err, storage.ErrSlotRefNotFound):
		return huma.Error422UnprocessableEntity("unknown owner, type, or product")
	case errors.Is(err, storage.ErrSlotHolds):
		return huma.Error422UnprocessableEntity("holds must be components or systems")
	case errors.Is(err, storage.ErrSlotHoldsMismatch):
		return huma.Error422UnprocessableEntity("a slot that holds systems takes accepted_standards, not accepted_types or pinned_products; a slot that holds components takes no accepted_standards")
	case errors.Is(err, storage.ErrSlotHoldsChange):
		return huma.Error409Conflict("the slot has members; unassign them before changing what it holds")
	case errors.Is(err, storage.ErrSlotQuorum):
		return huma.Error422UnprocessableEntity("quorum must be 0 or more")
	case errors.Is(err, storage.ErrSlotOverrideInvalid):
		return huma.Error422UnprocessableEntity(strings.TrimPrefix(err.Error(), "storage: "))
	case errors.Is(err, storage.ErrComponentAlreadyStaffed):
		return huma.Error409Conflict("component already fills a different slot in this system")
	case errors.Is(err, storage.ErrSlotPositionTaken):
		return huma.Error409Conflict("that position is already taken")
	case errors.Is(err, storage.ErrCapacityBelowQuorum):
		return huma.Error422UnprocessableEntity("capacity must be at least the slot's quorum")
	// Before the not-found cases, and a 403 rather than a 404: the staffing
	// routes resolve their system with the read-then-action split (#736), so
	// this sentinel means the caller can READ that system and simply may not
	// staff it. Reporting it absent would be false to a caller looking straight
	// at the row.
	case errors.Is(err, storage.ErrSystemForbidden):
		return huma.Error403Forbidden("forbidden")
	// The component end of a staffing write (#510): readable, or already an
	// occupant, but outside the caller's component:update scope.
	case errors.Is(err, storage.ErrComponentForbidden):
		return huma.Error403Forbidden(ErrComponentEndOutOfScope)
	case errors.Is(err, storage.ErrSystemNotFound):
		return huma.Error404NotFound("system not found")
	case errors.Is(err, storage.ErrComponentNotFound):
		return huma.Error404NotFound("component not found")
	default:
		return huma.Error500InternalServerError("slot operation failed")
	}
}

// slotHoldsOf is a slot's holds as served: components when unset.
func slotHoldsOf(h string) string {
	if h == "" {
		return storage.SlotHoldsComponents
	}
	return h
}
