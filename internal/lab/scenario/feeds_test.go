package scenario

import (
	"slices"
	"strings"
	"testing"
)

// signWithFeeds is the fake catalog's 55-inch sign with feeds appended to
// its standard, the player standing in for a power source.
func signWithFeeds(feeds string) string {
	return `name: t
standards:
  - name: sign-55
    system_type: sign
    products:
      panel: t-panel-55
      player: t-player
    feeds:
` + feeds + oneArchetype
}

// #2915: a standard's feeds are the room's wiring, the one declaration both
// the platform's power relationships and the simulator's outlets come from, so
// a feed that could not be wired is refused with its line.
func TestValidateChecksFeeds(t *testing.T) {
	cat := fakeCatalog()
	cat.PowerSource = func(product string) bool { return product == "t-player" }
	for _, tc := range []struct{ name, feeds, want string }{
		{"from an unfilled slot", "      - { from: pdu, outlet: 1, slots: [panel] }\n",
			`t.yaml:9: standard "sign-55" feeds from slot "pdu", which it fills with no product`},
		{"from what powers nothing", "      - { from: panel, outlet: 1, slots: [player] }\n",
			`t.yaml:9: standard "sign-55" feeds from slot "panel", but t-panel-55 powers nothing`},
		{"outlet zero", "      - { from: player, outlet: 0, slots: [panel] }\n",
			`t.yaml:9: standard "sign-55" feeds from outlet 0 of "player": outlets number from 1`},
		{"no slots", "      - { from: player, outlet: 1 }\n",
			`t.yaml:9: standard "sign-55" feeds nothing from outlet 1 of "player"`},
		{"an unfilled slot", "      - { from: player, outlet: 1, slots: [speaker] }\n",
			`t.yaml:9: standard "sign-55" powers slot "speaker", which it fills with no product`},
		{"its own slot", "      - { from: player, outlet: 1, slots: [player] }\n",
			`t.yaml:9: standard "sign-55" powers slot "player" from its own outlet`},
		{"twice", "      - { from: player, outlet: 1, slots: [panel] }\n      - { from: player, outlet: 1, slots: [panel] }\n",
			`t.yaml:10: standard "sign-55" powers slot "panel" from outlet 1 of "player" twice`},
		{"a misspelt field", "      - { from: player, outlet: 1, slot: [panel] }\n", `unknown field "slot"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, err := Parse("t.yaml", []byte(signWithFeeds(tc.feeds)))
			if err == nil {
				err = Validate(m, cat)
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error containing %q", err, tc.want)
			}
		})
	}
}

// #2915: a slot fed from two outlets is powered by both, in the order the
// standard declares them, and a slot no feed names is powered by nothing.
func TestAFeedPowersItsSlotsInThePlan(t *testing.T) {
	cat := fakeCatalog()
	cat.PowerSource = func(product string) bool { return product == "t-player" }
	m, err := Parse("t.yaml", []byte(signWithFeeds("      - { from: player, outlet: 2, slots: [panel] }\n      - { from: player, outlet: 1, slots: [panel] }\n")))
	if err != nil {
		t.Fatal(err)
	}
	p, err := Resolve(m, cat, 1)
	if err != nil {
		t.Fatal(err)
	}
	fed := map[string][]PowerFeed{}
	for _, f := range p.allSystems()[0].Slots {
		fed[f.Slot] = f.PoweredBy
	}
	if want := []PowerFeed{{Slot: "player", Outlet: "2"}, {Slot: "player", Outlet: "1"}}; !slices.Equal(fed["panel"], want) {
		t.Errorf("the panel is powered by %+v, want %+v", fed["panel"], want)
	}
	if len(fed["player"]) != 0 {
		t.Errorf("the player is powered by %+v, want nothing", fed["player"])
	}
}

// #2915: in the corporate lab the conference room's PDU powers its rack as its
// outlets' load already reads it: outlet 1 the video chain (the display, the
// bar and the codec), outlet 2 the DSP and the control processor, outlet 3
// the amplifier. Nothing else in the fleet is powered by an outlet.
func TestCorporatePowersTheConferenceRackFromItsPDU(t *testing.T) {
	m, cat := corporate(t)
	p, err := Resolve(m, cat, 100)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"main-display": "1", "video-bar": "1", "codec": "1",
		"dsp": "2", "control-system": "2", "amplifier": "3",
	}
	rooms := 0
	for _, s := range p.allSystems() {
		if s.Standard == "divisible-conference" {
			rooms++
		}
		for _, f := range s.Slots {
			outlet, ok := want[f.Slot]
			if s.Standard != "divisible-conference" || !ok {
				if len(f.PoweredBy) != 0 {
					t.Errorf("system %s (%s) slot %s is powered by %+v, want nothing", s.Name, s.Standard, f.Slot, f.PoweredBy)
				}
				continue
			}
			if exp := []PowerFeed{{Slot: "power", Outlet: outlet}}; !slices.Equal(f.PoweredBy, exp) {
				t.Errorf("system %s slot %s is powered by %+v, want %+v", s.Name, f.Slot, f.PoweredBy, exp)
			}
		}
	}
	if rooms == 0 {
		t.Fatal("at 100 systems the corporate plan has no conference room")
	}
}
