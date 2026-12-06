package template_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/labcatalog"
	"github.com/hyperscaleav/omniglass/internal/template"
)

func TestShippedCatalogLoads(t *testing.T) {
	cat := template.Shipped()
	// The shipped catalog is the standards an install builds to by component
	// type, the one kind there is (ADR-3287); a lab offers its own beside them.
	if len(cat.List(template.KindStandard)) == 0 {
		t.Error("the shipped catalog holds no standard_template")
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
	if _, err := cat.GetKind(std.Name, template.Kind("location_template")); !errors.Is(err, template.ErrNotFound) {
		t.Fatalf("GetKind(%s, location) = %v, want ErrNotFound", std.Name, err)
	}
	if !reflect.DeepEqual(template.Kinds, []template.Kind{template.KindStandard}) {
		t.Fatalf("Kinds = %v, want the standard template alone (ADR-3287)", template.Kinds)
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
	cat, err := template.Load(map[string][]byte{"t.yaml": []byte("templates:\n" + stdOK)})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	std, _ := cat.GetKind("base", template.KindStandard)
	if got := string(std.Standard.Metrics[0].Default); got != "21.5" {
		t.Errorf("metric default = %s, want 21.5", got)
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
    location: { type: floor }`, "location"},
		{"no label", `
  - kind: standard_template
    name: x
    standard: { slots: [{ name: a, label: A }] }`, "no label"},
		{"illegal name", `
  - kind: standard_template
    name: Big X
    label: X
    standard: { slots: [{ name: a, label: A }] }`, "not a legal name"},
		{"unknown field", `
  - kind: standard_template
    name: x
    label: X
    standard: { slots: [{ name: a, label: A }], colour: red }`, "colour"},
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
		{"component template retired", `
  - kind: component_template
    name: x
    label: X`, `unknown kind "component_template"`},
		{"map places one position twice", `
  - kind: standard_template
    name: x
    label: X
    standard:
      slots: [{ name: a, label: A }]
      map: { aspect: 1, positions: [{ slot: a, position: 1, x: 0.5, y: 0.5 }, { slot: a, position: 1, x: 0.2, y: 0.2 }] }`, "duplicate position a/1"},
		{"location template retired", `
  - kind: location_template
    name: p
    label: P`, `unknown kind "location_template"`},
		{"system template retired", stdOK + `
  - kind: system_template
    name: s
    label: S`, `unknown kind "system_template"`},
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
