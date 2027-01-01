package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// systemBody is the wire shape of a system.
type systemBody struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Label string `json:"label,omitempty"`
	// The NAME's pen (#686); read-only for the same reason the label's is: an
	// operator claims it with :rename and returns it with :resetName, so there
	// is exactly one way to say who owns the name.
	NameGenerated bool `json:"name_generated" doc:"Whether the platform picked this name (from the system_type's stem) rather than an operator typing it."`
	// The LABEL's pen (#682); see componentBody for why it is read-only.
	LabelGenerated bool              `json:"label_generated" doc:"Whether the platform rendered this label from a label rule rather than an operator typing it. Read-only: write label to claim it, write an empty label to hand it back."`
	Standard       string            `json:"standard,omitempty" doc:"The standard's handle, for display; omitted for a one-off system"`
	StandardID     string            `json:"standard_id,omitempty" doc:"The standard's uuid; the stable form of standard"`
	SystemType     string            `json:"system_type,omitempty" doc:"The system_type's name, for display: what this system is for (board, class, video-wall). Omitted for an unclassified system. Distinct from standard, which is the contract it is built to."`
	SystemTypeID   string            `json:"system_type_id,omitempty" doc:"The system_type's uuid; the stable form of system_type"`
	ParentID       *string           `json:"parent_id,omitempty" doc:"The parent system's id, the canonical handle; absent for a root system, and where the caller may not read the parent (system:read)"`
	Parent         *string           `json:"parent,omitempty" doc:"The parent system's name, for display; absent for a root system. A caller who may not read the parent still sees its name and label, with no parent_id"`
	ParentLabel    string            `json:"parent_label,omitempty" doc:"The parent system's label; absent when it has none"`
	LocationID     *string           `json:"location_id,omitempty" doc:"The location's id, the canonical handle; absent when the system has no location of its own, and where the caller may not read the location (location:read)"`
	Location       *string           `json:"location,omitempty" doc:"The location's name, for display; absent when the system has no location of its own. A caller who may not read the location still sees its name and label, with no location_id"`
	LocationLabel  string            `json:"location_label,omitempty" doc:"The location's label; absent when it has none"`
	MemberCount    int               `json:"member_count" doc:"How many components are bound into this system"`
	Path           string            `json:"path,omitempty" doc:"The dotted address (e.g. boi.17c.$sys.av). Set on a GET or LIST response; empty on a create/update/move/rename response (refetch the row to see it)."`
	PathSegments   []string          `json:"path_segments,omitempty" doc:"path split on '.', accessors included, so the round trip through the resolver stays lossless."`
	Renders        *renderBody       `json:"renders,omitempty" doc:"Two display-only compact forms of path, dash and bare. Neither is accepted back by the resolver: stripping/compacting is lossy."`
	Actions        []string          `json:"actions,omitempty" doc:"The scope-aware actions the caller may perform on this row (create a child, update, delete); a UI hint, the server still enforces."`
	EffectiveTags  map[string]string `json:"effective_tags,omitempty" doc:"The resolved effective tags (key -> winning value) that cascade onto this system (platform, its location, the system itself); for the Tags column."`
	// Set only on a create given slots (#3289): system_slots_create.go.
	Components       []createdComponentBody `json:"components,omitempty" doc:"On a create given slots: the components it made, one per component of each slot given a product, each assigned to its slot. Absent on every other answer"`
	CapacityWarnings []capacityWarningBody  `json:"capacity_warnings,omitempty" doc:"On a create, or an update that binds a standard: the queues this write takes to their scale threshold or past it (the queue's scale_at on GET /platform/capacity: its measured target, or with none 80 percent, 60 for the rule evaluation pipeline's queues), each with its utilization before and after. The write has landed; this is the cost it adds. Absent when no queue passes the threshold or the unit-cost table does not price one. Refused instead (409) only under a configured plan limit (capacity.plan_limit)"`
	EmptySlots       []string               `json:"empty_slots,omitempty" doc:"On a create given slots: the standard's slots it left empty and understaffed, those given no product and every slot of a choice's alternate not chosen. Absent on every other answer"`
}

func toSystemBody(s *storage.System) systemBody {
	return systemBody{
		ID: s.ID, Name: s.Name, Label: s.Label,
		NameGenerated: s.NameGenerated, LabelGenerated: s.LabelGenerated,
		Standard: derefStr(s.StandardName), StandardID: derefStr(s.StandardID),
		SystemType: derefStr(s.SystemTypeName), SystemTypeID: derefStr(s.SystemTypeID),
		ParentID: s.ParentID, Parent: s.ParentName, ParentLabel: s.ParentLabel, LocationID: s.LocationID, Location: s.LocationName, LocationLabel: s.LocationLabel,
		MemberCount: s.MemberCount,
		Path:        s.Path, PathSegments: s.PathSegments, Renders: toRenderBody(s.Path, s.Renders),
	}
}

type listSystemsOutput struct {
	Body struct {
		Systems []systemBody `json:"systems"`
		Total   int          `json:"total" doc:"How many systems matched the filter, before limit capped the page. With no filter, how many the caller may read."`
	}
}

// listSystemsInput narrows the system list to the systems built to one standard
// (#2430, the standard drawer's used-by read). standard is a name or uuid; one
// that names nothing matches nothing. Scope is unchanged.
type listSystemsInput struct {
	Standard string `query:"standard" doc:"Only systems built to this standard (name or uuid)"`
	Limit    int    `query:"limit" minimum:"0" doc:"Cap the page at this many rows; 0 or absent is no cap. total still counts every match."`
}

type systemOutput struct {
	Body systemBody
}

// standardBody is the wire shape of a standard: the contract a system is built
// to, the system-side counterpart of a product. The catalog lists alphabetically
// by label.
type standardBody struct {
	ID               string `json:"id" doc:"The standard's uuid, the stable handle that survives a rename"`
	Name             string `json:"name" doc:"The name an operator reads and types; renameable"`
	Label            string `json:"label"`
	ParentStandard   string `json:"parent_standard,omitempty" doc:"The parent standard's handle"`
	ParentStandardID string `json:"parent_standard_id,omitempty" doc:"The parent standard's uuid; the stable form of parent_standard"`
	Namespace        string `json:"namespace" doc:"The namespace the row lives in: builtin for the platform's shipped rows, local for the operator's (ADR-0318). Its address is /<collection>/{namespace}/{name}"`
	Official         bool   `json:"official"`
	// The room-layout declaration (#791, ADR-0128): {aspect, positions:[{slot,
	// position, x, y}]}, coordinates normalized to [0, 1] against the aspect.
	// Absent when the standard declares none; every conforming system's zoom
	// renders the same room from it.
	Map json.RawMessage `json:"map,omitempty" doc:"The standard's room layout: aspect (width over height) and one normalized position per slot position; absent when undeclared"`
}

func toStandardBody(st *storage.Standard) standardBody {
	return standardBody{
		ID: st.ID, Label: st.Label,
		Name: st.Name, ParentStandard: derefStr(st.ParentStandardName), ParentStandardID: derefStr(st.ParentStandardID), Official: st.Official, Namespace: catalogNamespaceOf(st.Official),
		Map: st.Map,
	}
}

type listStandardsOutput struct {
	Body struct {
		Standards []standardBody `json:"standards"`
	}
}

type standardPathInput struct {
	ID string `path:"id" doc:"The standard, by name or uuid" example:"meeting-room"`
}

type createStandardInput struct {
	Body struct {
		CatalogCreateNamespace
		Name             string `json:"name" minLength:"1" maxLength:"100" pattern:"^[a-z0-9][a-z0-9-]*$" doc:"The globally unique name; renameable"`
		Label            string `json:"label" minLength:"1" doc:"What an operator reads in pickers and lists"`
		ParentStandardID string `json:"parent_standard_id,omitempty" doc:"A standard this one is a variant of, by handle or uuid"`
	}
}

type updateStandardInput struct {
	ID   string `path:"id" doc:"The standard, by name or uuid" example:"meeting-room"`
	Body struct {
		Label            *string         `json:"label,omitempty" doc:"A new operator-facing label"`
		ParentStandardID *string         `json:"parent_standard_id,omitempty" doc:"A new variant parent, by handle or uuid; omit to leave unchanged, \"\" to clear it back to a standalone standard"`
		Map              json.RawMessage `json:"map,omitempty" doc:"The room-layout declaration to store; JSON null clears it; absent leaves it. Validated: positive aspect, coordinates in [0, 1], 1-based positions, no duplicate (slot, position) pair"`
	}
}

type standardOutput struct {
	Body standardBody
}

type systemPathInput struct {
	Name string `path:"name" doc:"The system's name, or a dotted address (e.g. boi.17c.$sys.av)"`
}

// createSystemInputBody is the single create's body, which the batch create
// (POST /systems:batchCreate) takes as each of its requests.
type createSystemInputBody struct {
	// Name is optional (#686), exactly as a component's is: omit it and the
	// platform mints the system_type chain's stem plus the lowest free
	// ordinal in this placement, suppressing the ordinal for the first of
	// that stem in the bucket, and marks name_generated. Supplied, it is
	// validated exactly as before. Omitting it without a system_type is a
	// 422: the stem lives on that catalog row.
	Name       string `json:"name,omitempty" minLength:"1" maxLength:"100" pattern:"^[a-z0-9][a-z0-9-]*$" doc:"Name, unique within its placement (the address; lowercase letters, digits, hyphens). Omit to have the platform generate one from the system_type's stem."`
	Label      string `json:"label,omitempty" doc:"What an operator reads; the name is the address"`
	StandardID string `json:"standard_id,omitempty" doc:"The standard it conforms to, by handle or uuid; omit for a one-off system"`
	// Nullable for now: a floor on system_type_id waits until the shipped
	// tree has proven out.
	SystemTypeID string  `json:"system_type_id,omitempty" doc:"The system_type it is classified as (what it is for), by name or uuid; omit to leave it unclassified"`
	Parent       *string `json:"parent,omitempty" doc:"Parent system name; omit for a root system"`
	Location     *string `json:"location,omitempty" doc:"Location name this system is placed at"`
	// The create form's ordinal precondition (#702); see
	// createComponentInput for why it is a number and never a name.
	ExpectedName *string `json:"expected_name,omitempty" minLength:"1" maxLength:"100" pattern:"^[a-z0-9][a-z0-9-]*$" doc:"The name a create form previewed (POST /systems:renderLabel returns it). The create is refused with a 409 naming what it would produce instead, rather than silently landing a different name, if the number was taken or the system_type's stem moved while the form was open. It does not name the row (the platform still does, and the row is still name_generated): it only asserts what that name will be. Applies only when the platform names the row: sending it beside a name is a 422."`
	// Slots and Outpost create the system's components with it (#3289,
	// ADR-3287): system_slots_create.go.
	Slots   map[string]slotChoiceBody `json:"slots,omitempty" doc:"A product per slot of the standard the system is built to, by slot name: each slot named gets a component of its product, filled to the slot's quorum and assigned, in the same transaction; a slot left out lands empty and understaffed. The product must be one of the slot's pinned products when it pins any, else a product of a type it accepts (a 422 naming the slot otherwise). Needs standard_id naming a standard you hold, and beside system:create the permissions the create's own description lists"`
	Outpost string                    `json:"outpost,omitempty" doc:"The outpost the endpoints of the slots' components are placed on; needed when any slot attaches. Without a fleet-wide outpost:read it must be one that already serves a location or component you can read"`
}

type createSystemInput struct {
	Body createSystemInputBody
}

// updateSystemInput is the PATCH body. It deliberately carries no name: a rename
// is the :rename custom method, gated by system:rename. It carries no placement
// either (#627 Task 13): a move is the :move custom method, gated by
// system:move, because a placement change is an authorization act, not a label
// edit.
type updateSystemInput struct {
	Name string `path:"name" doc:"The system's name, or a dotted address (e.g. boi.17c.$sys.av)"`
	Body struct {
		Label        *string `json:"label,omitempty" doc:"A new operator-facing label"`
		StandardID   *string `json:"standard_id,omitempty" doc:"A new standard, by handle or uuid; \"\" clears it (a one-off system)"`
		SystemTypeID *string `json:"system_type_id,omitempty" doc:"A new system_type, by name or uuid; \"\" clears it (an unclassified system)"`
	}
}

// moveSystemInput is the :move body: at least one of Location or Parent is
// required (422 otherwise). Both follow the house three-state convention:
// omitted unchanged, "" clears, a name sets. Parent is a cycle-guarded,
// scope-injected reparent within the system tree.
type moveSystemInput struct {
	Name string `path:"name" doc:"The system's name, or a dotted address (e.g. boi.17c.$sys.av)"`
	Body struct {
		Location *string `json:"location,omitempty" doc:"Relocates the system to this location name. An empty string clears its placement."`
		Parent   *string `json:"parent,omitempty" doc:"Re-parents the system within the system tree to this system name; scope-injected, and refused when this system already holds that one, through parents or memberships. An empty string makes it a root system (requires an all-scoped move grant)."`
	}
}

// renameSystemInput is the :rename body. The name rule lives here, in the
// contract, not only in the prose below it.
type renameSystemInput struct {
	Name string `path:"name" doc:"The system's current name, a dotted address, or its uuid"`
	Body struct {
		Name         string `json:"name" minLength:"1" maxLength:"100" pattern:"^[a-z0-9][a-z0-9-]*$" doc:"The new name, unique within its placement (lowercase letters, digits, hyphens)"`
		ValidateOnly bool   `json:"validate_only,omitempty" doc:"Run the rename's every check against the real rows and roll it back: the answer is exactly the rename's (the renamed row, or its refusal), and nothing is written. A console checks a typed name this way before it saves."`
	}
}

// checkNameInput is the request for the collection-level :checkName advisory.
// Shared across the systems/components/locations name checks; declared once
// here. Parent and Location mirror the create body's own placement fields
// (#627: name uniqueness is scoped to placement, not the whole fleet), so the
// availability check runs against the same bucket a create would actually
// land in. A parent wins over a location, matching CreateComponent's and
// CreateSystem's own resolution order; the location route ignores Location
// (it carries no located-at column of its own) and checks only Parent.
type checkNameInput struct {
	Body struct {
		Name     string  `json:"name" doc:"The proposed name to check"`
		Parent   *string `json:"parent,omitempty" doc:"The parent (by name or uuid) the entity would be created under, if any; omit for a root/unplaced check"`
		Location *string `json:"location,omitempty" doc:"The location (by name or uuid) the entity would be placed at, if any and if unparented; ignored by the locations check"`
	}
}

// checkNameOutput is the advisory verdict: whether the proposed name is a valid
// slug and whether it is currently free within the checked placement. Shared
// across the three entity name checks.
type checkNameOutput struct {
	Body struct {
		Valid     bool   `json:"valid" doc:"Whether the name matches the slug rule"`
		Available bool   `json:"available" doc:"Whether the name is free within the checked placement (parent/location); a name taken elsewhere in the fleet is still available here"`
		Reason    string `json:"reason,omitempty" doc:"Human explanation when not valid or not available"`
	}
}

// registerSystemRoutes wires the system CRUD surface, mirroring locations: each
// route declares its capability, each handler resolves the caller's per-action
// scope and hands it to the gateway.
func registerSystemRoutes(api huma.API, a *authenticator, gw storage.Gateway, adm *admission) {
	registerLabelRecomputeRoutes(api, a, gw, "system", "/systems")
	registerSystemLabelDraft(api, a, gw)
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-systems",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/systems",
		Summary:     "List systems in scope",
		Description: "Lists the systems the caller may read, each filtered to its scope subtree. An optional standard filter narrows to the systems built to one standard, and limit caps the page while total counts every match. Gated by system:read.",
	}, "system", "read"), func(ctx context.Context, in *listSystemsInput) (*listSystemsOutput, error) {
		systems, err := gw.ListSystems(ctx, a.scopeFor(ctx, "system", "read"))
		if err != nil {
			return nil, huma.Error500InternalServerError("list systems")
		}
		if in.Standard != "" {
			kept := systems[:0:0]
			for i := range systems {
				s := &systems[i]
				if (s.StandardName != nil && *s.StandardName == in.Standard) || (s.StandardID != nil && *s.StandardID == in.Standard) {
					kept = append(kept, *s)
				}
			}
			systems = kept
		}
		total := len(systems)
		if in.Limit > 0 && len(systems) > in.Limit {
			systems = systems[:in.Limit]
		}
		ids := make([]string, len(systems))
		for i := range systems {
			ids[i] = systems[i].ID
		}
		effTags, err := gw.EffectiveTags(ctx, "system", ids)
		if err != nil {
			return nil, huma.Error500InternalServerError("list systems")
		}
		acts, err := a.rowActions(ctx, gw, "system", ids)
		if err != nil {
			return nil, huma.Error500InternalServerError("list systems")
		}
		// A move is its own permission (system:move), and the console offers to
		// move the systems inside one only where the route would take it (#4569).
		movable, err := gw.InScopeIDs(ctx, "system", ids, a.scopeFor(ctx, "system", "move"))
		if err != nil {
			return nil, huma.Error500InternalServerError("list systems")
		}
		for id := range movable {
			acts[id] = append(acts[id], "move")
		}
		rows := make([]*storage.System, len(systems))
		for i := range systems {
			rows[i] = &systems[i]
		}
		rel, err := a.relatedReadsFor(ctx, gw, systemRelated(rows...))
		if err != nil {
			return nil, huma.Error500InternalServerError("list systems")
		}
		out := &listSystemsOutput{}
		out.Body.Total = total
		out.Body.Systems = make([]systemBody, 0, len(systems))
		for i := range systems {
			b := rel.systemBody(&systems[i])
			b.Actions = acts[systems[i].ID]
			b.EffectiveTags = effTags[systems[i].ID]
			out.Body.Systems = append(out.Body.Systems, b)
		}
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-system",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/systems/{name}",
		Summary:     "Get a system",
		Description: "Fetches a system by name within the caller's read scope. Out of scope is a non-disclosing 404. Gated by system:read.",
	}, "system", "read"), func(ctx context.Context, in *systemPathInput) (*systemOutput, error) {
		s, err := gw.GetSystem(ctx, in.Name, a.scopeFor(ctx, "system", "read"))
		if err != nil {
			return nil, mapSystemErr(err)
		}
		return a.systemOut(ctx, gw, s)
	})

	huma.Register(api, a.conditionalGated(a.gated(withPlanLimitRefusal(api, huma.Operation{
		OperationID:   "create-system",
		Extensions:    cliExample(mcpExposed(), "omniglass system create --name boardroom-a"),
		Method:        http.MethodPost,
		Path:          "/systems",
		DefaultStatus: http.StatusCreated,
		Summary:       "Create a system",
		Description:   "Creates a system, optionally with a component for each slot it is given a product for (slots: the components land with the system, assigned, in one transaction; slots left out land empty; this also needs " + planNeedsText() + ", each reaching the system or the components it creates, endpoint:create when a slot attaches, and secret:bind on any secret an attach input names, resolved as an endpoint attach resolves it; one that is missing or does not reach is a 403 naming it, before the write starts), optionally under a parent (a root needs an all-scoped grant, or a location inside the location subtree of a location-scoped system:create grant; a root with no location needs the all-scoped grant, and a root no grant admits is a 403 that says what would), at a location, conforming to a standard, and classified as a system_type. " + planOwnRowsText + " Gated by system:create. The parent resolves within the caller's system:read scope before its system:create scope: a parent the caller cannot read is the same 404 as one that does not exist, and one it can read but not create under is a 403 that says so. The location reference resolves within the caller's location:read scope, because the label this stores is rendered from it, and a location outside that scope is refused (422) exactly as :renderLabel refuses to preview it. Admission: the create is checked with the drivers its slots attach (each an attach, as POST /endpoints is); when it takes a queue to its scale threshold or past it (the queue's scale_at on GET /platform/capacity: its measured target, or with none 80 percent, 60 for the rule evaluation pipeline's queues), the response carries capacity_warnings naming each queue with its utilization before and after; it is refused with a 409 (plan-limit-exceeded) only when the instance setting capacity.plan_limit is set and the create would exceed it.",
	}), "system", "create"), "secret", "bind"), func(ctx context.Context, in *createSystemInput) (*createSystemOutput, error) {
		if len(in.Body.Slots) > 0 {
			return createSystemWithSlots(ctx, a, gw, adm, in.Body)
		}
		s, warnings, err := admittedSystems(ctx, adm, func(ctx context.Context) (*storage.System, error) {
			s, err := gw.CreateSystem(ctx, actorID(ctx), systemSpecOf(in.Body), a.scopeFor(ctx, "system", "read"), a.scopeFor(ctx, "system", "create"), a.scopeFor(ctx, "location", "read"))
			if err != nil {
				return nil, mapSystemErr(err)
			}
			return s, nil
		}, func(ctx context.Context) ([]capacityWarningBody, error) { return adm.checkSystemCreates(ctx, in.Body) })
		if err != nil {
			return nil, err
		}
		so, err := a.systemOut(ctx, gw, s)
		if err != nil {
			return nil, err
		}
		so.Body.CapacityWarnings = warnings
		return &createSystemOutput{Body: so.Body}, nil
	})

	huma.Register(api, a.gated(withPlanLimitRefusal(api, huma.Operation{
		OperationID: "update-system",
		Extensions:  mcpExposed(),
		Method:      http.MethodPatch,
		Path:        "/systems/{name}",
		Summary:     "Update a system",
		Description: "Patches a system's label, standard, or system_type. The name is not patchable: renaming is the :rename custom method. Placement is not patchable either: relocating or re-parenting is the :move custom method, gated separately, because a placement change is an authorization act. The standard and system_type fields both follow the three-state convention: an omitted field is unchanged, an explicit empty string clears (a one-off system, an unclassified system), a name sets. A new standard declaring a slot name the system declares itself is a 409 naming the slot, since a slot name must mean one slot in a system. A standard change carries the system's staffing in the same transaction: each occupant of an inherited slot moves onto the new standard's slot of the same name when it is still a typed match and the slot has room, and is released otherwise (a released component stays a member; a released system stops being one, since the slot is what made it a member; a released service keeps its link). A service linked to the system then fills the one open slot of the new standard that asks for it. Clearing the standard releases every inherited assignment. Admission: a change to a standard whose calc rules the system does not already run carries them onto the calc tick, so when that takes a queue to its scale threshold or past it (the queue's scale_at on GET /platform/capacity: its measured target, or with none 80 percent, 60 for the rule evaluation pipeline's queues) the response carries capacity_warnings, and it is refused with a 409 (plan-limit-exceeded) only under a configured capacity.plan_limit it would exceed. Gated by system:update; read and update scopes drive the 404 versus 403 split.",
	}), "system", "update"), func(ctx context.Context, in *updateSystemInput) (*systemOutput, error) {
		update := func(ctx context.Context) (*storage.System, error) {
			s, err := gw.UpdateSystem(ctx, actorID(ctx), in.Name, storage.SystemPatch{
				Label: in.Body.Label,
				// Deliberately NOT emptyPtrToNil: that collapses an explicit "" into
				// "omitted", which would make clearing (declassify) impossible. The
				// storage layer reads "" as clear. Same for SystemTypeID.
				StandardID:   in.Body.StandardID,
				SystemTypeID: in.Body.SystemTypeID,
			}, a.scopeFor(ctx, "system", "read"), a.scopeFor(ctx, "system", "update"))
			if err != nil {
				return nil, mapSystemErr(err)
			}
			return s, nil
		}
		// The load a new standard adds, worked out from the system as the
		// caller reads it; one it cannot read adds none here and is left to
		// the update to refuse. Only an edit that adds load is admitted, and
		// that runs the update as a dry run first, so its scope answers before
		// the limit does (#3433).
		var delta capacity.Volume
		if adm.active() && in.Body.StandardID != nil && *in.Body.StandardID != "" {
			if cur, err := gw.GetSystem(ctx, in.Name, a.scopeFor(ctx, "system", "read")); err == nil {
				delta = adm.standardBindDelta(ctx, cur, *in.Body.StandardID)
			}
		}
		var (
			s        *storage.System
			warnings []capacityWarningBody
			err      error
		)
		if empty(delta) {
			s, err = update(ctx)
		} else {
			s, warnings, err = admitted(ctx, adm, update, func(ctx context.Context) ([]capacityWarningBody, error) { return adm.check(ctx, delta) })
		}
		if err != nil {
			return nil, err
		}
		out, err := a.systemOut(ctx, gw, s)
		if err != nil {
			return nil, err
		}
		out.Body.CapacityWarnings = warnings
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "move-system",
		Method:      http.MethodPost,
		Path:        "/systems/{name}:move",
		Summary:     "Move a system",
		Description: "Relocates and/or re-parents a system: at least one of location or parent is required (422 otherwise). Both follow the three-state convention (an omitted field is unchanged, an explicit empty string clears, a name sets). A reparent is scope-injected, and one that would put the system inside itself, or inside a system it already holds through parents and memberships at any depth, is a 422 naming both; clearing parent to root requires an all-scoped move grant. A separate act from update, and a separately grantable one (system:move), because a placement change is an authorization act, not a label edit: it moves a row out from under one grant's subtree and under another's. Recorded under its own audit verb, move, distinct from update. A relocate or a reparent recomputes location health at both ends (the place it left and the one it is at now), since a location counts a system only when no system around it is at that location too. A taken name at the destination is a 409. A move can RENAME the system: a platform-generated name is scoped to its placement bucket, so a move that changes the bucket re-mints the name and the ordinal in the destination. A move that changes no bucket, including a re-stated placement and a relocate of a parented system (a parent wins over a location), leaves the name alone, and an operator-typed name is never touched. Gated by system:move; read and move scopes drive the 404 versus 403 split, for the system moved and for the new parent alike (a parent the caller cannot read is the same 404 as one that does not exist), and the destination location resolves within the caller's location:read scope, because the move restamps the label from it: a destination outside that scope is refused (422). system:move has to hold at the destination too (403). A component that moves along and is in more than one system takes component:move on the components of every one of them (403, naming none). A move is refused (403) if it would give you a right, over anything that moves, that you do not hold now. The refusal names no row. What moves is this row, what is inside it, and the components in a system that moves.",
	}, "system", "move"), func(ctx context.Context, in *moveSystemInput) (*systemOutput, error) {
		if in.Body.Location == nil && in.Body.Parent == nil {
			return nil, huma.Error422UnprocessableEntity("move requires at least one of location or parent")
		}
		s, err := gw.MoveSystem(ctx, actorID(ctx), in.Name, storage.SystemMove{
			LocationName: in.Body.Location,
			ParentName:   in.Body.Parent,
			Match:        a.matchUse(ctx),
		}, a.scopeFor(ctx, "system", "read"), a.scopeFor(ctx, "system", "move"), a.scopeFor(ctx, "location", "read"))
		if err != nil {
			switch {
			case errors.Is(err, storage.ErrSystemExistsUnderParent):
				return nil, huma.Error409Conflict(fmt.Sprintf("a system named %q already exists under %q", systemMoverName(ctx, gw, a, in.Name), derefStr(in.Body.Parent)))
			case errors.Is(err, storage.ErrSystemExistsInLocation):
				return nil, huma.Error409Conflict(fmt.Sprintf("a system named %q already exists at %q", systemMoverName(ctx, gw, a, in.Name), derefStr(in.Body.Location)))
			case errors.Is(err, storage.ErrSystemExistsUnplaced):
				return nil, huma.Error409Conflict(fmt.Sprintf("an unplaced system named %q already exists", systemMoverName(ctx, gw, a, in.Name)))
			}
			return nil, mapSystemErr(err)
		}
		return a.systemOut(ctx, gw, s)
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "rename-system",
		Method:      http.MethodPost,
		Path:        "/systems/{name}:rename",
		Summary:     "Rename a system",
		Description: "Moves the system's name, the address an operator types and every external reference stores. A separate act from an update, and a separately grantable one, because it breaks bookmarks, runbooks, and integration config outside this system; inside it nothing breaks, since every reference holds the uuid. A taken name is a 409, an illegal or uuid-shaped one a 422. Gated by system:rename; read and rename scopes drive the 404 versus 403 split. With validate_only it runs every one of those checks against the real rows and rolls back, answering exactly as the rename would and writing nothing, so a form checks a typed name with the permission and scope the rename itself takes.",
	}, "system", "rename"), func(ctx context.Context, in *renameSystemInput) (*systemOutput, error) {
		s, err := gw.RenameSystem(ctx, actorID(ctx), in.Name, in.Body.Name,
			a.scopeFor(ctx, "system", "read"), a.scopeFor(ctx, "system", "rename"), in.Body.ValidateOnly)
		if err != nil {
			return nil, mapSystemErr(err)
		}
		return a.systemOut(ctx, gw, s)
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "reset-system-name",
		Method:      http.MethodPost,
		Path:        "/systems/{name}:resetName",
		Summary:     "Regenerate a system's name",
		Description: "Hands the pen back to the platform: regenerates the name from the system's current system_type and placement (the same rule a nameless create applies, the type's stem plus the lowest free ordinal, bare for the first of that stem in the placement) and marks it name_generated, whether or not it already was. An unclassified system is a 422: the stem lives on the system_type. Gated by system:rename, the same token :rename uses: it changes the name, exactly that permission's blast radius.",
	}, "system", "rename"), func(ctx context.Context, in *systemPathInput) (*systemOutput, error) {
		s, err := gw.ResetSystemName(ctx, actorID(ctx), in.Name,
			a.scopeFor(ctx, "system", "read"), a.scopeFor(ctx, "system", "rename"))
		if err != nil {
			return nil, mapSystemErr(err)
		}
		return a.systemOut(ctx, gw, s)
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "check-system-name",
		Method:      http.MethodPost,
		Path:        "/systems:checkName",
		Summary:     "Check a system name",
		Description: "Reports whether a proposed name is a valid slug and currently free within the given placement (parent wins over location; neither means the root/unplaced bucket). Advisory (Save is still gated by the unique constraint). Gated by system:update. It serves a create form; a rename form checks its name with :rename and validate_only. The parent resolves within the caller's system:read scope and the location within location:read, so a reference outside read answers exactly what a reference to nothing answers; availability itself counts every row in the bucket, readable or not, because the unique constraint does.",
	}, "system", "update"), func(ctx context.Context, in *checkNameInput) (*checkNameOutput, error) {
		out := &checkNameOutput{}
		if err := storage.ValidateName("system", in.Body.Name); err != nil {
			out.Body.Valid = false
			// A uuid passes the slug rule, so the generic reason would describe
			// exactly what the operator typed and explain nothing.
			if errors.Is(err, storage.ErrEntityNameIsUUID) {
				out.Body.Reason = "A name cannot be a uuid: that form is reserved for an entity's id."
			} else {
				out.Body.Reason = "Use lowercase letters, digits, and hyphens."
			}
			return out, nil
		}
		out.Body.Valid = true
		taken, err := gw.SystemNameTaken(ctx, in.Body.Name, in.Body.Parent, in.Body.Location,
			a.scopeFor(ctx, "system", "read"), a.scopeFor(ctx, "location", "read"))
		if err != nil {
			return nil, mapSystemErr(err)
		}
		out.Body.Available = !taken
		if taken {
			out.Body.Reason = "That name is already taken."
		}
		return out, nil
	})

	huma.Register(api, a.gated(withDeleteRefusal(api, removes(removalHard, huma.Operation{
		OperationID:   "delete-system",
		Method:        http.MethodDelete,
		Path:          "/systems/{name}",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Delete a system",
		Description:   "Deletes a system, refused (409) while it still has child systems or is still referenced elsewhere. The 409 lists what is in the way as blockers (kind, id, name, label), naming only rows the caller may read and counting the rest in blockers_hidden. Gated by system:delete; read and delete scopes drive the 404 versus 403 split. A component with no location of its own sits where its primary system does. A delete that leaves a member in one other system moves it, and is refused (403) if that would give you a right over it that you do not hold now. Connections belong to their components, so they stay when a system is deleted.",
	})), "system", "delete"), func(ctx context.Context, in *systemPathInput) (*struct{}, error) {
		if err := gw.DeleteSystem(ctx, actorID(ctx), in.Name,
			a.scopeFor(ctx, "system", "read"), a.scopeFor(ctx, "system", "delete")); err != nil {
			if e := a.variableInUse(ctx, gw, err); e != nil {
				return nil, e
			}
			return nil, a.deleteRefusal(ctx, gw, "system", in.Name, err, mapSystemErr(err))
		}
		return nil, nil
	})
}

// systemMoverName resolves ref back to the system's own name for a 409
// collision message; see componentMoverName's doc comment for the reasoning.
func systemMoverName(ctx context.Context, gw storage.Gateway, a *authenticator, ref string) string {
	if s, err := gw.GetSystem(ctx, ref, a.scopeFor(ctx, "system", "read")); err == nil {
		return s.Name
	}
	return ref
}

// ErrSystemRootOutOfScope and ErrSystemParentOutOfScope are the system tier's
// twins of ErrComponentRootOutOfScope and ErrComponentParentOutOfScope (#1499):
// a root create no grant admits, and a parent the caller can read but not place
// a system under. The parent refusal is reached only once the parent resolved
// inside the caller's system:read; one outside it is the 404 a missing parent
// gets (#1964).
const (
	ErrSystemRootOutOfScope   = "this create names no parent, so it would make a root system, and a root needs an all-scoped system:create grant or a location inside one of your location-scoped system:create grants. Name a parent inside your scope or a location your grants cover, or ask for a broader system:create grant."
	ErrSystemParentOutOfScope = "you can read this parent system, but it is outside the scope your grants let you place a system under (system:create for a create, system:move for a move). Name a parent inside that scope, or ask for a grant covering this one."
)

// mapSystemErr translates the gateway's system sentinels into HTTP status,
// mirroring locations.
func mapSystemErr(err error) error {
	if placeErr, ok := mapPlaceErr(err); ok {
		return placeErr
	}
	// More for a service to match takes update over what is added (#3760).
	if errors.Is(err, storage.ErrMatchScopeForbidden) {
		return huma.Error403Forbidden(err.Error())
	}
	if platErr, ok := mapPlatformErr(err); ok {
		return platErr
	}
	if refErr, ok := mapRefErr(err); ok {
		return refErr
	}
	if ordErr, ok := mapDraftedNameErr(err); ok {
		return ordErr
	}
	// A standard change onto a standard declaring a name the system declares
	// itself (#503).
	if msg, ok := slotCollisionMessage(err); ok {
		return huma.Error409Conflict(msg)
	}
	switch {
	case errors.Is(err, storage.ErrSystemNotFound):
		return huma.Error404NotFound("system not found")
	// Both wrap ErrSystemForbidden, so they are matched before it (#1499).
	case errors.Is(err, storage.ErrSystemRootForbidden):
		return huma.Error403Forbidden(ErrSystemRootOutOfScope)
	case errors.Is(err, storage.ErrParentSystemForbidden):
		return huma.Error403Forbidden(ErrSystemParentOutOfScope)
	case errors.Is(err, storage.ErrSystemForbidden):
		return huma.Error403Forbidden("forbidden")
	case errors.Is(err, storage.ErrReferenced):
		return huma.Error409Conflict("system is still referenced by another record")
	case errors.Is(err, storage.ErrSystemOccupied):
		return huma.Error409Conflict("system has child systems")
	case errors.Is(err, storage.ErrSystemExists):
		return huma.Error409Conflict("system name already exists")
	case errors.Is(err, storage.ErrEntityNameIsUUID):
		return huma.Error422UnprocessableEntity("system name may not be a uuid: that form is reserved for an entity's id")
	case errors.Is(err, storage.ErrInvalidEntityName):
		return huma.Error422UnprocessableEntity("invalid name")
	// A 404, and the one answer for a parent the caller cannot read too, so the
	// two cannot be told apart (#1964, ADR-1343).
	case errors.Is(err, storage.ErrParentSystemNotFound):
		return huma.Error404NotFound("parent system not found")
	case errors.Is(err, storage.ErrSystemCycle):
		return huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, storage.ErrUnknownStandard):
		return huma.Error422UnprocessableEntity("unknown standard")
	case errors.Is(err, storage.ErrUnknownSystemType):
		return huma.Error422UnprocessableEntity("unknown system_type")
	case errors.Is(err, storage.ErrSystemTypeRequiredForName):
		return errNoGeneratedName("a system with no system_type has no stem to generate a name from: supply a name, classify it, or :rename it before un-classifying it")
	case errors.Is(err, storage.ErrSystemTypeNoStem):
		return errNoGeneratedName("this system_type has no stem to generate a name from; supply a name explicitly, or fix the system_type catalog")
	case errors.Is(err, storage.ErrLocationNotFound):
		return huma.Error422UnprocessableEntity("location not found")
	default:
		return huma.Error500InternalServerError("system operation failed")
	}
}

// mapStandardErr translates the standard storage sentinels into HTTP status. An
// unknown parent is a 422; everything else falls through to the shared
// type-catalog mapping (not-found 404, duplicate 409, official read-only 422,
// in-use 409).
func mapStandardErr(err error) error {
	if errors.Is(err, storage.ErrParentStandardNotFound) {
		return huma.Error422UnprocessableEntity("standard references an unknown parent standard")
	}
	if errors.Is(err, storage.ErrStandardMapInvalid) {
		return huma.Error422UnprocessableEntity(err.Error())
	}
	return mapTypeErr(err, "standard")
}

// registerStandardRoutes wires the standard catalog CRUD surface, on the same
// pattern as products. A standard is not a bare type catalog: it carries a
// declared property contract (and later a slot set), so it is a Catalog entity
// gated by its own standard:read|create|update|delete rather than the inherited
// type:*. standard:read sits in the viewer read-floor (*:read), the mutations at
// the admin tier, exactly like product:*.
func registerStandardRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-standards",
		Method:      http.MethodGet,
		Path:        "/standards",
		Summary:     "List standards",
		Description: "Lists the standard catalog, ordered alphabetically by label. A standard is the contract a system is built to. Gated by standard:read.",
	}, "standard", "read"), func(ctx context.Context, _ *struct{}) (*listStandardsOutput, error) {
		items, err := gw.ListStandards(ctx)
		if err != nil {
			return nil, huma.Error500InternalServerError("list standards")
		}
		out := &listStandardsOutput{}
		out.Body.Standards = make([]standardBody, 0, len(items))
		for i := range items {
			out.Body.Standards = append(out.Body.Standards, toStandardBody(&items[i]))
		}
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID:   "create-standard",
		Method:        http.MethodPost,
		Path:          "/standards",
		DefaultStatus: http.StatusCreated,
		Summary:       "Create a standard",
		Description:   "Creates a custom (non-official) standard, optionally as a variant of another. Gated by standard:create.",
	}, "standard", "create"), func(ctx context.Context, in *createStandardInput) (*standardOutput, error) {
		st, err := gw.CreateStandard(ctx, actorID(ctx), storage.Standard{
			Name: in.Body.Name, Label: in.Body.Label,
			ParentStandardID: ptrOrNil(in.Body.ParentStandardID),
		})
		if err != nil {
			return nil, mapStandardErr(err)
		}
		return &standardOutput{Body: toStandardBody(st)}, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-standard",
		Method:      http.MethodGet,
		Path:        "/standards/{namespace}/{id}",
		Summary:     "Get a standard",
		Description: "Fetches a standard by id. Gated by standard:read.",
	}, "standard", "read"), func(ctx context.Context, in *standardPathInput) (*standardOutput, error) {
		st, err := gw.GetStandard(ctx, in.ID)
		if err != nil {
			return nil, mapStandardErr(err)
		}
		return &standardOutput{Body: toStandardBody(st)}, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "update-standard",
		Method:      http.MethodPatch,
		Path:        "/standards/{namespace}/{id}",
		Summary:     "Update a standard",
		Description: "Patches a custom standard's label, parent, label rule or map. The parent_standard_id field follows the three-state convention: an omitted field is unchanged, an explicit empty string clears it (a standalone standard), a handle or uuid sets it, and an unknown parent is a 422. Official standards are read-only (422). Gated by standard:update.",
	}, "standard", "update"), func(ctx context.Context, in *updateStandardInput) (*standardOutput, error) {
		st, err := gw.UpdateStandard(ctx, actorID(ctx), in.ID, storage.StandardPatch{
			Label: in.Body.Label,
			// Deliberately NOT emptyPtrToNil: that collapses an explicit "" into
			// "omitted", which would make clearing the parent impossible. The
			// storage layer reads "" as clear (#1189).
			ParentStandardID: in.Body.ParentStandardID,
			// A raw message keeps absent (nil slice) apart from JSON null
			// ("null" bytes): absent leaves the declaration, null clears it.
			Map: rawPatch(in.Body.Map),
		})
		if err != nil {
			return nil, mapStandardErr(err)
		}
		return &standardOutput{Body: toStandardBody(st)}, nil
	})

	huma.Register(api, a.gated(removes(removalHard, huma.Operation{
		OperationID:   "delete-standard",
		Method:        http.MethodDelete,
		Path:          "/standards/{namespace}/{id}",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Delete a standard",
		Description:   "Deletes a custom standard, refused if official (422) or still referenced by a system (409). Gated by standard:delete.",
	}), "standard", "delete"), func(ctx context.Context, in *standardPathInput) (*struct{}, error) {
		if err := gw.DeleteStandard(ctx, actorID(ctx), in.ID); err != nil {
			return nil, mapStandardErr(err)
		}
		return nil, nil
	})
}

// rawPatch adapts a raw JSON body field to the storage patch convention: an
// absent field (nil slice) becomes a nil pointer (leave unchanged); anything
// else, JSON null included, passes through for the write to interpret.
func rawPatch(raw json.RawMessage) *json.RawMessage {
	if len(raw) == 0 {
		return nil
	}
	return &raw
}
