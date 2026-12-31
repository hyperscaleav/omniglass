package storage_test

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// TestSetOutletOffHoldsHoweverTheOutletIsSpelled: set-outlet's schema types
// the outlet an integer, which 2.0 and 2e0 both are, and the PDU switches
// outlet 2 for each. The hold set must follow the outlet the PDU switches, so
// every spelling of 2 holds the codec on outlet 2, not only the bare digits
// the dependency names it by (#1653, carried to set-outlet by #2891). The
// rest of set-outlet's delivery is TestSetOutletHoldsWhatTheOutletFeedsOnlyWhenItCutsIt.
func TestSetOutletOffHoldsHoweverTheOutletIsSpelled(t *testing.T) {
	t.Parallel()
	f := newDepFixture(t)
	ctx := context.Background()
	for _, c := range []string{"pdu-s", "codec-s"} {
		f.component(t, c)
	}
	attachFerritePDUAPI(t, f, "pdu-s")
	codecAPI := f.endpoint(t, "codec-s", "http", false)
	f.depend(t, "codec-s", "pdu-s", connection.KindPowerCord, "2")

	for _, outlet := range []string{`2`, `2.0`, `2e0`, `20e-1`} {
		cmd, err := f.gw.IssueCommand(ctx, f.actor, "component", "pdu-s", "set-outlet", "", nil,
			json.RawMessage(`{"outlet":`+outlet+`, "state": "off"}`))
		if err != nil {
			t.Fatalf("issue set-outlet off on %s: %v", outlet, err)
		}
		d := f.deliveryOf(t, cmd.ID)
		if !slices.Equal(d.HoldEndpoints, []string{codecAPI}) {
			t.Errorf("set-outlet off on %s hold set = %v, want the codec on outlet 2 [%s]", outlet, d.HoldEndpoints, codecAPI)
		}
	}
}

// attachFerritePDUAPI attaches the shipped ferrite-pdu-api driver to a PDU on
// the fixture's outpost, its login a basic-auth secret. A secret is sealed, so
// this goes through a gateway holding a key; the fixture's own gateway reads
// the command wire, which never carries the credential.
func attachFerritePDUAPI(t *testing.T, f *depFixture, pdu string) {
	t.Helper()
	ctx := context.Background()
	all := scope.Set{All: true}
	gw, err := storage.NewPG(ctx, f.dsn, storage.WithSecretProvider(secret.NewStaticProvider(bytes.Repeat([]byte{0x7}, 32))))
	if err != nil {
		t.Fatalf("open keyed gateway: %v", err)
	}
	defer gw.Close()
	login := pdu + "-login"
	if _, err := gw.CreateSecret(ctx, "", storage.SecretSpec{
		Name: login, SecretType: "basic-auth", OwnerKind: "platform",
		Fields: map[string]string{"username": "ferrite", "password": "ferrite"},
	}, all, scope.Set{All: true}); err != nil {
		t.Fatalf("create secret: %v", err)
	}
	drv, outpost := "ferrite-pdu-api", f.outpost
	if _, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{
		Driver: &drv, Component: &pdu, Outpost: &outpost, Choice: storage.AnyOutpost,
		Inputs:     map[string]string{"host": "10.20.9.20", "login": login},
		SecretRead: all, SecretBind: all, SecretAdmin: scope.Set{All: true},
	}, all); err != nil {
		t.Fatalf("attach ferrite-pdu-api: %v", err)
	}
}
