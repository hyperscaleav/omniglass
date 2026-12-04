package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/sim/impair"
	"github.com/hyperscaleav/omniglass/sim/spec"
)

type impairmentFields struct {
	Unplugged bool              `json:"unplugged" required:"false" doc:"Dark on every protocol: connects time out, datagrams and pings go unanswered"`
	LatencyMs int               `json:"latency_ms" required:"false" minimum:"0" maximum:"10000" doc:"Delay added to traffic toward the device, in milliseconds"`
	JitterMs  int               `json:"jitter_ms" required:"false" minimum:"0" doc:"Variation on the delay, in milliseconds; at most the latency"`
	LossPct   float64           `json:"loss_pct" required:"false" minimum:"0" maximum:"100" doc:"Share of packets toward the device dropped, in percent, to hundredths"`
	RateKbit  int               `json:"rate_kbit" required:"false" minimum:"0" maximum:"10000000" doc:"Bandwidth limit on the device's link, both ways, in kilobits per second; 0 is unlimited"`
	Faults    []deviceFaultBody `json:"faults,omitempty" required:"false" maxItems:"8" doc:"Named faults planted inside the device, not on its link (a lamp near the end of its life, no signal on an input), each by a name its simulated family declares (the simulation view's fault_choices), at most once; the simulator holds the state each one sets until it is cleared"`
}

type deviceFaultBody struct {
	Name  string `json:"name" minLength:"1" maxLength:"64" doc:"The fault, by the name the device's simulated family declares it (lamp-near-end, filter-due, no-sync)"`
	Input string `json:"input,omitempty" required:"false" maxLength:"64" doc:"For a fault that takes an input (no-sync), the input it is on; empty is the input the device has selected, followed as it changes"`
}

// impairmentOf is the simulator's impairment from the route's body.
func impairmentOf(f impairmentFields) impair.Impairment {
	imp := impair.Impairment{Unplugged: f.Unplugged, LatencyMs: f.LatencyMs, JitterMs: f.JitterMs, LossPct: f.LossPct, RateKbit: f.RateKbit}
	for _, x := range f.Faults {
		imp.Faults = append(imp.Faults, impair.DeviceFault{Name: x.Name, Input: x.Input})
	}
	return imp
}

// fieldsOf is the route's body of an impairment.
func fieldsOf(imp impair.Impairment) impairmentFields {
	f := impairmentFields{Unplugged: imp.Unplugged, LatencyMs: imp.LatencyMs, JitterMs: imp.JitterMs, LossPct: imp.LossPct, RateKbit: imp.RateKbit}
	for _, x := range imp.Faults {
		f.Faults = append(f.Faults, deviceFaultBody{Name: x.Name, Input: x.Input})
	}
	return f
}

// faultChoiceBody is one fault a device's simulated family declares.
type faultChoiceBody struct {
	Name    string   `json:"name" doc:"The fault's name, what an impairment plants it by"`
	Summary string   `json:"summary" doc:"What the fault is, in one line"`
	Inputs  []string `json:"inputs,omitempty" doc:"The inputs a fault that takes one may be planted on; absent for a fault that takes none"`
}

// faultChoices is the faults the simulated family of a product declares, none
// for a product the simulator does not serve.
func faultChoices(product string) []faultChoiceBody {
	cat, err := simCatalog()
	if err != nil {
		return nil
	}
	r, ok := cat.ForProduct(product)
	if !ok {
		return nil
	}
	var out []faultChoiceBody
	for _, f := range spec.FaultsOf(r.Definition) {
		out = append(out, faultChoiceBody{Name: f.Name, Summary: f.Summary, Inputs: f.Inputs})
	}
	return out
}

// checkFaults refuses a fault the product's simulated family does not declare,
// an input a fault does not offer, and an input on a fault that takes none,
// naming what the family offers.
func checkFaults(product string, faults []impair.DeviceFault) error {
	if len(faults) == 0 {
		return nil
	}
	choices := faultChoices(product)
	names := make([]string, len(choices))
	for i, c := range choices {
		names[i] = c.Name
	}
	for _, f := range faults {
		i := slices.IndexFunc(choices, func(c faultChoiceBody) bool { return c.Name == f.Name })
		switch {
		case i < 0 && len(choices) == 0:
			return fmt.Errorf("fault %s: the device's simulated family declares no faults", f.Name)
		case i < 0:
			return fmt.Errorf("fault %s is not one the device's family declares (it offers %s)", f.Name, strings.Join(names, ", "))
		case f.Input != "" && len(choices[i].Inputs) == 0:
			return fmt.Errorf("fault %s takes no input", f.Name)
		case f.Input != "" && !slices.Contains(choices[i].Inputs, f.Input):
			return fmt.Errorf("fault %s offers no input %q (it offers %s)", f.Name, f.Input, strings.Join(choices[i].Inputs, ", "))
		}
	}
	return nil
}

type impairmentPathInput struct {
	Name string `path:"name" doc:"The simulated component's name, or a dotted address"`
}

type setImpairmentInput struct {
	Name string `path:"name" doc:"The simulated component's name, or a dotted address"`
	Body impairmentFields
}

type impairmentOutput struct {
	Body impairmentFields
}

func registerImpairmentRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-component-impairment",
		Method:      http.MethodGet,
		Path:        "/components/{name}/impairment",
		Summary:     "Get what is broken on a simulated component",
		Description: "The impairment an operator set on a simulated component (unplugged, or a degraded link, and the named faults planted inside it), applied by the simulator beside its outpost when that simulator runs with impairments and NET_ADMIN. A healthy device reads all zero. Gated by simulation:read; the component resolves within the caller's component read scope.",
	}, "simulation", "read"), func(ctx context.Context, in *impairmentPathInput) (*impairmentOutput, error) {
		id, err := gw.ResolveActionTarget(ctx, "component", in.Name, a.scopeFor(ctx, "component", "read"), a.scopeFor(ctx, "simulation", "read"))
		if err != nil {
			return nil, mapComponentErr(err)
		}
		imp, err := gw.GetSimImpairment(ctx, id)
		if err != nil {
			return nil, huma.Error500InternalServerError("get impairment")
		}
		return &impairmentOutput{Body: fieldsOf(imp)}, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "set-component-impairment",
		Method:      http.MethodPut,
		Path:        "/components/{name}/impairment",
		Summary:     "Break or repair a simulated component",
		Description: "Sets what is broken on a simulated component: unplugged, or a link with added latency, jitter, loss or a rate limit, and named faults inside it that its simulated family declares (a lamp near the end of its life, a filter due, no signal on an input), which the simulator holds on the component's state until they are cleared. It replaces the whole impairment, so a field left out reads as zero (setting a latency on an unplugged device plugs it back in); an empty body repairs it. Returns the impairment as stored, loss rounded to hundredths. Audited. The simulator beside the component's outpost applies it on its next pull. Gated by simulation:update, whose scope is resolved on the component tier; a component outside the caller's component:read is a non-disclosing 404, and one it can read but not impair is a 403. Jitter above latency, a value outside its range, a fault the component's family does not declare, a fault twice, or an input its fault does not offer is a 422.",
	}, "simulation", "update"), func(ctx context.Context, in *setImpairmentInput) (*impairmentOutput, error) {
		id, err := gw.ResolveActionTarget(ctx, "component", in.Name, a.scopeFor(ctx, "component", "read"), a.scopeFor(ctx, "simulation", "update"))
		if err != nil {
			return nil, mapComponentErr(err)
		}
		imp := impairmentOf(in.Body)
		if len(imp.Faults) > 0 {
			c, err := gw.GetComponent(ctx, id, a.scopeFor(ctx, "component", "read"))
			if err != nil {
				return nil, mapComponentErr(err)
			}
			product := ""
			if c.ProductHandle != nil {
				product = *c.ProductHandle
			}
			if err := checkFaults(product, imp.Faults); err != nil {
				return nil, huma.Error422UnprocessableEntity(err.Error())
			}
		}
		stored, err := gw.SetSimImpairment(ctx, actorID(ctx), id, imp)
		if err != nil {
			if errors.Is(err, storage.ErrSimImpairmentInvalid) {
				return nil, huma.Error422UnprocessableEntity(err.Error())
			}
			return nil, huma.Error500InternalServerError("set impairment")
		}
		return &impairmentOutput{Body: fieldsOf(stored)}, nil
	})
}
