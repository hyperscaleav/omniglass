package api

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The placement surface (#3514): which outpost collects the endpoints under an
// owner, set once on the platform, a location or a component and used by every
// endpoint below unless its own pin says otherwise. A binding is one per owner,
// so each owner has one route that sets it (PUT) and one that removes it
// (DELETE). Writing one takes the owner's own update permission, scoped to that
// owner (location:update, component:update), and platform:update for the
// platform. There is no system binding.

// placementBody is an effective placement: who collects, and where that answer
// came from.
type placementBody struct {
	Outpost     *string `json:"outpost,omitempty" doc:"The outpost that collects, by name. Absent when the server collects"`
	OutpostID   *string `json:"outpost_id,omitempty" doc:"The collecting outpost's id; the stable form of outpost"`
	Source      string  `json:"source" enum:"pin,driver,component,location,platform,default" doc:"Where the answer came from: pin (the endpoint's own pin), driver (the endpoint's driver says the server collects), component or location (a binding on that owner), platform (the platform binding), or default (nothing is bound, so the server collects)"`
	SourceID    *string `json:"source_id,omitempty" doc:"The id of the component or location the binding sits on, or of the driver for source driver; absent for a pin, the platform and the default, and where the caller may not read that owner (the placement still applies)"`
	SourceName  string  `json:"source_name,omitempty" doc:"The name of the component, location or driver the answer sits on; absent where source_id is"`
	SourceLabel string  `json:"source_label,omitempty" doc:"The label of that component, location or driver, falling back to its name, for a console to show; absent where source_id is"`
}

func toPlacementBody(p *storage.Placement) *placementBody {
	if p == nil {
		return nil
	}
	return &placementBody{Outpost: p.Outpost, OutpostID: p.OutpostID, Source: p.SourceKind, SourceID: p.SourceID, SourceName: p.SourceName, SourceLabel: p.SourceLabel}
}

// outpostChoice is which outposts the caller may name when a write takes one
// (ADR-4190): any with a fleet-wide outpost:read, else one that serves a
// location or a component they can open.
func (a *authenticator) outpostChoice(ctx context.Context) storage.OutpostChoice {
	return storage.OutpostChoice{Outposts: a.scopeFor(ctx, "outpost", "read"), Locations: a.scopeFor(ctx, "location", "read"),
		Components: a.scopeFor(ctx, "component", "read")}
}

// placementRelated is the owners a placement names, for the read check that
// hides one the caller may not open.
func placementRelated(ps ...*placementBody) []relatedRef {
	out := make([]relatedRef, 0, len(ps))
	for _, p := range ps {
		if p != nil && isTreeTier(p.Source) {
			out = append(out, relatedRef{p.Source, p.SourceID})
		}
	}
	return out
}

// scrubPlacements clears the source of each placement whose owner the caller
// may not open: the placement itself stays, since it is the configuration of a
// row the caller reads, and which owner it came from is that owner's.
func (a *authenticator) scrubPlacements(ctx context.Context, gw storage.Gateway, ps ...*placementBody) error {
	rel, err := a.relatedReadsFor(ctx, gw, placementRelated(ps...))
	if err != nil {
		return err
	}
	for _, p := range ps {
		if p != nil {
			rel.keepOwner(p.Source, &p.SourceID, &p.SourceName, &p.SourceLabel)
		}
	}
	return nil
}

// outpostBindingBody is a stored binding.
type outpostBindingBody struct {
	ID        string  `json:"id"`
	OwnerKind string  `json:"owner_kind" enum:"platform,location,component" doc:"Which tier owns the binding. There is no system tier"`
	OwnerID   *string `json:"owner_id,omitempty" doc:"The owning location's or component's id, the canonical handle; absent for the platform"`
	OwnerName string  `json:"owner_name,omitempty" doc:"The owning location's or component's name; absent for the platform"`
	Outpost   *string `json:"outpost,omitempty" doc:"The outpost that collects under this owner, by name. Absent when the binding says the server collects"`
	OutpostID *string `json:"outpost_id,omitempty" doc:"The outpost's id; the stable form of outpost"`
}

func toOutpostBindingBody(b *storage.OutpostBinding) outpostBindingBody {
	return outpostBindingBody{ID: b.ID, OwnerKind: b.OwnerKind, OwnerID: b.OwnerID, OwnerName: b.OwnerName, Outpost: b.Outpost, OutpostID: b.OutpostID}
}

type outpostBindingOutput struct {
	Body outpostBindingBody
}

type listOutpostBindingsOutput struct {
	Body struct {
		Bindings []outpostBindingBody `json:"bindings"`
	}
}

// setOutpostBindingBody says who collects: an outpost by name, or the server.
// Exactly one is given, as an endpoint pins to the server with its own flag
// rather than a null outpost. The stored row keeps outpost_id empty for the
// server, which is an answer that beats a binding above it. The field is not
// called "server": the CLI already takes a global --server for the server's
// address.
type setOutpostBindingBody struct {
	Outpost        *string `json:"outpost,omitempty" doc:"The outpost that collects every unpinned endpoint under this owner, by name. Give this or server_collects, not both. Without a fleet-wide outpost:read it must be one that already serves a location or component you can read"`
	ServerCollects bool    `json:"server_collects,omitempty" doc:"true makes the server collect under this owner, whatever is bound above. Give this or outpost, not both"`
}

// outpost reads the body into the gateway's form: nil is the server. A body
// with neither field, both, or server_collects false with no outpost is a 422.
func (b setOutpostBindingBody) outpost() (*string, error) {
	switch {
	case b.Outpost != nil && b.ServerCollects:
		return nil, huma.Error422UnprocessableEntity("give outpost or server_collects, not both")
	case b.Outpost == nil && !b.ServerCollects:
		return nil, huma.Error422UnprocessableEntity("give outpost (by name) or server_collects true")
	}
	return b.Outpost, nil
}

type setLocationBindingInput struct {
	Name string `path:"name" doc:"The location's name, or a dotted address (e.g. boi.17c.415a)"`
	Body setOutpostBindingBody
}

type setComponentBindingInput struct {
	Name string `path:"name" doc:"The component's name, or a dotted address (e.g. boi.17c.415a.$comp.display-1)"`
	Body setOutpostBindingBody
}

type setPlatformBindingInput struct {
	Body setOutpostBindingBody
}

// placementCandidateBody is one binding that reaches a component.
type placementCandidateBody struct {
	ID         string  `json:"id"`
	OwnerKind  string  `json:"owner_kind" enum:"platform,location,component"`
	OwnerID    *string `json:"owner_id,omitempty" doc:"The owner's id; absent for the platform, and for an owner the caller may not read (the placement still cascades)"`
	OwnerName  string  `json:"owner_name,omitempty" doc:"The owner's name; absent where owner_id is"`
	OwnerLabel string  `json:"owner_label,omitempty" doc:"The owner's label, falling back to its name; absent where owner_id is"`
	Band       int     `json:"band" doc:"Cascade tier: 0 platform, 1 location, 3 component. There is no system band (2)"`
	Depth      int     `json:"depth" doc:"Distance up the tier's tree from the component (0 nearest)"`
	Outpost    *string `json:"outpost,omitempty" doc:"The outpost this binding names; absent when it says the server collects"`
	OutpostID  *string `json:"outpost_id,omitempty"`
	Winner     bool    `json:"winner" doc:"True for the binding that wins; false for a shadowed one"`
}

type effectivePlacementInput struct {
	Name string `path:"name" doc:"The component's name, or a dotted address (e.g. boi.17c.415a.$comp.display-1)"`
}

type effectivePlacementOutput struct {
	Body struct {
		Placement  placementBody            `json:"placement" doc:"Who collects the component's unpinned endpoints, and where that came from. An endpoint's own pin beats it, and shows on the endpoint"`
		Candidates []placementCandidateBody `json:"candidates" doc:"Every binding that reaches the component, the winner first and the ones it shadows after"`
	}
}

func registerOutpostBindingRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.conditionalGated(a.gatedEither(huma.Operation{
		OperationID: "list-outpost-bindings",
		Method:      http.MethodGet,
		Path:        "/outpost-bindings",
		Summary:     "List placement bindings",
		Description: "Lists the placement bindings the caller may read: a location's inside the caller's location read scope, a component's inside its component read scope, and the platform's with platform:read. Each says which outpost collects the unpinned endpoints under its owner (none: the server). Gated by location:read or component:read.",
	}, []string{"location", "read"}, []string{"component", "read"}), "platform", "read"), func(ctx context.Context, _ *struct{}) (*listOutpostBindingsOutput, error) {
		bs, err := gw.ListOutpostBindings(ctx, a.scopeFor(ctx, "location", "read"), a.scopeFor(ctx, "component", "read"), a.canPlatform(ctx, "read"))
		if err != nil {
			return nil, mapOutpostBindingErr(err)
		}
		out := &listOutpostBindingsOutput{}
		out.Body.Bindings = make([]outpostBindingBody, 0, len(bs))
		for i := range bs {
			out.Body.Bindings = append(out.Body.Bindings, toOutpostBindingBody(&bs[i]))
		}
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "set-location-outpost-binding",
		Method:      http.MethodPut,
		Path:        "/locations/{name}/outpost-binding",
		Summary:     "Set a location's outpost",
		Description: "Sets the outpost that collects every unpinned endpoint on the components placed at this location and below it, unless a deeper location or a component binds another. One binding per location: this creates it or changes it. server_collects true makes the server collect there. An endpoint's own pin beats it. The collectors whose endpoints moved are told at once. An outpost the caller may not choose answers as one that does not exist, a 422: without a fleet-wide outpost:read, choose one that already serves a location or component you can read. Gated by location:update; the read and update scopes drive the 404 versus 403 split.",
	}, "location", "update"), func(ctx context.Context, in *setLocationBindingInput) (*outpostBindingOutput, error) {
		outpost, err := in.Body.outpost()
		if err != nil {
			return nil, err
		}
		b, err := gw.SetOutpostBinding(ctx, actorID(ctx), "location", in.Name, outpost, a.outpostChoice(ctx),
			a.scopeFor(ctx, "location", "read"), a.scopeFor(ctx, "location", "update"), false, a.secretBind(ctx))
		if err != nil {
			return nil, mapOutpostBindingErr(err)
		}
		return &outpostBindingOutput{Body: toOutpostBindingBody(b)}, nil
	})

	huma.Register(api, a.gated(removes(removalHard, huma.Operation{
		OperationID:   "delete-location-outpost-binding",
		Method:        http.MethodDelete,
		Path:          "/locations/{name}/outpost-binding",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Remove a location's outpost",
		Description:   "Removes the location's placement binding, so the endpoints below it use what resolves above. A location with no binding is a 404. Gated by location:update; the read and update scopes drive the 404 versus 403 split.",
	}), "location", "update"), func(ctx context.Context, in *locationPathInput) (*struct{}, error) {
		if err := gw.DeleteOutpostBinding(ctx, actorID(ctx), "location", in.Name,
			a.scopeFor(ctx, "location", "read"), a.scopeFor(ctx, "location", "update"), false, a.secretBind(ctx)); err != nil {
			return nil, mapOutpostBindingErr(err)
		}
		return nil, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "set-component-outpost-binding",
		Method:      http.MethodPut,
		Path:        "/components/{name}/outpost-binding",
		Summary:     "Set a component's outpost",
		Description: "Sets the outpost that collects every unpinned endpoint on this component and on the components below it in the component tree, ahead of any location or platform binding. One binding per component: this creates it or changes it. server_collects true makes the server collect there. An endpoint's own pin beats it. The collectors whose endpoints moved are told at once. An outpost the caller may not choose answers as one that does not exist, a 422: without a fleet-wide outpost:read, choose one that already serves a location or component you can read. Gated by component:update; the read and update scopes drive the 404 versus 403 split.",
	}, "component", "update"), func(ctx context.Context, in *setComponentBindingInput) (*outpostBindingOutput, error) {
		outpost, err := in.Body.outpost()
		if err != nil {
			return nil, err
		}
		b, err := gw.SetOutpostBinding(ctx, actorID(ctx), "component", in.Name, outpost, a.outpostChoice(ctx),
			a.scopeFor(ctx, "component", "read"), a.scopeFor(ctx, "component", "update"), false, a.secretBind(ctx))
		if err != nil {
			return nil, mapOutpostBindingErr(err)
		}
		return &outpostBindingOutput{Body: toOutpostBindingBody(b)}, nil
	})

	huma.Register(api, a.gated(removes(removalHard, huma.Operation{
		OperationID:   "delete-component-outpost-binding",
		Method:        http.MethodDelete,
		Path:          "/components/{name}/outpost-binding",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Remove a component's outpost",
		Description:   "Removes the component's placement binding, so its endpoints use what resolves above. A component with no binding is a 404. Gated by component:update; the read and update scopes drive the 404 versus 403 split.",
	}), "component", "update"), func(ctx context.Context, in *componentPathInput) (*struct{}, error) {
		if err := gw.DeleteOutpostBinding(ctx, actorID(ctx), "component", in.Name,
			a.scopeFor(ctx, "component", "read"), a.scopeFor(ctx, "component", "update"), false, a.secretBind(ctx)); err != nil {
			return nil, mapOutpostBindingErr(err)
		}
		return nil, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "set-platform-outpost-binding",
		Method:      http.MethodPut,
		Path:        "/platform/outpost-binding",
		Summary:     "Set the platform's outpost",
		Description: "Sets the outpost that collects every unpinned endpoint no location or component binds: the floor of placement. One binding for the platform: this creates it or changes it. server_collects true makes the server collect, which is also what an install with no binding does. An outpost the caller may not choose answers as one that does not exist, a 422: without a fleet-wide outpost:read, choose one that already serves a location or component you can read. Gated by platform:update, the install-wide authority; a fleet-wide scope does not stand in for it.",
	}, "platform", "update"), func(ctx context.Context, in *setPlatformBindingInput) (*outpostBindingOutput, error) {
		outpost, err := in.Body.outpost()
		if err != nil {
			return nil, err
		}
		b, err := gw.SetOutpostBinding(ctx, actorID(ctx), "platform", "", outpost, a.outpostChoice(ctx), scope.Set{}, scope.Set{}, a.canPlatform(ctx, "update"), a.secretBind(ctx))
		if err != nil {
			return nil, mapOutpostBindingErr(err)
		}
		return &outpostBindingOutput{Body: toOutpostBindingBody(b)}, nil
	})

	huma.Register(api, a.gated(removes(removalHard, huma.Operation{
		OperationID:   "delete-platform-outpost-binding",
		Method:        http.MethodDelete,
		Path:          "/platform/outpost-binding",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Remove the platform's outpost",
		Description:   "Removes the platform's placement binding, so endpoints no location or component binds go back to the server. An install with no platform binding is a 404. Gated by platform:update.",
	}), "platform", "update"), func(ctx context.Context, _ *struct{}) (*struct{}, error) {
		if err := gw.DeleteOutpostBinding(ctx, actorID(ctx), "platform", "", scope.Set{}, scope.Set{}, a.canPlatform(ctx, "update"), a.secretBind(ctx)); err != nil {
			return nil, mapOutpostBindingErr(err)
		}
		return nil, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "effective-placement",
		Method:      http.MethodGet,
		Path:        "/components/{name}/effective-placement",
		Summary:     "Effective placement for a component",
		Description: "Resolves which outpost collects the unpinned endpoints of a component down the cascade (platform, then the location tree, then the component tree; deepest wins, and there is no system band): the winner, and every binding it shadows, so the surface can teach the override. With none, the server collects, by default. An endpoint's own pin beats this and shows on the endpoint. An owner the caller may not read is left unnamed; its placement still applies. Gated by component:read; the component must be in the caller's component read scope.",
	}, "component", "read"), func(ctx context.Context, in *effectivePlacementInput) (*effectivePlacementOutput, error) {
		comp, err := gw.GetComponent(ctx, in.Name, a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, mapComponentErr(err)
		}
		rp, err := gw.ResolvePlacement(ctx, comp.ID, a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, mapOutpostBindingErr(err)
		}
		return a.effectivePlacementReply(ctx, gw, rp)
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "effective-location-placement",
		Method:      http.MethodGet,
		Path:        "/locations/{name}/effective-placement",
		Summary:     "Effective placement for a location",
		Description: "Resolves which outpost collects the unpinned endpoints of the components placed at a location, down the same cascade routing uses: the nearest location binding at or above it, else the platform binding, else the server by default. The winner, and every binding it shadows. A component binding on a component there is the component's own and shows on its read; an endpoint's own pin beats all of it. An owner the caller may not read is left unnamed; its placement still applies. Gated by location:read; the location must be in the caller's location read scope.",
	}, "location", "read"), func(ctx context.Context, in *locationPathInput) (*effectivePlacementOutput, error) {
		loc, err := gw.GetLocation(ctx, in.Name, a.scopeFor(ctx, "location", "read"))
		if err != nil {
			return nil, mapLocationErr(err)
		}
		rp, err := gw.ResolveLocationPlacement(ctx, loc.ID, a.scopeFor(ctx, "location", "read"))
		if err != nil {
			return nil, mapLocationErr(err)
		}
		return a.effectivePlacementReply(ctx, gw, rp)
	})
}

// mapOutpostBindingErr translates the placement sentinels into HTTP status. The
// owner's own tier answers its not-found and forbidden.
func mapOutpostBindingErr(err error) error {
	switch {
	case errors.Is(err, storage.ErrOutpostBindingNotFound):
		return huma.Error404NotFound("no placement binding here")
	case errors.Is(err, storage.ErrSecretForbidden):
		return huma.Error403Forbidden(strings.TrimPrefix(err.Error(), "storage: "))
	case errors.Is(err, storage.ErrSimAddressTaken):
		return simAddressTakenByMove(err)
	case errors.Is(err, storage.ErrOutpostBindingForbidden):
		return huma.Error403Forbidden("writing at the platform tier requires platform:update")
	case errors.Is(err, storage.ErrOutpostNotFound):
		return huma.Error422UnprocessableEntity("outpost not found")
	case errors.Is(err, storage.ErrLocationNotFound), errors.Is(err, storage.ErrLocationForbidden):
		return mapLocationErr(err)
	case errors.Is(err, storage.ErrComponentNotFound), errors.Is(err, storage.ErrComponentForbidden):
		return mapComponentErr(err)
	}
	if refErr, ok := mapRefErr(err); ok {
		return refErr
	}
	return huma.Error500InternalServerError("placement operation failed")
}

// effectivePlacementReply builds the reply of an effective-placement read,
// component or location, hiding the name of any owner the caller may not read
// (its placement still applies).
func (a *authenticator) effectivePlacementReply(ctx context.Context, gw storage.Gateway, rp *storage.ResolvedPlacement) (*effectivePlacementOutput, error) {
	out := &effectivePlacementOutput{}
	out.Body.Placement = *toPlacementBody(&rp.Placement)
	out.Body.Candidates = make([]placementCandidateBody, 0, len(rp.Candidates))
	kinds, ids := make([]string, len(rp.Candidates)), make([]*string, len(rp.Candidates))
	for i := range rp.Candidates {
		kinds[i], ids[i] = rp.Candidates[i].OwnerKind, rp.Candidates[i].OwnerID
	}
	rel, err := a.relatedReadsFor(ctx, gw, append(ownerRefs(kinds, ids), placementRelated(&out.Body.Placement)...))
	if err != nil {
		return nil, err
	}
	rel.keepOwner(out.Body.Placement.Source, &out.Body.Placement.SourceID, &out.Body.Placement.SourceName, &out.Body.Placement.SourceLabel)
	for i := range rp.Candidates {
		c := &rp.Candidates[i]
		b := placementCandidateBody{ID: c.BindingID, OwnerKind: c.OwnerKind, OwnerID: c.OwnerID, OwnerName: c.OwnerName, OwnerLabel: c.OwnerLabel,
			Band: c.Band, Depth: c.Depth, Outpost: c.Outpost, OutpostID: c.OutpostID, Winner: c.Winner}
		rel.keepOwner(b.OwnerKind, &b.OwnerID, &b.OwnerName, &b.OwnerLabel)
		out.Body.Candidates = append(out.Body.Candidates, b)
	}
	return out, nil
}

// simAddressTakenByMove is the 409 a placement write gets when it would put a
// driver endpoint on an outpost that already holds its simulated address. It
// names the address and not the holder: the holder is another component the
// caller may not read.
func simAddressTakenByMove(err error) error {
	var taken *storage.SimAddressTakenError
	if errors.As(err, &taken) {
		return huma.Error409Conflict(simAddressTakenDetail(taken.Address, ""))
	}
	return huma.Error409Conflict("simulated address not available")
}
