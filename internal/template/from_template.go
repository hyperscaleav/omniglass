package template

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/systemplan"
)

// Creating from a template (#827, ADR-0827): a subtree of locations written
// from a template, and a system written with a product per slot of its
// standard (ADR-3287), each as one storage.Plan the planned create lands
// whole. This file only reads (the catalog, and the fleet's own
// standards, products, types and drivers) and turns a template plus the
// caller's request into that plan; the write, the scope checks and the audit
// rows are storage.CreatePlan's, each piece the ordinary create.

// ErrInvalid is a request or a template the fleet cannot create from: a
// fill no product of the right type answers, a location type the fleet lacks or
// refuses, an attach with no outpost. Its message names what to fix.
var ErrInvalid = errors.New("template: cannot create from the template")

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

// Inputs is one component's attach in a request: the driver inputs the
// caller supplies (the address, and any secret by name).
type Inputs map[string]string

// PlannedPiece reports one component a plan creates: the slot it fills (in
// a system), its product, and whether it attaches, so an answer can list
// what is still to attach.
type PlannedPiece struct {
	Slot     string
	Product  string
	Attached bool
}

// componentPiece is the plan of one component of a product, attached
// through the product's driver when the supplied inputs carry an address.
func componentPiece(ctx context.Context, gw storage.Gateway, product string, inputs Inputs, outpost string) (storage.PlannedComponent, PlannedPiece, error) {
	p := product
	pc := storage.PlannedComponent{Component: storage.ComponentSpec{ProductName: &p}}
	piece := PlannedPiece{Product: product}
	if inputs[AddressInput] == "" {
		if len(inputs) > 0 {
			return pc, piece, invalid("the inputs for a %s carry no %s, the address an attach needs", product, AddressInput)
		}
		return pc, piece, nil
	}
	if outpost == "" {
		return pc, piece, invalid("attaching a %s needs the outpost its endpoint is placed on", product)
	}
	prod, err := gw.GetProduct(ctx, product)
	if errors.Is(err, storage.ErrTypeNotFound) {
		return pc, piece, invalid("product %s is not in this fleet's catalog", product)
	}
	if err != nil {
		return pc, piece, fmt.Errorf("template: read product %s: %w", product, err)
	}
	if prod.DriverName == nil {
		return pc, piece, invalid("product %s names no driver to attach", product)
	}
	driver := *prod.DriverName
	merged := map[string]string{}
	for k, v := range inputs {
		merged[k] = v
	}
	n := outpost
	pc.Endpoints = []storage.EndpointSpec{{Driver: &driver, Inputs: merged, Outpost: &n}}
	piece.Attached = true
	return pc, piece, nil
}

// SystemPlan is a system's plan from a standard: what CreatePlan lands, the
// standard it builds to, a piece per component in the plan's order, and the
// slots it leaves empty.
type SystemPlan struct {
	Plan     storage.Plan
	Standard string
	Pieces   []PlannedPiece
	// EmptySlots are the slots the plan leaves empty, by name: one given no
	// product, and every slot of a choice's alternate not taken.
	EmptySlots []string
}

// SlotChoice is the operator's choice for one slot of a system created from
// a standard: the product that fills it (to its quorum, capped by its
// capacity), and the inputs per component in order, a component with none
// landing unattached. An empty product leaves the slot empty.
type SlotChoice struct {
	Product string
	Attach  []Inputs
}

// SystemFromStandardRequest is one system create given slots (POST /systems
// and each request of POST /systems:batchCreate, #3289): the system as the
// create spells it, built to the standard its StandardID names, and the
// operator's product per slot.
type SystemFromStandardRequest struct {
	System  storage.SystemSpec
	Outpost string
	// Slots are the operator's choices by slot name; a slot not named lands
	// empty.
	Slots map[string]SlotChoice
}

// PlanSystemFromStandard turns a standard and the operator's choices into a
// plan of one system built to it and, for each slot given a product, a
// component of that product filled to the slot's quorum and assigned (#3289,
// ADR-3287). The product must be one the slot takes: one of its pins when it
// pins any, else of a type it accepts; anything else is refused naming the
// slot. A slot with no choice lands empty and understaffed, listed in the
// plan's EmptySlots, as does every slot of a choice's alternate not chosen.
// The standard must be one the fleet holds (storage.ErrUnknownStandard
// otherwise); nothing is chosen for the caller.
func PlanSystemFromStandard(ctx context.Context, gw storage.Gateway, req SystemFromStandardRequest) (SystemPlan, error) {
	if req.System.StandardID == nil || *req.System.StandardID == "" {
		return SystemPlan{}, invalid("slots need a standard: name the standard_id whose slots they fill")
	}
	systemType := ""
	if req.System.SystemTypeID != nil {
		systemType = *req.System.SystemTypeID
	}
	ps, out, err := plannedStandardSystem(ctx, gw, *req.System.StandardID, systemType, req.Slots, req.Outpost)
	if err != nil {
		return out, err
	}
	spec := req.System
	spec.StandardID, spec.SystemTypeID = ps.System.StandardID, ps.System.SystemTypeID
	ps.System = spec
	out.Plan.Systems = []storage.PlannedSystem{ps}
	return out, nil
}

// plannedStandardSystem plans one system built to a standard the fleet
// holds, staffing each slot with the product chosen for it; nothing is chosen
// for the caller (ADR-3287). It sets everything but the system's own name,
// label and location.
func plannedStandardSystem(ctx context.Context, gw storage.Gateway, standard, systemType string, choices map[string]SlotChoice, outpost string) (storage.PlannedSystem, SystemPlan, error) {
	out := SystemPlan{Standard: standard}
	stdID, slots, err := standardSlots(ctx, gw, &out)
	if err != nil {
		return storage.PlannedSystem{}, out, err
	}
	byName := map[string]systemplan.Slot{}
	for _, r := range slots {
		byName[r.Name] = r
	}
	fills := map[string]string{}
	attach := map[string][]Inputs{}
	for _, slot := range sortedKeys(choices) {
		ch := choices[slot]
		r, ok := byName[slot]
		if !ok {
			return storage.PlannedSystem{}, out, invalid("slot %s is not a slot of standard %s", slot, out.Standard)
		}
		if ch.Product == "" {
			if len(ch.Attach) > 0 {
				return storage.PlannedSystem{}, out, invalid("the request attaches slot %s, which it leaves empty: choose a product for it", slot)
			}
			continue
		}
		if len(r.PinnedProducts) > 0 && !contains(r.PinnedProducts, ch.Product) {
			return storage.PlannedSystem{}, out, invalid("slot %s pins %s, not %s", slot, strings.Join(r.PinnedProducts, ", "), ch.Product)
		}
		fills[slot] = ch.Product
		attach[slot] = ch.Attach
	}
	// A choice is answered one way: products chosen in two of its
	// alternates are refused, naming both.
	answered := map[string]string{}
	for _, slot := range sortedKeys(fills) {
		alt := byName[slot].Alternate
		if alt == "" {
			continue
		}
		choice, name, _ := strings.Cut(alt, "/")
		if prev, ok := answered[choice]; ok && prev != name {
			return storage.PlannedSystem{}, out, invalid("the request answers choice %s with both %s and %s: fill one alternate's slots", choice, prev, name)
		}
		answered[choice] = name
	}
	plan, err := planFills(ctx, gw, slots, fills)
	if err != nil {
		return storage.PlannedSystem{}, out, err
	}
	staffed := map[string]bool{}
	for _, f := range plan.Slots {
		if f.Count > 0 {
			staffed[f.Slot] = true
		}
	}
	for _, slot := range sortedKeys(fills) {
		if !staffed[slot] {
			r := byName[slot]
			return storage.PlannedSystem{}, out, invalid("slot %s accepts %s, and %s is not one of those", slot, strings.Join(r.AcceptedTypes, " or "), fills[slot])
		}
	}
	// Every slot the plan does not staff lands empty: one given no product,
	// and every slot of a choice's alternate not chosen.
	for _, r := range slots {
		if !staffed[r.Name] {
			out.EmptySlots = append(out.EmptySlots, r.Name)
		}
	}
	ps, err := staffedSystem(ctx, gw, plan, stdID, systemType, attach, outpost, &out)
	return ps, out, err
}

// standardSlots resolves the standard a system builds to, out.Standard by
// name or uuid: one the fleet holds, else storage.ErrUnknownStandard, the
// system create's own refusal. It returns the standard's uuid and its slots as
// the planner reads them. Every later read goes by that uuid: a bare name
// resolves along the search path, so a uuid addressing a shipped standard an
// operator's same-named one shadows would otherwise land on theirs.
func standardSlots(ctx context.Context, gw storage.Gateway, out *SystemPlan) (string, []systemplan.Slot, error) {
	held, err := gw.GetStandard(ctx, out.Standard)
	switch {
	case errors.Is(err, storage.ErrTypeNotFound):
		return "", nil, fmt.Errorf("template: standard %q: %w", out.Standard, storage.ErrUnknownStandard)
	case err != nil:
		return "", nil, fmt.Errorf("template: read standard %s: %w", out.Standard, err)
	}
	out.Standard = held.Name
	rs, err := gw.ListSystemSlots(ctx, "standard", held.ID)
	if err != nil {
		return "", nil, fmt.Errorf("template: read %s's slots: %w", held.Name, err)
	}
	var slots []systemplan.Slot
	for _, r := range rs {
		slots = append(slots, systemplan.Slot{Name: r.Name, Quorum: r.Quorum, Capacity: r.Capacity,
			AcceptedTypes: r.AcceptedTypes, PinnedProducts: r.PinnedProducts, Alternate: r.Alternate})
	}
	return held.ID, slots, nil
}

// staffedSystem builds the planned system from the planner's fills: the
// standard and type, and a component of the slot's product for each slot the
// plan staffs, as many as it takes, attached per the request's inputs.
func staffedSystem(ctx context.Context, gw storage.Gateway, plan systemplan.SystemPlan, standardID, systemType string, attach map[string][]Inputs, outpost string, out *SystemPlan) (storage.PlannedSystem, error) {
	std := standardID
	ps := storage.PlannedSystem{System: storage.SystemSpec{StandardID: &std}}
	if systemType != "" {
		st := systemType
		ps.System.SystemTypeID = &st
	}
	for _, f := range plan.Slots {
		if f.Count == 0 {
			continue
		}
		if n := len(attach[f.Slot]); n > f.Count {
			return storage.PlannedSystem{}, invalid("the request attaches %d components to slot %s, which takes %d", n, f.Slot, f.Count)
		}
		for i := 0; i < f.Count; i++ {
			var in Inputs
			if i < len(attach[f.Slot]) {
				in = attach[f.Slot][i]
			}
			pc, piece, err := componentPiece(ctx, gw, f.Product, in, outpost)
			if err != nil {
				return storage.PlannedSystem{}, err
			}
			pc.Slot, piece.Slot = f.Slot, f.Slot
			ps.Components = append(ps.Components, pc)
			out.Pieces = append(out.Pieces, piece)
		}
	}
	return ps, nil
}

// planFills runs the shared planner with each slot's one candidate, the
// product it pins alone; a slot with none has no candidate and is left
// unstaffed.
func planFills(ctx context.Context, gw storage.Gateway, slots []systemplan.Slot, fills map[string]string) (systemplan.SystemPlan, error) {
	products, err := gw.ListProducts(ctx)
	if err != nil {
		return systemplan.SystemPlan{}, fmt.Errorf("template: list products: %w", err)
	}
	types, err := gw.ListComponentTypes(ctx)
	if err != nil {
		return systemplan.SystemPlan{}, fmt.Errorf("template: list component types: %w", err)
	}
	// By name, as a bare name reaches them (#1432): one row per name.
	byName := map[string]storage.ComponentType{}
	for _, ct := range storage.InEffect(types, func(t storage.ComponentType) (string, string) { return t.Namespace, t.Name }) {
		byName[ct.Name] = ct
	}
	ps := make([]systemplan.Product, 0, len(products))
	known, services := map[string]bool{}, map[string]bool{}
	for _, p := range storage.InEffect(products, func(p storage.Product) (string, string) { return p.Namespace, p.Name }) {
		service := p.Kind == string(storage.ProductService)
		ps = append(ps, systemplan.Product{Name: p.Name, ComponentType: p.ComponentType, Service: service})
		known[p.Name], services[p.Name] = true, service
	}
	for _, slot := range sortedKeys(fills) {
		if !known[fills[slot]] {
			return systemplan.SystemPlan{}, invalid("slot %s: product %s is not in this fleet's catalog", slot, fills[slot])
		}
		if services[fills[slot]] {
			return systemplan.SystemPlan{}, invalid("slot %s: %s is a service, which fills a slot through its link to the system. Leave the slot empty, then link a record of the service to the system", slot, fills[slot])
		}
	}
	return systemplan.PlanSystem(slots, ps, systemplan.Catalog{
		Candidate: func(slot, product string) bool { f, ok := fills[slot]; return ok && f == product },
		Within: func(have, accepted string) bool {
			a, ok1 := byName[have]
			b, ok2 := byName[accepted]
			if !ok1 || !ok2 {
				return false
			}
			ok, err := gw.TypeIsWithin(ctx, a.ID, b.ID)
			return err == nil && ok
		},
		Noun: "pinned alone",
	}), nil
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}
