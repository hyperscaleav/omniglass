package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection/probekeys"
	"github.com/hyperscaleav/omniglass/internal/collection/rejection"
	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/jackc/pgx/v5"
)

// A planned disruption holds the reachability alarm (#2927, ADR-2927). A
// disruptive command (a reboot, an outlet cut) closes the gate of each
// endpoint it takes down with a disrupted reason before it is sent, and the
// outpost holds it until the endpoint's own first up reading after the
// type's quiet, or the type's hold backstop (ADR-1651). The outpost still
// probes through the hold, so a device that boots for longer than the quiet
// reads down, and those downs are true: they land. What the hold holds back
// is the fire of a rule on that endpoint's endpoint-reachable, the reading
// the gate itself judges by: its streak waits, and fires the moment the hold
// ends with the endpoint still down, on a later reading or the sweep.
//
// Nothing else is held. A refusal beside the disruption (the device answered
// and refused) is a failure no boot explains, unless nothing is sent while it
// holds: that endpoint's down is a lost ping (ADR-4062), and a boot does. Every other key, every other
// endpoint and every other component judges as it always does. And the
// server bounds the hold by its own record, the command's last delivery plus
// its type's hold_seconds, so a gate left published as disrupted (an outpost
// gone silent mid-hold) never holds an alarm past the backstop.

// plannedDisruption is the command a published gate (an endpoint-rejection
// value) holds its endpoint for: a disrupted reason naming a command. false when
// it holds none. A refusal beside it is endpointHeld's to judge. Pure.
func plannedDisruption(published string) (int64, bool) {
	_, _, reasons := rejection.ParseSet(published)
	for _, r := range reasons {
		if r.Kind == rejection.KindDisrupted {
			return rejection.CommandOf(r.Source)
		}
	}
	return 0, false
}

// heldByPlannedDisruption reports whether a fire of r on the component's
// instance is held back at now: r reads endpoint-reachable and the endpoint
// the instance names is held by a planned disruption (endpointHeld), or r reads a switch port's link and every dependent
// on the port is so held (portHeld), and now is inside that command's hold, its last
// delivery plus its type's hold_seconds by the server's clock. It reads; it
// takes no lock.
func heldByPlannedDisruption(ctx context.Context, q querier, r EventRule, componentID, instance string, now time.Time) (bool, error) {
	if instance == "" {
		return false, nil
	}
	switch r.SampleKey {
	case probekeys.EndpointReachable:
		return endpointHeld(ctx, q, r, endpointRef{componentID, instance}, now)
	case PortLinkKey:
		return portHeld(ctx, q, r, componentID, instance, now)
	case outletStateKey:
		return outletHeld(ctx, q, r, componentID, instance, now)
	}
	return false, nil
}

// outletStateKey is the property a PDU reports each outlet's on or off on, one
// instance per outlet.
const outletStateKey = "outlet-state"

// outletHeld reports whether a fire on a PDU's outlet is held back (#4175): the
// newest command Omniglass sent the outlet that is still inside its hold is a
// power cycle, either the PDU's own set-outlet reboot or the power-cycle of the
// component on it. A switch off sent after a cycle is the newer one, so it is
// not held. It reads the PDU's last day of commands, its own and those sent
// through it, each by its index, and only when a rule is about to fire.
func outletHeld(ctx context.Context, q querier, r EventRule, pduID, outlet string, now time.Time) (bool, error) {
	var cycle bool
	err := q.QueryRow(ctx, `select cycle from (
			select c.dispatched_at, c.id, c.params ->> 'state' = '`+supplyCarriers[CommandPowerCycle].cycle+`' as cycle
			from command c join command_type ct on ct.id = c.command_type_id
			where c.component_id = $1::uuid and c.ts > $3::timestamptz - interval '1 day' and c.instance = $2 and c.via_component_id is null
			  and ct.official and ct.namespace = 'builtin' and ct.name = '`+supplyCarriers[CommandPowerCycle].command+`' and `+holdRunningSQL("$3::timestamptz")+`
			union all
			select c.dispatched_at, c.id, true
			from command c join command_type ct on ct.id = c.command_type_id
			where c.via_component_id = $1::uuid and c.ts > $3::timestamptz - interval '1 day' and c.target_instance = $2
			  and ct.official and ct.namespace = 'builtin' and ct.name = '`+CommandPowerCycle+`' and `+holdRunningSQL("$3::timestamptz")+`
		) sent order by dispatched_at desc, id desc limit 1`, pduID, outlet, now).Scan(&cycle)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("storage: rule %s: what was sent to outlet %s: %w", r.Name, outlet, err)
	}
	return cycle, nil
}

// portLagBudget bounds how long a dependent reading up explains its port
// still reading down (#2895): the switch's walk lags the device's own probe
// by a walk interval or two, never longer.
const portLagBudget = 2 * time.Minute

// portHeld reports whether a fire on a switch's port is held back (#2895): a
// planned disruption that darkens a device darkens the port it is plugged
// into, so the port is held while every dependent declared on it either has
// an endpoint inside a planned disruption's hold, or reads up on every
// endpoint since the port last read down (back from it, the switch's next walk
// not yet read), within portLagBudget. A port with no dependent, a dependent
// with no endpoint, one down unplanned, or one that read up before the port
// went down (a cable pulled under a device reached another way) is not held.
func portHeld(ctx context.Context, q querier, r EventRule, switchID, port string, now time.Time) (bool, error) {
	rows, err := q.Query(ctx, `
		with port as (select max(p.ts) as down_at from property p
			where p.component_id = $1::uuid and p.instance = $2
			  and p.property_type_id = (select id from property_type_in_effect() property_type where name = $3))
		select d.component_id::text, coalesce(e.name, ''),
			coalesce((select pr.value #>> '{}' = 'up' and pr.ts > (select down_at from port) and pr.ts > $5::timestamptz
				from property pr
				where pr.component_id = d.component_id and pr.instance = e.name
				  and pr.property_type_id = (select id from property_type_in_effect() property_type where name = $4)
				order by pr.id desc limit 1), false)
		from `+linkedPairsSQL("e.provider_component_id = $1::uuid and e.provider_port = $2 and e.protocol = '"+connection.ProtocolNetwork+"'")+` d
		left join endpoint e on e.component = d.component_id
		order by d.component_id, e.name`, switchID, port, PortLinkKey, probekeys.EndpointReachable, now.Add(-portLagBudget))
	if err != nil {
		return false, fmt.Errorf("storage: rule %s: the dependents on port %s: %w", r.Name, port, err)
	}
	type dep struct {
		ref endpointRef
		up  bool
	}
	deps, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (dep, error) {
		var d dep
		return d, row.Scan(&d.ref.componentID, &d.ref.instance, &d.up)
	})
	if err != nil {
		return false, fmt.Errorf("storage: rule %s: the dependents on port %s: %w", r.Name, port, err)
	}
	if len(deps) == 0 {
		return false, nil
	}
	// Per dependent: held by any endpoint's planned hold, or up on every one.
	type verdict struct{ held, up bool }
	byDep := map[string]*verdict{}
	var order []string
	for _, d := range deps {
		v, ok := byDep[d.ref.componentID]
		if !ok {
			v = &verdict{up: true}
			byDep[d.ref.componentID] = v
			order = append(order, d.ref.componentID)
		}
		if d.ref.instance == "" {
			v.up = false // no endpoint: nothing says it is fine
			continue
		}
		v.up = v.up && d.up
	}
	for _, c := range order {
		v := byDep[c]
		if !v.up {
			for _, d := range deps {
				if d.ref.componentID != c || d.ref.instance == "" {
					continue
				}
				h, err := endpointHeld(ctx, q, r, d.ref, now)
				if err != nil {
					return false, err
				}
				if h {
					v.held = true
					break
				}
			}
		}
		if !v.held && !v.up {
			return false, nil
		}
	}
	return true, nil
}

// endpointHeld reports whether the endpoint is held by a planned disruption
// still running at now: one its own published gate names, or one the server
// recorded for a command another outpost sent (command_hold, #3633), until the
// endpoint reads up again after that command ran. A refusal beside either is
// never held, save one whose down is a lost ping (rejection.HeldReason), and an out-of-band endpoint (a BMC) is not taken down, so the
// recorded hold leaves it alone. One statement reads them all.
func endpointHeld(ctx context.Context, q querier, r EventRule, e endpointRef, now time.Time) (bool, error) {
	var gate string
	var recorded, lostPing bool
	if err := q.QueryRow(ctx, endpointHoldSQL, e.componentID, e.instance, now).Scan(&gate, &recorded, &lostPing); err != nil {
		return false, fmt.Errorf("storage: rule %s: what holds %s: %w", r.Name, e.instance, err)
	}
	if _, refused, _ := rejection.ParseSet(gate); refused && !lostPing {
		return false, nil
	}
	if recorded {
		return true, nil
	}
	command, ok := plannedDisruption(gate)
	if !ok {
		return false, nil
	}
	var until time.Time
	err := q.QueryRow(ctx, `select c.dispatched_at + make_interval(secs => ct.hold_seconds)
		from command c join command_type ct on ct.id = c.command_type_id
		where c.id = $1 and ct.disruptive and c.dispatched_at is not null`, command).Scan(&until)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("storage: rule %s: the hold of command %d: %w", r.Name, command, err)
	}
	return now.Before(until), nil
}

// endpointHoldSQL reads one endpoint ($1 its component, $2 its name) at $3:
// the gate it last published, whether a live command_hold covers it, and
// whether its transport rung last read held by a refusal, nothing sent.
var endpointHoldSQL = `select coalesce((select value #>> '{}' from property
		where owner_kind = 'component' and component_id = $1::uuid and instance = $2 and provenance = 'observed'
		  and property_type_id = (select id from property_type where namespace = 'builtin' and name = 'endpoint-rejection')
		order by ts desc, id desc limit 1), ''),
	exists (select 1 from command_hold h join command c on c.id = h.command_id join command_type ct on ct.id = c.command_type_id
		where h.component_id = $1::uuid and h.ended_at is null and h.downstream_instance is null and ` + holdRunningSQL("$3::timestamptz") + `
		  and not exists (select 1 from endpoint e where e.component = h.component_id and e.name = $2 and e.out_of_band)
		  and not ` + backUpSinceSQL("h.component_id", "$2") + `),
	coalesce((select starts_with(value #>> '{}', '` + rejection.HeldReason + `') from property
		where owner_kind = 'component' and component_id = $1::uuid and instance = $2 and provenance = 'observed'
		  and property_type_id = (select id from property_type where namespace = 'builtin' and name = 'endpoint-responsive-reason')
		order by ts desc, id desc limit 1), false)`
