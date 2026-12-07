package api

import (
	"context"
	"errors"

	"github.com/danielgtaylor/huma/v2"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// unfitBindings is the 422 for a rule edit refused because bindings of the
// rule would no longer fit it (#3329), naming only a binding the caller may
// read (refusal-names-unreadable-row): one on a catalog point (a product,
// standard or transport) to anyone editing rules, one on a component or
// system only to a caller reading it, and otherwise none, with no count. A
// failed scope check fails closed. nil when err is no such refusal. Every
// rule tier's update answers through it.
func (a *authenticator) unfitBindings(ctx context.Context, gw storage.Gateway, err error) error {
	var u *storage.RuleBindingsUnfitError
	if !errors.As(err, &u) {
		return nil
	}
	ids := map[string][]string{}
	for _, b := range u.Bindings {
		if b.OwnerID != "" {
			ids[b.OwnerKind] = append(ids[b.OwnerKind], b.OwnerID)
		}
	}
	readable := map[string]bool{}
	for kind, list := range ids {
		ok, serr := gw.InScopeIDs(ctx, kind, list, a.scopeFor(ctx, kind, "read"))
		if serr != nil {
			return huma.Error500InternalServerError("rule operation failed")
		}
		for id, yes := range ok {
			readable[id] = readable[id] || yes
		}
	}
	for i := range u.Bindings {
		if b := &u.Bindings[i]; b.OwnerID == "" || readable[b.OwnerID] {
			return huma.Error422UnprocessableEntity(u.Refusal(b))
		}
	}
	return huma.Error422UnprocessableEntity(u.Refusal(nil))
}
