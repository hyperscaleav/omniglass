package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/sim/simhub"
)

// SimStatusFunc reports the simulator beside an outpost (bus.Server.SimStatus).
type SimStatusFunc func(outpost string) (simhub.Status, bool)

// WithSimStatus supplies the server's view of the simulators beside its
// outposts. Without it every outpost reads as having no simulator.
func WithSimStatus(f SimStatusFunc) Option {
	return func(o *options) { o.simStatus = f }
}

// simConnectedWindow is how recently a simulator must have pulled to read as
// connected: comfortably more than its pull interval.
const simConnectedWindow = 90 * time.Second

type simDeviceBody struct {
	ComponentID     string            `json:"component_id"`
	Component       string            `json:"component" doc:"The component's name."`
	Product         string            `json:"product" doc:"The component's product; its name selects the simulator profile."`
	Address         string            `json:"address" doc:"The host the component's endpoints target."`
	Serving         bool              `json:"serving" doc:"Whether the simulator reported serving this component in its latest batch."`
	Status          string            `json:"status" enum:"running,starting,failed,offline" doc:"What the simulator is doing with the component, most urgent first: offline (its simulator stopped reporting), starting (added since the simulator's last pull, or handed over moments ago), failed (handed to the simulator but not started), running."`
	Hits            int               `json:"hits" doc:"Connections and requests the simulated component has answered since the server started."`
	HitsByProtocol  map[string]int    `json:"hits_by_protocol"`
	LastHitAt       *time.Time        `json:"last_hit_at,omitempty"`
	LastProtocol    string            `json:"last_protocol,omitempty"`
	Impairment      *impairmentFields `json:"impairment,omitempty" doc:"What an operator has broken on the device; absent when healthy."`
	ImpairmentSince *time.Time        `json:"impairment_since,omitempty" doc:"When the impairment was last set; absent when healthy."`
	Impaired        bool              `json:"impaired" doc:"Whether the simulator reported applying an impairment to the device in its latest batch."`
	FaultChoices    []faultChoiceBody `json:"fault_choices,omitempty" doc:"The named faults the device's simulated family declares, which an impairment's faults plant inside it (#3175); absent for a family that declares none."`
	Faults          []simFaultBody    `json:"faults,omitempty" doc:"The device's settable state paths the simulator reports held off their profile defaults (a display powered off), each with when the server first heard it. In memory, per server process, like the hits."`
	Actions         []string          `json:"actions,omitempty" doc:"What the caller may do to the simulation: update (break it, repair it and fire operations at it), by the checks those routes make; a UI hint, the server still enforces."`
}

type simFaultBody struct {
	Path    string    `json:"path" doc:"The state path, as the profile names it."`
	Value   string    `json:"value" doc:"What it holds now."`
	Default string    `json:"default" doc:"What the profile defaults it to."`
	Since   time.Time `json:"since" doc:"When the server first heard the device hold this value."`
}

type simulationOutput struct {
	Body struct {
		Connected    bool                           `json:"connected" doc:"A simulator beside this outpost pulled its device list recently."`
		LastSeen     *time.Time                     `json:"last_seen,omitempty"`
		Capabilities collection.SimCapabilities     `json:"capabilities"`
		Impairments  collection.SimImpairmentStatus `json:"impairments" doc:"Whether the simulator can apply impairments (and why not), its last apply error, and the devices it impairs."`
		Devices      []simDeviceBody                `json:"devices"`
	}
}

// simulationTarget resolves the component a route reads or changes the
// simulation of, and returns its id. The component is found within the caller's
// component:read, and the action is then checked over the grants that carry
// that very action (simulation:read or simulation:update, resolved on the
// component tier), so what one grant shows and another allows never adds up to
// more than either (#4089). One the caller cannot open is the 404 a missing one
// is; one they can open and may not read or change the simulation of is a 403.
func simulationTarget(ctx context.Context, a *authenticator, gw storage.Gateway, ref, action string) (string, error) {
	id, err := gw.ResolveActionTarget(ctx, "component", ref, a.scopeFor(ctx, "component", "read"), a.scopeFor(ctx, "simulation", action))
	if errors.Is(err, storage.ErrComponentForbidden) {
		return "", huma.Error403Forbidden(fmt.Sprintf("you can open this component, but no grant of yours carries simulation:%s for it", action))
	}
	if err != nil {
		return "", mapComponentErr(err)
	}
	return id, nil
}

// simulationDevice is the outpost that simulates a component and the device
// whose simulation answers for it, among those the scopes show: its own, or
// another component's when its endpoint is aimed at that one's address (#2461).
// No outpost means it is not simulated; no device, that the scopes show none.
func simulationDevice(ctx context.Context, gw storage.Gateway, id string, read, simRead scope.Set) (string, storage.SimDevice, error) {
	outposts, err := gw.ComponentSimOutposts(ctx, id)
	if err != nil || len(outposts) == 0 {
		return "", storage.SimDevice{}, err
	}
	// A component on two outposts is simulated on the one its first endpoint is on.
	devices, err := gw.OutpostSimDevices(ctx, outposts[0], read, simRead)
	if err != nil {
		return "", storage.SimDevice{}, err
	}
	for _, d := range devices {
		if simulates(d, id) {
			return outposts[0], d, nil
		}
	}
	return outposts[0], storage.SimDevice{}, nil
}

// simulates is whether d is the simulation that answers for the component: its
// own, or one its endpoint is aimed at.
func simulates(d storage.SimDevice, id string) bool {
	return d.ComponentID == id || slices.ContainsFunc(d.Aliases, func(al storage.SimAlias) bool { return al.ComponentID == id })
}

// simChange is a simulated component a caller may change: the component they
// named, and the device whose simulation answers for it, which is another
// component's when its endpoint is aimed at that one's address (#2461).
type simChange struct {
	id, outpost string
	device      storage.SimDevice
}

// lands is the component the change is made to: the one that answers.
func (c *simChange) lands() string {
	if c.device.ComponentID != "" {
		return c.device.ComponentID
	}
	return c.id
}

// simulationChange resolves what a change to ref lands on and checks the caller
// may make it there: on the component itself, and, when another component's
// simulation answers for it, on that one too, so no one breaks a component
// outside their reach through one inside it (ADR-4076). The refusal says another
// component answers and nothing of which.
func simulationChange(ctx context.Context, a *authenticator, gw storage.Gateway, ref string) (*simChange, error) {
	id, err := simulationTarget(ctx, a, gw, ref, "update")
	if err != nil {
		return nil, err
	}
	c, may, err := simChangeOf(ctx, a, gw, id)
	if err != nil {
		return nil, err
	}
	if !may {
		return nil, huma.Error403Forbidden("another component's simulation answers for this one, and no grant of yours carries simulation:update for that one")
	}
	return c, nil
}

// simChangeOf is what a change to a component lands on, and whether the caller
// may make it. Who answers is read over every outpost the component is on, and
// over all of each, since the caller may not be able to see it. It is judged as
// the lists judge their rows (simChangeable), so the console offers a change
// exactly where the server takes it.
func simChangeOf(ctx context.Context, a *authenticator, gw storage.Gateway, id string) (*simChange, bool, error) {
	all := scope.Set{All: true}
	outpost, device, err := simulationDevice(ctx, gw, id, all, all)
	if err != nil {
		return nil, false, huma.Error500InternalServerError("resolve component simulation")
	}
	c := &simChange{id: id, outpost: outpost, device: device}
	changed := []string{id}
	if c.lands() != id {
		changed = append(changed, c.lands())
	}
	var rows []storage.SimDevice
	for _, comp := range changed {
		outposts, err := gw.ComponentSimOutposts(ctx, comp)
		if err != nil {
			return nil, false, huma.Error500InternalServerError("resolve component simulation")
		}
		byOutpost, err := gw.OutpostsSimDevices(ctx, outposts, all, all)
		if err != nil {
			return nil, false, huma.Error500InternalServerError("resolve component simulation")
		}
		for _, devices := range byOutpost {
			for _, d := range devices {
				if simulates(d, comp) {
					rows = append(rows, d)
				}
			}
		}
	}
	may, err := simChangeable(ctx, a, gw, rows)
	if err != nil {
		return nil, false, err
	}
	for _, comp := range changed {
		// One no simulator serves is in no row, and has nothing else to ask.
		if ok, listed := may[comp]; listed && !ok {
			return c, false, nil
		}
	}
	return c, true, nil
}

// simChangeable is which of devices the caller may change, by component id: the
// check simulationChange makes, run over a list with nothing written, so the
// console offers a change only where the server takes it. A device another
// component's simulation answers for needs that one too.
func simChangeable(ctx context.Context, a *authenticator, gw storage.Gateway, devices []storage.SimDevice) (map[string]bool, error) {
	ids := make([]string, 0, len(devices))
	for _, d := range devices {
		ids = append(ids, d.ComponentID)
		if d.AnsweredBy != nil {
			ids = append(ids, d.AnsweredBy.ComponentID)
		}
		for _, al := range d.Aliases {
			ids = append(ids, al.ComponentID)
		}
	}
	update, err := gw.InScopeIDs(ctx, "component", ids, a.scopeFor(ctx, "simulation", "update"))
	if err != nil {
		return nil, huma.Error500InternalServerError("resolve simulation actions")
	}
	var open map[string]bool
	if len(update) > 0 {
		if open, err = gw.InScopeIDs(ctx, "component", ids, a.scopeFor(ctx, "component", "read")); err != nil {
			return nil, huma.Error500InternalServerError("resolve simulation actions")
		}
	}
	may := func(id string) bool { return update[id] && open[id] }
	out := make(map[string]bool, len(devices))
	// A component two outposts serve is in the list twice, and another may answer
	// for it on one of them. A change is made to the component, not to a row, so it
	// is offered only where every row allows it.
	judge := func(id string, ok bool) {
		if was, seen := out[id]; seen {
			ok = ok && was
		}
		out[id] = ok
	}
	for _, d := range devices {
		judge(d.ComponentID, may(d.ComponentID) && (d.AnsweredBy == nil || may(d.AnsweredBy.ComponentID)))
		for _, al := range d.Aliases {
			judge(al.ComponentID, may(al.ComponentID) && may(d.ComponentID))
		}
	}
	return out, nil
}

// seesEverySimulation is whether the caller reads the simulation of every
// component: both the component and its simulation, over the whole fleet. The
// reads whose totals span every component take it.
func seesEverySimulation(ctx context.Context, a *authenticator) bool {
	return a.scopeFor(ctx, "component", "read").All && a.scopeFor(ctx, "simulation", "read").All
}

// simulationView is simulationBody for a caller: each device with what they may
// do to it, and, for one who does not see every simulated component, the last
// apply's error without its text, which names the address it failed on.
func simulationView(ctx context.Context, a *authenticator, may map[string]bool, devices []storage.SimDevice, st simhub.Status, seen bool) *simulationOutput {
	out := simulationBody(devices, st, seen, time.Now())
	if out.Body.Impairments.Error != "" && !seesEverySimulation(ctx, a) {
		out.Body.Impairments.Error = "the simulator could not apply an impairment"
	}
	for i := range out.Body.Devices {
		if may[out.Body.Devices[i].ComponentID] {
			out.Body.Devices[i].Actions = []string{"update"}
		}
	}
	return out
}

func registerSimulationRoutes(api huma.API, a *authenticator, gw storage.Gateway, status SimStatusFunc) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-outpost-simulation",
		Method:      http.MethodGet,
		Path:        "/outposts/{name}/simulation",
		Summary:     "Get an outpost's simulator",
		Description: "The devices a simulator beside the outpost serves (each component with an endpoint placed on the outpost, for the components the caller can open and holds simulation:read on a grant covering), joined to the hits the server has seen and the simulator's capabilities. Hits are live and per server process, not stored. Requires an all-scope outpost read. Gated by outpost:read.",
	}, "outpost", "read"), func(ctx context.Context, in *outpostPathInput) (*simulationOutput, error) {
		if _, err := gw.GetOutpost(ctx, in.Name, a.scopeFor(ctx, "outpost", "read")); err != nil {
			return nil, mapOutpostErr(err)
		}
		devices, err := gw.OutpostSimDevices(ctx, in.Name, a.scopeFor(ctx, "component", "read"), a.scopeFor(ctx, "simulation", "read"))
		if err != nil {
			return nil, huma.Error500InternalServerError("get outpost simulation")
		}
		var st simhub.Status
		var seen bool
		if status != nil {
			st, seen = status(in.Name)
		}
		may, err := simChangeable(ctx, a, gw, devices)
		if err != nil {
			return nil, err
		}
		return simulationView(ctx, a, may, devices, st, seen), nil
	})
}

// simulationBody joins the outpost's candidate devices to its simulator's
// status. Pure, so the join is unit-testable.
func simulationBody(devices []storage.SimDevice, st simhub.Status, seen bool, now time.Time) *simulationOutput {
	out := &simulationOutput{}
	if seen {
		ls := st.LastSeen
		out.Body.LastSeen = &ls
		out.Body.Connected = now.Sub(st.LastSeen) <= simConnectedWindow
		out.Body.Capabilities = st.Capabilities
		out.Body.Impairments = st.Impairments
	}
	// The simulator's impaired list covers its whole outpost: keep only the
	// devices in this caller's view.
	visible := make(map[string]bool, len(devices))
	for _, d := range devices {
		visible[d.ComponentID] = true
	}
	impaired := map[string]bool{}
	out.Body.Impairments.Impaired = nil
	for _, id := range st.Impairments.Impaired {
		if visible[id] {
			impaired[id] = true
			out.Body.Impairments.Impaired = append(out.Body.Impairments.Impaired, id)
		}
	}
	out.Body.Devices = make([]simDeviceBody, 0, len(devices))
	for _, d := range devices {
		b := simDeviceBody{ComponentID: d.ComponentID, Component: d.Name, Product: d.Product, Address: d.Address, FaultChoices: faultChoices(d.Product),
			Serving: st.Serving[d.ComponentID], HitsByProtocol: map[string]int{}, Impaired: impaired[d.ComponentID],
			Status: simState(out.Body.Connected, st.Listed[d.ComponentID], st.Serving[d.ComponentID], now.Sub(st.ListedSince[d.ComponentID]))}
		if d.Impairment != nil {
			f := fieldsOf(*d.Impairment)
			b.Impairment = &f
			b.ImpairmentSince = d.ImpairedSince
		}
		for _, f := range st.Faults[d.ComponentID] {
			b.Faults = append(b.Faults, simFaultBody{Path: f.Path, Value: f.Value, Default: f.Default, Since: f.Since})
		}
		if h, ok := st.Components[d.ComponentID]; ok {
			b.Hits = h.Count
			for k, v := range h.ByProtocol {
				b.HitsByProtocol[k] = v
			}
			last := h.LastAt
			b.LastHitAt, b.LastProtocol = &last, h.LastProtocol
		}
		out.Body.Devices = append(out.Body.Devices, b)
	}
	sort.SliceStable(out.Body.Devices, func(i, j int) bool { return out.Body.Devices[i].Component < out.Body.Devices[j].Component })
	return out
}

// simStartGrace is how long a component handed to the simulator may go
// unconfirmed before it reads as failed: the simulator starts it and reports
// it within about a second of its pull.
const simStartGrace = 5 * time.Second

// simState is a simulated component's status, most urgent first.
func simState(connected, listed, serving bool, handedFor time.Duration) string {
	switch {
	case !connected:
		return "offline"
	case serving:
		return "running"
	case !listed || handedFor < simStartGrace:
		return "starting"
	}
	return "failed"
}
