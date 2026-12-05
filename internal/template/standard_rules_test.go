package template_test

import (
	"context"
	"slices"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/labcatalog"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/hyperscaleav/omniglass/internal/template"
)

// The shipped templates carry the two rules (#3210): no picture on the
// expected input on every display and projector slot that shows a room's
// content, and routing mismatch on each of those when the standard has a
// control-system slot; each slot expects hdmi1. Created, every standard's
// rules compile against its own slots and land as the operator's rows.
func TestTheShippedStandardsCarryTheRoomRules(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, storagetest.NewDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	storagetest.SeedLabCatalog(t, gw)
	// The lab's catalog: the training room pins a lab display (ADR-3250).
	if _, err := template.CreateAllStandards(ctx, gw, labcatalog.Templates(), ""); err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{
		"medium-classroom": {"no-picture-projection", "routing-projection"},
		"training-room":    {"no-picture-front-display", "routing-front-display"},
		"meeting-room":     {"no-picture-main-display"},
		"lecture-hall":     {"no-picture-confidence-display", "no-picture-projection", "routing-confidence-display", "routing-projection"},
	}
	for std, names := range want {
		rs, err := gw.ListStandardRules(ctx, std)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, r := range rs {
			if r.CompileError != "" {
				t.Errorf("%s/%s does not compile: %s", std, r.Name, r.CompileError)
			}
			got = append(got, r.Name)
		}
		if !slices.Equal(got, names) {
			t.Errorf("%s rules = %v, want %v", std, got, names)
		}
	}
	slots, err := gw.ListSystemSlots(ctx, "standard", "medium-classroom")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range slots {
		if s.Name == "projection" && s.ExpectedInput != "hdmi1" {
			t.Errorf("medium-classroom projection expects %q, want hdmi1", s.ExpectedInput)
		}
	}
	r, err := gw.GetStandardRule(ctx, "medium-classroom", "routing-projection")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.Explains, []string{"no-picture-projection"}) {
		t.Errorf("routing explains %v, want the slot's no-picture", r.Explains)
	}
}
