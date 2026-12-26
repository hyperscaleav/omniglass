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
	Status          string            `json:"status" enum:"running,starting,failed,offline,elsewhere" doc:"What the simulator is doing with the component: elsewhere when another component's simulation answers for it (served_by), so nothing else here is said of it; otherwise, most urgent first, offline (its simulator stopped reporting), starting (added since the simulator's last pull, or handed over moments ago), failed (handed to the simulator but not started), running."`
	ServedBy        string            `json:"served_by,omitempty" doc:"The component whose simulation answers for this one, by name, when the caller cannot see that one's simulation; a caller who can sees that one's row in place of this."`
	ServedByLabel   string            `json:"served_by_label,omitempty" doc:"The label of served_by."`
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
	outpost, err := gw.ComponentSimOutpost(ctx, id)
	if err != nil || outpost == "" {
		return "", storage.SimDevice{}, err
	}
	devices, err := gw.OutpostSimDevices(ctx, outpost, read, simRead)
	if err != nil {
		return "", storage.SimDevice{}, err
	}
	for _, d := range devices {
		if d.AnswersFor(id) {
			return outpost, d, nil
		}
	}
	return outpost, storage.SimDevice{}, nil
}

// simChange is a simulated component a caller may change: the component they
// named, and the device whose simulation answers for it, which is another
// component's when its endpoint is aimed at that one's address (#2461).
type simChange struct {
	id, outpost string
	device      storage.SimDevice
	// answers is every component whose simulation answers for the one named, on
	// any outpost, itself among them where it does: what the caller was checked
	// against, so what a change may be written to.
	answers []string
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
// outside their reach through one inside it (ADR-4076). Who answers is read over
// the whole outpost, since the caller may not be able to see it; the refusal
// says another component answers and nothing of which.
func simulationChange(ctx context.Context, a *authenticator, gw storage.Gateway, ref string) (*simChange, error) {
	id, err := simulationTarget(ctx, a, gw, ref, "update")
	if err != nil {
		return nil, err
	}
	all := scope.Set{All: true}
	outpost, device, err := simulationDevice(ctx, gw, id, all, all)
	if err != nil {
		return nil, huma.Error500InternalServerError("resolve component simulation")
	}
	c := &simChange{id: id, outpost: outpost, device: device}
	c.answers = []string{c.lands()}
	if device.ComponentID == "" {
		return c, nil // nothing simulates it, so nothing else answers for it
	}
	split, err := gw.SplitSimDevices(ctx, []string{id})
	if err != nil {
		return nil, huma.Error500InternalServerError("resolve component simulation")
	}
	for _, d := range split {
		if !slices.Contains(c.answers, d.ComponentID) {
			c.answers = append(c.answers, d.ComponentID)
		}
	}
	may, err := simJudged(ctx, a, gw, append([]storage.SimDevice{device}, split...))
	if err != nil {
		return nil, err
	}
	if !may[id] {
		return nil, huma.Error403Forbidden("another component's simulation answers for this one, and no grant of yours carries simulation:update for that one")
	}
	return c, nil
}

// simChangeable is which components in a list the caller may change the
// simulation of, by id: simJudged over its rows, and over what answers for them
// on an outpost the list is not of.
func simChangeable(ctx context.Context, a *authenticator, gw storage.Gateway, devices []storage.SimDevice) (map[string]bool, error) {
	update, open := a.scopeFor(ctx, "simulation", "update"), a.scopeFor(ctx, "component", "read")
	// The rows a component is in say who answers for it there. One on two
	// outposts may be answered for on the other, which only a caller held to a
	// part of the fleet can be refused for.
	if !update.Empty() && !(update.All && open.All) {
		split, err := gw.SplitSimDevices(ctx, simAnswered(devices))
		if err != nil {
			return nil, huma.Error500InternalServerError("resolve simulation actions")
		}
		devices = append(slices.Clone(devices), split...)
	}
	return simJudged(ctx, a, gw, devices)
}

// simJudged is which components the caller may change the simulation of, by id,
// for the devices and the components they answer for. It is the one check: a
// change makes it on every device that answers for the component, and a list with
// nothing written, so the console offers a change exactly where the server takes
// it. A component another one's simulation answers for, on any outpost it is on,
// needs that one too.
func simJudged(ctx context.Context, a *authenticator, gw storage.Gateway, devices []storage.SimDevice) (map[string]bool, error) {
	update, open := a.scopeFor(ctx, "simulation", "update"), a.scopeFor(ctx, "component", "read")
	ids := simAnswered(devices)
	updates, err := gw.InScopeIDs(ctx, "component", ids, update)
	if err != nil {
		return nil, huma.Error500InternalServerError("resolve simulation actions")
	}
	if len(updates) == 0 {
		return updates, nil
	}
	opens, err := gw.InScopeIDs(ctx, "component", ids, open)
	if err != nil {
		return nil, huma.Error500InternalServerError("resolve simulation actions")
	}
	may := func(id string) bool { return updates[id] && opens[id] }
	out := make(map[string]bool, len(ids))
	judge := func(id, answers string) {
		was, seen := out[id]
		out[id] = may(id) && may(answers) && (was || !seen)
	}
	for _, d := range devices {
		judge(d.ComponentID, d.ComponentID)
		if d.AnsweredBy != nil {
			judge(d.ComponentID, d.AnsweredBy.ComponentID)
		}
		for _, al := range d.Aliases {
			judge(al.ComponentID, d.ComponentID)
		}
	}
	return out, nil
}

// simAnswered is every component the devices name: each one, those it answers
// for, and the one that answers for it.
func simAnswered(devices []storage.SimDevice) []string {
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
	return ids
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
		if d.AnsweredBy != nil {
			out.Body.Devices = append(out.Body.Devices, simDeviceBody{ComponentID: d.ComponentID, Component: d.Name, Product: d.Product, Address: d.Address,
				Status: "elsewhere", ServedBy: d.AnsweredBy.Name, ServedByLabel: d.AnsweredBy.Label, HitsByProtocol: map[string]int{}})
			continue
		}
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
