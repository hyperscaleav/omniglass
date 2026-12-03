package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// componentTypeBody is the wire shape of a component_type catalog row: the
// tree above product (mic, camera, wireless-mic under mic). Stem, Icon, and
// Abbrev are the product's console-facing name/glyph facts, inherited from
// the nearest ancestor that sets them (null in storage; rendered as "" here,
// same as the other optional scalar fields). ParentID/Parent are the tree
// link, absent for a root type. The catalog lists alphabetically by
// label.
type componentTypeBody struct {
	ID    string `json:"id" doc:"The component_type's uuid, the stable handle that survives a rename"`
	Name  string `json:"name" doc:"The name an operator reads and types; renameable"`
	Label string `json:"label"`
	Stem  string `json:"stem,omitempty" doc:"The auto-generated component name's prefix; empty inherits the nearest ancestor's"`
	Icon  string `json:"icon,omitempty" doc:"A glyph key; empty inherits the nearest ancestor's"`
	// ResolvedIcon is the glyph this type actually SHOWS: icon when the row
	// states one, else the nearest ancestor's (#695). It is served because the
	// console drew every catalog row by climbing the chain in TypeScript
	// against this package's climb in Go, which is one rule with two
	// implementations and a wrong glyph when they disagree.
	//
	// It is on the LISTING and not on a single-row write response, and that is
	// the whole cost question: the listing is the entire catalog in one query,
	// so every ancestor is already in hand and the walk is free, while resolving
	// one row costs a query per level for a value no caller reads.
	ResolvedIcon string   `json:"resolved_icon,omitempty" doc:"The glyph this type shows: its own icon, else the nearest ancestor's. Served on the catalog listing, where the whole chain is already in hand; a single-row write response does not carry it"`
	Abbrev       string   `json:"abbrev,omitempty" doc:"A compact form of label; empty inherits the nearest ancestor's"`
	LabelRule    string   `json:"label_rule,omitempty" doc:"The label rule instances of this type get; empty inherits the nearest ancestor's, then the global rule for components"`
	DefaultTags  []string `json:"default_tags" doc:"Tags every instance of this type (or a descendant that does not set its own) starts with"`
	Namespace    string   `json:"namespace" doc:"The namespace the row lives in: builtin for the platform's shipped rows, local for the operator's (ADR-0318). Its address is /<collection>/{namespace}/{name}"`
	Official     bool     `json:"official" doc:"True for a row this release ships. A shipped row is never written by an operator: an edit forks it"`
	Forked       bool     `json:"forked" doc:"True when this shipped row carries changes of yours overriding it. Restore discards them"`
	ParentID     *string  `json:"parent_id,omitempty" doc:"The parent component_type's id, the canonical handle; absent for a root type"`
	Parent       *string  `json:"parent,omitempty" doc:"The parent component_type's name, for display; absent for a root type"`
	// The three Inherited* pairs answer the OTHER question about the same chain
	// (#716's console half). ResolvedIcon says what this row shows; these say
	// what it would show if it stated nothing, which is a different string on
	// every row that states its own. An edit blade's placeholder is the second
	// question ("clear this box and you get what?"), so serving only the first
	// would put the value the operator had just deleted back in front of them
	// as the thing they were about to inherit.
	//
	// Each carries its ancestor's NAME beside it, read from the data rather
	// than assumed to be the parent (a fact can come from any distance up the
	// chain), and per fact rather than per row, since one row can take its stem
	// from a grandparent and its abbrev from its parent.
	InheritedStem         string `json:"inherited_stem,omitempty" doc:"The stem this type would take if it stated none: the nearest ancestor's. Absent when no ancestor states one. Served on the catalog listing, on the same terms as resolved_icon"`
	InheritedStemSource   string `json:"inherited_stem_source,omitempty" doc:"The name of the ancestor component_type inherited_stem comes from, which may be further up the chain than the parent"`
	InheritedIcon         string `json:"inherited_icon,omitempty" doc:"The glyph this type would take if it stated none: the nearest ancestor's. Absent when no ancestor states one. Served on the catalog listing, on the same terms as resolved_icon"`
	InheritedIconSource   string `json:"inherited_icon_source,omitempty" doc:"The name of the ancestor component_type inherited_icon comes from, which may be further up the chain than the parent"`
	InheritedAbbrev       string `json:"inherited_abbrev,omitempty" doc:"The abbrev this type would take if it stated none: the nearest ancestor's. Absent when no ancestor states one. Served on the catalog listing, on the same terms as resolved_icon"`
	InheritedAbbrevSource string `json:"inherited_abbrev_source,omitempty" doc:"The name of the ancestor component_type inherited_abbrev comes from, which may be further up the chain than the parent"`
}

func toComponentTypeBody(ct *storage.ComponentType, parentName *string) componentTypeBody {
	b := componentTypeBody{
		ID: ct.ID.String(), Name: ct.Name, Label: ct.Label,
		Stem: derefStr(ct.Stem), Icon: derefStr(ct.Icon), Abbrev: derefStr(ct.Abbrev), LabelRule: derefStr(ct.LabelRule),
		DefaultTags: ct.DefaultTags, Official: ct.Official, Namespace: catalogNamespaceOf(ct.Official), Forked: ct.Forked,
	}
	if ct.ParentID != nil {
		pid := ct.ParentID.String()
		b.ParentID = &pid
		b.Parent = parentName
	}
	return b
}

type listComponentTypesOutput struct {
	Body struct {
		ComponentTypes []componentTypeBody `json:"component_types"`
	}
}

type componentTypePathInput struct {
	ID string `path:"id" doc:"The component type, by name or uuid" example:"display"`
}

type createComponentTypeInput struct {
	Body struct {
		CatalogCreateNamespace
		Name  string `json:"name" minLength:"1" maxLength:"100" pattern:"^[a-z0-9][a-z0-9-]*$" doc:"The name, unique within its namespace"`
		Label string `json:"label" minLength:"1" doc:"What an operator reads in pickers and lists"`
		// A stem is a name prefix (#627 Task 14 mints it straight into
		// "<stem>-<n>" component names), so it follows the same rule a name
		// does.
		Stem        string   `json:"stem,omitempty" minLength:"1" maxLength:"100" pattern:"^[a-z0-9][a-z0-9-]*$" doc:"The auto-generated component name's prefix; omit to inherit the parent's. Lowercase letters, digits, and hyphens."`
		Icon        string   `json:"icon,omitempty" doc:"A glyph key; omit to inherit the parent's"`
		Abbrev      string   `json:"abbrev,omitempty" doc:"A compact form of label; omit to inherit the parent's"`
		LabelRule   string   `json:"label_rule,omitempty" doc:"A label rule, written in Go text/template, rendering the label of every instance of this type, over a closed map of that component's facts (Name, Ordinal, TypeName, TypeAbbrev, Stem, ProductName, VendorName, LocationLabel, SystemTypeLabel) and the functions title, upper, lower, slug and words (words turns a kebab or snake name into the words in it, so {{title (words .Name)}} reads north-wing as North Wing). Omit to inherit the parent's, then the global component rule. A rule that does not parse is refused here, 422."`
		DefaultTags []string `json:"default_tags,omitempty" doc:"Tags every instance of this type starts with"`
		ParentID    string   `json:"parent_id,omitempty" doc:"The parent component_type, by name or uuid; omit for a root type"`
	}
}

type updateComponentTypeInput struct {
	ID   string `path:"id" doc:"The component type, by name or uuid" example:"display"`
	Body struct {
		Label *string `json:"label,omitempty" doc:"A new operator-facing label"`
		// Create's rule with one alternation added, and that alternation is the
		// whole of #716's wire change: a stem is inherited, so an operator has
		// to be able to hand it back, and the house spelling of "clear a
		// nullable string" is the empty string (ADR-0091; ADR-0106 scopes the
		// mask to nullable OBJECT fields, which have no empty value to
		// overload). minLength:1 made that a 422 before the handler ran, so it
		// goes; the character rule stays, wrapped in an optional group, and
		// every malformed stem it refused before is refused still. CREATE keeps
		// minLength:1, since there is nothing to clear on a row that does not
		// exist yet and "" there would be a typo, not an intent.
		Stem        *string   `json:"stem,omitempty" maxLength:"100" pattern:"^([a-z0-9][a-z0-9-]*)?$" doc:"A new name prefix (lowercase letters, digits, and hyphens); an empty string CLEARS it, so this type inherits the nearest ancestor's again. A root type has no ancestor to inherit from and is refused (422)."`
		Icon        *string   `json:"icon,omitempty" doc:"A new glyph key; an empty string clears it, so this type inherits the nearest ancestor's again"`
		Abbrev      *string   `json:"abbrev,omitempty" doc:"A new compact form; an empty string clears it, so this type inherits the nearest ancestor's again"`
		LabelRule   *string   `json:"label_rule,omitempty" doc:"A new label rule; an empty string clears it, so instances fall back to the nearest ancestor's rule and then the global component rule. Refused with 422 if it does not parse."`
		DefaultTags *[]string `json:"default_tags,omitempty" doc:"Replaces the default-tag set; omit to leave unchanged"`
	}
}

type componentTypeOutput struct {
	Body componentTypeBody
}

// mapComponentTypeErr translates the component_type storage sentinels into
// HTTP status. ErrParentTypeNotFound (a create/update naming a parent that
// does not resolve) is a 422 naming the offense; everything else falls
// through to the shared type-catalog mapping (not-found 404, duplicate 409,
// official read-only 422, in-use 409).
func mapComponentTypeErr(err error) error {
	if errors.Is(err, storage.ErrParentTypeNotFound) {
		return huma.Error422UnprocessableEntity("parent component_type not found")
	}
	if errors.Is(err, storage.ErrRootComponentTypeNeedsStem) {
		return huma.Error422UnprocessableEntity("a root component_type (no parent) must have a stem; there is no ancestor to inherit one from")
	}
	return mapTypeErr(err, "component_type")
}

// resolveComponentTypeParent resolves a parent ref (name or uuid, "" for a
// root type) to the full row, so the caller has both the id CreateComponentType
// wants and the name a create/update response echoes back. An unknown ref
// normalizes to ErrParentTypeNotFound, the same sentinel the FK-backed create
// path raises, so mapComponentTypeErr has one branch for both.
func resolveComponentTypeParent(ctx context.Context, gw storage.Gateway, ref string) (*storage.ComponentType, error) {
	if ref == "" {
		return nil, nil
	}
	parent, err := gw.GetComponentType(ctx, ref)
	if err != nil {
		return nil, storage.ErrParentTypeNotFound
	}
	return parent, nil
}

// registerComponentTypeRoutes wires the component_type catalog surface: list
// (the tree, flattened with parent links), create/update/delete of custom
// (non-official) outposts. Gated by component_type:read|create|update|delete;
// read sits in the viewer floor (*:read), the mutations at the admin tier,
// the same split as location_type.
func registerComponentTypeRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-component-types",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/component-types",
		Summary:     "List component types",
		Description: "Lists the component_type catalog (the taxonomy a product is classified under: mic, camera, wireless-mic under mic), ordered alphabetically by label. Each row carries its parent link, so the console reconstructs the tree client-side. Gated by component_type:read.",
	}, "component_type", "read"), func(ctx context.Context, _ *struct{}) (*listComponentTypesOutput, error) {
		types, err := gw.ListComponentTypes(ctx)
		if err != nil {
			return nil, huma.Error500InternalServerError("list component types")
		}
		byID := make(map[uuid.UUID]string, len(types))
		for i := range types {
			byID[types[i].ID] = types[i].Name
		}
		facts := storage.ComponentTypeChainFacts(types)
		out := &listComponentTypesOutput{}
		out.Body.ComponentTypes = make([]componentTypeBody, 0, len(types))
		for i := range types {
			var parentName *string
			if types[i].ParentID != nil {
				if name, ok := byID[*types[i].ParentID]; ok {
					parentName = &name
				}
			}
			body := toComponentTypeBody(&types[i], parentName)
			f := facts[types[i].ID]
			body.ResolvedIcon = f.Icon.Shown
			body.InheritedStem, body.InheritedStemSource = f.Stem.Inherited, f.Stem.InheritedFrom
			body.InheritedIcon, body.InheritedIconSource = f.Icon.Inherited, f.Icon.InheritedFrom
			body.InheritedAbbrev, body.InheritedAbbrevSource = f.Abbrev.Inherited, f.Abbrev.InheritedFrom
			out.Body.ComponentTypes = append(out.Body.ComponentTypes, body)
		}
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID:   "create-component-type",
		Method:        http.MethodPost,
		Path:          "/component-types",
		DefaultStatus: http.StatusCreated,
		Summary:       "Create a component type",
		Description:   "Creates a custom (non-official) component_type, optionally under a parent. Gated by component_type:create.",
	}, "component_type", "create"), func(ctx context.Context, in *createComponentTypeInput) (*componentTypeOutput, error) {
		parent, err := resolveComponentTypeParent(ctx, gw, in.Body.ParentID)
		if err != nil {
			return nil, mapComponentTypeErr(err)
		}
		var parentID *uuid.UUID
		var parentName *string
		if parent != nil {
			parentID = &parent.ID
			parentName = &parent.Name
		}
		ct, err := gw.CreateComponentType(ctx, actorID(ctx), storage.ComponentType{
			Name: in.Body.Name, Label: in.Body.Label,
			Stem: ptrOrNil(in.Body.Stem), Icon: ptrOrNil(in.Body.Icon), Abbrev: ptrOrNil(in.Body.Abbrev),
			LabelRule:   ptrOrNil(in.Body.LabelRule),
			DefaultTags: in.Body.DefaultTags, ParentID: parentID,
		})
		if err != nil {
			return nil, mapComponentTypeErr(err)
		}
		return &componentTypeOutput{Body: toComponentTypeBody(ct, parentName)}, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "update-component-type",
		Method:      http.MethodPatch,
		Path:        "/component-types/{namespace}/{id}",
		Summary:     "Update a component type",
		Description: "Patches a component_type's label, stem, icon, abbrev, label_rule, or default_tags. A shipped (official) row is never written: the patch FORKS it, storing your version over the shipped one, and the response comes back with forked=true under the same id. `:restoreDefaults` discards the fork. Gated by component_type:update.",
	}, "component_type", "update"), func(ctx context.Context, in *updateComponentTypeInput) (*componentTypeOutput, error) {
		ct, err := gw.UpdateComponentType(ctx, actorID(ctx), in.ID, storage.ComponentTypePatch{
			Label: in.Body.Label, Stem: in.Body.Stem, Icon: in.Body.Icon, Abbrev: in.Body.Abbrev,
			LabelRule:   in.Body.LabelRule,
			DefaultTags: in.Body.DefaultTags,
		})
		if err != nil {
			return nil, mapComponentTypeErr(err)
		}
		var parentName *string
		if ct.ParentID != nil {
			if parent, err := gw.GetComponentType(ctx, ct.ParentID.String()); err == nil {
				parentName = &parent.Name
			}
		}
		return &componentTypeOutput{Body: toComponentTypeBody(ct, parentName)}, nil
	})

	// :restoreDefaults discards the operator's fork (the name /settings uses for
	// the same undo). It is not :undelete: nothing was deleted (ADR-2916). The
	// released :restore stays as its deprecated alias.
	restoreDefaults := func(ctx context.Context, in *componentTypePathInput) (*componentTypeOutput, error) {
		ct, err := gw.RestoreComponentType(ctx, actorID(ctx), in.ID)
		if err != nil {
			return nil, mapComponentTypeErr(err)
		}
		var parentName *string
		if ct.ParentID != nil {
			if parent, err := gw.GetComponentType(ctx, ct.ParentID.String()); err == nil {
				parentName = &parent.Name
			}
		}
		return &componentTypeOutput{Body: toComponentTypeBody(ct, parentName)}, nil
	}
	const restoreDefaultsDesc = "Discards your fork of a shipped component_type, so reads return the values this release ships and later releases can improve them again. 409 when the row carries no fork of yours. Gated by component_type:update, the same permission that took the fork: restoring the defaults is undoing your own edit, not deleting a row."

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "restore-component-type-defaults",
		Method:      http.MethodPost,
		Path:        "/component-types/{namespace}/{id}:restoreDefaults",
		Summary:     "Restore a component type's shipped values",
		Description: restoreDefaultsDesc,
	}, "component_type", "update"), restoreDefaults)

	huma.Register(api, a.gated(deprecatedFor("POST /component-types/{namespace}/{id}:restoreDefaults", huma.Operation{
		OperationID: "restore-component-type",
		Method:      http.MethodPost,
		Path:        "/component-types/{namespace}/{id}:restore",
		Summary:     "Restore a component type's shipped values",
		Description: restoreDefaultsDesc,
	}), "component_type", "update"), restoreDefaults)

	huma.Register(api, a.gated(removes(removalHard, huma.Operation{
		OperationID:   "delete-component-type",
		Method:        http.MethodDelete,
		Path:          "/component-types/{namespace}/{id}",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Delete a component type",
		Description:   "Deletes a custom component_type, refused if official (422, forked or not: a fork is an overlay, not ownership) or still a parent of another component_type (409). `:restoreDefaults` is the only undo a shipped row admits, and it removes your fork, not the row. Gated by component_type:delete.",
	}), "component_type", "delete"), func(ctx context.Context, in *componentTypePathInput) (*struct{}, error) {
		if err := gw.DeleteComponentType(ctx, actorID(ctx), in.ID); err != nil {
			return nil, mapComponentTypeErr(err)
		}
		return nil, nil
	})
}
