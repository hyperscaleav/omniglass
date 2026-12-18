package storage

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/internal/correlate"
	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/jackc/pgx/v5"
)

// How the busy paths read relationships (#3634): the root of an alarm, what a
// command holds, what a rule reads of a component's instances, and the
// worklist. Each reads the type tables it needs, live rows only (ended_at is
// null), and by index from an end it already has. None reads the relationship
// view, which holds observation and management too: a service can observe
// thousands of records, and these paths ask nothing of those.

// reliedOnTypes is the types of relationship by which one component relies on
// another's own state: the catalog's types that explain by it (power,
// connection, host and signal).
var reliedOnTypes = func() []string {
	var out []string
	for _, t := range relationship.Catalog() {
		for _, b := range t.Behaviors {
			if b.Name == relationship.BehaviorExplains && slices.Contains(b.Scopes, "instance_state") {
				out = append(out, t.Name)
			}
		}
	}
	return out
}()

// joinLiveSQL joins the live relationships of the types as r (type, upstream,
// upstream_instance, empty for none, and downstream) on the condition given.
//
// Live is asked in the join and never inside an arm of the union: Postgres
// reads a union of plain tables by each table's own index on the end joined
// on, and one whose arms filter by scanning every table in full.
func joinLiveSQL(types []string, on string) string {
	parts := make([]string, len(types))
	for i, name := range types {
		parts[i] = `select '` + name + `'::text as type, upstream_component_id as upstream, coalesce(upstream_instance, '') as upstream_instance,
				downstream_component_id as downstream, ended_at from ` + relationshipTable(name)
	}
	return "join (" + strings.Join(parts, "\n\t\t\tunion all ") + ") r on r.ended_at is null and (" + on + ")"
}

// joinReliedOnSQL is joinLiveSQL over every type one component relies on
// another by.
func joinReliedOnSQL(on string) string { return joinLiveSQL(reliedOnTypes, on) }

// PortLinkKey is the property a switch reports each port's link on, one
// instance per port named as its port table names it (link-state[ge3]).
const PortLinkKey = correlate.LinkKey

// PortLinkRule is the shipped event rule on PortLinkKey (#2895): a port
// something is connected through going down raises an alarm on the switch
// about that port, which roots the alarms of what is plugged in (ADR-2895).
const PortLinkRule = "port-link-down"

// OutletStateKey is the property a PDU reports each outlet on or off by, one
// instance per outlet (outlet-state[3]).
const OutletStateKey = correlate.OutletKey

// OutletRule is the shipped event rule on OutletStateKey (#3634): an outlet
// that powers a component and reads off raises one alarm on the PDU, the root
// of the alarms on what it powers.
const OutletRule = "outlet-power-off"

// heldInstancesSQL is the instances of component c.id that a live
// relationship of a type is on, sorted: one list of a rule's
// component.relationship_instances.
func heldInstancesSQL(relType string) string {
	return `array(select distinct r.upstream_instance from ` + relationshipTable(relType) + ` r
			where r.upstream_component_id = c.id and r.ended_at is null and r.upstream_instance is not null order by 1)`
}

// relationshipInstances reads, in one statement, what the criteria read as
// component.relationship_instances for each of comps. It is asked only for a
// rule that names it (Judge.ReadsRelationshipInstances), so no other rule's
// evaluation reads a relationship.
func relationshipInstances(ctx context.Context, q querier, comps []string) (map[string]rules.RelationshipInstances, error) {
	if len(comps) == 0 {
		return nil, nil
	}
	rows, err := q.Query(ctx, `select c.id::text, `+heldInstancesSQL(relationship.TypeConnection)+`, `+heldInstancesSQL(relationship.TypeHost)+`,
			`+heldInstancesSQL(relationship.TypePower)+`, `+heldInstancesSQL(relationship.TypeSignal)+`
		from unnest($1::uuid[]) as c(id)`, comps)
	if err != nil {
		return nil, fmt.Errorf("storage: the instances relationships are on: %w", err)
	}
	defer rows.Close()
	out := make(map[string]rules.RelationshipInstances, len(comps))
	for rows.Next() {
		var id string
		var in rules.RelationshipInstances
		if err := rows.Scan(&id, &in.Connection, &in.Host, &in.Power, &in.Signal); err != nil {
			return nil, fmt.Errorf("storage: the instances relationships are on: %w", err)
		}
		out[id] = in
	}
	return out, rows.Err()
}

// relationshipInstances is the component's, read once for each evaluator (a
// batch, a prime, a sweep), for the first rule that names them. A batch has
// read them for all its components together (prefetchInstances).
func (o *ruleOwner) relationshipInstances(ctx context.Context, q querier) (rules.RelationshipInstances, error) {
	if !o.instancesRead {
		read, err := relationshipInstances(ctx, q, []string{o.comp.ID})
		if err != nil {
			return rules.RelationshipInstances{}, err
		}
		o.instances, o.instancesRead = read[o.comp.ID], true
	}
	return o.instances, nil
}

// readsRelationshipInstances reports whether a rule's criteria, as they are
// in force on a series, name component.relationship_instances.
func (p *PG) readsRelationshipInstances(r EventRule) bool {
	j, err := p.judges.judge(r)
	return err == nil && j.ReadsRelationshipInstances()
}

// prefetchInstances reads the relationship instances of every component among
// the marks that a rule naming them is bound to, in one statement, or none
// when no such rule is.
func (e *ruleEvaluator) prefetchInstances(ctx context.Context, q querier, marks []seriesMark) error {
	var want []string
	asked := map[string]bool{}
	for _, m := range marks {
		o, ok := e.owner[m.component]
		if !ok || o.instancesRead || asked[m.component] {
			continue
		}
		for _, rule := range e.byKey[m.key] {
			if r, on := e.bound(rule, o, m.instance); on && e.p.readsRelationshipInstances(r) {
				asked[m.component] = true
				want = append(want, m.component)
				break
			}
		}
	}
	read, err := relationshipInstances(ctx, q, want)
	if err != nil {
		return err
	}
	for id, in := range read {
		e.owner[id].instances, e.owner[id].instancesRead = in, true
	}
	return nil
}

// readCandidateInstances fills the relationship instances of the candidates
// whose rule names them.
func (p *PG) readCandidateInstances(ctx context.Context, cands []ruleCandidate) error {
	var want []string
	asked := map[string]bool{}
	for _, c := range cands {
		if !asked[c.component] && p.readsRelationshipInstances(c.rule) {
			asked[c.component] = true
			want = append(want, c.component)
		}
	}
	read, err := relationshipInstances(ctx, p.pool, want)
	if err != nil {
		return err
	}
	for i := range cands {
		cands[i].instances = read[cands[i].component]
	}
	return nil
}

// moveBound is how long the re-evaluation after a relationship write may take.
// The write has committed, so the caller going away does not stop it.
const moveBound = 10 * time.Second

// relationshipsMoved evaluates again, once a relationship write has committed,
// what the write can change: each enabled rule that reads
// component.relationship_instances, on the upstream instance each relationship
// names. Such a rule decides differently once something is joined on that
// instance or no longer is, and an instance whose value holds sends no further
// reading to evaluate it by. An evaluation that fails is logged: the
// relationship stands, and the next reading evaluates the rule. A nil
// relationship is skipped. A purge changes no live relationship, and does not
// call this. The rules on the downstream end, which read a value through the
// relationship, were marked in the write itself (relationshipsMoving).
func (p *PG) relationshipsMoved(ctx context.Context, rels ...*Relationship) {
	if slices.ContainsFunc(rels, readsThrough) {
		p.readersMarked(ctx)
	}
	var on []*Relationship
	var comps []string
	for _, r := range rels {
		if r != nil && r.UpstreamInstance != "" && slices.Contains(reliedOnTypes, r.Type) {
			on, comps = append(on, r), append(comps, r.UpstreamID)
		}
	}
	if len(on) == 0 {
		return
	}
	// What the evaluator last left these components at was decided on the old
	// relationships, so it evaluates their next reading whatever its value.
	p.evalMoved(nil, evalMove{comps: comps})
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), moveBound)
	defer cancel()
	rows, err := p.pool.Query(ctx, `select r.id::text, r.name from component_event_rule r where r.enabled
		and (strpos(concat_ws(' ', r.fire_criteria, r.clear_criteria), $1) > 0
			or exists (select 1 from component_event_rule_binding b where b.rule_id = r.id
				and strpos(concat_ws(' ', b.fire_criteria, b.clear_criteria), $1) > 0))
		order by r.name`, rules.RelationshipInstancesField)
	if err != nil {
		slog.Warn("the rules a relationship changes could not be read", "facility", "rules", "error", err.Error())
		return
	}
	found, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (EventRule, error) {
		var r EventRule
		return r, row.Scan(&r.ID, &r.Name)
	})
	if err != nil {
		slog.Warn("the rules a relationship changes could not be read", "facility", "rules", "error", err.Error())
		return
	}
	for _, r := range on {
		for _, rule := range found {
			c := ruleCandidate{component: r.UpstreamID, instance: r.UpstreamInstance, rule: rule}
			if err := p.rejudgeSeries(ctx, c, false); err != nil {
				slog.Warn("a rule could not be evaluated again after a relationship changed; the next reading evaluates it",
					"facility", "rules", "rule", rule.Name, "component", r.UpstreamID, "instance", r.UpstreamInstance, "error", err.Error())
			}
		}
	}
}

// announceConnection tells each outpost whose worklist carries a connection
// relationship that it was made or ended. The other types are in no worklist.
func announceConnection(ctx context.Context, tx pgx.Tx, relType, downID, upID string) error {
	if relType != relationship.TypeConnection {
		return nil
	}
	return announceOutpostsOf(ctx, tx, connectionOutpostsSQL, downID, upID)
}
