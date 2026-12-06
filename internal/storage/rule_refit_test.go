package storage_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// An edit to a component event rule's key refits every binding by the fit a
// bind takes, as a system event rule's criteria edit does (#3329): a rule on
// icmp-rtt-avg bound to a product whose components answer only icmp cannot
// move to tcp-connect-time, a key only the tcp probe lands; the refusal names
// the binding.
func TestAnEventRuleKeyEditRefitsItsBindings(t *testing.T) {
	t.Parallel()
	r := newVarRig(t)
	key := "tcp-connect-time"
	_, err := r.f.gw.UpdateEventRule(r.ctx, "", "rtt-high", storage.EventRulePatch{SampleKey: &key, VariableRead: r.f.all}, r.f.all)
	var unfit *storage.RuleBindingsUnfitError
	if !errors.Is(err, storage.ErrEventRuleInvalid) || !errors.As(err, &unfit) || !strings.Contains(err.Error(), "product "+r.p.Name) {
		t.Fatalf("moving the rule to a key its product's components do not report: %v, want ErrEventRuleInvalid naming product %s", err, r.p.Name)
	}
}

// An edit to a component calc rule's inputs refits every binding (#3329): a
// rule bound to a product reporting room-temperature cannot move its input to
// tcp-connect-time, which nothing of the product answers.
func TestACalcRuleInputsEditRefitsItsBindings(t *testing.T) {
	t.Parallel()
	r := newBindRig(t)
	if _, err := r.createUnbound(avgSpec("temp-mean")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.CreateCalcRuleBinding(r.ctx, "", "component", "temp-mean",
		storage.CalcRuleBindingSpec{CalcRulePoint: storage.CalcRulePoint{Product: r.product}}, r.all, r.all, r.all); err != nil {
		t.Fatal(err)
	}
	inputs := []rules.CalcInput{{Alias: "t", Key: "tcp-connect-time"}}
	_, err := r.gw.UpdateCalcRule(r.ctx, "", "component", "temp-mean", storage.CalcRulePatch{ComponentRead: scope.Set{All: true}, Inputs: &inputs}, r.all)
	var unfit *storage.RuleBindingsUnfitError
	if !errors.Is(err, storage.ErrCalcRuleInvalid) || !errors.As(err, &unfit) || !strings.Contains(err.Error(), "product "+r.product) {
		t.Fatalf("moving the input to a key the product does not report: %v, want ErrCalcRuleInvalid naming product %s", err, r.product)
	}
}

// A rule created bound to a standard binds with the caller's system scopes,
// as a bind on its own does, never the rule:create scope it was created with
// (#3329): a caller who may write rules everywhere but update one system
// binds no standard, and a caller reading only some components writes no
// criteria over every member of a standard's systems.
func TestARuleCreatedBoundBindsWithThePointsScopes(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	fire, fired := `slot.projection["light-source-hours"] > 20000`, "rule-fired"
	some := scope.Set{IDs: []string{f.sysID}}
	spec := storage.SystemEventRuleSpec{Name: "lamp-old", FireCriteria: &fire, FireEventType: &fired, BindStandard: "classroom-std",
		ComponentRead: f.all, SystemRead: f.all, SystemUpdate: some}
	if _, err := f.gw.CreateSystemEventRule(f.ctx, "", spec, f.all); !errors.Is(err, storage.ErrSystemEventRuleForbidden) {
		t.Fatalf("a standard bound by a caller updating one system: %v, want ErrSystemEventRuleForbidden", err)
	}
	spec.SystemUpdate, spec.ComponentRead = f.all, some
	if _, err := f.gw.CreateSystemEventRule(f.ctx, "", spec, f.all); !errors.Is(err, storage.ErrSystemEventRuleCriteriaForbidden) {
		t.Fatalf("criteria written by a caller reading one component: %v, want ErrSystemEventRuleCriteriaForbidden", err)
	}
	spec.ComponentRead = f.all
	if _, err := f.gw.CreateSystemEventRule(f.ctx, "", spec, f.all); err != nil {
		t.Fatal(err)
	}
}
