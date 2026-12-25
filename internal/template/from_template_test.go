package template_test

import (
	"context"
	"errors"
	"sort"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/labcatalog"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/template"
)

// TestPlanSystemFromStandardStaffsTheChosenProducts: a system built to a
// standard the fleet holds gets a component for each slot the operator chose
// a product for, to the slot's quorum, and every other slot lands empty;
// nothing is chosen for the caller (#3289, ruled 2026-12-05). A product the
// slot does not take is refused naming the slot, as is a choice answered two
// ways; a standard the fleet does not hold is the system create's own
// unknown-standard refusal.
func TestPlanSystemFromStandardStaffsTheChosenProducts(t *testing.T) {
	gw := seeded(t)
	ctx := context.Background()
	lab := labcatalog.Templates()
	fixture, err := template.Load(map[string][]byte{"s.yaml": []byte(`templates:
  - kind: standard_template
    name: two-screens
    label: Two screens
    standard:
      slots:
        - { name: left, label: Left, quorum: 2, accepted_types: [display], pinned_products: [boreal-edge-55] }
        - { name: right, label: Right, accepted_types: [display], pinned_products: [boreal-edge-55, boreal-edge-65] }
  - kind: standard_template
    name: lobby
    label: Lobby
    standard:
      choices:
        - name: signage
          label: Signage
          alternates:
            - { name: panel, label: Panel }
            - { name: wall, label: Wall }
      slots:
        - { name: screen, label: Screen, accepted_types: [display], pinned_products: [boreal-edge-55], choice: signage, alternate: panel }
        - { name: tiles, label: Tiles, accepted_types: [display], pinned_products: [boreal-edge-65], choice: signage, alternate: wall }
`)})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	plan := func(std string, slots map[string]template.SlotChoice) (template.SystemPlan, error) {
		return template.PlanSystemFromStandard(ctx, gw, template.SystemFromStandardRequest{System: storage.SystemSpec{StandardID: &std}, Slots: slots})
	}
	slotsOf := func(sp template.SystemPlan) string {
		var out []string
		for _, p := range sp.Pieces {
			out = append(out, p.Slot+"="+p.Product)
		}
		return strings.Join(out, ",")
	}

	// A standard the fleet does not hold is refused; nothing creates it.
	if _, err := plan("mr55", nil); !errors.Is(err, storage.ErrUnknownStandard) {
		t.Fatalf("an unheld standard: %v, want ErrUnknownStandard", err)
	}
	for _, c := range []*template.Catalog{lab, fixture} {
		if _, err := template.CreateAllStandards(ctx, gw, c, ""); err != nil {
			t.Fatalf("hold the standards: %v", err)
		}
	}

	sp, err := plan("mr55", nil)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if len(sp.Pieces) != 0 || len(sp.EmptySlots) != 5 {
		t.Fatalf("no choices = %+v, want no component and every slot empty", sp)
	}
	sp, err = plan("mr55", map[string]template.SlotChoice{"main-display": {Product: "boreal-edge-55"}, "video-bar": {Product: "kestrel-vroom"}})
	if err != nil {
		t.Fatalf("plan two choices: %v", err)
	}
	if got := strings.Join(sortedCopy(strings.Split(slotsOf(sp), ",")), ","); got != "main-display=boreal-edge-55,video-bar=kestrel-vroom" {
		t.Fatalf("pieces = %s, want the two chosen", got)
	}
	if got := strings.Join(sortedCopy(sp.EmptySlots), ","); got != "meeting-service,scheduling-panel,touch-control" {
		t.Fatalf("empty slots = %s, want the two not chosen and the service's", got)
	}
	for _, tc := range []struct {
		slots map[string]template.SlotChoice
		want  string
	}{
		{map[string]template.SlotChoice{"main-display": {Product: "boreal-edge-65"}}, "slot main-display pins boreal-edge-55, not boreal-edge-65"},
		{map[string]template.SlotChoice{"video-bar": {Product: "boreal-cast-m1"}}, "slot video-bar accepts video-bar"},
		{map[string]template.SlotChoice{"touch-control": {Attach: []template.Inputs{{"host": "10.0.0.1"}}}}, "choose a product for it"},
		{map[string]template.SlotChoice{"nope": {Product: "kestrel-vroom"}}, "slot nope is not a slot of standard mr55"},
	} {
		if _, err := plan("mr55", tc.slots); !errors.Is(err, template.ErrInvalid) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v: %v, want an ErrInvalid containing %q", tc.slots, err, tc.want)
		}
	}
	// Several pins offer those: the operator takes one, and a slot of quorum two gets two.
	sp, err = plan("two-screens", map[string]template.SlotChoice{"left": {Product: "boreal-edge-55"}, "right": {Product: "boreal-edge-65"}})
	if err != nil {
		t.Fatalf("plan two-screens: %v", err)
	}
	if got := slotsOf(sp); got != "left=boreal-edge-55,left=boreal-edge-55,right=boreal-edge-65" {
		t.Fatalf("two-screens pieces = %s", got)
	}
	// A choice is answered one way; the alternate not chosen lands empty, and
	// with nothing chosen nothing is staffed.
	if _, err := plan("lobby", map[string]template.SlotChoice{"screen": {Product: "boreal-edge-55"}, "tiles": {Product: "boreal-edge-65"}}); !errors.Is(err, template.ErrInvalid) || !strings.Contains(err.Error(), "choice signage with both") {
		t.Fatalf("both alternates: %v, want a refusal naming the choice", err)
	}
	sp, err = plan("lobby", map[string]template.SlotChoice{"tiles": {Product: "boreal-edge-65"}})
	if err != nil || slotsOf(sp) != "tiles=boreal-edge-65" || strings.Join(sp.EmptySlots, ",") != "screen" {
		t.Fatalf("lobby wall = %+v (%v), want tiles staffed and screen empty", sp, err)
	}
	if sp, err = plan("lobby", nil); err != nil || len(sp.Pieces) != 0 {
		t.Fatalf("lobby with nothing chosen = %+v (%v), want nothing staffed", sp, err)
	}
	// Slots with no standard named are refused.
	if _, err := template.PlanSystemFromStandard(ctx, gw, template.SystemFromStandardRequest{Slots: map[string]template.SlotChoice{"a": {Product: "b"}}}); !errors.Is(err, template.ErrInvalid) {
		t.Fatalf("slots with no standard: %v, want ErrInvalid", err)
	}
}

func sortedCopy(xs []string) []string {
	out := append([]string(nil), xs...)
	sort.Strings(out)
	return out
}

// TestASystemGivenSlotsIsBuiltToTheStandardItsUUIDAddresses: an operator holds
// a standard a later release also ships under the same name (#1432), so a bare
// name reaches theirs; a create given slots that addresses the shipped one by
// its uuid is planned against the shipped one's slots and built to that row,
// never to the operator's same-named one (#3289).
func TestASystemGivenSlotsIsBuiltToTheStandardItsUUIDAddresses(t *testing.T) {
	gw := seeded(t)
	ctx := context.Background()
	if _, err := gw.CreateStandard(ctx, "", storage.Standard{Name: "twin", Label: "Ours"}); err != nil {
		t.Fatalf("the operator's standard: %v", err)
	}
	if _, err := gw.SetSystemSlot(ctx, "", "standard", "twin", storage.SystemSlotSpec{Name: "ours-only", Quorum: new(1), AcceptedTypes: []string{"display"}}); err != nil {
		t.Fatalf("the operator's slot: %v", err)
	}
	if err := gw.UpsertStandard(ctx, storage.Standard{Name: "twin", Label: "Shipped", Official: true}); err != nil {
		t.Fatalf("a release shipping the same name: %v", err)
	}
	var shipped string
	all, err := gw.ListStandards(ctx)
	if err != nil {
		t.Fatalf("list standards: %v", err)
	}
	for _, st := range all {
		if st.Name == "twin" && st.Official {
			shipped = st.ID
		}
	}
	if shipped == "" {
		t.Fatal("the shipped twin is not listed")
	}
	if _, err := gw.SetSystemSlot(ctx, "", "standard", shipped, storage.SystemSlotSpec{Name: "shipped-only", Quorum: new(1), AcceptedTypes: []string{"display"}}); err != nil {
		t.Fatalf("the shipped slot: %v", err)
	}

	sp, err := template.PlanSystemFromStandard(ctx, gw, template.SystemFromStandardRequest{
		System: storage.SystemSpec{StandardID: &shipped},
		Slots:  map[string]template.SlotChoice{"shipped-only": {Product: "boreal-edge-55"}},
	})
	if err != nil {
		t.Fatalf("plan against the shipped twin by uuid: %v", err)
	}
	if len(sp.Plan.Systems) != 1 || sp.Plan.Systems[0].System.StandardID == nil || *sp.Plan.Systems[0].System.StandardID != shipped {
		t.Fatalf("planned system standard = %+v, want the shipped twin's uuid %s", sp.Plan.Systems, shipped)
	}
	if strings.Join(sp.EmptySlots, ",") != "" || len(sp.Pieces) != 1 || sp.Pieces[0].Slot != "shipped-only" {
		t.Fatalf("plan = %+v, want the shipped twin's one slot staffed", sp)
	}
}
