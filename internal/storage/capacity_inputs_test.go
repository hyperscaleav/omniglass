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

// TestCapacityInputsCountsTheSystemsOfEachStandard: each standard's systems
// are counted under its name; a system built to no standard is counted under
// none, and the platform's own system is not counted.
func TestCapacityInputsCountsTheSystemsOfEachStandard(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	gw, ctx, _ := platformGatewayDSN(t)
	all := scope.Set{All: true}
	std, err := gw.CreateStandard(ctx, "", storage.Standard{Name: "counted-room", Label: "Counted room"})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"room-1", "room-2"} {
		if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: n, StandardID: &std.ID}, all, all, all); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "no-standard"}, all, all, all); err != nil {
		t.Fatal(err)
	}
	in, err := gw.CapacityInputs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := in.SystemsByStandard["counted-room"]; got != 2 {
		t.Errorf("counted-room systems = %d, want 2 (%v)", got, in.SystemsByStandard)
	}
	if _, ok := in.SystemsByStandard[""]; ok {
		t.Errorf("a system with no standard was counted under one: %v", in.SystemsByStandard)
	}
	total := 0
	for _, n := range in.SystemsByStandard {
		total += n
	}
	if total != 2 {
		t.Errorf("systems by standard %v, want the two built to counted-room alone", in.SystemsByStandard)
	}
}

// TestCapacityInputsCountsTheSystemsBuiltToNoStandard: a system built to no
// standard is counted apart (#4227), so the forecast can say it is not
// priced; the platform's own system is never counted.
func TestCapacityInputsCountsTheSystemsBuiltToNoStandard(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	gw, ctx, _ := platformGatewayDSN(t)
	all := scope.Set{All: true}
	std, err := gw.CreateStandard(ctx, "", storage.Standard{Name: "built-room", Label: "Built room"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "built", StandardID: &std.ID}, all, all, all); err != nil {
		t.Fatal(err)
	}
	in, err := gw.CapacityInputs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if in.SystemsWithoutStandard != 0 {
		t.Errorf("systems with no standard = %d, want 0 with every system built to one", in.SystemsWithoutStandard)
	}
	if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "loose"}, all, all, all); err != nil {
		t.Fatal(err)
	}
	if in, err = gw.CapacityInputs(ctx); err != nil {
		t.Fatal(err)
	}
	if in.SystemsWithoutStandard != 1 {
		t.Errorf("systems with no standard = %d, want 1", in.SystemsWithoutStandard)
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
