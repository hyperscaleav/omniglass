package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection/probekeys"
	"github.com/hyperscaleav/omniglass/internal/collection/rejection"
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
// the instance names publishes a gate holding a planned disruption
// (plannedDisruption), or r reads a switch port's link and every dependent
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
	}
	return false, nil
}

// portHeld reports whether a fire on a switch's port is held back (#2895): a
// planned disruption that darkens a device darkens the port it is plugged
// into, so the port is held while every dependent declared on it has an
// endpoint inside a planned disruption's hold, or reads up on every endpoint
// (back from it, the switch's next walk not yet read). A port with no
// dependent, or one whose dependent is down unplanned, is not held.
func portHeld(ctx context.Context, q querier, r EventRule, switchID, port string, now time.Time) (bool, error) {
	rows, err := q.Query(ctx, `select e.component::text, e.name from endpoint e
		join component_dependency d on d.component_id = e.component
		where d.upstream_id = $1::uuid and d.kind = 'path' and d.port = $2
		order by e.component, e.name`, switchID, port)
	if err != nil {
		return false, fmt.Errorf("storage: rule %s: the dependents on port %s: %w", r.Name, port, err)
	}
	refs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (endpointRef, error) {
		var e endpointRef
		return e, row.Scan(&e.componentID, &e.instance)
	})
	if err != nil {
		return false, fmt.Errorf("storage: rule %s: the dependents on port %s: %w", r.Name, port, err)
	}
	held := map[string]bool{}
	up := map[string]bool{}
	for _, e := range refs {
		if _, seen := up[e.componentID]; !seen {
			up[e.componentID] = true
		}
		if !held[e.componentID] {
			h, err := endpointHeld(ctx, q, r, e, now)
			if err != nil {
				return false, err
			}
			held[e.componentID] = h
		}
		var v *string
		if err := q.QueryRow(ctx, `select (select value #>> '{}' from property
			where component_id = $1::uuid and instance = $2
			  and property_type_id = (select id from property_type_in_effect() property_type where name = $3)
			order by id desc limit 1)`, e.componentID, e.instance, probekeys.EndpointReachable).Scan(&v); err != nil {
			return false, fmt.Errorf("storage: rule %s: the reachability of %s: %w", r.Name, e.instance, err)
		}
		if v == nil || *v != "up" {
			up[e.componentID] = false
		}
	}
	// A dependent back up whose port still reads down is the switch's stale
	// reading (its walk lags the device's own): it explains the port too.
	for c := range held {
		held[c] = held[c] || up[c]
	}
	if len(held) == 0 {
		return false, nil
	}
	for _, h := range held {
		if !h {
			return false, nil
		}
	}
	return true, nil
}

// endpointHeld reports whether the endpoint publishes a gate holding a planned
// disruption whose hold is still running at now.
func endpointHeld(ctx context.Context, q querier, r EventRule, e endpointRef, now time.Time) (bool, error) {
	gates, err := latestRejections(ctx, q, []endpointRef{e})
	if err != nil {
		return false, err
	}
	command, ok := plannedDisruption(gates[0])
	if !ok {
		return false, nil
	}
	var until time.Time
	err = q.QueryRow(ctx, `select c.dispatched_at + make_interval(secs => ct.hold_seconds)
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
