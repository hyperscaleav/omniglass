package devseed

import (
	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/labcatalog"
	"github.com/hyperscaleav/omniglass/internal/seed"
)

// The catalog a lab fleet is seeded with, read without a database: the boot
// seed's shipped rows and the lab's own (internal/labcatalog, ADR-3250),
// which SeedPlan writes as local rows before anything names them.

// fleetProducts is every product a lab fleet can name: the lab's, then the
// shipped ones.
func fleetProducts() []seed.ShippedProduct {
	var out []seed.ShippedProduct
	for _, p := range labcatalog.Products() {
		out = append(out, seed.ShippedProduct{Name: p.Name, ComponentType: p.ComponentType, Driver: p.Driver})
	}
	return append(out, seed.ShippedProducts()...)
}

// fleetDriverSpec is a driver's spec, the shipped one of that name else the
// lab's.
func fleetDriverSpec(name string) (*driver.Spec, error) {
	if sp, err := seed.ShippedDriverSpec(name); err == nil {
		return sp, nil
	}
	return labcatalog.DriverSpec(name)
}
