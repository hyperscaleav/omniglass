package scenario

import (
	"strings"
	"testing"
)

// A standard can share its room with another's (#2934): the k-th system of
// the sharing standard at a site is bound in the room of the k-th system of
// the standard it names, and a site with fewer of those gives the rest a room
// of their own. The sites' systems and components are what they were.
func TestResolveSharesARoomWithTheStandardItNames(t *testing.T) {
	src := `name: t
sites: { min: 1, max: 1 }
standards:
  - name: room
    system_type: meeting
    products:
      screen: t-panel-75
      bar: t-bar
  - name: sign-55
    system_type: sign
    shares_room_with: room
    products:
      panel: t-panel-55
      player: t-player
archetypes:
  - name: a
    headquarters: true
    typical_systems: 5
    buildings: [{ name: b, floors: 2 }]
    systems:
      room: 2
      sign-55: 3
`
	shared, err := Parse("t.yaml", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	alone, err := Parse("t.yaml", []byte(strings.Replace(src, "    shares_room_with: room\n", "", 1)))
	if err != nil {
		t.Fatal(err)
	}
	p, err := Resolve(shared, fakeCatalog(), 5)
	if err != nil {
		t.Fatal(err)
	}
	q, err := Resolve(alone, fakeCatalog(), 5)
	if err != nil {
		t.Fatal(err)
	}
	room := map[string]string{}
	for _, s := range p.Sites[0].Systems {
		room[s.Name] = s.Room
	}
	for sign, want := range map[string]string{"a-sign-55-1": room["a-room-1"], "a-sign-55-2": room["a-room-2"]} {
		if room[sign] != want {
			t.Errorf("%s sits in %s, want the room it shares, %s", sign, room[sign], want)
		}
	}
	if r := room["a-sign-55-3"]; r == room["a-room-1"] || r == room["a-room-2"] || r == room["a-sign-55-1"] {
		t.Errorf("a-sign-55-3, with no room left to share, sits in %s, a room another system holds", r)
	}
	if p.Totals.Systems != q.Totals.Systems || p.Totals.Components != q.Totals.Components {
		t.Errorf("sharing moved the totals: %+v, alone %+v", p.Totals, q.Totals)
	}
}

// The corporate world's signage shares the conference room (#2934): a room
// booking sign at the door of the headquarters' divisible conference room, so
// the learner's world has a room holding two systems.
func TestCorporateSignageSharesTheConferenceRoom(t *testing.T) {
	m, cat := corporate(t)
	p, err := Resolve(m, cat, 20)
	if err != nil {
		t.Fatal(err)
	}
	room := map[string]string{}
	for _, s := range p.allSystems() {
		room[s.Name] = s.Room
	}
	if room["hq-ds55-1"] != "hq-tower-12-01" || room["hq-divisible-conference-1"] != "hq-tower-12-01" {
		t.Fatalf("hq-ds55-1 sits in %q and hq-divisible-conference-1 in %q, want both in hq-tower-12-01", room["hq-ds55-1"], room["hq-divisible-conference-1"])
	}
}

func TestValidateChecksSharesRoomWith(t *testing.T) {
	standards := func(share, roomShare string) string {
		return `name: t
standards:
  - name: room
    system_type: meeting` + roomShare + `
    products:
      screen: t-panel-75
      bar: t-bar
  - name: sign-55
    system_type: sign` + share + `
    products:
      panel: t-panel-55
      player: t-player
`
	}
	archetype := func(systems string) string {
		return `sites: { min: 1, max: 1 }
archetypes:
  - name: a
    headquarters: true
    typical_systems: 2
    buildings: [{ name: b, floors: 1 }]
    systems:
` + systems
	}
	inOrder := archetype("      room: 1\n      sign-55: 1\n")
	for _, tc := range []struct{ name, yaml, want string }{
		{"unknown standard", standards("\n    shares_room_with: lobby", "") + inOrder,
			`t.yaml:10: standard "sign-55" shares its room with unknown standard "lobby"`},
		{"itself", standards("\n    shares_room_with: sign-55", "") + inOrder,
			`t.yaml:10: standard "sign-55" shares its room with itself`},
		{"a sharer", standards("\n    shares_room_with: room", "\n    shares_room_with: sign-55") + inOrder,
			`t.yaml:11: standard "sign-55" shares its room with "room", which shares its own`},
		{"placed before the room it shares", standards("\n    shares_room_with: room", "") + archetype("      sign-55: 1\n      room: 1\n"),
			`archetype "a" places standard "sign-55" before "room", whose room it shares`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, err := Parse("t.yaml", []byte(tc.yaml))
			if err == nil {
				err = Validate(m, fakeCatalog())
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error containing %q", err, tc.want)
			}
		})
	}
}
