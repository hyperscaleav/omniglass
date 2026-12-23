package storage

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/scope"
)

// What making a link takes (#3889). A link lets a service write about a
// component, and lets people send commands to the component through the service.
// So whoever makes one holds edit and command rights on both ends. This file is
// the one check: making a manages or a schedules relationship by hand, and
// approving or rejecting any kind of proposal, all go through holdToLink, and the
// list of what waits says what it would answer (missingLinkRights).

// The two ends of a relationship, as the API names them.
const (
	endUpstream   = "upstream"
	endDownstream = "downstream"
)

// The permissions a link takes.
const (
	permComponentUpdate = "component:update"
	permCommandIssue    = "command:issue"
	permSystemUpdate    = "system:update"
)

// LinkRight is one permission a link takes on one of its ends.
type LinkRight struct {
	End        string // upstream or downstream
	Permission string // component:update, command:issue or system:update
}

// MissingRight is a permission a caller lacks for a link, and the component or
// system it lacks it on, one the caller may read.
type MissingRight struct {
	LinkRight
	On MatchedThing
}

// LinkRightsError refuses a link to a caller who lacks some of its rights, and
// says each one, on the ends the caller may read.
type LinkRightsError struct{ Missing []MissingRight }

func (e *LinkRightsError) Error() string {
	parts := make([]string, len(e.Missing))
	for i, m := range e.Missing {
		parts[i] = fmt.Sprintf("%s on the %s %s %s", m.Permission, m.End, m.On.Kind, m.On.Name)
	}
	return "storage: a link needs " + strings.Join(parts, ", ")
}

// linkRights is what a link to a thing of this kind takes. A system takes no
// commands itself, so a link to one takes update on both ends.
func linkRights(downKind string) []LinkRight {
	if downKind == relationship.KindSystem {
		return []LinkRight{{endUpstream, permComponentUpdate}, {endDownstream, permSystemUpdate}}
	}
	return []LinkRight{{endUpstream, permComponentUpdate}, {endUpstream, permCommandIssue},
		{endDownstream, permComponentUpdate}, {endDownstream, permCommandIssue}}
}

// linkEnds is a link someone would make: a service, and the component or system
// it leads to.
type linkEnds struct{ upID, downKind, downID string }

func (l linkEnds) id(end string) string {
	if end == endUpstream {
		return l.upID
	}
	return l.downID
}

// linkRightSet is the caller's scope for a permission a link takes, and the
// table it is checked against.
func (sc RelationshipScopes) linkRightSet(permission string) (scopeTable, scope.Set) {
	switch permission {
	case permCommandIssue:
		return componentTable, sc.ComponentCommand
	case permSystemUpdate:
		return systemTable, sc.SystemUpdate
	default:
		return componentTable, sc.ComponentUpdate
	}
}

// missingLinkRights is the rights the caller lacks for each link, in the order
// asked, empty for one it may make. It reads each permission once for every
// link, not once for each.
func missingLinkRights(ctx context.Context, q querier, links []linkEnds, sc RelationshipScopes) ([][]LinkRight, error) {
	asked := map[string][]string{}
	for _, l := range links {
		for _, r := range linkRights(l.downKind) {
			asked[r.Permission] = append(asked[r.Permission], l.id(r.End))
		}
	}
	held := map[string]map[string]bool{}
	for permission, ids := range asked {
		tbl, set := sc.linkRightSet(permission)
		if err := checkScopeWiring(set, string(tbl)); err != nil {
			return nil, err
		}
		slices.Sort(ids)
		may, err := inScopeTreeMany(ctx, q, tbl, slices.Compact(ids), set)
		if err != nil {
			return nil, err
		}
		held[permission] = may
	}
	out := make([][]LinkRight, len(links))
	for i, l := range links {
		for _, r := range linkRights(l.downKind) {
			if !held[r.Permission][l.id(r.End)] {
				out[i] = append(out[i], r)
			}
		}
	}
	return out, nil
}

// holdToLink holds a caller to every right a link takes, for one at least of the
// links given: the one to make, or each a proposal offers when it is rejected. It
// otherwise refuses with the rights the caller lacks (LinkRightsError). One it
// lacks on a thing it may not read is left out, and an end it may not read, with
// nothing else to say, is not found.
func holdToLink(ctx context.Context, q querier, links []linkEnds, sc RelationshipScopes) error {
	missing, err := missingLinkRights(ctx, q, links, sc)
	if err != nil {
		return err
	}
	kind, downs := links[0].downKind, make([]string, len(links))
	for i, l := range links {
		downs[i] = l.downID
	}
	readable, err := inScopeTreeMany(ctx, q, relationshipEndTable(kind), downs, sc.read(kind))
	if err != nil {
		return err
	}
	for i, l := range links {
		if readable[l.downID] && len(missing[i]) == 0 {
			return nil
		}
	}
	things, err := approvalThings(ctx, q, append(downs, links[0].upID), sc)
	if err != nil {
		return err
	}
	var lacks []MissingRight
	for i, l := range links {
		for _, m := range nameMissing(l, missing[i], things) {
			if !slices.Contains(lacks, m) {
				lacks = append(lacks, m)
			}
		}
	}
	if len(lacks) > 0 {
		return &LinkRightsError{Missing: lacks}
	}
	return &RelationshipEndError{End: endDownstream, Kind: kind, Err: relationshipEndNotFound(kind)}
}

// nameMissing says which thing each missing right is on, among those the caller
// may read.
func nameMissing(l linkEnds, missing []LinkRight, things map[string]approvalThing) []MissingRight {
	var out []MissingRight
	for _, r := range missing {
		if t, ok := things[l.id(r.End)]; ok {
			out = append(out, MissingRight{r, t.MatchedThing})
		}
	}
	return out
}
