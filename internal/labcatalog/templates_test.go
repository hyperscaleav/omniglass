package labcatalog_test

import (
	"context"
	"slices"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/labcatalog"
	"github.com/hyperscaleav/omniglass/internal/template"
)

// labOnly is the lab's own templates: the ones its catalog offers that the
// shipped one does not.
func labOnly(t *testing.T) []template.Template {
	t.Helper()
	var out []template.Template
	for _, tm := range labcatalog.Templates().List("") {
		if _, err := template.Shipped().Get(tm.Name); err != nil {
			out = append(out, tm)
		}
	}
	return out
}

// A lab offers the shipped templates and its own beside them (ADR-3250): the
// templates that pin or fill with a lab product. Each of its own names a lab
// product or builds on one of its own, and a variant of its own hangs off
// the shipped parent it always had.
func TestTheLabOffersItsTemplatesBesideTheShippedOnes(t *testing.T) {
	lab := labcatalog.Templates()
	for _, tm := range template.Shipped().List("") {
		if _, err := lab.Get(tm.Name); err != nil {
			t.Errorf("the lab does not offer the shipped template %s", tm.Name)
		}
	}
	own := labOnly(t)
	if len(own) == 0 {
		t.Fatal("the lab offers no template of its own")
	}
	var names []string
	for _, tm := range own {
		names = append(names, tm.Name)
	}
	for _, want := range []string{"mr55", "mr98", "ds55", "ds75", "training-room", "meeting-floor"} {
		if !slices.Contains(names, want) {
			t.Errorf("the lab's own templates %v lack %s", names, want)
		}
	}
	// Meeting Room 55 and Digital Sign 55 retired for the shipped Meeting
	// Room, whose slots the operator fills (#3284).
	for _, gone := range []string{"mr55-system", "ds55-system"} {
		if _, err := lab.Get(gone); err == nil {
			t.Errorf("the lab still offers the retired system template %s", gone)
		}
	}
	if len(lab.List(template.KindComponent)) == 0 {
		t.Error("the lab offers no component template")
	}
	mr55, err := lab.GetKind("mr55", template.KindStandard)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := template.Shipped().GetKind(mr55.Standard.Parent, template.KindStandard); err != nil {
		t.Errorf("mr55's parent %q is not a shipped template: %v", mr55.Standard.Parent, err)
	}
}

// On a lab, every standard template creates, the lab's variants over the
// shipped parents they hang off, and every template dry-runs clean against
// the boot seed plus the lab catalog.
func TestALabCreatesFromEveryTemplateItOffers(t *testing.T) {
	t.Parallel()
	gw, _ := bootSeeded(t)
	ctx := context.Background()
	if err := labcatalog.Seed(ctx, gw, ""); err != nil {
		t.Fatal(err)
	}
	for _, err := range template.Check(ctx, labcatalog.Templates(), gw) {
		t.Error(err)
	}
	created, err := template.CreateAllStandards(ctx, gw, labcatalog.Templates(), "")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := len(created), len(labcatalog.Templates().List(template.KindStandard)); got != want {
		t.Errorf("created %d standards, want every one the lab offers (%d)", got, want)
	}
	for _, name := range []string{"meeting-room", "mr55", "training-room", "ds75"} {
		if !slices.Contains(created, name) {
			t.Errorf("the lab created %v, without %s", created, name)
		}
	}
}
