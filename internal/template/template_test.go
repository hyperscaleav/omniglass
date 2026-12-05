package template_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/labcatalog"
	"github.com/hyperscaleav/omniglass/internal/template"
)

func TestShippedCatalogLoads(t *testing.T) {
	cat := template.Shipped()
	// The shipped catalog is the standards an install builds to by component
	// type and the system templates built to them with their slots empty
	// (#3284); the templates that name a lab product are the lab's
	// (ADR-3250), and a lab offers every kind.
	for _, k := range []template.Kind{template.KindStandard, template.KindSystem} {
		if len(cat.List(k)) == 0 {
			t.Errorf("the shipped catalog holds no %s", k)
		}
	}
	for _, k := range template.Kinds {
		if len(labcatalog.Templates().List(k)) == 0 {
			t.Errorf("a lab's catalog holds no %s", k)
		}
	}
	if got, want := len(cat.List("")), 0; got == want {
		t.Fatal("the shipped catalog is empty")
	}
	// Every variant names a parent the catalog ships, and lists after the
	// kinds ahead of it: the list is ordered by kind then name.
	prev := -1
	for _, tm := range cat.List("") {
		k := indexOf(template.Kinds, tm.Kind)
		if k < prev {
			t.Errorf("%s (%s) lists after a later kind", tm.Name, tm.Kind)
		}
		prev = k
	}
}

func indexOf(ks []template.Kind, k template.Kind) int {
	for i, x := range ks {
		if x == k {
			return i
		}
	}
	return -1
}

func TestGetKindRefusesAnotherKind(t *testing.T) {
	cat := template.Shipped()
	std := cat.List(template.KindStandard)[0]
	if _, err := cat.GetKind(std.Name, template.KindStandard); err != nil {
		t.Fatalf("GetKind(%s, standard): %v", std.Name, err)
	}
	if _, err := cat.GetKind(std.Name, template.KindSystem); !errors.Is(err, template.ErrNotFound) {
		t.Fatalf("GetKind(%s, system) = %v, want ErrNotFound", std.Name, err)
	}
	if _, err := cat.Get("no-such-template"); !errors.Is(err, template.ErrNotFound) {
		t.Fatalf("Get(absent) = %v, want ErrNotFound", err)
	}
}

const stdOK = `
  - kind: standard_template
    name: base
    label: Base
    standard:
      choices:
        - name: conf
          label: Conf
          alternates:
            - { name: bar, label: Bar }
            - { name: kit, label: Kit }
      slots:
        - { name: display, label: Display, accepted_types: [display] }
        - { name: bar, label: Bar, choice: conf, alternate: bar }
        - { name: codec, label: Codec, choice: conf, alternate: kit }
        - { name: camera, label: Camera, choice: conf, alternate: kit }
      metrics:
        - { name: room-temperature, default: 21.5 }
`

func load(t *testing.T, body string) error {
	t.Helper()
	_, err := template.Load(map[string][]byte{"t.yaml": []byte("templates:\n" + body)})
	return err
}

func TestLoadAcceptsAWellFormedCatalog(t *testing.T) {
	cat, err := template.Load(map[string][]byte{"t.yaml": []byte("templates:\n" + stdOK + `
  - kind: system_template
    name: base-system
    label: Base, staffed
    system:
      standard: base
      slots:
        display: { component: panel }
        bar: { product: some-bar }
  - kind: component_template
    name: panel
    label: Panel
    component:
      product: some-panel
      attach: { inputs: { port: "161" } }
      properties: { video-input: hdmi1, power: { on: true } }
  - kind: location_template
    name: floor
    label: Floor
    location:
      type: floor
      systems: [{ template: base-system }]
      locations:
        - { type: room, name: a, systems: [{ template: base-system }] }
        - { type: room, name: b }
`)})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	std, _ := cat.GetKind("base", template.KindStandard)
	if got := string(std.Standard.Metrics[0].Default); got != "21.5" {
		t.Errorf("metric default = %s, want 21.5", got)
	}
	comp, _ := cat.GetKind("panel", template.KindComponent)
	if got := string(comp.Component.Properties["video-input"]); got != `"hdmi1"` {
		t.Errorf("declared value = %s, want the JSON string", got)
	}
	if got := comp.Component.Properties.Names(); strings.Join(got, ",") != "power,video-input" {
		t.Errorf("Names() = %v, want sorted", got)
	}
}

// A system template may leave a slot empty (#3284): a fill naming neither a
// component template nor a product is a slot the system lands without, to
// fill later. Leaving the slot out altogether is still refused, so an empty
// slot is always declared, never forgotten.
func TestLoadAcceptsADeclaredEmptySlot(t *testing.T) {
	cat, err := template.Load(map[string][]byte{"t.yaml": []byte("templates:\n" + stdOK + `
  - kind: system_template
    name: base-empty
    label: Base, empty
    system:
      standard: base
      slots:
        display: {}
        bar: {}
`)})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	sys, _ := cat.GetKind("base-empty", template.KindSystem)
	if f, ok := sys.System.Slots["display"]; !ok || !f.Empty() {
		t.Fatalf("display fill = %+v (declared %v), want a declared empty fill", f, ok)
	}
}

func TestLoadRefusesASecondDocument(t *testing.T) {
	_, err := template.Load(map[string][]byte{"t.yaml": []byte("templates:\n" + stdOK + "---\ntemplates: []\n")})
	if err == nil || !strings.Contains(err.Error(), "more than one YAML document") {
		t.Fatalf("Load = %v, want the second document refused", err)
	}
}

func TestLoadRefuses(t *testing.T) {
	cases := []struct {
		name, body, want string
	}{
		{"unknown kind", `
  - { kind: room_template, name: x, label: X }`, `unknown kind "room_template"`},
		{"no body", `
  - { kind: standard_template, name: x, label: X }`, "needs its body"},
		{"another kind's body", `
  - kind: standard_template
    name: x
    label: X
    standard: { slots: [{ name: a, label: A }] }
    component: { product: p }`, "carries a component_template body"},
		{"no label", `
  - kind: component_template
    name: x
    component: { product: p }`, "no label"},
		{"illegal name", `
  - kind: component_template
    name: Big X
    label: X
    component: { product: p }`, "not a legal name"},
		{"unknown field", `
  - kind: component_template
    name: x
    label: X
    component: { product: p, colour: red }`, "colour"},
		{"duplicate name", stdOK + stdOK, `"base" is named twice`},
		{"slot half a choice", `
  - kind: standard_template
    name: x
    label: X
    standard: { slots: [{ name: a, label: A, choice: c }] }`, "want both or neither"},
		{"slot names an unknown alternate", `
  - kind: standard_template
    name: x
    label: X
    standard: { slots: [{ name: a, label: A, choice: c, alternate: d }] }`, "unknown choice/alternate c/d"},
		{"capacity below quorum", `
  - kind: standard_template
    name: x
    label: X
    standard: { slots: [{ name: a, label: A, quorum: 3, capacity: 2 }] }`, "capacity below its quorum"},
		{"map places an undeclared slot", `
  - kind: standard_template
    name: x
    label: X
    standard:
      slots: [{ name: a, label: A }]
      map: { aspect: 1, positions: [{ slot: b, position: 1, x: 0.5, y: 0.5 }] }`, `places slot "b"`},
		{"unknown parent", `
  - kind: standard_template
    name: x
    label: X
    standard: { parent: nobody, slots: [{ name: a, label: A }] }`, `"nobody"`},
		{"preset sets the address", `
  - kind: component_template
    name: x
    label: X
    component: { product: p, attach: { inputs: { host: 10.0.0.1 } } }`, `sets "host"`},
		{"fill written with no value", stdOK + `
  - kind: system_template
    name: s
    label: S
    system:
      standard: base
      slots:
        display:
        bar: { product: p }`, `slot "display" has no fill`},
		{"fill names both", stdOK + `
  - kind: system_template
    name: s
    label: S
    system: { standard: base, slots: { display: { component: c, product: p } } }`, "names both"},
		{"fill names an unknown component template", stdOK + `
  - kind: system_template
    name: s
    label: S
    system: { standard: base, slots: { display: { component: nobody }, bar: { product: p } } }`, `"nobody"`},
		{"leaves an unconditional slot unfilled", stdOK + `
  - kind: system_template
    name: s
    label: S
    system: { standard: base, slots: { bar: { product: p } } }`, `leaves slot "display" unfilled`},
		{"fills an undeclared slot", stdOK + `
  - kind: system_template
    name: s
    label: S
    system: { standard: base, slots: { display: { product: p }, bar: { product: p }, mixer: { product: p } } }`, `slot "mixer"`},
		{"answers a choice twice", stdOK + `
  - kind: system_template
    name: s
    label: S
    system: { standard: base, slots: { display: { product: p }, bar: { product: p }, codec: { product: p }, camera: { product: p } } }`, "with both"},
		{"answers a choice in part", stdOK + `
  - kind: system_template
    name: s
    label: S
    system: { standard: base, slots: { display: { product: p }, codec: { product: p } } }`, `leaves its slot "camera" unfilled`},
		{"answers no alternate", stdOK + `
  - kind: system_template
    name: s
    label: S
    system: { standard: base, slots: { display: { product: p } } }`, "with no alternate"},
		{"place names a standard as a system", stdOK + `
  - kind: location_template
    name: p
    label: P
    location: { type: floor, systems: [{ template: base }] }`, "is a standard_template, not a system_template"},
		{"map places one position twice", `
  - kind: standard_template
    name: x
    label: X
    standard:
      slots: [{ name: a, label: A }]
      map: { aspect: 1, positions: [{ slot: a, position: 1, x: 0.5, y: 0.5 }, { slot: a, position: 1, x: 0.2, y: 0.2 }] }`, "duplicate position a/1"},
		{"system builds to a standard the catalog lacks", `
  - kind: system_template
    name: s
    label: S
    system: { standard: mr-55, slots: { whatever: { product: p } } }`, `builds to template: not in the catalog: "mr-55"`},
		{"place holds two locations of one name", `
  - kind: location_template
    name: p
    label: P
    location: { type: floor, locations: [{ type: room, name: a }, { type: room, name: a }] }`, `two locations named "a"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := load(t, tc.body)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Load = %v, want an error containing %q", err, tc.want)
			}
		})
	}
}
