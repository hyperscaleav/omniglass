package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// productBody is the wire shape of a product catalog row. A product ties the
// classification catalogs together: a vendor (who makes it), a driver (what
// talks to it), a kind, the component_type it is classified under (the
// taxonomy above product), an optional icon override, and an optional parent
// product. The catalog lists alphabetically by label.
type productBody struct {
	ID              string `json:"id" doc:"The product's uuid, the stable handle that survives a rename"`
	Name            string `json:"name" doc:"The name an operator reads and types; renameable"`
	Label           string `json:"label"`
	Vendor          string `json:"vendor,omitempty" doc:"The vendor's handle"`
	VendorID        string `json:"vendor_id,omitempty" doc:"The vendor's uuid; the stable form of vendor"`
	Driver          string `json:"driver,omitempty" doc:"The driver's handle"`
	DriverID        string `json:"driver_id,omitempty" doc:"The driver's uuid; the stable form of driver"`
	Kind            string `json:"kind" enum:"device,app,service"`
	ComponentType   string `json:"component_type" doc:"The component_type this product is classified under (mic, camera, ...); the taxonomy above product"`
	ComponentTypeID string `json:"component_type_id" doc:"The component_type's uuid; the stable form of component_type"`
	Icon            string `json:"icon,omitempty" doc:"A product-level icon override; unset inherits the component_type's icon"`
	LabelRule       string `json:"label_rule,omitempty" doc:"The label rule instances of this product get, the most specific tier; unset falls back to the component_type chain, then the global component rule"`
	ParentProduct   string `json:"parent_product,omitempty" doc:"The parent product's handle"`
	ParentProductID string `json:"parent_product_id,omitempty" doc:"The parent product's uuid; the stable form of parent_product"`
	Namespace       string `json:"namespace" doc:"The namespace the row lives in: builtin for the platform's shipped rows, local for the operator's (ADR-0318). Its address is /<collection>/{namespace}/{name}"`
	Official        bool   `json:"official"`
	// Set only on an update that sets a driver.
	CapacityWarnings []capacityWarningBody `json:"capacity_warnings,omitempty" doc:"On an update that sets a driver: the queues the driver's polls on every component of the product take to their scale threshold or past it (the queue's scale_at on GET /platform/capacity: its measured target, or with none 80 percent, 60 for the rule evaluation pipeline's queues), each with its utilization before and after and whether the figure is a lower bound. The update has landed. Absent when none does. Refused instead (409) only under a configured plan limit (capacity.plan_limit)"`
}

// derefStr reads an optional string pointer as its value, "" when nil, so the
// nullable vendor/driver/parent columns render as an omitted wire field.
func derefStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// ptrOrNil turns an empty wire string into a nil pointer so an omitted optional
// reference stores as SQL NULL rather than the empty string (which no FK
// target matches).
func ptrOrNil(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// emptyPtrToNil collapses a pointer to an empty string down to nil, so a PATCH
// that carries an optional reference as "" is read as "not provided" (coalesce
// keeps the current value) rather than an attempt to set the empty string, which
// no FK target matches. This keeps update consistent with create's ptrOrNil.
func emptyPtrToNil(p *string) *string {
	if p == nil || *p == "" {
		return nil
	}
	return p
}

func toProductBody(m *storage.Product) productBody {
	return productBody{
		ID: m.ID, Name: m.Name, Label: m.Label,
		Vendor: derefStr(m.VendorName), VendorID: derefStr(m.VendorID),
		Driver: derefStr(m.DriverName), DriverID: derefStr(m.DriverID),
		Kind:            m.Kind,
		ComponentType:   m.ComponentType,
		ComponentTypeID: m.ComponentTypeID,
		Icon:            derefStr(m.Icon),
		LabelRule:       derefStr(m.LabelRule),
		ParentProduct:   derefStr(m.ParentProductName), ParentProductID: derefStr(m.ParentProductID),
		Official: m.Official, Namespace: catalogNamespaceOf(m.Official),
	}
}

// listProductsInput narrows the catalog to the products whose contract declares
// a metric or a property (#2430, the metric and property drawers' used-by read).
// Both given means both declared. A name that names nothing matches nothing.
type listProductsInput struct {
	DeclaresMetric   string `query:"declares_metric" doc:"Only products whose contract declares this metric (name or uuid)"`
	DeclaresProperty string `query:"declares_property" doc:"Only products whose contract declares this property (name or uuid)"`
}

type listProductsOutput struct {
	Body struct {
		Products []productBody `json:"products"`
	}
}

type productPathInput struct {
	ID string `path:"id" doc:"The product, by name or uuid" example:"boreal-edge-55"`
}

type createProductInput struct {
	Body struct {
		CatalogCreateNamespace
		Name            string `json:"name" minLength:"1" maxLength:"100" pattern:"^[a-z0-9][a-z0-9-]*$" doc:"The name, unique within its namespace; renameable"`
		Label           string `json:"label" minLength:"1" doc:"What an operator reads in pickers and lists"`
		VendorID        string `json:"vendor_id,omitempty" doc:"The vendor, by handle or uuid"`
		DriverID        string `json:"driver_id,omitempty" doc:"The driver that talks to it, by handle or uuid"`
		Kind            string `json:"kind" enum:"device,app,service" doc:"What class of thing the product is. vm is retired (folded into app); required, no default, so every product states its class explicitly."`
		ComponentType   string `json:"component_type" minLength:"1" doc:"The component_type this product is classified under (mic, camera, ...), by name or uuid; every product must belong to a type in that tree. The generics (generic-device, generic-app, generic-service) fit anything not yet modeled more specifically."`
		Icon            string `json:"icon,omitempty" doc:"A product-level icon override; unset inherits the component_type's icon"`
		LabelRule       string `json:"label_rule,omitempty" doc:"A label rule, written in Go text/template, rendering the label of every component of this product, over a closed map of that component's facts (Name, Ordinal, TypeName, TypeAbbrev, Stem, ProductName, VendorName, LocationLabel, SystemTypeLabel) and the functions title, upper, lower, slug and words (words turns a kebab or snake name into the words in it, so {{title (words .Name)}} reads north-wing as North Wing). Omit to inherit the component_type chain's rule, then the global component rule. A rule that does not parse is refused here, 422."`
		ParentProductID string `json:"parent_product_id,omitempty" doc:"The parent product, by handle or uuid"`
	}
}

type updateProductInput struct {
	ID   string `path:"id" doc:"The product, by name or uuid" example:"boreal-edge-55"`
	Body struct {
		Label           *string `json:"label,omitempty" doc:"A new operator-facing label"`
		VendorID        *string `json:"vendor_id,omitempty" doc:"A new vendor, by handle or uuid; an empty string clears it"`
		DriverID        *string `json:"driver_id,omitempty" doc:"A new driver, by handle or uuid; an empty string clears it"`
		Kind            *string `json:"kind,omitempty" enum:"device,app,service" doc:"A new product class"`
		ComponentType   *string `json:"component_type,omitempty" doc:"Reclassifies the product to this component_type, by name or uuid; component_type is required, so this only reclassifies, it never clears"`
		Icon            *string `json:"icon,omitempty" doc:"A new icon override; an empty string clears it, so the product inherits its component_type's icon"`
		LabelRule       *string `json:"label_rule,omitempty" doc:"A new label rule; an empty string clears it, so components fall back to the component_type chain and then the global component rule. Refused with 422 if it does not parse."`
		ParentProductID *string `json:"parent_product_id,omitempty" doc:"A new parent product, by handle or uuid; an empty string clears it"`
	}
}

type productOutput struct {
	Body productBody
}

// validProductKind reports whether kind is one of the closed product-kind set
// (device/app/service; vm retired). The DB CHECK constraint enforces it too;
// this rejects a bad value at the edge with a clean 422 instead of a 500.
func validProductKind(kind string) bool {
	switch kind {
	case "device", "app", "service":
		return true
	}
	return false
}

// mapProductErr translates the product storage sentinels into HTTP status. An
// unknown vendor/driver/parent/component_type reference and an out-of-set
// kind are 422s; everything else falls through to the shared type-catalog
// mapping (not-found 404, duplicate 409, official read-only 422, in-use 409).
func mapProductErr(err error) error {
	// More for a service to match takes update over what is added (#3760).
	if errors.Is(err, storage.ErrMatchScopeForbidden) {
		return huma.Error403Forbidden(err.Error())
	}
	switch {
	case errors.Is(err, storage.ErrProductRefNotFound):
		return huma.Error422UnprocessableEntity("product references an unknown vendor, driver, parent, or component_type")
	case errors.Is(err, storage.ErrProductInvalidKind):
		return huma.Error422UnprocessableEntity("kind must be one of device, app, service")
	default:
		return mapTypeErr(err, "product")
	}
}

// registerProductRoutes wires the product catalog CRUD surface, on the same
// pattern as the vendor/driver catalogs. Gated by
// product:read|create|update|delete: product:read sits in the viewer read-floor
// (*:read), the mutations at the admin tier, exactly like vendor:*.
func registerProductRoutes(api huma.API, a *authenticator, gw storage.Gateway, adm *admission) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-products",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/products",
		Summary:     "List products",
		Description: "Lists the product catalog, ordered alphabetically by label. Each product carries its vendor, driver, kind, and component_type. declares_metric and declares_property narrow it to the products whose contract declares that key. Gated by product:read.",
	}, "product", "read"), func(ctx context.Context, in *listProductsInput) (*listProductsOutput, error) {
		items, err := gw.ListProducts(ctx)
		if in.DeclaresMetric != "" {
			items, err = declaringProducts(ctx, gw, items, err, "metric", in.DeclaresMetric)
		}
		if in.DeclaresProperty != "" {
			items, err = declaringProducts(ctx, gw, items, err, "property", in.DeclaresProperty)
		}
		if err != nil {
			return nil, huma.Error500InternalServerError("list products")
		}
		out := &listProductsOutput{}
		out.Body.Products = make([]productBody, 0, len(items))
		for i := range items {
			out.Body.Products = append(out.Body.Products, toProductBody(&items[i]))
		}
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID:   "create-product",
		Method:        http.MethodPost,
		Path:          "/products",
		DefaultStatus: http.StatusCreated,
		Summary:       "Create a product",
		Description:   "Creates a custom (non-official) product, classified under a component_type. kind and component_type are both required; kind refuses vm (retired, folded into app). Gated by product:create.",
	}, "product", "create"), func(ctx context.Context, in *createProductInput) (*productOutput, error) {
		if !validProductKind(in.Body.Kind) {
			return nil, huma.Error422UnprocessableEntity("kind must be one of device, app, service")
		}
		m, err := gw.CreateProduct(ctx, actorID(ctx), storage.Product{
			Name: in.Body.Name, Label: in.Body.Label,
			VendorID: ptrOrNil(in.Body.VendorID), DriverID: ptrOrNil(in.Body.DriverID),
			Kind: in.Body.Kind, ComponentType: in.Body.ComponentType, Icon: ptrOrNil(in.Body.Icon),
			LabelRule:       ptrOrNil(in.Body.LabelRule),
			ParentProductID: ptrOrNil(in.Body.ParentProductID),
		})
		if err != nil {
			return nil, mapProductErr(err)
		}
		return &productOutput{Body: toProductBody(m)}, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-product",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/products/{namespace}/{id}",
		Summary:     "Get a product",
		Description: "Fetches a product by its name or its uuid. Either form resolves, so `omniglass product get acme-soundbar` and the uuid are interchangeable. Gated by product:read.",
	}, "product", "read"), func(ctx context.Context, in *productPathInput) (*productOutput, error) {
		m, err := gw.GetProduct(ctx, in.ID)
		if err != nil {
			return nil, mapProductErr(err)
		}
		return &productOutput{Body: toProductBody(m)}, nil
	})

	huma.Register(api, a.gated(withPlanLimitRefusal(api, huma.Operation{
		OperationID: "update-product",
		Method:      http.MethodPatch,
		Path:        "/products/{namespace}/{id}",
		Summary:     "Update a product",
		Description: "Patches a custom product's label, vendor, driver, kind, component_type, icon, label rule, or parent. Each optional field follows the three-state string: omitted is unchanged, an empty string clears it, a value sets it, so a vendor, driver, parent, icon or label rule can be unset as well as changed. component_type is required, so an empty string on it is a 422 (a reclassify names a real type; it never clears). Official products are read-only (422). Admission: setting a driver gives every component of the product its polls, so the update is checked as that many attaches; the response carries capacity_warnings naming each queue it takes to its scale threshold (the queue's scale_at on GET /platform/capacity: its measured target, or with none 80 percent, 60 for the rule evaluation pipeline's queues), and it is refused with a 409 (plan-limit-exceeded) only under a configured capacity.plan_limit it would exceed. Gated by product:update.",
	}), "product", "update"), func(ctx context.Context, in *updateProductInput) (*productOutput, error) {
		if in.Body.Kind != nil && !validProductKind(*in.Body.Kind) {
			return nil, huma.Error422UnprocessableEntity("kind must be one of device, app, service")
		}
		update := func(ctx context.Context) (*storage.Product, error) {
			// The optional references pass straight through, never emptyPtrToNil:
			// an explicit "" is the clear (#260), which collapsing it to nil would
			// turn back into "unchanged".
			m, err := gw.UpdateProduct(ctx, actorID(ctx), in.ID, storage.ProductPatch{
				Label:    in.Body.Label,
				VendorID: in.Body.VendorID, DriverID: in.Body.DriverID,
				Kind: in.Body.Kind, ComponentType: in.Body.ComponentType, Icon: in.Body.Icon,
				LabelRule:       in.Body.LabelRule,
				ParentProductID: in.Body.ParentProductID,
				Match:           a.matchUse(ctx),
			})
			if err != nil {
				return nil, mapProductErr(err)
			}
			return m, nil
		}
		var (
			m        *storage.Product
			warnings []capacityWarningBody
			err      error
		)
		if in.Body.DriverID != nil && *in.Body.DriverID != "" {
			// Setting a driver is admitted, after a dry run of the update so
			// whatever it refuses answers first (#3433).
			m, warnings, err = admitted(ctx, adm, update, func(ctx context.Context) ([]capacityWarningBody, error) {
				return adm.checkProductDriver(ctx, in.ID, *in.Body.DriverID)
			})
		} else {
			m, err = update(ctx)
		}
		if err != nil {
			return nil, err
		}
		out := &productOutput{Body: toProductBody(m)}
		out.Body.CapacityWarnings = warnings
		return out, nil
	})

	huma.Register(api, a.gated(removes(removalHard, huma.Operation{
		OperationID:   "delete-product",
		Method:        http.MethodDelete,
		Path:          "/products/{namespace}/{id}",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Delete a product",
		Description:   "Deletes a custom product, refused if official (422) or still referenced by a component (409). Gated by product:delete.",
	}), "product", "delete"), func(ctx context.Context, in *productPathInput) (*struct{}, error) {
		if err := gw.DeleteProduct(ctx, actorID(ctx), in.ID); err != nil {
			return nil, mapProductErr(err)
		}
		return nil, nil
	})
}

// declaringProducts keeps the products of items whose contract declares the named
// key in lane, preserving items' order. prior carries an earlier step's error
// through so the chained calls in the list handler check it once.
func declaringProducts(ctx context.Context, gw storage.Gateway, items []storage.Product, prior error, lane, name string) ([]storage.Product, error) {
	if prior != nil {
		return nil, prior
	}
	declared, err := gw.ListProductsDeclaring(ctx, lane, name)
	if err != nil {
		return nil, err
	}
	ids := make(map[string]bool, len(declared))
	for i := range declared {
		ids[declared[i].ID] = true
	}
	kept := make([]storage.Product, 0, len(declared))
	for i := range items {
		if ids[items[i].ID] {
			kept = append(kept, items[i])
		}
	}
	return kept, nil
}
