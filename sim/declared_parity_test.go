package sim

import (
	"testing"

	"github.com/hyperscaleav/omniglass/sim/component/gantrypoe"
	"github.com/hyperscaleav/omniglass/sim/spec"
)

// poeCut is the rule the simulator used to darken what a PoE port feeds,
// before the switch declared its ports (#3807): the port powers its component,
// and either its switch is dark or a pin holds its PoE off. It stays as the
// oracle the declared ports are held to (#3831). Pure.
func poeCut(capable, switchDark bool, heldPoE string) bool {
	return capable && (switchDark || heldPoE == "off")
}

// The switch's declared ports cut a port's PoE exactly where the old rule did:
// a port that powers its peer delivers nothing while the switch is dark or its
// PoE is off, and a port that does not power its peer never feeds it (#3831).
func TestTheSwitchsDeclaredPoECutsWhereTheOldRuleDid(t *testing.T) {
	decl := gantrypoe.Spec().Models[0].Ports
	if decl == nil {
		t.Fatal("the switch declares no ports")
	}
	capable, plain := decl.List[1], decl.List[2] // the camera draws PoE, the codec does not
	for _, c := range []struct {
		capable, dark bool
		held          string
	}{
		{true, false, ""}, {true, true, ""}, {true, false, "off"}, {true, false, "on"},
		{false, true, ""}, {false, false, "off"},
	} {
		port := plain
		if c.capable {
			port = capable
		}
		poe := c.held
		if poe == "" {
			poe = "on"
		}
		cut := false
		if v, powers := port.Value("power"); powers {
			delivers, err := spec.EvalPort(v.Expr, spec.PortInput{Powered: !c.dark, Input: map[string]string{"cable": "in", "poe": poe},
				Peer: spec.PeerInput{Powered: true, Answers: true}})
			if err != nil {
				t.Fatal(err)
			}
			cut = !delivers
		}
		if want := poeCut(c.capable, c.dark, c.held); cut != want {
			t.Errorf("%+v: the declared port cuts %v, the old rule %v", c, cut, want)
		}
	}
}
