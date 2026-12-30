package storage_test

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// Two placement writes that each pass the secret guard alone must not both
// commit when together they hand a credential to a collector nobody checked
// (#3514). T1 binds a location to an outpost; T2 moves a component that
// carries a secret into that location. Each reads the other's side as it was
// before the other commits, so without one lock they both pass and the secret
// goes to the outpost under a caller with no secret:bind. T1 is held open
// after its own guard has read, T2 runs into it, and the one that goes second
// must be the one refused.
func TestTwoPlacementWritesCannotBothPassTheSecretGuard(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, storagetest.NewDSN(t), storage.WithSecretProvider(secret.NewStaticProvider(bytes.Repeat([]byte{0x7}, 32))))
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	all := scope.Set{All: true}
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "edge-x"}, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateLocation(ctx, "", storage.LocationSpec{Name: "site-l", LocationType: "campus"}, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "amp-c"}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateSecret(ctx, "", storage.SecretSpec{Name: "lab-community", SecretType: "snmp-community", OwnerKind: "platform",
		Fields: map[string]string{"community": "public"}}, all, scope.Set{All: true}); err != nil {
		t.Fatal(err)
	}
	drv, comp := "snmp-scalar", "amp-c"
	if _, err := gw.CreateDriver(ctx, "", storage.Driver{Name: drv, Label: "SNMP Scalar", Version: "1.0.0", Spec: []byte(snmpSpec)}); err != nil {
		t.Fatal(err)
	}
	ep, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Driver: &drv, Component: &comp,
		Inputs: map[string]string{"host": "10.20.4.40", "community": "lab-community"}, SecretRead: all, SecretBind: all, SecretAdmin: scope.Set{All: true}}, all)
	if err != nil {
		t.Fatal(err)
	}

	// The first guard to run holds there until released; later ones pass.
	reached, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	free := func() { releaseOnce.Do(func() { close(release) }) }
	defer free() // a failed check below must not leave the held write open
	var calls atomic.Int32
	gw.SetPlacementHook(func() {
		if calls.Add(1) == 1 {
			close(reached)
			<-release
		}
	})

	noBind := storage.SecretUse{Read: all} // may read secrets, may not bind them
	var wg sync.WaitGroup
	var bindErr, moveErr error
	wg.Add(1)
	go func() {
		defer wg.Done()
		x := "edge-x"
		_, bindErr = gw.SetOutpostBinding(ctx, "", "location", "site-l", &x, storage.AnyOutpost, all, all, true, noBind)
	}()
	<-reached // T1 has read its snapshots and holds its uncommitted binding

	moveDone := make(chan struct{})
	go func() {
		defer close(moveDone)
		l := "site-l"
		_, moveErr = gw.MoveComponent(ctx, "", "amp-c", storage.ComponentMove{LocationName: &l, Secrets: noBind}, all, all, all)
	}()
	select {
	case <-moveDone:
		t.Fatalf("the move finished while the binding was still open (err %v): the two writes do not serialize", moveErr)
	case <-time.After(400 * time.Millisecond):
	}
	free()
	wg.Wait()
	<-moveDone

	if bindErr != nil {
		t.Fatalf("the binding, first in, failed: %v", bindErr)
	}
	if !errors.Is(moveErr, storage.ErrSecretForbidden) {
		t.Fatalf("the move that landed on a bound location without secret:bind: err = %v, want ErrSecretForbidden", moveErr)
	}
	got, err := gw.GetEndpoint(ctx, ep.ID, all)
	if err != nil {
		t.Fatal(err)
	}
	if got.Placement == nil || got.Placement.SourceKind != "default" || got.Placement.Outpost != nil {
		t.Fatalf("the endpoint ended on %+v: its secret went to the outpost unchecked", got.Placement)
	}
}
