package storage

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// What makes a rule run again (#4411, ADR-4411). A write that adds or takes
// away data or a link says what changed, and rerunRules evaluates the rules that
// read it, on what is there now. A rule that still trips keeps its alarm, and
// one that does not lets it go by its own criteria.
//
// TestAWriteOfALinkRunsTheRulesAgain fails when a write of a link skips this.

// changeKind is what a write added or took away.
type changeKind int

const (
	// changedMembers: a system gained or lost a member, or a service that fills
	// a slot.
	changedMembers changeKind = iota
	// changedSlots: a component was put in or taken out of a system's slot, or
	// the slots changed. A system calc rule reads only the components in slots.
	changedSlots
	// changedStaffing: the calc half of changedSlots, for a write whose
	// systems rules were already run for a wider set of systems.
	changedStaffing
	// changedValues: a component or system gained or lost values through a
	// service's record.
	changedValues
	// changedPorts: a component gained or lost something connected to a port.
	changedPorts
	// changedByHand: a person set or cleared a property on a component or
	// system. Only the rules that read that key are evaluated.
	changedByHand
	// changedRows: a component's table rows ended, and with them what only
	// they gave, or rows that had ended came back. An event rule on the row itself lets go apart
	// (releaseEndedInstances).
	changedRows
)

// dataChange is one change: what kind, and the components and systems it is
// about. Nothing else is evaluated.
type dataChange struct {
	kind                changeKind
	components, systems []string
	// ports are the names of the ports that gained or lost something.
	ports []string
	// lost is the ports that lost a network link, what an alarm's cause may have
	// gone with.
	lost []string
	// property is the key set or cleared by hand.
	property string
	// types are the ids of the metric and property types that lost a value, or got it back.
	types []string
}

// rerunStep has one kind of rule evaluate again for a change, in the write's
// transaction.
type rerunStep func(p *PG, ctx context.Context, tx pgx.Tx, c dataChange) error

// reruns is the table: for each kind of change, the rules that read it. Steps
// run in the order written, which is the order their locks are taken in.
var reruns = map[changeKind][]rerunStep{
	changedMembers:  {rerunSystemRules},
	changedSlots:    {rerunSystemRules, rerunSystemCalcs},
	changedStaffing: {rerunSystemCalcs},
	changedValues:   {rerunComponentCalcs, rerunSystemCalcs, rerunSystemRulesOfValues, rerunEventRules},
	changedPorts:    {rerunPortRules},
	changedByHand:   {holdHandRules, rerunHandCalcs, rerunHandSystems, rerunHandEvents},
	changedRows:     {rerunRowSystemRules, rerunRowCalcs},
}

// rerunRules is the one path from a write of data or a link to the rules.
func (p *PG) rerunRules(ctx context.Context, tx pgx.Tx, c dataChange) error {
	steps, ok := reruns[c.kind]
	if !ok {
		return fmt.Errorf("storage: no rules are listed for change %d", c.kind)
	}
	for _, step := range steps {
		if err := step(p, ctx, tx, c); err != nil {
			return err
		}
	}
	return nil
}

func rerunSystemRules(p *PG, ctx context.Context, tx pgx.Tx, c dataChange) error {
	return p.markSystemsChanged(ctx, tx, c.systems...)
}

// rerunSystemRulesOfValues marks without the time of the write: a value that
// changed hands was reported when it was reported.
func rerunSystemRulesOfValues(p *PG, ctx context.Context, tx pgx.Tx, c dataChange) error {
	return p.markStandardRulesDue(ctx, tx, c.systems...)
}

func rerunSystemCalcs(p *PG, ctx context.Context, tx pgx.Tx, c dataChange) error {
	return markSystemCalcRules(ctx, tx, c.systems...)
}

func rerunComponentCalcs(p *PG, ctx context.Context, tx pgx.Tx, c dataChange) error {
	return settleCalcOwnersOf(ctx, tx, componentCalc, c.components, "")
}

func rerunEventRules(p *PG, ctx context.Context, tx pgx.Tx, c dataChange) error {
	return p.wakeComponents(ctx, tx, c.components, nil, nil)
}

// portRulesSQL is the keys, by lane, that an enabled rule or an override of it
// reads ports on. A rule that reads them only as
// `instance in component.connection_ports` asks about the series' own port, so
// only the changed ports' series run it. every is set for a key some rule reads
// any other way (the list's length, another port's name): it runs on every
// series of the component. It is read once for a statement, so a rule's
// bindings are not gathered again for each series. Only a binding with criteria
// of its own can say anything, and an index holds just those.
const portRulesSQL = `select r.sample_key, r.sample_lane,
		bool_or(replace(c.said, 'instance in component.connection_ports', '') like '%connection_ports%') as every
	from component_event_rule r cross join lateral (select concat(r.fire_criteria::text, r.clear_criteria::text,
		(select string_agg(concat(b.fire_criteria::text, b.clear_criteria::text), '') from component_event_rule_binding b where b.rule_id = r.id and (b.fire_criteria is not null or b.clear_criteria is not null))) as said) c
	where r.enabled and c.said like '%connection_ports%'
	group by r.sample_key, r.sample_lane`

// portLanesSQL is the lanes some enabled rule, or an override of it, reads
// ports on.
const portLanesSQL = `select distinct r.sample_lane from component_event_rule r
	where r.enabled and concat(r.fire_criteria::text, r.clear_criteria::text,
		(select string_agg(concat(b.fire_criteria::text, b.clear_criteria::text), '') from component_event_rule_binding b where b.rule_id = r.id and (b.fire_criteria is not null or b.clear_criteria is not null))) like '%connection_ports%'
	order by 1`

func rerunPortRules(p *PG, ctx context.Context, tx pgx.Tx, c dataChange) error {
	return p.wakeComponents(ctx, tx, c.components, append([]string{}, c.ports...), c.lost)
}

// portsGoWith runs the port rules of what was connected to a component about
// to be deleted: its connections go with its row, and with them what was on
// those ports.
func (p *PG) portsGoWith(ctx context.Context, tx pgx.Tx, componentID string) error {
	rows, err := tx.Query(ctx, portsOfPeersSQL, componentID)
	if err != nil {
		return fmt.Errorf("storage: read what component %s is connected to: %w", componentID, err)
	}
	var changes []dataChange
	var peer string
	var ports, lost []string
	if _, err := pgx.ForEachRow(rows, []any{&peer, &ports, &lost}, func() error {
		changes = append(changes, dataChange{kind: changedPorts, components: []string{peer}, ports: ports, lost: lost})
		return nil
	}); err != nil {
		return fmt.Errorf("storage: read what component %s is connected to: %w", componentID, err)
	}
	for _, c := range changes {
		if err := p.rerunRules(ctx, tx, c); err != nil {
			return err
		}
	}
	return nil
}

// portsOfPeersSQL is every component with a port that leads to component $1,
// those ports, and the ones of them that carry a network link: what deleting it
// takes something off.
const portsOfPeersSQL = `select c.from_component_id::text, coalesce(array_agg(distinct c.from_port) filter (where c.from_port is not null), '{}'),
		coalesce(array_agg(distinct c.from_port) filter (where c.from_port is not null
			and exists (select 1 from connection_edge e where e.connection_id = c.id and e.protocol = 'network')), '{}')
	from connection_relationship c where c.to_component_id = $1::uuid and c.from_component_id <> $1::uuid and c.ended_at is null
	group by c.from_component_id order by c.from_component_id`
