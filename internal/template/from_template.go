package template

import (
	"context"
	"errors"
	"fmt"

	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/systemplan"
)

// Creating from a template (#827, ADR-0827): a component or a subtree of
// locations written from a template, and a system written from a standard
// (ADR-3287), as one storage.Plan the planned create lands whole. This file only reads (the catalog, and the fleet's own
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
// caller supplies (the address, and any secret by name), laid over the
// template's preset.
type Inputs map[string]string

// ComponentRequest is POST /components:createFromTemplate's input.
type ComponentRequest struct {
	Template string
	Name     string
	Label    string
	Location *string
	// Outpost places the endpoint; required when Inputs carries an address.
	Outpost string
	Inputs  Inputs
}

// PlannedPiece reports one component a plan creates: the slot it fills (in
// a system), its product, and whether it attaches, so an answer can list
// what is still to attach.
type PlannedPiece struct {
	Slot     string
	Product  string
	Attached bool
}

// componentPiece is the plan of one component from a component template or
// a bare product, attached when the supplied inputs carry an address.
func componentPiece(ctx context.Context, gw storage.Gateway, c *Catalog, compTemplate, product string, inputs Inputs, outpost string) (storage.PlannedComponent, PlannedPiece, error) {
	var preset map[string]string
	var values Values
	driver := ""
	if compTemplate != "" {
		t, err := c.GetKind(compTemplate, KindComponent)
		if err != nil {
			return storage.PlannedComponent{}, PlannedPiece{}, err
		}
		product, preset, values, driver = t.Component.Product, t.Component.Attach.Inputs, t.Component.Properties, t.Component.Attach.Driver
	}
	p := product
	pc := storage.PlannedComponent{Component: storage.ComponentSpec{ProductName: &p}}
	for _, name := range values.Names() {
		pc.Properties = append(pc.Properties, storage.PlannedValue{Name: name, Value: values[name]})
	}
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
	if driver == "" {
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
		driver = *prod.DriverName
	}
	merged := map[string]string{}
	for k, v := range preset {
		merged[k] = v
	}
	for k, v := range inputs {
		merged[k] = v
	}
	n := outpost
	pc.Endpoints = []storage.EndpointSpec{{Driver: &driver, Inputs: merged, Outpost: &n}}
	piece.Attached = true
	return pc, piece, nil
}

// PlanComponent turns a component template and a request into a plan of
// one standalone component.
func PlanComponent(ctx context.Context, gw storage.Gateway, c *Catalog, req ComponentRequest) (storage.Plan, PlannedPiece, error) {
	t, err := c.GetKind(req.Template, KindComponent)
	if err != nil {
		return storage.Plan{}, PlannedPiece{}, err
	}
	pc, piece, err := componentPiece(ctx, gw, c, t.Name, "", req.Inputs, req.Outpost)
	if err != nil {
		return storage.Plan{}, piece, err
	}
	pc.Component.Name, pc.Component.Label, pc.Component.LocationName = req.Name, req.Label, req.Location
	return storage.Plan{Template: t.Name, Components: []storage.PlannedComponent{pc}}, piece, nil
}

// SystemPlan is a system's plan from a standard: what CreatePlan lands, the
// standard it builds to (and whether the plan creates it from its template),
// a piece per component in the plan's order, and the slots it leaves empty.
type SystemPlan struct {
	Plan             storage.Plan
	Standard         string
	CreatesStandards bool
	Pieces           []PlannedPiece
	// EmptySlots are the slots the plan leaves empty, by name: a standard's
	// slot with no single pinned product.
	EmptySlots []string
}

// SystemFromStandardRequest is POST /systems:createFromStandard's input:
// the standard to build to, by name, and the system's own fields.
type SystemFromStandardRequest struct {
	Standard   string
	SystemType string
	Name       string
	Label      string
	Location   *string
	Outpost    string
	// Attach is the inputs per slot, one entry per component of the slot
	// in order; a component with none lands unattached.
	Attach map[string][]Inputs
}

// PlanSystemFromStandard turns a standard and a request into a plan of one
// system built to it and a component for every slot that pins exactly one
// product of a type it accepts, filled to its quorum with that product
// (#3289, ADR-3287). Of each choice it staffs one alternate, the first by
// name whose slots all fill, else the one staffing the most. Every other slot
// (no pin, several, or an alternate not taken) lands empty and understaffed,
// listed in the plan's EmptySlots. The standard is the fleet's own of that
// name, else created from the catalog's standard template of that name (with
// any parent the fleet lacks) in the same write.
func PlanSystemFromStandard(ctx context.Context, gw storage.Gateway, c *Catalog, req SystemFromStandardRequest) (SystemPlan, error) {
	ps, out, err := plannedStandardSystem(ctx, gw, c, req.Standard, req.SystemType, req.Attach, req.Outpost)
	if err != nil {
		return out, err
	}
	ps.System.Name, ps.System.Label, ps.System.LocationName = req.Name, req.Label, req.Location
	out.Plan.Systems = []storage.PlannedSystem{ps}
	return out, nil
}

// plannedStandardSystem plans one system built to a standard, staffing each
// slot that pins exactly one product. It sets everything but the system's
// own name, label and location.
func plannedStandardSystem(ctx context.Context, gw storage.Gateway, c *Catalog, standard, systemType string, attach map[string][]Inputs, outpost string) (storage.PlannedSystem, SystemPlan, error) {
	out := SystemPlan{Standard: standard}
	slots, err := standardSlots(ctx, gw, c, &out)
	if err != nil {
		return storage.PlannedSystem{}, out, err
	}
	fills := map[string]string{}
	for _, r := range slots {
		if len(r.PinnedProducts) == 1 {
			fills[r.Name] = r.PinnedProducts[0]
		}
	}
	plan, err := planFills(ctx, gw, slots, fills)
	if err != nil {
		return storage.PlannedSystem{}, out, err
	}
	// Every slot the plan does not staff lands empty: one with no single pin
	// of a type it accepts, and every slot of a choice's alternate the
	// planner did not take (it takes one per choice, the first by name whose
	// slots all fill, else the one staffing the most).
	staffed := map[string]bool{}
	for _, f := range plan.Slots {
		if f.Count > 0 {
			staffed[f.Slot] = true
		}
	}
	for _, r := range slots {
		if !staffed[r.Name] {
			out.EmptySlots = append(out.EmptySlots, r.Name)
		}
	}
	for _, slot := range sortedKeys(attach) {
		if !staffed[slot] && len(attach[slot]) > 0 {
			return storage.PlannedSystem{}, out, invalid("the request attaches slot %s, which this create leaves empty: standard %s gives it no single pinned product, or it belongs to an alternate not taken", slot, out.Standard)
		}
	}
	ps, err := staffedSystem(ctx, gw, plan, systemType, attach, outpost, &out)
	return ps, out, err
}

// standardSlots resolves the standard a system builds to, out.Standard by
// name: the fleet's own when it holds one, else the catalog's standard
// template of that name, whose chain the plan creates in the same write. It
// returns the standard's slots as the planner reads them.
func standardSlots(ctx context.Context, gw storage.Gateway, c *Catalog, out *SystemPlan) ([]systemplan.Slot, error) {
	var slots []systemplan.Slot
	held, err := gw.GetStandard(ctx, out.Standard)
	switch {
	case err == nil:
		out.Standard = held.Name
		rs, err := gw.ListSystemSlots(ctx, "standard", held.Name)
		if err != nil {
			return nil, fmt.Errorf("template: read %s's slots: %w", held.Name, err)
		}
		for _, r := range rs {
			slots = append(slots, systemplan.Slot{Name: r.Name, Quorum: r.Quorum, Capacity: r.Capacity,
				AcceptedTypes: r.AcceptedTypes, PinnedProducts: r.PinnedProducts, Alternate: r.Alternate})
		}
	case errors.Is(err, storage.ErrTypeNotFound):
		st, err := c.GetKind(out.Standard, KindStandard)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return nil, fmt.Errorf("%w: standard %q", ErrNotFound, out.Standard)
			}
			return nil, err
		}
		chain, err := standardChain(ctx, gw, c, st)
		if err != nil {
			return nil, err
		}
		out.Plan.Standards = chain
		out.CreatesStandards = true
		for _, r := range st.Standard.Slots {
			alt := ""
			if r.Choice != "" {
				alt = r.Choice + "/" + r.Alternate
			}
			slots = append(slots, systemplan.Slot{Name: r.Name, Quorum: r.Quorate(), Capacity: r.Capacity,
				AcceptedTypes: r.AcceptedTypes, PinnedProducts: r.PinnedProducts, Alternate: alt})
		}
	default:
		return nil, fmt.Errorf("template: read standard %s: %w", out.Standard, err)
	}
	return slots, nil
}

// staffedSystem builds the planned system from the planner's fills: the
// standard and type, and a component of the slot's product for each slot the
// plan staffs, as many as it takes, attached per the request's inputs.
func staffedSystem(ctx context.Context, gw storage.Gateway, plan systemplan.SystemPlan, systemType string, attach map[string][]Inputs, outpost string, out *SystemPlan) (storage.PlannedSystem, error) {
	std := out.Standard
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
			pc, piece, err := componentPiece(ctx, gw, nil, "", f.Product, in, outpost)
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
	known := map[string]bool{}
	for _, p := range storage.InEffect(products, func(p storage.Product) (string, string) { return p.Namespace, p.Name }) {
		ps = append(ps, systemplan.Product{Name: p.Name, ComponentType: p.ComponentType})
		known[p.Name] = true
	}
	for _, slot := range sortedKeys(fills) {
		if !known[fills[slot]] {
			return systemplan.SystemPlan{}, invalid("slot %s pins product %s, which this fleet's catalog does not hold", slot, fills[slot])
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

// LocationRequest is POST /locations:createFromTemplate's input.
type LocationRequest struct {
	Template string
	// Parent is the location the subtree sits under; empty for a new top.
	Parent *string
	// Name and Label name the subtree's root; an empty name takes the
	// template's, else its type's name rule mints one.
	Name  string
	Label string
}

// LocationPlan is a location template's plan: what CreatePlan lands, and a piece
// per component of the systems it carries (none attached: a location template
// attaches nothing, so every component is listed as still to attach). Each
// system is built to the standard the template names, with a component for
// every slot pinning exactly one product (ADR-3287).
type LocationPlan struct {
	Plan   storage.Plan
	Pieces []PlannedPiece
	// EmptySlots are each planned system's empty slots, in the plan's
	// system order.
	EmptySlots [][]string
}

// PlanLocations turns a location template and a request into a plan of a subtree
// of locations and the systems in them. Every location's type must be one the
// fleet holds, and each nested location's type must allow its parent's (the
// fleet's effective allowed_parent_types, a fork of a shipped type
// included); the root's placement under the parent is the create's own
// check. Nothing is keyed on any particular type.
func PlanLocations(ctx context.Context, gw storage.Gateway, c *Catalog, req LocationRequest) (LocationPlan, error) {
	t, err := c.GetKind(req.Template, KindLocation)
	if err != nil {
		return LocationPlan{}, err
	}
	out := LocationPlan{Plan: storage.Plan{Template: t.Name}}
	created := map[string]bool{}
	var walk func(p *Location, key, parentKey, parentType string, root bool) error
	walk = func(p *Location, key, parentKey, parentType string, root bool) error {
		lt, err := gw.GetLocationType(ctx, p.Type)
		if errors.Is(err, storage.ErrTypeNotFound) {
			return invalid("%s names location type %s, which this fleet does not hold", t.Name, p.Type)
		}
		if err != nil {
			return fmt.Errorf("template: read location type %s: %w", p.Type, err)
		}
		if parentType != "" && len(lt.AllowedParentTypes) > 0 && !contains(lt.AllowedParentTypes, parentType) {
			return invalid("%s places a %s under a %s, which this fleet's %s type does not allow", t.Name, p.Type, parentType, p.Type)
		}
		name, label := p.Name, p.Label
		if root {
			if req.Name != "" {
				name = req.Name
			}
			if req.Label != "" {
				label = req.Label
			}
		}
		if name == "" && lt.NameRule == nil {
			return invalid("a %s needs a name: the type has no name rule to mint one", p.Type)
		}
		spec := storage.LocationSpec{Name: name, Label: label, LocationType: p.Type}
		if root {
			spec.ParentName = req.Parent
		}
		out.Plan.Locations = append(out.Plan.Locations, storage.PlannedLocation{Key: key, ParentKey: parentKey, Location: spec})
		for _, s := range p.Systems {
			ps, sp, err := plannedStandardSystem(ctx, gw, c, s.Standard, s.SystemType, nil, "")
			if err != nil {
				return err
			}
			ps.LocationKey, ps.System.Label = key, s.Label
			for _, f := range sp.Plan.Standards {
				if !created[f.Name] {
					created[f.Name] = true
					out.Plan.Standards = append(out.Plan.Standards, f)
				}
			}
			out.Plan.Systems = append(out.Plan.Systems, ps)
			out.Pieces = append(out.Pieces, sp.Pieces...)
			out.EmptySlots = append(out.EmptySlots, append([]string{}, sp.EmptySlots...))
		}
		for i := range p.Locations {
			if err := walk(&p.Locations[i], fmt.Sprintf("%s.%d", key, i), key, p.Type, false); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(t.Location, "0", "", "", true); err != nil {
		return out, err
	}
	return out, nil
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

// standardChain is the standards a system's standard needs, parents
// first: the standard template, and each ancestor template the fleet holds
// no standard of that name for. A variant's chain lands with it, since a
// system cannot be built to half of one.
func standardChain(ctx context.Context, gw storage.Gateway, c *Catalog, st *Template) ([]storage.StandardFromTemplate, error) {
	var chain []storage.StandardFromTemplate
	for cur := st; cur != nil; {
		f, err := StandardSpec(cur, StandardOptions{})
		if err != nil {
			return nil, err
		}
		chain = append([]storage.StandardFromTemplate{f}, chain...)
		parent := cur.Standard.Parent
		if parent == "" {
			break
		}
		if _, err := gw.GetStandard(ctx, parent); err == nil {
			break
		} else if !errors.Is(err, storage.ErrTypeNotFound) {
			return nil, fmt.Errorf("template: read standard %s: %w", parent, err)
		}
		next, err := c.GetKind(parent, KindStandard)
		if err != nil {
			return nil, err
		}
		cur = next
		if len(chain) > 32 {
			return nil, invalid("the standard templates above %s form a cycle", st.Name)
		}
	}
	return chain, nil
}
