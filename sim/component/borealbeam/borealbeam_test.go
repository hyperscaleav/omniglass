package borealbeam

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"testing"

	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/spec/spectest"
	"github.com/hyperscaleav/omniglass/sim/surface"
)

func TestFamilyConforms(t *testing.T) { spectest.Conform(t, Spec()) }

func TestEveryRowIsAProductThatReportsItself(t *testing.T) {
	cat, err := spec.NewCatalog(Spec())
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range Rows {
		res, ok := cat.ForProduct(r.Product)
		if !ok || res.Definition.ID() != Name {
			t.Fatalf("%s resolves to %+v", r.Product, res.Definition)
		}
		if res.Identity.Model != r.Model || res.Identity.ComponentType != "projector" || res.Identity.Summary == "" {
			t.Errorf("%s: identity = %+v", r.Product, res.Identity)
		}
		f := spectest.NewFake(Spec(), r.Product)
		var doc statusDoc
		if err := json.Unmarshal(statusRoute(f, spec.HTTPRequest{}).Body.([]byte), &doc); err != nil || doc.Component.Model != r.Model || doc.Component.Firmware != r.Firmware {
			t.Errorf("%s: status = %+v (%v)", r.Product, doc.Component, err)
		}
		if doc.Projector.LightSourceHours != r.LightSourceHours {
			t.Errorf("%s: light source hours %v, row says %v", r.Product, doc.Projector.LightSourceHours, r.LightSourceHours)
		}
	}
}

// The light source ages only while the projector is on: a minute on adds a
// minute's hours, standby adds none, and a tick writes nothing else.
func TestLightSourceAgesOnlyWhileOn(t *testing.T) {
	f := spectest.NewFake(Spec(), "boreal-beam-340")
	var aging spec.Tick
	for _, tk := range Spec().Ticks {
		if tk.Name == "light_source_aging" {
			aging = tk
		}
	}
	run := func() float64 {
		for _, c := range aging.Run(f, spec.TickContext{}) {
			_ = f.Write(c.Path, c.Value)
		}
		return spec.Float(f, pathHours)
	}
	start := spec.Float(f, pathHours)
	for i := 0; i < 3; i++ {
		run()
	}
	// Each minute adds 0.0166667 kept to the ten-thousandth, so three add 0.0501.
	if got := spec.Float(f, pathHours); math.Abs(got-start-0.0501) > 1e-9 {
		t.Fatalf("three lit minutes moved %v to %v, want 0.0501 more", start, got)
	}
	_ = f.Write(pathPower, "standby")
	before := spec.Float(f, pathHours)
	if after := run(); after != before {
		t.Fatalf("in standby the hours went %v to %v", before, after)
	}
}

// The projector has no off, only standby; the shutter blanks the picture with
// the projector still on; a reboot opens it.
func TestControlsAreTheProjectorsOwn(t *testing.T) {
	sets := map[string][]string{}
	var reboot spec.HTTPRoute
	for _, r := range Spec().HTTP {
		for _, s := range r.Sets {
			sets[s.Path] = s.Values
		}
		if r.Match == "POST /api/admin/reboot" {
			reboot = r
		}
	}
	if fmt.Sprint(sets[pathPower]) != "[on standby]" || fmt.Sprint(sets[pathShutter]) != "[open closed]" || fmt.Sprint(sets[pathInput]) != "[hdmi1 hdmi2]" {
		t.Fatalf("quick sets = %v", sets)
	}
	f := spectest.NewFake(Spec(), "boreal-beam-340")
	_ = f.Write(pathShutter, "closed")
	_ = f.Write(pathPower, "standby")
	reboot.Handle(f, spec.HTTPRequest{})
	if f.Read(pathShutter) != "open" || f.Read(pathBootEpoch) != f.Clock.Unix() || f.Read(pathPower) != "standby" {
		t.Errorf("after a reboot: shutter %v epoch %v power %v", f.Read(pathShutter), f.Read(pathBootEpoch), f.Read(pathPower))
	}
}

// SNMP: the identity arc is the Beam's own (firmware and serial), its branch
// is .6, and the hours are text where the temperature is an integer.
func TestSNMPServesTheBoreal6BranchAndTheIdentityArc(t *testing.T) {
	f := spectest.NewFake(Spec(), "boreal-beam-340")
	got := map[string]surface.OID{}
	for _, o := range surfaceOf(f).OIDs {
		got[o.OID] = o
	}
	for oid, want := range map[string]any{
		"1.3.6.1.4.1.55520.6.1.0": "12480.5", "1.3.6.1.4.1.55520.6.2.0": "open", "1.3.6.1.4.1.55520.6.3.0": "hdmi1",
		"1.3.6.1.4.1.55520.6.4.0": 36, "1.3.6.1.4.1.55520.5.1.0": "1.12.0", "1.3.6.1.2.1.1.1.0": "Beam 340",
		// The rated life, the life left (37.6% of 20,000 hours, whole
		// percent), the filter's hours since its last clean and whether a clean
		// is due, and the signal on the selected input (#3175).
		"1.3.6.1.4.1.55520.6.5.0": 20000, "1.3.6.1.4.1.55520.6.6.0": 38, "1.3.6.1.4.1.55520.6.7.0": "412.5",
		"1.3.6.1.4.1.55520.6.8.0": "clean", "1.3.6.1.4.1.55520.6.9.0": "present",
	} {
		if o, ok := got[oid]; !ok || o.Get() != want {
			t.Errorf("OID %s = %v (served %v), want %v", oid, o.Get(), ok, want)
		}
	}
	if len(got) != 14 {
		t.Errorf("serves %d OIDs, want 14", len(got))
	}
}

// The faults a projector suffers inside itself (#3175), declared as data: a
// lamp near the end of its rated life, a filter past its clean interval, and no
// signal on an input, the selected one unless named. Each held, the projector
// reads it on its own SNMP face; a healthy projector reads none of them.
func TestTheProjectorsFaultsReadOnItsOwnFace(t *testing.T) {
	oids := func(f *spectest.Fake) map[string]any {
		out := map[string]any{}
		for _, o := range surfaceOf(f).OIDs {
			out[o.OID] = o.Get()
		}
		return out
	}
	faults := map[string]spec.Fault{}
	for _, f := range Spec().Faults {
		faults[f.Name] = f
	}
	plant := func(f *spectest.Fake, name, input string) {
		t.Helper()
		pins, err := faults[name].Resolve(input, f.Read)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range pins {
			var v any = p.Value
			if n, err := strconv.ParseFloat(p.Value, 64); err == nil {
				v = n
			}
			_ = f.Write(p.Path, v)
		}
	}
	const remaining, filter, signal = "1.3.6.1.4.1.55520.6.6.0", "1.3.6.1.4.1.55520.6.8.0", "1.3.6.1.4.1.55520.6.9.0"

	lamp := spectest.NewFake(Spec(), "boreal-beam-340")
	plant(lamp, "lamp-near-end", "")
	if got := oids(lamp)[remaining]; got.(int) >= 10 {
		t.Errorf("a lamp near its end has %v%% life left, want under 10", got)
	}
	dirty := spectest.NewFake(Spec(), "boreal-beam-340")
	plant(dirty, "filter-due", "")
	if got := oids(dirty)[filter]; got != "due" {
		t.Errorf("a filter past its interval reads %v, want due", got)
	}
	dark := spectest.NewFake(Spec(), "boreal-beam-340")
	plant(dark, "no-sync", "")
	if got := oids(dark)[signal]; got != "absent" {
		t.Errorf("no sync on the selected input reads %v, want absent", got)
	}
	// Named on the input the projector is not showing, it reads nothing until
	// the projector switches to it.
	other := spectest.NewFake(Spec(), "boreal-beam-340")
	plant(other, "no-sync", "hdmi2")
	if got := oids(other)[signal]; got != "present" {
		t.Errorf("no sync on hdmi2 while showing hdmi1 reads %v, want present", got)
	}
	_ = other.Write(pathInput, "hdmi2")
	if got := oids(other)[signal]; got != "absent" {
		t.Errorf("switched to the input with no sync, it reads %v, want absent", got)
	}
}

// input-ignored (#3208): the display sits on the input named and ignores
// set-input. Its pin holds the very path set-input writes, at the input it is
// planted on, so the arbiter holds the selection there; it offers the family's
// own inputs and needs no default.
func TestInputIgnoredHoldsTheInputSetInputWrites(t *testing.T) {
	var ignored spec.Fault
	for _, x := range Spec().Faults {
		if x.Name == "input-ignored" {
			ignored = x
		}
	}
	if ignored.Name == "" || ignored.Summary == "" {
		t.Fatal("the family declares no input-ignored fault with a summary")
	}
	if fmt.Sprint(ignored.Inputs) != fmt.Sprint(inputs) {
		t.Errorf("offers %v, want the family's inputs %v", ignored.Inputs, inputs)
	}
	f := spectest.NewFake(Spec(), "boreal-beam-340")
	pins, err := ignored.Resolve("hdmi2", f.Read)
	if err != nil {
		t.Fatal(err)
	}
	if len(pins) != 1 || pins[0].Path != pathInput || pins[0].Value != "hdmi2" {
		t.Fatalf("pins = %+v, want %s held at hdmi2", pins, pathInput)
	}
	if spec.String(f, pathInput) != "hdmi1" {
		t.Errorf("a healthy family sits on %q, want hdmi1", spec.String(f, pathInput))
	}
}
