package template

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/key"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// Check dry-runs every template in the catalog against the catalogs a
// database holds (the seeded catalogs, in the build's test), reading only:
// each product, type, driver input, property and metric a template names
// must exist there, so a template naming a row a release withdrew fails the
// build, naming the template and the row, rather than an operator. It
// returns one error per fault found, in catalog order.
func Check(ctx context.Context, c *Catalog, gw storage.Gateway) []error {
	var errs []error
	for _, t := range c.List("") {
		for _, err := range checkOne(ctx, c, gw, &t) {
			errs = append(errs, fmt.Errorf("%s %s: %w", t.Kind, t.Name, err))
		}
	}
	return errs
}

func checkOne(ctx context.Context, c *Catalog, gw storage.Gateway, t *Template) []error {
	switch t.Kind {
	case KindStandard:
		return checkStandard(ctx, gw, t.Standard)
	case KindComponent:
		return checkComponent(ctx, gw, t.Component)
	case KindSystem:
		return checkSystem(ctx, c, gw, t.System)
	case KindLocation:
		return checkLocation(ctx, gw, t.Location, "")
	}
	return nil
}

func checkStandard(ctx context.Context, gw storage.Gateway, s *Standard) []error {
	var errs []error
	for _, r := range s.Slots {
		for _, ct := range r.AcceptedTypes {
			if _, err := gw.GetComponentType(ctx, ct); err != nil {
				errs = append(errs, fmt.Errorf("slot %s accepts component type %q: %w", r.Name, ct, err))
			}
		}
		for _, p := range r.PinnedProducts {
			if _, err := gw.GetProduct(ctx, p); err != nil {
				errs = append(errs, fmt.Errorf("slot %s pins product %q: %w", r.Name, p, err))
			}
		}
	}
	for _, l := range s.Props {
		if _, err := gw.GetPropertyType(ctx, l.Name); err != nil {
			errs = append(errs, fmt.Errorf("declares property %q: %w", l.Name, err))
		}
	}
	for _, l := range s.Metrics {
		if _, err := gw.GetMetricType(ctx, l.Name); err != nil {
			errs = append(errs, fmt.Errorf("declares metric %q: %w", l.Name, err))
		}
	}
	return errs
}

func checkComponent(ctx context.Context, gw storage.Gateway, comp *Component) []error {
	var errs []error
	prod, err := gw.GetProduct(ctx, comp.Product)
	if err != nil {
		return []error{fmt.Errorf("names product %q: %w", comp.Product, err)}
	}
	drv := comp.Attach.Driver
	if drv == "" && prod.DriverName != nil {
		drv = *prod.DriverName
	}
	switch {
	case drv == "" && len(comp.Attach.Inputs) > 0:
		errs = append(errs, fmt.Errorf("presets driver inputs, but product %q names no driver", comp.Product))
	case drv != "":
		errs = append(errs, checkPreset(ctx, gw, drv, comp.Attach.Inputs)...)
	}
	errs = append(errs, checkValues(ctx, gw, comp.Properties)...)
	return errs
}

// checkPreset holds an attach preset to the driver's declared inputs: each
// preset input must be one the driver declares, and the driver must carry a
// spec (a stub cannot be attached).
func checkPreset(ctx context.Context, gw storage.Gateway, drv string, inputs map[string]string) []error {
	d, err := gw.GetDriver(ctx, drv)
	if err != nil {
		return []error{fmt.Errorf("attaches driver %q: %w", drv, err)}
	}
	if len(d.Spec) == 0 {
		return []error{fmt.Errorf("attaches driver %q, a stub with no spec", drv)}
	}
	var sp driver.Spec
	if err := json.Unmarshal(d.Spec, &sp); err != nil {
		return []error{fmt.Errorf("attaches driver %q: read its spec: %w", drv, err)}
	}
	declared := map[string]driver.Input{}
	for _, in := range sp.Inputs {
		declared[in.Name] = in
	}
	var errs []error
	for _, name := range sortedKeys(inputs) {
		in, ok := declared[name]
		if !ok {
			errs = append(errs, fmt.Errorf("presets input %q, which driver %q does not declare", name, drv))
			continue
		}
		// The value checks the attach applies (resolveInputs), so a preset
		// the attach would refuse never ships.
		v := inputs[name]
		if err := sp.CheckInputValue(name, v); err != nil {
			errs = append(errs, fmt.Errorf("presets %v", err))
		}
		if in.Kind == "number" {
			if _, err := strconv.ParseFloat(v, 64); err != nil {
				errs = append(errs, fmt.Errorf("presets input %q as %q, which is not a number", name, v))
			}
		}
	}
	return errs
}

func checkValues(ctx context.Context, gw storage.Gateway, v Values) []error {
	var errs []error
	for _, name := range v.Names() {
		pt, err := gw.GetPropertyType(ctx, name)
		if err != nil {
			errs = append(errs, fmt.Errorf("declares a value for property %q: %w", name, err))
			continue
		}
		if err := key.ValidateValue(pt.DataType, v[name], pt.Validation); err != nil {
			errs = append(errs, fmt.Errorf("declares %s for property %q: %w", v[name], name, err))
		}
	}
	return errs
}

func checkSystem(ctx context.Context, c *Catalog, gw storage.Gateway, s *System) []error {
	var errs []error
	if s.SystemType != "" {
		if _, err := gw.GetSystemType(ctx, s.SystemType); err != nil {
			errs = append(errs, fmt.Errorf("names system type %q: %w", s.SystemType, err))
		}
	}
	declared := map[string]Slot{}
	if st, err := c.GetKind(s.Standard, KindStandard); err == nil {
		for _, r := range st.Standard.Slots {
			declared[r.Name] = r
		}
	}
	for _, slot := range sortedKeys(s.Slots) {
		product := s.Slots[slot].Product
		if comp := s.Slots[slot].Component; comp != "" {
			ct, err := c.GetKind(comp, KindComponent)
			if err != nil {
				errs = append(errs, fmt.Errorf("slot %s: %w", slot, err))
				continue
			}
			product = ct.Component.Product
		}
		prod, err := gw.GetProduct(ctx, product)
		if err != nil {
			errs = append(errs, fmt.Errorf("slot %s names product %q: %w", slot, product, err))
			continue
		}
		r := declared[slot]
		if p := r.PinnedProducts; len(p) > 0 && !slices.Contains(p, product) {
			errs = append(errs, fmt.Errorf("slot %s fills with product %q, but the standard pins %v", slot, product, p))
		}
		if err := checkAccepts(ctx, gw, r, prod); err != nil {
			errs = append(errs, fmt.Errorf("slot %s fills with product %q: %w", slot, product, err))
		}
	}
	errs = append(errs, checkValues(ctx, gw, s.Properties)...)
	return errs
}

// checkAccepts holds a fill to the slot's typed slot, as an assignment does:
// the product's component type must be one the slot accepts or a subtype of
// one. A slot accepting no type takes any.
func checkAccepts(ctx context.Context, gw storage.Gateway, r Slot, prod *storage.Product) error {
	if len(r.AcceptedTypes) == 0 {
		return nil
	}
	have, err := gw.GetComponentType(ctx, prod.ComponentTypeID)
	if err != nil {
		return fmt.Errorf("read its component type: %w", err)
	}
	for _, at := range r.AcceptedTypes {
		want, err := gw.GetComponentType(ctx, at)
		if err != nil {
			continue
		}
		if within, err := gw.TypeIsWithin(ctx, have.ID, want.ID); err == nil && within {
			return nil
		}
	}
	return fmt.Errorf("a %s, which the slot (accepting %v) does not take", prod.ComponentType, r.AcceptedTypes)
}

// checkLocation holds each location's type to the shipped location types: the
// type must exist, and a nested location's type must allow its parent's; a
// system's type, when named, must exist too. The
// root's placement is the caller's to choose, so it is checked when the
// template is created from.
func checkLocation(ctx context.Context, gw storage.Gateway, p *Location, parentType string) []error {
	var errs []error
	lt, err := gw.GetLocationType(ctx, p.Type)
	switch {
	case errors.Is(err, storage.ErrTypeNotFound):
		errs = append(errs, fmt.Errorf("names location type %q, which the catalog does not hold", p.Type))
	case err != nil:
		errs = append(errs, fmt.Errorf("names location type %q: %w", p.Type, err))
	case parentType != "" && !slices.Contains(lt.AllowedParentTypes, parentType):
		errs = append(errs, fmt.Errorf("places a %s under a %s, which %s does not allow", p.Type, parentType, p.Type))
	}
	for _, s := range p.Systems {
		if s.SystemType == "" {
			continue
		}
		if _, err := gw.GetSystemType(ctx, s.SystemType); err != nil {
			errs = append(errs, fmt.Errorf("a system names system type %q: %w", s.SystemType, err))
		}
	}
	for i := range p.Locations {
		errs = append(errs, checkLocation(ctx, gw, &p.Locations[i], p.Type)...)
	}
	return errs
}
