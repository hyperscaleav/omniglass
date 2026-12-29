package storage_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/db"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/accesspath"
	"github.com/jackc/pgx/v5"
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
		_, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Driver: &drv, Component: &comp, Outpost: &outpost, Choice: storage.AnyOutpost,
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
	moved, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Driver: &drv, Component: &mover, Outpost: &outpost, Choice: storage.AnyOutpost,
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
	if _, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Transport: "tcp", Component: &probe, Outpost: &outpost, Choice: storage.AnyOutpost,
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
	two, err := attach("two", "127.60.0.5")
	if err != nil {
		t.Fatalf("second attach with nothing bound is a server address and makes no claim: %v", err)
	}
	// Binding the platform to edge would put both on edge at one address, so
	// the binding is refused (#3514) until the second one is gone.
	edge := "edge"
	if _, err := gw.SetOutpostBinding(ctx, "", "platform", "", &edge, storage.AnyOutpost, all, all, true, allSecrets); !errors.Is(err, storage.ErrSimAddressTaken) {
		t.Fatalf("a platform binding that puts two endpoints on one address: err = %v, want ErrSimAddressTaken", err)
	}
	if err := gw.DeleteEndpoint(ctx, "", "two/"+two.Name, all, all); err != nil {
		t.Fatal(err)
	}
	// Bind the platform to edge. A new attach with no outpost lands on edge.
	if _, err := gw.SetOutpostBinding(ctx, "", "platform", "", &edge, storage.AnyOutpost, all, all, true, allSecrets); err != nil {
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

// TestAPlacementWriteClaimsTheSimAddressesItMoves proves every write that
// moves a driver endpoint onto an outpost makes the claim an endpoint edit
// makes (#3514, lab only): setting a binding, deleting one, moving a component,
// moving a location, and taking a pin off. Each is refused when the outpost it
// lands on already holds that simulated address, and a refusal changes nothing.
func TestAPlacementWriteClaimsTheSimAddressesItMoves(t *testing.T) {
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
	drv, edgeA, edgeB, edgeC := "line-proto", "edge-a", "edge-b", "edge-c"
	for _, n := range []string{edgeA, edgeB, edgeC} {
		if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: n}, all, all); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := gw.CreateDriver(ctx, "", storage.Driver{Name: drv, Label: "Line Proto", Version: "1.0.0", Spec: []byte(lineProtoSpec)}); err != nil {
		t.Fatal(err)
	}
	for _, l := range []struct{ name, typ, parent string }{
		{"campus-x", "campus", ""}, {"campus-y", "campus", ""}, {"wing", "building", "campus-y"},
	} {
		spec := storage.LocationSpec{Name: l.name, LocationType: l.typ}
		if l.parent != "" {
			spec.ParentName = strptr(l.parent)
		}
		if _, err := gw.CreateLocation(ctx, "", spec, all, all); err != nil {
			t.Fatalf("create location %s: %v", l.name, err)
		}
	}
	const addr = "127.60.0.20"
	comp := func(name, location string) {
		t.Helper()
		spec := storage.ComponentSpec{Name: name}
		if location != "" {
			spec.LocationName = strptr(location)
		}
		if _, err := gw.CreateComponent(ctx, "", spec, all, all, all, all, all); err != nil {
			t.Fatalf("create component %s: %v", name, err)
		}
	}
	attach := func(component string, pin *string) *storage.Endpoint {
		t.Helper()
		ep, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Driver: strptr(drv), Component: &component, Outpost: pin, Choice: storage.AnyOutpost,
			Inputs: map[string]string{"host": addr}}, all)
		if err != nil {
			t.Fatalf("attach on %s: %v", component, err)
		}
		return ep
	}
	bind := func(kind, owner string, outpost *string) error {
		_, err := gw.SetOutpostBinding(ctx, "", kind, owner, outpost, storage.AnyOutpost, all, all, true, allSecrets)
		return err
	}
	taken := func(what string, err error) {
		t.Helper()
		if !errors.Is(err, storage.ErrSimAddressTaken) {
			t.Fatalf("%s: err = %v, want ErrSimAddressTaken", what, err)
		}
	}
	collector := func(component string) string {
		t.Helper()
		c, err := gw.GetComponent(ctx, component, all)
		if err != nil {
			t.Fatal(err)
		}
		p, err := gw.ResolvePlacement(ctx, c.ID, all)
		if err != nil {
			t.Fatal(err)
		}
		if p.Outpost == nil {
			return storage.ServerToken
		}
		return *p.Outpost
	}

	// edge-a already holds the address, through a pin.
	comp("holder", "")
	attach("holder", &edgeA)

	// A binding set that sends the endpoint to edge-a is refused and not made;
	// one that sends it to edge-b, which holds nothing, stands.
	comp("bound", "")
	attach("bound", nil)
	taken("a component binding onto a held address", bind("component", "bound", &edgeA))
	if got := collector("bound"); got != storage.ServerToken {
		t.Fatalf("after the refused binding the component is on %s, want the server", got)
	}
	if err := bind("component", "bound", &edgeB); err != nil {
		t.Fatalf("a binding onto a free outpost: %v", err)
	}

	// A binding delete that reveals edge-a above is refused and the binding stays.
	comp("anchor", "")
	if err := bind("component", "anchor", &edgeA); err != nil {
		t.Fatalf("bind the anchor: %v", err)
	}
	if _, err := gw.MoveComponent(ctx, "", "bound", storage.ComponentMove{ParentName: strptr("anchor")}, all, all, all); err != nil {
		t.Fatalf("move under the anchor, which its own binding overrides: %v", err)
	}
	taken("deleting the binding that kept it off edge-a",
		gw.DeleteOutpostBinding(ctx, "", "component", "bound", all, all, true, allSecrets))
	if got := collector("bound"); got != edgeB {
		t.Fatalf("after the refused delete the component is on %s, want edge-b", got)
	}

	// A component move under the bound anchor is refused and not made.
	comp("walker", "")
	attach("walker", nil)
	_, err = gw.MoveComponent(ctx, "", "walker", storage.ComponentMove{ParentName: strptr("anchor")}, all, all, all)
	taken("moving a component under a bound one", err)
	if got := collector("walker"); got != storage.ServerToken {
		t.Fatalf("after the refused move the component is on %s, want the server", got)
	}

	// A location move under a bound location is refused and not made.
	if err := bind("location", "campus-x", &edgeA); err != nil {
		t.Fatalf("bind the campus: %v", err)
	}
	comp("tenant", "wing")
	attach("tenant", nil)
	_, err = gw.MoveLocation(ctx, "", "wing", storage.LocationMove{ParentName: strptr("campus-x")}, all, all)
	taken("moving a location under a bound one", err)
	if got := collector("tenant"); got != storage.ServerToken {
		t.Fatalf("after the refused move the component is on %s, want the server", got)
	}

	// Taking a pin off sends the endpoint to what its binding says, which is
	// refused when that is edge-a, with no new outpost named in the edit.
	comp("pinned", "")
	pinned := attach("pinned", &edgeC)
	if err := bind("component", "pinned", &edgeA); err != nil {
		t.Fatalf("a binding over a pinned endpoint moves nothing: %v", err)
	}
	_, err = gw.UpdateEndpoint(ctx, "", "pinned/"+pinned.Name, storage.EndpointPatch{Outpost: strptr(""), Choice: storage.AnyOutpost}, all, all)
	taken("clearing a pin onto a held address", err)
}

// TestSimAddressReach proves an endpoint is not aimed at a simulated address a
// component outside the caller's reach uses (ADR-4076), whichever of the two is
// a driver attach and whichever a probe, on a create and on an edit.
func TestSimAddressReach(t *testing.T) {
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
	if _, err := gw.CreateDriver(ctx, "", storage.Driver{Name: drv, Label: "Line Proto", Version: "1.0.0", Spec: []byte(lineProtoSpec)}); err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	for _, n := range []string{"mine", "probed", "attached"} {
		c, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: n}, all, all, all, all, all)
		if err != nil {
			t.Fatal(err)
		}
		ids[n] = c.ID
	}
	probe := func(comp, transport, target string, reach scope.Set) (*storage.Endpoint, error) {
		id := ids[comp]
		return gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Transport: transport, Component: &id, Params: []byte(`{"target":"` + target + `"}`)}, reach)
	}
	attach := func(comp, host string, reach scope.Set) (*storage.Endpoint, error) {
		id := ids[comp]
		return gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Driver: &drv, Component: &id, Inputs: map[string]string{"host": host}}, reach)
	}
	if _, err := probe("probed", "ssh", "127.60.0.1:22", all); err != nil {
		t.Fatal(err)
	}
	if _, err := attach("attached", "127.60.0.2", all); err != nil {
		t.Fatal(err)
	}
	own := scope.Set{IDs: []string{ids["mine"]}}
	both := scope.Set{IDs: []string{ids["mine"], ids["probed"]}}
	for _, addr := range []string{"127.60.0.1", "127.60.0.2"} {
		if _, err := probe("mine", "icmp", addr, own); !errors.Is(err, storage.ErrSimAddressOutOfReach) {
			t.Errorf("probe aimed at %s: err = %v, want ErrSimAddressOutOfReach", addr, err)
		}
		if _, err := attach("mine", addr, own); !errors.Is(err, storage.ErrSimAddressOutOfReach) {
			t.Errorf("attach aimed at %s: err = %v, want ErrSimAddressOutOfReach", addr, err)
		}
	}
	mine, err := attach("mine", "127.60.0.30", own)
	if err != nil {
		t.Fatalf("attach to a free address: %v", err)
	}
	move := func(host string, reach, simulations scope.Set) error {
		_, err := gw.UpdateEndpoint(ctx, "", mine.ID, storage.EndpointPatch{Inputs: map[string]string{"host": host}, SimulationUpdate: simulations}, reach, reach)
		return err
	}
	if err := move("127.60.0.1", own, scope.Set{}); !errors.Is(err, storage.ErrSimAddressOutOfReach) {
		t.Errorf("edit onto 127.60.0.1: err = %v, want ErrSimAddressOutOfReach", err)
	}
	if err := move("127.60.0.1", both, own); !errors.Is(err, storage.ErrSimAddressOutOfReach) {
		t.Errorf("edit by one who may change only their own simulation: err = %v, want ErrSimAddressOutOfReach", err)
	}
	if err := move("127.60.0.1", both, both); err != nil {
		t.Errorf("edit onto an address in reach: %v", err)
	}
	// One who changes no simulation gains none by sharing an address in reach.
	if _, err := probe("mine", "icmp", "127.60.0.1", both); err != nil {
		t.Errorf("probe aimed at an address in reach: %v", err)
	}
}

// TestSimAddressIsReadAsStored: the server checks the simulated address the
// endpoint is stored with, whatever other keys its params carry.
func TestSimAddressIsReadAsStored(t *testing.T) {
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
	all := scope.Set{All: true}
	ids := map[string]string{}
	for _, n := range []string{"mine", "other"} {
		c, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: n}, all, all, all, all, all)
		if err != nil {
			t.Fatal(err)
		}
		ids[n] = c.ID
	}
	create := func(comp, transport, params string, reach scope.Set) (*storage.Endpoint, error) {
		id := ids[comp]
		return gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Transport: transport, Component: &id, Params: []byte(params)}, reach)
	}
	if _, err := create("other", "icmp", `{"target":"127.60.0.1"}`, all); err != nil {
		t.Fatal(err)
	}
	own := scope.Set{IDs: []string{ids["mine"]}}
	mine, err := create("mine", "ssh", `{"target":"10.0.0.5:22"}`, own)
	if err != nil {
		t.Fatal(err)
	}
	for _, more := range []string{`"Target":"10.0.0.5:22"`, `"TARGET":5`} {
		params := `{"target":"127.60.0.1:22",` + more + `}`
		if _, err := create("mine", "tcp", params, own); !errors.Is(err, storage.ErrSimAddressOutOfReach) {
			t.Errorf("create with %s: err = %v, want ErrSimAddressOutOfReach", params, err)
		}
		if _, err := gw.UpdateEndpoint(ctx, "", mine.ID, storage.EndpointPatch{Params: []byte(params)}, own, own); !errors.Is(err, storage.ErrSimAddressOutOfReach) {
			t.Errorf("edit to %s: err = %v, want ErrSimAddressOutOfReach", params, err)
		}
		if _, err := create("mine", "tcp", `{"target":"[127.60.0.9]:22",`+more+`}`, own); !errors.Is(err, storage.ErrEndpointParamsInvalid) {
			t.Errorf("another spelling with %s: err = %v, want ErrEndpointParamsInvalid", more, err)
		}
	}
}

// TestSimAddressHoldsForTwoAtOnce: of two writes at the same moment that use one
// simulated address, the second is checked against the first, whoever made it.
func TestSimAddressHoldsForTwoAtOnce(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	all := scope.Set{All: true}
	ids := map[string]string{}
	for _, n := range []string{"mine", "other", "third"} {
		c, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: n}, all, all, all, all, all)
		if err != nil {
			t.Fatal(err)
		}
		ids[n] = c.ID
	}
	create := func(comp, target string, reach scope.Set) (*storage.Endpoint, error) {
		id := ids[comp]
		return gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Transport: "icmp", Component: &id, Params: []byte(`{"target":"` + target + `"}`)}, reach)
	}
	other, err := create("other", "10.0.0.5", all)
	if err != nil {
		t.Fatal(err)
	}
	own := scope.Set{IDs: []string{ids["mine"]}}
	// waiting is how many of the gateway's writes wait for a lock.
	waiting := func(want int) {
		t.Helper()
		for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			var n int
			if err := conn.QueryRow(ctx, `select count(distinct pid) from pg_locks where not granted
				and database = (select oid from pg_database where datname = current_database())`).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n == want {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("%d writes wait, want %d", n, want)
			}
		}
	}
	for name, c := range map[string]struct {
		address string
		first   func(address string) error
	}{
		"a create": {"127.60.0.1", func(a string) error { _, err := create("third", a, all); return err }},
		"an edit": {"127.60.0.2", func(a string) error {
			_, err := gw.UpdateEndpoint(ctx, "", other.ID, storage.EndpointPatch{Params: []byte(`{"target":"` + a + `"}`)}, all, all)
			return err
		}},
	} {
		// Both writes audit last, so holding the audit trail keeps the first one
		// written and not yet committed while the second is checked.
		tx, err := conn.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, `lock table audit_log in share mode`); err != nil {
			t.Fatal(err)
		}
		first, second := make(chan error, 1), make(chan error, 1)
		go func() { first <- c.first(c.address) }()
		waiting(1)
		go func() { _, err := create("mine", c.address, own); second <- err }()
		waiting(2)
		if err := tx.Rollback(ctx); err != nil {
			t.Fatal(err)
		}
		if err := <-first; err != nil {
			t.Fatalf("%s: the first write: %v", name, err)
		}
		if err := <-second; !errors.Is(err, storage.ErrSimAddressOutOfReach) {
			t.Errorf("%s: the second write: err = %v, want ErrSimAddressOutOfReach", name, err)
		}
	}
}

// TestSimAddressUsersReadByIndex holds the read of who uses a simulated address
// to its own index, so it never walks the endpoints of real components.
func TestSimAddressUsersReadByIndex(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, storagetest.NewDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	plan, err := accesspath.Explain(ctx, conn, storage.ExportSimAddressUsersSQL, "127.60.0.2", nil)
	if err != nil {
		t.Fatal(err)
	}
	scans := plan.Scans("endpoint")
	if len(scans) != 1 || scans[0].Index != "endpoint_sim_host_idx" || scans[0].Disabled || !strings.Contains(scans[0].Cond, "split_part") {
		t.Errorf("the read does not search endpoint_sim_host_idx by the address:\n\t%s", plan)
	}
}

// TestSimAddressHasOneSpelling: an endpoint that writes a simulated address any
// way but plainly is refused, and the migration rewrites the ones stored before
// the rule (#4076), so a read by the plain address finds every endpoint there.
// Other targets, however long, are left as they are.
func TestSimAddressHasOneSpelling(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	all := scope.Set{All: true}
	create := func(transport, target string) error {
		_, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Transport: transport, Params: []byte(`{"target":"` + target + `"}`)}, all)
		return err
	}
	for target, transport := range map[string]string{
		"[127.60.0.2]:22": "ssh", "[::ffff:127.60.0.2]:22": "ssh", "[::ffff:7f3c:2]:22": "ssh",
		"[127.60.0.2]": "snmp", "::ffff:127.60.0.2": "icmp", "x@127.60.0.2:80": "http", "127.60.0.2/a:80": "http",
	} {
		if err := create(transport, target); !errors.Is(err, storage.ErrEndpointParamsInvalid) {
			t.Errorf("%s aimed at %s: err = %v, want ErrEndpointParamsInvalid", transport, target, err)
		}
	}
	// Not repetitive, so it does not compress under the size of an index row.
	var long strings.Builder
	long.WriteString("127.60.")
	for i := range 2000 {
		fmt.Fprintf(&long, "%x", sha256.Sum256([]byte{byte(i), byte(i >> 8)}))
	}
	for _, target := range []string{"127.60.0.2", "10.127.60.5", long.String()} {
		if err := create("icmp", target); err != nil {
			t.Errorf("icmp aimed at %.20s: %v", target, err)
		}
	}

	raw, err := db.FS.ReadFile("migrations/20261226175500_simulated_endpoint_host.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(raw), "-- migrate:down")
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	stored := map[string]string{
		"[127.60.0.3]:22": "127.60.0.3:22", "[::ffff:127.60.0.4]:22": "127.60.0.4:22", "[::FFFF:7f3c:5]:22": "127.60.0.5:22",
		"[0:0:0:0:0:ffff:7f3c:6]:22": "127.60.0.6:22", "::ffff:127.60.0.7": "127.60.0.7", "[127.60.0.8]": "127.60.0.8",
		"127.60.0.9:22": "127.60.0.9:22", "[::ffff:10.0.0.5]:22": "[::ffff:10.0.0.5]:22", "[fd12::5]:22": "[fd12::5]:22",
		"[::zz]:22": "[::zz]:22", "a:b:c": "a:b:c", "codec.example:22": "codec.example:22",
		"::ffff:7f3c:b": "127.60.0.11", "[::ffff:127.60.0.12%eth0]:22": "127.60.0.12:22",
		"x@127.60.0.10:80": "127.60.0.10:80", "x:y@[127.60.0.13]:80/a?b=c@d": "127.60.0.13:80/a?b=c@d",
		"127.60.0.14/a:80": "127.60.0.14:80/a:80", "127.60.0.15:80/a": "127.60.0.15:80/a",
		"[127.60.0.16]:ssh": "127.60.0.16:ssh",
		"x@10.0.0.5:80":     "x@10.0.0.5:80", "10.0.0.5:80/x@127.60.0.2": "10.0.0.5:80/x@127.60.0.2", "127.60.5:22": "127.60.5:22",
	}
	ids := map[string]string{}
	for target := range stored {
		var id string
		if err := conn.QueryRow(ctx, `insert into endpoint (name, transport, params) values ('http', 'http', jsonb_build_object('target', $1::text, 'timeout', '2s')) returning id::text`, target).Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids[target] = id
	}
	for range 2 { // twice sets the same
		if _, err := conn.Exec(ctx, up); err != nil {
			t.Fatal(err)
		}
	}
	for target, want := range stored {
		var got, timeout string
		if err := conn.QueryRow(ctx, `select params->>'target', params->>'timeout' from endpoint where id = $1`, ids[target]).Scan(&got, &timeout); err != nil {
			t.Fatal(err)
		}
		if got != want || timeout != "2s" {
			t.Errorf("stored %s reads %s (timeout %s), want %s", target, got, timeout, want)
		}
	}
}
