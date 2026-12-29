package storagetest

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/labcatalog"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// SeedLabCatalog writes the lab's catalog into gw as a lab does (ADR-3250):
// the fictional vendors, products and drivers as local rows. Run it after
// seed.Run in a test that collects through a lab driver or staffs a lab
// product; the boot seed ships none of them.
func SeedLabCatalog(t testing.TB, gw storage.Gateway) {
	t.Helper()
	if err := labcatalog.Seed(context.Background(), gw, ""); err != nil {
		t.Fatalf("seed the lab catalog: %v", err)
	}
}

// PlantLabCatalogAsBuiltin writes the lab's catalog the way the boot seed
// did before ADR-3250, for a test that stands up an install an earlier
// release seeded: builtin, official rows through the seed's unaudited upserts,
// each contract line resolved in builtin. The services that push their data
// (#3633) and the switch's control driver (#4168) came after it and were never
// builtin, so they are left out.
func PlantLabCatalogAsBuiltin(t testing.TB, gw storage.Gateway) {
	t.Helper()
	ctx := context.Background()
	for _, v := range labcatalog.Vendors() {
		if err := gw.UpsertVendor(ctx, storage.Vendor{Name: v.Name, Official: true, Label: v.Label, Kind: v.Kind, Website: v.Website}); err != nil {
			t.Fatal(err)
		}
	}
	added := map[string]bool{"booking-service": true, "booking-service-push": true, "support-desk": true, "support-desk-api": true,
		"gantry-poe-api": true}
	for _, d := range labcatalog.Drivers() {
		if added[d.Name] {
			continue
		}
		spec, err := json.Marshal(d.Spec)
		if err != nil {
			t.Fatal(err)
		}
		if err := gw.UpsertDriver(ctx, storage.Driver{Name: d.Name, Official: true, Label: d.Label, Version: d.Version, Spec: spec}); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range labcatalog.Products() {
		if added[p.Name] {
			continue
		}
		ref := func(s string) *string {
			if s == "" {
				return nil
			}
			return &s
		}
		if err := gw.UpsertProduct(ctx, storage.Product{Name: p.Name, Official: true, Label: p.Label,
			VendorID: ref(p.Vendor), DriverID: ref(p.Driver), Kind: p.Kind, ComponentType: p.ComponentType}); err != nil {
			t.Fatal(err)
		}
		for _, line := range p.Properties {
			var def json.RawMessage
			if line.Default != "" {
				def = json.RawMessage(line.Default)
			}
			if err := gw.UpsertProductProperty(ctx, p.Name, storage.ProductPropertySpec{
				PropertyTypeName: line.Name, DefaultValue: def, Required: line.Required, ResolveIn: storage.NamespaceBuiltin,
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
}
