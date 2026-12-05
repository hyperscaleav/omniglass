package template_test

import (
	"context"
	"errors"
	"sort"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/labcatalog"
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

// TestPlanSystemFillsToQuorumAndCreatesTheChain: a system template on a fresh
// fleet plans the fork of its standard with every ancestor, parents first,
// and a component per slot to quorum; a slot filled with a product its type
// refuses is refused naming the slot.
func TestPlanSystemFillsToQuorumAndCreatesTheChain(t *testing.T) {
	gw := seeded(t)
	ctx := context.Background()
	sp, err := template.PlanSystem(ctx, gw, labcatalog.Templates(), template.SystemRequest{Template: "mr55-system"})
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	var forks []string
	for _, f := range sp.Plan.Standards {
		forks = append(forks, f.Name)
	}
	if strings.Join(forks, ",") != "meeting-room,mr55" || !sp.CreatesStandards || sp.Standard != "mr55" {
		t.Fatalf("forks = %v, want meeting-room then mr55", forks)
	}
	if len(sp.Pieces) != 4 {
		t.Fatalf("pieces = %+v, want one per slot", sp.Pieces)
	}

	bad, err := template.Load(map[string][]byte{"s.yaml": []byte(`templates:
  - kind: standard_template
    name: one-screen
    label: One screen
    standard: { slots: [{ name: screen, label: Screen, quorum: 2, accepted_types: [display] }] }
  - kind: system_template
    name: wrong-screen
    label: Wrong
    system: { standard: one-screen, slots: { screen: { product: boreal-cast-m1 } } }
`)})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if _, err := template.PlanSystem(ctx, gw, bad, template.SystemRequest{Template: "wrong-screen"}); !errors.Is(err, template.ErrInvalid) || !strings.Contains(err.Error(), "screen (") {
		t.Fatalf("a fill of the wrong type: %v, want an ErrInvalid naming the slot", err)
	}
}

// TestPlanSystemFromStandardStaffsOnlySinglePins: a system built to a standard
// plans a component for every slot pinning exactly one product, to its quorum,
// and leaves a slot with no pin, or several, empty (#3289). An attach naming a
// slot the plan leaves empty is refused naming it; an unknown standard is not
// found.
func TestPlanSystemFromStandardStaffsOnlySinglePins(t *testing.T) {
	gw := seeded(t)
	ctx := context.Background()
	sp, err := template.PlanSystemFromStandard(ctx, gw, labcatalog.Templates(), template.SystemFromStandardRequest{Standard: "mr55"})
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	var forks []string
	for _, f := range sp.Plan.Standards {
		forks = append(forks, f.Name)
	}
	if strings.Join(forks, ",") != "meeting-room,mr55" || !sp.CreatesStandards || sp.Standard != "mr55" {
		t.Fatalf("forks = %v, want meeting-room then mr55", forks)
	}
	if len(sp.Pieces) != 1 || sp.Pieces[0].Slot != "main-display" || sp.Pieces[0].Product != "boreal-edge-55" {
		t.Fatalf("pieces = %+v, want the pinned main display alone", sp.Pieces)
	}
	if got := strings.Join(sortedCopy(sp.EmptySlots), ","); got != "scheduling-panel,touch-control,video-bar" {
		t.Fatalf("empty slots = %s, want every unpinned slot", got)
	}

	multi, err := template.Load(map[string][]byte{"s.yaml": []byte(`templates:
  - kind: standard_template
    name: two-screens
    label: Two screens
    standard:
      slots:
        - { name: left, label: Left, quorum: 2, accepted_types: [display], pinned_products: [boreal-edge-55] }
        - { name: right, label: Right, accepted_types: [display], pinned_products: [boreal-edge-55, boreal-edge-65] }
        - { name: player, label: Player, accepted_types: [media-player] }
`)})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	sp, err = template.PlanSystemFromStandard(ctx, gw, multi, template.SystemFromStandardRequest{Standard: "two-screens"})
	if err != nil {
		t.Fatalf("plan two-screens: %v", err)
	}
	if len(sp.Pieces) != 2 || sp.Pieces[0].Slot != "left" || sp.Pieces[1].Slot != "left" {
		t.Fatalf("pieces = %+v, want two for left, filled to its quorum", sp.Pieces)
	}
	if got := strings.Join(sortedCopy(sp.EmptySlots), ","); got != "player,right" {
		t.Fatalf("empty slots = %s, want the unpinned and the twice-pinned slot", got)
	}

	_, err = template.PlanSystemFromStandard(ctx, gw, multi, template.SystemFromStandardRequest{Standard: "two-screens",
		Outpost: "edge-1", Attach: map[string][]template.Inputs{"right": {{"host": "10.0.0.1"}}}})
	if !errors.Is(err, template.ErrInvalid) || !strings.Contains(err.Error(), "slot right") {
		t.Fatalf("attach to an empty slot: %v, want an ErrInvalid naming the slot", err)
	}
	// Of a choice one alternate is staffed, the first whose slots all fill;
	// the other's slots, a single pin among them, land empty and are listed.
	choice, err := template.Load(map[string][]byte{"c.yaml": []byte(`templates:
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
		t.Fatalf("load lobby: %v", err)
	}
	sp, err = template.PlanSystemFromStandard(ctx, gw, choice, template.SystemFromStandardRequest{Standard: "lobby"})
	if err != nil {
		t.Fatalf("plan lobby: %v", err)
	}
	if len(sp.Pieces) != 1 || sp.Pieces[0].Slot != "screen" || strings.Join(sp.EmptySlots, ",") != "tiles" {
		t.Fatalf("lobby pieces = %+v empty %v, want the panel alternate's screen and tiles empty", sp.Pieces, sp.EmptySlots)
	}
	if _, err := template.PlanSystemFromStandard(ctx, gw, multi, template.SystemFromStandardRequest{Standard: "nope"}); !errors.Is(err, template.ErrNotFound) {
		t.Fatalf("unknown standard: %v, want ErrNotFound", err)
	}
}

func sortedCopy(xs []string) []string {
	out := append([]string(nil), xs...)
	sort.Strings(out)
	return out
}
