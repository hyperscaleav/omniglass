package storage

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
)

// Testing a device before it is saved (#3871): the add-a-component page runs
// the driver's polls against the device it describes, through the outpost the
// device would be collected by, before any component or endpoint row exists.
// It is the driver preview's dry run (planPreviewTx), reached by the rights a
// create takes rather than by driver:preview: the caller must be able to make
// the component and its endpoint where they would sit. Nothing is written but
// the audit rows the preview writes.

// ErrComponentTestForbidden marks a test of a component the caller could not
// create where it would sit, or whose endpoint it could not attach there.
var ErrComponentTestForbidden = errors.New("storage: component test forbidden")

// ComponentTestInput is a test asked for: what the add-a-component form holds.
// Location is where the component would sit (name or id; empty for none).
// Product is optional; with no driver named, its driver is the one tested.
// Outpost pins the collector as an endpoint create's pin does; empty takes
// what the location gives. The scopes are the caller's.
type ComponentTestInput struct {
	Location        string
	Product         string
	Driver          string
	Outpost         string
	Inputs          map[string]string
	Polls           []string
	ComponentCreate scope.Set
	EndpointCreate  scope.Set
	LocationRead    scope.Set
	Secrets         SecretUse
}

// PlanComponentTest plans a test of a component not yet made: the place
// checked against the caller's component:create and endpoint:create scopes
// (as a create of a root component and its endpoint would check it), the
// driver chosen, the outpost picked as the endpoint create would pick it, and
// then the preview's own plan on that outpost. An endpoint the server would
// collect is refused (ErrPreviewUnsupported): a test before saving runs only
// on an outpost.
func (p *PG) PlanComponentTest(ctx context.Context, actorID string, in ComponentTestInput) (*PreviewPlan, error) {
	if p.secret == nil {
		return nil, ErrNoSecretProvider
	}
	located := in.Location != ""
	if !rootPlaceable(in.ComponentCreate, located) {
		return nil, fmt.Errorf("%w: adding a component here needs component:create at its location", ErrComponentTestForbidden)
	}
	if !rootPlaceable(in.EndpointCreate, located) {
		return nil, fmt.Errorf("%w: adding a component here needs endpoint:create at its location", ErrComponentTestForbidden)
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin component test: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var locationID, locationName string
	if located {
		loc, err := resolvePlacementRef(ctx, tx, locationConfig, in.Location, in.LocationRead)
		if err != nil {
			return nil, err
		}
		locationID, locationName = loc.ID, loc.Name
		for _, c := range []struct {
			set  scope.Set
			perm string
		}{{in.ComponentCreate, "component:create"}, {in.EndpointCreate, "endpoint:create"}} {
			ok, err := placeAdmits(ctx, tx, locationID, c.set)
			if err != nil {
				return nil, err
			}
			if !ok {
				return nil, fmt.Errorf("%w: adding a component at %s needs %s there", ErrComponentTestForbidden, locationName, c.perm)
			}
		}
	}

	driverRef := in.Driver
	if in.Product != "" {
		var productDriver *string
		err := tx.QueryRow(ctx, `select driver_id::text from `+refRows("product", in.Product)+` product where `+catalogRefCol(in.Product)+` = $1`, in.Product).Scan(&productDriver)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrProductNotFound
		} else if err != nil {
			return nil, fmt.Errorf("storage: resolve product %q: %w", in.Product, err)
		}
		if driverRef == "" && productDriver != nil {
			driverRef = *productDriver
		}
	}
	if driverRef == "" {
		return nil, fmt.Errorf("%w: name a driver, or a product that has one", ErrAttachInvalid)
	}
	d, err := loadDriverRef(ctx, tx, driverRef)
	if err != nil {
		return nil, err
	}
	n, err := testCollector(ctx, tx, in.Outpost, locationID, d.ID)
	if err != nil {
		return nil, err
	}
	note := map[string]any{"for": "component test"}
	if locationName != "" {
		note["location"] = locationName
	}
	plan, err := p.planPreviewTx(ctx, tx, actorID, n, PreviewInput{
		Outpost: n.Name, Driver: d.ID, Inputs: in.Inputs, Polls: in.Polls, Secrets: in.Secrets,
	}, note)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit component test: %w", err)
	}
	return plan, nil
}

// testCollector is the outpost a new endpoint would be collected by, picked as
// an endpoint create picks it: the pin when one is named, else the server when
// the driver says so, else the nearest binding at or above the location (the
// platform's with no location). An endpoint the server would collect cannot be
// tested before it is saved.
func testCollector(ctx context.Context, tx pgx.Tx, pin, locationID, driverID string) (*Outpost, error) {
	var outpostID *string
	if pin != "" {
		id, err := endpointOutpostID(ctx, tx, &pin)
		if err != nil {
			return nil, err
		}
		outpostID = id
	} else {
		var server bool
		if err := tx.QueryRow(ctx, `select coalesce(collector = 'server', false) from driver where id = $1`, driverID).Scan(&server); err != nil {
			return nil, fmt.Errorf("storage: read a driver's collector: %w", err)
		}
		if server {
			return nil, fmt.Errorf("%w: this driver is collected by the server, and a test before saving runs only on an outpost; add it, then test it", ErrPreviewUnsupported)
		}
		var err error
		if locationID == "" {
			err = tx.QueryRow(ctx, `select outpost_id::text from outpost_binding where owner_kind = 'platform'`).Scan(&outpostID)
		} else {
			err = tx.QueryRow(ctx, `select outpost_id::text from location_placement_for(array[$1::uuid])`, locationID).Scan(&outpostID)
		}
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("storage: read the placement a location gives: %w", err)
		}
	}
	if outpostID == nil {
		return nil, fmt.Errorf("%w: no outpost is set for this location, so the server would collect it, and a test before saving runs only on an outpost; add it, then test it", ErrPreviewUnsupported)
	}
	n, err := scanOutpost(tx.QueryRow(ctx, `select `+outpostCols+` from outpost where user_id = $1`, *outpostID))
	if err != nil {
		return nil, fmt.Errorf("storage: read the outpost for a component test: %w", err)
	}
	return n, nil
}
