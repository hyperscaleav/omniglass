package api

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A component's ports (#3808, the port model of #3804): each row of a poll
// its driver declares as ports, named by the instance its data is reported
// under, with its port type, its protocols, every value reported under it,
// the rows the driver maps to it (an LLDP neighbor) and what is plugged into
// it. Gated and scoped as the component's other reads: an out-of-scope
// component is a non-disclosing 404, a plugged-in component the reader
// cannot read is its name and label alone (ADR-4472), and its system
// is named only when the reader can read the system.

type listPortsInput struct {
	Name string `path:"name" doc:"The component's name, or a dotted address (e.g. boi.17c.415a.$comp.display-1)" example:"core-switch"`
}

type portProtocolBody struct {
	Name  string `json:"name" doc:"The protocol, as a driver names it (network, poe, ac_power)"`
	Label string `json:"label" doc:"How the console names it (Network, PoE, AC power)"`
	Fact  string `json:"fact" enum:"link,power" doc:"The word rules use for what the port says about it: link (is the link up) or power (is power flowing)"`
}

type portValueBody struct {
	Key    string          `json:"key" doc:"The property or metric name"`
	Label  string          `json:"label,omitempty" required:"false" doc:"The key's human label; omitted when unset"`
	Lane   string          `json:"lane" enum:"property,metric" doc:"Which catalog the key is: a property (a state) or a metric (a number)"`
	Unit   string          `json:"unit,omitempty" required:"false" doc:"A metric's display unit; omitted when it names none"`
	Value  json.RawMessage `json:"value" doc:"Its latest value under the port's instance"`
	TS     time.Time       `json:"ts" doc:"When that value was taken"`
	Lookup bool            `json:"lookup,omitempty" required:"false" doc:"True on a key the driver's port_of finds this port by (a switch's port-index): a join key rather than a fact about the port, which the console's Ports card leaves out; omitted when false"`
}

type portRowBody struct {
	Row      string          `json:"row" doc:"What the row is, as its driver names it (neighbor, address)"`
	Instance string          `json:"instance" doc:"The row's own instance, as its table names it (0.3.1)"`
	Values   []portValueBody `json:"values" doc:"The row's latest values"`
}

type portEndBody struct {
	ID          string `json:"id" format:"uuid" doc:"The plugged-in component's id, to open its page"`
	Name        string `json:"name" doc:"The plugged-in component's name"`
	Label       string `json:"label" doc:"Its label; empty when it has none"`
	SystemLabel string `json:"system_label" doc:"The label of the system it serves first, which tells two components of one label apart; empty when it serves none or the reader cannot read that system"`
	Kind        string `json:"kind" enum:"hdmi-cable,network-link,power-cord,rs232-control,speaker-wire" doc:"The kind of connection it is plugged in by, such as power-cord or network-link"`
}

type portBody struct {
	Name      string             `json:"name" doc:"The port's name: the instance its data is reported under (ge2, 3)"`
	Row       string             `json:"row" doc:"What one row of its table is, as its driver names it (port, outlet)"`
	Type      string             `json:"type" doc:"Its port type, the physical side (rj45, iec-outlet)"`
	TypeLabel string             `json:"type_label" doc:"How the console names its port type (RJ45, IEC outlet)"`
	Protocols []portProtocolBody `json:"protocols" doc:"What it carries, the logical side, as its driver declares them"`
	Presence  string             `json:"presence" enum:"live,missing" doc:"live while its table's latest complete read saw it; missing once one no longer did"`
	StateKey  string             `json:"state_key,omitempty" required:"false" doc:"The key it reports its first protocol's fact under (link-state, outlet-state); omitted when it reports none"`
	Values    []portValueBody    `json:"values" doc:"Every value reported under the port's instance, in the order its reads lay them out"`
	Rows      []portRowBody      `json:"rows" doc:"The live rows of other tables the driver maps to this port by its port_of lookup (an LLDP neighbor, a learned address)"`
	PluggedIn []portEndBody      `json:"plugged_in" doc:"The components plugged into the port that the reader can read, by name"`
	Unopened  []NameRef          `json:"unopened,omitempty" doc:"The components plugged into the port that the reader cannot open, by name and label alone (ADR-4472); absent when there are none"`
}

type listPortsOutput struct {
	Body struct {
		Component string     `json:"component" doc:"The component's name, as the request addressed it"`
		Ports     []portBody `json:"ports" doc:"Its ports in natural order (ge2 before ge10); empty when no driver of its endpoints declares ports"`
	}
}

func toPortValueBodies(in []storage.PortValue) []portValueBody {
	out := make([]portValueBody, 0, len(in))
	for _, v := range in {
		out = append(out, portValueBody{Key: v.Key, Label: v.Label, Lane: v.Lane, Unit: v.Unit, Value: v.Value, TS: v.TS, Lookup: v.Lookup})
	}
	return out
}

func toPortBodies(in []storage.Port) []portBody {
	out := make([]portBody, 0, len(in))
	for _, p := range in {
		b := portBody{Name: p.Name, Row: p.Row, Type: p.Type, TypeLabel: p.TypeLabel, Presence: p.Presence, StateKey: p.StateKey,
			Protocols: make([]portProtocolBody, 0, len(p.Protocols)), Values: toPortValueBodies(p.Values),
			Rows: make([]portRowBody, 0, len(p.Rows)), PluggedIn: make([]portEndBody, 0, len(p.PluggedIn)), Unopened: nameRefs(p.Unopened)}
		for _, pr := range p.Protocols {
			b.Protocols = append(b.Protocols, portProtocolBody{Name: pr.Name, Label: pr.Label, Fact: pr.Fact})
		}
		for _, r := range p.Rows {
			b.Rows = append(b.Rows, portRowBody{Row: r.Row, Instance: r.Instance, Values: toPortValueBodies(r.Values)})
		}
		for _, e := range p.PluggedIn {
			b.PluggedIn = append(b.PluggedIn, portEndBody{ID: e.ID, Name: e.Name, Label: e.Label, SystemLabel: e.SystemLabel, Kind: e.Kind})
		}
		out = append(out, b)
	}
	return out
}

func registerComponentPortRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-component-ports",
		Method:      http.MethodGet,
		Path:        "/components/{name}/ports",
		Summary:     "List a component's ports",
		Description: "Every port of the component: each row of a table one of its endpoints' drivers declares as ports (`port:` on the poll), named by the instance its data is reported under (ge2, 3), with its port type, the protocols it carries, every value reported under it, the rows of other tables the driver maps to it (`port_of:`, an LLDP neighbor), and the components plugged into it. Nothing is stored for a port: it is read from what the device reports. Gated by component:read; an out-of-scope component is a non-disclosing 404, and a plugged-in component the reader cannot read is its name and label alone, under unopened.",
	}, "component", "read"), func(ctx context.Context, in *listPortsInput) (*listPortsOutput, error) {
		ports, err := gw.ComponentPorts(ctx, in.Name, a.scopeFor(ctx, "component", "read"), a.scopeFor(ctx, "system", "read"))
		if err != nil {
			return nil, mapComponentErr(err)
		}
		out := &listPortsOutput{}
		out.Body.Component = in.Name
		out.Body.Ports = toPortBodies(ports)
		return out, nil
	})
}
