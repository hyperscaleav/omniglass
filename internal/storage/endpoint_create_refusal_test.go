package storage_test

import (
	"context"
	"errors"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// TestEndpointCreateRefusalFollowsTheComponentReadScope is #3022, the rule
// resolveCreateParentRef holds for a parent (ADR-1964) applied to the component
// an endpoint create names: a component outside the caller's component:read
// and one that does not exist are one identical refusal, and a component the
// caller may read but not attach to is a 403 that names the create scope.
func TestEndpointCreateRefusalFollowsTheComponentReadScope(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, storagetest.NewDSN(t))
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	t.Cleanup(gw.Close)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	compA := mustCreateComponent(t, gw, storage.ComponentSpec{Name: "comp-a"}, all)
	mustCreateComponent(t, gw, storage.ComponentSpec{Name: "comp-b"}, all)
	onA := scope.Set{IDs: []string{compA.ID}}

	create := func(component string, read scope.Set) error {
		_, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{
			Transport: "http", Component: strptr(component), Params: []byte(`{"target":"127.0.0.1:1"}`),
			ComponentRead: read,
		}, onA)
		return err
	}

	missing := create("comp-nowhere", onA)
	if !errors.Is(missing, storage.ErrEndpointComponentNotFound) {
		t.Fatalf("a component that does not exist = %v, want ErrEndpointComponentNotFound", missing)
	}
	// Outside read: the same refusal as missing, word for word.
	if err := create("comp-b", onA); !errors.Is(err, storage.ErrEndpointComponentNotFound) || err.Error() != missing.Error() {
		t.Errorf("a component outside read = %v, want the missing component's own %v", err, missing)
	}
	// The zero read (a caller that did not pass one) discloses nothing either.
	if err := create("comp-b", scope.Set{}); !errors.Is(err, storage.ErrEndpointComponentNotFound) {
		t.Errorf("a component with no read scope = %v, want ErrEndpointComponentNotFound", err)
	}
	// Readable but outside the create scope: the named 403, still a forbidden.
	err = create("comp-b", all)
	if !errors.Is(err, storage.ErrEndpointComponentOutOfScope) || !errors.Is(err, storage.ErrEndpointForbidden) {
		t.Errorf("a readable component outside create = %v, want ErrEndpointComponentOutOfScope (an ErrEndpointForbidden)", err)
	}
	// Inside create: served whatever the read scope.
	if err := create("comp-a", scope.Set{}); err != nil {
		t.Errorf("a component inside create = %v, want the endpoint", err)
	}
}
