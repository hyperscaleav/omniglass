package storage_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// TestListingManyOutpostsChecksScopeOnce: the console reads every simulator's
// components each second. Each outpost costs its one placement read; the two
// scope checks and the power feeds are read once for them all.
func TestListingManyOutpostsChecksScopeOnce(t *testing.T) {
	t.Parallel()
	gw, counter := storagetest.NewCountingDB(t)
	ctx, all := context.Background(), scope.Set{All: true}
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	product, place := storagetest.MintProduct(t, ctx, gw, "video-bar").Name, "mine"
	loc, err := gw.CreateLocation(ctx, "", storage.LocationSpec{Name: place, LocationType: "building"}, all, all)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for i := range 5 {
		name := fmt.Sprintf("edge-%d", i)
		names = append(names, name)
		if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: name}, all, all); err != nil {
			t.Fatal(err)
		}
		cmp, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: fmt.Sprintf("panel-%d", i), ProductName: &product, LocationName: &place}, all, all, all, all, all)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Transport: "tcp", Component: &cmp.ID, Outpost: &name,
			Params: []byte(fmt.Sprintf(`{"target":"127.60.0.%d:80"}`, i+1))}, all); err != nil {
			t.Fatal(err)
		}
	}
	reach := scope.Set{LocationIDs: []string{loc.ID}}
	cost := func(n int) int {
		counter.Reset()
		got, err := gw.OutpostsSimDevices(ctx, names[:n], reach, reach)
		if err != nil {
			t.Fatal(err)
		}
		for i, name := range names[:n] {
			if len(got[name]) != 1 || got[name][0].Name != fmt.Sprintf("panel-%d", i) {
				t.Fatalf("%s lists %+v, want its one panel", name, got[name])
			}
		}
		return counter.N()
	}
	if one, five := cost(1), cost(5); five != one+4 {
		t.Errorf("one outpost costs %d statements and five cost %d, want one more for each", one, five)
	}
}
