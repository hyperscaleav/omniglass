package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/danielgtaylor/huma/v2"

	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/sim/impair"
	"github.com/hyperscaleav/omniglass/sim/spec"
)

type impairmentFields struct {
	Unplugged bool                 `json:"unplugged" required:"false" doc:"Dark on every protocol: connects time out, datagrams and pings go unanswered"`
	LatencyMs int                  `json:"latency_ms" required:"false" minimum:"0" maximum:"10000" doc:"Delay added to traffic toward the device, in milliseconds"`
	JitterMs  int                  `json:"jitter_ms" required:"false" minimum:"0" doc:"Variation on the delay, in milliseconds; at most the latency"`
	LossPct   float64              `json:"loss_pct" required:"false" minimum:"0" maximum:"100" doc:"Share of packets toward the device dropped, in percent, to hundredths"`
	RateKbit  int                  `json:"rate_kbit" required:"false" minimum:"0" maximum:"10000000" doc:"Bandwidth limit on the device's link, both ways, in kilobits per second; 0 is unlimited"`
	Faults    []componentFaultBody `json:"faults,omitempty" required:"false" maxItems:"8" example:"[{\"name\":\"lamp-near-end\"}]" doc:"Named faults planted inside the device, not on its link (a lamp near the end of its life, no signal on an input), each by a name its simulated family declares (the simulation view's fault_choices), at most once; the simulator holds the state each one sets until it is cleared"`
}

type componentFaultBody struct {
	Name  string `json:"name" minLength:"1" maxLength:"64" doc:"The fault, by the name the device's simulated family declares it (lamp-near-end, filter-due, no-sync)"`
	Input string `json:"input,omitempty" required:"false" maxLength:"64" doc:"For a fault that takes an input (no-sync), the input it is on; empty is the input the device has selected, followed as it changes"`
}

// impairmentOf is the simulator's impairment from the route's body.
func impairmentOf(f impairmentFields) impair.Impairment {
	imp := impair.Impairment{Unplugged: f.Unplugged, LatencyMs: f.LatencyMs, JitterMs: f.JitterMs, LossPct: f.LossPct, RateKbit: f.RateKbit}
	for _, x := range f.Faults {
		imp.Faults = append(imp.Faults, impair.ComponentFault{Name: x.Name, Input: x.Input})
	}
	return imp
}

// fieldsOf is the route's body of an impairment.
func fieldsOf(imp impair.Impairment) impairmentFields {
	f := impairmentFields{Unplugged: imp.Unplugged, LatencyMs: imp.LatencyMs, JitterMs: imp.JitterMs, LossPct: imp.LossPct, RateKbit: imp.RateKbit}
	for _, x := range imp.Faults {
		f.Faults = append(f.Faults, componentFaultBody{Name: x.Name, Input: x.Input})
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
	for _, f := range spec.FaultsOfProduct(r) {
		out = append(out, faultChoiceBody{Name: f.Name, Summary: f.Summary, Inputs: f.Inputs})
	}
	return out
}

// checkFaults refuses a fault the product's simulated family does not
// declare, an input a fault does not offer, and an input on a fault that takes
// none (spec.CheckFault), naming what the family offers.
func checkFaults(product string, faults []impair.ComponentFault) error {
	cat, err := simCatalog()
	if err != nil {
		return err
	}
	r, ok := cat.ForProduct(product)
	for _, f := range faults {
		if !ok {
			return fmt.Errorf("fault %s: the component is of no product the simulator serves", f.Name)
		}
		if err := spec.CheckFaultIn(spec.FaultsOfProduct(r), f.Name, f.Input); err != nil {
			return err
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
		Description: "The impairment an operator set on a simulated component (unplugged, or a degraded link, and the named faults planted inside it), applied by the simulator beside its outpost when that simulator runs with impairments and NET_ADMIN. A healthy device reads all zero. Gated by simulation:read, which must reach the component: one outside the caller's component:read is a non-disclosing 404, and one it can open without simulation:read covering it is a 403. When another component's simulation answers for this one, what is broken on that one, for a caller who may read it; for anyone else it reads all zero, since nothing stored on this one is applied there. A component on two outposts is read on the one its first endpoint is on.",
	}, "simulation", "read"), func(ctx context.Context, in *impairmentPathInput) (*impairmentOutput, error) {
		id, err := simulationTarget(ctx, a, gw, in.Name, "read")
		if err != nil {
			return nil, err
		}
		// What is broken on the one that answers, where the caller may read it.
		_, d, err := simulationDevice(ctx, gw, id, a.scopeFor(ctx, "component", "read"), a.scopeFor(ctx, "simulation", "read"))
		if err != nil {
			return nil, huma.Error500InternalServerError("get impairment")
		}
		if d.AnsweredBy != nil {
			// The caller may not read the one that answers, and nothing stored on
			// this one is applied.
			return &impairmentOutput{Body: fieldsOf(impair.Impairment{})}, nil
		}
		if d.ComponentID != "" {
			id = d.ComponentID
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
		Description: "Sets what is broken on a simulated component: unplugged, or a link with added latency, jitter, loss or a rate limit, and named faults inside it that its simulated family declares (a lamp near the end of its life, a filter due, no signal on an input), which the simulator holds on the component's state until they are cleared. It replaces the whole impairment, so a field left out reads as zero (setting a latency on an unplugged device plugs it back in); an empty body repairs it. Returns the impairment as stored, loss rounded to hundredths. Audited. The simulator beside the component's outpost applies it on its next pull. Gated by simulation:update, which must reach the component: one outside the caller's component:read is a non-disclosing 404, and one it can open without simulation:update covering it is a 403. When another component's simulation answers for this one, on any outpost it is on, the caller needs the same on that one too, or it is a 403, and the change is stored on every one that answers for it, this one among them where it answers for itself; otherwise whatever was left on this one is cleared. Jitter above latency, a value outside its range, a fault the component's family does not declare, a fault twice, or an input its fault does not offer is a 422.",
	}, "simulation", "update"), func(ctx context.Context, in *setImpairmentInput) (*impairmentOutput, error) {
		target, err := simulationChange(ctx, a, gw, in.Name)
		if err != nil {
			return nil, err
		}
		// The simulator applies only what is stored on the one that answers. A
		// component on two outposts may have two, and a change is stored on each;
		// whatever was left on one nothing answers with is cleared.
		id, on := target.lands(), []string{target.lands()}
		split, err := gw.SplitSimDevices(ctx, []string{target.id})
		if err != nil {
			return nil, huma.Error500InternalServerError("set impairment")
		}
		for _, d := range split {
			if !slices.Contains(on, d.ComponentID) {
				on = append(on, d.ComponentID)
			}
		}
		var also []storage.SimAlso
		for _, comp := range on[1:] {
			also = append(also, storage.SimAlso{ComponentID: comp, Applied: true})
		}
		if !slices.Contains(on, target.id) {
			also = append(also, storage.SimAlso{ComponentID: target.id})
		}
		imp := impairmentOf(in.Body)
		if len(imp.Faults) > 0 {
			for _, comp := range on {
				c, err := gw.GetComponent(ctx, comp, a.scopeFor(ctx, "component", "read"))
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
		}
		stored, err := gw.SetSimImpairment(ctx, actorID(ctx), id, imp, also...)
		if err != nil {
			if errors.Is(err, storage.ErrSimImpairmentInvalid) {
				return nil, huma.Error422UnprocessableEntity(err.Error())
			}
			return nil, huma.Error500InternalServerError("set impairment")
		}
		return &impairmentOutput{Body: fieldsOf(stored)}, nil
	})
}
