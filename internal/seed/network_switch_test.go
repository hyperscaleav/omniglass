package seed_test

import (
	"context"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// A network switch is a kind of network device (#4606): it takes the name stem,
// short form and icon of its parent.
func TestNetworkSwitchShipsUnderNetworkDevice(t *testing.T) {
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, storagetest.NewDSN(t))
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	parent, err := gw.GetComponentType(ctx, "network-device")
	if err != nil {
		t.Fatal(err)
	}
	got, err := gw.GetComponentType(ctx, "network-switch")
	if err != nil {
		t.Fatalf("network-switch: %v", err)
	}
	if !got.Official || got.Label != "Network switch" || got.ParentID == nil || *got.ParentID != parent.ID {
		t.Errorf("network-switch = %+v, want the official Network switch under network-device", got)
	}
	if got.Stem != nil || got.Abbrev != nil || got.Icon != nil {
		t.Errorf("network-switch sets its own stem, short form or icon: %+v, want them inherited", got)
	}
}

// A customer who made a network-switch type before this release keeps it: the
// upgrade doesn't fail, and the bare name still reaches theirs. A component
// classed as Network device keeps that class.
func TestAnUpgradeKeepsACustomersNetworkSwitchType(t *testing.T) {
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, storagetest.NewDSN(t))
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	stem := "sw"
	theirs, err := gw.CreateComponentType(ctx, "", storage.ComponentType{Name: "network-switch", Label: "Our switch", Stem: &stem})
	if err != nil {
		t.Fatalf("the customer's type: %v", err)
	}

	for boot := 1; boot <= 2; boot++ {
		if err := seed.Run(ctx, gw); err != nil {
			t.Fatalf("boot %d: %v", boot, err)
		}
	}

	got, err := gw.GetComponentType(ctx, "network-switch")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != theirs.ID || got.Official || got.Label != "Our switch" || got.ParentID != nil {
		t.Errorf("network-switch = %+v, want the customer's type untouched", got)
	}
}
