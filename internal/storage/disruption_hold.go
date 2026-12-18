package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection/probekeys"
	"github.com/hyperscaleav/omniglass/internal/collection/rejection"
	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/rules"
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
// and refused) is a failure no boot explains. Every other key, every other
// endpoint and every other component judges as it always does. And the
// server bounds the hold by its own record, the command's last delivery plus
// its type's hold_seconds, so a gate left published as disrupted (an outpost
// gone silent mid-hold) never holds an alarm past the backstop.

// plannedDisruption is the command a published gate (an endpoint-rejection
// value) holds its endpoint for: a disrupted reason naming a command, with no
// refusal beside it. false when the gate holds no planned disruption. Pure.
func plannedDisruption(published string) (int64, bool) {
	_, refused, reasons := rejection.ParseSet(published)
	if refused {
		return 0, false
	}
	for _, r := range reasons {
		if r.Kind == rejection.KindDisrupted {
			return rejection.CommandOf(r.Source)
		}
	}
	return 0, false
}

// heldByPlannedDisruption reports whether a fire of r on the component's
// instance is held back at now: r reads endpoint-reachable and the endpoint
// the instance names is held by a planned disruption (endpointHeld), or r
// reads a switch port's link and everything connected on the port is so held
// (portHeld), or r reads an outlet's state and a command cut that outlet
// (outletHeld), or r reads through the component's power relationship and a
// command cut the outlet it is on (powerUpstreamHeld), and now is inside that
// command's hold, its last delivery plus its type's hold_seconds by the
// server's clock. It reads; it takes no lock. outletCut, when not nil, is
// whether the outlet the component is on is so cut, already read.
func heldByPlannedDisruption(ctx context.Context, q querier, r EventRule, componentID, instance string, now time.Time, outletCut *bool) (bool, error) {
	if readsThroughPower(r) {
		if outletCut != nil {
			if *outletCut {
				return true, nil
			}
		} else if held, err := powerUpstreamHeld(ctx, q, r, componentID, now); err != nil || held {
			return held, err
		}
	}
	if instance == "" {
		return false, nil
	}
	switch r.SampleKey {
	case probekeys.EndpointReachable:
		return endpointHeld(ctx, q, r, endpointRef{componentID, instance}, now)
	case PortLinkKey:
		return portHeld(ctx, q, r, componentID, instance, now)
	case OutletStateKey:
		return outletHeld(ctx, q, r, componentID, instance, now)
	}
	return false, nil
}

// readsThroughPower reports whether r's criteria read a value through a power
// relationship (upstream.power).
func readsThroughPower(r EventRule) bool {
	reads, err := rules.CriteriaUpstreamReads(r.FireCriteria, r.ClearCriteria)
	if err != nil {
		return false
	}
	for _, u := range reads {
		if u.Type == relationship.TypePower {
			return true
		}
	}
	return false
}

// powerUpstreamHeld reports whether a fire of a rule that reads through a
// component's power relationship is held back (#3634): the outlet it reads is
// cut by a planned command (outletHeld). A display drawing nothing while its
// outlet is power cycled is what the cycle does. It asks only of the one
// outlet the component is on, the one the rule reads; a component on two has
// none, and nothing is held.
func powerUpstreamHeld(ctx context.Context, q querier, r EventRule, componentID string, now time.Time) (bool, error) {
	var up, outlet string
	err := q.QueryRow(ctx, `select l.upstream::text, l.instance from (`+onlyUpstreamSQL()+`) l where l.type = $2`,
		[]string{componentID}, relationship.TypePower).Scan(&up, &outlet)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("storage: rule %s: the outlet it reads: %w", r.Name, err)
	}
	return outletHeld(ctx, q, r, up, outlet, now)
}

// outletHeld reports whether a fire on a PDU's outlet is held back (#3634): a
// command cut that outlet, sent to the PDU itself or on behalf of what the
// outlet powers, and its hold is still running. It asks the command, not what
// the outlet powers as portHeld does: a display being rebooted says nothing of
// its outlet, and a fault that turns the outlet off under it must still alarm.
// The hold is over once the outlet reads on after the command ran, so an
// outlet that goes off again by itself alarms.
func outletHeld(ctx context.Context, q querier, r EventRule, pduID, outlet string, now time.Time) (bool, error) {
	var held bool
	if err := q.QueryRow(ctx, outletHoldSQL, pduID, outlet, now).Scan(&held); err != nil {
		return false, fmt.Errorf("storage: rule %s: what holds outlet %s: %w", r.Name, outlet, err)
	}
	return held, nil
}

// outletHoldSQL is whether a command's cut of outlet $2 of component $1 still
// holds at $3 (outletHoldExpr).
var outletHoldSQL = `select ` + outletHoldExpr("$1::uuid", "$2", "$3::timestamptz")

// outletHoldExpr is whether a command's cut of an outlet still holds at a time,
// the PDU, the outlet and the time SQL expressions. A command acts on the
// outlet when it intends a value there (a power cycle asked of what the outlet
// powers does, on the PDU), or when its type names the param that holds the
// outlet. One that gives power (set-outlet on) is not disruptive and holds
// nothing.
func outletHoldExpr(pdu, outlet, now string) string {
	return `(with key as (select id from property_type_in_effect() property_type where name = '` + OutletStateKey + `'),
	cut(id) as (
		select p.command_id from property p where p.owner_kind = 'component' and p.component_id = ` + pdu + ` and p.instance = ` + outlet + `
			and p.provenance = 'intended' and p.command_id is not null and p.property_type_id = (select id from key)
		union
		select c.id from command c join command_type ct on ct.id = c.command_type_id
		where c.owner_kind = 'component' and c.component_id = ` + pdu + ` and c.params ->> ct.power_outlet_param = ` + outlet + `)
	select exists (select 1 from cut join command c on c.id = cut.id join command_type ct on ct.id = c.command_type_id
		where ct.disruptive and (ct.disruptive_when is null or ct.disruptive_when -> 'in' @> (c.params -> (ct.disruptive_when ->> 'param')))
		  and ` + holdRunningSQL(now) + `
		  and not exists (select 1 from property p where p.owner_kind = 'component' and p.component_id = ` + pdu + ` and p.instance = ` + outlet + `
			and p.provenance = 'observed' and p.property_type_id = (select id from key)
			and p.value #>> '{}' = 'on' and p.ts > coalesce(c.executed_at, c.dispatched_at))))`
}

// portLagBudget bounds how long a connected component reading up explains its port
// still reading down (#2895): the switch's walk lags the device's own probe
// by a walk interval or two, never longer.
const portLagBudget = 2 * time.Minute

// portHeld reports whether a fire on a switch's port is held back (#2895): a
// planned disruption that darkens a device darkens the port it is plugged
// into, so the port is held while everything connected on it either has
// an endpoint inside a planned disruption's hold, or reads up on every
// endpoint since the port last read down (back from it, the switch's next walk
// not yet read), within portLagBudget. A port with nothing connected, a component
// with no endpoint, one down unplanned, or one that read up before the port
// went down (a cable pulled under a device reached another way) is not held.
func portHeld(ctx context.Context, q querier, r EventRule, switchID, port string, now time.Time) (bool, error) {
	rows, err := q.Query(ctx, `
		with port as (select max(p.ts) as down_at from property p
			where p.component_id = $1::uuid and p.instance = $2
			  and p.property_type_id = (select id from property_type_in_effect() property_type where name = $3))
		select r.downstream_component_id::text, coalesce(e.name, ''),
			coalesce((select pr.value #>> '{}' = 'up' and pr.ts > (select down_at from port) and pr.ts > $5::timestamptz
				from property pr
				where pr.component_id = r.downstream_component_id and pr.instance = e.name
				  and pr.property_type_id = (select id from property_type_in_effect() property_type where name = $4)
				order by pr.id desc limit 1), false)
		from connection_relationship r left join endpoint e on e.component = r.downstream_component_id
		where r.upstream_component_id = $1::uuid and r.upstream_instance = $2 and r.ended_at is null
		order by r.downstream_component_id, e.name`, switchID, port, PortLinkKey, probekeys.EndpointReachable, now.Add(-portLagBudget))
	if err != nil {
		return false, fmt.Errorf("storage: rule %s: what is connected on port %s: %w", r.Name, port, err)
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
		return false, fmt.Errorf("storage: rule %s: what is connected on port %s: %w", r.Name, port, err)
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
// never held. An out-of-band endpoint (a BMC) is not taken down by a reboot, so
// the recorded hold leaves it alone unless the component lost its power. One statement reads the gate and the hold.
func endpointHeld(ctx context.Context, q querier, r EventRule, e endpointRef, now time.Time) (bool, error) {
	var gate string
	var recorded bool
	if err := q.QueryRow(ctx, endpointHoldSQL, e.componentID, e.instance, now).Scan(&gate, &recorded); err != nil {
		return false, fmt.Errorf("storage: rule %s: what holds %s: %w", r.Name, e.instance, err)
	}
	if _, refused, _ := rejection.ParseSet(gate); refused {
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
// the gate it last published, and whether a live command_hold covers it.
var endpointHoldSQL = `select coalesce((select value #>> '{}' from property
		where owner_kind = 'component' and component_id = $1::uuid and instance = $2 and provenance = 'observed'
		  and property_type_id = (select id from property_type where namespace = 'builtin' and name = 'endpoint-rejection')
		order by ts desc, id desc limit 1), ''),
	exists (select 1 from command_hold h join command c on c.id = h.command_id join command_type ct on ct.id = c.command_type_id
		where h.component_id = $1::uuid and h.ended_at is null and h.downstream_instance is null and ` + holdRunningSQL("$3::timestamptz") + `
		  and (h.power_lost or not exists (select 1 from endpoint e where e.component = h.component_id and e.name = $2 and e.out_of_band))
		  and not ` + backUpSinceSQL("h.component_id", "$2") + `)`
