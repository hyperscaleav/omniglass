package seed_test

import (
	"context"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/jackc/pgx/v5"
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
	if !got.Official || got.Label != "Network Switch" || got.ParentID == nil || *got.ParentID != parent.ID {
		t.Errorf("network-switch = %+v, want the official Network Switch under network-device", got)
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
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	// Back to what the earlier release shipped: no network-switch.
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	if tag, err := conn.Exec(ctx, `delete from component_type where namespace = 'builtin' and name = 'network-switch'`); err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("remove the shipped network-switch: %d rows, %v", tag.RowsAffected(), err)
	}
	stem := "sw"
	theirs, err := gw.CreateComponentType(ctx, "", storage.ComponentType{Name: "network-switch", Label: "Our switch", Stem: &stem})
	if err != nil {
		t.Fatalf("the customer's type: %v", err)
	}
	all := scope.Set{All: true}
	product := storagetest.MintProduct(t, ctx, gw, "network-device").Name
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "router-1", ProductName: &product}, all, all, all, all, all); err != nil {
		t.Fatalf("the customer's component: %v", err)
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
	var class string
	if err := conn.QueryRow(ctx, `select t.name from component c
		join product p on p.id = c.product_id
		join component_type t on t.id = p.component_type_id
		where c.name = 'router-1'`).Scan(&class); err != nil {
		t.Fatal(err)
	}
	if class != "network-device" {
		t.Errorf("router-1 is classed %q after the upgrade, want network-device", class)
	}
}
