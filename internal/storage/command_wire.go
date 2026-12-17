package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/key"
	"github.com/hyperscaleav/omniglass/internal/metrictime"
	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
	"github.com/jackc/pgx/v5"
)

// The command wire's storage side (#815): resolving an outpost's pending command
// queue (the commands whose owning component has a driver-attached endpoint
// placed on that outpost, with a binding for the command's type), and recording
// the execution report. Delivery is at-least-once: a dispatched command whose
// execution report never lands is redelivered after redeliverAfter, and
// execution idempotence lives at the outpost (per command id) and in the
// once-only executed_at stamp here.

const (
	// redeliverAfter is how long a dispatched command waits for its execution
	// report before the next pull redelivers it.
	redeliverAfter = "30 seconds"
	// deliveryTTL bounds how long an unexecuted command stays deliverable at
	// all, as SQL interval text (CommandDeliveryWindow is the same span): past
	// it, a command no outpost picked up is abandoned to its settlement arc (a
	// settleable one is judged by the settle-check when its window passes; a
	// fire-and-forget one, which only its execution report decides, is timed
	// out by the sweep, #1630).
	deliveryTTL = "10 minutes"
)

// CommandDeliveryWindow is deliveryTTL as a duration: how long a command stays
// deliverable, and so how long a fire-and-forget command waits on its
// execution report before it reads timed out (#1630).
const CommandDeliveryWindow = 10 * time.Minute

// commandOpensIntendedSQL is true of a command (aliased c) that opened an
// intended row, the value its observation settles against; one that opened
// none is fire-and-forget, decided by its execution report (#1630).
const commandOpensIntendedSQL = `(exists (select 1 from property pr where pr.command_id = c.id and pr.provenance = 'intended')
			or exists (select 1 from metric_declared md where md.command_id = c.id))`

// CommandDelivery is one command resolved for an outpost's queue: the rendered
// request (templates resolved against the command's intended value and
// params), the endpoint target it actuates over, and the transport.
type CommandDelivery struct {
	ID          int64
	CommandType string
	Transport   string
	Target      string
	Line        string
	// EndpointID is the endpoint the command dispatches to (an outpost holding a
	// session there actuates over it, #817); Reply is the binding's declared
	// reply shape.
	EndpointID string
	Reply      *driver.Reply
	// SessionOnly: the command rides the endpoint's held session or fails
	// (#1049), since its driver declares a session or its transport has no
	// stateless line.
	SessionOnly bool
	// Retries is how many times a udp command is re-sent when no answer
	// comes (#1037): what its binding declares, else none, since a command
	// sent twice may act twice.
	Retries int
	// Request is an http command's rendered request (#902), never carrying
	// a credential: the outpost applies the endpoint's scheme.
	Request *driver.Request
	// Disruptive: the command takes its device down (#1651). The outpost
	// closes the gate of every endpoint in HoldEndpoints before it sends,
	// runs nothing against them for QuietSeconds, then reopens each on its
	// own first up verdict, with HoldSeconds the backstop. Empty for any
	// other command. The hold set follows the relationships (#1648,
	// ResolveHoldSet): the target's in-band endpoints and its host
	// dependents', or for a power command what the named outlet feeds, each
	// placed on this outpost.
	Disruptive    bool
	QuietSeconds  int
	HoldSeconds   int
	HoldEndpoints []string
	// Watch is the command's settle watch (#2891): each task that reads its
	// target on the component's endpoints on this outpost, which the outpost
	// reads every EveryMs for ForMs (the settle window left, issue plus the
	// window less now, on the server's clock) beside its own cadence, so a
	// change as short as a reboot's off is seen. Empty for a command with no
	// target or no window, or whose window has closed.
	Watch []CommandWatch
}

// CommandWatch is one task a settle watch reads.
type CommandWatch struct {
	TaskID  string
	EveryMs int64
	ForMs   int64
}

// commandCandidates is the one resolution of which outpost actuates a command
// (#1626), shared by the pull (PendingOutpostCommands) and the queue's health
// read (CommandQueueHealth), so the depth the health read reports can never
// disagree with what a pull delivers. It is the body of a CTE: every
// unexecuted component command issued after lower, each with the ONE endpoint
// that would carry it. Only an endpoint whose driver spec binds the command's
// type is a candidate (the jsonb_path_exists predicate), so the distinct-on
// never collapses to a non-binding endpoint, and the same endpoint is chosen
// on every read whatever the command's dispatch state. A command no endpoint
// binds is no outpost's and is absent. The unexecuted predicate is
// command_unexecuted_idx's, which keeps the read off the executed history.
//
// components narrows the read to one outpost's own components (#1631): the name
// of a CTE yielding component_id, joined ahead of command so the scan of
// command is searched by component through command_deliverable_idx. Empty
// reads every component's commands (the fleet's health read). The actuating
// endpoint is chosen over all of a command's endpoints either way.
//
// issuedOnly keeps only the commands still issued (#1630), the pull's read: a
// terminal command is never handed to an outpost. The health read takes every
// unexecuted command and reads the status itself, since a command that aged
// out of its window unexecuted is a delivery loss to count whatever status
// its settlement then stamped.
//
// A command sent through a managing component (#3633) is carried by that
// component's endpoints and never by its own component's: carriesSQL picks
// them, so the component's own outpost leaves the row out and the managing
// component's outpost pulls it, found by via_component_id. One whose
// relationship has ended is nobody's, and times out.
func commandCandidates(lower, components string, issuedOnly bool) string {
	from := "command c"
	status := ""
	if issuedOnly {
		status = "\n\t\t  and c.status = 'issued'"
	}
	if components != "" {
		// A lateral subquery with an offset is never flattened into the join,
		// so command is always searched by the component the outpost holds, and
		// not scanned whole and joined, whatever the planner guesses about the
		// size of the held set.
		// A component's own commands and the ones it sends for others are two
		// index searches.
		live := `c0.owner_kind = 'component' and c0.executed_at is null` + strings.ReplaceAll(status, "c.status", "c0.status") + `
			  and c0.ts > ` + lower
		from = components + ` h
		cross join lateral (select c0.* from command c0
			where c0.component_id = h.component_id and c0.relationship_id is null and ` + live + `
			union all
			select c0.* from command c0
			where c0.via_component_id = h.component_id and ` + live + ` offset 0) c`
	}
	// The actuating endpoint is chosen first, on the same tables as before
	// placement existed, so command is still searched by its own indexes. The
	// effective outpost of the chosen endpoint is joined after, once per chosen
	// row, so the placement view never takes part in choosing the plan for
	// the command scan.
	return `
		with k as materialized (
		select distinct on (c.id)
			c.id, c.ts, c.status, c.dispatched_at, c.first_dispatched_at, c.delivery_count, ct.name as command_type, c.params,
			i.id as endpoint_id, i.transport, i.params as endpoint_params, d.spec,
			ct.disruptive, ct.quiet_seconds, ct.hold_seconds, ct.disruptive_when,
			c.component_id::text as target_id, coalesce(ct.power_outlet_param, '') as power_outlet_param,
			coalesce(ct.value_param, '') as value_param, r.id is not null as managed, r.upstream_instance as managed_instance, coalesce(r.type, '') as managed_type,
			coalesce(rk.name, '') as managed_key, coalesce(` + commandTargetSQL + `, '') as target
		from ` + from + `
		join command_type ct on ct.id = c.command_type_id
		` + commandRouteJoins + `
		join endpoint i on i.component = ` + carrierSQL + ` and i.driver_id is not null
		join driver d on d.id = i.driver_id
		where c.owner_kind = 'component'
		  and c.executed_at is null` + status + `
		  and c.ts > ` + lower + `
		  and ` + carriesSQL("d.spec") + `
		order by c.id, i.name)
		select k.*, pl.outpost_id
		from k
		join endpoint_placement_for(array(select endpoint_id from k)) pl on pl.endpoint_id = k.endpoint_id`
}

// commandRouteJoins is the live relationship a command (aliased c) goes
// through, as r, and its record key's name, as rk; both null for the
// component's own command and for one whose relationship has ended. It joins
// the key its type ct sets too (commandTargetSQL).
const commandRouteJoins = `left join ` + routeRelationshipsSQL + ` r on r.id = c.relationship_id and r.type = c.relationship_type and r.ended_at is null
		left join property_type rk on rk.id = r.key_id
		` + commandTargetJoins

// carrierSQL is the component whose endpoints carry a command: its own, or
// the one it is sent through.
const carrierSQL = `(case when c.relationship_id is null then c.component_id else c.via_component_id end)`

// carriesSQL is whether a driver spec (an SQL expression) has what carries
// the command c of type ct: a command of its own for the type, or, for one
// sent through a managing component, that driver's way to send it.
func carriesSQL(spec string) string {
	return `(case when c.relationship_id is null then ` + ownBindingSQL(spec, "ct.name") + `
			else r.id is not null and ` + managesBindingSQL(spec, "r.type", "rk.name", "ct.name", commandTargetSQL) + ` end)`
}

// PendingOutpostCommands resolves and marks dispatched the commands an outpost
// should actuate now: unexecuted, still issued (a terminal command, timed out
// or failed, is never handed to an outpost, #1630), within the delivery TTL, not recently
// dispatched, owned by a component whose driver-attached endpoint is placed
// on this outpost, with the driver's spec binding the command's type. A command
// whose binding cannot render (a template reference the issue did not supply)
// is skipped with its execution error recorded, so it stops being redelivered
// and the fault is visible on the row.
func (p *PG) PendingOutpostCommands(ctx context.Context, outpost string) ([]CommandDelivery, error) {
	// With server collection off the server's own outpost takes no command:
	// it dials nothing (#3513).
	if outpost == ServerToken {
		on, err := p.ServerCollectionEnabled(ctx)
		if err != nil {
			return nil, err
		}
		if !on {
			return nil, nil
		}
	}
	// Read only this outpost's components' commands (#1631): the here CTE is
	// the components with a driver-attached endpoint placed on this outpost, and
	// the candidate fragment searches command by those components, through
	// command_deliverable_idx, so a pull costs the outpost's own backlog, never
	// the fleet's.
	//
	// The pull reads only commands still issued (#1630): a terminal one, timed
	// out or failed, is never handed to an outpost. command_deliverable_idx
	// carries the same status term, so it holds only the rows a pull can
	// deliver, never the unexecuted terminal commands ever issued.
	//
	// The candidate fragment still picks ONE actuating endpoint per command
	// over ALL of its component's endpoints, not only this outpost's, so a
	// command is delivered to exactly one outpost (never once per outpost), which
	// is what makes the render-fault terminal stamp below correct: there is no
	// other endpoint that would have rendered it differently. The outpost filter
	// and the redelivery wait apply to that chosen endpoint, outside the
	// fragment, so the health read resolves the same endpoint for every
	// command whether it is due now or not.
	rows, err := p.pool.Query(ctx, `
		with here as materialized (
			select distinct e.component as component_id
			from endpoint e
			`+placementForSQL("e", "pl", candidateEndpointsSQL("$1"))+`
			where `+collectedBySQL("pl.outpost_id", "e.transport", "$1")+`
			  and e.driver_id is not null
			  and e.component is not null
		),
		candidate as (`+commandCandidates("now() - interval '"+deliveryTTL+"'", "here", true)+`)
		select k.id, k.command_type, k.params, k.endpoint_id, k.transport, k.endpoint_params, k.spec,
			(select pr.value from property pr where pr.command_id = k.id and pr.provenance = 'intended' order by pr.id desc limit 1),
			(select m.value from metric_declared m where m.command_id = k.id order by m.id desc limit 1),
			k.disruptive, k.quiet_seconds, k.hold_seconds, k.target_id, coalesce(k.outpost_id::text, ''), k.power_outlet_param, k.disruptive_when,
			k.managed, coalesce(k.managed_instance, ''), k.managed_key, k.target, k.value_param, k.managed_type
		from candidate k
		where `+collectedBySQL("k.outpost_id", "k.transport", "$1")+`
		  and (k.dispatched_at is null or k.dispatched_at < now() - interval '`+redeliverAfter+`')`, outpost)
	if err != nil {
		return nil, fmt.Errorf("storage: pending commands for %q: %w", outpost, err)
	}
	defer rows.Close()

	type pendingRow struct {
		id             int64
		commandType    string
		params         []byte
		endpointID     string
		transport      string
		endpointParams []byte
		spec           []byte
		intendedProp   []byte
		intendedMetric *float64
		disruptive     bool
		quiet, hold    int
		targetID       string
		outpostID      string
		outletParam    string
		when           []byte
		// managed is a command sent for another component, on the record or
		// port managedInstance.
		managed                                                      bool
		managedInstance, managedKey, target, valueParam, managedType string
	}
	var pending []pendingRow
	for rows.Next() {
		var r pendingRow
		if err := rows.Scan(&r.id, &r.commandType, &r.params, &r.endpointID, &r.transport, &r.endpointParams, &r.spec, &r.intendedProp, &r.intendedMetric,
			&r.disruptive, &r.quiet, &r.hold, &r.targetID, &r.outpostID, &r.outletParam, &r.when,
			&r.managed, &r.managedInstance, &r.managedKey, &r.target, &r.valueParam, &r.managedType); err != nil {
			return nil, fmt.Errorf("storage: scan pending command: %w", err)
		}
		pending = append(pending, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: pending commands for %q: %w", outpost, err)
	}

	var out []CommandDelivery
	var delivered []dispatch
	var asks []holdAsk
	ids := make([]int64, len(pending))
	for i, r := range pending {
		ids[i] = r.id
	}
	watches, err := p.settleWatches(ctx, ids, outpost)
	if err != nil {
		return nil, err
	}
	// How each managed command is sent is its carrying driver's to say; the
	// commands it sends are read together, for the param each takes its value in.
	specs := make([]*driver.Spec, len(pending))
	var sent []string
	for i, r := range pending {
		sp, err := driver.Parse(r.spec)
		if err != nil {
			continue // a stored spec is validated at write; skip corruption
		}
		specs[i] = sp
		if how, _ := sp.Routed(r.managedType, r.managedKey, r.commandType, r.target); r.managed && how != nil {
			sent = append(sent, how.Command)
		}
	}
	sentValueParams, err := p.commandValueParams(ctx, sent)
	if err != nil {
		return nil, err
	}
	for i, r := range pending {
		sp := specs[i]
		if sp == nil {
			continue
		}
		params := json.RawMessage(r.params)
		binding := ownBinding(sp, r.commandType)
		if r.managed {
			var how *driver.ManagedCommand
			if how, binding = sp.Routed(r.managedType, r.managedKey, r.commandType, r.target); binding != nil {
				if params, err = managedParams(*how, r.managedInstance, params, r.valueParam, sentValueParams[how.Command].valueParam, intendedJSON(r.intendedProp, r.intendedMetric), sentValueParams[how.Command].schema); err != nil {
					return nil, err
				}
			}
		}
		if binding == nil {
			continue // the jsonb predicate already ensured this, defensively kept
		}
		req, err := driver.RenderCommand(*binding, intendedString(r.intendedProp, r.intendedMetric), intendedJSON(r.intendedProp, r.intendedMetric), paramsMap(params))
		if err != nil {
			// An unrenderable binding is terminal, not retryable, and there is
			// exactly one delivery endpoint per command, so recording the fault
			// on the row (which stops redelivery and shows the operator the
			// cause) cannot strand a delivery another endpoint would have made.
			if uerr := p.recordRenderFault(ctx, r.id, r.endpointID, err); uerr != nil {
				return nil, uerr
			}
			continue
		}
		// A reboot of the component itself, not one of its outlets or ports, on
		// a driver that says it drops what the component feeds (a PoE switch).
		dropsFeeds := !r.managed && r.outletParam == "" && sp.RebootDropsPower()
		d := CommandDelivery{
			ID:          r.id,
			CommandType: binding.CommandType,
			Transport:   r.transport,
			Target:      targetOf(r.endpointParams),
			Line:        req.Line,
			EndpointID:  r.endpointID,
			Reply:       req.Reply,
			SessionOnly: r.transport != "udp" && (sp.Session != nil || r.transport != "tcp"),
			Retries:     req.RetriesOr(driver.DefaultCommandRetries),
		}
		// A disruptive type with a hold condition holds only for the issues
		// whose param meets it (#2891); one with none holds on every issue.
		if r.disruptive && disruptsWith(r.when, r.params) {
			d.Disruptive, d.QuietSeconds, d.HoldSeconds = true, r.quiet, r.hold
			asks = append(asks, holdAsk{at: len(out), HoldInput: HoldInput{Target: r.targetID, Outpost: r.outpostID, Power: r.outletParam != "",
				Outlet: OutletParam(r.params, r.outletParam),
				// A command through a power relationship cut the target's power.
				Lost: r.managed && r.managedType == relationship.TypePower,
				// A reboot of a PoE switch takes the power of what it feeds.
				Drops: dropsFeeds}})
		}
		if driver.IsHTTP(r.transport) {
			// An http command is its own request (#902): no session to ride,
			// no line, the rendered request whole.
			d.Line, d.SessionOnly, d.Retries, d.Request = "", false, 0, &req
		}
		if driver.IsWebSocket(r.transport) {
			// A websocket command is a frame over the held session (#1034):
			// its line, or its JSON body rendered injection-safe; the outpost
			// mints the correlation into it at execute.
			frame, err := req.Frame()
			if err != nil {
				if uerr := p.recordRenderFault(ctx, r.id, r.endpointID, err); uerr != nil {
					return nil, uerr
				}
				continue
			}
			d.Line = frame
		}
		d.Watch = watches[r.id]
		out = append(out, d)
		// A command sent for another component is held by the server's own
		// record too, since that component is often read by another outpost.
		delivered = append(delivered, dispatch{id: r.id, endpointID: r.endpointID, holds: (r.managed || dropsFeeds) && d.Disruptive, power: r.managed && r.managedType == relationship.TypePower})
	}
	if err := p.holdSets(ctx, asks); err != nil {
		return nil, err
	}
	for _, a := range asks {
		out[a.at].HoldEndpoints = ResolveHoldSet(a.HoldInput)
	}
	claimed, err := p.markDispatched(ctx, delivered)
	if err != nil {
		return nil, err
	}
	// A command another pull claimed between this one's read and its mark is
	// that pull's to deliver, not this one's (#3266).
	kept := out[:0]
	for _, d := range out {
		if claimed[d.ID] {
			kept = append(kept, d)
		}
	}
	return kept, nil
}

// commandValueParams is the param each of these command types takes its
// intended value in, by name; a type with none is absent.
func (p *PG) commandValueParams(ctx context.Context, names []string) (map[string]sentType, error) {
	out := map[string]sentType{}
	if len(names) == 0 {
		return out, nil
	}
	rows, err := p.pool.Query(ctx, `select name, coalesce(value_param, ''), params_schema from command_type_in_effect() command_type where name = any($1::text[])`, names)
	if err != nil {
		return nil, fmt.Errorf("storage: value params of %v: %w", names, err)
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		var t sentType
		if err := rows.Scan(&name, &t.valueParam, &t.schema); err != nil {
			return nil, err
		}
		out[name] = t
	}
	return out, rows.Err()
}

// sentType is what a delivery needs of the command a driver sends for another:
// the param it reads its value in, and its params' schema.
type sentType struct {
	valueParam string
	schema     json.RawMessage
}

// ownBinding is the spec's own binding for a command type, or nil.
func ownBinding(sp *driver.Spec, commandType string) *driver.CommandBinding {
	for i := range sp.Commands {
		if sp.Commands[i].CommandType == commandType {
			return &sp.Commands[i]
		}
	}
	return nil
}

// dispatch is one command a pull delivers, the endpoint it rides, and whether
// its delivery writes a command_hold on the component it takes down.
type dispatch struct {
	id         int64
	endpointID string
	holds      bool
	// power is a command sent through a power relationship: it is checked,
	// as it is claimed, against what else its outlet or port feeds.
	power bool
}

// markDispatched stamps one pull's deliveries (#1626, #1631): dispatched_at
// is when an outpost last took a command, first_dispatched_at when one first
// did, and delivery_count how many times it has been taken. One statement
// stamps the whole pull, so the stamp's round trips do not grow with the
// commands it delivers. Each first take writes the command's dispatch
// latency (first_dispatched_at - ts) on the taking outpost's platform
// component, in the same transaction as the stamp it derives from: one
// sample per command, never one per pull, because the delivery loss counts
// them. A redelivery writes no sample.
//
// The stamp is also the claim (#3266): it takes each row FOR UPDATE SKIP
// LOCKED and re-checks the pull's own due rule on the locked row, so of two
// pulls for one outpost at once (a retry landing on a second replica) the
// second finds the first's rows locked or already stamped and claims none of
// them. It returns the ids this call claimed; the caller delivers only those.
func (p *PG) markDispatched(ctx context.Context, delivered []dispatch) (map[int64]bool, error) {
	claimed := map[int64]bool{}
	if len(delivered) == 0 {
		return claimed, nil
	}
	ids := make([]int64, len(delivered))
	endpoints := make([]string, len(delivered))
	holds := map[int64]bool{}
	var powerIDs []int64
	for i, d := range delivered {
		ids[i], endpoints[i] = d.id, d.endpointID
		if d.holds {
			holds[d.id] = true
		}
		if d.power {
			powerIDs = append(powerIDs, d.id)
		}
	}
	err := p.sampleWrite(ctx, "mark commands dispatched", func(ctx context.Context, tx pgx.Tx) error {
		clear(claimed) // the write may run again
		// A power cycle that went through an outlet or port that now feeds
		// something else is not sent: it is failed here, in the claim's own
		// transaction, with the reason on the command.
		if stopped, err := failSharedFeeds(ctx, tx, powerIDs); err != nil {
			return err
		} else if len(stopped) > 0 {
			ids, endpoints = keepNotStopped(delivered, stopped)
		}
		rows, err := tx.Query(ctx, `
			update command c set dispatched_at = now(), first_dispatched_at = coalesce(c.first_dispatched_at, now()),
				delivery_count = c.delivery_count + 1, dispatched_endpoint_id = u.endpoint_id
			from unnest($1::bigint[], $2::uuid[]) as u(id, endpoint_id)
			where c.id = u.id
			  and c.id in (
				select k.id from command k
				where k.id = any($1) and k.status = 'issued' and k.executed_at is null
				  and (k.dispatched_at is null or k.dispatched_at < now() - interval '`+redeliverAfter+`')
				order by k.id
				for update skip locked)
			returning c.id, c.delivery_count, extract(epoch from c.first_dispatched_at - c.ts) * 1000, c.first_dispatched_at,
				(select coalesce(n.platform_component_id::text, case when `+serverCollectsSQL("pl.outpost_id", "i.transport")+` then nullif($3, '') end)
					from endpoint i join endpoint_placement_for(array[u.endpoint_id]) pl on pl.endpoint_id = i.id
					left join outpost n on n.user_id = pl.outpost_id where i.id = u.endpoint_id)`,
			ids, endpoints, p.serverComponentID())
		if err != nil {
			return fmt.Errorf("storage: mark %d commands dispatched: %w", len(ids), err)
		}
		type firstTake struct {
			id        int64
			latencyMS float64
			at        time.Time
			platform  string
		}
		var firsts []firstTake
		for rows.Next() {
			var (
				f        firstTake
				count    int
				platform *string
			)
			if err := rows.Scan(&f.id, &count, &f.latencyMS, &f.at, &platform); err != nil {
				rows.Close()
				return fmt.Errorf("storage: scan dispatched command: %w", err)
			}
			claimed[f.id] = true
			if count == 1 && platform != nil {
				f.platform = *platform
				firsts = append(firsts, f)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return fmt.Errorf("storage: mark %d commands dispatched: %w", len(ids), err)
		}
		if err := startCommandHolds(ctx, tx, holds, claimed); err != nil {
			return err
		}
		for _, f := range firsts {
			p.recordCommandLatency(ctx, tx, f.id, PlatformMetric{ComponentID: f.platform, Key: writerclass.CommandDispatchLatency,
				Value: f.latencyMS, TS: metrictime.MetricTime(f.at)})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return claimed, nil
}

// sharedFeedReason is why a power cycle was not sent: the outlet or port it
// goes through feeds something else by the time it was claimed.
const sharedFeedReason = "not sent: another component now shares the power this would cut, so it was left alone; command the outlet or port itself, or end the power relationship that is out of date"

// failSharedFeeds fails each of these power cycles that has not been
// delivered and whose outlet or port now feeds a component besides the one it
// is for. A relationship may be added between the issue, which checks, and the
// claim, so this checks again; a command already taken once is left alone (its
// cycle may have run). It returns the ids it failed.
func failSharedFeeds(ctx context.Context, tx pgx.Tx, ids []int64) (map[int64]bool, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := tx.Query(ctx, `select c.id from command c
		where c.id = any($1::bigint[]) and c.relationship_type = 'power' and c.status = 'issued' and c.delivery_count = 0
		  and exists (select 1 from power_relationship o
			where o.upstream_component_id = c.via_component_id and o.upstream_instance = c.target_instance
			  and o.downstream_component_id <> c.target_id and o.ended_at is null)
		order by c.id for update of c`, ids)
	if err != nil {
		return nil, fmt.Errorf("storage: which power cycles share their outlet: %w", err)
	}
	var stopped []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		stopped = append(stopped, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(stopped) == 0 {
		return nil, nil
	}
	now, err := dbNow(ctx, tx)
	if err != nil {
		return nil, err
	}
	out := map[int64]bool{}
	for _, id := range stopped {
		if err := recordOutcome(ctx, tx, id, settlementOutcome{status: "failed", by: SettledByReply, reason: sharedFeedReason}, now); err != nil {
			return nil, fmt.Errorf("storage: fail command %d, whose outlet is shared: %w", id, err)
		}
		out[id] = true
	}
	return out, nil
}

// keepNotStopped is the ids and endpoints of the deliveries not in stopped.
func keepNotStopped(delivered []dispatch, stopped map[int64]bool) ([]int64, []string) {
	var ids []int64
	var endpoints []string
	for _, d := range delivered {
		if !stopped[d.id] {
			ids, endpoints = append(ids, d.id), append(endpoints, d.endpointID)
		}
	}
	return ids, endpoints
}

// recordCommandLatency writes one per-command latency sample under a
// savepoint of the stamp's transaction: a sample that cannot land (the
// platform component gone, a refusal) is logged and costs only itself, never
// the delivery or the execution stamp it measures.
func (p *PG) recordCommandLatency(ctx context.Context, tx pgx.Tx, id int64, m PlatformMetric) {
	sp, err := tx.Begin(ctx)
	if err == nil {
		err = p.writeMetricSamples(ctx, sp, gatewayWriter(writerclass.Process), []MetricSampleWrite{{OwnerKind: "component",
			OwnerID: m.ComponentID, Key: m.Key, Value: m.Value, TS: m.TS}})
		if err == nil {
			err = sp.Commit(ctx)
		} else {
			_ = sp.Rollback(ctx)
		}
	}
	if err != nil {
		slog.Warn("command latency sample not recorded", "facility", "command", "command", id, "key", m.Key, "error", err.Error())
	}
}

// RecordCommandExecution stamps an outpost's execution report, once: a redelivered
// report is a no-op, and only the outpost the command's DISPATCHED endpoint is
// placed on may stamp it. Confining on the dispatched endpoint (not merely on
// any endpoint of the command's component) is what keeps a second outpost that
// happens to hold an unrelated endpoint on the same component from stamping a
// command it never received. An update that matches no row (a report for a
// command dispatched to a different outpost, or already stamped) is ErrCommandNotDispatchedHere,
// which the bus logs rather than silently dropping.
//
// The reply and the execution error are stored as evidence (#1155), masked of
// the dispatched endpoint's credentials and of anything the text labels a
// credential, then made storable and capped: a component that echoes its
// login never has it stored or served. When the endpoint's secrets cannot be
// read the masking fails closed and both are withheld (endpointMask). The
// judgment below reads the reply whole, as the outpost sent it.
//
// A fire-and-forget command (one that opened no intended row) is decided by
// the report itself (#1630): settled when the outpost carried it out, failed
// with the masked execution error when it did not.
//
// When the binding settles from the response (ADR-0141), the reply decides
// the command in the same transaction: a value it carries is recorded as an
// observation of the target on the dispatched endpoint and settles or fails
// the command against its intent; a confirmation settles it; a reply that
// fails the binding's reading, or an execution error, fails it at once.
func (p *PG) RecordCommandExecution(ctx context.Context, outpost string, commandID int64, execErr, reply string) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin record execution: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var (
		ownerKind, arc, instance, commandType, endpointID string
		latencyMS                                         *float64
		executedAt                                        time.Time
		platform                                          *string
	)
	// The confining stamp first: a report the outpost had no standing to make
	// is refused before anything about the endpoint (its secrets included)
	// is read, and the mask below is the endpoint this stamp names, never a
	// guess read before it.
	err = tx.QueryRow(ctx, `
		update command c set executed_at = now()
		where c.id = $1
		  and c.executed_at is null
		  and c.dispatched_endpoint_id is not null
		  and exists (
			select 1 from endpoint i
			join endpoint_placement_for(array[c.dispatched_endpoint_id]) pl on pl.endpoint_id = i.id
			where i.id = c.dispatched_endpoint_id
			  and `+collectedBySQL("pl.outpost_id", "i.transport", "$2")+`)
		returning `+seriesKindSQL+`, coalesce(`+seriesOwnerSQL("component_id")+`, c.system_id, c.location_id, c.outpost_id)::text,
			`+seriesInstanceSQL+`, (select name from command_type where id = c.command_type_id), c.dispatched_endpoint_id::text,
			extract(epoch from c.executed_at - c.first_dispatched_at) * 1000, c.executed_at,
			coalesce((select platform_component_id::text from outpost where name = $2), nullif($3, ''))`,
		commandID, outpost, p.serverComponentIDFor(outpost)).Scan(&ownerKind, &arc, &instance, &commandType, &endpointID, &latencyMS, &executedAt, &platform)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrCommandNotDispatchedHere
	}
	if err != nil {
		return fmt.Errorf("storage: record execution of command %d: %w", commandID, err)
	}
	mask := p.endpointMask(ctx, p.pool, endpointID)
	storedErr := storedText(mask(execErr))
	if _, err := tx.Exec(ctx, `update command set exec_error = nullif($2, ''), reply = nullif($3, '') where id = $1`,
		commandID, storedErr, storedText(mask(reply))); err != nil {
		return fmt.Errorf("storage: record the report of command %d: %w", commandID, err)
	}
	// Settling is judged under a savepoint: whatever goes wrong reading the
	// reply fails the command, never the execution stamp, so an actuated
	// command is not redelivered.
	sp, err := tx.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: savepoint for command %d settlement: %w", commandID, err)
	}
	serr := func() error {
		ff, err := fireAndForget(ctx, sp, commandID)
		if err != nil {
			return err
		}
		var o *settlementOutcome
		if ff {
			// Nothing was told to a series, so no observation can decide it:
			// the report itself is the outcome (#1630).
			r := reportOutcome(storedErr)
			o = &r
		} else if o, err = p.settleFromResponse(ctx, sp, commandID, ownerKind, arc, instance, commandType, endpointID, storedErr, reply); err != nil || o == nil {
			return err
		}
		o.reason = mask(o.reason)
		now, err := dbNow(ctx, sp)
		if err != nil {
			return err
		}
		return recordOutcome(ctx, sp, commandID, *o, now)
	}()
	if serr != nil {
		_ = sp.Rollback(ctx)
		slog.Warn("command reply could not settle it", "facility", "command", "command", commandID, "error", serr.Error())
		// The fallback records the failure plainly, with no lifecycle event:
		// what failed may be the very write that event needs.
		if _, err := tx.Exec(ctx, `update command set status = 'failed', settled_at = now(), settled_by = $2,
				reason = 'the reply could not be judged' where id = $1 and status = 'issued'`, commandID, SettledByReply); err != nil {
			return fmt.Errorf("storage: record command %d settlement: %w", commandID, err)
		}
	} else if err := sp.Commit(ctx); err != nil {
		return fmt.Errorf("storage: release savepoint for command %d: %w", commandID, err)
	}
	// The execution latency (#1626), first dispatch to report, on the
	// reporting outpost's platform component, in the stamp's transaction. A
	// command dispatched before its first delivery was kept has none.
	if latencyMS != nil && platform != nil {
		p.recordCommandLatency(ctx, tx, commandID, PlatformMetric{ComponentID: *platform, Key: writerclass.CommandExecutionLatency,
			Value: *latencyMS, TS: executedAt})
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit record execution: %w", err)
	}
	return nil
}

// fireAndForget reports a command that opened no intended row: nothing it
// was told can be observed, so its execution report decides it (#1630).
func fireAndForget(ctx context.Context, q querier, commandID int64) (bool, error) {
	var opens bool
	if err := q.QueryRow(ctx, `select `+commandOpensIntendedSQL+` from command c where c.id = $1`, commandID).Scan(&opens); err != nil {
		return false, fmt.Errorf("storage: intended row of command %d: %w", commandID, err)
	}
	return !opens, nil
}

// reportOutcome is a fire-and-forget command's outcome read off its execution
// report (#1630): carried out cleanly it settles, and an execution error
// (already masked) fails it with that error as the reason. Either way the
// reply decided it.
func reportOutcome(execErr string) settlementOutcome {
	if execErr != "" {
		return settlementOutcome{status: "failed", by: SettledByReply, reason: "the execution failed: " + execErr}
	}
	return settlementOutcome{status: "settled", by: SettledByReply, reason: "the outpost carried it out"}
}

// recordRenderFault stamps a command whose binding cannot render as executed
// with the render error, on the endpoint it would have gone out on, so it
// stops being redelivered and the fault is visible on the row. A
// fire-and-forget command, which only its report could decide, is failed at
// once with its lifecycle event (#1630); a settleable one is left to its
// settle-check, whose observation still decides it.
func (p *PG) recordRenderFault(ctx context.Context, id int64, endpointID string, fault error) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin render fault for command %d: %w", id, err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tag, err := tx.Exec(ctx, `update command set executed_at = now(), exec_error = $2, dispatched_endpoint_id = $3 where id = $1 and executed_at is null`,
		id, fault.Error(), endpointID)
	if err != nil {
		return fmt.Errorf("storage: record render fault for command %d: %w", id, err)
	}
	if tag.RowsAffected() == 1 {
		ff, err := fireAndForget(ctx, tx, id)
		if err != nil {
			return err
		}
		if ff {
			now, err := dbNow(ctx, tx)
			if err != nil {
				return err
			}
			if err := recordOutcome(ctx, tx, id, reportOutcome(storedText(fault.Error())), now); err != nil {
				return fmt.Errorf("storage: fail command %d on its render fault: %w", id, err)
			}
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit render fault for command %d: %w", id, err)
	}
	return nil
}

// settleFromResponse applies the dispatched endpoint's binding to the reply,
// when that binding settles from the response, and returns the outcome it
// reaches; nil when it decides nothing and the command waits on observation.
// execErr is the stored (masked) execution error, which a failure's reason
// carries.
func (p *PG) settleFromResponse(ctx context.Context, tx pgx.Tx, commandID int64, ownerKind, arc, instance, commandType, endpointID, execErr, reply string) (*settlementOutcome, error) {
	var epName, transport, via, viaName, managedKey, target, relType string
	var managed bool
	var spec []byte
	// A command sent through a managing component reads its reply by that
	// component's own binding, and the value it carries is that component's
	// report about this one (#3633).
	err := tx.QueryRow(ctx, `select e.name, e.transport, d.spec, c.relationship_id is not null, coalesce(c.via_component_id::text, ''), coalesce(v.name, ''),
			coalesce(rk.name, ''), coalesce(`+commandTargetSQL+`, ''), coalesce(c.relationship_type, '')
		from command c join command_type ct on ct.id = c.command_type_id
		join endpoint e on e.id = $1 join driver d on d.id = e.driver_id
		left join component v on v.id = c.via_component_id
		left join `+routeRelationshipsSQL+` r on r.id = c.relationship_id and r.type = c.relationship_type
		left join property_type rk on rk.id = r.key_id
		`+commandTargetJoins+`
		where c.id = $2`,
		endpointID, commandID).Scan(&epName, &transport, &spec, &managed, &via, &viaName, &managedKey, &target, &relType)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("storage: dispatched endpoint of command %d: %w", commandID, err)
	}
	sp, err := driver.Parse(spec)
	if err != nil {
		return nil, nil // a stored spec is validated at write; nothing to read it by
	}
	binding := ownBinding(sp, commandType)
	if managed {
		_, binding = sp.Routed(relType, managedKey, commandType, target)
	}
	if binding == nil || binding.Settle == nil || binding.Settle.From != driver.SettleFromResponse {
		return nil, nil
	}
	failed := func(reason string) (*settlementOutcome, error) {
		return &settlementOutcome{status: "failed", by: SettledByReply, reason: reason}, nil
	}
	if execErr != "" {
		return failed("the execution failed: " + execErr)
	}
	// A reply that is not readable text says nothing a binding can read.
	if !utf8.ValidString(reply) || strings.ContainsRune(reply, 0) {
		return failed("the reply is not readable text")
	}
	verdict := binding.JudgeReply(reply)
	if !verdict.Succeeded {
		if binding.Settle.Extract != nil {
			return failed("the reply did not carry a value the binding reads")
		}
		return failed("the reply did not confirm it")
	}
	if !verdict.HasValue {
		return &settlementOutcome{status: "settled", by: SettledByReply, reason: "the reply confirmed it"}, nil
	}
	ct, err := scanCommandType(tx.QueryRow(ctx, `select `+commandTypeCols+` from `+refRows("command_type", commandType)+` command_type where `+catalogRefCol(commandType)+` = $1`, commandType))
	if err != nil {
		return nil, fmt.Errorf("storage: command type %s: %w", commandType, err)
	}
	// An un-instanced command's reply is the endpoint's observation of the
	// component's own value: the empty instance, the endpoint its source
	// (ADR-2877, #2885), the series commandSeriesSQL names `@<endpoint>`.
	series, at, observer := instance, instance, transport
	if series == "" {
		series, observer = "@"+epName, epName
	}
	if managed {
		observer = viaName + "/" + epName
		if instance == "" {
			series = "@" + observer
		}
	}
	// The reply is an observation of a property target, recorded where the
	// driver's polls of it land: held to the property's validation like any
	// telemetry (a value outside it fails the command and records nothing),
	// written only as a transition, and not at all when the target was
	// observed after the command was first delivered (#1606): a late reply is
	// evidence for the command, never a newer state of the device.
	if ct.TargetPropertyType != "" {
		var dataType string
		var validation []byte
		if err := tx.QueryRow(ctx, `select data_type, validation from property_type_in_effect() property_type where name = $1`, ct.TargetPropertyType).Scan(&dataType, &validation); err != nil {
			return nil, fmt.Errorf("storage: property type %s: %w", ct.TargetPropertyType, err)
		}
		if err := key.ValidateValue(dataType, replyJSON(dataType, verdict.Value), validation); err != nil {
			return failed(fmt.Sprintf("the reply carried %s, which %s does not accept", verdict.Value, ct.TargetPropertyType))
		}
		latest, err := p.latestTargetValue(ctx, tx, ct, ownerKind, arc, series, "observed")
		if err != nil {
			return nil, err
		}
		newer, err := observedSinceDispatch(ctx, tx, commandID, latest)
		if err != nil {
			return nil, err
		}
		if !newer && (latest == nil || !replyMatchesIntent(latest.Value, verdict.Value)) {
			now, err := dbNow(ctx, tx)
			if err != nil {
				return nil, err
			}
			if err := writeReplyObservation(ctx, tx, ownerKind, arc, ct.TargetPropertyType, at, verdict.Value, observer, via, now); err != nil {
				return nil, fmt.Errorf("storage: record command %d reply as an observation: %w", commandID, err)
			}
			// Evaluated like any sample of the key (#3207): the reconcile's
			// watermark cannot be relied on, a property id not being in
			// commit order.
			if ownerKind == "component" {
				if err := p.noteSampledDue(ctx, tx, []string{arc}, []string{ct.TargetPropertyType}, nil); err != nil {
					return nil, err
				}
			}
		}
	}
	intended, err := p.commandIntendedValue(ctx, tx, ct, commandID)
	if err != nil {
		return nil, err
	}
	if intended != nil && !replyMatchesIntent(intended.Value, verdict.Value) {
		return failed(fmt.Sprintf("the reply carried %s, not the intended %s", verdict.Value, valueText(intended.Value)))
	}
	return &settlementOutcome{status: "settled", by: SettledByReply, reason: fmt.Sprintf("the reply carried %s, the intended value", verdict.Value)}, nil
}

// observedSinceDispatch reports whether the target's latest observation was
// taken after the command's first delivery to a node, the earliest moment an
// exchange that could have produced the reply began (#1606). A redelivery
// advances dispatched_at, but the report of an earlier delivery's exchange is
// still accepted, so the last take would miss a push made between the two. A
// reply read after the first delivery is older than such an observation
// however late it reaches the server, so it must not be written over it. The observation's time is the one it carries (a node's sample time
// for a poll, the database's for a push); a node clock ahead of the database's
// only withholds a reply observation the next poll restores (ADR-0141's "late,
// never wrong"), and one behind it leaves today's behavior.
func observedSinceDispatch(ctx context.Context, q querier, commandID int64, latest *CurrentValue) (bool, error) {
	if latest == nil {
		return false, nil
	}
	var dispatched *time.Time
	if err := q.QueryRow(ctx, `select first_dispatched_at from command where id = $1`, commandID).Scan(&dispatched); err != nil {
		return false, fmt.Errorf("storage: first delivery time of command %d: %w", commandID, err)
	}
	return dispatched != nil && latest.TS.After(*dispatched), nil
}

// writeReplyObservation records a command's reply, read through its driver
// binding, as an observation of the command's property target. It is held to
// the target's writer class like every observation (ADR-0161): a command's
// reply never writes a key a command may not, whatever its type was stored
// targeting. via is the component a managed command's reply came through,
// empty for the component's own reply.
func writeReplyObservation(ctx context.Context, tx pgx.Tx, ownerKind, arc, key, instance, value, source, via string, ts time.Time) error {
	if err := admitWrites(ctx, tx, writeProperty, gatewayWriter(writerclass.CommandReply), []keyedWrite{{key: key, instance: instance}}); err != nil {
		return err
	}
	col, err := ownerColumn(ownerKind)
	if err != nil {
		return err
	}
	sql := fmt.Sprintf(`insert into property (ts, owner_kind, %s, property_type_id, instance, value, provenance, source, observed_by_id)
		values ($1, $2, $3, (select id from property_type_in_effect() property_type where name = $4), $5, to_jsonb($6::text), 'observed', $7, nullif($8, '')::uuid)`, col)
	_, err = tx.Exec(ctx, sql, ts, ownerKind, arc, key, instance, value, source, via)
	return err
}

// replyJSON renders an extracted reply value as the JSON its property's data
// type expects, for validation.
func replyJSON(dataType, value string) json.RawMessage {
	switch dataType {
	case "int", "float":
		if _, err := strconv.ParseFloat(value, 64); err == nil {
			return json.RawMessage(value)
		}
	case "bool":
		if value == "true" || value == "false" {
			return json.RawMessage(value)
		}
	}
	b, _ := json.Marshal(value)
	return b
}

// replyMatchesIntent compares a reply's extracted text to an intended value:
// a JSON string by its text, anything else (a number) by its JSON form.
func replyMatchesIntent(intended json.RawMessage, value string) bool {
	var s string
	if json.Unmarshal(intended, &s) == nil {
		return s == value
	}
	if f, err := strconv.ParseFloat(value, 64); err == nil {
		var want float64
		if json.Unmarshal(intended, &want) == nil {
			return f == want
		}
	}
	return bytes.Equal(bytes.TrimSpace(intended), []byte(value))
}

// ErrCommandNotDispatchedHere marks an execution report an outpost had no standing
// to make: the command was not dispatched to an endpoint on that outpost, or was
// already stamped. The bus logs it; it is never a silent drop.
var ErrCommandNotDispatchedHere = errors.New("storage: command not dispatched to this outpost")

// intendedString renders a command's intended value for the request template:
// the property arm's jsonb unquoted, or the metric arm's number.
func intendedString(prop []byte, metric *float64) string {
	if len(prop) > 0 {
		var s string
		if err := json.Unmarshal(prop, &s); err == nil {
			return s
		}
		return string(prop) // a non-string jsonb scalar renders verbatim
	}
	if metric != nil {
		return strconv.FormatFloat(*metric, 'f', -1, 64)
	}
	return ""
}

// intendedJSON is the intended value's own JSON, which an http body leaf
// that is exactly ${value} takes with its type (#902): a metric's number, a
// property's stored JSON. nil when the command carries none.
func intendedJSON(prop []byte, metric *float64) json.RawMessage {
	if len(prop) > 0 {
		return json.RawMessage(prop)
	}
	if metric != nil {
		return json.RawMessage(strconv.FormatFloat(*metric, 'f', -1, 64))
	}
	return nil
}

// paramsMap decodes a command's params for template args; nil on none. Numbers
// decode as json.Number (via UseNumber), so a preset like 1000000 renders as
// "1000000" rather than float64 "%v"'s "1e+06" when substituted into a request.
func paramsMap(raw []byte) map[string]any {
	if len(raw) == 0 {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		return nil
	}
	return m
}

// targetOf reads the probed target off endpoint params.
func targetOf(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	var p struct {
		Target string `json:"target"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return ""
	}
	return p.Target
}

// holdAsk is one disruptive delivery, at its place in the pull, and what
// ResolveHoldSet reads for it.
type holdAsk struct {
	at int
	HoldInput
}

// takenDownTypes are the types a hold-set walk follows, and takenDownSQL the
// relationships it follows from a component it has reached (w): what runs on
// it and, at the target of a power command, what its outlets feed.
var (
	takenDownTypes = []string{relationship.TypeHost, relationship.TypePower}
	takenDownSQL   = joinLiveSQL(takenDownTypes, `r.upstream = w.id and (r.type = '`+relationship.TypeHost+`' or (w.power and w.id = w.target))`)
)

// holdWalkSQL is what each ask takes down: the targets are $1, and $2 says
// which of them a power command is for.
var holdWalkSQL = `
	with recursive ask as (
		select ord, target::uuid as target, power from unnest($1::text[], $2::bool[]) with ordinality as a(target, power, ord)
	),
	reach(ord, power, target, id) as (
		select ord, power, target, target from ask
		union
		select w.ord, w.power, w.target, r.downstream from reach w ` + takenDownSQL + `
	)
	select w.ord - 1, r.type, w.id::text, r.upstream_instance, r.downstream::text
	from reach w ` + takenDownSQL + `
	order by w.ord, w.id, r.downstream, r.type, r.upstream_instance`

// holdSets loads what ResolveHoldSet reads for a pull's disruptive
// deliveries: the live host relationships below each target (and, for a power
// command, the target's own power relationships), and the endpoints of the
// components they reach that are placed on the delivering outpost. It is two
// statements however many commands a pull reboots. The walk is a union
// recursive CTE, so a cycle that got in anyway terminates.
func (p *PG) holdSets(ctx context.Context, asks []holdAsk) error {
	if len(asks) == 0 {
		return nil
	}
	targets, outposts, power := make([]string, len(asks)), make([]string, len(asks)), make([]bool, len(asks))
	// reach is which asks each component is reached by.
	reach := map[string]map[int]bool{}
	reached := func(component string, ask int) {
		if reach[component] == nil {
			reach[component] = map[int]bool{}
		}
		reach[component][ask] = true
	}
	for i, a := range asks {
		targets[i], outposts[i], power[i] = a.Target, a.Outpost, a.Power || a.Drops
		reached(a.Target, i)
	}
	rows, err := p.pool.Query(ctx, holdWalkSQL, targets, power)
	if err != nil {
		return fmt.Errorf("storage: hold-set relationships: %w", err)
	}
	for rows.Next() {
		var i int
		var r HoldRelationship
		if err := rows.Scan(&i, &r.Type, &r.Upstream, &r.UpstreamInstance, &r.Downstream); err != nil {
			rows.Close()
			return fmt.Errorf("storage: scan hold-set relationship: %w", err)
		}
		asks[i].Relationships = append(asks[i].Relationships, r)
		reached(r.Downstream, i)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("storage: hold-set relationships: %w", err)
	}
	components := slices.Sorted(maps.Keys(reach))
	slices.Sort(outposts)
	for _, outpost := range slices.Compact(outposts) { // one, the outpost pulling
		rows, err := p.pool.Query(ctx, `select e.id::text, e.component::text, coalesce(pl.outpost_id::text, ''), e.out_of_band from endpoint e
			`+placementForSQL("e", "pl", `select e2.id from endpoint e2 where e2.component = any($1::uuid[])`)+`
			where e.component = any($1::uuid[]) and `+collectedByIDSQL("pl.outpost_id", "e.transport", "$2::text"), components, outpost)
		if err != nil {
			return fmt.Errorf("storage: hold-set endpoints: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var e HoldEndpoint
			if err := rows.Scan(&e.ID, &e.ComponentID, &e.Outpost, &e.OutOfBand); err != nil {
				return fmt.Errorf("storage: scan hold-set endpoint: %w", err)
			}
			for i := range reach[e.ComponentID] {
				if asks[i].Outpost == outpost {
					asks[i].Endpoints = append(asks[i].Endpoints, e)
				}
			}
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("storage: hold-set endpoints: %w", err)
		}
	}
	return nil
}

// DefaultWatchEvery is how often a settle watch reads, unless the poll
// declares a slower min_interval (#2891).
const DefaultWatchEvery = time.Second

// settleWatches is each command's settle watch (#2891), read for a whole
// pull in one statement so a pull's round trips stay flat: every task of the
// command's component's endpoints on its delivering outpost whose poll emits
// the command's target (by its bare key, so a static instance's `key[x]` emit
// counts), read every second or at the poll's min_interval when slower, until
// the window's end, issue plus the settle window, delivered as the time left
// at the read (a duration, never a timestamp the outpost would compare to its
// own clock, #2912). A command sent through a managing component is watched
// on that component's tasks as well as its own (#3633). A command with no target or no window, or whose window
// has closed, has none.
func (p *PG) settleWatches(ctx context.Context, ids []int64, outpost string) (map[int64][]CommandWatch, error) {
	out := map[int64][]CommandWatch{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := p.pool.Query(ctx, `with c as (
			select c.id, c.ts, c.component_id, c.via_component_id, ct.settle_window_seconds as window,
				coalesce((select pt.name from property_type pt where pt.id = ct.target_property_type_id),
					(select mt.name from metric_type mt where mt.id = ct.target_metric_type_id), '') as target
			from command c join command_type ct on ct.id = c.command_type_id
			where c.id = any($1::bigint[]) and ct.settle_window_seconds > 0)
		select c.id, (extract(epoch from (c.ts + make_interval(secs => c.window) - clock_timestamp())) * 1000)::bigint,
			t.id::text, coalesce(t.spec->>'function', ''), coalesce(dr.spec, '{}'::jsonb)
		from c join endpoint e on e.component in (c.component_id, c.via_component_id)
		`+placementForSQL("e", "pl", `select e2.id from endpoint e2 where e2.component in (select component_id from c union all select via_component_id from c)`)+`
			and `+collectedBySQL("pl.outpost_id", "e.transport", "$2")+`
		join task t on t.endpoint_id = e.id
		join driver dr on dr.id = e.driver_id
		where c.target <> '' and t.enabled
		  and jsonb_path_exists(t.spec, '$.emits[*] ? (@.name == $k || @.name starts with $p)',
			jsonb_build_object('k', c.target, 'p', c.target || '['))
		order by c.id, t.id`, ids, outpost)
	if err != nil {
		return nil, fmt.Errorf("storage: settle watches: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var left int64
		var task, function string
		var spec []byte
		if err := rows.Scan(&id, &left, &task, &function, &spec); err != nil {
			return nil, err
		}
		if left <= 0 {
			continue
		}
		every := DefaultWatchEvery
		var sp driver.Spec
		if json.Unmarshal(spec, &sp) == nil {
			for _, pl := range sp.Polls {
				if pl.Name == function && pl.MinIntervalOr() > every {
					every = pl.MinIntervalOr()
				}
			}
		}
		out[id] = append(out[id], CommandWatch{TaskID: task, EveryMs: every.Milliseconds(), ForMs: left})
	}
	return out, rows.Err()
}
