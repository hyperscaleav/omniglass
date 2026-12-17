package storage

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/rules"
)

// A system event rule's reads of its system's own values join the calc key
// graph (ADR-0147, #3655): a system calc rule may fold health into a value
// (ADR-3171), and a rule reading that value raises an alarm, which moves
// health. So each such rule is an edge in the graph from the keys it reads on
// its system to health, and a write that would close a loop through one is
// refused: an event rule reading a value made from health, or a calc rule
// edit that makes a value an event rule reads from health.

// eventRuleEdgePrefix names an event rule's edge in a loop's chain, so the
// chain says which rules are calc rules and which are not.
const eventRuleEdgePrefix = "system event rule "

// healthOutpost is health's key in the graph, "" when the catalog has none.
func healthOutpost(ctx context.Context, q querier) (string, error) {
	var out string
	err := q.QueryRow(ctx, `select 'property:' || id::text from property_type_in_effect() where name = $1`, healthKey).Scan(&out)
	if err == pgx.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("storage: health's key: %w", err)
	}
	return out, nil
}

// systemReadOutposts is the graph's keys for key names read on a system: a
// name a property and a metric both hold is both keys.
func systemReadOutposts(ctx context.Context, q querier, names []string) ([]string, map[string]string, error) {
	outNames := map[string]string{}
	if len(names) == 0 {
		return nil, outNames, nil
	}
	rows, err := q.Query(ctx, `select 'property:' || id::text, name from property_type_in_effect() where name = any($1::text[])
		union all select 'metric:' || id::text, name from metric_type_in_effect() where name = any($1::text[])`, names)
	if err != nil {
		return nil, nil, fmt.Errorf("storage: keys a rule reads on its system: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var k, n string
		if err := rows.Scan(&k, &n); err != nil {
			return nil, nil, err
		}
		out = append(out, k)
		outNames[k] = n
	}
	return out, outNames, rows.Err()
}

// eventRuleEdges is every system event rule's edge but except's (its id, ""
// for none): the keys it reads on its system, from the read index, leading to
// health. names gains each key's name.
func eventRuleEdges(ctx context.Context, q querier, except, health string, names map[string]string) ([]rules.CalcEdge, error) {
	rows, err := q.Query(ctx, `select r.name, coalesce(array_agg(distinct x.key), '{}')
		from system_event_rule_read x join system_event_rule r on r.id = x.rule_id
		where x.reach = 'system' and r.id::text <> $1
		group by r.name order by r.name`, except)
	if err != nil {
		return nil, fmt.Errorf("storage: event rules reading their systems: %w", err)
	}
	type read struct {
		name string
		keys []string
	}
	var reads []read
	for rows.Next() {
		var r read
		if err := rows.Scan(&r.name, &r.keys); err != nil {
			rows.Close()
			return nil, err
		}
		reads = append(reads, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out []rules.CalcEdge
	for _, r := range reads {
		ks, kn, err := systemReadOutposts(ctx, q, r.keys)
		if err != nil {
			return nil, err
		}
		for k, n := range kn {
			names[k] = n
		}
		out = append(out, rules.CalcEdge{Rule: eventRuleEdgePrefix + r.name, Inputs: ks, Output: health})
	}
	return out, nil
}

// refuseHealthFold refuses a system event rule (ruleID, "" for a new one or
// a preview) whose reads of its system's own values close a loop with the
// calc rules through health: one of them is made, perhaps through other calc
// rules, from health. It reads the graph under the calc graph lock when q is
// a transaction, so a calc write cannot close the other half meanwhile; a
// preview reads it from its own snapshot and holds nothing.
func refuseHealthFold(ctx context.Context, q querier, sentinel error, ruleID, ruleName string, j *rules.StandardEvaluator) error {
	reads := j.SystemReads()
	if len(reads) == 0 {
		return nil
	}
	if tx, ok := q.(pgx.Tx); ok {
		if err := lockAdvisory(ctx, tx, calcGraphLock); err != nil {
			return err
		}
	}
	health, err := healthOutpost(ctx, q)
	if err != nil || health == "" {
		return err
	}
	keyNames := make([]string, 0, len(reads))
	for _, r := range reads {
		keyNames = append(keyNames, r.Key)
	}
	inputs, names, err := systemReadOutposts(ctx, q, keyNames)
	if err != nil {
		return err
	}
	names[health] = healthKey
	graph, err := calcGraphEdges(ctx, q, names)
	if err != nil {
		return err
	}
	others, err := eventRuleEdges(ctx, q, ruleID, health, names)
	if err != nil {
		return err
	}
	if ruleName == "" {
		ruleName = "this rule"
	}
	c := rules.CalcCycle(append(graph, others...), rules.CalcEdge{Rule: eventRuleEdgePrefix + ruleName, Inputs: inputs, Output: health})
	if c == nil {
		return nil
	}
	for i, k := range c.Keys {
		c.Keys[i] = names[k]
	}
	return fmt.Errorf("%w: the rule reads a value on its system that is made from health (%s, through %s); %s",
		sentinel, c, strings.Join(c.Rules, ", "), healthInputRefusal)
}

// calcGraphEdges is every enabled calc rule's edge, both tiers': its input
// keys leading to its output key. names gains each key's name.
func calcGraphEdges(ctx context.Context, q querier, names map[string]string) ([]rules.CalcEdge, error) {
	rows, err := q.Query(ctx, `select c.name,
			c.output_lane || ':' || coalesce(c.output_property_type_id, c.output_metric_type_id)::text, coalesce(pt.name, mt.name, ''),
			coalesce((select array_agg(i.lane || ':' || coalesce(i.property_type_id, i.metric_type_id)::text order by i.position)
				from `+allCalcInputsSQL+` i where i.rule_id = c.id), '{}'),
			coalesce((select array_agg(coalesce(ipt.name, imt.name, '') order by i.position)
				from `+allCalcInputsSQL+` i left join property_type ipt on ipt.id = i.property_type_id
				left join metric_type imt on imt.id = i.metric_type_id where i.rule_id = c.id), '{}')
		from `+allCalcRulesSQL+` c
		left join property_type pt on pt.id = c.output_property_type_id
		left join metric_type mt on mt.id = c.output_metric_type_id
		where c.enabled`)
	if err != nil {
		return nil, fmt.Errorf("storage: read the calc graph: %w", err)
	}
	defer rows.Close()
	var out []rules.CalcEdge
	for rows.Next() {
		var e rules.CalcEdge
		var outName string
		var inNames []string
		if err := rows.Scan(&e.Rule, &e.Output, &outName, &e.Inputs, &inNames); err != nil {
			return nil, fmt.Errorf("storage: read the calc graph: %w", err)
		}
		names[e.Output] = outName
		for i, k := range e.Inputs {
			if i < len(inNames) {
				names[k] = inNames[i]
			}
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
