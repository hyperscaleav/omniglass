//go:build linux

package sim

import (
	"testing"

	"github.com/hyperscaleav/omniglass/sim/spec/spectest"
)

// A model's state overlay is expanded per room like the family's own state
// (#2892): a model that carries its own list (a switch's ports, one per port
// it has) names a room peer and its room by the same identity tokens, and the
// component's state and defaults read the peer's hostname and the room, not
// the token's text.
func TestAModelOverlaysIdentityTokensExpandPerRoom(t *testing.T) {
	fam := spectest.Spec()
	fam.Models[0].State = map[string]any{"configuration": map[string]any{"peer": map[string]any{
		"host": "{room-component:generic-device}", "room": "{site}-{room}",
	}}}
	e := familyEngine(t, fam)
	product := fam.Models[0].Product
	snap := familySnap("tf-a", "127.88.21.2", product)
	snap.SiteCode, snap.Room = "hq", "300"
	peer := ComponentSnapshot{ComponentID: "gd-a", Hostname: "hq-300-generic", LoopbackIP: "127.88.21.1", ProfileName: "generic-device", Version: 1, SiteCode: "hq", Room: "300"}
	if err := e.Sync([]ComponentSnapshot{peer, snap}); err != nil {
		t.Fatal(err)
	}
	d := componentNamed(t, e, "tf-a")
	for path, want := range map[string]string{"configuration.peer.host": "hq-300-generic", "configuration.peer.room": "hq-300"} {
		if got := d.ReadPath(path); got != want {
			t.Errorf("%s = %v, want %q", path, got, want)
		}
	}
}
