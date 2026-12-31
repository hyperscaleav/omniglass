package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// What feeds a component (#3753): the PDU outlet or switch port its power
// connection names, and whether it can be power cycled there. Gated and scoped
// as the component's other reads. A PDU or switch the reader may not open is
// named, with no id.

type getPowerInput struct {
	Name string `path:"name" doc:"The component's name, or a dotted address (e.g. boi.17c.415a.$comp.display-1)" example:"display-1"`
}

type powerSupplyBody struct {
	CommandType string   `json:"command_type" enum:"power-cycle,poe-cycle" doc:"The command that cycles it: power-cycle for a PDU outlet, poe-cycle for a switch port"`
	Feeder      string   `json:"feeder" doc:"The PDU or switch that feeds the component, by name"`
	FeederLabel string   `json:"feeder_label,omitempty" required:"false" doc:"Its label; absent when it has none"`
	FeederID    string   `json:"feeder_id,omitempty" required:"false" doc:"Its uuid; absent where you may not read it (component:read)"`
	Hidden      bool     `json:"hidden,omitempty" required:"false" doc:"True when the PDU or switch is outside your component:read: it is named, and nothing else of it is given"`
	Port        string   `json:"port,omitempty" required:"false" doc:"The outlet or port, as the PDU or switch names it (4, ge3); absent when hidden"`
	PortWord    string   `json:"port_word" enum:"outlet,port" doc:"What to call it"`
	State       string   `json:"state,omitempty" required:"false" doc:"The outlet's or port's own reported on or off; absent when it has reported neither"`
	Current     *float64 `json:"current,omitempty" required:"false" doc:"An outlet's measured current in amperes; absent when it reports none, and when hidden"`
}

type powerOutput struct {
	Body struct {
		Component   string            `json:"component" doc:"The component's name"`
		Supplies    []powerSupplyBody `json:"supplies" doc:"What its power connections say feeds it; empty when none does"`
		CommandType string            `json:"command_type,omitempty" required:"false" doc:"The command that power cycles it; absent unless exactly one thing feeds it"`
		Refusal     string            `json:"refusal,omitempty" required:"false" doc:"Why it cannot be power cycled now, in words; absent when it can"`
		// A count only: it includes components the caller may not read.
		NetworkDependents int `json:"network_dependents,omitempty" required:"false" doc:"How many components get their network through this one, however far down, so lose it while it restarts; counts ones you may not read and names none; absent when there are none, and unless exactly one thing feeds it"`
	}
}

func registerComponentPowerRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-component-power",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/components/{name}/power",
		Summary:     "Read what feeds a component",
		Description: "The PDU outlet or switch PoE port that feeds the component, as its power connections say, with the state and current that outlet or port reports, and why it cannot be power cycled now when it cannot. Issue the command it names (command:issue) to cycle it. Gated by component:read; an out-of-scope component is a non-disclosing 404. A PDU or switch the reader may not read is given by name and label alone: no id, outlet or port, state or current.",
	}, "component", "read"), func(ctx context.Context, in *getPowerInput) (*powerOutput, error) {
		power, err := gw.ComponentPower(ctx, in.Name, a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, mapComponentErr(err)
		}
		out := &powerOutput{}
		out.Body.Component = power.Component
		out.Body.CommandType = power.CommandType
		out.Body.Refusal = power.Refusal
		out.Body.NetworkDependents = power.NetworkDependents
		out.Body.Supplies = make([]powerSupplyBody, 0, len(power.Supplies))
		for _, s := range power.Supplies {
			out.Body.Supplies = append(out.Body.Supplies, powerSupplyBody{CommandType: s.CommandType, Feeder: s.Feeder, FeederLabel: s.FeederLabel,
				FeederID: s.FeederID, Hidden: s.FeederHidden, Port: s.Port, PortWord: s.PortWord, State: s.State, Current: s.Current})
		}
		return out, nil
	})
}
