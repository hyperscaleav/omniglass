package devseed

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection/probekeys"
	"github.com/hyperscaleav/omniglass/internal/labcatalog"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/template"
	"github.com/hyperscaleav/omniglass/sim/impair"
)

// Fault is one thing really wrong in the example fleet (#2434). The seed
// never raises its alarm: it sets up the cause and an event rule judges it,
// so the alarm links to its rule, carries the event that raised it, agrees
// with what the component's own page reads, and clears when the cause lifts.
//
// The cause depends on what is there to collect. Beside the simulator (a lab)
// it is Impairment, held by the simulator and shown on the Simulation page,
// where a presenter lifts it and the outpost reads the device recover. With
// no simulator (the docs' screenshots, a bare dev server) nothing collects,
// so it is Reading: the one sample an outpost would have landed when the
// fault began, landed once through the same ingest, which the engine judges.
// Component is a fixture key.
type Fault struct {
	Component  string        `yaml:"component"`
	Why        string        `yaml:"why"`
	Impairment SimImpairment `yaml:"impairment"`
	Reading    Reading       `yaml:"reading"`
}

// SimImpairment is a fault's impairment as the fixture spells it.
type SimImpairment struct {
	Unplugged bool    `yaml:"unplugged"`
	LatencyMs int     `yaml:"latency_ms"`
	JitterMs  int     `yaml:"jitter_ms"`
	LossPct   float64 `yaml:"loss_pct"`
	RateKbit  int     `yaml:"rate_kbit"`
	// Faults are named faults inside the component (#3175), by the names its
	// simulated family declares, as the impairment route takes them.
	Faults []SimComponentFault `yaml:"faults"`
}

// SimComponentFault is one named device fault as the fixture spells it: its name,
// and for a fault that takes one, the input (empty: the selected one).
type SimComponentFault struct {
	Name  string `yaml:"name"`
	Input string `yaml:"input"`
}

// Impairment is the simulator's own form of it.
func (s SimImpairment) Impairment() impair.Impairment {
	imp := impair.Impairment{Unplugged: s.Unplugged, LatencyMs: s.LatencyMs, JitterMs: s.JitterMs, LossPct: s.LossPct, RateKbit: s.RateKbit}
	for _, f := range s.Faults {
		imp.Faults = append(imp.Faults, impair.ComponentFault{Name: f.Name, Input: f.Input})
	}
	return imp
}

// Reading is one sample under a component's endpoint: a text Value lands on
// the property lane (a state such as endpoint-reachable), a number on the
// metric lane. Endpoint is the endpoint that collects it, Instance when empty
// (a reachability sample's instance is its endpoint; a driver's reading of the
// device itself has none, #3175).
type Reading struct {
	Key      string `yaml:"key"`
	Instance string `yaml:"instance"`
	Endpoint string `yaml:"endpoint"`
	Value    any    `yaml:"value"`
	Source   string `yaml:"source"`
}

// EventRule is one of the fleet's own event rules, in the boot seed's
// spelling (internal/seed/event_rules.yaml). It is an operator's rule, not an
// official one: seeded once by name, so an edit made in the console stands.
type EventRule struct {
	Name        string `yaml:"name"`
	Label       string `yaml:"label"`
	Description string `yaml:"description"`
	SampleKey   string `yaml:"sample_key"`
	// Products are the products the rule is bound to (#3252); empty binds
	// it to every product reporting its key (a probe key: every product).
	Products []string `yaml:"products"`
	// FireCriteria and ClearCriteria are {expr} objects, the API's shape
	// (#3329); no clear criteria clears on the negation of fire.
	FireCriteria   template.Expr  `yaml:"fire_criteria"`
	ClearCriteria  *template.Expr `yaml:"clear_criteria"`
	FireSustain    string         `yaml:"fire_sustain"`
	ClearSustain   string         `yaml:"clear_sustain"`
	Severity       string         `yaml:"severity"`
	FireEventType  string         `yaml:"fire_event_type"`
	ClearEventType string         `yaml:"clear_event_type"`
}

// seedEventRules creates the fleet's own rules and binds them. One that
// exists is left as it stands, and a binding already there too, so a re-run
// changes nothing. The official rules bind to the lab's own (local)
// products by the boot seed's function (#3252).
func seedEventRules(ctx context.Context, gw storage.Gateway, actorID string, doc Doc) error {
	var products []string
	for _, r := range doc.EventRules {
		spec := storage.EventRuleSpec{Name: r.Name, Label: r.Label, Description: r.Description, SampleKey: r.SampleKey,
			Fire: rules.Criteria{Expr: r.FireCriteria.Expr}, Severity: r.Severity, FireEventType: r.FireEventType, ClearEventType: r.ClearEventType}
		if r.ClearCriteria != nil {
			spec.Clear = &rules.Criteria{Expr: r.ClearCriteria.Expr}
		}
		for _, s := range []struct {
			field, v string
			to       *time.Duration
		}{{"fire_sustain", r.FireSustain, &spec.FireSustain}, {"clear_sustain", r.ClearSustain, &spec.ClearSustain}} {
			if s.v == "" {
				continue
			}
			d, err := time.ParseDuration(s.v)
			if err != nil {
				return fmt.Errorf("devseed: event rule %s %s: %w", r.Name, s.field, err)
			}
			*s.to = d
		}
		if _, err := gw.CreateEventRule(ctx, actorID, spec, scope.Set{All: true}); err != nil && !errors.Is(err, storage.ErrEventRuleExists) {
			return fmt.Errorf("devseed: create event rule %s: %w", r.Name, err)
		}
		bindTo, every := r.Products, len(r.Products) == 0
		if every {
			if products == nil {
				ps, err := gw.ListProducts(ctx)
				if err != nil {
					return fmt.Errorf("devseed: list products: %w", err)
				}
				for _, p := range ps {
					products = append(products, p.Name)
				}
			}
			bindTo = products
		}
		if err := bindWhereItFits(bindTo, every, storage.ErrEventRuleBindingExists, storage.ErrEventRuleBindingUnfit, func(p string) error {
			_, err := gw.CreateEventRuleBinding(ctx, actorID, r.Name, storage.EventRuleBindingSpec{Product: p}, scope.Set{All: true}, scope.Set{All: true})
			return err
		}); err != nil {
			return fmt.Errorf("devseed: bind event rule %s: %w", r.Name, err)
		}
	}
	if err := gw.BindOfficialEventRules(ctx, storage.NamespaceLocal, labcatalog.ProductNames()); err != nil {
		return fmt.Errorf("devseed: bind official event rules: %w", err)
	}
	return nil
}

// faultImpairments maps each fault's component id to the impairment the
// simulator holds for it.
func faultImpairments(doc Doc, compIDs map[string]string) (map[string]impair.Impairment, error) {
	out := map[string]impair.Impairment{}
	for _, f := range doc.Faults {
		id, ok := compIDs[f.Component]
		if !ok {
			return nil, fmt.Errorf("devseed: fault references unknown component key %q", f.Component)
		}
		out[id] = f.Impairment.Impairment()
	}
	return out, nil
}

// seedFaultReadings lands each fault's reading, as the outpost holding the
// component's endpoint would, for a fleet with no simulator. A series that
// already holds a sample is left alone (samples are append-only), so a
// re-run writes nothing.
func seedFaultReadings(ctx context.Context, gw storage.Gateway, doc Doc, compIDs map[string]string) error {
	now := time.Now().UTC()
	for _, f := range doc.Faults {
		id, ok := compIDs[f.Component]
		if !ok {
			return fmt.Errorf("devseed: fault references unknown component key %q", f.Component)
		}
		r := f.Reading
		endpoint := r.Endpoint
		if endpoint == "" {
			endpoint = r.Instance
		}
		w := storage.OutpostWriter(id, endpoint)
		if err := bindProbeRules(ctx, gw, id, r.Key); err != nil {
			return fmt.Errorf("devseed: fault reading %s on %q: %w", r.Key, f.Component, err)
		}
		var err error
		switch v := r.Value.(type) {
		case string:
			var have []storage.PropertySample
			if have, err = gw.ListPropertySeries(ctx, "component", id, r.Key, 0, 1); err == nil && len(have) == 0 {
				err = gw.InsertPropertySamples(ctx, w, []storage.PropertySampleWrite{
					{OwnerKind: "component", OwnerID: id, Key: r.Key, Instance: r.Instance, Value: v, Source: r.Source, TS: now}})
			}
		case int, float64:
			var have []storage.MetricSample
			if have, err = gw.ListMetricSeries(ctx, "component", id, r.Key, 0, 1); err == nil && len(have) == 0 {
				err = gw.InsertMetricSamples(ctx, w, []storage.MetricSampleWrite{
					{OwnerKind: "component", OwnerID: id, Key: r.Key, Instance: r.Instance, Value: number(v), Source: r.Source, TS: now}})
			}
		default:
			err = fmt.Errorf("value %v is neither a state nor a number", r.Value)
		}
		if err != nil {
			return fmt.Errorf("devseed: fault reading %s on %q: %w", r.Key, f.Component, err)
		}
	}
	return nil
}

// bindProbeRules binds the official rules on a probe key to a component
// directly, ahead of a fault reading on it: a fleet with no simulator plants
// no endpoint, so the transport binding the rule ships with (#3254) reaches
// nothing there. A binding already there is left alone.
func bindProbeRules(ctx context.Context, gw storage.Gateway, componentID, key string) error {
	if !probekeys.IsNative(key) {
		return nil
	}
	rs, err := gw.ListEventRules(ctx, scope.Set{All: true})
	if err != nil {
		return err
	}
	for _, r := range rs {
		if !r.Official || r.SampleKey != key {
			continue
		}
		if _, err := gw.CreateEventRuleBinding(ctx, "", r.Name, storage.EventRuleBindingSpec{Component: componentID},
			scope.Set{All: true}, scope.Set{All: true}); err != nil && !errors.Is(err, storage.ErrEventRuleBindingExists) {
			return fmt.Errorf("bind %s: %w", r.Name, err)
		}
	}
	return nil
}

// bindFaultReadingRules binds each of the scene's own rules on a probe key to
// the components whose fault reading the seed landed on that key, for a fleet
// with no simulator (#3501). A rule on a probe key binds by endpoint (a key
// only some transports' probes land reaches only a component with an endpoint
// on one), and such a fleet plants none, so the rule would fit nowhere and the
// reading would never raise it. Run after the scene's rules exist.
func bindFaultReadingRules(ctx context.Context, gw storage.Gateway, doc Doc, compIDs map[string]string) error {
	for _, f := range doc.Faults {
		id, ok := compIDs[f.Component]
		if !ok {
			return fmt.Errorf("devseed: fault references unknown component key %q", f.Component)
		}
		for _, r := range doc.EventRules {
			if r.SampleKey != f.Reading.Key || !probekeys.IsNative(r.SampleKey) {
				continue
			}
			if _, err := gw.CreateEventRuleBinding(ctx, "", r.Name, storage.EventRuleBindingSpec{Component: id, Landed: true},
				scope.Set{All: true}, scope.Set{All: true}); err != nil && !errors.Is(err, storage.ErrEventRuleBindingExists) {
				return fmt.Errorf("devseed: bind %s to its fault reading on %q: %w", r.Name, f.Component, err)
			}
		}
	}
	return nil
}

// seedMemberSeries lands each worked series a room's members report (#2934),
// as the outpost holding each member's endpoint would have, for a fleet with no
// simulator: Values oldest first, one every Every, the newest a minute before
// the seed. Each write marks the room rules that read its key, so the
// server's calc tick carries the newest up to the room. A member whose series
// already holds a sample is left alone (samples are append-only), so a re-run
// writes nothing.
func seedMemberSeries(ctx context.Context, gw storage.Gateway, series []MemberSeries, compIDs map[string]string) error {
	end := time.Now().UTC().Add(-time.Minute)
	for _, ms := range series {
		id, ok := compIDs[ms.Component]
		if !ok {
			return fmt.Errorf("devseed: member series references unknown component %q", ms.Component)
		}
		every, err := time.ParseDuration(ms.Every)
		if err != nil {
			return fmt.Errorf("devseed: member series %s on %q: %w", ms.Key, ms.Component, err)
		}
		have, err := gw.ListMetricSeries(ctx, "component", id, ms.Key, 0, 1)
		if err != nil {
			return fmt.Errorf("devseed: member series %s on %q: %w", ms.Key, ms.Component, err)
		}
		if len(have) > 0 {
			continue
		}
		writes := make([]storage.MetricSampleWrite, len(ms.Values))
		for i, v := range ms.Values {
			writes[i] = storage.MetricSampleWrite{OwnerKind: "component", OwnerID: id, Key: ms.Key, Value: v, Source: ms.Source,
				TS: end.Add(-time.Duration(len(ms.Values)-1-i) * every)}
		}
		if err := gw.InsertMetricSamples(ctx, storage.OutpostWriter(id, ms.Endpoint), writes); err != nil {
			return fmt.Errorf("devseed: member series %s on %q: %w", ms.Key, ms.Component, err)
		}
	}
	return nil
}

func number(v any) float64 {
	if i, ok := v.(int); ok {
		return float64(i)
	}
	return v.(float64)
}

// Subscription is one person's alarm subscription (a personal action rule,
// the Subscriptions page's row) the seed gives a lab's people, so the fleet's
// faults light the bell and fill the inbox from the start. User is a
// username; one with no such person (the lab's owner, outside a lab) is
// skipped.
type Subscription struct {
	User     string   `yaml:"user"`
	Name     string   `yaml:"name"`
	Label    string   `yaml:"label"`
	On       []string `yaml:"on"`
	When     string   `yaml:"when"`
	Channels []string `yaml:"channels"`
}

// seedSubscriptions creates each subscription for its person. One the person
// already holds by name is left as it stands, so a re-run changes nothing.
func seedSubscriptions(ctx context.Context, gw storage.Gateway, actorID string, doc Doc) error {
	for _, s := range doc.Subscriptions {
		owner, err := gw.ResolveUsername(ctx, s.User)
		if errors.Is(err, storage.ErrUserNotFound) {
			continue
		}
		if err != nil {
			return fmt.Errorf("devseed: subscription owner %q: %w", s.User, err)
		}
		// Looked up first, so a person at the personal-rule cap who already
		// holds this one is no failure on a re-run.
		if _, err := gw.GetPersonalRule(ctx, owner, s.Name); err == nil {
			continue
		} else if !errors.Is(err, storage.ErrActionRuleNotFound) {
			return fmt.Errorf("devseed: subscription %s for %q: %w", s.Name, s.User, err)
		}
		if _, err := gw.CreatePersonalRule(ctx, actorID, owner, storage.PersonalRuleSpec{
			Name: s.Name, Label: s.Label, On: s.On, When: s.When, Channels: s.Channels,
		}); err != nil && !errors.Is(err, storage.ErrActionRuleExists) {
			return fmt.Errorf("devseed: subscription %s for %q: %w", s.Name, s.User, err)
		}
	}
	return nil
}

// bindWhereItFits binds a rule (bind) to each of points, one kind of rule or
// another: a point already bound (exists) is left as it is, and, when every
// is set (the rule names no points, so it goes everywhere it fits), a point
// it does not fit (unfit) is passed over. Any other refusal is the seed's.
func bindWhereItFits(points []string, every bool, exists, unfit error, bind func(point string) error) error {
	for _, p := range points {
		err := bind(p)
		switch {
		case err == nil, errors.Is(err, exists):
		case every && errors.Is(err, unfit):
		default:
			return fmt.Errorf("to %s: %w", p, err)
		}
	}
	return nil
}

// bindCalcRuleWhereItFits binds a lab calc rule where an empty selector
// reached before bindings (#3256), as far as it fits: a component rule on
// every product reporting its inputs, a system rule on every standard
// declaring slots and every system built to none.
func bindCalcRuleWhereItFits(ctx context.Context, gw storage.Gateway, actorID, kind, name string) error {
	all := scope.Set{All: true}
	bind := func(pt storage.CalcRulePoint) error {
		_, err := gw.CreateCalcRuleBinding(ctx, actorID, kind, name, storage.CalcRuleBindingSpec{CalcRulePoint: pt, VariableRead: all}, all, all, all)
		return err
	}
	if kind != rules.OwnerSystem {
		ps, err := gw.ListProducts(ctx)
		if err != nil {
			return fmt.Errorf("devseed: list products: %w", err)
		}
		names := make([]string, 0, len(ps))
		for _, p := range ps {
			names = append(names, p.ID)
		}
		return bindWhereItFits(names, true, storage.ErrCalcRuleBindingExists, storage.ErrCalcRuleBindingUnfit, func(p string) error {
			return bind(storage.CalcRulePoint{Product: p})
		})
	}
	stds, err := gw.ListStandards(ctx)
	if err != nil {
		return fmt.Errorf("devseed: list standards: %w", err)
	}
	ids := make([]string, 0, len(stds))
	for _, s := range stds {
		ids = append(ids, s.ID)
	}
	if err := bindWhereItFits(ids, true, storage.ErrCalcRuleBindingExists, storage.ErrCalcRuleBindingUnfit, func(id string) error {
		return bind(storage.CalcRulePoint{Standard: id})
	}); err != nil {
		return err
	}
	systems, err := gw.ListSystems(ctx, all)
	if err != nil {
		return fmt.Errorf("devseed: list systems: %w", err)
	}
	var loose []string
	for _, s := range systems {
		if s.StandardID == nil {
			loose = append(loose, s.Name)
		}
	}
	return bindWhereItFits(loose, true, storage.ErrCalcRuleBindingExists, storage.ErrCalcRuleBindingUnfit, func(n string) error {
		return bind(storage.CalcRulePoint{System: n})
	})
}
