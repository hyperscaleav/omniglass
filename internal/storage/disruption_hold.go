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
// instance is held back at now: r reads endpoint-reachable, the endpoint the
// instance names publishes a gate holding a planned disruption
// (plannedDisruption), and now is inside that command's hold, its last
// delivery plus its type's hold_seconds by the server's clock. It reads; it
// takes no lock.
func heldByPlannedDisruption(ctx context.Context, q querier, r EventRule, componentID, instance string, now time.Time) (bool, error) {
	if r.SampleKey != probekeys.EndpointReachable || instance == "" {
		return false, nil
	}
	gates, err := latestRejections(ctx, q, []endpointRef{{componentID, instance}})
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
