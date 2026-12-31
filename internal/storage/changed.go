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
	// changedValues: a component or system gained or lost values through a
	// service's record.
	changedValues
	// changedPorts: a component gained or lost something connected to a port.
	changedPorts
)

// dataChange is one change: what kind, and the components and systems it is
// about. Nothing else is evaluated.
type dataChange struct {
	kind                changeKind
	components, systems []string
	// ports are the names of the ports that gained or lost something.
	ports []string
}

// rerunStep has one kind of rule evaluate again for a change, in the write's
// transaction.
type rerunStep func(p *PG, ctx context.Context, tx pgx.Tx, c dataChange) error

// reruns is the table: for each kind of change, the rules that read it. Steps
// run in the order written, which is the order their locks are taken in.
var reruns = map[changeKind][]rerunStep{
	changedMembers: {rerunSystemRules},
	changedSlots:   {rerunSystemRules, rerunSystemCalcs},
	changedValues:  {rerunComponentCalcs, rerunSystemCalcs, rerunSystemRulesOfValues, rerunEventRules},
	changedPorts:   {rerunPortRules},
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
	return p.wakeComponents(ctx, tx, c.components, "true")
}

// rulePortsSQL is whether event rule r, or an override of it, has to look at
// this series again when the ports in $2 change. A rule that reads the ports only
// as `instance in component.connection_ports` asks about the series' own port, so
// only those ports' series run it. One that reads the list any other way (its
// length, another port's name) runs on every series of the component.
const rulePortsSQL = `exists (select 1 from (select concat(r.fire_criteria::text, r.clear_criteria::text,
		(select string_agg(concat(b.fire_criteria::text, b.clear_criteria::text), '') from component_event_rule_binding b where b.rule_id = r.id)) as said) c
	where c.said like '%connection_ports%'
		and ({instance} = any($2::text[]) or replace(c.said, 'instance in component.connection_ports', '') like '%connection_ports%'))`

func rerunPortRules(p *PG, ctx context.Context, tx pgx.Tx, c dataChange) error {
	return p.wakeComponents(ctx, tx, c.components, rulePortsSQL, c.ports)
}

// portsGoWith runs the port rules of what was connected to a component about
// to be deleted: its connections go with its row, and with them what was on
// those ports.
func (p *PG) portsGoWith(ctx context.Context, tx pgx.Tx, componentID string) error {
	var peers, ports []string
	if err := tx.QueryRow(ctx, portsOfPeersSQL, componentID).Scan(&peers, &ports); err != nil {
		return fmt.Errorf("storage: read what component %s is connected to: %w", componentID, err)
	}
	return p.rerunRules(ctx, tx, dataChange{kind: changedPorts, components: peers, ports: ports})
}

// portsOfPeersSQL is every component with a network port that leads to
// component $1, and those ports: what deleting it takes something off.
const portsOfPeersSQL = `select coalesce(array_agg(distinct from_component_id::text), '{}'), coalesce(array_agg(distinct from_port) filter (where from_port is not null), '{}')
	from connection_relationship where to_component_id = $1::uuid and from_component_id <> $1::uuid and ended_at is null`
