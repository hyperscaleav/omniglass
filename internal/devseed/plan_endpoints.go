package devseed

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/transport"
	"github.com/hyperscaleav/omniglass/sim/component"
	"github.com/hyperscaleav/omniglass/sim/impair"
	"github.com/hyperscaleav/omniglass/sim/simfleet"
	"github.com/hyperscaleav/omniglass/sim/spec"
)

// plannedEndpoint is one endpoint a plan's component takes: the simulated
// fleet's decision (an address, a driver attach or a probe) before any row.
type plannedEndpoint struct {
	Comp int // index into the plan's components
	simfleet.Endpoint
}

// planDevices decides every component's address and endpoints with the
// simulated fleet's own planner (the one seedSimFleet and the console's
// add-a-device use). The planner takes components in id order; a seeded plan
// has no ids yet, so each is given its creation index, zero padded, which sorts
// in creation order: the same plan then hands out the same addresses to the same
// components on every run, which a uuid sort would not.
func planDevices(ctx context.Context, gw storage.Gateway, rows planRows, portOffset int) ([]plannedEndpoint, error) {
	cat, err := component.Catalog()
	if err != nil {
		return nil, fmt.Errorf("devseed: load simulator catalog: %w", err)
	}
	products, err := gw.ListProducts(ctx)
	if err != nil {
		return nil, fmt.Errorf("devseed: list products: %w", err)
	}
	drivers := map[string]string{}
	for _, p := range storage.InEffect(products, func(p storage.Product) (string, string) { return p.Namespace, p.Name }) {
		if p.DriverName != nil {
			drivers[p.Name] = *p.DriverName
		}
	}
	return planDevicesOver(cat, rows, drivers, portOffset)
}

// planDevicesOver is planDevices with the simulator's catalog (the Go families
// #2829) and the products' drivers given.
func planDevicesOver(cat *spec.Catalog, rows planRows, drivers map[string]string, portOffset int) ([]plannedEndpoint, error) {
	cands := make([]simfleet.Component, len(rows.Components))
	for i, c := range rows.Components {
		cands[i] = simfleet.Component{ID: fmt.Sprintf("%09d", i), Product: c.Product, Control: c.Control}
	}
	devs, err := simfleet.Plan(cands, nil, simfleet.Catalog{
		ProfileFor: cat.ProfileFor,
		DriverOf:   func(p string) string { return drivers[p] },
		PortOffset: portOffset,
	})
	if err != nil {
		return nil, err
	}
	var out []plannedEndpoint
	for _, d := range devs {
		i, _ := strconv.Atoi(d.ComponentID)
		for _, e := range d.Endpoints {
			out = append(out, plannedEndpoint{Comp: i, Endpoint: e})
		}
	}
	return out, nil
}

// seedPlanEndpoints creates the simulated fleet's endpoints for a plan's
// components and returns how many it made, and the induced device when
// opts.InduceUnregistered.
// A component in faults (#2932) is impaired as it is wired, and only then, so
// a presenter who lifts the fault finds it still lifted after a re-run.
func seedPlanEndpoints(ctx context.Context, gw storage.Gateway, actorID string, rows planRows, compIDs []string, opts PlanOptions, faults map[string]impair.Impairment, run *planRun) (int, *Induced, error) {
	all := scope.Set{All: true}
	for _, sec := range simSecrets {
		if _, err := gw.CreateSecret(ctx, actorID, sec, all, true); err != nil && !isSecretExists(err) {
			return 0, nil, fmt.Errorf("devseed: create simulator secret %s: %w", sec.Name, err)
		}
	}
	planned, err := planDevices(ctx, gw, rows, opts.PortOffset)
	if err != nil {
		return 0, nil, err
	}
	run.done("endpoint plan")
	// A component an earlier seed wired keeps its endpoints (#2932): the plan
	// hands out the same addresses on every run, so a re-run creates only
	// the endpoints of components that hold none it dials. A sender's
	// webhook endpoint is the server's, dialing nothing, and seeded before
	// these, so it does not count.
	wired := map[string]bool{}
	if have, err := gw.ListEndpoints(ctx, all); err != nil {
		return 0, nil, fmt.Errorf("devseed: list endpoints: %w", err)
	} else {
		for _, e := range have {
			if e.ComponentID != nil && !transport.IsPush(e.Transport) {
				wired[*e.ComponentID] = true
			}
		}
	}
	reseed := false // a component the fleet plan wires holds endpoints already
	for _, e := range planned {
		reseed = reseed || wired[compIDs[e.Comp]]
	}
	var in *inducer
	if opts.InduceUnregistered && !reseed {
		in = &inducer{gw: gw, actorID: actorID, tried: map[string]bool{}}
	}
	created := 0
	impaired := map[string]bool{}
	for _, e := range planned {
		comp := compIDs[e.Comp]
		if wired[comp] {
			continue
		}
		if imp, ok := faults[comp]; ok && !impaired[comp] {
			if _, err := gw.SetSimImpairment(ctx, actorID, comp, imp); err != nil {
				return 0, nil, fmt.Errorf("devseed: impair %s: %w", rows.Components[e.Comp].Key, err)
			}
			impaired[comp] = true
		}
		created++
		outpost := opts.outpostOf(rows.Components[e.Comp].Site)
		spec := storage.EndpointSpec{Component: &comp, Outpost: outpost, SecretRead: all, SecretBind: all, CanAdmin: true}
		if e.Driver != "" {
			drv := e.Driver
			if in != nil && in.done == nil {
				if drv, err = in.driverFor(ctx, e.Driver); err != nil {
					return 0, nil, err
				}
				if in.done != nil {
					in.done.Component = rows.Components[e.Comp].Key
				}
			}
			spec.Driver, spec.Inputs = &drv, e.Inputs
		} else {
			spec.Transport, spec.Params = e.Transport, []byte(fmt.Sprintf(`{"target":%q}`, e.Target))
		}
		if _, err := gw.CreateEndpoint(ctx, actorID, spec, all); err != nil {
			return 0, nil, fmt.Errorf("devseed: create endpoint on %s: %w", rows.Components[e.Comp].Key, err)
		}
	}
	run.done("endpoints")
	if in == nil {
		return created, nil, nil // a re-run induces only if its first seed did
	}
	induced, err := in.finish(ctx)
	if err != nil {
		return 0, nil, err
	}
	if induced == nil {
		return 0, nil, fmt.Errorf("devseed: no planned device's driver has a plain property poll to induce a refusal on")
	}
	return created, induced, nil
}

// outpostOf is the outpost a site's endpoints are placed on, nil for none: OutpostFor's
// answer for the site, else Outpost.
func (o PlanOptions) outpostOf(site string) *string {
	n := o.Outpost
	if o.OutpostFor != nil {
		if f := o.OutpostFor(site); f != "" {
			n = f
		}
	}
	if n == "" {
		return nil
	}
	return &n
}

func isSecretExists(err error) bool { return errors.Is(err, storage.ErrSecretExists) }
