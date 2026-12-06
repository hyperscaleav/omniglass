package template

import (
	"context"
	"fmt"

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
			prod, err := gw.GetProduct(ctx, p)
			if err != nil {
				errs = append(errs, fmt.Errorf("slot %s pins product %q: %w", r.Name, p, err))
				continue
			}
			// A pin is what a system created from the standard is staffed
			// with (ADR-3287), so it must be a product the slot accepts.
			if err := checkAccepts(ctx, gw, r, prod); err != nil {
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

// checkAccepts holds a pin to the slot's typed slot, as an assignment does:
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
