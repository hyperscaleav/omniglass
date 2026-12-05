package scenario

import (
	"fmt"
	"sync"

	"github.com/hyperscaleav/omniglass/internal/labcatalog"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/template"
	"github.com/hyperscaleav/omniglass/sim/component"
	"github.com/hyperscaleav/omniglass/sim/spec"
)

// Catalog is what a manifest's names are checked against: the standards, the
// products and their component types, which products the simulator serves,
// and the system types. A test hands in a small one; ShippedCatalog is the
// platform's own.
type Catalog struct {
	// Standard returns the standard template of that name.
	Standard func(name string) (*template.Standard, bool)
	// Product returns the component type the product is classified under.
	Product func(name string) (componentType string, ok bool)
	// Simulated says whether a simulator profile serves the product.
	Simulated func(product string) bool
	// Passive says whether the product has no network interface (a loudspeaker,
	// an analog microphone), so no simulator serves it and none need: it is
	// placed and staffs its slot, and nothing collects from it (#2932). Nil
	// is none.
	Passive func(product string) bool
	// Within says whether a component type falls within an accepted type,
	// self-inclusive.
	Within func(componentType, accepted string) bool
	// SystemType says whether a system type of that name is registered.
	SystemType func(name string) bool
	// Pusher says whether an emulator profile of that name has a push face,
	// so a scenario may declare it as a pusher (#1743).
	Pusher func(profile string) bool
	// Sender says whether an emulator profile of that name is a webhook
	// sender a scenario may declare (#1747): it has a webhook face naming
	// the driver that receives it, and a product of the same name the
	// simulator serves, so the lab seeds it as a component.
	Sender func(profile string) bool
	// SimProfile returns the simulator profile that serves the product, as
	// the simulator itself picks it.
	SimProfile func(product string) (string, bool)
	// Firmware returns the firmware version the simulator's device of that
	// product reports, "" when it reports none (#2790).
	Firmware func(product string) string
	// PowerSource says whether the simulated component of that product powers
	// others from outlets (#2915), so a standard may name it a feed's source.
	// Nil checks nothing.
	PowerSource func(product string) bool
}

var (
	shippedOnce sync.Once
	shippedCat  Catalog
	shippedErr  error
)

// ShippedCatalog is the catalog every lab fleet is seeded with: the template
// catalog's standards, the seeded and lab products, component types and
// system types, and the simulator's profiles.
func ShippedCatalog() (Catalog, error) {
	shippedOnce.Do(func() { shippedCat, shippedErr = loadShipped() })
	return shippedCat, shippedErr
}

func loadShipped() (Catalog, error) {
	cat, err := component.Catalog()
	if err != nil {
		return Catalog{}, fmt.Errorf("scenario: load the simulator profiles: %w", err)
	}
	return shippedOver(cat), nil
}

// shippedOver is the shipped catalog with the simulator's definitions read
// from cat, the Go families (#2829).
func shippedOver(cat *spec.Catalog) Catalog {
	tc := labcatalog.Templates()
	products := map[string]string{}
	for _, p := range seed.ShippedProducts() {
		products[p.Name] = p.ComponentType
	}
	// The lab's own products, which a lab writes before its fleet (ADR-3250).
	for _, p := range labcatalog.Products() {
		products[p.Name] = p.ComponentType
	}
	parents := seed.ShippedComponentTypeParents()
	passive := component.Accounted().Passive
	systemTypes := map[string]bool{}
	for _, st := range seed.ShippedSystemTypes() {
		systemTypes[st] = true
	}
	return Catalog{
		Standard: func(name string) (*template.Standard, bool) {
			t, err := tc.GetKind(name, template.KindStandard)
			if err != nil {
				return nil, false
			}
			return t.Standard, true
		},
		Product: func(name string) (string, bool) {
			ct, ok := products[name]
			return ct, ok
		},
		Simulated: func(product string) bool {
			_, ok := cat.ForProduct(product)
			return ok
		},
		Passive: func(product string) bool {
			_, ok := passive[product]
			return ok
		},
		SimProfile: func(product string) (string, bool) {
			r, ok := cat.ForProduct(product)
			if !ok {
				return "", false
			}
			return r.Definition.ID(), true
		},
		Firmware: func(product string) string {
			r, ok := cat.ForProduct(product)
			if !ok {
				return ""
			}
			if v := firmwareOf(r.Overlay); v != "" {
				return v
			}
			return firmwareOf(r.Definition.InitialState())
		},
		PowerSource: func(product string) bool {
			r, ok := cat.ForProduct(product)
			if !ok {
				return false
			}
			s, ok := r.Definition.(spec.Served)
			return ok && s.Handlers().Outlets != nil
		},
		Within:     func(have, accepted string) bool { return within(parents, have, accepted) },
		SystemType: func(name string) bool { return systemTypes[name] },
		Pusher: func(name string) bool {
			d, ok := cat.Lookup(name)
			return ok && d.PushFace() != nil
		},
		Sender: func(name string) bool {
			d, ok := cat.Lookup(name)
			_, product := products[name]
			return ok && product && d.WebhookFace() != nil && d.WebhookFace().Driver != ""
		},
	}
}

// within walks have's ancestry (have included) looking for accepted. The walk
// is bounded by the tree's size, so a cycle in a broken tree ends.
func within(parents map[string]string, have, accepted string) bool {
	for t, steps := have, 0; t != "" && steps <= len(parents); t, steps = parents[t], steps+1 {
		if t == accepted {
			return true
		}
	}
	return false
}

// firmwareOf reads configuration.firmware.version from a profile's defaults.
func firmwareOf(defaults map[string]any) string {
	cfg, _ := defaults["configuration"].(map[string]any)
	fw, _ := cfg["firmware"].(map[string]any)
	v, _ := fw["version"].(string)
	return v
}
