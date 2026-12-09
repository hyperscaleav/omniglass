package storage_test

import (
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// TestCapacityInputsCountsAnUntypedSystem: a system with no system_type is a
// volume like any other, counted under the empty type name, while the
// platform's own system is not.
func TestCapacityInputsCountsAnUntypedSystem(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	gw, ctx, _ := platformGatewayDSN(t)
	all := scope.Set{All: true}
	before, err := gw.CapacityInputs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "loose"}, all, all, all); err != nil {
		t.Fatal(err)
	}
	after, err := gw.CapacityInputs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := after.SystemsByType[""] - before.SystemsByType[""]; got != 1 {
		t.Errorf("untyped systems went from %d to %d, want one more", before.SystemsByType[""], after.SystemsByType[""])
	}
}

// TestCountProductComponents: the count is of the product's own components,
// by name, and an unknown product is not found.
func TestCountProductComponents(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	gw, ctx, _ := platformGatewayDSN(t)
	all := scope.Set{All: true}
	prod, err := gw.CreateProduct(ctx, "", storage.Product{Name: "counted", Label: "Counted"})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"c-1", "c-2"} {
		if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: n, ProductName: &prod.Name}, all, all, all, all, all); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "c-other"}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	if n, err := gw.CountProductComponents(ctx, "counted"); err != nil || n != 2 {
		t.Errorf("count = %d, %v, want 2", n, err)
	}
	if _, err := gw.CountProductComponents(ctx, "no-such-product"); err == nil {
		t.Error("an unknown product counted")
	}
}
