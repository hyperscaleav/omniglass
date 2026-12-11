package storage_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// TestSimAddressClaim proves two driver attaches aimed at one simulated
// address on one outpost cannot both land (#2557): the add-a-component flow
// plans an address that reserves nothing, so two operators committing at once
// can each be handed the same one. Exactly one attach stands; the other is
// refused naming the address and the component that holds it. A reachability
// probe aimed at a simulated device is still allowed (#2461's alias).
func TestSimAddressClaim(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, storagetest.NewDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	all := scope.Set{All: true}
	drv, outpost := "line-proto", "edge"
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: outpost}, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateDriver(ctx, "", storage.Driver{Name: drv, Label: "Line Proto", Version: "1.0.0", Spec: []byte(lineProtoSpec)}); err != nil {
		t.Fatal(err)
	}
	names := []string{"racer-a", "racer-b", "late", "prober", "outside", "mover"}
	for _, n := range names {
		if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: n}, all, all, all, all, all); err != nil {
			t.Fatal(err)
		}
	}
	attach := func(comp, host string) error {
		_, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Driver: &drv, Component: &comp, Outpost: &outpost,
			Inputs: map[string]string{"host": host}}, all)
		return err
	}

	// Two at once for one address: one stands, one is refused.
	start := make(chan struct{})
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i, n := range names[:2] {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			errs[i] = attach(n, "127.60.0.9")
		}()
	}
	close(start)
	wg.Wait()
	var refused error
	for _, err := range errs {
		if err != nil {
			if refused != nil {
				t.Fatalf("both attaches failed: %v, %v", errs[0], errs[1])
			}
			refused = err
		}
	}
	if refused == nil {
		t.Fatal("both attaches to 127.60.0.9 landed: two components claim one simulated address")
	}
	if !errors.Is(refused, storage.ErrSimAddressTaken) {
		t.Fatalf("refusal = %v, want ErrSimAddressTaken", refused)
	}
	holder := names[0]
	if errs[0] != nil {
		holder = names[1]
	}
	// The refusal carries the holder for a caller allowed to read it; its own
	// text never names the component (the API names it only to a reader).
	var taken *storage.SimAddressTakenError
	if !errors.As(refused, &taken) {
		t.Fatalf("refusal %v carries no SimAddressTakenError", refused)
	}
	if taken.Address != "127.60.0.9" || taken.Holder != holder || taken.HolderID == "" {
		t.Fatalf("refusal = %+v, want 127.60.0.9 held by %q with its id", taken, holder)
	}
	if msg := refused.Error(); !strings.Contains(msg, "127.60.0.9") || strings.Contains(msg, holder) {
		t.Fatalf("refusal %q must name the address and not the holder %q", msg, holder)
	}

	// An edit moving a driver attach onto a held address is refused the same
	// way; onto a free one, or its own, it lands.
	var moverEndpoint string
	patch := func(comp, host string) error {
		_, err := gw.UpdateEndpoint(ctx, "", comp+"/"+moverEndpoint, storage.EndpointPatch{Inputs: map[string]string{"host": host}}, all, all)
		return err
	}
	mover := "mover"
	moved, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Driver: &drv, Component: &mover, Outpost: &outpost,
		Inputs: map[string]string{"host": "127.60.0.30"}}, all)
	if err != nil {
		t.Fatalf("attach to a second free address: %v", err)
	}
	moverEndpoint = moved.Name
	if err := patch("mover", "127.60.0.9"); !errors.Is(err, storage.ErrSimAddressTaken) {
		t.Fatalf("patch onto a held address = %v, want ErrSimAddressTaken", err)
	}
	if err := patch("mover", "127.60.0.31"); err != nil {
		t.Fatalf("patch onto a free address: %v", err)
	}
	if err := patch("mover", "127.60.0.31"); err != nil {
		t.Fatalf("patch to its own address: %v", err)
	}

	// A later attach to a free address lands.
	if err := attach("late", "127.60.0.10"); err != nil {
		t.Fatalf("attach to a free simulated address: %v", err)
	}
	// A probe aimed at a simulated device is an alias, not a claim (#2461).
	probe := "prober"
	if _, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Transport: "tcp", Component: &probe, Outpost: &outpost,
		Params: []byte(`{"target":"127.60.0.10:8080"}`)}, all); err != nil {
		t.Fatalf("probe aimed at a simulated device: %v", err)
	}
	// An address outside the simulated block is never a claim.
	if err := attach("outside", "10.20.4.50"); err != nil {
		t.Fatalf("attach outside the simulated block: %v", err)
	}
}

// TestSimAddressClaimFollowsTheEffectivePlacement proves the claim reads the
// outpost an endpoint really lands on (#3514), not only the one set on it: an
// attach with no outpost that a binding puts on an outpost is checked against
// that outpost's addresses, on create and on edit. With nothing bound the
// server collects and no claim is made, as before.
func TestSimAddressClaimFollowsTheEffectivePlacement(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, storagetest.NewDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	all := scope.Set{All: true}
	drv := "line-proto"
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "edge"}, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateDriver(ctx, "", storage.Driver{Name: drv, Label: "Line Proto", Version: "1.0.0", Spec: []byte(lineProtoSpec)}); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"one", "two", "three", "four", "five"} {
		if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: n}, all, all, all, all, all); err != nil {
			t.Fatal(err)
		}
	}
	attach := func(comp, host string) (*storage.Endpoint, error) {
		return gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Driver: &drv, Component: &comp, Inputs: map[string]string{"host": host}}, all)
	}

	// Nothing bound: the server collects both, and the server makes no claim.
	if _, err := attach("one", "127.60.0.5"); err != nil {
		t.Fatalf("first attach with nothing bound: %v", err)
	}
	if _, err := attach("two", "127.60.0.5"); err != nil {
		t.Fatalf("second attach with nothing bound is a server address and makes no claim: %v", err)
	}
	// Bind the platform to edge. A new attach with no outpost lands on edge.
	edge := "edge"
	if _, err := gw.SetOutpostBinding(ctx, "", "platform", "", &edge, all, all, true, allSecrets); err != nil {
		t.Fatal(err)
	}
	if _, err := attach("three", "127.60.0.8"); err != nil {
		t.Fatalf("attach on the bound outpost: %v", err)
	}
	if _, err := attach("four", "127.60.0.8"); !errors.Is(err, storage.ErrSimAddressTaken) {
		t.Fatalf("a second attach inheriting edge onto 127.60.0.8: err = %v, want ErrSimAddressTaken", err)
	}
	// An edit onto a held address is refused the same way.
	free, err := attach("five", "127.60.0.9")
	if err != nil {
		t.Fatalf("attach on a free address: %v", err)
	}
	_, err = gw.UpdateEndpoint(ctx, "", "five/"+free.Name, storage.EndpointPatch{Inputs: map[string]string{"host": "127.60.0.8"}}, all, all)
	if !errors.Is(err, storage.ErrSimAddressTaken) {
		t.Fatalf("an edit onto 127.60.0.8 on the inherited outpost: err = %v, want ErrSimAddressTaken", err)
	}
}
