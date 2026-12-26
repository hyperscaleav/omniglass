package api

import (
	"context"

	"github.com/danielgtaylor/huma/v2"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// relatedRef is a row on a tree tier (location, system or component) that a
// response names beside the row it is about: a component's primary system,
// its location, its parent.
type relatedRef struct {
	tier string
	id   *string
}

// relatedReads is what a response may name of the rows related to the ones it
// serves: for each tier, the related ids the caller's own <tier>:read admits.
// A component or a system gives the name and label of each row its fields point
// at, and the id only when its reader could open that row (ADR-3869). Any other
// response names a related row only when its reader could open it (#3040),
// whatever grant shape admitted the row the response is about. Counts beside
// the names (a component's system_count) stay the row's own.
type relatedReads map[string]map[string]bool

// relatedReadsFor resolves which of refs the caller may open, one batched
// scope check per tier through the Storage Gateway (InScopeIDs), each against
// the caller's read scope for that tier.
func (a *authenticator) relatedReadsFor(ctx context.Context, gw storage.Gateway, refs []relatedRef) (relatedReads, error) {
	byTier := map[string][]string{}
	for _, r := range refs {
		if r.id != nil && *r.id != "" {
			byTier[r.tier] = append(byTier[r.tier], *r.id)
		}
	}
	out := relatedReads{}
	for tier, ids := range byTier {
		in, err := gw.InScopeIDs(ctx, tier, ids, a.scopeFor(ctx, tier, "read"))
		if err != nil {
			// The uniform 500 of a storage fault, mapped once here for every
			// path that shares this check, so no gateway text reaches the caller.
			return nil, huma.Error500InternalServerError("read related rows")
		}
		out[tier] = in
	}
	return out, nil
}

// minted admits the rows a batch create just made on tier: a row an earlier
// request created is one the caller named itself, and under validate_only it
// does not exist for the gateway to check.
func (r relatedReads) minted(tier string, ids map[string]bool) relatedReads {
	if r[tier] == nil {
		r[tier] = map[string]bool{}
	}
	for id := range ids {
		r[tier][id] = true
	}
	return r
}

// admits reports whether the caller may open the related row id on tier.
func (r relatedReads) admits(tier string, id *string) bool {
	return id != nil && r[tier][*id]
}

// keep clears a related row's id and name unless the caller may open it.
func (r relatedReads) keep(tier string, id, name **string) {
	if !r.admits(tier, *id) {
		*id, *name = nil, nil
	}
}

// isTreeTier reports whether an owner kind is a fleet tree tier, the only
// kinds a read scope decides; the platform and an outpost are not.
func isTreeTier(kind string) bool {
	return kind == "location" || kind == "system" || kind == "component"
}

// keepOwner clears a cascade band's owner (its id and name) unless the caller
// may open it. The band's value stays: what cascades onto a component the
// caller reads is that component's configuration (ADR-0093); which row it
// cascades from is that row's.
func (r relatedReads) keepOwner(kind string, id **string, name *string, label ...*string) {
	if isTreeTier(kind) && !r.admits(kind, *id) {
		*id, *name = nil, ""
		for _, l := range label {
			*l = ""
		}
	}
}

// ownerRefs is the relatedRef of each tree-tier owner among kinds and ids,
// index for index.
func ownerRefs(kinds []string, ids []*string) []relatedRef {
	out := make([]relatedRef, 0, len(kinds))
	for i, k := range kinds {
		if isTreeTier(k) {
			out = append(out, relatedRef{k, ids[i]})
		}
	}
	return out
}

func componentRelated(cs ...*storage.Component) []relatedRef {
	out := make([]relatedRef, 0, 3*len(cs))
	for _, c := range cs {
		out = append(out, relatedRef{"system", c.PrimarySystemID}, relatedRef{"location", c.LocationID}, relatedRef{"component", c.ParentID})
	}
	return out
}

func systemRelated(ss ...*storage.System) []relatedRef {
	out := make([]relatedRef, 0, 2*len(ss))
	for _, s := range ss {
		out = append(out, relatedRef{"location", s.LocationID}, relatedRef{"system", s.ParentID})
	}
	return out
}

func locationRelated(ls ...*storage.Location) []relatedRef {
	out := make([]relatedRef, 0, len(ls))
	for _, l := range ls {
		out = append(out, relatedRef{"location", l.ParentID})
	}
	return out
}

// componentBody is a component's wire form: its primary system, its location and
// its parent by name and label, each with its id where its reader may open it.
func (r relatedReads) componentBody(c *storage.Component) componentBody {
	b := toComponentBody(c)
	r.openOnly("system", &b.SystemID)
	b.LocationWithheld = b.LocationID != nil && !r.admits("location", b.LocationID)
	r.openOnly("location", &b.LocationID)
	r.openOnly("component", &b.ParentID)
	return b
}

// systemBody is a system's wire form: its location and its parent by name and
// label, each with its id where its reader may open it.
func (r relatedReads) systemBody(s *storage.System) systemBody {
	b := toSystemBody(s)
	r.openOnly("location", &b.LocationID)
	r.openOnly("system", &b.ParentID)
	return b
}

// locationBody is a location's wire form naming only the parent its reader
// may open.
func (r relatedReads) locationBody(l *storage.Location) locationBody {
	b := toLocationBody(l)
	r.keep("location", &b.ParentID, &b.Parent)
	return b
}

// componentOut, systemOut and locationOut are the single-row responses every
// component, system and location route returns, related rows narrowed to the
// caller's reads.
func (a *authenticator) componentOut(ctx context.Context, gw storage.Gateway, c *storage.Component) (*componentOutput, error) {
	r, err := a.relatedReadsFor(ctx, gw, componentRelated(c))
	if err != nil {
		return nil, err
	}
	bodies := []componentBody{r.componentBody(c)}
	if err := a.placeComponents(ctx, gw, []*storage.Component{c}, bodies); err != nil {
		return nil, err
	}
	return &componentOutput{Body: bodies[0]}, nil
}

// placeComponents fills in where each component is when its own location fields do
// not say: its location is one the caller may not read, or it has none and is
// where the nearest component above it with one is. bodies is cs, index for index.
// Two walks however many rows.
func (a *authenticator) placeComponents(ctx context.Context, gw storage.Gateway, cs []*storage.Component, bodies []componentBody) error {
	var unplaced []string
	for _, c := range cs {
		if c.LocationID == nil && c.ParentID != nil {
			unplaced = append(unplaced, c.ID)
		}
	}
	inherited := map[string]string{}
	if len(unplaced) > 0 {
		var err error
		if inherited, err = gw.InheritedLocations(ctx, unplaced); err != nil {
			return huma.Error500InternalServerError("read where a component is")
		}
	}
	at := make([]string, len(cs))
	var ids []string
	for i, c := range cs {
		if bodies[i].LocationWithheld {
			at[i] = *c.LocationID
		} else {
			at[i], bodies[i].LocationInherited = inherited[c.ID]
		}
		if at[i] != "" {
			ids = append(ids, at[i])
		}
	}
	above, err := a.locationsAbove(ctx, gw, ids)
	if err != nil {
		return err
	}
	for i := range bodies {
		bodies[i].Above = above[at[i]]
	}
	return nil
}

// locationsAbove is every location above and including each of ids, for the rows
// of an answer that sit there: outermost first, one the caller may not read
// (location:read) by name and label alone. One walk however many rows, so an
// answer calls it once.
func (a *authenticator) locationsAbove(ctx context.Context, gw storage.Gateway, ids []string) (map[string][]fleetAboveBody, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	paths, err := gw.LocationPaths(ctx, ids, a.scopeFor(ctx, "location", "read"))
	if err != nil {
		return nil, huma.Error500InternalServerError("read the locations above")
	}
	out := make(map[string][]fleetAboveBody, len(paths))
	for id, run := range paths {
		out[id] = toFleetAbove(run)
	}
	return out, nil
}

// mayOpen reports whether the last location of a run, the one the row sits at,
// is one the caller may read: it alone then carries an id.
func mayOpen(above []fleetAboveBody) bool {
	return len(above) > 0 && above[len(above)-1].ID != ""
}

func (a *authenticator) systemOut(ctx context.Context, gw storage.Gateway, s *storage.System) (*systemOutput, error) {
	r, err := a.relatedReadsFor(ctx, gw, systemRelated(s))
	if err != nil {
		return nil, err
	}
	return &systemOutput{Body: r.systemBody(s)}, nil
}

func (a *authenticator) locationOut(ctx context.Context, gw storage.Gateway, l *storage.Location) (*locationOutput, error) {
	r, err := a.relatedReadsFor(ctx, gw, locationRelated(l))
	if err != nil {
		return nil, err
	}
	return &locationOutput{Body: r.locationBody(l)}, nil
}
