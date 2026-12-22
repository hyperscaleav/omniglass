package spec_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/spec/spectest"
)

// noSync is a fault that takes an input: the selected one unless named.
var noSync = spec.Fault{Name: "no-sync", Summary: "The input has no signal", Input: "status.video.input", Inputs: []string{"hdmi1", "hdmi2"},
	Pins: []spec.FaultPin{{Path: "status.video.sync.{input}", Value: "absent"}}}

func withFaults(faults ...spec.Fault) spec.Spec {
	s := spectest.Spec()
	s.State["status"].(map[string]any)["video"].(map[string]any)["sync"] = map[string]any{"hdmi1": "present", "hdmi2": "present"}
	s.Faults = faults
	return s
}

// A family declares its faults as data (#3175): a fault resolves to the state
// paths it holds, its input the one named or else the one the component has
// selected, and refuses an input it does not offer.
func TestAFaultResolvesToItsPins(t *testing.T) {
	read := func(path string) any {
		if path == "status.video.input" {
			return "hdmi2"
		}
		return nil
	}
	for _, tc := range []struct {
		input string
		want  []spec.FaultPin
	}{
		{"", []spec.FaultPin{{Path: "status.video.sync.hdmi2", Value: "absent"}}},
		{"hdmi1", []spec.FaultPin{{Path: "status.video.sync.hdmi1", Value: "absent"}}},
	} {
		got, err := noSync.Resolve(tc.input, read)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("no-sync on %q = %+v, want %+v", tc.input, got, tc.want)
		}
	}
	if _, err := noSync.Resolve("dp1", read); err == nil || !strings.Contains(err.Error(), "dp1") {
		t.Errorf("an input the fault does not offer resolved: %v", err)
	}
	lamp := spec.Fault{Name: "lamp-near-end", Pins: []spec.FaultPin{{Path: "status.device.power", Value: "on"}}}
	if _, err := lamp.Resolve("hdmi1", read); err == nil {
		t.Error("a fault that takes no input resolved one")
	}
}

// A family whose faults name a path its state does not hold, repeat a name, or
// hold nothing is refused when the catalog is built.
func TestACatalogRefusesAFaultItCannotHold(t *testing.T) {
	if _, err := spec.NewCatalog(withFaults(noSync)); err != nil {
		t.Fatalf("a faithful fault refused: %v", err)
	}
	for name, f := range map[string][]spec.Fault{
		"an unknown path": {{Name: "x", Pins: []spec.FaultPin{{Path: "status.nothing", Value: "1"}}}},
		"an unknown input path": {{Name: "x", Input: "status.video.inputs", Inputs: []string{"hdmi1"},
			Pins: []spec.FaultPin{{Path: "status.video.sync.{input}", Value: "absent"}}}},
		"no pins":                {{Name: "x"}},
		"no name":                {{Pins: []spec.FaultPin{{Path: "status.device.power", Value: "off"}}}},
		"a name twice":           {noSync, noSync},
		"an input path no input": {{Name: "x", Pins: []spec.FaultPin{{Path: "status.video.sync.{input}", Value: "absent"}}}},
	} {
		if _, err := spec.NewCatalog(withFaults(f...)); err == nil {
			t.Errorf("%s: the catalog built", name)
		}
	}
	cat, _ := spec.NewCatalog(withFaults(noSync))
	r, _ := cat.ForProduct(spectest.Rows[0].Product)
	if got := spec.FaultsOf(r.Definition); len(got) != 1 || got[0].Name != "no-sync" {
		t.Errorf("the family's faults = %+v, want no-sync", got)
	}
}

// A fault may hold a path at the input it is planted on (#3208: a display that
// ignores set-input stays on the input named), so "{input}" stands in a pin's
// value as well as its path.
func TestAFaultCanHoldAPathAtItsInput(t *testing.T) {
	stuck := spec.Fault{Name: "input-ignored", Input: "status.video.input", Inputs: []string{"hdmi1", "hdmi2"},
		Pins: []spec.FaultPin{{Path: "status.video.input", Value: "{input}"}}}
	got, err := stuck.Resolve("hdmi2", func(string) any { return "hdmi1" })
	if err != nil {
		t.Fatal(err)
	}
	if want := []spec.FaultPin{{Path: "status.video.input", Value: "hdmi2"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("input-ignored on hdmi2 = %+v, want %+v", got, want)
	}
	if _, err := spec.NewCatalog(withFaults(stuck)); err != nil {
		t.Errorf("a fault holding its input path at its input was refused: %v", err)
	}
}

// A fault whose input names something with no selection of its own (an output of
// a router) declares no input path and needs one named.
func TestAFaultWithNoSelectedInputNeedsOneNamed(t *testing.T) {
	stuck := spec.Fault{Name: "routing-stuck", Inputs: []string{"a", "b"},
		Pins: []spec.FaultPin{{Path: "status.video.sync.{input}", Value: "x"}}}
	if _, err := stuck.Resolve("", func(string) any { return nil }); err == nil || !strings.Contains(err.Error(), "needs an input") {
		t.Errorf("no input named resolved: %v", err)
	}
	if _, err := stuck.Resolve("c", func(string) any { return nil }); err == nil {
		t.Error("an input the fault does not offer resolved")
	}
	if err := spec.CheckFault(defOf(t, stuck), "routing-stuck", "a"); err != nil {
		t.Errorf("an offered input was refused: %v", err)
	}
	if err := spec.CheckFault(defOf(t, stuck), "routing-stuck", "c"); err == nil {
		t.Error("an input it does not offer passed")
	}
	// Planted with no input it is refused at the route, not left to hold
	// nothing in the simulator (review of #3208).
	if err := spec.CheckFault(defOf(t, stuck), "routing-stuck", ""); err == nil || !strings.Contains(err.Error(), "needs an input") {
		t.Errorf("no input named passed the check: %v", err)
	}
}

func defOf(t *testing.T, f spec.Fault) spec.Definition {
	t.Helper()
	s := withFaults(f)
	s.State["status"].(map[string]any)["video"].(map[string]any)["sync"] = map[string]any{"a": "present", "b": "present", "hdmi1": "present", "hdmi2": "present"}
	cat, err := spec.NewCatalog(s)
	if err != nil {
		t.Fatal(err)
	}
	r, _ := cat.ForProduct(spectest.Rows[0].Product)
	return r.Definition
}

// A fault may hold an element of a list its state keeps (#3220, a DSP's strip
// by its index), and is refused past the list's end.
func TestAFaultHoldsAListElementByItsIndex(t *testing.T) {
	strips := func(faults ...spec.Fault) spec.Spec {
		s := withFaults(faults...)
		s.State["status"].(map[string]any)["strips"] = []any{map[string]any{"peak_db": -42}, map[string]any{"peak_db": -38}}
		return s
	}
	if _, err := spec.NewCatalog(strips(spec.Fault{Name: "clip", Pins: []spec.FaultPin{{Path: "status.strips.1.peak_db", Value: "0"}}})); err != nil {
		t.Errorf("a fault on the second strip refused: %v", err)
	}
	for _, path := range []string{"status.strips.2.peak_db", "status.strips.x.peak_db", "status.strips.0.gain"} {
		if _, err := spec.NewCatalog(strips(spec.Fault{Name: "clip", Pins: []spec.FaultPin{{Path: path, Value: "0"}}})); err == nil {
			t.Errorf("a fault on %s built", path)
		}
	}
}

// A product may declare faults of its own (#3807): checked against the
// family's state with its own state merged over it, so a model with more list
// elements may hold the later ones and another may not. A product's component
// is offered the family's faults and its own.
func TestAProductDeclaresFaultsOnItsOwnState(t *testing.T) {
	strip := func(n int) spec.Fault {
		return spec.Fault{Name: "clip", Pins: []spec.FaultPin{{Path: "status.strips." + string(rune('0'+n)) + ".peak_db", Value: "0"}}}
	}
	build := func(onModel spec.Fault) (*spec.Catalog, error) {
		s := withFaults(noSync)
		s.State["status"].(map[string]any)["strips"] = []any{map[string]any{"peak_db": -42}}
		s.Models[0].State = map[string]any{"status": map[string]any{"strips": []any{map[string]any{"peak_db": -42}, map[string]any{"peak_db": -38}}}}
		s.Models[0].Faults = []spec.Fault{onModel}
		return spec.NewCatalog(s)
	}
	cat, err := build(strip(1))
	if err != nil {
		t.Fatalf("a model fault on a strip its own state holds refused: %v", err)
	}
	if _, err := build(strip(2)); err == nil {
		t.Error("a model fault on a strip no state holds built")
	}
	r, _ := cat.ForProduct(spectest.Rows[0].Product)
	var names []string
	for _, f := range spec.FaultsOfProduct(r) {
		names = append(names, f.Name)
	}
	if !reflect.DeepEqual(names, []string{"no-sync", "clip"}) {
		t.Errorf("the product's faults = %v, want the family's then its own", names)
	}
	if err := spec.CheckFaultIn(spec.FaultsOfProduct(r), "clip", ""); err != nil {
		t.Errorf("the product's own fault refused: %v", err)
	}
	if err := spec.CheckFaultIn(spec.FaultsOf(r.Definition), "clip", ""); err == nil {
		t.Error("the family alone offers the product's fault")
	}
}
