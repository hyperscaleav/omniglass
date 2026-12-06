package storage

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/transport"
)

// RuleBindOptions is the points a rule may be offered a bind at (#3257): every
// point of one kind the rule fits, by the very fit its bind takes
// (pointReports for a component rule, the standard's slots for a system
// rule, a transport's probe keys for an event rule), so a client never offers
// a bind the server always refuses. The candidates are every product or
// standard (catalog rows), every transport (by name, the code registry), and
// the components or systems read admits; whether the caller may write there is the caller's
// own check, not this one's.
func (p *PG) RuleBindOptions(ctx context.Context, ruleKind, rule, point string, read scope.Set) ([]string, error) {
	fits, err := p.ruleFit(ctx, ruleKind, rule, point)
	if err != nil {
		return nil, err
	}
	ids, err := p.bindCandidates(ctx, point, read)
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, id := range ids {
		ok, err := fits(id)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, id)
		}
	}
	return out, nil
}

// bindCandidates is every row of a point kind the read admits, in id order
// (a transport by name, in the registry's order).
func (p *PG) bindCandidates(ctx context.Context, point string, read scope.Set) ([]string, error) {
	if point == bindTransport {
		var names []string
		for _, tr := range transport.All() {
			names = append(names, tr.Name)
		}
		return names, nil
	}
	table := map[string]string{bindProduct: "product", bindComponent: "component", bindStandard: "standard", bindSystem: "system"}[point]
	if table == "" {
		return nil, fmt.Errorf("%w: a bind is offered at a product, component, transport, standard or system, not %q", ErrInvalidRuleBindPoint, point)
	}
	rows, err := p.pool.Query(ctx, `select id::text from `+table+` order by id`)
	if err != nil {
		return nil, fmt.Errorf("storage: list %s bind candidates: %w", table, err)
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if point != bindComponent && point != bindSystem {
		return ids, nil
	}
	in, err := p.InScopeIDs(ctx, table, ids, read)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(ids, func(id string) bool { return !in[id] }), nil
}

// ruleFit is the fit a rule's bind takes at one point kind, as a test of one
// point by its uuid.
func (p *PG) ruleFit(ctx context.Context, ruleKind, rule, point string) (func(id string) (bool, error), error) {
	q := p.pool
	productOf := func(component string) (string, error) {
		var pid *string
		if err := q.QueryRow(ctx, `select product_id::text from component where id = $1::uuid`, component).Scan(&pid); err != nil {
			return "", fmt.Errorf("storage: read component %s's product: %w", component, err)
		}
		if pid == nil {
			return "", nil
		}
		return *pid, nil
	}
	standardOf := func(system string) (string, error) {
		var sid *string
		if err := q.QueryRow(ctx, `select standard_id::text from system where id = $1::uuid`, system).Scan(&sid); err != nil {
			return "", fmt.Errorf("storage: read system %s's standard: %w", system, err)
		}
		if sid == nil {
			return "", nil
		}
		return *sid, nil
	}
	componentPoint := func(id string) (resolvedPoint, error) {
		if point == bindProduct {
			return resolvedPoint{kind: bindProduct, productID: id, display: "product"}, nil
		}
		pid, err := productOf(id)
		return resolvedPoint{kind: bindComponent, componentID: id, productID: pid, display: "component"}, err
	}
	wantComponent := point == bindProduct || point == bindComponent
	if point == bindTransport && ruleKind != "component-event" {
		return nil, fmt.Errorf("%w: only an event rule binds to a transport", ErrInvalidRuleBindPoint)
	}
	switch ruleKind {
	case "component-event":
		if !wantComponent && point != bindTransport {
			return nil, fmt.Errorf("%w: an event rule binds to a product, a component or a transport", ErrInvalidRuleBindPoint)
		}
		r, err := p.GetEventRule(ctx, rule, scope.Set{All: true})
		if err != nil {
			return nil, err
		}
		if point == bindTransport {
			// The fit resolvePoint takes: the transport's probe lands the key.
			return func(name string) (bool, error) {
				tr, ok := transport.ByName(name)
				return ok && slices.Contains(tr.ProbeKeys, r.SampleKey), nil
			}, nil
		}
		return func(id string) (bool, error) {
			pt, err := componentPoint(id)
			if err != nil {
				return false, err
			}
			return pointReports(ctx, q, pt, r.SampleKey)
		}, nil
	case "component-calc", "system-calc":
		kind := rules.OwnerComponent
		if ruleKind == "system-calc" {
			kind = rules.OwnerSystem
		}
		if wantComponent != (kind == rules.OwnerComponent) {
			return nil, fmt.Errorf("%w: a %s rule does not bind to a %s", ErrInvalidRuleBindPoint, ruleKind, point)
		}
		r, err := readCalcRuleForBinding(ctx, q, kind, rule)
		if err != nil {
			return nil, err
		}
		return func(id string) (bool, error) {
			var cp calcPoint
			switch point {
			case bindProduct, bindStandard:
				cp = calcPoint{kind: point, broadID: id, display: point}
			case bindComponent:
				pid, err := productOf(id)
				if err != nil {
					return false, err
				}
				cp = calcPoint{kind: point, narrowID: id, ownerBroadID: pid, display: point}
			default:
				sid, err := standardOf(id)
				if err != nil {
					return false, err
				}
				cp = calcPoint{kind: point, narrowID: id, ownerBroadID: sid, display: point}
			}
			return fitOutcome(fitCalcRule(ctx, q, r, cp))
		}, nil
	case "system-event":
		if wantComponent {
			return nil, fmt.Errorf("%w: a system event rule binds to a standard or a system", ErrInvalidRuleBindPoint)
		}
		r, err := p.GetSystemEventRule(ctx, rule)
		if err != nil {
			return nil, err
		}
		return func(id string) (bool, error) {
			sp := systemPoint{kind: point, standardID: id, display: point}
			if point == bindSystem {
				sid, err := standardOf(id)
				if err != nil {
					return false, err
				}
				sp = systemPoint{kind: point, standardID: sid, systemID: id, display: point}
			}
			_, err := fitBinding(ctx, q, *r, sp, "", SystemEventRuleOverrides{})
			return fitOutcome(err)
		}, nil
	}
	return nil, fmt.Errorf("%w: no rule kind %q", ErrInvalidRuleBindPoint, ruleKind)
}

// fitOutcome reads a fit check's error: a refusal the bind would give (the
// point unfit, or the criteria not compiling against its standard) is a no,
// any other error is the read's own.
func fitOutcome(err error) (bool, error) {
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, ErrCalcRuleBindingUnfit), errors.Is(err, ErrSystemEventRuleBindingUnfit),
		errors.Is(err, ErrCalcRuleBindingInvalid), errors.Is(err, ErrSystemEventRuleBindingInvalid):
		return false, nil
	}
	return false, err
}

// ErrInvalidRuleBindPoint is a bind-options read for a point or rule kind no
// rule binds at.
var ErrInvalidRuleBindPoint = errors.New("storage: no such rule bind point")
