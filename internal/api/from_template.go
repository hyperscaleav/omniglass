package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/template"
)

// Creating from a template (#827, ADR-0827): POST
// /locations:createFromTemplate, and a system from a standard, POST
// /systems:createFromStandard (ADR-3287). /systems:createFromTemplate and
// /components:createFromTemplate are deprecated aliases kept for released
// clients, their kinds retired into the standard and the product.
// Each is a custom method on the collection it creates in, gated by that
// resource's create permission, and each turns the template into one plan
// that storage.CreatePlan lands whole: every piece (a standard created from its template when
// absent, a location, a system, a component, its endpoint, a declared value, a
// slot assignment) is the ordinary create in the caller's own scope, with its
// own audit row naming the template, in one transaction. A refused piece is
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
		CanAdmin:          use.CanAdmin,
		CanCreateStandard: a.allows(ctx, "standard", "create"),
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

// targetLocation resolves the location a component or a system lands in under the
// caller's location:read scope: a location outside it reads exactly as one that
// does not exist (a non-disclosing 404), before any plan is made.
func targetLocation(ctx context.Context, a *authenticator, gw storage.Gateway, ref *string) (*storage.Location, error) {
	if ref == nil || *ref == "" {
		return nil, nil
	}
	l, err := gw.GetLocation(ctx, *ref, a.scopeFor(ctx, "location", "read"))
	if err != nil {
		if errors.Is(err, storage.ErrLocationNotFound) || errors.Is(err, storage.ErrLocationForbidden) {
			return nil, huma.Error404NotFound(fmt.Sprintf("location %s not found", *ref))
		}
		return nil, mapLocationErr(err)
	}
	return l, nil
}

// mapFromTemplateErr maps a planning or a planned-create failure: a template
// or a named standard the catalog or fleet lacks is a 404, a request the
// template cannot satisfy a 422 naming why, and a refused piece what its own
// route answers.
func mapFromTemplateErr(err error) error {
	if errors.Is(err, template.ErrNotFound) {
		return huma.Error404NotFound(strings.TrimPrefix(err.Error(), "template: "))
	}
	if errors.Is(err, template.ErrInvalid) {
		return huma.Error422UnprocessableEntity(strings.TrimPrefix(err.Error(), template.ErrInvalid.Error()+": "))
	}
	var pe *storage.PlanError
	if !errors.As(err, &pe) {
		return huma.Error500InternalServerError("create from template")
	}
	switch pe.Stage {
	case "standard":
		switch {
		case errors.Is(pe.Err, storage.ErrPlanStandardForbidden):
			return huma.Error403Forbidden(fmt.Sprintf("creating standard %s from its template also needs standard:create", pe.Ref))
		case errors.Is(pe.Err, storage.ErrTemplateParentMissing):
			return huma.Error422UnprocessableEntity(fmt.Sprintf("standard %s is a variant whose parent this fleet does not hold", pe.Ref))
		}
		return mapStandardErr(pe.Err)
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

type createComponentFromTemplateInput struct {
	Body struct {
		Template string            `json:"template" minLength:"1" doc:"Read as the product to create a component of; component templates retired into products (ADR-3287)"`
		Location string            `json:"location,omitempty" doc:"The location the component sits in, by name or dotted path"`
		Name     string            `json:"name,omitempty" doc:"The component's name; minted as an unnamed create mints it when empty"`
		Label    string            `json:"label,omitempty" doc:"The component's label"`
		Outpost  string            `json:"outpost,omitempty" doc:"The outpost the endpoint is placed on; needed when inputs carry an address"`
		Inputs   map[string]string `json:"inputs,omitempty" doc:"Driver inputs for the product's driver: the address (host) attaches the endpoint, a secret input names a secret you may bind (secret:bind)"`
	}
}

type createComponentFromTemplateOutput struct {
	Body struct {
		Template    string `json:"template" doc:"The template named in the request, echoed"`
		Component   string `json:"component" doc:"The component's name"`
		ComponentID string `json:"component_id" doc:"The component's id, the stable address a link to it uses"`
		Product     string `json:"product" doc:"Its product"`
		Attached    bool   `json:"attached" doc:"Whether its endpoint attached from the inputs given; false means it is still to attach"`
	}
}

type createSystemFromTemplateInput struct {
	Body struct {
		Template string                         `json:"template" minLength:"1" doc:"Read as the standard to build to when standard is omitted; system templates retired into standards (ADR-3287)"`
		Location string                         `json:"location,omitempty" doc:"The location the system and its components sit in, by name or dotted path"`
		Name     string                         `json:"name,omitempty" doc:"The system's name; this alias takes no system_type, so name it"`
		Label    string                         `json:"label,omitempty" doc:"The system's label"`
		Standard string                         `json:"standard,omitempty" doc:"The standard to build to, by name: yours when you hold one, else created from the standard template of that name in the same write"`
		Outpost  string                         `json:"outpost,omitempty" doc:"The outpost the endpoints are placed on; needed when any component attaches"`
		Attach   map[string][]map[string]string `json:"attach,omitempty" doc:"Driver inputs per slot, one object per component of the slot in order; an object with an address (host) attaches that component, the rest land unattached"`
	}
}

type createSystemFromTemplateOutput struct {
	Body struct {
		Template         string                 `json:"template" doc:"The template named in the request, echoed"`
		System           string                 `json:"system" doc:"The system's name"`
		SystemID         string                 `json:"system_id" doc:"The system's id, the stable address a link to it uses"`
		Standard         string                 `json:"standard" doc:"The standard it is built to"`
		StandardsCreated []string               `json:"standards_created" doc:"The standards this write created from their templates (parents first); empty when you held them"`
		Components       []createdComponentBody `json:"components" doc:"A component for each slot pinning exactly one product, filled to its quorum and assigned"`
		ToAttach         []string               `json:"to_attach" doc:"The components that landed with no endpoint, still to attach"`
		EmptySlots       []string               `json:"empty_slots" doc:"The slots left empty and understaffed, as POST /systems:createFromStandard lists them"`
	}
}

type createSystemFromStandardInput struct {
	Body struct {
		Standard   string                    `json:"standard" minLength:"1" doc:"The standard to build to, by name: yours when you hold one, else created from the standard template of that name (with any parent it hangs off) in the same write"`
		Location   string                    `json:"location,omitempty" doc:"The location the system and its components sit in, by name or dotted path"`
		Name       string                    `json:"name,omitempty" doc:"The system's name; minted from its system_type when empty"`
		Label      string                    `json:"label,omitempty" doc:"The system's label"`
		SystemType string                    `json:"system_type,omitempty" doc:"The system_type it is classified as (what it is for), by name; needed when the name is minted"`
		Outpost    string                    `json:"outpost,omitempty" doc:"The outpost the endpoints are placed on; needed when any component attaches"`
		Slots      map[string]slotChoiceBody `json:"slots,omitempty" doc:"Your product per slot, by slot name: a slot you name gets a component of that product filled to its quorum and assigned; a slot you leave out lands empty, the system reading short on it until it is filled"`
	}
}

type slotChoiceBody struct {
	Product string              `json:"product" minLength:"1" doc:"The product that fills the slot: one of its pinned products when it pins any, else a product of a type it accepts"`
	Attach  []map[string]string `json:"attach,omitempty" doc:"Driver inputs per component of the slot, in order; an object with an address (host) attaches that component, the rest land unattached"`
}

type createSystemFromStandardOutput struct {
	Body struct {
		System           string                 `json:"system" doc:"The system's name"`
		SystemID         string                 `json:"system_id" doc:"The system's id, the stable address a link to it uses"`
		Standard         string                 `json:"standard" doc:"The standard it is built to"`
		StandardsCreated []string               `json:"standards_created" doc:"The standards this write created from their templates (parents first); empty when you held them"`
		Components       []createdComponentBody `json:"components" doc:"A component for each slot given a product, filled to its quorum and assigned"`
		ToAttach         []string               `json:"to_attach" doc:"The components that landed with no endpoint, still to attach"`
		EmptySlots       []string               `json:"empty_slots" doc:"The slots left empty and understaffed: those you chose no product for, and every slot of a choice's alternate not chosen"`
	}
}

type createLocationsFromTemplateInput struct {
	Body struct {
		Template string `json:"template" minLength:"1" doc:"The location template, by name (a lab offers its own, ADR-3250)"`
		Parent   string `json:"parent,omitempty" doc:"The location the subtree sits under, by name or dotted path; omitted makes it a new top"`
		Name     string `json:"name,omitempty" doc:"The subtree root's name; omitted takes the template's, else its type's name rule mints one"`
		Label    string `json:"label,omitempty" doc:"The subtree root's label"`
	}
}

type createdLocationBody struct {
	Location   string `json:"location" doc:"The location's name"`
	LocationID string `json:"location_id" doc:"The location's id, the stable address a link to it uses"`
	Type       string `json:"type" doc:"Its location type"`
	Parent     string `json:"parent,omitempty" doc:"The location it sits under, by name"`
}

type createdSystemBody struct {
	System     string   `json:"system" doc:"The system's name"`
	SystemID   string   `json:"system_id" doc:"The system's id, the stable address a link to it uses"`
	Location   string   `json:"location" doc:"The location it sits in"`
	Standard   string   `json:"standard" doc:"The standard it is built to"`
	EmptySlots []string `json:"empty_slots" doc:"The slots left empty and understaffed: those pinning no single product to pre-select, and every slot of a choice's alternate not taken"`
}

type createLocationsFromTemplateOutput struct {
	Body struct {
		Template         string                `json:"template" doc:"The template it came from; recorded in the audit detail only"`
		Locations        []createdLocationBody `json:"locations" doc:"The locations created, parents first"`
		Systems          []createdSystemBody   `json:"systems" doc:"The systems created in them"`
		StandardsCreated []string              `json:"standards_created" doc:"The standards this write created from their templates"`
		ToAttach         []string              `json:"to_attach" doc:"The components that landed with no endpoint, still to attach"`
	}
}

func createdStandardNames(made *storage.Planned) []string {
	out := []string{}
	for _, s := range made.CreatedStandards {
		out = append(out, s.Name)
	}
	return out
}

func registerCreateFromTemplateRoutes(api huma.API, a *authenticator, gw storage.Gateway, cat *template.Catalog) {
	// Released in v0.1.0, so it stays for a deprecation period (ADR-3287): the
	// component template retired into the product, and this route creates a
	// component of the product named as template was, its driver the product's.
	retiredComponent := huma.Operation{
		OperationID:   "create-component-from-template",
		Extensions:    mcpExposed(),
		Method:        http.MethodPost,
		Path:          "/components:createFromTemplate",
		DefaultStatus: http.StatusCreated,
		Summary:       "Start a component from a product (deprecated alias)",
		Description: "Deprecated: component templates retired into products (ADR-3287); create a component with POST /components and attach it with POST /endpoints, its driver and defaults the product's. This alias stays for released clients: it creates one component of the product named as template was, at a location, and, when the inputs carry an address (host), its endpoint attached through the product's driver with your inputs. A secret input names a secret you may bind (secret:bind), resolved as an attach resolves it. One transaction, every piece in your own scope with its own audit row. A template naming no product (a retired component template) is a 404 naming the replacement. " +
			"Gated by component:create; an attach also needs endpoint:create. A location outside your location scope is a 404, inputs with no address or an attach with no outpost a 422.",
	}
	retiredComponent.Deprecated = true
	retiredComponent.Extensions[replacedByExtension] = "POST /components"
	huma.Register(api, a.conditionalGated(a.gated(retiredComponent, "component", "create"), "secret", "bind"), func(ctx context.Context, in *createComponentFromTemplateInput) (*createComponentFromTemplateOutput, error) {
		if _, err := gw.GetProduct(ctx, in.Body.Template); err != nil {
			if errors.Is(err, storage.ErrTypeNotFound) {
				return nil, huma.Error404NotFound(fmt.Sprintf("%s is not a product: component templates retired into products (ADR-3287); create the component with POST /components and attach it with POST /endpoints", in.Body.Template))
			}
			return nil, huma.Error500InternalServerError("create component")
		}
		var needs [][2]string
		if in.Body.Inputs[template.AddressInput] != "" {
			needs = append(needs, [2]string{"endpoint", "create"})
		}
		if err := requireAlso(ctx, a, "creating a component of "+in.Body.Template, needs); err != nil {
			return nil, err
		}
		loc := ptrOrNil(in.Body.Location)
		if _, err := targetLocation(ctx, a, gw, loc); err != nil {
			return nil, err
		}
		plan, piece, err := template.PlanProductComponent(ctx, gw, template.ProductComponentRequest{
			Product: in.Body.Template, Name: in.Body.Name, Label: in.Body.Label, Location: loc, Outpost: in.Body.Outpost, Inputs: in.Body.Inputs,
		})
		if err != nil {
			return nil, mapFromTemplateErr(err)
		}
		made, err := gw.CreatePlan(ctx, actorID(ctx), plan, planScopes(ctx, a))
		if err != nil {
			return nil, mapFromTemplateErr(err)
		}
		out := &createComponentFromTemplateOutput{}
		out.Body.Template = in.Body.Template
		out.Body.Component, out.Body.ComponentID = made.Components[0].Name, made.Components[0].ID
		out.Body.Product, out.Body.Attached = piece.Product, piece.Attached
		return out, nil
	})

	// Released in v0.1.0, so it stays for a deprecation period (ADR-3287): the
	// system template retired into the standard, and this route answers from
	// the standard's create path, building to the standard named, else to a
	// standard named as the template was.
	retired := huma.Operation{
		OperationID:   "create-system-from-template",
		Extensions:    mcpExposed(),
		Method:        http.MethodPost,
		Path:          "/systems:createFromTemplate",
		DefaultStatus: http.StatusCreated,
		Summary:       "Start a system from a standard (deprecated alias)",
		Description: "Deprecated: system templates retired into standards (ADR-3287); use POST /systems:createFromStandard. This alias stays for released clients and answers from that route: it builds to the standard you name, else to the standard (yours, or a standard template) named as template was, choosing for you each slot's product where the slot pins exactly one, as the console pre-selects; the rest of the slots land empty, listed in empty_slots, and an attach on one of those is a 422. The two system templates this release retired (mr55-system, ds55-system) answer from the standard, system type and slot products they carried; any other template naming no standard is a 404 naming the replacement. " +
			"Gated as POST /systems:createFromStandard is: system:create, and also system:read, system:update, component:create and component:update; endpoint:create when anything attaches, standard:create when a standard is created from its template.",
	}
	retired.Deprecated = true
	retired.Extensions[replacedByExtension] = "POST /systems:createFromStandard"
	huma.Register(api, a.conditionalGated(a.gated(retired, "system", "create"), "secret", "bind"), func(ctx context.Context, in *createSystemFromTemplateInput) (*createSystemFromTemplateOutput, error) {
		standard, systemType := in.Body.Standard, ""
		slots := aliasSlots(in.Body.Attach)
		// The two system templates v0.1.0 shipped (the lab's) answer from the
		// standard, system type and slot products they carried, so a released
		// call lands the system it always did.
		if r, ok := retiredSystemTemplates[in.Body.Template]; ok {
			systemType = r.systemType
			if standard == "" {
				standard = r.standard
				for slot, product := range r.products {
					ch := slots[slot]
					ch.Product = product
					slots[slot] = ch
				}
			}
		}
		if standard == "" {
			standard = in.Body.Template
			if _, err := gw.GetStandard(ctx, standard); err != nil {
				if _, terr := cat.GetKind(standard, template.KindStandard); terr != nil {
					return nil, huma.Error404NotFound(fmt.Sprintf("%s is not a standard: system templates retired into standards (ADR-3287); create from the standard it was built to with POST /systems:createFromStandard", in.Body.Template))
				}
			}
		}
		made, err := createSystemFromStandard(ctx, a, gw, cat, systemFromStandardCall{
			Standard: standard, Location: in.Body.Location, Name: in.Body.Name, Label: in.Body.Label,
			SystemType: systemType, Outpost: in.Body.Outpost, Slots: slots, Preselect: true,
		})
		if err != nil {
			return nil, err
		}
		out := &createSystemFromTemplateOutput{}
		out.Body.Template = in.Body.Template
		out.Body.System, out.Body.SystemID, out.Body.Standard = made.Body.System, made.Body.SystemID, made.Body.Standard
		out.Body.StandardsCreated, out.Body.Components = made.Body.StandardsCreated, made.Body.Components
		out.Body.ToAttach, out.Body.EmptySlots = made.Body.ToAttach, made.Body.EmptySlots
		return out, nil
	})

	huma.Register(api, a.conditionalGated(a.gated(huma.Operation{
		OperationID:   "create-system-from-standard",
		Extensions:    mcpExposed(),
		Method:        http.MethodPost,
		Path:          "/systems:createFromStandard",
		DefaultStatus: http.StatusCreated,
		Summary:       "Create a system from a standard, a product chosen per slot",
		Description: "Creates a system built to a standard at a location, walking its slots: for each slot you give a product, a component of that product filled to the slot's quorum and assigned. The product must be one the slot takes, one of its pinned products when it pins any, else a product of a type it accepts; anything else is a 422 naming the slot. A slot you leave out lands empty and understaffed, listed in empty_slots, the system reading short on it until it is filled; products chosen in two alternates of one choice are a 422. The standard is yours of that name, else created from the standard template of that name, with any parent it hangs off, in the same write. A component given an address in its slot's attach lands attached; the rest land unattached and are listed in to_attach. One transaction: it lands whole or not at all, every piece in your own scope with its own audit row. " +
			"Gated by system:create, and also needs system:read, system:update, component:create and component:update; endpoint:create when anything attaches, standard:create when a standard is created from its template. A location outside your location scope is a 404, an unknown standard a 404.",
	}, "system", "create"), "secret", "bind"), func(ctx context.Context, in *createSystemFromStandardInput) (*createSystemFromStandardOutput, error) {
		return createSystemFromStandard(ctx, a, gw, cat, systemFromStandardCall{
			Standard: in.Body.Standard, Location: in.Body.Location, Name: in.Body.Name, Label: in.Body.Label,
			SystemType: in.Body.SystemType, Outpost: in.Body.Outpost, Slots: in.Body.Slots,
		})
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID:   "create-locations-from-template",
		Extensions:    mcpExposed(),
		Method:        http.MethodPost,
		Path:          "/locations:createFromTemplate",
		DefaultStatus: http.StatusCreated,
		Summary:       "Start a subtree of locations from a template",
		Description: "Creates a subtree of locations from a location template under a parent location (or as a new top), each location's type checked against its parent type's allowed parents as this fleet has them (your fork of a shipped type included), each named by the template, the request (the root) or its type's name rule, and the systems the template puts in them, each built to the standard it names with a component for every slot pinning exactly one product, unattached (the rest of its slots land empty and are listed per system in empty_slots). One transaction: all of it or none, every piece in your own scope with its own audit row carrying from_template. " +
			"Gated by location:create; when the subtree carries systems it also needs system:create, system:read, system:update, component:create and component:update, and standard:create when a standard is created from its template. A type this fleet does not hold, or a placement its types refuse, is a 422 naming the type or the pair.",
	}, "location", "create"), func(ctx context.Context, in *createLocationsFromTemplateInput) (*createLocationsFromTemplateOutput, error) {
		t, err := cat.GetKind(in.Body.Template, template.KindLocation)
		if err != nil {
			return nil, mapFromTemplateErr(err)
		}
		if locationCarriesSystems(t.Location) {
			if err := requireAlso(ctx, a, "starting locations from "+t.Name, [][2]string{{"system", "create"}, {"system", "read"}, {"system", "update"}, {"component", "create"}, {"component", "update"}}); err != nil {
				return nil, err
			}
		}
		// The parent is resolved under location:read first, as the other two
		// routes resolve their target: a parent the caller cannot read is a
		// non-disclosing 404, never a 403 that says it exists. The plan
		// addresses it by its id from here on.
		parent, err := targetLocation(ctx, a, gw, ptrOrNil(in.Body.Parent))
		if err != nil {
			return nil, err
		}
		var parentRef *string
		if parent != nil {
			id := parent.ID
			parentRef = &id
		}
		pp, err := template.PlanLocations(ctx, gw, cat, template.LocationRequest{
			Template: t.Name, Parent: parentRef, Name: in.Body.Name, Label: in.Body.Label,
		})
		if err != nil {
			return nil, mapFromTemplateErr(err)
		}
		made, err := gw.CreatePlan(ctx, actorID(ctx), pp.Plan, planScopes(ctx, a))
		if err != nil {
			return nil, mapFromTemplateErr(err)
		}
		out := &createLocationsFromTemplateOutput{}
		out.Body.Template, out.Body.StandardsCreated = t.Name, createdStandardNames(made)
		out.Body.Locations, out.Body.Systems, out.Body.ToAttach = []createdLocationBody{}, []createdSystemBody{}, []string{}
		names := map[string]string{}
		for _, l := range made.Locations {
			names[l.ID] = l.Name
		}
		for _, l := range made.Locations {
			pb := createdLocationBody{Location: l.Name, LocationID: l.ID, Type: l.LocationType}
			if l.ParentID != nil {
				pb.Parent = names[*l.ParentID]
				if pb.Parent == "" && parent != nil {
					pb.Parent = parent.Name
				}
			}
			out.Body.Locations = append(out.Body.Locations, pb)
		}
		i := 0
		for si, s := range made.Systems {
			std := ""
			if s.System.StandardName != nil {
				std = *s.System.StandardName
			}
			loc := ""
			if l := locationOfSystem(pp.Plan, made, si); l != nil {
				loc = l.Name
			}
			empty := []string{}
			if si < len(pp.EmptySlots) {
				empty = append(empty, pp.EmptySlots[si]...)
			}
			out.Body.Systems = append(out.Body.Systems, createdSystemBody{System: s.System.Name, SystemID: s.System.ID, Location: loc, Standard: std, EmptySlots: empty})
			for _, c := range s.Components {
				if i < len(pp.Pieces) && !pp.Pieces[i].Attached {
					out.Body.ToAttach = append(out.Body.ToAttach, c.Name)
				}
				i++
			}
		}
		return out, nil
	})
}

// retiredSystemTemplate is a system template v0.1.0 shipped: the standard it
// was built to, its system type, and the product it filled each slot with.
type retiredSystemTemplate struct {
	standard, systemType string
	products             map[string]string
}

// retiredSystemTemplates are the system templates v0.1.0 shipped, by name, so
// a released client naming one still lands the system it asked for
// (ADR-3287).
var retiredSystemTemplates = map[string]retiredSystemTemplate{
	"mr55-system": {"mr55", "meeting", map[string]string{
		"video-bar": "kestrel-vroom", "main-display": "boreal-edge-55",
		"touch-control": "newtron-panel-7", "scheduling-panel": "newtron-slate-5",
	}},
	"ds55-system": {"ds55", "sign", map[string]string{"panel": "boreal-edge-55", "player": "boreal-cast-m1"}},
}

// aliasSlots reads the deprecated alias's attach (inputs per slot, no
// product) as choices whose product the pre-selection fills.
func aliasSlots(attach map[string][]map[string]string) map[string]slotChoiceBody {
	out := map[string]slotChoiceBody{}
	for slot, list := range attach {
		out[slot] = slotChoiceBody{Attach: list}
	}
	return out
}

// systemFromStandardCall is one create from a standard, as a route received it.
type systemFromStandardCall struct {
	Standard, Location, Name, Label, SystemType, Outpost string
	Slots                                                map[string]slotChoiceBody
	// Preselect makes the console's pre-selection for the caller: a slot
	// pinning one product, given none, takes it (the deprecated alias).
	Preselect bool
}

// createSystemFromStandard is POST /systems:createFromStandard's body (#3289):
// the extra permissions a planned system needs, the target location under
// location:read, the plan, and one CreatePlan.
func createSystemFromStandard(ctx context.Context, a *authenticator, gw storage.Gateway, cat *template.Catalog, call systemFromStandardCall) (*createSystemFromStandardOutput, error) {
	needs := [][2]string{{"system", "read"}, {"system", "update"}, {"component", "create"}, {"component", "update"}}
	choices := map[string]template.SlotChoice{}
	for slot, ch := range call.Slots {
		sc := template.SlotChoice{Product: ch.Product}
		for _, inputs := range ch.Attach {
			sc.Attach = append(sc.Attach, template.Inputs(inputs))
			if inputs[template.AddressInput] != "" && !containsNeed(needs, "endpoint", "create") {
				needs = append(needs, [2]string{"endpoint", "create"})
			}
		}
		choices[slot] = sc
	}
	if err := requireAlso(ctx, a, "creating a system from standard "+call.Standard, needs); err != nil {
		return nil, err
	}
	loc := ptrOrNil(call.Location)
	if _, err := targetLocation(ctx, a, gw, loc); err != nil {
		return nil, err
	}
	req := template.SystemFromStandardRequest{
		Standard: call.Standard, SystemType: call.SystemType, Name: call.Name, Label: call.Label,
		Location: loc, Outpost: call.Outpost, Slots: choices,
	}
	plan := template.PlanSystemFromStandard
	if call.Preselect {
		plan = template.PlanSystemFromStandardPreselected
	}
	sp, err := plan(ctx, gw, cat, req)
	if err != nil {
		return nil, mapFromTemplateErr(err)
	}
	made, err := gw.CreatePlan(ctx, actorID(ctx), sp.Plan, planScopes(ctx, a))
	if err != nil {
		return nil, mapFromTemplateErr(err)
	}
	out := &createSystemFromStandardOutput{}
	out.Body.Standard, out.Body.StandardsCreated = sp.Standard, createdStandardNames(made)
	out.Body.System, out.Body.SystemID = made.Systems[0].System.Name, made.Systems[0].System.ID
	out.Body.Components, out.Body.ToAttach, out.Body.EmptySlots = []createdComponentBody{}, []string{}, []string{}
	out.Body.EmptySlots = append(out.Body.EmptySlots, sp.EmptySlots...)
	for i, c := range made.Systems[0].Components {
		p := sp.Pieces[i]
		out.Body.Components = append(out.Body.Components, createdComponentBody{Component: c.Name, ComponentID: c.ID, Slot: p.Slot, Product: p.Product, Attached: p.Attached})
		if !p.Attached {
			out.Body.ToAttach = append(out.Body.ToAttach, c.Name)
		}
	}
	return out, nil
}

func containsNeed(needs [][2]string, res, action string) bool {
	for _, n := range needs {
		if n[0] == res && n[1] == action {
			return true
		}
	}
	return false
}

func locationCarriesSystems(p *template.Location) bool {
	if len(p.Systems) > 0 {
		return true
	}
	for i := range p.Locations {
		if locationCarriesSystems(&p.Locations[i]) {
			return true
		}
	}
	return false
}

// locationOfSystem is the created location the plan's si-th system sits in.
func locationOfSystem(plan storage.Plan, made *storage.Planned, si int) *storage.Location {
	key := plan.Systems[si].LocationKey
	for i, p := range plan.Locations {
		if p.Key == key && i < len(made.Locations) {
			return made.Locations[i]
		}
	}
	return nil
}
