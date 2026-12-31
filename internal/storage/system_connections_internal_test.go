package storage

import "testing"

// A port a declaration does not name is any port, and a connection is held once
// it says every port the declaration names.
func TestPortsFitAndHeld(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name                                 string
		haveFrom, haveTo, wantFrom, wantTo string
		fit, held                            bool
	}{
		{"nothing named", "3", "", "", "", true, true},
		{"the same ports", "3", "psu-a", "3", "psu-a", true, true},
		{"another outlet", "4", "", "3", "", false, false},
		{"another input", "3", "psu-b", "3", "psu-a", false, false},
		{"an input still to be named", "3", "", "3", "psu-a", true, false},
		{"an outlet still to be named", "", "", "3", "", true, false},
	} {
		if got := portsFit(c.haveFrom, c.haveTo, c.wantFrom, c.wantTo); got != c.fit {
			t.Errorf("%s: fit = %v, want %v", c.name, got, c.fit)
		}
		if got := portsHeld(c.haveFrom, c.haveTo, c.wantFrom, c.wantTo); got != c.held {
			t.Errorf("%s: held = %v, want %v", c.name, got, c.held)
		}
	}
}

// A line is settled only by a connection of its kind between the two who fill
// it now.
func TestAWireIsSettledByTheCableBetweenItsOccupants(t *testing.T) {
	t.Parallel()
	line := StandardConnection{Kind: "power-cord", From: StandardConnectionEnd{Port: "2"}}
	held := wiredCable{Kind: "power-cord", FromID: "pdu", FromPort: "2", ToID: "display"}
	w := wire{Line: line, FromID: "pdu", ToID: "display", Claimed: &held}
	if !w.settled() {
		t.Error("the cable the line asks for does not settle it")
	}
	refilled := w
	refilled.ToID = "display-2"
	edited := w
	edited.Line.From.Port = "7"
	unclaimed := w
	unclaimed.Claimed = nil
	for name, other := range map[string]wire{"a refill": refilled, "an edited port": edited, "nothing claimed": unclaimed} {
		if other.settled() {
			t.Errorf("after %s the line still reads as settled", name)
		}
	}
}
