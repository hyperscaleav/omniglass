package api

import (
	"context"

	"github.com/danielgtaylor/huma/v2"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// NameRef is the name-only reference (ADR-3869): how a read names a row its
// reader may not open, which is by its name and its label and nothing else.
// Whoever can read a component or a system is told the name of everything its
// fields point at (its systems, its location, its parent) and of everything
// that touched it (what caused its alarm, what reported its values, what sent
// its command). With no id there is nothing to open, so a client draws the name
// as plain text.
//
// On the wire it is spelled one of two ways. Where the field is an object of its
// own (managed_by, scheduled_by) it is {name, label}. Where the field was a name
// already (location, system, root_alarm.component) it is that field and its
// label beside it (location and location_label), and the id field is absent. A
// row the reader may open has the same two words and its id.
// TestNoReadNamesARowItsReaderCannotOpen knows a reference by this shape.
type NameRef struct {
	Name  string `json:"name" doc:"Its current name"`
	Label string `json:"label,omitempty" doc:"What an operator reads for it; absent when it has no label, and the name stands in"`
}

// Where a list carries ids, health or a bare name for the rows its reader can
// open (a slot's occupants, a system's loose members, what is plugged into a
// port), the ones they cannot open are a list of their own beside it, of
// NameRef alone (ADR-4472).
func nameRefs(in []storage.NameOnly) []NameRef {
	var out []NameRef
	for _, n := range in {
		out = append(out, NameRef{Name: n.Name, Label: n.Label})
	}
	return out
}

// upstream is r as a component something came through, with nothing to open.
func (r NameRef) upstream() upstreamComponentBody { return upstreamComponentBody{NameRef: r} }

// root is r as the component of an alarm's cause, with nothing to open.
func (r NameRef) root() *alarmRootBody {
	return &alarmRootBody{Component: r.Name, ComponentLabel: r.Label}
}

// via is r as the component that sent a command, with nothing to open. The
// relationship type says how r manages the component the command is for.
func (r NameRef) via(relationshipType string) *commandVia {
	return &commandVia{RelationshipType: relationshipType, Component: r.Name, ComponentLabel: r.Label, Hidden: true}
}

// openOnly clears a related row's id unless the caller may open it, so its name
// and label are left as a name-only reference.
func (r relatedReads) openOnly(tier string, id **string) {
	if !r.admits(tier, *id) {
		*id = nil
	}
}

// describeRoots fills in what each root alarm says (its message and its times),
// in one read. It is given roots already cut to what the caller may open: one
// they may not has no id, so its words are never read.
func describeRoots(ctx context.Context, gw storage.Gateway, roots []**alarmRootBody) error {
	seen := map[string]bool{}
	var ids []string
	for _, r := range roots {
		if *r != nil && (*r).ID != "" && !seen[(*r).ID] {
			seen[(*r).ID] = true
			ids = append(ids, (*r).ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	said, err := gw.RootAlarms(ctx, ids)
	if err != nil {
		// The uniform 500 of a storage fault, as relatedReadsFor answers one.
		return huma.Error500InternalServerError("read related rows")
	}
	for _, r := range roots {
		if *r == nil {
			continue
		}
		if a, ok := said[(*r).ID]; ok {
			raised := a.RaisedAt
			(*r).Message, (*r).RaisedAt, (*r).ClearedAt = a.Message, &raised, a.ClearedAt
		}
	}
	return nil
}
