package api

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

type componentBody struct {
	ID               string  `json:"id"`
	Name             string  `json:"name"`
	Label            string  `json:"label,omitempty"`
	ParentID         *string `json:"parent_id,omitempty" doc:"The parent component's id, the canonical handle; absent for a root component, and where the caller may not read the parent (component:read)"`
	Parent           *string `json:"parent,omitempty" doc:"The parent component's name, for display; absent for a root component. A caller who may not read the parent still sees its name and label, with no parent_id"`
	ParentLabel      string  `json:"parent_label,omitempty" doc:"The parent component's label; absent when it has none"`
	SystemID         *string `json:"system_id,omitempty" doc:"The primary system's id, the canonical handle; absent when it is in no system, and where the caller may not read the system (system:read)"`
	System           *string `json:"system,omitempty" doc:"Name of the component's primary system, its default when no system is named. A component may belong to several; read /components/{name}/memberships for each one. A caller who may not read the system still sees its name and label, with no system_id"`
	SystemLabel      string  `json:"system_label,omitempty" doc:"The primary system's label; absent when it has none"`
	ReportsOnOthers  bool    `json:"reports_on_others" doc:"True when this component manages or schedules anything, or did, so it may have reported values, events or log lines on others (the reported reads). A relationship that has ended still counts"`
	SystemCount      int     `json:"system_count" doc:"How many systems this component belongs to; more than one means it is shared."`
	LocationID       *string `json:"location_id,omitempty" doc:"The location's id, the canonical handle; absent when the component has no location of its own, and where the caller may not read the location (location:read)"`
	Location         *string `json:"location,omitempty" doc:"The location's name, for display; absent when the component has no location of its own. A caller who may not read the location still sees its name and label, with no location_id"`
	LocationLabel    string  `json:"location_label,omitempty" doc:"The location's label; absent when it has none"`
	LocationWithheld bool    `json:"location_withheld,omitempty" doc:"True when the component is placed at a location the caller may not read (location:read): location and location_label name it, above names every location over it, and location_id is absent"`
	// Only the component's own missing location, which its own row already says; it
	// names no component above it.
	LocationInherited bool             `json:"location_inherited,omitempty" doc:"True when the component has no location of its own and is where the nearest component above it with one is: above says where. Absent otherwise"`
	Above             []fleetAboveBody `json:"above,omitempty" doc:"Given only with location_withheld or location_inherited: every location above the component, outermost first and the one it sits at last. One the caller may not read is its name and label alone, with no id (ADR-3888)"`
	ProductID         *string          `json:"product_id,omitempty" doc:"The product (catalog SKU) this component is an instance of, if any; the stable handle that survives a rename."`
	Product           *string          `json:"product,omitempty" doc:"The product's name, for display; the form a body round-trips."`
	NameGenerated     bool             `json:"name_generated" doc:"Whether the platform picked this name (a server-side generator) rather than an operator typing it."`
	// The LABEL's pen (#682), read-only for the same reason name_generated is:
	// an operator claims it by writing label and returns it by clearing
	// label, so there is exactly one way to say who owns the label.
	LabelGenerated bool              `json:"label_generated" doc:"Whether the platform rendered this label from a label rule rather than an operator typing it. Read-only: write label to claim it, write an empty label to hand it back."`
	Path           string            `json:"path,omitempty" doc:"The dotted address (e.g. boi.17c.415a.$comp.display-1): derived from the component's own placement, never from a system it belongs to. Set on a GET or LIST response; empty on a create/update/move/rename/resetName response (refetch the row to see it)."`
	PathSegments   []string          `json:"path_segments,omitempty" doc:"path split on '.', accessors included, so the round trip through the resolver stays lossless."`
	Renders        *renderBody       `json:"renders,omitempty" doc:"Two display-only compact forms of path, dash and bare. Neither is accepted back by the resolver: stripping/compacting is lossy."`
	Actions        []string          `json:"actions,omitempty" doc:"The scope-aware actions the caller may perform on this row: create (a child), update, delete, and link (be an end of a relationship to another component, which takes update and command:issue on it); a UI hint, the server still enforces."`
	Placement      *placementBody    `json:"placement,omitempty" doc:"Who collects this component's unpinned endpoints, and where that came from (a binding on a component, a location or the platform, else the server by default). Set on a GET; an endpoint's own pin beats it and shows on the endpoint. Empty on a list and on a write response (refetch the row to see it)."`
	EffectiveTags  map[string]string `json:"effective_tags,omitempty" doc:"The resolved effective tags (key -> winning value) that cascade onto this component; for the Tags column. Provenance is in the effective-tags detail view."`
}

func toComponentBody(c *storage.Component) componentBody {
	return componentBody{
		ID: c.ID, Name: c.Name, Label: c.Label,
		ParentID: c.ParentID, Parent: c.ParentName, ParentLabel: c.ParentLabel, SystemID: c.PrimarySystemID, System: c.PrimarySystem, SystemLabel: c.PrimarySystemLabel, SystemCount: c.SystemCount, ReportsOnOthers: c.ReportsOnOthers, LocationID: c.LocationID, Location: c.LocationName, LocationLabel: c.LocationLabel, ProductID: c.ProductID, Product: c.ProductHandle,
		NameGenerated: c.NameGenerated, LabelGenerated: c.LabelGenerated,
		Path: c.Path, PathSegments: c.PathSegments, Renders: toRenderBody(c.Path, c.Renders),
	}
}

type listComponentsOutput struct {
	Body struct {
		Components    []componentBody `json:"components"`
		Total         int             `json:"total" doc:"How many components matched the filters, before limit capped the page. With no filter, how many the caller may read."`
		NextPageToken string          `json:"next_page_token,omitempty" doc:"Pass as page_token for the next page; absent on the last page"`
	}
}

// listComponentsInput is the optional narrowing of the component list (#2430):
// the catalog "used by" reads. Each filter names a catalog row by name or uuid
// and they combine as AND; a reference that names nothing matches nothing. The
// filters run over what the caller may already read, so scope is unchanged.
type listComponentsInput struct {
	Product       string `query:"product" doc:"Only components of this product (name or uuid)"`
	Driver        string `query:"driver" doc:"Only components of a product this driver serves (name or uuid)"`
	ComponentType string `query:"component_type" doc:"Only components of a product classified under exactly this component type (name or uuid)"`
	Limit         int    `query:"limit" minimum:"1" maximum:"1000" default:"1000" doc:"The most rows in the page (1 to 1000, default 1000). total still counts every match, so a fleet larger than a page is read by passing each next_page_token back."`
	PageToken     string `query:"page_token" doc:"The next_page_token of the previous page: resumes the same name-ordered list after it, with no row repeated or skipped by what changed in between"`
}

// productIDsMatching resolves the catalog filters of a fleet list to the set of
// product ids they admit, over the whole product catalog. ok is false when no
// filter was given (nothing to narrow by). A filter that names no row admits no
// product, so the list comes back empty rather than as an error.
func productIDsMatching(ctx context.Context, gw storage.Gateway, product, driver, componentType string) (set map[string]bool, ok bool, err error) {
	if product == "" && driver == "" && componentType == "" {
		return nil, false, nil
	}
	prods, err := gw.ListProducts(ctx)
	if err != nil {
		return nil, true, err
	}
	is := func(ref, name, id string) bool { return ref == "" || ref == name || ref == id }
	set = map[string]bool{}
	for i := range prods {
		p := &prods[i]
		if !is(product, p.Name, p.ID) {
			continue
		}
		if driver != "" && (p.DriverName == nil || p.DriverID == nil || !is(driver, *p.DriverName, *p.DriverID)) {
			continue
		}
		if !is(componentType, p.ComponentType, p.ComponentTypeID) {
			continue
		}
		set[p.ID] = true
	}
	return set, true, nil
}

type componentOutput struct {
	Body componentBody
}

// deletePreviewOutput is what a delete would take from other things, asked
// before it is confirmed (#3820).
type deletePreviewOutput struct {
	Body struct {
		ComponentsLosingHistory int    `json:"components_losing_history" doc:"How many other components hold history that this delete removes: values, events and log lines it reported about them, whether their relationship is live or ended. Every such component counts, also one you may not read, and none is named"`
		SystemsLosingHistory    int    `json:"systems_losing_history" doc:"The same for systems"`
		SystemsWithEmptySlot    int    `json:"systems_with_empty_slot" doc:"How many systems will have an empty slot: the component is a service that fills it through its link to the system, and nothing else is in it. Every such system counts, also one you may not read, and none is named"`
		Refusal                 string `json:"refusal,omitempty" doc:"Why the delete would be refused: some of those components and systems are outside what the caller may edit. It counts them and names none. Absent when the delete may go ahead"`
	}
}

func deletePreviewOf(n storage.HistoryLost) *deletePreviewOutput {
	out := &deletePreviewOutput{}
	out.Body.ComponentsLosingHistory, out.Body.SystemsLosingHistory = n.Components, n.Systems
	out.Body.SystemsWithEmptySlot = n.EmptySlots
	out.Body.Refusal = n.Outside.Reason()
	return out
}

type componentPathInput struct {
	Name string `path:"name" doc:"The component's name, or a dotted address (e.g. boi.17c.415a.$comp.display-1)"`
}

// createComponentInputBody is the single create's body, which the batch create
// (POST /components:batchCreate) takes as each of its requests.
type createComponentInputBody struct {
	// Name is optional (#627 Task 14): omit it and the platform mints
	// "<stem>-<n>" from the classified product's component_type, marking
	// name_generated. Supplied, it is validated exactly as before.
	Name     string  `json:"name,omitempty" minLength:"1" maxLength:"100" pattern:"^[a-z0-9][a-z0-9-]*$" doc:"Name, unique within its placement (the address; lowercase letters, digits, hyphens). Omit to have the platform generate one from the product's type."`
	Label    string  `json:"label,omitempty" doc:"What an operator reads; the name is the address"`
	Parent   *string `json:"parent,omitempty" doc:"Parent component name; omit for a root component"`
	System   *string `json:"system,omitempty" doc:"Primary system name this component belongs to. Naming one writes that system's membership, so it costs the system:update permission and resolves in that scope; omitted, the create costs component:create alone."`
	Location *string `json:"location,omitempty" doc:"Location name this component is placed at"`
	// Product is required: every component is an instance of a product (the
	// classification floor). It stays a pointer rather than a plain
	// required string so the handler can report a specific, actionable
	// message (naming the generics) instead of Huma's generic
	// missing-required-field text.
	Product *string `json:"product,omitempty" doc:"Product (catalog SKU) this component is an instance of, by name or uuid. Required: use a generic (generic-device, generic-app, generic-service) until a real product is modeled."`
	// ExpectedName is the create form's precondition (#702, and its
	// review). It carries the drafted NAME rather than the ordinal,
	// because the name is what the form showed and what the operator is
	// owed: it holds the stem, the suppression and the number together, so
	// a type edit under the open form invalidates the claim where a number
	// would have passed. It is still a precondition and NOT the name field:
	// the create leaves name empty, so the row stays name_generated and the
	// pen never moves. A pointer, so "absent" is the only spelling of no
	// expectation.
	ExpectedName *string `json:"expected_name,omitempty" minLength:"1" maxLength:"100" pattern:"^[a-z0-9][a-z0-9-]*$" doc:"The name a create form previewed (POST /components:renderLabel returns it). The create is refused with a 409 naming what it would produce instead, rather than silently landing a different name, if the number was taken or the type's stem moved while the form was open. It does not name the row (the platform still does, and the row is still name_generated): it only asserts what that name will be. Applies only when the platform names the row: sending it beside a name is a 422."`
}

type createComponentInput struct {
	Body createComponentInputBody
}

// updateComponentInput is the PATCH body. It deliberately carries no name: a
// rename is the :rename custom method, gated by component:rename. It carries no
// placement either (#627 Task 13): a move is the :move custom method, gated by
// component:move, because a placement change is an authorization act, not a
// label edit.
type updateComponentInput struct {
	Name string `path:"name" doc:"The component's name, or a dotted address (e.g. boi.17c.415a.$comp.display-1)"`
	Body struct {
		Label *string `json:"label,omitempty" doc:"A new operator-facing label"`
		// Product does NOT follow the house three-state convention: it is
		// required (the classification floor, every component is an instance
		// of a product), so it has no clear state. An omitted field is
		// unchanged and a name reclassifies, but an explicit empty string is a
		// 422, not a clear.
		Product *string `json:"product,omitempty" doc:"Re-classifies the component to this product (catalog SKU), by name or uuid. Required once set: an empty string is refused (422), not a clear. Explicitly-set property values persist; the new product's contract defaults follow."`
	}
}

// moveComponentInput is the :move body: at least one of Location or Parent is
// required (422 otherwise). Both follow the house three-state convention: an
// omitted field is unchanged, an explicit empty string clears, and a name sets.
// So they are pointers passed straight through (never emptyPtrToNil, which
// would collapse an intended clear).
type moveComponentInput struct {
	Name string `path:"name" doc:"The component's name, or a dotted address (e.g. boi.17c.415a.$comp.display-1)"`
	Body struct {
		Location *string `json:"location,omitempty" doc:"Relocates the component to this location name. An empty string clears its placement."`
		Parent   *string `json:"parent,omitempty" doc:"Re-parents the component within the component tree to this component name; cycle-guarded and scope-injected. An empty string makes it a root component (requires an all-scoped move grant)."`
	}
}

// renameComponentInput is the :rename body. The name rule lives here, in the
// contract, not only in the prose below it: the pattern and the ceiling are what
// the generated client, CLI, and JSONSchema enforce.
type renameComponentInput struct {
	Name string `path:"name" doc:"The component's current name, a dotted address, or its uuid"`
	Body struct {
		Name         string `json:"name" minLength:"1" maxLength:"100" pattern:"^[a-z0-9][a-z0-9-]*$" doc:"The new name, unique within its placement (lowercase letters, digits, hyphens)"`
		ValidateOnly bool   `json:"validate_only,omitempty" doc:"Run the rename's every check against the real rows and roll it back: the answer is exactly the rename's (the renamed row, or its refusal), and nothing is written. A console checks a typed name this way before it saves."`
	}
}

// errProductRequired is the 422 a component create returns when no product is
// named: the classification floor (every component is an instance of a
// product) is a hard requirement at the API, even though the storage layer
// falls back to generic-device for a direct-gateway caller (seed, devseed,
// tests) that skips it. Names the three generics so the message is
// immediately actionable.
const errProductRequired = "a component must be an instance of a product; name one, or use a generic (generic-device, generic-app, generic-service) until a real product is modeled"

// ErrSystemBindNeedsUpdate is the 403 a component create returns when it names a
// system and the caller does not hold system:update (#707). The system on a
// create is not a field on the component, it is the component's primary
// MEMBERSHIP, the row PUT /systems/{name}/members/{component} writes under
// system:update, so the create cannot be the cheaper way to write it.
//
// It names the permission rather than answering a bare "forbidden" because this
// message is what the CLI prints and what the console falls back to: a refusal an
// operator cannot act on sends them to an administrator with no ask. The second
// sentence is the recovery that does not need a grant at all, since creating the
// component and binding it later are separately authorized acts.
//
// Exported because the CLI's own test asserts this message reaches an operator's
// stdout. A copy of the string over there would go on passing while the API's
// wording drifted, which is the one thing that test exists to catch.
const ErrSystemBindNeedsUpdate = "creating a component into a system writes that system's membership, which requires system:update (the same permission PUT /systems/{name}/members/{component} requires). Create the component without a system, or ask for system:update."

// ErrSystemBindOutOfScope is the 403 for the OTHER half of the same gate: the
// caller holds system:update, but not over this system (#707 review). The
// permission and the scope are two independent layers and both are enforced, so
// both have to be sayable.
//
// It exists because the refusal it replaces was a lie. The bind used to resolve
// in the update scope alone, so a system outside it came back as the
// non-disclosing "system not found" (422), which a caller that had just read
// that system on the same screen could only read as a broken platform. Someone
// who reads the whole fleet and works at one location is exactly that caller.
//
// Naming the scope discloses nothing new, because this branch is reached only
// after the reference resolved inside the caller's own system:read scope: a
// caller that cannot see the row still gets the not-found.
const ErrSystemBindOutOfScope = "creating a component into a system writes that system's membership, and this system is outside the system:update scope your grants resolve to (the same scope PUT /systems/{name}/members/{component} resolves in). It is not missing: you can read it, but not write its membership. Create the component without a system, or ask for a system:update grant covering it."

// ErrComponentRootOutOfScope and ErrComponentParentOutOfScope are the two
// causes the component create's 403 used to fold into a bare "forbidden"
// (#1499), so a scoped technician refused on POST /components learns what to
// do next instead of retrying names against an identical body. Exported for
// the same reason ErrSystemBindNeedsUpdate is: the CLI's test asserts each
// reaches an operator's stdout.
//
// The root refusal names no row at all. The parent refusal names one, and is
// only ever returned once that parent resolved inside the caller's own
// component:read: a parent the caller cannot read is the 404 a parent that does
// not exist gets, word for word (#1964, ADR-1343). It covers a move as well as
// a create, since both place a component under the parent they name.
const (
	ErrComponentRootOutOfScope   = "this create names no parent, so it would make a root component, and a root needs an all-scoped component:create grant or a location inside one of your location-scoped component:create grants. Name a parent inside your scope or a location your grants cover, or ask for a broader component:create grant."
	ErrComponentParentOutOfScope = "you can read this parent component, but it is outside the scope your grants let you place a component under (component:create for a create, component:move for a move). Name a parent inside that scope, or ask for a grant covering this one."
)

// registerComponentRoutes wires the component CRUD surface, on the same pattern
// as locations and systems.
func registerComponentRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	registerLabelRecomputeRoutes(api, a, gw, "component", "/components")
	registerComponentLabelDraft(api, a, gw)
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-components",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/components",
		Summary:     "List components in scope",
		Description: "Lists the components the caller may read, each filtered to its scope subtree. Optional product, driver and component_type filters narrow to the components a catalog row classifies or a driver serves, and the list is paged: limit (default and most 1000) and the page_token each page returns step through it while total counts every match (the catalog drawers' used-by reads). Gated by component:read.",
	}, "component", "read"), func(ctx context.Context, in *listComponentsInput) (*listComponentsOutput, error) {
		comps, err := gw.ListComponents(ctx, a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, huma.Error500InternalServerError("list components")
		}
		if want, narrowed, err := productIDsMatching(ctx, gw, in.Product, in.Driver, in.ComponentType); err != nil {
			return nil, huma.Error500InternalServerError("list components")
		} else if narrowed {
			kept := comps[:0:0]
			for i := range comps {
				if comps[i].ProductID != nil && want[*comps[i].ProductID] {
					kept = append(kept, comps[i])
				}
			}
			comps = kept
		}
		total := len(comps)
		comps, nextToken, err := pageAfter(comps, func(c storage.Component) string { return c.ID }, in.PageToken, in.Limit)
		if err != nil {
			return nil, huma.Error400BadRequest("page_token names no component in this list any more; start again without it")
		}
		ids := make([]string, len(comps))
		for i := range comps {
			ids[i] = comps[i].ID
		}
		acts, err := a.rowActions(ctx, gw, "component", ids)
		if err != nil {
			return nil, huma.Error500InternalServerError("list components")
		}
		effTags, err := gw.EffectiveTags(ctx, "component", ids)
		if err != nil {
			return nil, huma.Error500InternalServerError("list components")
		}
		rows := make([]*storage.Component, len(comps))
		for i := range comps {
			rows[i] = &comps[i]
		}
		rel, err := a.relatedReadsFor(ctx, gw, componentRelated(rows...))
		if err != nil {
			return nil, huma.Error500InternalServerError("list components")
		}
		out := &listComponentsOutput{}
		out.Body.Total = total
		out.Body.NextPageToken = nextToken
		out.Body.Components = make([]componentBody, 0, len(comps))
		for i := range comps {
			b := rel.componentBody(&comps[i])
			b.Actions = acts[comps[i].ID]
			b.EffectiveTags = effTags[comps[i].ID]
			out.Body.Components = append(out.Body.Components, b)
		}
		if err := a.placeComponents(ctx, gw, rows, out.Body.Components); err != nil {
			return nil, err
		}
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-component",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/components/{name}",
		Summary:     "Get a component",
		Description: "Fetches a component by name within the caller's read scope. Out of scope is a non-disclosing 404. Gated by component:read.",
	}, "component", "read"), func(ctx context.Context, in *componentPathInput) (*componentOutput, error) {
		c, err := gw.GetComponent(ctx, in.Name, a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, mapComponentErr(err)
		}
		out, err := a.componentOut(ctx, gw, c)
		if err != nil {
			return nil, err
		}
		rp, err := gw.ResolvePlacement(ctx, c.ID, a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, mapOutpostBindingErr(err)
		}
		out.Body.Placement = toPlacementBody(&rp.Placement)
		if err := a.scrubPlacements(ctx, gw, out.Body.Placement); err != nil {
			return nil, err
		}
		return out, nil
	})

	huma.Register(api, a.conditionalGated(a.gated(huma.Operation{
		OperationID:   "create-component",
		Extensions:    cliExample(mcpExposed(), "omniglass component create --product generic-device --name lobby-display"),
		Method:        http.MethodPost,
		Path:          "/components",
		DefaultStatus: http.StatusCreated,
		Summary:       "Create a component",
		Description:   "Creates a component, optionally under a parent (a root needs an all-scoped grant, or a location inside the location subtree of a location-scoped component:create grant; a root with no location needs the all-scoped grant, and a root no grant admits is a 403 that says what would), bound to a system and a location, and classified by a product (required; naming a generic is fine until a real product is modeled). Gated by component:create. The parent resolves within the caller's component:read scope before its component:create scope: a parent the caller cannot read is the same 404 as one that does not exist, and one it can read but not create under is a 403 that says so. The location reference resolves within the caller's location:read scope, because the label this stores is rendered from it, and one outside that scope is refused (422) exactly as :renderLabel refuses to preview it. Naming a system additionally requires system:update, and resolves within that scope, because the component's primary membership is inserted from it: it is the same row the membership route writes, so the two paths cost the same permission. A system outside that scope is refused with a 403 naming it when the caller may read the system (denying its existence to someone who can GET it would be a lie) and with the non-disclosing 422 when the caller may not. A role on a system reaches the components in it, so a create that would give you a right over the component that you do not hold now is refused (403).",
	}, "component", "create"), "system", "update"), func(ctx context.Context, in *createComponentInput) (*componentOutput, error) {
		if in.Body.Product == nil || *in.Body.Product == "" {
			return nil, huma.Error422UnprocessableEntity(errProductRequired)
		}
		// The membership gate (#707), checked here and not in middleware because
		// middleware cannot see the body: a create that names no system writes no
		// membership and costs component:create alone.
		if in.Body.System != nil && *in.Body.System != "" && !a.allows(ctx, "system", "update") {
			return nil, huma.Error403Forbidden(ErrSystemBindNeedsUpdate)
		}
		c, err := gw.CreateComponent(ctx, actorID(ctx), storage.ComponentSpec{
			Name:         in.Body.Name,
			Label:        in.Body.Label,
			ParentName:   in.Body.Parent,
			SystemName:   in.Body.System,
			LocationName: in.Body.Location,
			ProductName:  in.Body.Product,
			ExpectedName: in.Body.ExpectedName,
			Match:        a.matchUse(ctx),
		}, a.scopeFor(ctx, "component", "read"), a.scopeFor(ctx, "component", "create"), a.scopeFor(ctx, "location", "read"),
			a.scopeFor(ctx, "system", "read"), a.scopeFor(ctx, "system", "update"))
		if err != nil {
			return nil, mapComponentErr(err)
		}
		return a.componentOut(ctx, gw, c)
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "update-component",
		Extensions:  mcpExposed(),
		Method:      http.MethodPatch,
		Path:        "/components/{name}",
		Summary:     "Update a component",
		Description: "Patches a component's label or product. The name is not patchable: renaming is the :rename custom method. Placement is not patchable either: relocating or re-parenting is the :move custom method, gated separately, because a placement change is an authorization act. Product is required, so it is unchanged when omitted and reclassified when named, but an explicit empty string is refused (422), not a clear. A product whose driver matches records to components and systems lets the component match what is at its location and below, or the whole fleet with no location, so setting one also needs system:update over that (403). Gated by component:update; read and update scopes drive the 404 versus 403 split.",
	}, "component", "update"), func(ctx context.Context, in *updateComponentInput) (*componentOutput, error) {
		if in.Body.Product != nil && *in.Body.Product == "" {
			return nil, huma.Error422UnprocessableEntity("product cannot be cleared; a component must always be an instance of a product")
		}
		c, err := gw.UpdateComponent(ctx, actorID(ctx), in.Name, storage.ComponentPatch{
			Label:       in.Body.Label,
			ProductName: in.Body.Product,
			Match:       a.matchUse(ctx),
		}, a.scopeFor(ctx, "component", "read"), a.scopeFor(ctx, "component", "update"))
		if err != nil {
			return nil, mapComponentErr(err)
		}
		return a.componentOut(ctx, gw, c)
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "move-component",
		Method:      http.MethodPost,
		Path:        "/components/{name}:move",
		Summary:     "Move a component",
		Description: "Relocates and/or re-parents a component: at least one of location or parent is required (422 otherwise). Both follow the three-state convention (an omitted field is unchanged, an explicit empty string clears, a name sets). A reparent is cycle-guarded and scope-injected; clearing parent to root requires an all-scoped move grant. A separate act from update, and a separately grantable one (component:move), because a placement change is an authorization act, not a label edit: it moves a row out from under one grant's subtree and under another's. Recorded under its own audit verb, move, distinct from update. Does not recompute health: a component's own health is purely its active alarms, unaffected by where it sits. A taken name at the destination is a 409. Gated by component:move; read and move scopes drive the 404 versus 403 split, for the component moved and for the new parent alike (a parent the caller cannot read is the same 404 as one that does not exist), and the destination location resolves within the caller's location:read scope, because the move restamps the label from it: a destination outside that scope is refused (422). A service whose driver matches records to components and systems matches what is at its location and below, and the whole fleet with no location, so a move that lets one match more also needs component:update and system:update over what is added (403). component:move has to hold at the destination too (403), and for a component in more than one system on the components of every one of them (403, naming none). A move is refused (403) if it would give you a right, over anything that moves, that you do not hold now. The refusal names no row. What moves is this component and every component inside it.",
	}, "component", "move"), func(ctx context.Context, in *moveComponentInput) (*componentOutput, error) {
		if in.Body.Location == nil && in.Body.Parent == nil {
			return nil, huma.Error422UnprocessableEntity("move requires at least one of location or parent")
		}
		c, err := gw.MoveComponent(ctx, actorID(ctx), in.Name, storage.ComponentMove{
			LocationName: in.Body.Location,
			ParentName:   in.Body.Parent,
			Secrets:      a.secretBind(ctx),
			Match:        a.matchUse(ctx),
		}, a.scopeFor(ctx, "component", "read"), a.scopeFor(ctx, "component", "move"), a.scopeFor(ctx, "location", "read"))
		if err != nil {
			switch {
			case errors.Is(err, storage.ErrComponentExistsUnderParent):
				return nil, huma.Error409Conflict(fmt.Sprintf("a component named %q already exists under %q", componentMoverName(ctx, gw, a, in.Name), derefStr(in.Body.Parent)))
			case errors.Is(err, storage.ErrComponentExistsInLocation):
				return nil, huma.Error409Conflict(fmt.Sprintf("a component named %q already exists at %q", componentMoverName(ctx, gw, a, in.Name), derefStr(in.Body.Location)))
			case errors.Is(err, storage.ErrComponentExistsUnplaced):
				return nil, huma.Error409Conflict(fmt.Sprintf("an unplaced component named %q already exists", componentMoverName(ctx, gw, a, in.Name)))
			}
			return nil, mapComponentErr(err)
		}
		return a.componentOut(ctx, gw, c)
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "rename-component",
		Method:      http.MethodPost,
		Path:        "/components/{name}:rename",
		Summary:     "Rename a component",
		Description: "Moves the component's name, the address an operator types and every external reference stores. A separate act from an update, and a separately grantable one, because it breaks bookmarks, runbooks, and integration config outside this system; inside it nothing breaks, since every reference holds the uuid. A taken name is a 409, an illegal or uuid-shaped one a 422. Gated by component:rename; read and rename scopes drive the 404 versus 403 split. With validate_only it runs every one of those checks against the real rows and rolls back, answering exactly as the rename would and writing nothing, so a form checks a typed name with the permission and scope the rename itself takes.",
	}, "component", "rename"), func(ctx context.Context, in *renameComponentInput) (*componentOutput, error) {
		c, err := gw.RenameComponent(ctx, actorID(ctx), in.Name, in.Body.Name,
			a.scopeFor(ctx, "component", "read"), a.scopeFor(ctx, "component", "rename"), in.Body.ValidateOnly)
		if err != nil {
			return nil, mapComponentErr(err)
		}
		return a.componentOut(ctx, gw, c)
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "reset-component-name",
		Method:      http.MethodPost,
		Path:        "/components/{name}:resetName",
		Summary:     "Regenerate a component's name",
		Description: "Hands the pen back to the platform: regenerates the name from the component's current type and placement (the same \"<stem>-<n>\" rule a nameless create applies) and marks it name_generated, whether or not it already was. Gated by component:rename, the same token :rename uses: it changes the name, exactly that permission's blast radius.",
	}, "component", "rename"), func(ctx context.Context, in *componentPathInput) (*componentOutput, error) {
		c, err := gw.ResetComponentName(ctx, actorID(ctx), in.Name,
			a.scopeFor(ctx, "component", "read"), a.scopeFor(ctx, "component", "rename"))
		if err != nil {
			return nil, mapComponentErr(err)
		}
		return a.componentOut(ctx, gw, c)
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "check-component-name",
		Method:      http.MethodPost,
		Path:        "/components:checkName",
		Summary:     "Check a component name",
		Description: "Reports whether a proposed name is a valid slug and currently free within the given placement (parent wins over location; neither means the unplaced/root bucket). Advisory (Save is still gated by the unique constraint). Gated by component:update. It serves a create form; a rename form checks its name with :rename and validate_only. The parent resolves within the caller's component:read scope and the location within location:read, so a reference outside read answers exactly what a reference to nothing answers; availability itself counts every row in the bucket, readable or not, because the unique constraint does.",
	}, "component", "update"), func(ctx context.Context, in *checkNameInput) (*checkNameOutput, error) {
		out := &checkNameOutput{}
		if err := storage.ValidateName("component", in.Body.Name); err != nil {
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
		taken, err := gw.ComponentNameTaken(ctx, in.Body.Name, in.Body.Parent, in.Body.Location,
			a.scopeFor(ctx, "component", "read"), a.scopeFor(ctx, "location", "read"))
		if err != nil {
			return nil, mapComponentErr(err)
		}
		out.Body.Available = !taken
		if taken {
			out.Body.Reason = "That name is already taken."
		}
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "preview-delete-component",
		Method:      http.MethodGet,
		Path:        "/components/{name}:previewDelete",
		Summary:     "Preview a component delete",
		Description: "Says what deleting the component would take from others, and deletes nothing. A service's delete takes everything it reported, also from the pages of the components and systems it was about. Counts those that hold some of it, and says when the delete would be refused because the caller may not edit some of them. Also counts the systems a service leaves with an empty slot. Gated by component:delete, with the delete's own 404 and 403, a component in more than one system included.",
	}, "component", "delete"), func(ctx context.Context, in *componentPathInput) (*deletePreviewOutput, error) {
		n, err := gw.PreviewDeleteComponent(ctx, in.Name, a.scopeFor(ctx, "component", "read"), a.scopeFor(ctx, "component", "delete"), a.edits(ctx))
		if err != nil {
			return nil, mapComponentErr(err)
		}
		return deletePreviewOf(n), nil
	})

	huma.Register(api, a.gated(withDeleteRefusal(api, removes(removalHard, huma.Operation{
		OperationID:   "delete-component",
		Method:        http.MethodDelete,
		Path:          "/components/{name}",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Delete a component",
		Description:   "Deletes a component, refused (409) while it still has child components, while it still owns endpoints (delete or reassign them first), or while it is still referenced elsewhere. Each slot it fills is left with the delete, and each is audited: a component leaves those of the systems it is in, and a service those it fills through its links. Everything it reported about other components and systems goes too, from their pages as well, whether their relationship is live or ended. What they reported themselves stays. To keep that history, end the relationships and keep the component. Ask GET /components/{name}:previewDelete how many that is. It takes component:update on each such component and system:update on each such system: with any outside the caller's scope the delete is refused (403), with a count and no names. The 409 lists what is in the way as blockers (kind, id, name, label), naming only rows the caller may read and counting the rest in blockers_hidden. A component in more than one system takes component:delete on the components of every one of them (403 otherwise, naming none). Gated by component:delete; read and delete scopes drive the 404 versus 403 split.",
	})), "component", "delete"), func(ctx context.Context, in *componentPathInput) (*struct{}, error) {
		if err := gw.DeleteComponent(ctx, actorID(ctx), in.Name,
			a.scopeFor(ctx, "component", "read"), a.scopeFor(ctx, "component", "delete"), a.edits(ctx)); err != nil {
			if e := a.variableInUse(ctx, gw, err); e != nil {
				return nil, e
			}
			return nil, a.deleteRefusal(ctx, gw, "component", in.Name, err, mapComponentErr(err))
		}
		return nil, nil
	})
}

// componentMoverName resolves ref (whatever form the caller addressed the
// move by: a bare name, a dotted address, or a uuid) back to the component's
// own name, for a 409 collision message that names the mover by what an
// operator actually reads rather than echoing the raw path reference. The
// move already failed and rolled back, so the row is unchanged; a fresh read
// within the caller's own read scope is safe (it discloses nothing the
// caller could not already read a moment ago) and falls back to ref itself if
// the lookup somehow misses, so the 409 still names something rather than
// producing an empty quote.
func componentMoverName(ctx context.Context, gw storage.Gateway, a *authenticator, ref string) string {
	if c, err := gw.GetComponent(ctx, ref, a.scopeFor(ctx, "component", "read")); err == nil {
		return c.Name
	}
	return ref
}

// componentEndpointsMessage words the occupied-by-endpoints 409 (#138): how many
// endpoints hold the component, and what to do about it. The count comes off the
// typed error; a bare sentinel (no count) falls back to the unnumbered wording.
func componentEndpointsMessage(err error) string {
	var occ *storage.ComponentHasEndpointsError
	if errors.As(err, &occ) {
		noun := "endpoints"
		if occ.Count == 1 {
			noun = "endpoint"
		}
		return fmt.Sprintf("component still owns %d %s: delete or reassign its endpoints first", occ.Count, noun)
	}
	return "component still owns endpoints: delete or reassign its endpoints first"
}

// matchUse is the caller's update scopes, for a component write that may give
// a service more to match (#3760).
func (a *authenticator) matchUse(ctx context.Context) storage.MatchUse {
	return storage.MatchUse{ComponentUpdate: a.scopeFor(ctx, "component", "update"), SystemUpdate: a.scopeFor(ctx, "system", "update")}
}

// edits is what the caller may edit, for a delete that takes history from other
// components and systems (#3820).
func (a *authenticator) edits(ctx context.Context) storage.Edits {
	return storage.Edits{Components: a.scopeFor(ctx, "component", "update"), Systems: a.scopeFor(ctx, "system", "update")}
}

func mapComponentErr(err error) error {
	if placeErr, ok := mapPlaceErr(err); ok {
		return placeErr
	}
	var outside storage.HistoryOutsideError
	if errors.As(err, &outside) {
		return huma.Error403Forbidden(outside.Reason())
	}
	// A move that would hand an attached secret to another collector takes
	// secret:bind over it (#3514).
	if errors.Is(err, storage.ErrSimAddressTaken) {
		return simAddressTakenByMove(err)
	}
	if errors.Is(err, storage.ErrSecretForbidden) {
		return huma.Error403Forbidden(strings.TrimPrefix(err.Error(), "storage: "))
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
	switch {
	case errors.Is(err, storage.ErrComponentNotFound):
		return huma.Error404NotFound("component not found")
	// Both wrap ErrComponentForbidden, so they are matched before it (#1499).
	case errors.Is(err, storage.ErrComponentRootForbidden):
		return huma.Error403Forbidden(ErrComponentRootOutOfScope)
	case errors.Is(err, storage.ErrParentComponentForbidden):
		return huma.Error403Forbidden(ErrComponentParentOutOfScope)
	case errors.Is(err, storage.ErrComponentForbidden):
		return huma.Error403Forbidden("forbidden")
	case errors.Is(err, storage.ErrComponentOccupied):
		return huma.Error409Conflict("component has child components")
	case errors.Is(err, storage.ErrComponentHasEndpoints):
		return huma.Error409Conflict(componentEndpointsMessage(err))
	case errors.Is(err, storage.ErrReferenced):
		return huma.Error409Conflict("component is still referenced by another record")
	case errors.Is(err, storage.ErrComponentExists):
		return huma.Error409Conflict("component name already exists")
	case errors.Is(err, storage.ErrEntityNameIsUUID):
		return huma.Error422UnprocessableEntity("component name may not be a uuid: that form is reserved for an entity's id")
	case errors.Is(err, storage.ErrInvalidEntityName):
		return huma.Error422UnprocessableEntity("invalid name")
	// A 404, and the one answer for a parent the caller cannot read too, so the
	// two cannot be told apart (#1964, ADR-1343).
	case errors.Is(err, storage.ErrParentComponentNotFound):
		return huma.Error404NotFound("parent component not found")
	case errors.Is(err, storage.ErrComponentCycle):
		return huma.Error422UnprocessableEntity("cannot move a component under itself or a descendant")
	// Before ErrSystemNotFound, and a 403 rather than a 422: the reference is
	// well formed and names a row the caller can read, so what is wrong is the
	// caller's authority over it, not the request body.
	case errors.Is(err, storage.ErrSystemBindForbidden):
		return huma.Error403Forbidden(ErrSystemBindOutOfScope)
	case errors.Is(err, storage.ErrSystemNotFound):
		return huma.Error422UnprocessableEntity("system not found")
	case errors.Is(err, storage.ErrLocationNotFound):
		return huma.Error422UnprocessableEntity("location not found")
	case errors.Is(err, storage.ErrProductNotFound):
		return huma.Error422UnprocessableEntity("product not found")
	case errors.Is(err, storage.ErrComponentTypeNoStem):
		return errNoGeneratedName("this product's component_type has no stem to generate a name from; supply a name explicitly, or fix the component_type catalog")
	default:
		return huma.Error500InternalServerError("component operation failed")
	}
}

// componentsDefaultPage is the page GET /components returns when the caller
// names no limit (#2942), and its ceiling: a fleet-wide list is read a page at
// a time, with total saying how many pages there are.
const componentsDefaultPage = 1000

// errStalePageToken is a page_token that names a row the list no longer holds
// (it was deleted, or the token is not one this list handed out).
var errStalePageToken = errors.New("page token names no row of this list")

// pageAfter is the page of at most limit rows that follows the row the token
// names (the first page when the token is empty), and the token for the page
// after it ("" on the last). A token is the id of the last row of the page
// before it, so a row created or removed between two reads neither repeats nor
// skips a row the way an offset would.
func pageAfter[T any](rows []T, id func(T) string, token string, limit int) (page []T, next string, err error) {
	from := 0
	if token != "" {
		raw, derr := base64.RawURLEncoding.DecodeString(token)
		if derr != nil {
			return nil, "", errStalePageToken
		}
		from = -1
		for i := range rows {
			if id(rows[i]) == string(raw) {
				from = i + 1
				break
			}
		}
		if from < 0 {
			return nil, "", errStalePageToken
		}
	}
	to := min(from+max(limit, 0), len(rows))
	page = rows[from:to]
	if to < len(rows) && len(page) > 0 {
		next = base64.RawURLEncoding.EncodeToString([]byte(id(page[len(page)-1])))
	}
	return page, next, nil
}
