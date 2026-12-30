package api

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

type calcMemberBody struct {
	Key         string `json:"key" doc:"The input key the member held no value of"`
	Component   string `json:"component" doc:"The member component, by name"`
	ComponentID string `json:"component_id" doc:"The member component's uuid"`
}

type calcStaleBody struct {
	Key         string `json:"key" doc:"The input key"`
	Component   string `json:"component" doc:"The component the instance is on, by name"`
	ComponentID string `json:"component_id" doc:"The component's uuid"`
	Instance    string `json:"instance" doc:"The instance left out as stale"`
}

type calcOwnerStateBody struct {
	Owner            string           `json:"owner" doc:"The owner, by name, resolved now"`
	OwnerID          string           `json:"owner_id" doc:"The owner's uuid"`
	Value            json.RawMessage  `json:"value,omitempty" required:"false" doc:"The value the rule last computed on the owner; absent when it could not compute"`
	ComputedAt       *time.Time       `json:"computed_at,omitempty" required:"false" doc:"When the rule last computed on the owner; absent when it has not yet"`
	RuleVersion      int              `json:"rule_version,omitempty" required:"false" doc:"The rule version that computed it"`
	Missing          []string         `json:"missing" doc:"The input keys no value was found for (nothing was written)"`
	Skipped          []calcMemberBody `json:"skipped" doc:"A system rule's members that held no value of an input, those the caller may read"`
	SkippedHidden    int              `json:"skipped_hidden" doc:"How many more skipped members the caller may not read (counted, never named)"`
	Stale            []calcStaleBody  `json:"stale" doc:"The instances an input's list left out as stale, on components the caller may read"`
	StaleHidden      int              `json:"stale_hidden" doc:"How many more stale instances are on components the caller may not read"`
	Error            string           `json:"error,omitempty" required:"false" doc:"Why the rule could not compute (a run-time failure, a reduce that no longer compiles, a database fault it is backing off from)"`
	NoMembersSince   *time.Time       `json:"no_members_since,omitempty" required:"false" doc:"A system with no slot-bound members since then: the rule writes nothing and its last value stands, unsupported"`
	Pending          bool             `json:"pending" doc:"The owner is marked for the next tick"`
	DueAt            *time.Time       `json:"due_at,omitempty" required:"false" doc:"When a deferred mark (a failed computation backing off) is due"`
	WindowStart      *time.Time       `json:"window_start,omitempty" required:"false" doc:"Where the span of the rule's first fold input began when it last computed: its window resolved at the database clock's now; absent when the rule reads no fold"`
	WindowEnd        *time.Time       `json:"window_end,omitempty" required:"false" doc:"Where that span ends (a calendar period's end, past now while the period runs); absent when the rule reads no fold"`
	CoveredFrom      *time.Time       `json:"covered_from,omitempty" required:"false" doc:"Where the part of the span recorded data covers began: the span's start when a value was carried into it, else the key's first transition (a property) or first sample (a metric) in it (an owner created mid-window covers less); absent when the fold found no value"`
	CoveredThrough   *time.Time       `json:"covered_through,omitempty" required:"false" doc:"Where the covered part ends: the sooner of the span's end and now; absent when the fold found no value"`
	InputsCapturedAt *time.Time       `json:"inputs_captured_at,omitempty" required:"false" doc:"The time of the newest input sample the last computation read; absent before the first computation"`
	InputsChangedAt  *time.Time       `json:"inputs_changed_at,omitempty" required:"false" doc:"When an input last moved: the time of the newest input sample when the computation found one newer than the one before it, or the computation's own time when an input's newest sample changed with no newer one (a late, older sample on one input). A computation the skip passed over writes nothing, so this stays put while the inputs do"`
}

type calcRuleStateInput struct {
	Name  string `path:"name" doc:"The rule's name (its uuid is accepted too)"`
	Limit int    `query:"limit" default:"100" minimum:"1" maximum:"1000" doc:"The most owners to list, in state order: failing, pending, missing an input (or with no members), valued, each by name"`
}

type calcRuleStateOutput struct {
	Body struct {
		Owners       []calcOwnerStateBody `json:"owners" doc:"The rule's state on the owners the caller may read, at most limit of them: failing first, then pending, then those it wrote nothing for (an input missing, a system with no members), then those holding a value, each by name"`
		Total        int                  `json:"total" doc:"How many owners the caller may read the rule has state or a mark on, listed or not"`
		PendingDepth int                  `json:"pending_depth" doc:"How many of those owners are pending, listed or not (only owners the caller may read are counted)"`
	}
}

func toMemberBodies(in []storage.CalcMemberRef) []calcMemberBody {
	out := make([]calcMemberBody, len(in))
	for i, m := range in {
		out[i] = calcMemberBody{Key: m.Key, Component: m.ComponentName, ComponentID: m.ComponentID}
	}
	return out
}

func toStaleBodies(in []storage.CalcStaleRef) []calcStaleBody {
	out := make([]calcStaleBody, len(in))
	for i, s := range in {
		out[i] = calcStaleBody{Key: s.Key, Component: s.ComponentName, ComponentID: s.ComponentID, Instance: s.Instance}
	}
	return out
}

// CalcPreviewCandidate is the rule a calc preview computes, the same on both
// tiers: a saved rule by name, any field given standing in for its own, or a
// new rule the fields spell. Exported so Huma lists an embedded copy's fields.
type CalcPreviewCandidate struct {
	Name      string          `json:"name,omitempty" required:"false" doc:"A saved rule to preview, by name: computed where its bindings reach unless a point is given, its own inputs, reduce and output standing in for any the body leaves out; absent for a new rule"`
	Inputs    []calcInputBody `json:"inputs,omitempty" required:"false" maxItems:"16" doc:"The keys the rule reads, each by a unique alias its reduce uses; required for a new rule"`
	Reduce    *calcReduceBody `json:"reduce,omitempty" required:"false" doc:"An expression over the inputs by alias; required for a new rule"`
	OutputKey string          `json:"output_key,omitempty" required:"false" doc:"The property or metric the rule would write; required for a new rule"`
}

// componentCalcPreviewInput and systemCalcPreviewInput are a calc preview's
// body on each tier: the candidate and the points of the tier, as every rule
// kind's preview takes them (#3329).
type componentCalcPreviewInput struct {
	Body struct {
		CalcPreviewCandidate
		Product   string `json:"product,omitempty" required:"false" doc:"Compute on the components of this product, by name or uuid"`
		Component string `json:"component,omitempty" required:"false" doc:"Compute on this component, by name"`
	}
}

type systemCalcPreviewInput struct {
	Body struct {
		CalcPreviewCandidate
		Standard string `json:"standard,omitempty" required:"false" doc:"Compute on the systems built to this standard, by name or uuid"`
		System   string `json:"system,omitempty" required:"false" doc:"Compute on this system, by name"`
	}
}

type calcPreviewOwnerBody struct {
	// The owner's name and uuid lead, as on every kind's preview row.
	Owner         string           `json:"owner" doc:"The owner, by name"`
	OwnerID       string           `json:"owner_id" doc:"The owner's uuid"`
	Value         json.RawMessage  `json:"value,omitempty" required:"false" doc:"The value the rule would write now; absent when it would write nothing"`
	Current       json.RawMessage  `json:"current,omitempty" required:"false" doc:"The output key's current value on the owner; absent when it has none"`
	Differs       bool             `json:"differs" doc:"Whether the value differs from the current one, so the rule would write a sample"`
	Missing       []string         `json:"missing" doc:"The input keys no value was found for"`
	Skipped       []calcMemberBody `json:"skipped" doc:"A system rule's members that held no value of an input, those the caller may read"`
	SkippedHidden int              `json:"skipped_hidden" doc:"How many more skipped members the caller may not read"`
	Stale         []calcStaleBody  `json:"stale" doc:"The instances an input's list would leave out as stale, on components the caller may read"`
	StaleHidden   int              `json:"stale_hidden" doc:"How many more stale instances the caller may not read"`
	NoMembers     bool             `json:"no_members" doc:"A system with no slot-bound members: the rule would write nothing"`
	Error         string           `json:"error,omitempty" required:"false" doc:"Why the rule could not compute on the owner"`
}

type calcPreviewOutput struct {
	Body struct {
		PreviewEnvelope
		Owners []calcPreviewOwnerBody `json:"owners" doc:"What the rule would do on each owner it reaches that the caller may read, holders of a value first, then by name"`
	}
}

// registerCalcRuleStateRoutes wires a calc rule's live state and its
// preview (#998), per tier (#3256), both rule:read and fenced to the
// caller's component and system read scopes.
func registerCalcRuleStateRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	for _, c := range calcCatalogs {
		c.registerState(api, a, gw)
	}
}

func (c calcCatalog) registerState(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-" + c.op + "-state",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        c.path + "/{namespace}/{name}/state",
		Summary:     "Get a " + c.noun + "'s live state",
		Description: "What a " + c.noun + " last did on each " + c.owner + " the caller may read (components by the component read scope, systems by the system read scope), each owner named now: the value it computed, when and at which version, the inputs it found no value of, a system's members that held none and the instances it left out as stale (named when the caller may read the component, else counted), an error, since when a system has had no members, and whether the owner is pending (with when a deferred mark is due). Ordered on the server, failing owners first, then pending, then those it wrote nothing for, then those holding a value, each by name, and at most limit of them; total and the pending depth count every owner the caller may read, listed or not. Gated by rule:read.",
	}, "rule", "read"), func(ctx context.Context, in *calcRuleStateInput) (*calcRuleStateOutput, error) {
		live, err := gw.CalcRuleState(ctx, c.kind, in.Name, a.scopeFor(ctx, "component", "read"), a.scopeFor(ctx, "system", "read"), in.Limit)
		if err != nil {
			return nil, mapCalcRuleErr(err)
		}
		out := &calcRuleStateOutput{}
		out.Body.PendingDepth, out.Body.Total = live.PendingDepth, live.Total
		out.Body.Owners = make([]calcOwnerStateBody, 0, len(live.Owners))
		for _, o := range live.Owners {
			missing := o.Missing
			if missing == nil {
				missing = []string{}
			}
			out.Body.Owners = append(out.Body.Owners, calcOwnerStateBody{Owner: o.OwnerName, OwnerID: o.OwnerID,
				Value: o.Value, ComputedAt: o.ComputedAt, RuleVersion: o.RuleVersion, Missing: missing,
				Skipped: toMemberBodies(o.Skipped), SkippedHidden: o.SkippedHidden, Stale: toStaleBodies(o.Stale), StaleHidden: o.StaleHidden,
				Error: o.Error, NoMembersSince: o.NoMembersSince, Pending: o.Pending, DueAt: o.DueAt,
				WindowStart: o.WindowStart, WindowEnd: o.WindowEnd, CoveredFrom: o.CoveredFrom, CoveredThrough: o.CoveredThrough,
				InputsCapturedAt: o.InputsCapturedAt, InputsChangedAt: o.InputsChangedAt})
		}
		return out, nil
	})

	op := huma.Operation{
		OperationID: "preview-" + c.op,
		Extensions:  mcpExposed(),
		Method:      http.MethodPost,
		Path:        c.path + ":preview",
		Summary:     "Preview a " + c.noun,
		Description: "Computes a candidate " + c.noun + " now, with the reduce the tick runs, and writes nothing (a read-only transaction), on each " + c.owner + " the caller may read that it would compute on: those a " + c.broad + " or " + c.narrow + " given in the body reaches, else those a saved rule's bindings reach (name), else every " + c.owner + "; a saved rule's own inputs, reduce and output stand in for any the body leaves out. A reduce in the body stands in for the rule's own: a binding that overrides the reduce keeps its override on the owners it reaches, as after a save. For each owner it answers the value the rule would write, the output's current value and whether they differ, the inputs with no value, the members skipped and the instances left out as stale (named when the caller may read the component, else counted). An expression that reads one member's value by position (members[1].value.t, or an element of an input's list) over a system with a member the caller may not read is withheld on that system, its error counting the members out of scope; one that folds each input's list whole (avg(t), max(t)) shows the aggregate. A reduce that reads a variable (var[\"name\"]) is withheld, the same way, on an owner outside the caller's variable read, so a preview never reads a variable's value back. A component rule previews the components holding one of its inputs, as the tick would mark them. The owners holding a current value of the output are computed first, so the cap never hides one, and the answer lists the owners holding a value or that the rule would write one on first, each by name. At most owner_cap owners are computed, and a bound on total input reads stops a preview over large systems early, a whole owner at a time (owners_judged of owners_total, truncated past either). The candidate is checked as a save would check it: a reduce that does not compile, a cycle in the key graph, an output a collection writes, health, or an output key another enabled rule writes where the point given (or a saved rule's bindings) could meet it, as a bind there would refuse, are each a 422, so the author learns before saving; given a saved rule's name it is evaluated as an edit of that rule. A point's name resolves in the caller's read scope: a name that does not exist and one the caller may not read are the same 422. A preview takes no lock a save waits on. Gated by rule:read.",
	}
	run := func(ctx context.Context, cand CalcPreviewCandidate, point storage.CalcRulePoint) (*calcPreviewOutput, error) {
		spec := storage.CalcRuleSpec{Name: cand.Name, OwnerKind: c.kind, Inputs: fromCalcInputs(cand.Inputs), OutputKey: cand.OutputKey, Point: point}
		if cand.Reduce != nil {
			spec.Reduce = rules.CalcReduce{Expr: cand.Reduce.Expr}
		}
		if cand.Name != "" && (len(cand.Inputs) == 0 || cand.Reduce == nil || cand.OutputKey == "") {
			saved, err := gw.GetCalcRule(ctx, c.kind, cand.Name)
			if err != nil {
				return nil, mapCalcRuleErr(err)
			}
			if len(cand.Inputs) == 0 {
				spec.Inputs = saved.Inputs
			}
			if cand.Reduce == nil {
				spec.Reduce = saved.Reduce
			}
			if cand.OutputKey == "" {
				spec.OutputKey = saved.OutputKey
			}
		}
		if len(spec.Inputs) == 0 || spec.Reduce.Expr == "" || spec.OutputKey == "" {
			return nil, huma.Error422UnprocessableEntity("a new rule's preview needs inputs, a reduce and an output_key")
		}
		spec.VariableRead = a.scopeFor(ctx, "variable", "read")
		pv, err := gw.PreviewCalcRule(ctx, spec, a.scopeFor(ctx, "component", "read"), a.scopeFor(ctx, "system", "read"))
		if err != nil {
			return nil, mapCalcRuleErr(err)
		}
		out := &calcPreviewOutput{}
		out.Body.Rule = cand.Name
		out.Body.OwnersJudged, out.Body.OwnersTotal, out.Body.OwnerCap, out.Body.Truncated = pv.OwnersJudged, pv.OwnersTotal, pv.OwnerCap, pv.Truncated
		out.Body.Owners = make([]calcPreviewOwnerBody, 0, len(pv.Owners))
		for _, o := range pv.Owners {
			out.Body.Owners = append(out.Body.Owners, calcPreviewOwnerBody{Owner: o.OwnerName, OwnerID: o.OwnerID,
				Value: o.Value, Current: o.Current, Differs: o.Differs, Missing: o.Missing, Skipped: toMemberBodies(o.Skipped),
				SkippedHidden: o.SkippedHidden, Stale: toStaleBodies(o.Stale), StaleHidden: o.StaleHidden, NoMembers: o.NoMembers, Error: o.Error})
		}
		return out, nil
	}
	if c.kind == rules.OwnerSystem {
		huma.Register(api, a.gated(op, "rule", "read"), func(ctx context.Context, in *systemCalcPreviewInput) (*calcPreviewOutput, error) {
			return run(ctx, in.Body.CalcPreviewCandidate, storage.CalcRulePoint{Standard: in.Body.Standard, System: in.Body.System})
		})
		return
	}
	huma.Register(api, a.gated(op, "rule", "read"), func(ctx context.Context, in *componentCalcPreviewInput) (*calcPreviewOutput, error) {
		return run(ctx, in.Body.CalcPreviewCandidate, storage.CalcRulePoint{Product: in.Body.Product, Component: in.Body.Component})
	})
}
