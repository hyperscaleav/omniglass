package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/jackc/pgx/v5"
)

// Power cycling a component through what feeds it (#3753). The command is the
// component's own (its permission, its row, its events), and is sent by the PDU
// or switch at the top of its power connection, as that one's own outlet or
// port command. command:issue on the component is the whole check, as for a
// command through a managing component (#3889).
//
// What feeds it is read from connection_edge: an AC power cord, or a network
// link to a switch port that gives power. A component with no endpoint between
// the two (a power strip) is walked through, and everything the outlet or port
// reaches counts when deciding whether a cycle would cut something else.

// The command types a component is power cycled with. Each is sent as the
// feeder's own command (supplyCarriers).
const (
	CommandPowerCycle = "power-cycle"
	CommandPoECycle   = "poe-cycle"
)

// supplyCarrier is how a power cycle is sent: the feeder's command, the params
// naming the outlet or port and the value that cycles it, what settles it, and
// the words a person calls them by.
type supplyCarrier struct {
	command   string
	param     string
	cycle     string
	stateKey  string
	portWord  string
	protocol  string
	gearWord  string
	otherType string
}

var supplyCarriers = map[string]supplyCarrier{
	CommandPowerCycle: {command: "set-outlet", param: "outlet", cycle: "reboot", stateKey: "outlet-state",
		portWord: "outlet", protocol: connection.ProtocolACPower, gearWord: "PDU", otherType: CommandPoECycle},
	CommandPoECycle: {command: "set-port-poe", param: "port", cycle: "cycle", stateKey: "poe-state",
		portWord: "port", protocol: connection.ProtocolNetwork, gearWord: "switch", otherType: CommandPowerCycle},
}

// isPowerCycle is whether a command type is a shipped power cycle. An
// operator's own type of the same name is theirs, sent as any other command.
func isPowerCycle(ct *CommandType) bool {
	_, ok := supplyCarriers[ct.Name]
	return ok && ct.Official
}

// carrierCommandSQL is the feeder's command for a power-cycle command type (an
// SQL expression), null for any other.
func carrierCommandSQL(commandType string) string {
	return `(case ` + commandType + ` when '` + CommandPowerCycle + `' then '` + supplyCarriers[CommandPowerCycle].command +
		`' when '` + CommandPoECycle + `' then '` + supplyCarriers[CommandPoECycle].command + `' end)`
}

// The port properties a supply is read by.
const (
	portDrawKey      = "port-poe-power"
	outletCurrentKey = "outlet-current"
)

// PowerSupply is one thing that feeds a component.
type PowerSupply struct {
	// CommandType cycles it: power-cycle for an outlet, poe-cycle for a port.
	CommandType string
	// Feeder is the PDU or switch, FeederHidden one the reader may not open:
	// its name and label alone, with no port, state or current (ADR-4472).
	FeederID, Feeder, FeederLabel string
	FeederHidden                  bool
	Port, PortWord                string
	// State is the outlet's or port's own reported on or off, empty with none.
	State string
	// Current is the outlet's measured current in amperes.
	Current *float64

	connectionID string
	// shared: the outlet or port reaches something beside this component.
	shared bool
	// idle: the port is on and nothing is drawing power from it.
	idle bool
	// down and gone: the PDU or switch is down, or its last read no longer
	// finds the outlet or port, so what was last read of it is not current.
	down, gone bool
	// chain is the component and the carriers between it and the feeder.
	chain []string
	// connections are the connections walked from the component to the feeder.
	connections []string
}

// supplyState is what decides whether a supply can be cycled.
type supplyState struct {
	supplies []PowerSupply
	// asked is the command type asked for.
	asked string
	// The rest are read of the one supply.
	feederDown, neverReported, gone, canSwitch bool
}

// supplyRefusal is why the component cannot be power cycled, written for the
// person asking, empty when it can. It names the PDU or switch by name alone,
// and says of what else is fed only that there is something. Of a PDU or
// switch the reader may not open it does not say which outlet or port. Pure.
func supplyRefusal(s supplyState) string {
	switch {
	case len(s.supplies) == 0:
		return "no power connection says what feeds this component"
	case len(s.supplies) > 1:
		return "this component has more than one power connection, so cycling one would not turn it off"
	}
	sup := s.supplies[0]
	c := supplyCarriers[sup.CommandType]
	which := c.portWord + " " + sup.Port
	if sup.FeederHidden {
		which = "the " + c.portWord
	}
	// By what the card calls it: its label, else its name. One the reader may
	// not open goes by its name.
	if !sup.FeederHidden && sup.FeederLabel != "" {
		sup.Feeder = sup.FeederLabel
	}
	at := which + " on " + sup.Feeder
	switch {
	case s.asked != sup.CommandType:
		return fmt.Sprintf("%s feeds this component, so send %s", at, sup.CommandType)
	case s.feederDown:
		return fmt.Sprintf("%s is down, so it cannot switch %s", sup.Feeder, which)
	case s.gone:
		return at + " is gone: the last read did not find it"
	case s.neverReported:
		return fmt.Sprintf("%s has never reported %s", sup.Feeder, which)
	case sup.State == "off":
		return at + " is off, so a cycle would only turn it on"
	case sup.State != "on":
		return fmt.Sprintf("%s has not reported %s as on", sup.Feeder, which)
	case c.param == "outlet" && !isOutletNumber(sup.Port):
		return fmt.Sprintf("%s has no outlet number %s can name, so it cannot switch %s", sup.Feeder, c.command, which)
	case sup.idle:
		return at + " gives no power, so a cycle would do nothing"
	case sup.shared:
		return at + " also feeds something else, so a cycle would cut that too"
	case !s.canSwitch:
		return fmt.Sprintf("%s cannot switch %s: no driver on it has that command", sup.Feeder, which)
	}
	return ""
}

// supplyEdge is one power or network connection into or out of a component.
type supplyEdge struct {
	connectionID, protocol, component, port string
}

func readEdges(ctx context.Context, q querier, sql string, args ...any) ([]supplyEdge, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("storage: read power connections: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (supplyEdge, error) {
		var e supplyEdge
		return e, row.Scan(&e.connectionID, &e.protocol, &e.component, &e.port)
	})
}

// edgesIn is what a component depends on for power or network.
func edgesIn(ctx context.Context, q querier, componentID string) ([]supplyEdge, error) {
	return readEdges(ctx, q, `select connection_id::text, protocol, provider_component_id::text, coalesce(provider_port, '')
		from connection_edge where dependent_component_id = $1::uuid and connection_id is not null and protocol = any($2)
		order by protocol, provider_port, connection_id`, componentID, []string{connection.ProtocolACPower, connection.ProtocolNetwork})
}

// edgesOut is what depends on a component for power or network.
func edgesOut(ctx context.Context, q querier, componentID string) ([]supplyEdge, error) {
	return readEdges(ctx, q, `select connection_id::text, protocol, dependent_component_id::text, coalesce(provider_port, '')
		from connection_edge where provider_component_id = $1::uuid and connection_id is not null and protocol = any($2)
		order by protocol, provider_port, connection_id`, componentID, []string{connection.ProtocolACPower, connection.ProtocolNetwork})
}

func hasEndpoint(ctx context.Context, q querier, componentID string) (bool, error) {
	var has bool
	if err := q.QueryRow(ctx, `select exists (select 1 from endpoint where component = $1::uuid)`, componentID).Scan(&has); err != nil {
		return false, fmt.Errorf("storage: does %s have an endpoint: %w", componentID, err)
	}
	return has, nil
}

// portReading is a component's live reading of a property or a metric at one
// outlet or port, nil with none.
func (p *PG) portReading(ctx context.Context, q querier, ct *CommandType, componentID, port string) (*CurrentValue, error) {
	every, err := p.latestObservedTargetValues(ctx, q, ct, "component", componentID)
	if err != nil {
		return nil, err
	}
	return newestAt(port, every), nil
}

func valueString(v *CurrentValue) string {
	if v == nil {
		return ""
	}
	var s string
	_ = json.Unmarshal(v.Value, &s)
	return s
}

func valueNumber(v *CurrentValue) *float64 {
	if v == nil {
		return nil
	}
	var f float64
	if json.Unmarshal(v.Value, &f) != nil {
		return nil
	}
	return &f
}

// powerSupplies is what feeds a component. An outlet counts whether it is on
// or off. A switch port counts while it gives power, or, with nothing else
// feeding the component, when its power is set off or it is on and gives none
// (both refused).
func (p *PG) powerSupplies(ctx context.Context, q querier, componentID string) ([]PowerSupply, error) {
	direct, err := edgesIn(ctx, q, componentID)
	if err != nil {
		return nil, err
	}
	var live, off, idle []PowerSupply
	for _, first := range direct {
		ups, err := p.climb(ctx, q, componentID, first, map[string]bool{componentID: true})
		if err != nil {
			return nil, err
		}
		for _, s := range ups {
			if s.CommandType == CommandPowerCycle {
				live = append(live, s)
				continue
			}
			draw, err := p.portReading(ctx, q, &CommandType{TargetMetricType: portDrawKey}, s.FeederID, s.Port)
			if err != nil {
				return nil, err
			}
			if w := valueNumber(draw); w != nil && *w > 0 {
				live = append(live, s)
			} else if s.State == "off" {
				off = append(off, s)
			} else if s.State == "on" && w != nil {
				s.idle = true
				idle = append(idle, s)
			}
		}
	}
	if len(live) == 0 {
		live = off
	}
	// A port that is on and gives nothing is still where the component is
	// plugged in: a hung camera draws nothing.
	if len(live) == 0 {
		return idle, nil
	}
	return live, nil
}

// climb follows one connection up through components with no endpoint to the
// outlets or ports at the top.
func (p *PG) climb(ctx context.Context, q querier, componentID string, first supplyEdge, seen map[string]bool) ([]PowerSupply, error) {
	edge, chain, connections := first, []string{componentID}, []string{first.connectionID}
	for !seen[edge.component] {
		seen[edge.component] = true
		reads, err := hasEndpoint(ctx, q, edge.component)
		if err != nil {
			return nil, err
		}
		if reads {
			break
		}
		above, err := edgesIn(ctx, q, edge.component)
		if err != nil {
			return nil, err
		}
		above = slices.DeleteFunc(above, func(e supplyEdge) bool { return e.protocol != first.protocol })
		if len(above) == 0 {
			break
		}
		if len(above) > 1 {
			var out []PowerSupply
			for _, a := range above {
				ups, err := p.climb(ctx, q, edge.component, a, seen)
				if err != nil {
					return nil, err
				}
				for i := range ups {
					ups[i].chain = append(slices.Clone(chain), ups[i].chain...)
					ups[i].connections = append(slices.Clone(connections), ups[i].connections...)
				}
				out = append(out, ups...)
			}
			return out, nil
		}
		chain = append(chain, edge.component)
		edge = above[0]
		connections = append(connections, edge.connectionID)
	}
	commandType := CommandPowerCycle
	if first.protocol == connection.ProtocolNetwork {
		commandType = CommandPoECycle
	}
	if edge.port == "" {
		return nil, nil
	}
	c := supplyCarriers[commandType]
	state, err := p.portReading(ctx, q, &CommandType{TargetPropertyType: c.stateKey}, edge.component, edge.port)
	if err != nil {
		return nil, err
	}
	return []PowerSupply{{CommandType: commandType, FeederID: edge.component, Port: edge.port, PortWord: c.portWord, State: valueString(state),
		connectionID: first.connectionID, chain: chain, connections: connections}}, nil
}

// reaches is whether the outlet or port feeds anything beside the supply's own
// chain. From an outlet everything down the power cords counts, and everything
// a switch on the way powers over its ports. From a switch port only what is
// plugged into it counts, and on through components with no endpoint.
func (p *PG) reaches(ctx context.Context, q querier, s PowerSupply) (bool, error) {
	protocol := supplyCarriers[s.CommandType].protocol
	top, err := edgesOut(ctx, q, s.FeederID)
	if err != nil {
		return false, err
	}
	var queue []string
	for _, e := range top {
		if e.protocol == protocol && e.port == s.Port {
			queue = append(queue, e.component)
		}
	}
	seen := map[string]bool{s.FeederID: true}
	for len(queue) > 0 {
		c := queue[0]
		queue = queue[1:]
		if seen[c] {
			continue
		}
		seen[c] = true
		if !slices.Contains(s.chain, c) {
			return true, nil
		}
		below, err := edgesOut(ctx, q, c)
		if err != nil {
			return false, err
		}
		reads, err := hasEndpoint(ctx, q, c)
		if err != nil {
			return false, err
		}
		for _, e := range below {
			feeds := e.protocol == connection.ProtocolACPower || !reads
			if !feeds && protocol == connection.ProtocolACPower {
				draw, err := p.portReading(ctx, q, &CommandType{TargetMetricType: portDrawKey}, c, e.port)
				if err != nil {
					return false, err
				}
				w := valueNumber(draw)
				feeds = w != nil && *w > 0
			}
			if feeds {
				queue = append(queue, e.component)
			}
		}
	}
	return false, nil
}

// supplyOf reads what feeds a component and why it cannot be cycled with the
// command type asked (empty asks with the supply's own), all of it from one
// querier, so a caller holding a transaction judges and sends on the same
// state. read is the set of components the person asking may open, nil for a
// reason that is stored, which anyone reading the command sees.
func (p *PG) supplyOf(ctx context.Context, q querier, componentID, asked string, read *scope.Set) ([]PowerSupply, string, error) {
	supplies, err := p.powerSupplies(ctx, q, componentID)
	if err != nil {
		return nil, "", err
	}
	for i := range supplies {
		s := &supplies[i]
		if err := q.QueryRow(ctx, `select name, coalesce(label, '') from component where id = $1::uuid`, s.FeederID).Scan(&s.Feeder, &s.FeederLabel); err != nil {
			return nil, "", fmt.Errorf("storage: name the feeder: %w", err)
		}
		if s.shared, err = p.reaches(ctx, q, *s); err != nil {
			return nil, "", err
		}
		s.FeederHidden = read == nil
		if read != nil {
			// On q, not the pool: a caller holding a transaction must not
			// wait for a second connection.
			open, err := inScopeTree(ctx, q, componentConfig.table, s.FeederID, *read)
			if err != nil {
				return nil, "", err
			}
			s.FeederHidden = !open
		}
	}
	for i := range supplies {
		s := &supplies[i]
		if err := q.QueryRow(ctx, `select exists (select 1 from alarm a join severity_level l on l.name = a.severity
				where a.component_id = $1::uuid and a.cleared_at is null and l.health_effect = 'outage')
			or exists (select 1 from endpoint e where e.component = $1::uuid and not e.out_of_band and `+latestReachSQL("e.component", "e.name")+` = 'down')`,
			s.FeederID).Scan(&s.down); err != nil {
			return nil, "", fmt.Errorf("storage: is %s down: %w", s.Feeder, err)
		}
		absent, _, err := instanceAbsence(ctx, q, "component", s.FeederID, s.Port, supplyCarriers[s.CommandType].stateKey)
		if err != nil {
			return nil, "", err
		}
		s.gone = absent != ""
	}
	state := supplyState{supplies: supplies, asked: asked}
	if len(supplies) != 1 {
		return supplies, supplyRefusal(state), nil
	}
	s := supplies[0]
	c := supplyCarriers[s.CommandType]
	if asked == "" {
		state.asked = s.CommandType
	}
	state.feederDown, state.gone = s.down, s.gone
	if err := q.QueryRow(ctx, `select exists (select 1 from endpoint e join driver dr on dr.id = e.driver_id
		where e.component = $1::uuid and `+ownBindingSQL("dr.spec", "$2::text")+`)`, s.FeederID, c.command).Scan(&state.canSwitch); err != nil {
		return nil, "", fmt.Errorf("storage: can %s switch: %w", s.Feeder, err)
	}
	if s.State == "" && !state.gone {
		var ever bool
		if err := q.QueryRow(ctx, `select exists (select 1 from property v where v.owner_kind = 'component' and v.component_id = $1::uuid
			and v.instance = $2 and v.provenance = 'observed'
			and v.property_type_id = (select k.id from property_type_in_effect() k where k.name = $3))`, s.FeederID, s.Port, c.stateKey).Scan(&ever); err != nil {
			return nil, "", fmt.Errorf("storage: was %s %s ever reported: %w", c.portWord, s.Port, err)
		}
		state.neverReported = !ever
	}
	return supplies, supplyRefusal(state), nil
}

// ComponentPower is what feeds a component, and whether it can be cycled.
type ComponentPower struct {
	Component string
	Supplies  []PowerSupply
	// CommandType cycles it, empty when nothing does.
	CommandType string
	// Refusal is why it cannot be cycled now, empty when it can.
	Refusal string
	// NetworkDependents counts what gets its network through the component.
	NetworkDependents int
}

// networkDependents counts the components that get their network through one,
// however far down, each once and never itself. All of them, whoever is asking:
// they lose it too, and the count names none.
func networkDependents(ctx context.Context, q querier, componentID string) (int, error) {
	var n int
	if err := q.QueryRow(ctx, `with recursive down (id) as (
			select $1::uuid
			union
			-- The offset keeps it a lookup per component by the provider index,
			-- where the planner would read every connection in the fleet.
			select d.id from down cross join lateral (
				select e.dependent_component_id as id from connection_edge e
				where e.provider_component_id = down.id and e.protocol = $2 and e.connection_id is not null offset 0) d)
		select count(*) - 1 from down`, componentID, connection.ProtocolNetwork).Scan(&n); err != nil {
		return 0, fmt.Errorf("storage: what gets its network through %s: %w", componentID, err)
	}
	return n, nil
}

// ComponentPower reads what feeds a component. ref is resolved in the reader's
// component:read set. A PDU or switch outside it is named and nothing more:
// no id, and no current from an outlet that also feeds something else.
func (p *PG) ComponentPower(ctx context.Context, ref string, read scope.Set) (*ComponentPower, error) {
	id, err := p.resolveTargetID(ctx, p.pool, "component", ref, read, read)
	if err != nil {
		return nil, err
	}
	comp, err := p.GetComponent(ctx, id, read)
	if err != nil {
		return nil, err
	}
	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, fmt.Errorf("storage: begin read power: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	supplies, refusal, err := p.supplyOf(ctx, tx, id, "", &read)
	if err != nil {
		return nil, err
	}
	out := &ComponentPower{Component: comp.Name, Supplies: supplies, Refusal: refusal}
	if len(supplies) == 1 {
		out.CommandType = supplies[0].CommandType
		if out.NetworkDependents, err = networkDependents(ctx, tx, id); err != nil {
			return nil, err
		}
	}
	// The card sends the bare name, which is the operator's own type on an
	// install that had one.
	if out.Refusal == "" && out.CommandType != "" {
		var shipped bool
		if err := tx.QueryRow(ctx, `select official from command_type_in_effect() command_type where name = $1`, out.CommandType).Scan(&shipped); err != nil {
			return nil, fmt.Errorf("storage: the %s command type: %w", out.CommandType, err)
		}
		if !shipped {
			out.Refusal = "this install has its own " + out.CommandType + " command type, so rename it to power cycle from here"
		}
	}
	for i := range out.Supplies {
		s := &out.Supplies[i]
		if s.FeederHidden {
			// A name and a label, and nothing else of it (ADR-4472).
			s.FeederID, s.Port, s.State = "", "", ""
			continue
		}
		if s.down || s.gone {
			s.State = ""
			continue
		}
		if s.CommandType == CommandPowerCycle {
			amps, err := p.portReading(ctx, tx, &CommandType{TargetMetricType: outletCurrentKey}, s.FeederID, s.Port)
			if err != nil {
				return nil, err
			}
			s.Current = valueNumber(amps)
		}
	}
	return out, nil
}

// PowerFeeders are the PDUs and switches that feed a component, by id, for
// the server's own use: a live page following the component hears when their
// readings are taken, since that is where its outlet's state and current are.
// Nothing of them is handed to the caller.
func (p *PG) PowerFeeders(ctx context.Context, componentID string) ([]string, error) {
	supplies, err := p.powerSupplies(ctx, p.pool, componentID)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, s := range supplies {
		out = append(out, s.FeederID)
	}
	return out, nil
}

// lockSupply takes what keeps a supply as it was read until the transaction
// ends: the connection writers' locks, so no connection is made or moved, and
// a share lock on each live connection walked, so none of them ends.
func lockSupply(ctx context.Context, tx pgx.Tx) error {
	return lockLinks(ctx, tx, []string{connection.ProtocolACPower, connection.ProtocolNetwork})
}

// holdConnections share-locks the connections a supply was walked over and
// reports whether all are still live.
func holdConnections(ctx context.Context, tx pgx.Tx, s PowerSupply) (bool, error) {
	ids, err := collectStrings(ctx, tx, `select id::text from connection_relationship where id = any($1::uuid[]) and ended_at is null
		order by id for share`, s.connections)
	if err != nil {
		return false, fmt.Errorf("storage: hold the power connections: %w", err)
	}
	return len(ids) == len(slices.Compact(slices.Sorted(slices.Values(s.connections)))), nil
}

const supplyChanged = "its power connection changed, so nothing was cycled"

// issuePowerCycle records a power cycle on a component: the component's
// command, sent by the PDU or switch that feeds it, settling on what that one
// reports of the outlet or port.
func (p *PG) issuePowerCycle(ctx context.Context, actorID, componentID string, ct *CommandType, instance string, value, params json.RawMessage, read scope.Set) (*Command, error) {
	if instance != "" || len(value) > 0 || len(paramsMap(params)) > 0 {
		return nil, fmt.Errorf("%w: %s takes no instance, value or params: the power connection says which outlet or port", ErrCommandParamsInvalid, ct.Name)
	}
	c := supplyCarriers[ct.Name]
	carrier, err := p.GetCommandType(ctx, c.command)
	if err != nil {
		return nil, err
	}
	// A delete of the component or the PDU takes the same rows in the other
	// order, so an issue Postgres aborts for it runs again.
	return retryDeadlock(ctx, func() (*Command, error) {
		return p.recordPowerCycle(ctx, actorID, componentID, ct, c, carrier, read)
	})
}

// recordPowerCycle is issuePowerCycle's transaction.
func (p *PG) recordPowerCycle(ctx context.Context, actorID, componentID string, ct *CommandType, c supplyCarrier, carrier *CommandType, read scope.Set) (*Command, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin issue power cycle: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := lockSupply(ctx, tx); err != nil {
		return nil, err
	}
	supplies, refusal, err := p.supplyOf(ctx, tx, componentID, ct.Name, &read)
	if err != nil {
		return nil, err
	}
	if refusal != "" {
		return nil, &CommandRouteRefusal{Reason: refusal}
	}
	s := supplies[0]
	if live, err := holdConnections(ctx, tx, s); err != nil {
		return nil, err
	} else if !live {
		return nil, &CommandRouteRefusal{Reason: supplyChanged}
	}
	// The value it intends and the way it must be seen to get there are the
	// feeder's own cycle: on, through off.
	sent, err := supplyParams(c, s.Port)
	if err != nil {
		return nil, err
	}
	_, gate, err := intendedFor(carrier, nil, sent)
	if err != nil {
		return nil, err
	}
	own, err := json.Marshal(map[string]any{c.param: paramsMap(sent)[c.param]})
	if err != nil {
		return nil, err
	}
	in := &commandIssue{ct: ct, instance: s.Port, value: json.RawMessage(`"on"`), params: own, gate: gate, opensIntended: true,
		observedOn: s.FeederID,
		route: &commandRoute{relationshipType: relationship.TypeConnection, relationshipID: s.connectionID,
			targetKind: "component", targetID: componentID, targetInstance: s.Port, viaID: s.FeederID}}
	cmd, err := p.recordIssue(ctx, tx, actorID, "component", componentID, in)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit issue power cycle: %w", err)
	}
	return cmd, nil
}

// supplyParams is the feeder's command's params for a cycle of one outlet or
// port: outlet 4 rides as a number, as set-outlet types it. Pure.
func supplyParams(c supplyCarrier, port string) (json.RawMessage, error) {
	var at any = port
	if c.param == "outlet" && isOutletNumber(port) {
		at = json.Number(port)
	}
	raw, err := json.Marshal(map[string]any{c.param: at, "state": c.cycle})
	if err != nil {
		return nil, fmt.Errorf("storage: params to cycle %s %s: %w", c.portWord, port, err)
	}
	return raw, nil
}

// isOutletNumber is a whole number from 1 written the one way set-outlet names
// it: "7", never "07" or "+7". Pure.
func isOutletNumber(port string) bool {
	n, err := strconv.Atoi(port)
	return err == nil && n > 0 && strconv.Itoa(n) == port
}

// supplyDispatch is a power cycle about to be handed to an outpost.
type supplyDispatch struct {
	componentID, commandType, viaID, port string
}

// stillFeeds is why a queued power cycle may no longer be sent, empty when it
// may: what feeds the component must be the outlet or port it was issued for,
// and, before a first delivery, every other refusal must still not apply. A
// redelivery is judged on the connections alone, since its own cycle may be
// what has the outlet off.
func (p *PG) stillFeeds(ctx context.Context, tx pgx.Tx, d supplyDispatch, redelivery bool) (string, error) {
	supplies, refusal, err := p.supplyOf(ctx, tx, d.componentID, d.commandType, nil)
	if err != nil {
		return "", err
	}
	if len(supplies) != 1 || supplies[0].FeederID != d.viaID || supplies[0].Port != d.port {
		return supplyChanged, nil
	}
	if live, err := holdConnections(ctx, tx, supplies[0]); err != nil {
		return "", err
	} else if !live {
		return supplyChanged, nil
	}
	if redelivery {
		if supplies[0].shared {
			return supplyRefusal(supplyState{supplies: supplies, asked: d.commandType, canSwitch: true}), nil
		}
		return "", nil
	}
	return refusal, nil
}

// supplyBinding is the feeder's binding that carries a power cycle, nil when
// its driver has none.
func supplyBinding(sp *driver.Spec, commandType string) *driver.CommandBinding {
	b := ownBinding(sp, supplyCarriers[commandType].command)
	if b == nil || b.Settle == nil || b.Settle.From != driver.SettleFromResponse {
		return b
	}
	// A power cycle settles on what the outlet or port reads, never on the
	// PDU's or switch's answer to the request.
	read := *b
	read.Settle = nil
	return &read
}
