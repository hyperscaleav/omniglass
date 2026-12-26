package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/sim"
	"github.com/hyperscaleav/omniglass/sim/component"
	"github.com/hyperscaleav/omniglass/sim/simfleet"
	"github.com/hyperscaleav/omniglass/sim/simhub"
	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/wire"
)

// SimHub is the server's line to the simulators beside its outposts
// (bus.Server): their status, which outposts have one, and a way to ask one to
// run an operation.
type SimHub interface {
	SimStatus(outpost string) (simhub.Status, bool)
	Outposts() []string
	// Forget drops an outpost's status when the outpost is deleted.
	Forget(outpost string)
	FireSimOperation(ctx context.Context, outpost string, op collection.SimOperation) (collection.SimOperationResult, error)
	EndpointObservation(ctx context.Context, outpost string) (collection.EndpointObservation, error)
}

// WithSimHub supplies the server's simulators: the outpost simulation view, the
// fleet view, and firing operations all read through it.
func WithSimHub(h SimHub) Option {
	return func(o *options) {
		o.simHub = h
		o.simStatus = h.SimStatus
	}
}

// simCatalog is the simulator's catalog, the same one the simulator embeds:
// its YAML profiles and its Go families, loaded once.
var simCatalog = sync.OnceValues(component.Catalog)

type simOutpostBody struct {
	Outpost      string                         `json:"outpost"`
	Connected    bool                           `json:"connected"`
	LastSeen     time.Time                      `json:"last_seen"`
	Capabilities collection.SimCapabilities     `json:"capabilities"`
	Impairments  collection.SimImpairmentStatus `json:"impairments"`
	Components   []simDeviceBody                `json:"components" doc:"The components the simulator serves, the caller may open and read the simulation of, with their live hits."`
}

type simFleetOutput struct {
	Body struct {
		Connected bool             `json:"connected" doc:"Any simulator pulled its device list recently; the console shows its Simulation page only then."`
		Outposts  []simOutpostBody `json:"outposts" doc:"Each outpost a simulator has pulled for since the server started, whose simulated components the caller's scope reaches."`
	}
}

type simProfileBody struct {
	Name         string   `json:"name"`
	Manufacturer string   `json:"manufacturer"`
	Model        string   `json:"model"`
	DeviceType   string   `json:"device_type"`
	Summary      string   `json:"summary"`
	Products     []string `json:"products" doc:"The products this profile simulates. A YAML profile leads with the product it is named for; a Go family, named for its wire API, lists its model products only."`
	Protocols    []string `json:"protocols" doc:"The protocols its surfaces speak."`
}

type simProfilesOutput struct {
	Body struct {
		Profiles []simProfileBody `json:"profiles"`
	}
}

type simRouteBody struct {
	Method  string       `json:"method"`
	Path    string       `json:"path"`
	Summary string       `json:"summary,omitempty"`
	Example string       `json:"example,omitempty"`
	Private bool         `json:"private,omitempty" doc:"A route the product's own web UI calls but does not advertise."`
	Sets    []simSetBody `json:"sets,omitempty" doc:"The state paths the route sets from a field of its body, each to a fixed list of values: what the console offers as quick sets."`
}

type simSetBody struct {
	Path    string   `json:"path" doc:"The state path the route writes."`
	Field   string   `json:"field" doc:"The request body field its value comes from."`
	Values  []string `json:"values" doc:"The values the route accepts."`
	Default string   `json:"default,omitempty" doc:"What the profile defaults the path to, when it does."`
}

type simCommandBody struct {
	Match   string `json:"match"`
	Summary string `json:"summary,omitempty"`
	Example string `json:"example,omitempty"`
	Action  string `json:"action,omitempty" doc:"subscribe or unsubscribe on a persistent session; empty for a request and its answer."`
}

type simOIDBody struct {
	OID  string `json:"oid"`
	Path string `json:"path" doc:"The state path the OID reads."`
}

type simSurfaceBody struct {
	Name        string           `json:"name"`
	Protocol    string           `json:"protocol"`
	Port        int              `json:"port" doc:"The port the simulator binds, after any lift of ports below 1024."`
	TLS         bool             `json:"tls,omitempty"`
	Summary     string           `json:"summary,omitempty"`
	Persistent  bool             `json:"persistent,omitempty" doc:"A session that stays open across commands and may push."`
	AuthType    string           `json:"auth_type,omitempty"`
	DefaultUser string           `json:"default_user,omitempty"`
	Fireable    bool             `json:"fireable" doc:"Whether the console can fire an operation on this surface."`
	Routes      []simRouteBody   `json:"routes,omitempty"`
	Commands    []simCommandBody `json:"commands,omitempty"`
	OIDs        []simOIDBody     `json:"oids,omitempty"`
}

type simBehaviorBody struct {
	Name     string   `json:"name"`
	Interval string   `json:"interval" doc:"How often it runs, as a duration: 5s, 1m."`
	Writes   []string `json:"writes,omitempty" doc:"The state paths it changes each time."`
}

// simBehaviors lists what the device changes on its own over time: its
// family's typed ticks.
func simBehaviors(p spec.Definition) []simBehaviorBody {
	var out []simBehaviorBody
	if g, ok := p.(spec.Served); ok {
		for _, t := range g.Handlers().Ticks {
			out = append(out, simBehaviorBody{Name: t.Name, Interval: tickInterval(t.Interval), Writes: slices.Clone(t.Writes)})
		}
	}
	return out
}

// tickInterval writes a tick's interval as a profile writes a schedule's: whole
// seconds as 30s, 300s.
func tickInterval(d time.Duration) string {
	if d%time.Second == 0 {
		return fmt.Sprintf("%ds", int64(d/time.Second))
	}
	return d.String()
}

type componentSimOutput struct {
	Body struct {
		Simulated     bool                           `json:"simulated" doc:"The component has an endpoint on an outpost and a product a profile simulates."`
		Outpost       string                         `json:"outpost,omitempty"`
		ServedByID    string                         `json:"served_by_id,omitempty" doc:"The uuid of served_by, the address the console opens it by (names repeat across locations)."`
		ServedBy      string                         `json:"served_by,omitempty" doc:"The simulated component that answers for this one, when this component's endpoint is aimed at that component's address: it is served by that simulation and is not a simulation of its own (everything else here is that device's). A caller who cannot see that component's simulation gets its name and label alone: no served_by_id, activity or surface."`
		ServedByLabel string                         `json:"served_by_label,omitempty" doc:"The label of served_by."`
		Connected     bool                           `json:"connected" doc:"The outpost's simulator pulled recently."`
		Activity      *simDeviceBody                 `json:"activity,omitempty" doc:"What the simulator reports for the component: serving, hits, and its impairment."`
		Product       string                         `json:"product,omitempty"`
		Profile       string                         `json:"profile,omitempty"`
		Address       string                         `json:"address,omitempty"`
		Summary       string                         `json:"summary,omitempty"`
		Variants      []string                       `json:"variants,omitempty" doc:"The products the same profile simulates; changing among them keeps the component's endpoints valid."`
		Impairments   collection.SimImpairmentStatus `json:"impairments"`
		Surface       []simSurfaceBody               `json:"surface,omitempty" doc:"Every protocol surface the simulated component serves, from its profile."`
		Behaviors     []simBehaviorBody              `json:"behaviors,omitempty" doc:"What the profile changes on the device by itself over time."`
	}
}

type fireSimInput struct {
	Name string `path:"name" doc:"The simulated component's name, or a dotted address"`
	Body struct {
		Surface string `json:"surface" minLength:"1" doc:"The surface to fire on, by its name in the component's surface list"`
		Method  string `json:"method,omitempty" required:"false" pattern:"^[A-Za-z]*$" doc:"HTTP: the method; GET when empty"`
		Path    string `json:"path,omitempty" required:"false" doc:"HTTP: the request path"`
		Body    string `json:"body,omitempty" required:"false" doc:"HTTP: the request body"`
		Command string `json:"command,omitempty" required:"false" doc:"SSH, Telnet or TCP: the command line"`
		OID     string `json:"oid,omitempty" required:"false" doc:"SNMP: the OID to get"`
	}
}

type fireSimOutput struct {
	Body collection.SimOperationResult
}

type simObservationOutput struct {
	Body collection.EndpointObservation
}

type addSimComponentInput struct {
	Outpost string `path:"outpost" doc:"The outpost whose simulator serves the new component"`
	Body    struct {
		Name     string  `json:"name" minLength:"1" doc:"The new component's name"`
		Product  string  `json:"product" minLength:"1" doc:"A product a simulator profile simulates"`
		Location *string `json:"location,omitempty" required:"false" doc:"Where the component sits, by name or dotted path"`
	}
}

type addSimComponentOutput struct {
	Body struct {
		Component string `json:"component"`
		Outpost   string `json:"outpost"`
		Address   string `json:"address" doc:"The loopback address the simulated component answers on."`
		Endpoints int    `json:"endpoints" doc:"How many endpoints were created for the collector to reach it."`
	}
}

type planSimComponentInput struct {
	Outpost string `path:"outpost" doc:"The outpost whose simulator would serve the component"`
	Product string `query:"product" required:"true" minLength:"1" doc:"A product a simulator profile simulates"`
}

type simPlannedEndpointBody struct {
	Driver    string            `json:"driver,omitempty" doc:"The driver the endpoint would attach; empty for a reachability probe."`
	Inputs    map[string]string `json:"inputs,omitempty" doc:"The driver's inputs the attach would send; a secret input holds the secret's NAME, never its value."`
	Transport string            `json:"transport,omitempty" doc:"The transport a reachability probe would speak; empty for a driver attach."`
	Target    string            `json:"target,omitempty" doc:"The host:port a reachability probe would reach; empty for a driver attach."`
}

type planSimComponentOutput struct {
	Body struct {
		Outpost   string                   `json:"outpost" doc:"The outpost whose simulator would serve the component."`
		Product   string                   `json:"product" doc:"The simulated product planned."`
		Address   string                   `json:"address" doc:"The loopback address the simulated component would answer on."`
		Endpoints []simPlannedEndpointBody `json:"endpoints" doc:"The endpoints an add would create for the collector to reach it."`
	}
}

// simOutpostConnected reads the outpost in the caller's outpost read scope and
// the status of the simulator beside it, refusing an outpost with none
// connected.
func simOutpostConnected(ctx context.Context, a *authenticator, gw storage.Gateway, status func(string) (simhub.Status, bool), name string) (simhub.Status, error) {
	if _, err := gw.GetOutpost(ctx, name, a.scopeFor(ctx, "outpost", "read")); err != nil {
		return simhub.Status{}, mapOutpostErr(err)
	}
	st, seen := status(name)
	if !seen || time.Since(st.LastSeen) > simConnectedWindow {
		return simhub.Status{}, huma.Error409Conflict(fmt.Sprintf("no simulator is connected beside %s; start one with omniglass sim run", name))
	}
	return st, nil
}

// simComponentPlanner checks a profile simulates product and returns the
// planner for one component of it: given the component's id and the
// addresses in use, the address and endpoints an add creates, refusing a full
// block or a profile with no surface the collector can reach. The add route
// calls it under the address lock with the new component's id; the plan route
// calls it with a placeholder id, since the id does not shape the plan.
func simComponentPlanner(ctx context.Context, a *authenticator, gw storage.Gateway, product string, portOffset int) (func(id string, used map[string]bool) (simfleet.PlannedComponent, error), error) {
	store, err := simCatalog()
	if err != nil {
		return nil, huma.Error500InternalServerError("load simulator catalog")
	}
	def, ok := store.ProfileFor(product)
	if !ok {
		return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("no simulator profile simulates the product %q", product))
	}
	if len(def.Surfaces()) == 0 {
		return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("a simulated %s only pushes its data, so there is no address to add it at: a lab declares it in its scenario instead", product))
	}
	products, err := gw.ListProducts(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("list products")
	}
	drivers := simDrivers(products)
	cat := simfleet.Catalog{
		ProfileFor: store.ProfileFor,
		DriverOf:   func(p string) string { return drivers[p] },
		Attachable: simAttachable(ctx, a, gw),
		PortOffset: portOffset,
	}
	return func(id string, used map[string]bool) (simfleet.PlannedComponent, error) {
		plan, err := simfleet.Plan([]simfleet.Component{{ID: id, Product: product}}, used, cat)
		if err != nil || len(plan) != 1 {
			return simfleet.PlannedComponent{}, huma.Error409Conflict("no address is free in the simulated block")
		}
		if len(plan[0].Endpoints) == 0 {
			return simfleet.PlannedComponent{}, huma.Error409Conflict(fmt.Sprintf("the collector has no way to reach a simulated %s: its profile serves no HTTP or TCP surface to probe", product))
		}
		return plan[0], nil
	}, nil
}

// fireKind maps a surface's protocol to the operation the simulator runs.
func fireKind(protocol string) (string, bool) {
	switch protocol {
	case "http":
		return "http", true
	case "snmp":
		return "snmp", true
	case "ssh", "telnet", "tcp":
		return "command", true
	}
	return "", false
}

// simSurface renders a profile's protocol surfaces as the console lists them, with
// each port as the simulator binds it.
func simSurface(p spec.Definition, portOffset int) []simSurfaceBody {
	shift := sim.PrivilegedPortShift(portOffset)
	out := make([]simSurfaceBody, 0, len(p.Surfaces()))
	for _, iface := range p.Surfaces() {
		port := iface.Port
		if shift != nil && port > 0 {
			port = shift(port)
		}
		_, fireable := fireKind(iface.Protocol)
		b := simSurfaceBody{Name: iface.Name, Protocol: iface.Protocol, Port: port, TLS: iface.TLS,
			Summary: iface.Doc.Summary, Persistent: iface.Persistent, Fireable: fireable}
		if iface.Auth.Type != "" {
			b.AuthType, b.DefaultUser = iface.Auth.Type, iface.Auth.DefaultUser
		}
		for _, r := range iface.Routes {
			method, path, ok := strings.Cut(r.Match, " ")
			if !ok {
				method, path = "GET", r.Match
			}
			rb := simRouteBody{Method: method, Path: path, Summary: r.Doc.Summary,
				Example: r.Example, Private: r.Visibility == "private"}
			for _, set := range r.Sets {
				def, _ := wire.DefaultAt(p.InitialState(), set.Path)
				rb.Sets = append(rb.Sets, simSetBody{Path: set.Path, Field: set.Field, Values: set.Values, Default: def})
			}
			b.Routes = append(b.Routes, rb)
		}
		for _, c := range iface.Commands {
			b.Commands = append(b.Commands, simCommandBody{Match: c.Match, Summary: c.Doc.Summary, Example: c.Example, Action: c.Action})
		}
		for path, oid := range iface.OIDs {
			b.OIDs = append(b.OIDs, simOIDBody{OID: oid, Path: path})
		}
		sort.Slice(b.OIDs, func(i, j int) bool { return oidBefore(b.OIDs[i].OID, b.OIDs[j].OID) })
		out = append(out, b)
	}
	return out
}

// oidBefore orders OIDs arc by arc, numerically.
func oidBefore(a, b string) bool {
	as, bs := strings.Split(strings.TrimPrefix(a, "."), "."), strings.Split(strings.TrimPrefix(b, "."), ".")
	for i := 0; i < len(as) && i < len(bs); i++ {
		if as[i] != bs[i] {
			if len(as[i]) != len(bs[i]) {
				return len(as[i]) < len(bs[i])
			}
			return as[i] < bs[i]
		}
	}
	return len(as) < len(bs)
}

// simProfileBodies lists every definition of the catalog, YAML profile and Go
// family alike, by name.
func simProfileBodies(cat *spec.Catalog) []simProfileBody {
	defs := cat.Definitions()
	out := make([]simProfileBody, 0, len(defs))
	for _, p := range defs {
		protos := []string{}
		for _, iface := range p.Surfaces() {
			protos = append(protos, iface.Protocol)
		}
		id := p.Identity()
		out = append(out, simProfileBody{Name: p.ID(), Manufacturer: id.Manufacturer, Model: id.Model,
			DeviceType: id.ComponentType, Summary: id.Summary, Products: variantsOf(p), Protocols: protos})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// variantsOf is the products a definition simulates: a YAML profile's own
// first, a Go family's model products only (never its wire-API name).
func variantsOf(p spec.Definition) []string { return p.Products() }

func registerSimFleetRoutes(api huma.API, a *authenticator, gw storage.Gateway, hub SimHub, fires *waitLimiter) {
	status := func(outpost string) (simhub.Status, bool) {
		if hub == nil {
			return simhub.Status{}, false
		}
		return hub.SimStatus(outpost)
	}

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-simulation",
		Method:      http.MethodGet,
		Path:        "/simulation",
		Summary:     "Get the simulated fleet",
		Description: "Every outpost a simulator has pulled for since the server started, each with its capabilities, its account of impairments, and the components it simulates that the caller can both open (component:read) and read the simulation of (simulation:read), joined to their live hits. A caller sees an outpost's simulator when at least one of those is on it (an all-scope reader sees all of them); no outpost read is needed. Connected is true when any listed simulator pulled recently. Hits are per server process, not stored. The text of a failed impairment is given only to an all-scope reader, since it names an address. Gated by simulation:read.",
	}, "simulation", "read"), func(ctx context.Context, _ *struct{}) (*simFleetOutput, error) {
		out := &simFleetOutput{}
		out.Body.Outposts = []simOutpostBody{}
		if hub == nil {
			return out, nil
		}
		read, simRead := a.scopeFor(ctx, "component", "read"), a.scopeFor(ctx, "simulation", "read")
		outposts := hub.Outposts()
		byOutpost := make(map[string][]storage.SimDevice, len(outposts))
		var every []storage.SimDevice
		for _, outpost := range outposts {
			devices, err := gw.OutpostSimDevices(ctx, outpost, read, simRead)
			if err != nil {
				return nil, huma.Error500InternalServerError("get simulation")
			}
			byOutpost[outpost] = devices
			every = append(every, devices...)
		}
		// Once for the whole list: the console polls it, and a check per outpost
		// would grow with the fleet.
		may, err := simChangeable(ctx, a, gw, every)
		if err != nil {
			return nil, err
		}
		for _, outpost := range outposts {
			devices := byOutpost[outpost]
			// A caller sees an outpost's simulator when it can read the
			// simulation of at least one of the components there (an all-scope
			// reader sees every simulator, even one serving nothing yet). No
			// outpost read is needed; the outpost's name and capabilities are
			// what such a caller learns.
			if len(devices) == 0 && !seesEverySimulation(ctx, a) {
				continue
			}
			st, seen := status(outpost)
			b := simulationView(ctx, a, may, devices, st, seen).Body
			out.Body.Outposts = append(out.Body.Outposts, simOutpostBody{Outpost: outpost, Connected: b.Connected, LastSeen: st.LastSeen,
				Capabilities: b.Capabilities, Impairments: b.Impairments, Components: b.Devices})
			out.Body.Connected = out.Body.Connected || b.Connected
		}
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-simulation-profiles",
		Method:      http.MethodGet,
		Path:        "/simulation/profiles",
		Summary:     "List the simulator's profiles",
		Description: "The simulator's profile catalog, embedded in the binary: each profile with the products it simulates and the protocols it speaks. Adding a simulated component names one of these products. Gated by simulation:read.",
	}, "simulation", "read"), func(ctx context.Context, _ *struct{}) (*simProfilesOutput, error) {
		store, err := simCatalog()
		if err != nil {
			return nil, huma.Error500InternalServerError("load simulator catalog")
		}
		out := &simProfilesOutput{}
		out.Body.Profiles = simProfileBodies(store)
		return out, nil
	})

	// simulated resolves a component's simulation: its outpost, its device row
	// (within the read scope), and the profile that simulates its product.
	type simulated struct {
		// own is the component the caller named; id is the one the simulator
		// knows, another's when it is served by that one.
		own, id, outpost string
		// servedBy names the simulated component answering for this one when
		// its endpoint targets that device's address (#2461); id is then the
		// device's, which is what the simulator knows.
		servedBy string
		device   storage.SimDevice
		prof     spec.Definition
		// identity is the product's own: its model row's for a family, the
		// profile's otherwise.
		identity spec.Identity
	}
	// profile fills the profile that simulates the device's product.
	profile := func(s *simulated) error {
		store, err := simCatalog()
		if err != nil {
			return huma.Error500InternalServerError("load simulator catalog")
		}
		if r, ok := store.ForProduct(s.device.Product); ok {
			s.prof, s.identity = r.Definition, r.Identity
		}
		return nil
	}
	resolve := func(ctx context.Context, name string) (*simulated, error) {
		id, err := simulationTarget(ctx, a, gw, name, "read")
		if err != nil {
			return nil, err
		}
		outpost, device, err := simulationDevice(ctx, gw, id, a.scopeFor(ctx, "component", "read"), a.scopeFor(ctx, "simulation", "read"))
		if err != nil {
			return nil, huma.Error500InternalServerError("get component simulation")
		}
		if outpost == "" {
			return &simulated{own: id, id: id}, nil
		}
		s := &simulated{own: id, id: id, outpost: outpost, device: device}
		if device.ComponentID != "" && device.ComponentID != id {
			s.id, s.servedBy = device.ComponentID, device.Name
		}
		return s, profile(s)
	}

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-component-simulation",
		Method:      http.MethodGet,
		Path:        "/components/{name}/simulation",
		Summary:     "Get a component's simulation",
		Description: "Whether a component is simulated (it has an endpoint on an outpost and a product a simulator profile simulates) and, when it is, its outpost, address, live hits and impairment, the products its profile simulates, and its full API surface: every protocol surface, with its HTTP routes, commands and SNMP OIDs. A component that is not simulated reads simulated false. Gated by simulation:read, which must reach the component: one outside the caller's component:read is a non-disclosing 404, and one it can open without simulation:read covering it is a 403.",
	}, "simulation", "read"), func(ctx context.Context, in *impairmentPathInput) (*componentSimOutput, error) {
		s, err := resolve(ctx, in.Name)
		if err != nil {
			return nil, err
		}
		out := &componentSimOutput{}
		if s.outpost == "" || s.prof == nil {
			return out, nil
		}
		st, seen := status(s.outpost)
		b := &out.Body
		if by := s.device.AnsweredBy; by != nil {
			// The caller cannot see the one that answers: they are told which it
			// is, and nothing here reads as a simulation of this one's own.
			b.Simulated, b.Outpost, b.Connected = true, s.outpost, seen && time.Since(st.LastSeen) <= simConnectedWindow
			b.ServedBy, b.ServedByLabel, b.Product, b.Address = by.Name, by.Label, s.device.Product, s.device.Address
			return out, nil
		}
		// A component another one answers for is changed only by a caller who
		// may change both, so the actions ask the named one too.
		asked := s.device
		if s.own != s.id {
			asked.AnsweredBy = &storage.SimAlias{ComponentID: s.own}
		}
		may, err := simChangeable(ctx, a, gw, []storage.SimDevice{asked})
		if err != nil {
			return nil, err
		}
		view := simulationView(ctx, a, may, []storage.SimDevice{s.device}, st, seen).Body
		b.Simulated, b.Outpost, b.Connected, b.ServedBy = true, s.outpost, view.Connected, s.servedBy
		if s.servedBy != "" {
			b.ServedByID, b.ServedByLabel = s.id, s.device.Label
		}
		b.Activity = &view.Devices[0]
		b.Product, b.Profile, b.Address, b.Summary = s.device.Product, s.prof.ID(), s.device.Address, s.identity.Summary
		b.Variants, b.Impairments = variantsOf(s.prof), view.Impairments
		b.Surface = simSurface(s.prof, view.Capabilities.PortOffset)
		b.Behaviors = simBehaviors(s.prof)
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "fire-component-simulation",
		Method:      http.MethodPost,
		Path:        "/components/{name}/simulation:fire",
		Summary:     "Fire an operation at a simulated component",
		Description: "Asks the simulator beside the component's outpost to run one operation against the simulated component, on one of its protocol surfaces: an HTTP call, a command line (SSH, Telnet, TCP) or an SNMP get, and returns its answer. The simulator answers from the component's live state in process, as its listeners would, so a command's change sticks and the collector sees it; an impairment does not stop it. Audited. Gated by simulation:update, which must reach the component: one outside the caller's component:read is a non-disclosing 404, and one it can open but holds simulation:update on nothing covering is a 403. When another component's simulation answers for this one, the caller needs the same on that one too, or it is a 403. A component that is not simulated is a 409, a surface it does not serve a 422, too many operations in flight at once (the caller's own, or everyone's) a 429, and no simulator answering a 503.",
	}, "simulation", "update"), func(ctx context.Context, in *fireSimInput) (*fireSimOutput, error) {
		target, err := simulationChange(ctx, a, gw, in.Name)
		if err != nil {
			return nil, err
		}
		s := &simulated{own: target.id, id: target.device.ComponentID, outpost: target.outpost, device: target.device}
		if err := profile(s); err != nil {
			return nil, err
		}
		if s.outpost == "" || s.prof == nil {
			return nil, huma.Error409Conflict(fmt.Sprintf("%s is not simulated: it needs an endpoint on an outpost and a product a simulator profile simulates", in.Name))
		}
		var iface *wire.Interface
		surfaces := s.prof.Surfaces()
		for i := range surfaces {
			if surfaces[i].Name == in.Body.Surface {
				iface = &surfaces[i]
			}
		}
		if iface == nil {
			return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("%s serves no surface %q", in.Name, in.Body.Surface))
		}
		kind, ok := fireKind(iface.Protocol)
		if !ok {
			return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("the console cannot fire on a %s surface", iface.Protocol))
		}
		// One person holds only so many open, so they cannot keep a simulator from
		// the others who share it. Nothing refused here is audited or sent.
		user := actorID(ctx)
		if !fires.acquire(user) {
			return nil, huma.Error429TooManyRequests("too many simulated operations are in flight; retry in a moment")
		}
		defer fires.release(user)
		op := collection.SimOperation{ComponentID: s.id, Kind: kind, Method: in.Body.Method, Path: in.Body.Path,
			Body: in.Body.Body, Command: in.Body.Command, Protocol: iface.Protocol, OID: in.Body.OID}
		if err := gw.AuditSimOperation(ctx, actorID(ctx), s.id, op); err != nil {
			return nil, huma.Error500InternalServerError("audit sim operation")
		}
		if hub == nil {
			return nil, huma.Error503ServiceUnavailable("no simulator answered")
		}
		res, err := hub.FireSimOperation(ctx, s.outpost, op)
		if errors.Is(err, collection.ErrNoSimulator) {
			return nil, huma.Error503ServiceUnavailable(fmt.Sprintf("no simulator beside %s answered", s.outpost))
		}
		if err != nil {
			return nil, huma.Error500InternalServerError("fire sim operation")
		}
		return &fireSimOutput{Body: res}, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-outpost-simulation-observation",
		Method:      http.MethodGet,
		Path:        "/outposts/{name}/simulation/observation",
		Summary:     "Get an outpost's endpoint observation",
		Description: "What the simulated endpoints beside an outpost saw arrive and how each request settled, and what the outpost tallied sending, read in that order: the simulator, then the outpost, then the simulator again, so a request in transit between reads is never a false gap. A scale lab reconciles the three. Totals are per protocol with a capped sample of device ids, bounded at any fleet size, and count since each process started. Gated by simulation:read, and only for a caller who holds it and component:read over the whole fleet, since the totals span every component the outpost simulates. An outpost that does not exist is a 404; no simulator answering, or the outpost not answering, a 503.",
	}, "simulation", "read"), func(ctx context.Context, in *outpostPathInput) (*simObservationOutput, error) {
		if !seesEverySimulation(ctx, a) {
			return nil, huma.Error403Forbidden("an outpost's endpoint observation spans every component it simulates, so it needs component:read and simulation:read over the whole fleet")
		}
		if _, err := gw.GetOutpost(ctx, in.Name, scope.Set{All: true}); err != nil {
			return nil, mapOutpostErr(err)
		}
		if hub == nil {
			return nil, huma.Error503ServiceUnavailable(fmt.Sprintf("no simulator beside %s answered", in.Name))
		}
		obs, err := hub.EndpointObservation(ctx, in.Name)
		switch {
		case errors.Is(err, collection.ErrNoSimulator):
			return nil, huma.Error503ServiceUnavailable(fmt.Sprintf("no simulator beside %s answered", in.Name))
		case errors.Is(err, collection.ErrOutpostAbsent):
			return nil, huma.Error503ServiceUnavailable(fmt.Sprintf("outpost %s did not answer", in.Name))
		case err != nil:
			return nil, huma.Error500InternalServerError("get endpoint observation")
		}
		return &simObservationOutput{Body: obs}, nil
	})

	huma.Register(api, a.conditionalGated(a.gated(huma.Operation{
		OperationID:   "add-outpost-simulation-component",
		Method:        http.MethodPost,
		Path:          "/outposts/{outpost}/simulation/components",
		DefaultStatus: http.StatusCreated,
		Summary:       "Add a simulated component",
		Description:   "Creates a component of a simulated product, at the lowest free address in the simulated block (127.60.0.0/16), with the endpoint the collector reaches it through placed on the outpost: a driver attach where the driver's inputs are known (only when the platform secret the attach references exists, the community or the credential the face demands, else it falls back), otherwise a reachability probe on a port the profile serves, lifted as the outpost's simulator lifts its ports. The simulator serves it from its next pull, with no restart. Gated by simulation:update, and also needs component:create and endpoint:create, each in the caller's own scope. An outpost with no simulator connected is a 409, and a product no profile simulates a 422.",
	}, "simulation", "update"), "secret", "bind"), func(ctx context.Context, in *addSimComponentInput) (*addSimComponentOutput, error) {
		if !a.allows(ctx, "component", "create") || !a.allows(ctx, "endpoint", "create") {
			return nil, huma.Error403Forbidden("adding a simulated component also needs component:create and endpoint:create")
		}
		st, err := simOutpostConnected(ctx, a, gw, status, in.Outpost)
		if err != nil {
			return nil, err
		}
		planOne, err := simComponentPlanner(ctx, a, gw, in.Body.Product, st.Capabilities.PortOffset)
		if err != nil {
			return nil, err
		}
		use := a.secretBind(ctx)
		// Planning and creating hold the address lock, so two adds at once
		// cannot be handed the same address.
		var c *storage.Component
		var plan simfleet.PlannedComponent
		err = gw.WithSimAddressLock(ctx, func() error {
			used, err := gw.SimAddressesInUse(ctx)
			if err != nil {
				return huma.Error500InternalServerError("plan simulated component")
			}
			product := in.Body.Product
			c, err = gw.CreateComponent(ctx, actorID(ctx), storage.ComponentSpec{Name: in.Body.Name, ProductName: &product, LocationName: in.Body.Location, Match: a.matchUse(ctx)},
				a.scopeFor(ctx, "component", "read"), a.scopeFor(ctx, "component", "create"), a.scopeFor(ctx, "location", "read"),
				a.scopeFor(ctx, "system", "read"), a.scopeFor(ctx, "system", "update"))
			if err != nil {
				return mapComponentErr(err)
			}
			plan, err = planOne(c.ID, used)
			// The component stands only with its endpoints: a plan or endpoint
			// that fails takes the new component back out. Both address it by
			// id, since a name may repeat in another location. A component that
			// owns endpoints is refused its delete (#138), so the endpoints
			// made so far go first.
			var made []string
			undo := func() {
				all := scope.Set{All: true}
				for _, id := range made {
					_ = gw.DeleteEndpoint(context.WithoutCancel(ctx), actorID(ctx), id, all, all)
				}
				_ = gw.DeleteComponent(context.WithoutCancel(ctx), actorID(ctx), c.ID, all, all, storage.Edits{Components: all, Systems: all})
			}
			if err != nil {
				undo()
				return err
			}
			outpost, id := in.Outpost, c.ID
			for _, spec := range simEndpointSpecs(plan.Endpoints) {
				spec.Component, spec.Outpost, spec.SecretRead, spec.SecretBind, spec.CanAdmin = &id, &outpost, use.Read, use.Bind, use.CanAdmin
				spec.ComponentRead = a.scopeFor(ctx, "component", "read")
				ep, err := gw.CreateEndpoint(ctx, actorID(ctx), spec, a.scopeFor(ctx, "endpoint", "create"))
				if err != nil {
					undo()
					return mapEndpointErr(err)
				}
				made = append(made, ep.ID)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		out := &addSimComponentOutput{}
		out.Body.Component, out.Body.Outpost, out.Body.Address, out.Body.Endpoints = c.Name, in.Outpost, plan.Address, len(plan.Endpoints)
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "plan-outpost-simulation-component",
		Method:      http.MethodGet,
		Path:        "/outposts/{outpost}/simulation/components:plan",
		Summary:     "Plan a simulated component",
		Description: "Previews what adding a simulated component of a product would create (see add-outpost-simulation-component): the lowest free address in the simulated block (127.60.0.0/16) and the endpoints the collector would reach it through, a driver attach with its inputs (a secret input names the platform secret, never its value) or a reachability probe with its target, planned exactly as the add plans them. Creates nothing and reserves nothing: the address is not held, so an add or another plan in between may take it, and an add made after this plan then lands on the next free address instead. Gated by simulation:read, and needs outpost:read on the outpost. An outpost that does not exist is a 404, one with no simulator connected a 409, a product no profile simulates a 422, and a full block or a profile with no surface the collector can reach a 409.",
	}, "simulation", "read"), func(ctx context.Context, in *planSimComponentInput) (*planSimComponentOutput, error) {
		st, err := simOutpostConnected(ctx, a, gw, status, in.Outpost)
		if err != nil {
			return nil, err
		}
		planOne, err := simComponentPlanner(ctx, a, gw, in.Product, st.Capabilities.PortOffset)
		if err != nil {
			return nil, err
		}
		used, err := gw.SimAddressesInUse(ctx)
		if err != nil {
			return nil, huma.Error500InternalServerError("plan simulated component")
		}
		plan, err := planOne("planned", used)
		if err != nil {
			return nil, err
		}
		out := &planSimComponentOutput{}
		out.Body.Outpost, out.Body.Product, out.Body.Address = in.Outpost, in.Product, plan.Address
		out.Body.Endpoints = make([]simPlannedEndpointBody, 0, len(plan.Endpoints))
		for _, e := range plan.Endpoints {
			out.Body.Endpoints = append(out.Body.Endpoints, simPlannedEndpointBody{Driver: e.Driver, Inputs: e.Inputs, Transport: e.Transport, Target: e.Target})
		}
		return out, nil
	})
}
