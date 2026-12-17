package template_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/labcatalog"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/hyperscaleav/omniglass/internal/template"
)

// The shipped templates carry the two rules (#3210): no picture on the
// expected input on every display and projector slot that shows a room's
// content, and routing mismatch on each of those when the standard has a
// control-system slot; each slot expects hdmi1. Created, every standard's
// rules land as the operator's catalog rules bound to it (#3253), compiling
// against its own slots; a rule two templates ship alike is one catalog rule
// bound to both.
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
		// The classroom ships the auditorium's projection rules word for word
		// (#3329): one catalog rule each, bound to both, so the list never
		// shows two rules under one label.
		"medium-classroom": {"no-picture-projection", "routing-projection"},
		"training-room":    {"no-picture-front-display", "routing-front-display"},
		"meeting-room":     {"no-picture-main-display"},
		"lecture-hall":     {"no-picture-confidence-display", "no-picture-projection", "routing-confidence-display", "routing-projection"},
	}
	for std, names := range want {
		rs, err := gw.EffectiveSystemEventRulesForStandard(ctx, std)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, r := range rs {
			if r.Rule.CriteriaError != nil {
				t.Errorf("%s/%s does not compile: %s", std, r.Rule.Name, r.Rule.CriteriaError.Message)
			}
			// The shipped system rules reach every standard from the platform
			// (#3656); this is about what the template brings.
			if r.Rule.Namespace == "local" {
				got = append(got, r.Rule.Name)
			}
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
	r, err := gw.GetSystemEventRule(ctx, "routing-projection")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.Explains, []string{"no-picture-projection"}) {
		t.Errorf("routing explains %v, want the slot's no-picture", r.Explains)
	}
	// A creation that renames a template's rule renames it in the catalog it
	// writes, never in the shipped templates every later creation reads.
	shipped, err := template.Shipped().GetKind("medium-classroom", template.KindStandard)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range shipped.Standard.Rules {
		if r.Name == "routing-projection" && !slices.Equal(r.Explains, []string{"no-picture-projection"}) {
			t.Errorf("the shipped template's routing now explains %v: a creation rewrote the catalog", r.Explains)
		}
	}
	bs, err := gw.ListSystemEventRuleBindings(ctx, "no-picture-main-display", scope.Set{All: true})
	if err != nil {
		t.Fatal(err)
	}
	var bound []string
	for _, b := range bs {
		bound = append(bound, b.Standard)
	}
	if !slices.Equal(bound, []string{"divisible-conference", "huddle-room", "meeting-room", "mr55", "mr65", "mr75", "mr86", "mr98"}) {
		t.Errorf("no-picture-main-display is bound to %v, want every standard whose template ships it", bound)
	}
}

// A template's rule whose name, and whose <standard>-<rule> name, are both
// held by different rules takes the first free suffix rather than failing
// the standard's creation (#3253 review).
func TestATemplateRuleNameClashTakesAFreeSuffix(t *testing.T) {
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
	all := scope.Set{All: true}
	fire, fired := `slot.x["signal-state"] == "absent"`, "rule-fired"
	for _, name := range []string{"no-picture-main-display", "meeting-room-no-picture-main-display"} {
		if _, err := gw.CreateSystemEventRule(ctx, "", storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Name: name, FireCriteria: &fire, FireEventType: &fired}, all); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := template.CreateStandardFromTemplate(ctx, gw, template.Shipped(), "", "meeting-room", template.StandardOptions{RuleCreate: all, SystemUpdate: all}); err != nil {
		t.Fatalf("creating meeting-room with both names held = %v, want it created", err)
	}
	rs, err := gw.EffectiveSystemEventRulesForStandard(ctx, "meeting-room")
	rs = slices.DeleteFunc(rs, func(r storage.EffectiveSystemEventRule) bool { return r.Rule.Namespace != "local" })
	if err != nil || len(rs) != 1 || rs[0].Rule.Name != "meeting-room-no-picture-main-display-2" {
		t.Fatalf("meeting-room's rules = %+v (%v), want meeting-room-no-picture-main-display-2", rs, err)
	}
}

// A template that carries rules writes them into the catalog and binds them
// to the standard, so the Gateway holds the create to what those writes take
// (#3333): without an all-scope rule:create and system:update it is
// ErrSystemEventRuleForbidden and nothing lands; a template with no rules
// takes neither.
func TestATemplateWithRulesTakesTheRuleWritesInTheGateway(t *testing.T) {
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
	all := scope.Set{All: true}
	for _, opt := range []template.StandardOptions{{}, {RuleCreate: all}, {SystemUpdate: all}} {
		if _, err := template.CreateStandardFromTemplate(ctx, gw, template.Shipped(), "", "meeting-room", opt); !errors.Is(err, storage.ErrSystemEventRuleForbidden) {
			t.Fatalf("meeting-room with %+v = %v, want ErrSystemEventRuleForbidden", opt, err)
		}
	}
	if _, err := gw.GetStandard(ctx, "meeting-room"); !errors.Is(err, storage.ErrTypeNotFound) {
		t.Fatalf("a refused create left meeting-room behind (%v)", err)
	}
	if _, err := template.CreateStandardFromTemplate(ctx, gw, template.Shipped(), "", "simple-meeting-room", template.StandardOptions{}); err != nil {
		t.Fatalf("simple-meeting-room, which carries no rules, = %v, want it created", err)
	}
	if _, err := template.CreateStandardFromTemplate(ctx, gw, template.Shipped(), "", "meeting-room", template.StandardOptions{RuleCreate: all, SystemUpdate: all}); err != nil {
		t.Fatalf("meeting-room with the rule writes = %v, want it created", err)
	}
}
