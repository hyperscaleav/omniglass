package storage_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/jackc/pgx/v5"
)

// The console greys what a slot will not take (#4009), judging it itself from
// the catalogs. This table is read by that rule's test
// (web/src/lib/slot_fit.test.ts) and by this one, which asks the real guard the
// same questions, so the two cannot drift apart.
const slotFitFixture = "../../web/src/lib/slot_fit.fixture.json"

type slotFitCases struct {
	Types    []struct{ Name, Parent string } `json:"types"`
	Products []struct{ Name, Type string }   `json:"products"`
	Slots    []struct {
		Name                  string
		Types, Products, Fits []string
	} `json:"slots"`
	Standards  []string                          `json:"standards"`
	Children   []struct{ Name, Standard string } `json:"children"`
	ChildSlots []struct {
		Name            string
		Standards, Fits []string
	} `json:"childSlots"`
}

func TestSlotFitFixtureMatchesTheAssignGuard(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	raw, err := os.ReadFile(slotFitFixture)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var fx slotFitCases
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	if len(fx.Slots) == 0 || len(fx.Products) == 0 || len(fx.ChildSlots) == 0 || len(fx.Children) == 0 {
		t.Fatal("the fixture names no cases")
	}

	ctx := context.Background()
	gw, err := storage.NewPG(ctx, storagetest.NewDSN(t))
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	all := scope.Set{All: true}

	typeIDs := map[string]string{}
	for _, ct := range fx.Types {
		spec := storage.ComponentType{Name: ct.Name, Label: ct.Name, Stem: &ct.Name}
		if ct.Parent != "" {
			id, err := uuid.Parse(typeIDs[ct.Parent])
			if err != nil {
				t.Fatalf("parent of %s: %v", ct.Name, err)
			}
			spec.ParentID = &id
		}
		made, err := gw.CreateComponentType(ctx, "", spec)
		if err != nil {
			t.Fatalf("create type %s: %v", ct.Name, err)
		}
		typeIDs[ct.Name] = made.ID.String()
	}
	productIDs := map[string]string{}
	for _, pr := range fx.Products {
		made, err := gw.CreateProduct(ctx, "", storage.Product{Name: pr.Name, Label: pr.Name, ComponentType: pr.Type})
		if err != nil {
			t.Fatalf("create product %s: %v", pr.Name, err)
		}
		productIDs[pr.Name] = made.ID
		name := pr.Name
		if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "c-" + pr.Name, ProductName: &name}, all, all, all, all, all); err != nil {
			t.Fatalf("create component of %s: %v", pr.Name, err)
		}
	}
	standardIDs := map[string]string{}
	for _, name := range fx.Standards {
		if err := gw.UpsertStandard(ctx, storage.Standard{Name: name, Label: name}); err != nil {
			t.Fatalf("create standard %s: %v", name, err)
		}
	}
	if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "fit-room"}, all, all, all); err != nil {
		t.Fatalf("create system: %v", err)
	}
	for _, c := range fx.Children {
		spec := storage.SystemSpec{Name: c.Name}
		if c.Standard != "" {
			std := c.Standard
			spec.StandardID = &std
		}
		made, err := gw.CreateSystem(ctx, "", spec, all, all, all)
		if err != nil {
			t.Fatalf("create child %s: %v", c.Name, err)
		}
		if c.Standard != "" {
			if made.StandardID == nil {
				t.Fatalf("child %s has no standard", c.Name)
			}
			standardIDs[c.Standard] = *made.StandardID
		}
	}

	declare := func(spec storage.SystemSlotSpec) {
		if _, err := gw.SetSystemSlot(ctx, "", "system", "fit-room", spec); err != nil {
			t.Fatalf("declare slot %s: %v", spec.Name, err)
		}
	}
	// The read hands the console the ids the guard compares, in the names' order.
	slot := func(name string) storage.EffectiveSlot {
		slots, err := gw.EffectiveSlots(ctx, "fit-room", all, all)
		if err != nil {
			t.Fatalf("effective slots: %v", err)
		}
		i := slices.IndexFunc(slots, func(s storage.EffectiveSlot) bool { return s.Name == name })
		if i < 0 {
			t.Fatalf("slot %s is not read back", name)
		}
		return slots[i]
	}
	idsOf := func(ids map[string]string, names []string) []string {
		out := []string{}
		for _, n := range names {
			out = append(out, ids[n])
		}
		return out
	}

	for _, s := range fx.Slots {
		declare(storage.SystemSlotSpec{Name: s.Name, Label: s.Name, AcceptedTypes: s.Types, PinnedProducts: s.Products})
		read := slot(s.Name)
		if want := idsOf(typeIDs, read.AcceptedTypes); !slices.Equal(read.AcceptedTypeIDs, want) {
			t.Fatalf("%s: accepted type ids = %v, want %v", s.Name, read.AcceptedTypeIDs, want)
		}
		if want := idsOf(productIDs, read.PinnedProducts); !slices.Equal(read.PinnedProductIDs, want) {
			t.Fatalf("%s: pinned product ids = %v, want %v", s.Name, read.PinnedProductIDs, want)
		}
		for _, pr := range fx.Products {
			err := gw.AssignSlot(ctx, "", "fit-room", s.Name, "c-"+pr.Name, all, all, all, all)
			if want := slices.Contains(s.Fits, pr.Name); want != (err == nil) {
				t.Errorf("slot %s, product %s: fits = %v, the server said %v", s.Name, pr.Name, want, err)
			}
			if err == nil {
				if err := gw.UnassignSlot(ctx, "", "fit-room", s.Name, "c-"+pr.Name, all, all, all, all); err != nil {
					t.Fatalf("unassign %s: %v", pr.Name, err)
				}
			}
		}
	}

	for _, s := range fx.ChildSlots {
		declare(storage.SystemSlotSpec{Name: s.Name, Label: s.Name, Holds: storage.SlotHoldsSystems, AcceptedStandards: s.Standards})
		read := slot(s.Name)
		if want := idsOf(standardIDs, read.AcceptedStandards); !slices.Equal(read.AcceptedStandardIDs, want) {
			t.Fatalf("%s: accepted standard ids = %v, want %v", s.Name, read.AcceptedStandardIDs, want)
		}
		for _, c := range fx.Children {
			err := gw.AssignChildSystem(ctx, "", "fit-room", s.Name, c.Name, all, all)
			if want := slices.Contains(s.Fits, c.Name); want != (err == nil) {
				t.Errorf("slot %s, child %s: fits = %v, the server said %v", s.Name, c.Name, want, err)
			}
			if err == nil {
				if err := gw.UnassignChildSystem(ctx, "", "fit-room", s.Name, c.Name, all, all); err != nil {
					t.Fatalf("unassign %s: %v", c.Name, err)
				}
			}
		}
	}
}

// A release can ship a type under a name the operator already holds, and both
// rows stay. A shipped slot means the shipped one, so the read carries ids and
// not names alone.
func TestEffectiveSlotIdsTellTwoTypesOfOneNameApart(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	all := scope.Set{All: true}
	stem := "twin"
	mine, err := gw.CreateComponentType(ctx, "", storage.ComponentType{Name: "fit-twin", Label: "Our twin", Stem: &stem})
	if err != nil {
		t.Fatalf("create the operator's type: %v", err)
	}
	// The release's row of the same name, as the boot seed writes it.
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer conn.Close(ctx)
	var shipped string
	if err := conn.QueryRow(ctx, `insert into component_type (namespace, name, label, stem, official)
		values ('builtin', 'fit-twin', 'Twin', 'twin', true) returning id::text`).Scan(&shipped); err != nil {
		t.Fatalf("ship the type: %v", err)
	}
	if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "fit-room"}, all, all, all); err != nil {
		t.Fatalf("create system: %v", err)
	}
	if _, err := gw.SetSystemSlot(ctx, "", "system", "fit-room", storage.SystemSlotSpec{Name: "twin", AcceptedTypes: []string{shipped}}); err != nil {
		t.Fatalf("declare slot: %v", err)
	}
	slots, err := gw.EffectiveSlots(ctx, "fit-room", all, all)
	if err != nil || len(slots) != 1 {
		t.Fatalf("effective slots = %v, %v", slots, err)
	}
	if got := slots[0].AcceptedTypeIDs; !slices.Equal(got, []string{shipped}) {
		t.Fatalf("accepted type ids = %v, want the shipped %s, not %s", got, shipped, mine.ID)
	}
}

// A service fills a slot only through its live link to the system (#3756), the
// last thing the guard checks. The console greys a service with no link by the
// same table (web/src/lib/slot_fit.test.ts, "services"): one with a link fits, one
// without is refused as not linked.
func TestSlotFitFixtureServicesMatchTheAssignGuard(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	raw, err := os.ReadFile(slotFitFixture)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var fx struct {
		Services []struct {
			Name         string
			Linked, Fits bool
		} `json:"services"`
	}
	if err := json.Unmarshal(raw, &fx); err != nil || len(fx.Services) == 0 {
		t.Fatalf("the fixture names no services: %v", err)
	}
	r := newFillRig(t)
	r.system("fit-room", "")
	r.slot("fit-room", "anything", 0)
	for i, s := range fx.Services {
		r.at(s.Name, "ucc-product", "")
		if s.Linked {
			r.manage(s.Name, fmt.Sprintf("R%d", i), "fit-room")
		}
		err := r.gw.AssignSlot(r.ctx, "", "fit-room", "anything", s.Name, all, all, all, all)
		var unlinked *storage.ServiceNotLinked
		if got := err == nil; got != s.Fits || (!s.Fits && !errors.As(err, &unlinked)) {
			t.Errorf("service %s (linked %v): fits = %v, the server said %v", s.Name, s.Linked, s.Fits, err)
		}
		if err == nil {
			r.must(r.gw.UnassignSlot(r.ctx, "", "fit-room", "anything", s.Name, all, all, all, all))
		}
	}
}
