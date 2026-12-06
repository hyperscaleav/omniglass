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

const locationFixture = `templates:
  - kind: location_template
    name: annex-wing
    label: An annex wing
    location:
      type: building
      locations:
        - { type: annex, name: a1 }
  - kind: location_template
    name: upside-down
    label: Upside down
    location:
      type: room
      locations:
        - { type: floor, name: f1 }
  - kind: location_template
    name: plain-floor
    label: A floor
    location:
      type: floor
`

// TestPlanLocationsRefusesWhatTheFleetCannotHold: a subtree naming a type the
// fleet lacks is refused naming the type, a nesting its types refuse is
// refused naming the pair, and a root with no name and no name rule is
// refused naming the type. Nothing is keyed on any particular type: the
// fixture's types are only what the seed happens to ship.
func TestPlanLocationsRefusesWhatTheFleetCannotHold(t *testing.T) {
	gw := seeded(t)
	ctx := context.Background()
	cat, err := template.Load(map[string][]byte{"p.yaml": []byte(locationFixture)})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	for _, tc := range []struct{ tmpl, name, want string }{
		{"annex-wing", "w", "names location type annex, which this fleet does not hold"},
		{"upside-down", "r", "places a floor under a room"},
		{"plain-floor", "", "a floor needs a name"},
	} {
		_, err := template.PlanLocations(ctx, gw, cat, template.LocationRequest{Template: tc.tmpl, Name: tc.name})
		if !errors.Is(err, template.ErrInvalid) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want an ErrInvalid containing %q", tc.tmpl, err, tc.want)
		}
	}
	if _, err := template.PlanLocations(ctx, gw, cat, template.LocationRequest{Template: "plain-floor", Name: "f1"}); err != nil {
		t.Errorf("a named floor: %v", err)
	}
}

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
		return template.PlanSystemFromStandard(ctx, gw, lab, template.SystemFromStandardRequest{System: storage.SystemSpec{StandardID: &std}, Slots: slots})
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
	if len(sp.Plan.Standards) != 0 || sp.CreatesStandards || len(sp.Pieces) != 0 || len(sp.EmptySlots) != 4 {
		t.Fatalf("no choices = %+v, want no standard created, no component and every slot empty", sp)
	}
	sp, err = plan("mr55", map[string]template.SlotChoice{"main-display": {Product: "boreal-edge-55"}, "video-bar": {Product: "kestrel-vroom"}})
	if err != nil {
		t.Fatalf("plan two choices: %v", err)
	}
	if got := strings.Join(sortedCopy(strings.Split(slotsOf(sp), ",")), ","); got != "main-display=boreal-edge-55,video-bar=kestrel-vroom" {
		t.Fatalf("pieces = %s, want the two chosen", got)
	}
	if got := strings.Join(sortedCopy(sp.EmptySlots), ","); got != "scheduling-panel,touch-control" {
		t.Fatalf("empty slots = %s, want the two not chosen", got)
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
	if _, err := template.PlanSystemFromStandard(ctx, gw, lab, template.SystemFromStandardRequest{Slots: map[string]template.SlotChoice{"a": {Product: "b"}}}); !errors.Is(err, template.ErrInvalid) {
		t.Fatalf("slots with no standard: %v, want ErrInvalid", err)
	}
}

func sortedCopy(xs []string) []string {
	out := append([]string(nil), xs...)
	sort.Strings(out)
	return out
}
