package labcatalog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// Seed writes the lab's catalog as local rows through the operator path the
// console and the API use: each vendor, property type, driver and product is created when
// absent and brought to what this release declares when it differs, every
// write audited under actorID (empty for a system actor). A row already
// matching is left alone, so a second run writes nothing (ADR-3250). Run it
// after the boot seed: a lab driver names shipped catalog keys and secret
// types, and a lab product a shipped component type.
//
// The official event rules are bound to the lab's products they fit, as the
// boot seed binds them to its own.
//
// Only what the lab declares is reconciled: a contract line an operator or a
// lab stage added to a lab product (a lifecycle date) is left in place.
func Seed(ctx context.Context, gw storage.Gateway, actorID string) error {
	for _, v := range Vendors() {
		if err := seedVendor(ctx, gw, actorID, v); err != nil {
			return err
		}
	}
	// The property types before the drivers, which name them.
	for _, pt := range PropertyTypes() {
		if err := seedPropertyType(ctx, gw, actorID, pt); err != nil {
			return err
		}
	}
	for _, d := range Drivers() {
		if err := seedDriver(ctx, gw, actorID, d); err != nil {
			return err
		}
	}
	for _, p := range Products() {
		if err := seedProduct(ctx, gw, actorID, p); err != nil {
			return err
		}
	}
	// The official event rules on a device key fit no shipped product, so
	// they bind to the lab's own products that report their keys (#3224), by
	// the boot seed's function: insert only, an override on one stands. Only
	// the lab's: an operator's local product is bound by hand (#3329).
	if err := gw.BindOfficialEventRules(ctx, storage.NamespaceLocal, ProductNames()); err != nil {
		return fmt.Errorf("labcatalog: bind official event rules: %w", err)
	}
	return nil
}

// errBuiltin is a lab name the platform still ships: a database the
// lab-catalog backfill has not run on.
func errBuiltin(kind, name string) error {
	return fmt.Errorf("labcatalog: %s %s is a builtin row; migrate the database before seeding the lab", kind, name)
}

func seedVendor(ctx context.Context, gw storage.Gateway, actorID string, v Vendor) error {
	cur, err := gw.GetVendor(ctx, v.Name)
	if errors.Is(err, storage.ErrTypeNotFound) {
		if _, err := gw.CreateVendor(ctx, actorID, storage.Vendor{Name: v.Name, Label: v.Label, Kind: v.Kind, Website: v.Website, SupportPhone: v.SupportPhone}); err != nil {
			return fmt.Errorf("labcatalog: create vendor %s: %w", v.Name, err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("labcatalog: read vendor %s: %w", v.Name, err)
	}
	if cur.Official {
		return errBuiltin("vendor", v.Name)
	}
	var patch storage.VendorPatch
	changed := false
	if cur.Label != v.Label {
		patch.Label, changed = &v.Label, true
	}
	if cur.Kind != v.Kind {
		patch.Kind, changed = &v.Kind, true
	}
	if cur.Website != v.Website {
		patch.Website, changed = &v.Website, true
	}
	if cur.SupportPhone != v.SupportPhone {
		patch.SupportPhone, changed = &v.SupportPhone, true
	}
	if !changed {
		return nil
	}
	if _, err := gw.UpdateVendor(ctx, actorID, cur.ID, patch); err != nil {
		return fmt.Errorf("labcatalog: update vendor %s: %w", v.Name, err)
	}
	return nil
}

func seedPropertyType(ctx context.Context, gw storage.Gateway, actorID string, pt PropertyType) error {
	var validation []byte
	if len(pt.Validation) > 0 {
		raw, err := json.Marshal(pt.Validation)
		if err != nil {
			return fmt.Errorf("labcatalog: marshal property type %s validation: %w", pt.Name, err)
		}
		validation = raw
	}
	cur, err := gw.GetPropertyType(ctx, pt.Name)
	if errors.Is(err, storage.ErrPropertyTypeNotFound) {
		if _, err := gw.CreatePropertyType(ctx, actorID, storage.PropertyTypeSpec{
			Name: pt.Name, Label: pt.Label, DataType: pt.DataType, Description: pt.Description, Validation: validation,
		}); err != nil {
			return fmt.Errorf("labcatalog: create property type %s: %w", pt.Name, err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("labcatalog: read property type %s: %w", pt.Name, err)
	}
	if cur.Official {
		return errBuiltin("property type", pt.Name)
	}
	var patch storage.PropertyTypePatch
	changed := false
	if cur.Label != pt.Label {
		patch.Label, changed = &pt.Label, true
	}
	if cur.Description != pt.Description {
		patch.Description, changed = &pt.Description, true
	}
	if same, err := sameJSON(cur.Validation, validation); err != nil {
		return fmt.Errorf("labcatalog: compare property type %s validation: %w", pt.Name, err)
	} else if !same {
		patch.Validation, changed = validation, true
	}
	if !changed {
		return nil
	}
	if _, err := gw.UpdatePropertyType(ctx, actorID, pt.Name, patch); err != nil {
		return fmt.Errorf("labcatalog: update property type %s: %w", pt.Name, err)
	}
	return nil
}

func seedDriver(ctx context.Context, gw storage.Gateway, actorID string, d Driver) error {
	spec, err := d.specJSON()
	if err != nil {
		return err
	}
	cur, err := gw.GetDriver(ctx, d.Name)
	if errors.Is(err, storage.ErrTypeNotFound) {
		if _, err := gw.CreateDriver(ctx, actorID, storage.Driver{Name: d.Name, Label: d.Label, Version: d.Version, Spec: spec}); err != nil {
			return fmt.Errorf("labcatalog: create driver %s: %w", d.Name, err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("labcatalog: read driver %s: %w", d.Name, err)
	}
	if cur.Official {
		return errBuiltin("driver", d.Name)
	}
	var patch storage.DriverPatch
	changed := false
	if cur.Label != d.Label {
		patch.Label, changed = &d.Label, true
	}
	if cur.Version != d.Version {
		patch.Version, changed = &d.Version, true
	}
	if same, err := sameJSON(cur.Spec, spec); err != nil {
		return fmt.Errorf("labcatalog: compare driver %s spec: %w", d.Name, err)
	} else if !same {
		patch.Spec, changed = spec, true
	}
	if !changed {
		return nil
	}
	// The lab's own catalog, written as the platform: its match lines may
	// match where its services are (#3760).
	patch.Match = storage.MatchUse{ComponentUpdate: scope.Set{All: true}, SystemUpdate: scope.Set{All: true}}
	if _, err := gw.UpdateDriver(ctx, actorID, cur.ID, patch); err != nil {
		return fmt.Errorf("labcatalog: update driver %s: %w", d.Name, err)
	}
	return nil
}

func seedProduct(ctx context.Context, gw storage.Gateway, actorID string, p Product) error {
	ref := func(s string) *string {
		if s == "" {
			return nil
		}
		return &s
	}
	cur, err := gw.GetProduct(ctx, p.Name)
	switch {
	case errors.Is(err, storage.ErrTypeNotFound):
		if _, err := gw.CreateProduct(ctx, actorID, storage.Product{
			Name: p.Name, Label: p.Label, VendorID: ref(p.Vendor), DriverID: ref(p.Driver),
			Kind: p.Kind, ComponentType: p.ComponentType,
		}); err != nil {
			return fmt.Errorf("labcatalog: create product %s: %w", p.Name, err)
		}
	case err != nil:
		return fmt.Errorf("labcatalog: read product %s: %w", p.Name, err)
	case cur.Official:
		return errBuiltin("product", p.Name)
	default:
		if patch, changed := productPatch(*cur, p); changed {
			patch.Match = storage.MatchUse{ComponentUpdate: scope.Set{All: true}, SystemUpdate: scope.Set{All: true}}
			if _, err := gw.UpdateProduct(ctx, actorID, cur.ID, patch); err != nil {
				return fmt.Errorf("labcatalog: update product %s: %w", p.Name, err)
			}
		}
	}
	return seedContract(ctx, gw, actorID, p)
}

// productPatch is what brings cur to the declared p, and whether anything
// differs. A reference is compared by name and cleared with "" (the patch's
// three-state convention).
func productPatch(cur storage.Product, p Product) (storage.ProductPatch, bool) {
	var patch storage.ProductPatch
	changed := false
	name := func(s *string) string {
		if s == nil {
			return ""
		}
		return *s
	}
	if cur.Label != p.Label {
		patch.Label, changed = &p.Label, true
	}
	if name(cur.VendorName) != p.Vendor {
		patch.VendorID, changed = &p.Vendor, true
	}
	if name(cur.DriverName) != p.Driver {
		patch.DriverID, changed = &p.Driver, true
	}
	if cur.Kind != p.Kind {
		patch.Kind, changed = &p.Kind, true
	}
	if cur.ComponentType != p.ComponentType {
		patch.ComponentType, changed = &p.ComponentType, true
	}
	return patch, changed
}

// seedContract declares each contract line the lab product carries, writing
// only a line that is missing or differs.
func seedContract(ctx context.Context, gw storage.Gateway, actorID string, p Product) error {
	if len(p.Properties) == 0 {
		return nil
	}
	have, err := gw.ListProductProperties(ctx, p.Name)
	if err != nil {
		return fmt.Errorf("labcatalog: read product %s contract: %w", p.Name, err)
	}
	byName := make(map[string]storage.ProductProperty, len(have))
	for _, pp := range have {
		byName[pp.PropertyTypeName] = pp
	}
	for _, prop := range p.Properties {
		var def json.RawMessage
		if prop.Default != "" {
			def = json.RawMessage(prop.Default)
		}
		if cur, ok := byName[prop.Name]; ok && cur.Required == prop.Required {
			if same, err := sameJSON(cur.DefaultValue, def); err == nil && same {
				continue
			}
		}
		if _, err := gw.SetProductProperty(ctx, actorID, p.Name, storage.ProductPropertySpec{
			PropertyTypeName: prop.Name, DefaultValue: def, Required: prop.Required,
		}); err != nil {
			return fmt.Errorf("labcatalog: product %s property %s: %w", p.Name, prop.Name, err)
		}
	}
	return nil
}

// sameJSON reports whether two JSON documents hold the same value, an empty
// one (absent, or JSON null) equal only to another.
func sameJSON(a, b []byte) (bool, error) {
	a, b = bytes.TrimSpace(a), bytes.TrimSpace(b)
	if bytes.Equal(a, []byte("null")) {
		a = nil
	}
	if bytes.Equal(b, []byte("null")) {
		b = nil
	}
	if len(a) == 0 || len(b) == 0 {
		return len(a) == len(b), nil
	}
	var x, y any
	if err := json.Unmarshal(a, &x); err != nil {
		return false, err
	}
	if err := json.Unmarshal(b, &y); err != nil {
		return false, err
	}
	return reflect.DeepEqual(x, y), nil
}
