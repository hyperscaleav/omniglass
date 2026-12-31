package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/sim/simfleet"
	"github.com/hyperscaleav/omniglass/sim/spec"
)

type simSlotFillBody struct {
	Slot      string `json:"slot"`
	Alternate string `json:"alternate,omitempty" doc:"The choice alternate the slot belongs to, choice/alternate; empty when unconditional."`
	Product   string `json:"product,omitempty" doc:"The simulated product chosen for the slot; empty when nothing simulated fits."`
	Count     int    `json:"count" doc:"How many simulated components the slot gets: its quorum, at least one, capped at its capacity."`
	Missing   int    `json:"missing,omitempty" doc:"How many the slot stays short when nothing simulated fits."`
	Reason    string `json:"reason,omitempty" doc:"Why the slot is left unstaffed."`
}

type simSystemPlanOutput struct {
	Body struct {
		Standard   string            `json:"standard"`
		Alternates map[string]string `json:"alternates" doc:"The alternate taken for each of the standard's choices."`
		Slots      []simSlotFillBody `json:"slots"`
		Components int               `json:"components" doc:"How many simulated components the system would get."`
	}
}

type simStandardInput struct {
	Standard string `path:"standard" doc:"The standard to staff, by name"`
}

type addSimSystemInput struct {
	Outpost string `path:"outpost" doc:"The outpost whose simulator serves the system's components"`
	Body    struct {
		Standard   string  `json:"standard" minLength:"1" doc:"The standard the system is built to; its slots decide the components"`
		SystemType string  `json:"system_type" minLength:"1" doc:"The system's type, which also mints its name when none is given"`
		Location   *string `json:"location,omitempty" required:"false" doc:"Where the system and its components sit, by name or dotted path"`
		SystemName string  `json:"name,omitempty" required:"false" doc:"The system's name; minted from its type when empty"`
	}
}

type addSimSystemComponentBody struct {
	Component string `json:"component"`
	Slot      string `json:"slot"`
	Product   string `json:"product"`
	Address   string `json:"address" doc:"The loopback address the simulated component answers on."`
}

type addSimSystemOutput struct {
	Body struct {
		System           string                      `json:"system"`
		SystemID         string                      `json:"system_id" doc:"The new system's id, the stable address a link to it uses."`
		Outpost          string                      `json:"outpost"`
		Components       []addSimSystemComponentBody `json:"components"`
		Unstaffed        []simSlotFillBody           `json:"unstaffed" doc:"The slots nothing simulated could fill, left short."`
		CapacityWarnings []capacityWarningBody       `json:"capacity_warnings,omitempty" doc:"The queues the new system takes to their scale threshold or past it (the queue's scale_at on GET /platform/capacity: its measured target, or with none 80 percent, 60 for the rule evaluation pipeline's queues), each with its utilization before and after; absent when none does. Refused instead (409) only under a configured plan limit (capacity.plan_limit)"`
	}
}

// simDrivers maps each product to its driver.
func simDrivers(products []storage.Product) map[string]string {
	drivers := map[string]string{}
	for _, p := range storage.InEffect(products, func(p storage.Product) (string, string) { return p.Namespace, p.Name }) {
		if p.DriverName != nil {
			drivers[p.Name] = *p.DriverName
		}
	}
	return drivers
}

// simAttachable says whether a driver can be attached for this caller: an
// attach that references a platform secret (the SNMP community, the http
// drivers' credentials, #902) needs that secret to exist in the caller's
// reach.
func simAttachable(ctx context.Context, a *authenticator, gw storage.Gateway) func(string) bool {
	return func(driver string) bool {
		name, needs := simfleet.AttachSecret[driver]
		if !needs {
			return true
		}
		secrets, err := gw.ListSecrets(ctx, a.scopeFor(ctx, "secret", "read"), a.secretAdmin(ctx, "read"))
		if err != nil {
			return false
		}
		for _, s := range secrets {
			if s.Name == name {
				return true
			}
		}
		return false
	}
}

// simEndpointSpecs turns planned endpoints into endpoint creates; the
// component, outpost and secret reach are filled by the caller. Their address was
// planned as a free one.
func simEndpointSpecs(eps []simfleet.Endpoint) []storage.EndpointSpec {
	out := make([]storage.EndpointSpec, 0, len(eps))
	for _, e := range eps {
		if e.Driver != "" {
			driver := e.Driver
			out = append(out, storage.EndpointSpec{Driver: &driver, Inputs: e.Inputs, SimAddressPlanned: true})
		} else {
			out = append(out, storage.EndpointSpec{Transport: e.Transport, Params: []byte(fmt.Sprintf(`{"target":%q}`, e.Target)), SimAddressPlanned: true})
		}
	}
	return out
}

// planSimSystem staffs a standard's slots with simulated products.
func planSimSystem(ctx context.Context, gw storage.Gateway, standard string, store *spec.Catalog, products []storage.Product) (simfleet.SystemPlan, error) {
	if _, err := gw.GetStandard(ctx, standard); err != nil {
		return simfleet.SystemPlan{}, mapStandardErr(err)
	}
	slots, err := gw.ListSystemSlots(ctx, "standard", standard)
	if err != nil {
		return simfleet.SystemPlan{}, huma.Error500InternalServerError("list the standard's slots")
	}
	types, err := gw.ListComponentTypes(ctx)
	if err != nil {
		return simfleet.SystemPlan{}, huma.Error500InternalServerError("list component types")
	}
	// By name, as a bare name reaches them (#1432): one row per name.
	typeIDs := map[string]storage.ComponentType{}
	for _, t := range storage.InEffect(types, func(t storage.ComponentType) (string, string) { return t.Namespace, t.Name }) {
		typeIDs[t.Name] = t
	}
	in := make([]simfleet.Slot, 0, len(slots))
	for _, r := range slots {
		in = append(in, simfleet.Slot{Name: r.Name, Quorum: r.Quorum, Capacity: r.Capacity,
			AcceptedTypes: r.AcceptedTypes, PinnedProducts: r.PinnedProducts, Alternate: r.Alternate})
	}
	ps := make([]simfleet.Product, 0, len(products))
	for _, p := range products {
		ps = append(ps, simfleet.Product{Name: p.Name, ComponentType: p.ComponentType, Service: p.Kind == string(storage.ProductService)})
	}
	return simfleet.PlanSystem(in, ps, simfleet.SystemCatalog{
		Simulated: func(p string) bool { _, ok := store.ForProduct(p); return ok },
		Within: func(t, accepted string) bool {
			a, ok1 := typeIDs[t]
			b, ok2 := typeIDs[accepted]
			if !ok1 || !ok2 {
				return false
			}
			ok, err := gw.TypeIsWithin(ctx, a.ID, b.ID)
			return err == nil && ok
		},
	}), nil
}

// simAddIs names the simulated system add where a refusal says what it takes.
const simAddIs = "adding a simulated system"

// mapSimReachErr maps what the check before the write refuses (#4138): a
// permission that does not reach is named. Anything else answers as the write
// would.
func mapSimReachErr(err error) error {
	var reach *storage.PlanReachError
	switch {
	case errors.As(err, &reach) && reach.Right.Action != "read":
		return planReachRefusal(simAddIs, reach.Right)
	case errors.Is(err, storage.ErrSystemRootForbidden):
		return planReachRefusal(simAddIs, storage.PlanRight{Resource: "system", Action: "create"})
	}
	return mapSimSystemErr(err)
}

// mapSimSystemErr maps a simulated system's failure the way the failing
// piece's own route maps it: a component refused is the component route's
// 403, a slot shortfall the slot route's 422, and so on.
func mapSimSystemErr(err error) error {
	var se *storage.SimSystemError
	if !errors.As(err, &se) {
		return mapSystemErr(err)
	}
	switch se.Stage {
	case "component":
		return mapComponentErr(se.Err)
	case "endpoint":
		return mapEndpointErr(se.Err)
	case "slot":
		return mapSlotErr(se.Err)
	default:
		return mapSystemErr(se.Err)
	}
}

func fillBody(f simfleet.SlotFill) simSlotFillBody {
	return simSlotFillBody{Slot: f.Slot, Alternate: f.Alternate, Product: f.Product, Count: f.Count, Missing: f.Missing, Reason: f.Reason}
}

func registerSimSystemRoutes(api huma.API, a *authenticator, gw storage.Gateway, hub SimHub, adm *admission) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "plan-simulation-system",
		Method:      http.MethodGet,
		Path:        "/simulation/standards/{standard}:plan",
		Summary:     "Plan a simulated system to a standard",
		Description: "Previews a simulated system built to a standard: each of the standard's slots (one alternate taken per choice) staffed with the first simulated product that fits its accepted types and pins, as many as its quorum and at least one, or left short with the reason when nothing simulated fits. Creates nothing. Gated by simulation:read.",
	}, "simulation", "read"), func(ctx context.Context, in *simStandardInput) (*simSystemPlanOutput, error) {
		store, err := simCatalog()
		if err != nil {
			return nil, huma.Error500InternalServerError("load simulator catalog")
		}
		products, err := gw.ListProducts(ctx)
		if err != nil {
			return nil, huma.Error500InternalServerError("list products")
		}
		plan, err := planSimSystem(ctx, gw, in.Standard, store, productsInEffect(products))
		if err != nil {
			return nil, err
		}
		out := &simSystemPlanOutput{}
		out.Body.Standard, out.Body.Alternates, out.Body.Components = in.Standard, plan.Alternates, plan.Components()
		out.Body.Slots = make([]simSlotFillBody, 0, len(plan.Slots))
		for _, f := range plan.Slots {
			out.Body.Slots = append(out.Body.Slots, fillBody(f))
		}
		return out, nil
	})

	huma.Register(api, a.conditionalGated(a.gated(withPlanLimitRefusal(api, huma.Operation{
		OperationID:   "add-outpost-simulation-system",
		Method:        http.MethodPost,
		Path:          "/outposts/{outpost}/simulation/systems",
		DefaultStatus: http.StatusCreated,
		Summary:       "Add a simulated system",
		Description:   "Creates a system built to a standard, with a simulated component for each staffed slot in the standard's plan (see plan-simulation-system), each at its own free address in the simulated block with its endpoint placed on the outpost, and assigned its slot, all in one transaction: it lands whole or not at all. Component names are minted as an unnamed create mints them; slots nothing simulated fits are left short and listed. The simulator serves the components from its next pull. Gated by simulation:update, and also needs system:create, system:update, system:read, component:create, component:update, endpoint:create and outpost:read (and location:read when it names a location), each in the caller's own scope. The system, component and endpoint permissions must reach the system and its components at the location named (with none, the whole fleet), and outpost:read takes a grant over the whole install, checked before anything is written: one that falls short is a 403 naming it. A location the caller cannot read is not named that way: it answers as one that does not exist (422). A refused piece is mapped as its own route maps it (a component refused is a 403). An outpost with no simulator connected is a 409, as is an address that is no longer available when the system is written, and a standard nothing simulated can staff a 422. Admission, as POST /systems: capacity_warnings names the queues the new system and its components' driver attaches take to their scale threshold (each queue's scale_at: its measured target, or with none 80 percent, 60 for the pipeline's queues), and a configured capacity.plan_limit it would exceed refuses it with a 409 (plan-limit-exceeded).",
	}), "simulation", "update"), "secret", "bind"), func(ctx context.Context, in *addSimSystemInput) (*addSimSystemOutput, error) {
		// The permissions held at all, from the list the write runs under, then
		// the outpost it names and any location.
		scopes := storage.NewSimPlanScopes(func(resource, action string, tier ...string) scope.Set {
			return a.scopeFor(ctx, resource, action, tier...)
		})
		needs := append(scopes.Needs(true), storage.PlanRight{Resource: "outpost", Action: "read"})
		if in.Body.Location != nil && *in.Body.Location != "" {
			needs = append(needs, storage.PlanRight{Resource: "location", Action: "read"})
		}
		if err := requireAlso(ctx, a, simAddIs, needs); err != nil {
			return nil, err
		}
		if _, err := gw.GetOutpost(ctx, in.Outpost, scopes.OutpostRead); err != nil {
			// An outpost is read from a grant over everything or not at all, so
			// the refusal says nothing about which outposts exist.
			if errors.Is(err, storage.ErrOutpostForbidden) {
				return nil, huma.Error403Forbidden(simAddIs + " also needs outpost:read from a grant over the whole install: an outpost is not part of a location or a system. Ask for that grant.")
			}
			return nil, mapOutpostErr(err)
		}
		var st struct {
			seen       bool
			lastSeen   time.Time
			portOffset int
		}
		if hub != nil {
			s, seen := hub.SimStatus(in.Outpost)
			st.seen, st.lastSeen, st.portOffset = seen, s.LastSeen, s.Capabilities.PortOffset
		}
		if !st.seen || time.Since(st.lastSeen) > simConnectedWindow {
			return nil, huma.Error409Conflict(fmt.Sprintf("no simulator is connected beside %s; start one with omniglass sim run", in.Outpost))
		}
		store, err := simCatalog()
		if err != nil {
			return nil, huma.Error500InternalServerError("load simulator catalog")
		}
		products, err := gw.ListProducts(ctx)
		if err != nil {
			return nil, huma.Error500InternalServerError("list products")
		}
		plan, err := planSimSystem(ctx, gw, in.Body.Standard, store, productsInEffect(products))
		if err != nil {
			return nil, err
		}
		if plan.Components() == 0 {
			return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("nothing the simulator serves fits a slot of %s", in.Body.Standard))
		}
		drivers := simDrivers(products)
		attachable := simAttachable(ctx, a, gw)
		out := &addSimSystemOutput{}
		out.Body.Outpost = in.Outpost
		out.Body.Unstaffed = []simSlotFillBody{}
		for _, f := range plan.Slots {
			if f.Count == 0 {
				out.Body.Unstaffed = append(out.Body.Unstaffed, fillBody(f))
			}
		}
		// Addresses are planned and claimed under the lock, so a concurrent
		// add cannot be handed the same one.
		err = gw.WithSimAddressLock(ctx, func() error {
			used, err := gw.SimAddressesInUse(ctx)
			if err != nil {
				return huma.Error500InternalServerError("plan simulated system")
			}
			// Each component gets a placeholder id in slot order, so the
			// address planner hands out addresses in that order.
			type slot struct {
				slot, product, id string
			}
			var slots []slot
			var comps []simfleet.Component
			for _, f := range plan.Slots {
				for i := 0; i < f.Count; i++ {
					id := fmt.Sprintf("%06d", len(slots))
					slots = append(slots, slot{f.Slot, f.Product, id})
					comps = append(comps, simfleet.Component{ID: id, Product: f.Product})
				}
			}
			addrs, err := simfleet.Plan(comps, used, simfleet.Catalog{
				ProfileFor: store.ProfileFor,
				DriverOf:   func(p string) string { return drivers[p] },
				Attachable: attachable,
				PortOffset: st.portOffset,
			})
			if err != nil || len(addrs) != len(slots) {
				return huma.Error409Conflict("not enough addresses are free in the simulated block")
			}
			systemType, standard := in.Body.SystemType, in.Body.Standard
			spec := storage.SimSystemSpec{
				System:  storage.SystemSpec{Name: in.Body.SystemName, SystemTypeID: &systemType, StandardID: &standard, LocationName: in.Body.Location},
				Outpost: in.Outpost,
			}
			for i, s := range slots {
				if len(addrs[i].Endpoints) == 0 {
					return huma.Error409Conflict(fmt.Sprintf("the collector has no way to reach a simulated %s", s.product))
				}
				spec.Components = append(spec.Components, storage.SimSystemComponent{Slot: s.slot, Product: s.product, Endpoints: simEndpointSpecs(addrs[i].Endpoints)})
			}
			// Each permission has to reach what the add makes, asked before the
			// write starts over the same plan and scopes (#4138).
			if err := gw.CheckPlanReach(ctx, []storage.PlannedSystem{spec.Planned()}, scopes); err != nil {
				return mapSimReachErr(err)
			}
			// Each staffed component is attached to its product's driver, so the
			// system is admitted with those attaches, as POST /endpoints admits
			// one, after a dry run of the create so its scope answers first
			// (#3433).
			made, warnings, err := admittedSystems(ctx, adm, func(ctx context.Context) (*storage.SimSystem, error) {
				made, err := gw.CreateSimSystem(ctx, actorID(ctx), spec, scopes)
				if err != nil {
					return nil, mapSimSystemErr(err)
				}
				return made, nil
			}, func(ctx context.Context) ([]capacityWarningBody, error) {
				return adm.checkSimSystem(ctx, in.Body.SystemType, plan, drivers, attachable)
			})
			if err != nil {
				return err
			}
			out.Body.CapacityWarnings = warnings
			out.Body.System, out.Body.SystemID = made.System.Name, made.System.ID
			for i, c := range made.Components {
				out.Body.Components = append(out.Body.Components, addSimSystemComponentBody{Component: c.Name,
					Slot: slots[i].slot, Product: slots[i].product, Address: addrs[i].Address})
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		return out, nil
	})
}

// productsInEffect is the products a bare name reaches (#1432), one row per
// name, for a planner that addresses products by name.
func productsInEffect(products []storage.Product) []storage.Product {
	return storage.InEffect(products, func(p storage.Product) (string, string) { return p.Namespace, p.Name })
}
