package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The location type declared-property contract: what a location type exposes, so
// every location classified by it inherits the same set. The location-side mirror of
// the product and standard contracts, and the same shape: a contract line only
// names a catalog property and says how the type presents it (an optional
// default, whether an instance must set it); data_type and validation stay in the
// property catalog. The line is addressed by name, which makes the write a PUT
// upsert rather than a create/update pair.

type locationTypePropertyBody struct {
	PropertyTypeName string          `json:"property_type_name" doc:"The catalog property this location type declares"`
	PropertyTypeID   string          `json:"property_type_id" doc:"The catalog property's uuid, the stable form of property_type_name"`
	DefaultValue     json.RawMessage `json:"default_value,omitempty" doc:"The contract default, shape given by the property's data_type; omitted when the contract sets none"`
	Required         bool            `json:"required" doc:"Whether every location of this type must set the property"`
}

func toLocationTypePropertyBody(lp *storage.LocationTypeProperty) locationTypePropertyBody {
	return locationTypePropertyBody{
		PropertyTypeName: lp.PropertyTypeName,
		PropertyTypeID:   lp.PropertyTypeID,
		DefaultValue:     json.RawMessage(lp.DefaultValue),
		Required:         lp.Required,
	}
}

type listLocationTypePropertiesOutput struct {
	Body struct {
		Properties []locationTypePropertyBody `json:"properties"`
	}
}

type locationTypePropertyOutput struct {
	Body locationTypePropertyBody
}

// locationTypePropertyPathInput addresses one contract line by the location type
// and the property name (the pair the contract is unique on).
type locationTypePropertyPathInput struct {
	ID       string `path:"id" doc:"The location type, by name or uuid" example:"room"`
	Property string `path:"property" doc:"The property name"`
}

type setLocationTypePropertyInput struct {
	ID       string `path:"id" doc:"The location type, by name or uuid" example:"room"`
	Property string `path:"property" doc:"The property name"`
	Body     struct {
		DefaultValue any  `json:"default_value,omitempty" doc:"The contract default, validated against the property's data_type; omit for no default"`
		Required     bool `json:"required,omitempty" doc:"Whether every location of this type must set the property; defaults to false"`
	}
}

type patchLocationTypePropertyInput struct {
	ID       string `path:"id" doc:"The location type, by name or uuid" example:"building"`
	Property string `path:"property" doc:"The property name"`
	Body     contractPatchBody
}

// registerLocationTypePropertyRoutes wires the location type's declared-property
// contract. The catalog it hangs off is gated by location_type:*, so the
// contract keeps that permission story: the read rides the location_type:read
// viewer floor, the writes sit at location_type:update / location_type:delete.
// The writes do NOT consult the official flag (#703, ADR-0106): a contract line
// is a row in its own table rather than a column of the catalog row a fork
// covers, and nothing seeds one, so every line in this table is an operator's
// already. Refusing them on the four shipped types would have withdrawn the
// contract editor for the types a fleet actually uses.
func registerLocationTypePropertyRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-location-type-properties",
		Method:      http.MethodGet,
		Path:        "/location-types/{namespace}/{id}/properties",
		Summary:     "List a location type's declared properties",
		Description: "Lists the location type's declared-property contract (what every location of the type exposes), ordered by property name, each with its optional default and required flag. Gated by location_type:read.",
	}, "location_type", "read"), func(ctx context.Context, in *locationTypePathInput) (*listLocationTypePropertiesOutput, error) {
		items, err := gw.ListLocationTypeProperties(ctx, in.ID)
		if err != nil {
			return nil, mapLocationTypePropertyErr(err)
		}
		out := &listLocationTypePropertiesOutput{}
		out.Body.Properties = make([]locationTypePropertyBody, 0, len(items))
		for i := range items {
			out.Body.Properties = append(out.Body.Properties, toLocationTypePropertyBody(&items[i]))
		}
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "set-location-type-property",
		Method:      http.MethodPut,
		Path:        "/location-types/{namespace}/{id}/properties/{property_namespace}/{property}",
		Summary:     "Declare a property on a location type",
		Description: "Declares a catalog property on a location type, or revises the declaration in place (the line is addressed by name, so the write is idempotent). A shipped (official) type's contract is writable too: a contract line is a row in its own table and nothing seeds one, so every line is an operator's. An unknown type is a 404 and a property the catalog does not know is a 422, as is a default its property type refuses. Gated by location_type:update.",
	}, "location_type", "update"), func(ctx context.Context, in *setLocationTypePropertyInput) (*locationTypePropertyOutput, error) {
		def, err := encodePropertyJSON(in.Body.DefaultValue, "default_value")
		if err != nil {
			return nil, err
		}
		lp, err := gw.SetLocationTypeProperty(ctx, actorID(ctx), in.ID, storage.LocationTypePropertySpec{
			PropertyTypeName: in.Property,
			DefaultValue:     def,
			Required:         in.Body.Required,
		})
		if err != nil {
			return nil, mapLocationTypePropertyErr(err)
		}
		return &locationTypePropertyOutput{Body: toLocationTypePropertyBody(lp)}, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "patch-location-type-property",
		Method:      http.MethodPatch,
		Path:        "/location-types/{namespace}/{id}/properties/{property_namespace}/{property}",
		Summary:     "Change part of a declared property on a location type",
		Description: "Changes only the fields the body carries (or that update_mask names) on a line a location type already declares, and leaves the rest as they are. A shipped (official) type's line is writable too. A line the type does not declare is a 404, so this never declares one. Gated by location_type:update.",
	}, "location_type", "update"), func(ctx context.Context, in *patchLocationTypePropertyInput) (*locationTypePropertyOutput, error) {
		patch, def, required, err := contractPatch(in.Body)
		if err != nil {
			return nil, err
		}
		line, err := gw.SetLocationTypeProperty(ctx, actorID(ctx), in.ID, storage.LocationTypePropertySpec{
			PropertyTypeName: in.Property,
			DefaultValue:     def,
			Required:         required,
			Patch:            patch,
		})
		if err != nil {
			return nil, mapLocationTypePropertyErr(err)
		}
		return &locationTypePropertyOutput{Body: toLocationTypePropertyBody(line)}, nil
	})

	huma.Register(api, a.gated(removes(removalHard, huma.Operation{
		OperationID:   "delete-location-type-property",
		Method:        http.MethodDelete,
		Path:          "/location-types/{namespace}/{id}/properties/{property_namespace}/{property}",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Withdraw a property from a location type",
		Description:   "Removes one line from a location type's contract, a shipped (official) type's included, since nothing seeds a contract line; locations of the type keep any value they set for it, now off-contract. A property the type does not declare is a 404, and so is an unknown type. Gated by location_type:delete.",
	}), "location_type", "delete"), func(ctx context.Context, in *locationTypePropertyPathInput) (*struct{}, error) {
		if err := gw.DeleteLocationTypeProperty(ctx, actorID(ctx), in.ID, in.Property); err != nil {
			return nil, mapLocationTypePropertyErr(err)
		}
		return nil, nil
	})
}

// mapLocationTypePropertyErr translates the contract storage sentinels into HTTP
// status, mirroring the product contract: a property the catalog does not know is
// a 422 (the request names a property that does not exist), everything else falls
// through to the shared type-catalog mapping, of which these paths reach the
// not-found 404. They cannot reach its official read-only 422: the guard here is
// requireCatalogRow, which asks whether the type EXISTS and never who owns it
// (#703, ADR-0106).
func mapLocationTypePropertyErr(err error) error {
	if errors.Is(err, storage.ErrPropertyTypeNotFound) {
		return huma.Error422UnprocessableEntity("unknown property")
	}
	if errors.Is(err, storage.ErrPropertyValueInvalid) {
		return huma.Error422UnprocessableEntity(err.Error())
	}
	return mapTypeErr(err, "location_type property")
}
