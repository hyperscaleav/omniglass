package storage_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/rules"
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
	_, err := r.gw.UpdateCalcRule(r.ctx, "", "component", "temp-mean", storage.CalcRulePatch{Inputs: &inputs}, r.all)
	var unfit *storage.RuleBindingsUnfitError
	if !errors.Is(err, storage.ErrCalcRuleInvalid) || !errors.As(err, &unfit) || !strings.Contains(err.Error(), "product "+r.product) {
		t.Fatalf("moving the input to a key the product does not report: %v, want ErrCalcRuleInvalid naming product %s", err, r.product)
	}
}
