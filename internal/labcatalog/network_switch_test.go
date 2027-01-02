package labcatalog_test

import (
	"context"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/labcatalog"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/template"
)

// A shipped slot that asks for a network device still takes a switch, because a
// type covers everything under it (#4606). A slot that asks for a switch does
// not take a plain network device.
func TestASwitchFillsASlotThatAsksForANetworkDevice(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	gw, _ := bootSeeded(t)
	all := scope.Set{All: true}
	if err := labcatalog.Seed(ctx, gw, ""); err != nil {
		t.Fatalf("lab seed: %v", err)
	}
	product := "gantry-poe-8"
	p, err := gw.GetProduct(ctx, product)
	if err != nil {
		t.Fatal(err)
	}
	if p.ComponentType != "network-switch" {
		t.Errorf("%s is classified %q, want network-switch", product, p.ComponentType)
	}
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

	plain := "plain-router"
	if _, err := gw.CreateProduct(ctx, "", storage.Product{Name: plain, Label: "Plain router", ComponentType: "network-device"}); err != nil {
		t.Fatal(err)
	}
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
