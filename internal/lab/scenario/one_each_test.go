package scenario

import (
	"strings"
	"testing"
)

const oneEachManifest = `name: t
sites: { min: 1, max: 1 }
standards:
  - name: room
    system_type: meeting
    room_name: Room
    products:
      screen: t-panel-75
      bar: t-bar
    members:
      spare: t-player
  - name: sign-55
    system_type: sign
    room_name: Sign
    products:
      panel: t-panel-55
      player: t-player
archetypes:
  - name: hq
    headquarters: true
    typical_systems: 1
    buildings: [{ name: b, floors: 4 }]
    one_each: [room]
    systems:
      sign-55: 1
`

// A one_each standard (#2932) is placed once at every site of its archetype,
// first in the site's order, taking its system from the largest share that
// holds more than one, so the ratios' standards keep their rooms and their
// order; a site too small to spare one places none.
func TestOneEachPlacesOneRoomFirstAndTakesFromTheLargestShare(t *testing.T) {
	m, err := Parse("t.yaml", []byte(oneEachManifest))
	if err != nil {
		t.Fatal(err)
	}
	cat := fakeCatalog()
	if err := Validate(m, cat); err != nil {
		t.Fatal(err)
	}
	p, err := Resolve(m, cat, 3)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range p.Sites[0].Systems {
		got = append(got, s.Name+"@"+s.Room)
	}
	if want := "hq-room-1@hq-b-1-01 hq-sign-55-1@hq-b-2-01 hq-sign-55-2@hq-b-3-01"; strings.Join(got, " ") != want {
		t.Fatalf("systems = %v, want %s", got, want)
	}
	p, err = Resolve(m, cat, 1)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(p.Sites[0].Systems); n != 1 || p.Sites[0].Systems[0].Standard != "sign-55" {
		t.Fatalf("a one-system site placed %+v, want its one sign kept", p.Sites[0].Systems)
	}
}

// A member (#2932) is a component in a system's room filling no slot: it is
// planned and counted with the system's components, marked a member, and the
// world places it in the room.
func TestAMemberIsPlannedInTheRoomFillingNoSlot(t *testing.T) {
	m, err := Parse("t.yaml", []byte(oneEachManifest))
	if err != nil {
		t.Fatal(err)
	}
	cat := fakeCatalog()
	p, err := Resolve(m, cat, 3)
	if err != nil {
		t.Fatal(err)
	}
	room := p.Sites[0].Systems[0]
	var member *SlotFill
	for i := range room.Slots {
		if room.Slots[i].Member {
			member = &room.Slots[i]
		}
	}
	if member == nil || member.Slot != "spare" || member.Product != "t-player" || member.Count != 1 {
		t.Fatalf("the room's fills %+v carry no member spare of t-player", room.Slots)
	}
	if countOf(room.Components, "t-player") != 1 {
		t.Errorf("the member is not counted among the room's components: %+v", room.Components)
	}
	w, err := SiteWorld(m, cat, p, "hq")
	if err != nil {
		t.Fatal(err)
	}
	if _, placed := w.PlaceComponent(ComponentName(room.Name, "spare", 1)); !placed {
		t.Error("the world does not place the member in its room")
	}
}

// A one_each or a member the manifest cannot honor is refused at its line.
func TestValidateChecksOneEachAndMembers(t *testing.T) {
	bad := strings.Replace(oneEachManifest, "one_each: [room]", "one_each: [room, nope, sign-55]", 1)
	bad = strings.Replace(bad, "spare: t-player", "screen: t-player\n      ghost: t-nope", 1)
	m, err := Parse("t.yaml", []byte(bad))
	if err != nil {
		t.Fatal(err)
	}
	err = Validate(m, fakeCatalog())
	if err == nil {
		t.Fatal("validated, want refusals")
	}
	for _, want := range []string{
		`one_each names unknown standard "nope"`,
		`places standard "sign-55" both by ratio and one_each`,
		`member "screen" of standard "room" is named like its slot`,
		`unknown product "t-nope"`,
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal lacks %q:\n%v", want, err)
		}
	}
}
