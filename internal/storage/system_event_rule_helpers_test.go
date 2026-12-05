package storage_test

import (
	"context"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// createBoundRule writes a system event rule into the catalog and binds it
// to a standard, as a standard's rule was written before #3253: the generic
// event pair when the spec names none.
func createBoundRule(ctx context.Context, gw storage.Gateway, standard string, spec storage.SystemEventRuleSpec) (*storage.SystemEventRule, error) {
	all := scope.Set{All: true}
	if spec.FireEventType == nil {
		fired := "rule-fired"
		spec.FireEventType = &fired
	}
	if spec.ClearEventType == nil {
		cleared := "rule-cleared"
		spec.ClearEventType = &cleared
	}
	r, err := gw.CreateSystemEventRule(ctx, "", spec, all)
	if err != nil {
		return nil, err
	}
	if _, err := gw.CreateSystemEventRuleBinding(ctx, "", r.Name, storage.SystemEventRuleBindingSpec{Standard: standard, VariableRead: all}, all, all, all); err != nil {
		return nil, err
	}
	return gw.GetSystemEventRule(ctx, r.Name)
}
