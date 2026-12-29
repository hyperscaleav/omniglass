// Package spec is how a simulated component is defined. A Go component family
// (sim/component/*) returns a Spec and a simulation profile is read into one
// (sim/profile, ADR-4178). Each presents one Definition, and a Catalog resolves a
// product to the family that claims it (#2829).
//
// A family implements one wire API once, against a Spec, and its models are
// rows of a typed table: the five sizes of one display are five Models, not
// five packages. Its protocol handlers are Go funcs the engine's protocol
// servers call (HTTPHandler, LineHandler); its responses are typed Go values.
//
// This package is a leaf: it imports sim/wire and nothing of the engine, so
// a family imports only spec, and the engine imports spec to run what it
// defines.
package spec

import (
	"fmt"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/sim/behave"
	"github.com/hyperscaleav/omniglass/sim/calendar"
	"github.com/hyperscaleav/omniglass/sim/surface"
	"github.com/hyperscaleav/omniglass/sim/wire"
)

// Identity is what a definition says about the product it simulates.
type Identity struct {
	Manufacturer  string
	Model         string
	ComponentType string
	Summary       string
	// BootDelay is how long the product takes to answer again once power
	// returns to it (#2915): a component fed by an outlet that was cut stays
	// dark this long after the outlet comes back on. Zero answers the moment
	// power returns. A Model's own overrides the family's.
	BootDelay time.Duration
}

// Model is one row of a family's model table: one product the family serves.
// The family writes its table in its own typed row (a struct with Diagonal,
// Resolution, PowerW, ...) and wraps each row with Table; the engine reads the
// identity and state here, and a handler reads its own row back with Row.
type Model struct {
	// Product is the catalog product the row simulates: the name a seeded
	// product, a component and a fleet snapshot carry.
	Product       string
	Manufacturer  string
	Model         string
	ComponentType string
	// Summary describes this product where the console lists it; the family's
	// own summary stands when empty.
	Summary string
	// BootDelay is this product's boot delay (Identity.BootDelay); the
	// family's stands when zero.
	BootDelay time.Duration
	// State is deep-merged over the family's State for this product, the
	// per-model difference (its model name, serial prefix, size).
	State map[string]any
	// Faults are the faults only this product has, beside the family's: a
	// switch's cable fault for each port it has (#3807). Each is checked
	// against the family's state with this model's State merged over it.
	Faults []Fault
	// Ports, when set, are this product's ports and power in place of the
	// family's (#3831): a switch model's own port count. Checked against the
	// family's state with this model's State merged over it.
	Ports *Ports
	// Row is the family's own typed row, the one the table was written in.
	Row any
}

// Table wraps a family's typed rows as Models. core fills each row's catalog
// fields (Product and identity, State); Table keeps the row beside them.
func Table[T any](rows []T, core func(T) Model) []Model {
	out := make([]Model, len(rows))
	for i, r := range rows {
		m := core(r)
		m.Row = r
		out[i] = m
	}
	return out
}

// Row reads a model's own typed row back; ok is false for a model of another
// type (or none).
func Row[T any](m Model) (T, bool) {
	r, ok := m.Row.(T)
	return r, ok
}

// Component is the handle a protocol handler is given: the component it answers
// for, and its live state. It is the engine's component seen from a family; a
// family never imports the engine.
type Component interface {
	ComponentID() string
	Hostname() string
	// IP is the component's address as text.
	IP() string
	// Model is the table row of the product this component simulates; the zero
	// Model for a component of the family itself.
	Model() Model
	// Read is the value at a dotted state path, nil when none.
	Read(path string) any
	// Default is the value a state path holds in the component's defaults: what a
	// reset restores, with the component's own identity in it.
	Default(path string) any
	// State is a deep copy of the component's state.
	State() map[string]any
	// Write sets a state path as a request would: the component's version
	// advances and the change reaches everything that watches state (the diff
	// stream, a subscribed session, an event stream).
	Write(path string, value any) error
	// WriteMany sets several state paths as one change: one version, one diff, and either every path is
	// written or none.
	WriteMany(changes ...surface.Change) error
	// Now is the time the component reads: the simulated world's clock, which a
	// handler stamps a reboot's anchor with.
	Now() time.Time
	// Publish reports a named occurrence (a call started, a log line) on the
	// component's live feed, numbered with the state changes the feed streams and
	// kept for a reconnect's replay as they are. A component whose face declares
	// no feed drops it. Call it after the writes the occurrence follows.
	Publish(e Event)
}

// Event is a named occurrence on a component's live feed (event: <Name>, its data
// the text Data): what a driver maps to one event of its own.
type Event struct {
	Name, Data string
}

// HTTPRequest is one request as a handler sees it.
type HTTPRequest struct {
	Method string
	Path   string
	// Query is the first value of each query parameter.
	Query map[string]string
	// Body is the JSON-parsed request body, nil on an empty or non-JSON one.
	Body map[string]any
	// Raw is the body as sent.
	Raw []byte
	// Params are the path's segments the route names ({id}), by name (#2865).
	Params map[string]string
}

// HTTPResponse is a handler's answer. A Body of string or []byte is sent
// as is; any other value is a typed Go value and is encoded with
// encoding/json. A zero Status is 200; a zero ContentType is JSON for an
// encoded value and text for a string or bytes.
type HTTPResponse struct {
	Status      int
	ContentType string
	Body        any
}

// JSON answers 200 with v encoded as JSON.
func JSON(v any) HTTPResponse { return HTTPResponse{Body: v} }

// Text answers 200 with s as text.
func Text(s string) HTTPResponse { return HTTPResponse{Body: s} }

// Failure answers with status and a plain message.
func Failure(status int, msg string) HTTPResponse {
	return HTTPResponse{Status: status, Body: msg}
}

// HTTPHandler answers one HTTP route.
type HTTPHandler func(d Component, r HTTPRequest) HTTPResponse

// HTTPRoute is one route a family serves on its http interfaces. Match is
// "METHOD /path".
type HTTPRoute struct {
	Match string
	// Summary and Example document the route where the console lists a
	// component's surface; Example is a request body for the operations panel.
	Summary string
	Example string
	// Private marks a route the product's own web UI calls but does not
	// advertise: the console badges it.
	Private bool
	// Sets are the state paths the route sets from a field of its body, each
	// to a fixed list of values: what the console offers as quick sets and
	// the simulator reads to tell a path driven away from its default. A route
	// built by httpapi.Control carries its own.
	Sets   []wire.Set
	Handle HTTPHandler
}

// LineHandler answers one command of a line protocol (SSH, Telnet, TCP, UDP)
// with the text to send back.
type LineHandler func(d Component) string

// Command is one command of a line protocol a family serves, matched exactly
// against the trimmed line.
type Command struct {
	Match   string
	Summary string
	Example string
	// Face is the line interface the console lists the command under; the
	// command answers on every line interface whatever it says. Empty lists it
	// under every one.
	Face   string
	Handle LineHandler
}

// Animator runs while its component serves: the engine calls it when the component
// starts and calls the stop it returns when the component stops. It is the seam
// the behavior primitives (sim/behave, #2830) plug into; a family with none
// leaves it nil.
type Animator func(d Component) (stop func())

// TickContext is what a Tick reads beside the component: the room the component
// stands in as the engine reads it (an idle room when it has no calendar), the
// simulated world's time, and the component's seeded random source, which the
// sim/behave primitives take.
type TickContext struct {
	Room calendar.RoomState
	Now  time.Time
	Rand behave.Source
	// Hours is the building's day the component stands in at Now: whether the lab
	// holds hours for it and whether it is inside them (behave.ReadBuildingHours
	// over behave.BuildingSpan).
	Hours behave.HoursReading
	// Spans are the meetings of the component's room overlapping [from, to), in
	// start order, as the battery primitive reads them (behave.SpansBetween):
	// none for a room with no calendar. A read that follows the room's
	// meetings over a stretch of time, not only at an instant, asks here.
	Spans func(from, to time.Time) []behave.Span

	// Bookings reads the booked meetings of the component's room (behave.BookingsAt
	// through the lab calendar), computed on the first call; nil when the engine
	// supplies none (ReadBookings is the safe way in).
	Bookings func() behave.Bookings
}

// ReadBookings is the room's booked meetings, a free and empty room when the
// context carries no reader: a tick of a scheduling panel reads its room here.
func (c TickContext) ReadBookings() behave.Bookings {
	if c.Bookings == nil {
		return behave.Bookings{State: behave.StateFree}
	}
	return c.Bookings()
}

// Tick is a typed behavior of a Go family: a function that runs on an
// interval, reads the component's typed state and the room, calls sim/behave
// primitives, and returns the state paths it wants written. The engine applies
// them so that only what changed is
// written, so the version advances, the diff stream and subscribed sessions
// see it, and a path an operator has overridden is left alone.
type Tick struct {
	Name     string
	Interval time.Duration
	// Writes are the state paths the tick may write, listed where the console
	// lists what a component changes by itself; a test holds a tick to them.
	Writes []string
	// OnStart runs the tick once as the component starts, before it serves, so
	// what it derives from the room is right from the first request.
	OnStart bool
	Run     func(d Component, c TickContext) []surface.Change
	// Emit names the occurrences the tick reports on the component's live feed,
	// read from the component after Run's changes are written,
	// numbered with the state changes. A tick that reports nothing leaves it
	// nil; an event with no name is not this tick's.
	Emit func(d Component, c TickContext) []Event
}

// Surface is the shared protocol surfaces (sim/surface, #2831) a family
// serves for one component: the helpers in sim/surface/{nvp,snmp,httpapi} build
// these from the component's typed state.
type Surface struct {
	// Commanders answer line-protocol commands, after the family's Commands.
	Commanders []surface.Commander
	// Routes are HTTP routes, tried before the family's HTTP routes.
	Routes []surface.Route
	// OIDs are SNMP scalars served beside the interface's OID map.
	OIDs []surface.OID
	// Subtrees are SNMP subtrees read as each request arrives (#2853): a
	// table whose rows come and go with the state (snmp.Table).
	Subtrees []surface.Subtree
	// Subjects are the subscription subjects of a persistent interface, by
	// the interface's name: each face declares its own set.
	Subjects map[string][]surface.Subject
	// ListedOn is the line interface the console lists the Commanders' commands
	// under (each answers on every persistent line interface whatever it says);
	// empty lists them under none.
	ListedOn string
}

// SurfaceFunc builds a component's Surface. It runs once per component, as the
// component is built, so the surfaces close over that component's state (a
// surface's typed accessors read and write through d).
type SurfaceFunc func(d Component) Surface

// PushFace is the face of a service that sends its data itself (#1743,
// #3633): it holds a bearer token for a user who may push as its component and
// nothing else, and pushes what it knows as records, one per system it speaks
// for. Which system a record lands on is Omniglass's to say, by the service's
// manages relationships; the record only names itself, by its key.
type PushFace struct {
	// Every is the time between pushes, or, OnChange, between looks for a
	// changed record.
	Every time.Duration
	// OnChange pushes only the records that differ from what was last
	// accepted, and nothing at all when none does.
	OnChange bool
	// Key is the record key's type, which each record names itself by.
	Key string
	// Record is what the service knows about one system now, read from the
	// component and its clock.
	Record func(d Component, system string) (Record, error)
	// Holds, when set, says the service has stopped pushing, read from the
	// state a fault holds.
	Holds func(d Component) bool
}

// Record is one record's values: numbers by metric key, texts by property key.
type Record struct {
	Metrics    map[string]float64
	Properties map[string]string
}

// Handlers is what a family's protocol servers call.
type Handlers struct {
	HTTP     []HTTPRoute
	Commands []Command
	Animate  Animator
	Surface  SurfaceFunc
	Ticks    []Tick
	Push     *PushFace
	Outlets  OutletsFunc
	Faults   []Fault
	Managed  *ManagedFace
	Hung     func(d Component) bool
	Ports    Ports
}

// ManagedFace is what a platform that manages the component can do to it
// (#3633): read its output volume, set it, and reboot it. It is the
// component's own account of what each does to its state, so the platform's
// simulator never needs to know the component's state paths. A nil function
// is something the component cannot be asked.
type ManagedFace struct {
	// Volume is the output volume as a ratio from 0 to 1, false when the
	// component has none.
	Volume func(d Component) (ratio float64, ok bool)
	// SetVolume is the state a volume change writes.
	SetVolume func(d Component, ratio float64) []surface.Change
	// Reboot is the state a reboot writes. It is what clears a hang too.
	Reboot func(d Component) []surface.Change
}

// Outlet is one switched outlet of a power source as it reads now (#2915):
// its id as the source numbers it (the outlet a power dependency names),
// whether it is on, and when it last switched on and off. A zero time is a
// switch that has not happened since the component started: an outlet on
// with no OnAt has been on all along.
type Outlet struct {
	ID          string
	On          bool
	OnAt, OffAt time.Time
	// StatePath is the state path holding whether the outlet is on, so the
	// engine can read a pin that holds it before the settle writes the pin
	// (#3807). Empty for a source that offers none.
	StatePath string
}

// OutletsFunc reads a power source's outlets from its state. The engine reads
// it to power what each outlet feeds.
type OutletsFunc func(d Component) []Outlet

// Spec is a Go component family: one API, its models as a table. A family
// package exports a func Spec() spec.Spec; the registry (sim/component, whose
// list make gen writes) collects them.
type Spec struct {
	// Name is the family's id: what a fleet snapshot carries as the profile
	// name, and a product of the same name resolves to the family itself.
	Name string
	// Identity is the family's own; a Model's identity overrides it.
	Identity Identity
	// Models is the table of products the family serves.
	Models []Model
	// Interfaces are the surfaces and ports the family serves. They declare
	// protocol, port, auth and sessions; what answers on them is Handlers.
	Interfaces []wire.Interface
	// State is the state tree with its defaults.
	State map[string]any
	// HTTP and Commands are the protocol handlers.
	HTTP     []HTTPRoute
	Commands []Command
	// Animate is the behavior seam (see Animator).
	Animate Animator
	// Ticks are the family's typed behaviors (see Tick).
	Ticks []Tick
	// Surface builds the shared protocol surfaces the family serves (see
	// SurfaceFunc).
	Surface SurfaceFunc
	// Elapsed are the read-derived uptimes the component reports (see Elapsed).
	Elapsed []Elapsed
	// Push is the face of a family that reports by pushing, nil for one that
	// does not (#2836).
	Push *PushFace
	// Webhook says how a simulator subscribes the family's service to a webhook
	// endpoint, and which driver receives its posts, nil for none (#2836).
	Webhook *wire.WebhookSubscribe
	// Outlets is the face of a power source (#2915): the switched outlets it
	// feeds other components from, nil for a family that powers nothing.
	Outlets OutletsFunc
	// Faults are the named ways the component fails inside itself (see
	// Fault), which a scene or an operator plants by name (#3175).
	Faults []Fault
	// Managed is what a platform that manages the component can ask of it
	// (#3633), nil for a component no platform manages.
	Managed *ManagedFace
	// Hung says the component has locked up and answers nothing on the
	// network until it is rebooted (#3633), read from the state a fault holds.
	// The engine keeps a hung component dark, as it does an unplugged one.
	Hung func(d Component) bool
	// Ports are the component's ports and its own power, as expressions the
	// engine works out each settle (#3831); the zero Ports is a product with
	// no ports of its own, powered by whatever feeds it.
	Ports Ports
}

// validate refuses a family the engine could not serve faithfully.
func (s Spec) validate() error {
	if s.Name == "" {
		return fmt.Errorf("a family has no name")
	}
	// A family of one product may be named for it: its one row then carries
	// the identity of the family's own name.
	seen := map[string]bool{}
	for _, m := range s.Models {
		if m.Product == "" {
			return fmt.Errorf("family %q has a model with no product", s.Name)
		}
		if seen[m.Product] {
			return fmt.Errorf("family %q lists product %q twice", s.Name, m.Product)
		}
		seen[m.Product] = true
		if m.BootDelay < 0 {
			return fmt.Errorf("family %q product %q has a negative boot delay", s.Name, m.Product)
		}
	}
	if s.Identity.BootDelay < 0 {
		return fmt.Errorf("family %q has a negative boot delay", s.Name)
	}
	if err := wire.ValidateInterfaces(s.Interfaces); err != nil {
		return fmt.Errorf("family %q: %w", s.Name, err)
	}
	if err := validateElapsed(s.Name, s.Elapsed); err != nil {
		return err
	}
	if err := validateFaults(s.Name, s.State, s.Faults); err != nil {
		return err
	}
	if err := validatePorts(s.Name, s.State, s.Ports); err != nil {
		return err
	}
	for _, m := range s.Models {
		if err := validateFaults(s.Name+" "+m.Product, mergeState(s.State, m.State), m.Faults); err != nil {
			return err
		}
		if m.Ports != nil {
			if err := validatePorts(s.Name+" "+m.Product, mergeState(s.State, m.State), *m.Ports); err != nil {
				return err
			}
		}
	}
	if s.Push != nil && (s.Push.Record == nil || s.Push.Key == "" || s.Push.Every < time.Second) {
		return fmt.Errorf("family %q has a push face with no record, no record key or a cadence under a second", s.Name)
	}
	routes := map[string]bool{}
	for _, r := range s.HTTP {
		if routes[r.Match] {
			return fmt.Errorf("family %q lists route %q twice", s.Name, r.Match)
		}
		routes[r.Match] = true
		method, path, ok := strings.Cut(r.Match, " ")
		if !ok || method == "" || !strings.HasPrefix(path, "/") {
			return fmt.Errorf("family %q route %q: expected 'METHOD /path'", s.Name, r.Match)
		}
		if r.Handle == nil {
			return fmt.Errorf("family %q route %q has no handler", s.Name, r.Match)
		}
		if method != strings.ToUpper(method) {
			return fmt.Errorf("family %q route %q: the method is upper case", s.Name, r.Match)
		}
		if err := validateSegments(path); err != nil {
			return fmt.Errorf("family %q route %q: %w", s.Name, r.Match, err)
		}
	}
	for _, t := range s.Ticks {
		if t.Name == "" || t.Run == nil || t.Interval <= 0 {
			return fmt.Errorf("family %q has a tick with no name, no func or no interval", s.Name)
		}
	}
	cmds := map[string]bool{}
	for _, c := range s.Commands {
		if c.Match == "" || c.Handle == nil {
			return fmt.Errorf("family %q has a command with no match or no handler", s.Name)
		}
		if cmds[c.Match] {
			return fmt.Errorf("family %q lists command %q twice", s.Name, c.Match)
		}
		cmds[c.Match] = true
		if c.Face != "" && !lineFace(s.Interfaces, c.Face) {
			return fmt.Errorf("family %q lists command %q under %q, which is no line interface", s.Name, c.Match, c.Face)
		}
	}
	if len(s.HTTP) > 0 && !hasProtocol(s.Interfaces, "http") {
		return fmt.Errorf("family %q has HTTP routes and no http interface", s.Name)
	}
	if len(s.Commands) > 0 && !hasProtocol(s.Interfaces, "ssh", "telnet", "tcp", "udp") {
		return fmt.Errorf("family %q has commands and no ssh, telnet, tcp or udp interface", s.Name)
	}
	return nil
}

// lineFace says an interface of that name speaks a line protocol.
func lineFace(ifaces []wire.Interface, name string) bool {
	for _, i := range ifaces {
		if i.Name == name {
			return hasProtocol([]wire.Interface{i}, "ssh", "telnet", "tcp", "udp")
		}
	}
	return false
}

func hasProtocol(ifaces []wire.Interface, protocols ...string) bool {
	for _, i := range ifaces {
		for _, p := range protocols {
			if i.Protocol == p {
				return true
			}
		}
	}
	return false
}

// listingComponent is the Component a family's SurfaceFunc is built against to list
// what it serves (the console's surface): it holds no state, so a surface that
// reads only as it is read lists without a component behind it.
type listingComponent struct{}

func (listingComponent) ComponentID() string               { return "" }
func (listingComponent) Hostname() string                  { return "" }
func (listingComponent) IP() string                        { return "" }
func (listingComponent) Model() Model                      { return Model{} }
func (listingComponent) Read(string) any                   { return nil }
func (listingComponent) Default(string) any                { return nil }
func (listingComponent) State() map[string]any             { return map[string]any{} }
func (listingComponent) Write(string, any) error           { return nil }
func (listingComponent) WriteMany(...surface.Change) error { return nil }
func (listingComponent) Now() time.Time                    { return time.Time{} }
func (listingComponent) Publish(Event)                     {}
