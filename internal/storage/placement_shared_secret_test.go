package storage_test

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// A secret name that several secrets share can ride a placement move only when
// the caller may bind every copy that exists (#3514). Three copies of one name
// (platform, place, component); the component's own is the one the cascade
// resolves for its endpoint. When that copy is admin only and the caller has no
// admin tier, the caller cannot see it, so the move is refused. When the caller
// can bind all three, the move goes through.
func TestAMoveWithASharedSecretNeedsBindOnEveryCopy(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		sensitive bool
		wantErr   bool
	}{
		{"a copy the caller cannot see", true, true},
		{"every copy bindable", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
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
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			_, err = gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "edge-x"}, all, all)
			must(err)
			_, err = gw.CreateLocation(ctx, "", storage.LocationSpec{Name: "site-l", LocationType: "campus"}, all, all)
			must(err)
			_, err = gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "amp-c", LocationName: strptr("site-l")}, all, all, all, all, all)
			must(err)
			_, err = gw.CreateDriver(ctx, "", storage.Driver{Name: "snmp-scalar", Label: "SNMP Scalar", Version: "1.0.0", Spec: []byte(snmpSpec)})
			must(err)
			secretAt := func(kind string, owner *string, sensitive bool) {
				t.Helper()
				_, err := gw.CreateSecret(ctx, "", storage.SecretSpec{Name: "lab-community", SecretType: "snmp-community", OwnerKind: kind, OwnerName: owner,
					AdminSensitive: &sensitive, Fields: map[string]string{"community": "public"}}, all, true)
				must(err)
			}
			// One copy at attach time, so the attach itself is unambiguous.
			secretAt("platform", nil, false)
			drv, comp := "snmp-scalar", "amp-c"
			ep, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Driver: &drv, Component: &comp,
				Inputs: map[string]string{"host": "10.20.4.40", "community": "lab-community"}, SecretRead: all, SecretBind: all, CanAdmin: true}, all)
			must(err)
			secretAt("location", strptr("site-l"), false)
			secretAt("component", strptr("amp-c"), tc.sensitive)

			noAdmin := storage.SecretUse{Read: all, Bind: all} // no admin tier
			x := "edge-x"
			_, err = gw.SetOutpostBinding(ctx, "", "location", "site-l", &x, storage.AnyOutpost, all, all, true, noAdmin)
			if tc.wantErr {
				if !errors.Is(err, storage.ErrSecretForbidden) {
					t.Fatalf("the move with a copy the caller cannot bind: err = %v, want ErrSecretForbidden", err)
				}
			} else if err != nil {
				t.Fatalf("the move with every copy bindable: %v", err)
			}
			got, err := gw.GetEndpoint(ctx, ep.ID, all)
			must(err)
			moved := got.Placement != nil && got.Placement.Outpost != nil
			if moved == tc.wantErr {
				t.Fatalf("endpoint placement %+v after the move, moved = %v, want %v", got.Placement, moved, !tc.wantErr)
			}
		})
	}
}
