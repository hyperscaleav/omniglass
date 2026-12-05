package template_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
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

// staffedFixture is a test-local catalog whose system template fills every
// slot with a lab product, the seeded fleet's: no shipped or lab template
// pins a product just so a test can exercise the fills (#3284).
const staffedFixture = `templates:
  - kind: standard_template
    name: test-room
    label: Test room
    standard:
      slots:
        - { name: video-bar, label: Video Bar, accepted_types: [video-bar] }
        - { name: main-display, label: Main Display, accepted_types: [display] }
  - kind: standard_template
    name: test-room-55
    label: Test room 55
    standard:
      parent: test-room
      slots:
        - { name: video-bar, label: Video Bar, accepted_types: [video-bar] }
        - { name: main-display, label: Main Display, accepted_types: [display], pinned_products: [boreal-edge-55] }
  - kind: system_template
    name: test-room-55-staffed
    label: Test room 55, staffed
    system:
      standard: test-room-55
      slots:
        video-bar: { product: kestrel-vroom }
        main-display: { product: boreal-edge-55 }
  - kind: system_template
    name: test-room-half
    label: Test room, half staffed
    system:
      standard: test-room
      slots:
        video-bar: { product: kestrel-vroom }
        main-display: {}
  - kind: system_template
    name: test-room-wrong
    label: Test room, a display that is no video bar
    system:
      standard: test-room
      slots:
        video-bar: { product: boreal-edge-55 }
        main-display: {}
`

// TestPlanSystemFillsToQuorumAndCreatesTheChain: a system template on a fresh
// fleet plans the fork of its standard with every ancestor, parents first,
// and a component per slot to quorum; a slot filled with a product its type
// refuses is refused naming the slot.
func TestPlanSystemFillsToQuorumAndCreatesTheChain(t *testing.T) {
	gw := seeded(t)
	ctx := context.Background()
	cat, err := template.Load(map[string][]byte{"t.yaml": []byte(staffedFixture)})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	sp, err := template.PlanSystem(ctx, gw, cat, template.SystemRequest{Template: "test-room-55-staffed"})
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	var forks []string
	for _, f := range sp.Plan.Standards {
		forks = append(forks, f.Name)
	}
	if strings.Join(forks, ",") != "test-room,test-room-55" || !sp.CreatesStandards || sp.Standard != "test-room-55" {
		t.Fatalf("forks = %v, want test-room then test-room-55", forks)
	}
	if len(sp.Pieces) != 2 {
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

// TestPlanSystemLeavesADeclaredEmptySlotEmpty (#3284): a slot the template
// leaves empty lands with no component, the system built to its standard all
// the same and short on that slot like any system missing gear; a slot the
// template fills is still filled, and one it fills with a product that
// cannot go there still refuses the whole plan, naming the slot.
func TestPlanSystemLeavesADeclaredEmptySlotEmpty(t *testing.T) {
	gw := seeded(t)
	ctx := context.Background()
	cat, err := template.Load(map[string][]byte{"t.yaml": []byte(staffedFixture)})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	sp, err := template.PlanSystem(ctx, gw, cat, template.SystemRequest{Template: "test-room-half"})
	if err != nil {
		t.Fatalf("plan a half-staffed template: %v", err)
	}
	if len(sp.Pieces) != 1 || sp.Pieces[0].Slot != "video-bar" {
		t.Fatalf("pieces = %+v, want the video bar alone", sp.Pieces)
	}
	if _, err := template.PlanSystem(ctx, gw, cat, template.SystemRequest{Template: "test-room-half",
		Attach: map[string][]template.Inputs{"main-display": {{"host": "10.0.0.1"}}}}); !errors.Is(err, template.ErrInvalid) {
		t.Fatalf("an attach to the empty slot: %v, want an ErrInvalid", err)
	}
	// On a choice, a fill of the wrong type is refused for its type, not
	// for the planner having taken the other alternate (which sorts first).
	choice, err := template.Load(map[string][]byte{"c.yaml": []byte(`templates:
  - kind: standard_template
    name: either-room
    label: Either room
    standard:
      choices: [{ name: c, label: C, alternates: [{ name: b, label: B }, { name: a, label: A }] }]
      slots:
        - { name: x, label: X, accepted_types: [display], choice: c, alternate: a }
        - { name: y, label: Y, accepted_types: [display], choice: c, alternate: b }
  - kind: system_template
    name: either-wrong
    label: Either, wrong
    system: { standard: either-room, slots: { y: { product: kestrel-vroom } } }
`)})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if _, err := template.PlanSystem(ctx, gw, choice, template.SystemRequest{Template: "either-wrong"}); !errors.Is(err, template.ErrInvalid) || !strings.Contains(err.Error(), "y (no template product is a display") {
		t.Fatalf("a wrong fill on a choice: %v, want the slot refused for its type", err)
	}
	_, err = template.PlanSystem(ctx, gw, cat, template.SystemRequest{Template: "test-room-wrong"})
	if !errors.Is(err, template.ErrInvalid) || !strings.Contains(err.Error(), "video-bar (") || strings.Contains(err.Error(), "main-display") {
		t.Fatalf("a fill of the wrong type beside an empty slot: %v, want an ErrInvalid naming the filled slot alone", err)
	}
}

// TestTheShippedMeetingRoomPlansOnTheBootSeedAlone (#3284): every install
// offers the Meeting Room system template, built to Simple Meeting Room with
// both slots empty, and it plans on a fleet holding nothing but the boot
// seed: the standard created from its template, no component, nothing to attach.
func TestTheShippedMeetingRoomPlansOnTheBootSeedAlone(t *testing.T) {
	if testing.Short() {
		t.Skip("needs Postgres")
	}
	gw := storagetest.NewDB(t)
	ctx := context.Background()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	sp, err := template.PlanSystem(ctx, gw, template.Shipped(), template.SystemRequest{Template: "meeting-room-system"})
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	var forks []string
	for _, f := range sp.Plan.Standards {
		forks = append(forks, f.Name)
	}
	if sp.Standard != "simple-meeting-room" || strings.Join(forks, ",") != "simple-meeting-room" || len(sp.Pieces) != 0 {
		t.Fatalf("plan = standard %s, creates %v, pieces %+v; want simple-meeting-room created and no component", sp.Standard, forks, sp.Pieces)
	}
}
