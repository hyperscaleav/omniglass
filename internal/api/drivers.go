package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// driverBody is the wire shape of a driver catalog row. The catalog lists
// alphabetically by label, like vendor.
type driverBody struct {
	ID              string          `json:"id" doc:"The driver's uuid, the stable handle that survives a rename"`
	Name            string          `json:"name" doc:"The name an operator reads and types; renameable"`
	Label           string          `json:"label"`
	Version         string          `json:"version,omitempty"`
	Namespace       string          `json:"namespace" doc:"The namespace the row lives in: builtin for the platform's shipped rows, local for the operator's (ADR-0318). Its address is /<collection>/{namespace}/{name}"`
	Official        bool            `json:"official"`
	Spec            json.RawMessage `json:"spec,omitempty" doc:"The declarative spec body (#813): transports, inputs, poll functions, listeners, command bindings. Absent on a stub that cannot be attached yet"`
	Stars           []driverKeyBody `json:"stars" doc:"The keys the driver stars, worth seeing at a glance (#3069), in the spec's declared order, each resolved along the search path. Derived from the spec on read; empty when it stars nothing"`
	Identity        []driverKeyBody `json:"identity" doc:"The keys that say which component one is (#4039), such as a serial number, in the spec's declared order, each resolved along the search path. Derived from the spec on read. When the spec lists none, these are the default, and identity_default says so"`
	IdentityDefault bool            `json:"identity_default" doc:"True when the driver lists no identity, so identity is the default: the serial number, then the hostname, or the IP address when there is no hostname. A driver's own list replaces the default and never adds to it"`
}

// driverKeyBody is one key of a driver's stars or identity as a reader sees it:
// the key, and the lane and namespace the search path resolves it to (ADR-0318).
type driverKeyBody struct {
	Key       string `json:"key" doc:"The key, spelled as the spec's emits spell it; it covers every instance"`
	Lane      string `json:"lane" enum:"metric,property" doc:"The lane the key resolves to"`
	Namespace string `json:"namespace" doc:"The namespace of the catalog row the key resolves to: local shadows builtin"`
	InsteadOf string `json:"instead_of,omitempty" doc:"On a key of the default identity, the key it stands in for: it shows only when that one has no value"`
}

func toDriverBody(d *storage.Driver, lists driver.KeyLists) driverBody {
	body := driverBody{
		ID: d.ID, Name: d.Name, Label: d.Label, Version: d.Version, Official: d.Official, Namespace: catalogNamespaceOf(d.Official),
		Spec:     json.RawMessage(d.Spec),
		Stars:    toDriverKeyBodies(lists.Stars),
		Identity: toDriverKeyBodies(lists.Identity), IdentityDefault: lists.IdentityDefault,
	}
	return body
}

func toDriverKeyBodies(keys []driver.ListedKey) []driverKeyBody {
	out := make([]driverKeyBody, 0, len(keys))
	for _, k := range keys {
		out = append(out, driverKeyBody{Key: k.Key, Lane: k.Lane, Namespace: k.Namespace, InsteadOf: k.InsteadOf})
	}
	return out
}

// driverOut is one driver's body with its key lists resolved. It answers a write
// that has already landed, so a failure to resolve them reads as none
// (and is logged) rather than turning a committed write into a 500.
func driverOut(ctx context.Context, gw storage.Gateway, d *storage.Driver) (*driverOutput, error) {
	lists, err := gw.DriverKeyLists(ctx, []storage.Driver{*d})
	if err != nil {
		slog.Warn("driver: resolve stars and identity", "driver", d.Name, "error", err)
	}
	return &driverOutput{Body: toDriverBody(d, lists[d.ID])}, nil
}

type listDriversOutput struct {
	Body struct {
		Drivers []driverBody `json:"drivers"`
	}
}

type driverPathInput struct {
	ID string `path:"id" doc:"The driver, by name or uuid" example:"snmp-generic"`
}

type createDriverInput struct {
	Body struct {
		CatalogCreateNamespace
		Name    string          `json:"name" minLength:"1" maxLength:"100" pattern:"^[a-z0-9][a-z0-9-]*$" doc:"The name, unique within its namespace; renameable"`
		Label   string          `json:"label" minLength:"1" doc:"What an operator reads in pickers and lists"`
		Version string          `json:"version,omitempty" doc:"A free-form version string, e.g. 1.0.0"`
		Spec    json.RawMessage `json:"spec,omitempty" doc:"The declarative spec body; validated against the catalogs, and a spec that fails validation refuses the write (422)"`
	}
}

type updateDriverInput struct {
	ID   string `path:"id" doc:"The driver, by name or uuid" example:"snmp-generic"`
	Body struct {
		Label   *string         `json:"label,omitempty" doc:"A new operator-facing label"`
		Version *string         `json:"version,omitempty" doc:"A new version string, e.g. 1.0.1"`
		Spec    json.RawMessage `json:"spec,omitempty" doc:"A replacement spec body; validated like the create's, refused with a 422 when it cannot be interpreted"`
	}
}

type driverOutput struct {
	Body driverBody
}

// registerDriverRoutes wires the driver catalog CRUD surface, on the same
// pattern as the vendor and component/location/system type catalogs. Gated by
// driver:read|create|update|delete: driver:read sits in the viewer read-floor
// (*:read), the mutations at the admin tier, exactly like type:*.
func registerDriverRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-drivers",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/drivers",
		Summary:     "List drivers",
		Description: "Lists the driver catalog, ordered alphabetically by label. Populates the driver picker on the product form. Gated by driver:read.",
	}, "driver", "read"), func(ctx context.Context, _ *struct{}) (*listDriversOutput, error) {
		drivers, err := gw.ListDrivers(ctx)
		if err != nil {
			return nil, huma.Error500InternalServerError("list drivers")
		}
		lists, err := gw.DriverKeyLists(ctx, drivers)
		if err != nil {
			return nil, huma.Error500InternalServerError("resolve driver stars and identity")
		}
		out := &listDriversOutput{}
		out.Body.Drivers = make([]driverBody, 0, len(drivers))
		for i := range drivers {
			out.Body.Drivers = append(out.Body.Drivers, toDriverBody(&drivers[i], lists[drivers[i].ID]))
		}
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID:   "create-driver",
		Extensions:    mcpExposed(),
		Method:        http.MethodPost,
		Path:          "/drivers",
		DefaultStatus: http.StatusCreated,
		Summary:       "Create a driver",
		Description:   "Creates a custom (non-official) driver. Gated by driver:create.",
	}, "driver", "create"), func(ctx context.Context, in *createDriverInput) (*driverOutput, error) {
		d, err := gw.CreateDriver(ctx, actorID(ctx), storage.Driver{
			Name: in.Body.Name, Label: in.Body.Label, Version: in.Body.Version,
			Spec: []byte(in.Body.Spec),
		})
		if err != nil {
			return nil, mapDriverErr(err)
		}
		return driverOut(ctx, gw, d)
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-driver",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/drivers/{namespace}/{id}",
		Summary:     "Get a driver",
		Description: "Fetches a driver by id. Gated by driver:read.",
	}, "driver", "read"), func(ctx context.Context, in *driverPathInput) (*driverOutput, error) {
		d, err := gw.GetDriver(ctx, in.ID)
		if err != nil {
			return nil, mapTypeErr(err, "driver")
		}
		return driverOut(ctx, gw, d)
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "update-driver",
		Extensions:  mcpExposed(),
		Method:      http.MethodPatch,
		Path:        "/drivers/{namespace}/{id}",
		Summary:     "Update a driver",
		Description: "Patches a custom driver's label, version or spec. Official drivers are read-only (422). A spec edit that changes the driver's collector moves its endpoints, and takes secret:bind on the secrets they carry (403 without it). Gated by driver:update.",
	}, "driver", "update"), func(ctx context.Context, in *updateDriverInput) (*driverOutput, error) {
		d, err := gw.UpdateDriver(ctx, actorID(ctx), in.ID, storage.DriverPatch{
			Label: in.Body.Label, Version: in.Body.Version, Spec: []byte(in.Body.Spec),
			Use: a.secretBind(ctx), Match: a.matchUse(ctx),
		})
		if err != nil {
			return nil, mapDriverErr(err)
		}
		return driverOut(ctx, gw, d)
	})

	huma.Register(api, a.gated(removes(removalHard, huma.Operation{
		OperationID:   "delete-driver",
		Method:        http.MethodDelete,
		Path:          "/drivers/{namespace}/{id}",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Delete a driver",
		Description:   "Deletes a custom driver, refused if official (422). Gated by driver:delete.",
	}), "driver", "delete"), func(ctx context.Context, in *driverPathInput) (*struct{}, error) {
		if err := gw.DeleteDriver(ctx, actorID(ctx), in.ID); err != nil {
			return nil, mapTypeErr(err, "driver")
		}
		return nil, nil
	})
}

// mapDriverErr layers the spec write gate over the catalog mapper: a spec
// that fails validation is a 422 carrying the fault by name, so an author
// fixes the spec rather than reading a generic refusal.
func mapDriverErr(err error) error {
	// More for a service to match takes update over what is added (#3760).
	if errors.Is(err, storage.ErrMatchScopeForbidden) {
		return huma.Error403Forbidden(err.Error())
	}
	if errors.Is(err, storage.ErrSpecInvalid) {
		return huma.Error422UnprocessableEntity(strings.TrimPrefix(err.Error(), "storage: "))
	}
	if errors.Is(err, storage.ErrSecretForbidden) {
		return huma.Error403Forbidden(strings.TrimPrefix(err.Error(), "storage: "))
	}
	if errors.Is(err, storage.ErrSimAddressTaken) {
		return simAddressTakenByMove(err)
	}
	return mapTypeErr(err, "driver")
}
