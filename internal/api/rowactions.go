package api

import (
	"context"
	"slices"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// treeActions are the per-row affordances the console gates on a tree entity:
// create (a child under this row), update, and delete. read is omitted, since
// every row the list returns is already in the caller's read scope by
// construction.
var treeActions = []string{"create", "update", "delete"}

// actionLink is on a component's row when a relationship to another component may
// have this one as an end (#3889): the caller may update it and issue commands to
// it, each by its own scope, as the write checks (storage's link_rights.go). A
// system takes no commands, so its update says the same.
const actionLink = "link"

// rowActions computes, for a page of tree-entity rows, which of create, update
// and delete (and move for a system, link for a component) the caller may
// perform on each, using the SAME per-action scope the
// gateway enforces. One InScopeIDs query per action answers the whole page, so
// the console renders exactly the affordances the server would allow, a hint that
// cannot disagree with enforcement because it shares the resolution. The server
// stays the only authority; this only decides which buttons to show.
func (a *authenticator) rowActions(ctx context.Context, gw storage.Gateway, resource string, ids []string) (map[string][]string, error) {
	perID := make(map[string][]string, len(ids))
	for _, action := range treeActions {
		inScope, err := gw.InScopeIDs(ctx, resource, ids, a.scopeFor(ctx, resource, action))
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			if inScope[id] {
				perID[id] = append(perID[id], action)
			}
		}
	}
	// A system's row also says move, its own permission: the console offers to
	// move the systems inside one only where the route would take it (#4569).
	if resource == "system" {
		movable, err := gw.InScopeIDs(ctx, resource, ids, a.scopeFor(ctx, resource, "move"))
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			if movable[id] {
				perID[id] = append(perID[id], "move")
			}
		}
	}
	if resource != "component" {
		return perID, nil
	}
	// One in several systems is deleted by someone who may on them all.
	shared, err := gw.SharedBeyondReach(ctx, ids, a.scopeFor(ctx, "component", "delete"))
	if err != nil {
		return nil, err
	}
	for id := range shared {
		perID[id] = slices.DeleteFunc(perID[id], func(action string) bool { return action == "delete" })
	}
	commands, err := gw.InScopeIDs(ctx, resource, ids, a.scopeFor(ctx, "command", "issue"))
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		if commands[id] && slices.Contains(perID[id], "update") {
			perID[id] = append(perID[id], actionLink)
		}
	}
	return perID, nil
}

// Rule bindings carry the same hint (#3257): a binding's actions (update its
// overrides, delete it unless it ships), a rule's bind points, and an
// entity's effective-rules actions (bind: make, override and remove a
// binding there). Each is the write path's own check run without the write:
// a kind's binding gate (bindingGate, calcBindingGate, systemBindingGate:
// rule:read, the point's update, and an all-scope update over the owners for
// a product, standard or transport binding), and, for a binding to one
// component or system, that row's own update from rowActions, the scope
// every scoped write resolves. One set of helpers serves every rule kind.

// bindGate's binding gate, by point.
type bindGate func(ctx context.Context, point string) error

// narrowResource is the owner a point scopes a write to: a component or a
// system binding writes under the caller's update scope on that row; every
// other point (product, standard, transport) is held whole by its gate.
func narrowResource(point string) string {
	switch point {
	case "component", "system":
		return point
	}
	return ""
}

// bindingActionsFor is what the caller may do to each binding: update (its
// overrides), and delete unless it ships with the platform.
func (a *authenticator) bindingActionsFor(ctx context.Context, gw storage.Gateway, gate bindGate, points, ids []string, official []bool) ([][]string, error) {
	out := make([][]string, len(points))
	ok := make([]bool, len(points))
	narrow := map[string][]string{}
	for i, pt := range points {
		if gate(ctx, pt) != nil {
			continue
		}
		if r := narrowResource(pt); r != "" {
			narrow[r] = append(narrow[r], ids[i])
			continue
		}
		ok[i] = true
	}
	for r, batch := range narrow {
		acts, err := a.rowActions(ctx, gw, r, batch)
		if err != nil {
			return nil, err
		}
		for i, pt := range points {
			if narrowResource(pt) == r && gate(ctx, pt) == nil && slices.Contains(acts[ids[i]], "update") {
				ok[i] = true
			}
		}
	}
	for i := range points {
		out[i] = []string{}
		if ok[i] {
			out[i] = append(out[i], "update")
			if !official[i] {
				out[i] = append(out[i], "delete")
			}
		}
	}
	return out, nil
}

// bindPointsFor is the points of a rule kind the caller may bind at by the
// gate alone. A narrow point is listed when the caller may bind some row of
// it; which rows, each row's own actions say (a component's or system's
// "update", the same scope a bind there takes).
func (a *authenticator) bindPointsFor(ctx context.Context, gate bindGate, points ...string) []string {
	out := []string{}
	for _, pt := range points {
		if gate(ctx, pt) == nil {
			out = append(out, pt)
		}
	}
	return out
}

// entityActions is what the caller may do to rules at one entity's point:
// bind, the right to make, override and remove a binding there (a shipped
// binding is still never removed; its here_binding_official says so). id is
// the entity's uuid, read only for a narrow point's scope.
func (a *authenticator) entityActions(ctx context.Context, gw storage.Gateway, gate bindGate, point, id string) ([]string, error) {
	if gate(ctx, point) != nil {
		return []string{}, nil
	}
	if r := narrowResource(point); r != "" {
		acts, err := a.rowActions(ctx, gw, r, []string{id})
		if err != nil {
			return nil, err
		}
		if !slices.Contains(acts[id], "update") {
			return []string{}, nil
		}
	}
	return []string{"bind"}, nil
}

// ownerID resolves a component or system the caller may read, by name, uuid
// or address, to its uuid: the row an entity's actions are asked of.
func (a *authenticator) ownerID(ctx context.Context, gw storage.Gateway, resource, ref string) (string, error) {
	if resource == "system" {
		s, err := gw.GetSystem(ctx, ref, a.scopeFor(ctx, "system", "read"))
		if err != nil {
			return "", err
		}
		return s.ID, nil
	}
	c, err := gw.GetComponent(ctx, ref, a.scopeFor(ctx, "component", "read"))
	if err != nil {
		return "", err
	}
	return c.ID, nil
}
