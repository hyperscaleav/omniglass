package storage_test

import (
	"context"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// TestStandardSlotsListInDeclaredOrder: a standard's slots read back in the
// order they were declared (a standard template's order, or the order an
// operator added them), not by name, so a walk of the slots reads as the
// standard reads (#3287 captures).
func TestStandardSlotsListInDeclaredOrder(t *testing.T) {
	t.Parallel()
	gw, _ := planFixture(t)
	ctx := context.Background()
	if _, err := gw.CreateStandardFromTemplate(ctx, "", storage.StandardFromTemplate{Name: "ordered-room", Label: "Ordered", Slots: []storage.TemplateSlot{
		{SystemSlotSpec: storage.SystemSlotSpec{Name: "video-bar", Label: "Video bar"}},
		{SystemSlotSpec: storage.SystemSlotSpec{Name: "main-display", Label: "Main display"}},
		{SystemSlotSpec: storage.SystemSlotSpec{Name: "touch-control", Label: "Touch control"}},
	}}); err != nil {
		t.Fatalf("standard: %v", err)
	}
	if _, err := gw.SetSystemSlot(ctx, "", "standard", "ordered-room", storage.SystemSlotSpec{Name: "a-late-slot", Label: "Late", Quorum: 1, Impact: "degraded"}); err != nil {
		t.Fatalf("add slot: %v", err)
	}
	slots, err := gw.ListSystemSlots(ctx, "standard", "ordered-room")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, s := range slots {
		names = append(names, s.Name)
	}
	if got := strings.Join(names, ","); got != "video-bar,main-display,touch-control,a-late-slot" {
		t.Fatalf("slots = %s, want the declared order", got)
	}
}
