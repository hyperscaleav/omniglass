package api_test

import (
	"maps"
	"slices"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/lab/scenario"
	"github.com/hyperscaleav/omniglass/sim/calendar"
	"github.com/hyperscaleav/omniglass/sim/world"
)

// A site's world lists another site's rooms with only what its cloud services
// speak for, so the merged calendar must gather a room's components from every
// world: who may start a meeting is judged over all of them (#4301).
func TestWorldsCalendarHoldsEveryComponentOfEachRoom(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"corporate", "university"} {
		m, err := scenario.Shipped(name)
		if err != nil {
			t.Fatal(err)
		}
		cat, err := scenario.ShippedCatalog()
		if err != nil {
			t.Fatal(err)
		}
		plan, err := scenario.Resolve(m, cat, 100)
		if err != nil {
			t.Fatal(err)
		}
		byOutpost, err := scenario.SiteWorlds(m, cat, plan)
		if err != nil {
			t.Fatal(err)
		}
		var worlds []*world.World
		for _, o := range slices.Sorted(maps.Keys(byOutpost)) { // as the server reads the files
			worlds = append(worlds, byOutpost[o])
		}
		got := map[calendar.Room][]string{}
		for _, r := range api.WorldsCalendar(worlds...).Rooms() {
			got[r.Room] = slices.Sorted(slices.Values(r.Components))
		}
		// Two systems may share a room: a sign on a conference room's wall.
		want := map[calendar.Room][]string{}
		for _, w := range worlds {
			for _, r := range w.Sites[0].Rooms { // the world's own site comes first, whole
				key := calendar.Room{Site: w.Sites[0].Name, Building: r.Building, Room: r.Name}
				for _, c := range r.Components {
					want[key] = append(want[key], c.Name)
				}
			}
		}
		short := 0
		for key, names := range want {
			if slices.Sort(names); !slices.Equal(got[key], names) {
				short++
				t.Logf("%s %s holds %v, want %v", name, key.Key(), got[key], names)
			}
		}
		if short > 0 {
			t.Errorf("%s: %d rooms do not hold all their components", name, short)
		}
	}
}
