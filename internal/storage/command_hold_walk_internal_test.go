package storage

import (
	"fmt"
	"slices"
	"testing"
)

func heldNames(held []heldComponent) (all, lost []string) {
	for _, h := range held {
		all = append(all, h.id)
		if h.powerLost {
			lost = append(lost, h.id)
		}
	}
	return all, lost
}

// A component that lost its power takes down what runs on it, and what runs
// on it lost its power too, so what that powers is down as well (a frame, its
// card, the lamp the card feeds). A plain reboot of the frame holds the card
// and nothing the card feeds.
func TestWhatAHostedCardPowersGoesDownWithItsFrame(t *testing.T) {
	t.Parallel()
	g := holdGraph{
		host:     map[string][]string{"frame": {"card"}},
		power:    map[string][]powerFeed{"card": {{up: "card", down: "lamp"}}},
		supplies: map[string][]powerFeed{"lamp": {{up: "card", down: "lamp"}}},
	}
	all, lost := heldNames(holdSet("frame", true, false, g))
	if got, want := fmt.Sprint(all), "[card frame lamp]"; got != want {
		t.Errorf("a frame that lost power holds %s, want %s", got, want)
	}
	if got, want := fmt.Sprint(lost), "[card frame lamp]"; got != want {
		t.Errorf("of those, %s lost their power, want %s", got, want)
	}
	all, lost = heldNames(holdSet("frame", false, false, g))
	if got, want := fmt.Sprint(all), "[card frame]"; got != want {
		t.Errorf("a plain reboot of the frame holds %s, want %s", got, want)
	}
	if len(lost) != 0 {
		t.Errorf("a plain reboot says %v lost their power, want none", lost)
	}
}

// A reboot that drops what the component feeds (a PoE switch) holds what it
// feeds as having lost power, and what runs on it as not.
func TestARebootThatDropsFeedsSaysWhatLostPower(t *testing.T) {
	t.Parallel()
	g := holdGraph{
		host:     map[string][]string{"switch": {"module"}},
		power:    map[string][]powerFeed{"switch": {{up: "switch", down: "camera"}}},
		supplies: map[string][]powerFeed{"camera": {{up: "switch", down: "camera"}}},
	}
	all, lost := heldNames(holdSet("switch", false, true, g))
	if got, want := fmt.Sprint(all), "[camera module switch]"; got != want {
		t.Errorf("held %s, want %s", got, want)
	}
	if !slices.Equal(lost, []string{"camera"}) {
		t.Errorf("lost power: %v, want only the camera (the switch itself rebooted)", lost)
	}
}

func gatesOf(in HoldInput) string {
	got := ResolveHoldSet(in)
	return fmt.Sprint(got)
}

var gateEndpoints = []HoldEndpoint{
	{ID: "target-band", ComponentID: "target", Outpost: "o"}, {ID: "target-bmc", ComponentID: "target", Outpost: "o", OutOfBand: true},
	{ID: "card-band", ComponentID: "card", Outpost: "o"}, {ID: "card-bmc", ComponentID: "card", Outpost: "o", OutOfBand: true},
	{ID: "cam-band", ComponentID: "cam", Outpost: "o"}, {ID: "cam-bmc", ComponentID: "cam", Outpost: "o", OutOfBand: true},
}

// A target that lost its power is held whole, and what runs on it in-band.
func TestAGateForAComponentThatLostPowerClosesItsBMCToo(t *testing.T) {
	t.Parallel()
	rels := []HoldRelationship{{Type: "host", Upstream: "target", Downstream: "card"}}
	in := HoldInput{Target: "target", Outpost: "o", Relationships: rels, Endpoints: gateEndpoints}
	if got, want := gatesOf(in), "[card-band target-band]"; got != want {
		t.Errorf("a reboot closes %s, want %s", got, want)
	}
	in.Lost = true
	if got, want := gatesOf(in), "[card-band target-band target-bmc]"; got != want {
		t.Errorf("a cycle through its supply closes %s, want %s", got, want)
	}
}

// A reboot that drops what the target feeds closes the gates of what it feeds.
func TestAGateForARebootThatDropsFeedsClosesWhatItFeeds(t *testing.T) {
	t.Parallel()
	rels := []HoldRelationship{{Type: "power", Upstream: "target", UpstreamInstance: "ge2", Downstream: "cam"}}
	in := HoldInput{Target: "target", Outpost: "o", Relationships: rels, Endpoints: gateEndpoints}
	if got, want := gatesOf(in), "[target-band]"; got != want {
		t.Errorf("a plain reboot closes %s, want %s", got, want)
	}
	in.Drops = true
	if got, want := gatesOf(in), "[cam-band cam-bmc target-band]"; got != want {
		t.Errorf("a reboot that drops its feeds closes %s, want %s", got, want)
	}
}
