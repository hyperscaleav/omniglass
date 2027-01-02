package labcatalog_test

import (
	"context"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/labcatalog"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/hyperscaleav/omniglass/internal/template"
)

// The lab's switches are classed as switches (#4606).
func TestTheLabsSwitchesAreNetworkSwitches(t *testing.T) {
	t.Parallel()
	seen := 0
	for _, p := range labcatalog.Products() {
		if p.Vendor != "gantry" {
			continue
		}
		seen++
		if p.ComponentType != "network-switch" {
			t.Errorf("%s is classified %q, want network-switch", p.Name, p.ComponentType)
		}
	}
	if seen == 0 {
		t.Fatal("the lab has no Gantry switch")
	}
}

// A shipped slot that asks for a network device still takes a switch, because a
// type covers everything under it (#4606). A slot that asks for a switch does
// not take a plain network device.
func TestASwitchFillsASlotThatAsksForANetworkDevice(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	gw, _ := bootSeeded(t)
	all := scope.Set{All: true}
	product := storagetest.MintProduct(t, ctx, gw, "network-switch").Name
	std := "divisible-conference"
	if _, err := template.CreateStandardFromTemplate(ctx, gw, template.Shipped(), "", std, template.StandardOptions{RuleCreate: all, SystemUpdate: all}); err != nil {
		t.Fatalf("standard %s: %v", std, err)
	}
	s, err := gw.GetStandard(ctx, std)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "hall", StandardID: &s.ID}, all, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "switch-1", ProductName: &product}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	if err := gw.AssignSlot(ctx, "", "hall", "network-switch", "switch-1", all, all, all, all); err != nil {
		t.Errorf("a switch in the slot that asks for a network device: %v", err)
	}

	plain := storagetest.MintProduct(t, ctx, gw, "network-device").Name
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "router-1", ProductName: &plain}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	one := 1
	if _, err := gw.SetSystemSlot(ctx, "", "system", "hall", storage.SystemSlotSpec{Name: "edge", Quorum: &one, AcceptedTypes: []string{"network-switch"}}); err != nil {
		t.Fatal(err)
	}
	if err := gw.AssignSlot(ctx, "", "hall", "edge", "router-1", all, all, all, all); err == nil {
		t.Error("a plain network device filled a slot that asks for a switch")
	}
}
