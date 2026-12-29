package devseed_test

import (
	"context"
	"fmt"
	"maps"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/devseed"
	"github.com/hyperscaleav/omniglass/internal/lab/scenario"
	"github.com/hyperscaleav/omniglass/sim"
	"github.com/hyperscaleav/omniglass/sim/simtest/shipped"
)

// #3807: the corporate lab records a path link from each switch port to the
// component the simulator really plugs into it, and nothing else. The links
// the seed makes are compared with the neighbors the simulated switches
// report of themselves (each port's neighbor_host), read off a simulator
// loaded with the same plan and the same rooms, so the two cannot drift: a
// port with no link is a port the sim leaves empty, and no port holds a
// different neighbor than the sim's.
func TestSeedPlanLinksEachSwitchPortToWhatTheSimPlugsIn(t *testing.T) {
	t.Parallel()
	ctx, gw, conn := openSeededGateway(t)
	p := corporatePlan(t, 20)
	if _, err := devseed.SeedPlan(ctx, gw, "", p, devseed.PlanOptions{}); err != nil {
		t.Fatal(err)
	}
	want := simsNeighbors(t, p)
	if len(want) == 0 {
		t.Fatal("the simulator plugs nothing into any switch of the corporate plan")
	}
	got := seededPathLinks(t, ctx, conn)
	if !maps.Equal(got, want) {
		for k := range want {
			if got[k] != want[k] {
				t.Errorf("the sim plugs %s into %s, the seed records %q", k, want[k], got[k])
			}
		}
		for k := range got {
			if _, ok := want[k]; !ok {
				t.Errorf("the seed links %s to %s, which the sim does not plug in", k, got[k])
			}
		}
	}

	// A port holds one neighbor: no two components share a switch port.
	seen := map[string]string{}
	for comp, at := range got {
		if other, twice := seen[at]; twice {
			t.Errorf("%s and %s are both on %s", comp, other, at)
		}
		seen[at] = comp
	}

	// Seeding again changes nothing.
	if _, err := devseed.SeedPlan(ctx, gw, "", p, devseed.PlanOptions{}); err != nil {
		t.Fatal(err)
	}
	if again := seededPathLinks(t, ctx, conn); !maps.Equal(again, got) {
		t.Errorf("the second seed changed the links: %d, then %d", len(got), len(again))
	}
}

// simsNeighbors is what the simulator's switches report of themselves for the
// plan, as "<component>" -> "<switch> <port>": a simulator is loaded with the
// plan's components, each placed in the room its site's world puts it in, and
// every port naming a component in its neighbor_host is read.
func simsNeighbors(t *testing.T, p *scenario.Plan) map[string]string {
	t.Helper()
	m, err := scenario.Shipped("corporate")
	if err != nil {
		t.Fatal(err)
	}
	cat, err := scenario.ShippedCatalog()
	if err != nil {
		t.Fatal(err)
	}
	worlds, err := scenario.SiteWorlds(m, cat, p)
	if err != nil {
		t.Fatal(err)
	}
	simCat := shipped.Catalog(t)
	out := map[string]string{}
	for _, site := range p.Sites {
		w := worlds[scenario.SiteOutpost(site.Name)]
		var snaps []sim.ComponentSnapshot
		for _, s := range site.Systems {
			for _, fill := range s.Slots {
				prof, ok := simCat.ProfileFor(fill.Product)
				if !ok {
					continue
				}
				for n := 1; n <= fill.Count; n++ {
					name := scenario.ComponentName(s.Name, fill.Slot, n)
					at, placed := w.PlaceComponent(name)
					if !placed {
						continue
					}
					snaps = append(snaps, sim.ComponentSnapshot{ComponentID: name, Hostname: name, LoopbackIP: "127.0.0.1",
						ProfileName: prof.ID(), Product: fill.Product, Version: 1, SiteCode: at.Site, Building: at.Building, Room: at.Room})
				}
			}
		}
		e := shipped.Engine(t)
		if err := e.LoadComponents(snaps); err != nil {
			t.Fatal(err)
		}
		for _, d := range e.Components() {
			ports, _ := d.ReadPath("status.ports").([]any)
			for _, port := range ports {
				pm, _ := port.(map[string]any)
				host, _ := pm["neighbor_host"].(string)
				if host == "" || strings.Contains(host, "{") {
					continue
				}
				out[host] = fmt.Sprintf("%s %v", d.Hostname, pm["name"])
			}
		}
	}
	return out
}

// seededPathLinks is the path links the seed holds, as "<component>" ->
// "<switch> <port>".
func seededPathLinks(t *testing.T, ctx context.Context, conn *pgx.Conn) map[string]string {
	t.Helper()
	rows, err := conn.Query(ctx, `select c.name, u.name, d.provider_port
		from connection_edge d
		join component c on c.id = d.dependent_component_id
		join component u on u.id = d.provider_component_id
		where d.protocol = 'network'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var comp, up string
		var port *string
		if err := rows.Scan(&comp, &up, &port); err != nil {
			t.Fatal(err)
		}
		if port == nil {
			t.Fatalf("%s has a path link from %s that names no port", comp, up)
		}
		out[comp] = up + " " + *port
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}
