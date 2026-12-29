package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/hyperscaleav/omniglass/internal/mcp/tooldef"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// tagBody is the wire shape of a key in the governed vocabulary.
type tagBody struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Label         string   `json:"label,omitempty" doc:"The friendly string an operator reads; absent when unset, and a surface with none renders the name verbatim"`
	AppliesTo     []string `json:"applies_to" doc:"Entity kinds this key may bind to; empty means universal"`
	Propagates    bool     `json:"propagates" doc:"Whether a bound value cascades to descendants"`
	AllowedValues []string `json:"allowed_values" doc:"The value enum a bound value must belong to; empty means free text"`
}

// tagBindingBody is the wire shape of one bound value.
type tagBindingBody struct {
	Key       string  `json:"key"`
	Value     string  `json:"value"`
	OwnerKind string  `json:"owner_kind"`
	OwnerID   *string `json:"owner_id,omitempty" doc:"The owning entity's id, the canonical handle; absent for a global owner"`
	OwnerName string  `json:"owner_name,omitempty"`
}

// resolvedTagBody is one entry in a component's effective-tags cascade: the tag,
// where in the chain its owner sits, and whether it is the winner or a shadowed
// candidate.
type resolvedTagBody struct {
	Key       string  `json:"key"`
	Value     string  `json:"value"`
	OwnerKind string  `json:"owner_kind"`
	OwnerID   *string `json:"owner_id,omitempty" doc:"The owning entity's id, the canonical handle; absent for a global owner, and for an owner the caller may not read (its tier's read scope): the value still cascades"`
	OwnerName string  `json:"owner_name,omitempty" doc:"The owning entity's name; absent where owner_id is"`
	Band      int     `json:"band" doc:"Cascade tier: 0 platform, 1 location, 2 system, 3 component"`
	Depth     int     `json:"depth" doc:"Distance up the tier's tree from the component (0 nearest)"`
	Winner    bool    `json:"winner" doc:"True for the resolved value; false for a shadowed candidate"`
}

func toTagBody(t *storage.Tag) tagBody {
	return tagBody{ID: t.ID, Name: t.Name, Label: t.Label, AppliesTo: t.AppliesTo, Propagates: t.Propagates, AllowedValues: t.AllowedValues}
}

func toTagBindingBody(b *storage.TagBinding) tagBindingBody {
	return tagBindingBody{
		Key: b.Key, Value: b.Value,
		OwnerKind: b.OwnerKind, OwnerName: b.OwnerName,
	}
}

type listTagsOutput struct {
	Body struct {
		Tags []tagBody `json:"tags"`
	}
}

type tagOutput struct {
	Body tagBody
}

type tagValuesOutput struct {
	Body struct {
		Values []string `json:"values"`
	}
}

type createTagInput struct {
	Body struct {
		Name          string   `json:"name" minLength:"1" maxLength:"100" pattern:"^[a-z0-9][a-z0-9-]*$" doc:"The normalized name (lowercase letters, digits, and hyphens), unique tenant-wide"`
		Label         string   `json:"label,omitempty" maxLength:"200" doc:"What an operator reads in lists and pickers (Cost Center); omit to fall back to the name"`
		AppliesTo     []string `json:"applies_to,omitempty" doc:"Entity kinds this key may bind to (component, system, location); omit for universal"`
		Propagates    *bool    `json:"propagates,omitempty" doc:"Whether bindings cascade to descendants; defaults true"`
		AllowedValues []string `json:"allowed_values,omitempty" doc:"The value enum a bound value must belong to; omit for free text"`
	}
}

type updateTagInput struct {
	Name string `path:"name" doc:"The tag key"`
	Body struct {
		Label         *string  `json:"label,omitempty" maxLength:"200" doc:"A new label; an empty string clears it, and the surface falls back to the name. Omit to leave it alone"`
		AppliesTo     []string `json:"applies_to,omitempty" doc:"Entity kinds this key may bind to; an empty list makes it universal; omit to leave unchanged"`
		Propagates    *bool    `json:"propagates,omitempty" doc:"Whether bindings cascade to descendants; omit to leave unchanged"`
		AllowedValues []string `json:"allowed_values,omitempty" doc:"The value enum a bound value must belong to; an empty list makes it free text; omit to leave unchanged"`
	}
}

type tagNameInput struct {
	Name string `path:"name" doc:"The tag key"`
}

type platformBindingInput struct {
	Name string `path:"name" doc:"The tag key"`
	Body struct {
		Value string `json:"value" minLength:"1" doc:"The bound value"`
	}
}

type tagBindingOutput struct {
	Body tagBindingBody
}

type entityTagsOutput struct {
	Body struct {
		Tags []tagBindingBody `json:"tags"`
	}
}

type effectiveTagsInput struct {
	Name   string `path:"name" doc:"The component's name, or a dotted address (e.g. boi.17c.415a.$comp.display-1)"`
	System string `query:"system" doc:"Resolve against this system, name or uuid (ADR-0062), which the component must be a member of and the caller must be able to read (system:read); one it cannot read resolves the empty band a missing one does. Omit to resolve against its primary membership, the default for a caller with no system in hand."`
}

type effectiveTagsOutput struct {
	Body struct {
		Tags []resolvedTagBody `json:"tags"`
	}
}

// registerTagRoutes wires the tag surface: the governed key vocabulary (minting
// gated by tag:create, an admin action), the per-entity value bindings (gated by
// the owner's own update permission), the platform binding (tag:update plus
// platform:update), and the per-component effective-tags cascade. Reading the
// vocabulary and an entity's tags rides the viewer floor.
func registerTagRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-tags",
		Method:      http.MethodGet,
		Path:        "/tags",
		Summary:     "List tag keys",
		Description: "Lists the governed key vocabulary. Rides the tag:read floor.",
	}, "tag", "read"), func(ctx context.Context, _ *struct{}) (*listTagsOutput, error) {
		tags, err := gw.ListTags(ctx)
		if err != nil {
			return nil, mapTagErr(err)
		}
		out := &listTagsOutput{}
		out.Body.Tags = make([]tagBody, 0, len(tags))
		for i := range tags {
			out.Body.Tags = append(out.Body.Tags, toTagBody(&tags[i]))
		}
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-tag-values",
		Method:      http.MethodGet,
		Path:        "/tags/{name}:values",
		Summary:     "List the distinct values bound for a key",
		Description: "Returns the distinct values already bound for a key across the fleet, for value autocomplete on a free-text key (an enum key carries its allowed set on the key itself). Rides the tag:read floor.",
	}, "tag", "read"), func(ctx context.Context, in *tagNameInput) (*tagValuesOutput, error) {
		vals, err := gw.DistinctTagValues(ctx, in.Name)
		if err != nil {
			return nil, mapTagErr(err)
		}
		out := &tagValuesOutput{}
		out.Body.Values = vals
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID:   "create-tag",
		Method:        http.MethodPost,
		Path:          "/tags",
		DefaultStatus: http.StatusCreated,
		Summary:       "Mint a tag key",
		Description:   "Adds a key to the governed vocabulary. The name is normalized (a lowercase identifier); the optional label is what an operator reads instead. Gated by tag:create (all-scope, an admin action).",
	}, "tag", "create"), func(ctx context.Context, in *createTagInput) (*tagOutput, error) {
		t, err := gw.CreateTag(ctx, actorID(ctx), storage.TagSpec{
			Name:          in.Body.Name,
			Label:         in.Body.Label,
			AppliesTo:     in.Body.AppliesTo,
			Propagates:    propagatesOr(in.Body.Propagates),
			AllowedValues: in.Body.AllowedValues,
		}, a.scopeFor(ctx, "tag", "create"))
		if err != nil {
			return nil, mapTagErr(err)
		}
		return &tagOutput{Body: toTagBody(t)}, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "update-tag",
		Method:      http.MethodPatch,
		Path:        "/tags/{name}",
		Summary:     "Update a tag key",
		Description: "Patches a key's label and governance fields; the name is fixed. The fields present in the body change and the rest are left alone; an empty list or string clears. Gated by tag:update (all-scope).",
	}, "tag", "update"), func(ctx context.Context, in *updateTagInput) (*tagOutput, error) {
		t, err := gw.UpdateTag(ctx, actorID(ctx), in.Name, storage.TagPatch{
			Label:         in.Body.Label,
			AppliesTo:     in.Body.AppliesTo,
			Propagates:    in.Body.Propagates,
			AllowedValues: in.Body.AllowedValues,
		}, a.scopeFor(ctx, "tag", "update"))
		if err != nil {
			return nil, mapTagErr(err)
		}
		return &tagOutput{Body: toTagBody(t)}, nil
	})

	huma.Register(api, a.gated(removes(removalHard, huma.Operation{
		OperationID:   "delete-tag",
		Method:        http.MethodDelete,
		Path:          "/tags/{name}",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Delete a tag key",
		Description:   "Removes a key from the vocabulary, cascading its bindings. Gated by tag:delete (all-scope).",
	}), "tag", "delete"), func(ctx context.Context, in *tagNameInput) (*struct{}, error) {
		if err := gw.DeleteTag(ctx, actorID(ctx), in.Name, a.scopeFor(ctx, "tag", "delete")); err != nil {
			return nil, mapTagErr(err)
		}
		return nil, nil
	})

	// Platform binding: an install-wide default value for a key at the cascade's
	// least-specific tier, gated by tag:update (there is no owning entity to defer
	// to) plus platform:update, since the write always lands at the tier. Modeled as
	// custom methods on the key so the generated CLI reads `tag setPlatform <key>` /
	// `tag clearPlatform`.
	huma.Register(api, a.platformGated(a.gated(huma.Operation{
		OperationID: "set-platform-tag",
		Method:      http.MethodPost,
		Path:        "/tags/{name}:setPlatform",
		Summary:     "Set a platform tag value",
		Description: "Binds an install-wide default value for a key at the platform tier. Gated by tag:update (all-scope) and platform:update.",
	}, "tag", "update"), "update"), func(ctx context.Context, in *platformBindingInput) (*tagBindingOutput, error) {
		if err := a.requirePlatform(ctx, "update"); err != nil {
			return nil, err
		}
		b, err := gw.SetTagBinding(ctx, actorID(ctx), in.Name, platformTier, nil, in.Body.Value,
			a.scopeFor(ctx, "tag", "update"), a.scopeFor(ctx, "tag", "update"))
		if err != nil {
			return nil, mapTagErr(err)
		}
		return &tagBindingOutput{Body: toTagBindingBody(b)}, nil
	})

	huma.Register(api, a.platformGated(a.gated(huma.Operation{
		OperationID:   "clear-platform-tag",
		Method:        http.MethodPost,
		Path:          "/tags/{name}:clearPlatform",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Clear a platform tag value",
		Description:   "Removes the platform-tier binding for a key. Gated by tag:update (all-scope) and platform:update.",
	}, "tag", "update"), "update"), func(ctx context.Context, in *tagNameInput) (*struct{}, error) {
		if err := a.requirePlatform(ctx, "update"); err != nil {
			return nil, err
		}
		if err := gw.DeleteTagBinding(ctx, actorID(ctx), in.Name, platformTier, nil,
			a.scopeFor(ctx, "tag", "update"), a.scopeFor(ctx, "tag", "update")); err != nil {
			return nil, mapTagErr(err)
		}
		return nil, nil
	})

	// Per-entity bindings for each scoped kind, gated by the entity's own update.
	registerEntityTagRoutes(api, a, gw, "component")
	registerEntityTagRoutes(api, a, gw, "system")
	registerEntityTagRoutes(api, a, gw, "location")
	registerEntityTagRoutes(api, a, gw, "outpost")

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "effective-tags",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/components/{name}/effective-tags",
		Summary:     "Effective tags for a component",
		Description: "Resolves the tags that cascade onto a component (platform -> location -> system -> component): keys union and the most specific binding shadows the rest, with the winner and the shadowed candidates. A non-propagating key resolves only from a binding on the component itself. The system band comes from MEMBERSHIP: pass ?system= (a name or a uuid, ADR-0062) to resolve against one the component belongs to (a shared component answers differently for each), within the caller's system:read, so a system it cannot read resolves an empty band as one that does not exist does, or omit it to resolve against its primary membership. Gated by component:read; the component must be in the caller's component read scope.",
	}, "component", "read"), func(ctx context.Context, in *effectiveTagsInput) (*effectiveTagsOutput, error) {
		comp, err := gw.GetComponent(ctx, in.Name, a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, mapComponentErr(err)
		}
		resolved, err := gw.ResolveTags(ctx, comp.ID, in.System, a.scopeFor(ctx, "component", "read"), a.scopeFor(ctx, "system", "read"))
		if err != nil {
			return nil, mapTagErr(err)
		}
		kinds, ids := make([]string, len(resolved)), make([]*string, len(resolved))
		for i := range resolved {
			kinds[i], ids[i] = resolved[i].OwnerKind, resolved[i].OwnerID
		}
		rel, err := a.relatedReadsFor(ctx, gw, ownerRefs(kinds, ids))
		if err != nil {
			return nil, mapTagErr(err)
		}
		out := &effectiveTagsOutput{}
		out.Body.Tags = make([]resolvedTagBody, 0, len(resolved))
		for _, r := range resolved {
			b := resolvedTagBody{
				Key: r.Key, Value: r.Value,
				OwnerKind: r.OwnerKind, OwnerID: r.OwnerID, OwnerName: r.OwnerName,
				Band: r.Band, Depth: r.Depth, Winner: r.Winner,
			}
			rel.keepOwner(b.OwnerKind, &b.OwnerID, &b.OwnerName)
			out.Body.Tags = append(out.Body.Tags, b)
		}
		return out, nil
	})
}

// entitySetTagInput carries the entity name and the key + value to bind;
// entityRemoveTagInput carries the name and the key to remove. The entity kind
// is fixed by the route the closure registers.
type entitySetTagInput struct {
	Name string `path:"name" doc:"The entity's name. For a component, system, or location, also accepts a dotted address (e.g. boi.17c.415a.$comp.display-1); an outpost's name is always a single token."`
	Body struct {
		Key   string `json:"key" minLength:"1" doc:"The tag key (must exist and apply to this kind)"`
		Value string `json:"value" minLength:"1" doc:"The bound value"`
	}
}

type entityRemoveTagInput struct {
	Name string `path:"name" doc:"The entity's name. For a component, system, or location, also accepts a dotted address (e.g. boi.17c.415a.$comp.display-1); an outpost's name is always a single token."`
	Body struct {
		Key string `json:"key" minLength:"1" doc:"The tag key to remove"`
	}
}

type entityNameInput struct {
	Name string `path:"name" doc:"The entity's name. For a component, system, or location, also accepts a dotted address (e.g. boi.17c.415a.$comp.display-1); an outpost's name is always a single token."`
}

// registerEntityTagRoutes registers the list, set, and remove binding routes for
// one entity kind. Binding is modeled as custom methods on the entity (like the
// user lifecycle actions), so the generated CLI reads `component set-tag
// <name>` rather than colliding with the top-level tag resource. Reading an
// entity's tags rides that entity's read floor; setting or removing a value is
// the entity's own update, so binding a tag needs no permission beyond the write
// the operator already holds on the entity.
func registerEntityTagRoutes(api huma.API, a *authenticator, gw storage.Gateway, kind string) {
	base := "/" + kind + "s/{name}"
	// A component's tag bindings are MCP tools (#2025), so an agent fixing a
	// component can tag it; the other kinds' are not in the curated catalog.
	exposed := func(hints ...tooldef.Hints) map[string]any {
		if kind != "component" {
			return nil
		}
		return mcpExposed(hints...)
	}

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-" + kind + "-tags",
		Extensions:  exposed(),
		Method:      http.MethodGet,
		Path:        base + ":listTags",
		Summary:     "List tags on a " + kind,
		Description: "Lists the tags bound directly on a " + kind + " (not the resolved cascade). Gated by " + kind + ":read.",
	}, kind, "read"), func(ctx context.Context, in *entityNameInput) (*entityTagsOutput, error) {
		binds, err := gw.ListEntityTags(ctx, kind, &in.Name, a.scopeFor(ctx, kind, "read"))
		if err != nil {
			return nil, mapTagErr(err)
		}
		out := &entityTagsOutput{}
		out.Body.Tags = make([]tagBindingBody, 0, len(binds))
		for i := range binds {
			out.Body.Tags = append(out.Body.Tags, toTagBindingBody(&binds[i]))
		}
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "set-" + kind + "-tag",
		Extensions:  exposed(),
		Method:      http.MethodPost,
		Path:        base + ":setTag",
		Summary:     "Set a tag value on a " + kind,
		Description: "Binds a value for a key on a " + kind + ". The key must exist and apply to this entity kind. Setting a value is the ordinary entity write, gated by " + kind + ":update.",
	}, kind, "update"), func(ctx context.Context, in *entitySetTagInput) (*tagBindingOutput, error) {
		b, err := gw.SetTagBinding(ctx, actorID(ctx), in.Body.Key, kind, &in.Name, in.Body.Value,
			a.scopeFor(ctx, kind, "read"), a.scopeFor(ctx, kind, "update"))
		if err != nil {
			return nil, mapTagErr(err)
		}
		return &tagBindingOutput{Body: toTagBindingBody(b)}, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID:   "remove-" + kind + "-tag",
		Extensions:    exposed(tooldef.Hints{Destructive: true}),
		Method:        http.MethodPost,
		Path:          base + ":removeTag",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Remove a tag value from a " + kind,
		Description:   "Removes a key's value from a " + kind + ". Gated by " + kind + ":update.",
	}, kind, "update"), func(ctx context.Context, in *entityRemoveTagInput) (*struct{}, error) {
		if err := gw.DeleteTagBinding(ctx, actorID(ctx), in.Body.Key, kind, &in.Name,
			a.scopeFor(ctx, kind, "read"), a.scopeFor(ctx, kind, "update")); err != nil {
			return nil, mapTagErr(err)
		}
		return nil, nil
	})
}

// propagatesOr resolves the optional propagates flag, defaulting to true (a tag
// cascades unless the operator opts out).
func propagatesOr(p *bool) bool {
	if p == nil {
		return true
	}
	return *p
}

// mapTagErr translates the gateway's tag sentinels into HTTP status. The
// component sentinels leak through the binding paths (owner resolution), so they
// are mapped here too.
func mapTagErr(err error) error {
	if refErr, ok := mapRefErr(err); ok {
		return refErr
	}
	switch {
	case errors.Is(err, storage.ErrTagNotFound):
		return huma.Error404NotFound("tag key not found")
	case errors.Is(err, storage.ErrTagBindingNotFound):
		return huma.Error404NotFound("tag binding not found")
	case errors.Is(err, storage.ErrComponentNotFound):
		return huma.Error404NotFound("component not found")
	case errors.Is(err, storage.ErrSystemNotFound):
		return huma.Error404NotFound("system not found")
	case errors.Is(err, storage.ErrLocationNotFound):
		return huma.Error404NotFound("location not found")
	case errors.Is(err, storage.ErrOutpostNotFound):
		return huma.Error404NotFound("outpost not found")
	case errors.Is(err, storage.ErrTagForbidden),
		errors.Is(err, storage.ErrComponentForbidden),
		errors.Is(err, storage.ErrSystemForbidden),
		errors.Is(err, storage.ErrLocationForbidden),
		errors.Is(err, storage.ErrOutpostForbidden):
		return huma.Error403Forbidden("forbidden")
	case errors.Is(err, storage.ErrTagExists):
		return huma.Error409Conflict("a tag key with this name already exists")
	case errors.Is(err, storage.ErrTagKeyInvalid):
		return huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, storage.ErrTagAppliesToInvalid):
		return huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, storage.ErrTagValueInvalid):
		return huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, storage.ErrTagValueNotAllowed):
		return huma.Error422UnprocessableEntity("value is not in this key's allowed set")
	case errors.Is(err, storage.ErrTagKindNotAllowed):
		return huma.Error422UnprocessableEntity("this tag key does not apply to this entity kind")
	default:
		return huma.Error500InternalServerError("tag operation failed")
	}
}
