package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/key"
	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// ErrCommandValueNotNumeric refuses an intended value that cannot open a metric
// series row: the metric lane stores doubles, so the value must be a JSON number.
var ErrCommandValueNotNumeric = errors.New("storage: intended value for a metric target must be numeric")

// ErrCommandParamsInvalid refuses an invocation whose params violate the command
// type's params_schema: the schema is the published contract for the params, so a
// violating payload refuses before anything is written rather than being recorded
// as if it satisfied it (#595).
var ErrCommandParamsInvalid = errors.New("storage: command params violate the command type's params_schema")

// Command is a recorded invocation: a component was told to do something. It carries
// the same owner exclusive-arc as a sample and an event, the command_type it
// invokes, its params, and the caused event it recorded. The settlement verdict is
// computed (see Settle / CommandSettlement); the terminal outcome is recorded on the
// row (#590): Status is issued until a settle-check stamps settled, failed, or
// timed-out, and SettledAt is the terminal moment.
type Command struct {
	ID            int64
	TS            time.Time
	OwnerKind     string
	OwnerID       string
	CommandType   string
	Instance      string
	Params        json.RawMessage
	CausedEventID int64
	Status        string
	SettledAt     *time.Time
}

// IssueCommand records a command invocation and, in one transaction, composes the
// halves of ADR-0063 it depends on: it writes a caused `event` (origin=caused, typed
// command-issued, #395) and, when the command_type targets a property or a metric,
// opens an `intended` series row (#394, #590) that the target's observed value
// settles against. The intended row names this command (command_id lineage) beside
// the caused event. Every command is recorded issued. One that opens no intended
// value (fire-and-forget) settles on its outpost's execution report, or times out
// past its delivery window with none (#1630); one that does is swept by the
// settle-check before the transaction commits, so a zero-window command returns
// already terminal.
// Audited. `value` is the intended value for the target (nil for a
// fire-and-forget command); a metric target requires a JSON number. `params` is
// the raw invocation payload stored on the command and the caused event.
//
// ownerID is a RESOLVED id, and this takes no scope of its own (#749). The fence
// on an actuation is the caller's command:issue scope, and applying it is not a
// check this method could make from one set: it decides the target against the
// caller's READ scope as well (the 404-versus-403 split, ADR-0116), so the
// resolve that applies both is ResolveActionTarget, at the one route that issues.
// A set re-checked here would either re-answer that settled question or answer a
// different one and disagree with it, and re-resolving the caller's raw reference
// is the second name resolve ruling 2 (#627) forbids. What is left for the id is
// an existence check, which is what ownerArcValue does. Same contract as
// AcknowledgeAlarm, whose component is resolved by its route and bound by id
// here for the same reason.
//
// A bare NAME still resolves through that existence check, fleet-wide, and a
// route that passed one would be a route with no fence rather than one with a
// wide fence. That failure is loud rather than silent: an ambiguous name refuses
// as ErrAmbiguousName instead of picking a row, and an unambiguous one is a
// caller that never applied a scope at all, which the conformance matrix's
// readable-but-not-actionable branch fails on.
// commandIssuedEvent is the event type of a command's caused occurrence.
const commandIssuedEvent = writerclass.CommandIssued

func (p *PG) IssueCommand(ctx context.Context, actorID, ownerKind, ownerID, commandType, instance string, value, params json.RawMessage) (*Command, error) {
	if _, err := ownerColumn(ownerKind); err != nil {
		return nil, err
	}
	ct, err := p.GetCommandType(ctx, commandType)
	if err != nil {
		return nil, err
	}
	// The params contract enforces at the door (#595): a violating payload
	// refuses before the transaction opens, so a refusal projects nothing.
	if err := checkCommandParams(ct, params); err != nil {
		return nil, err
	}
	in, err := newCommandIssue(ct, instance, value, params)
	if err != nil {
		return nil, err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin issue command: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	cmd, err := p.recordIssue(ctx, tx, actorID, ownerKind, ownerID, in)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit issue command: %w", err)
	}
	return cmd, nil
}

// checkCommandParams holds params to a command type's params_schema. Absent
// params validate as the empty object, so a schema with required fields
// refuses them and one of optional fields accepts them. Pure.
func checkCommandParams(ct *CommandType, params json.RawMessage) error {
	if len(bytes.TrimSpace(ct.ParamsSchema)) == 0 {
		return nil
	}
	if len(bytes.TrimSpace(params)) == 0 {
		params = json.RawMessage(`{}`)
	}
	if err := key.ValidateValue("json", params, ct.ParamsSchema); err != nil {
		return fmt.Errorf("%w: %w", ErrCommandParamsInvalid, err)
	}
	return nil
}

// commandIssue is one invocation, read and checked, ready to record.
type commandIssue struct {
	ct       *CommandType
	instance string
	// value is the intended value, nil for a command that sets nothing, and
	// metricValue that value as a number when the target is a metric.
	value         json.RawMessage
	metricValue   float64
	opensIntended bool
	params        json.RawMessage
	gate          settleGate
	// route is the relationship it is sent through, nil for the component's
	// own command.
	route *commandRoute
	// observedOn is the component whose reading settles it, empty for the
	// owner's own. A power cycle settles on the feeder's outlet or port
	// (#3753), so its intended value is that component's.
	observedOn string
}

// newCommandIssue reads an invocation's instance and intended value off its
// type and refuses what does not fit, before anything is written. Pure.
func newCommandIssue(ct *CommandType, instance string, value, params json.RawMessage) (*commandIssue, error) {
	// A type that acts on one instance names it in its declared param
	// (ADR-2877 point 9), so the command, its caused event and its intended
	// value land at that instance and settle on its observed series. The
	// param is the one way to name it: an instance sent beside it is refused.
	if ct.InstanceParam != "" {
		if instance != "" {
			return nil, fmt.Errorf("%w: %s names its instance in its %q param; send it there and leave instance empty (got %q)",
				ErrCommandInstanceNamedTwice, ct.Name, ct.InstanceParam, instance)
		}
		var err error
		if instance, err = instanceFromParams(params, ct.InstanceParam); err != nil {
			return nil, err
		}
	}
	// The intended value comes from the type's own source where it names one
	// (#2891): its fixed intended_value, else its value_param, else the body.
	// A body value beside either is refused, never silently overridden.
	value, gate, err := intendedFor(ct, value, params)
	if err != nil {
		return nil, err
	}
	in := &commandIssue{ct: ct, instance: instance, value: value, params: params, gate: gate,
		opensIntended: (ct.TargetPropertyType != "" || ct.TargetMetricType != "") && len(value) > 0}
	// A metric target's intended value parses before anything is written, so a
	// non-numeric value refuses loudly instead of half-recording the command.
	if in.opensIntended && ct.TargetMetricType != "" {
		if err := json.Unmarshal(value, &in.metricValue); err != nil {
			return nil, fmt.Errorf("%w: %q", ErrCommandValueNotNumeric, value)
		}
	}
	return in, nil
}

// recordIssue records one checked invocation on its owner in the caller's
// transaction (IssueCommand says what it writes).
func (p *PG) recordIssue(ctx context.Context, tx pgx.Tx, actorID, ownerKind, ownerID string, in *commandIssue) (*Command, error) {
	ct, instance, params, commandType := in.ct, in.instance, in.params, in.ct.Name
	col, err := ownerColumn(ownerKind)
	if err != nil {
		return nil, err
	}

	// The owner arrives resolved and in scope, so this binds the arc column and
	// confirms the row is still there (a component deleted between the resolve
	// and here is its own not-found rather than a foreign-key error). For the
	// three tree kinds the arc value IS the id it was handed; the outpost arm is
	// what makes the call worth making, since an outpost's arc value is its
	// user_id.
	arc, err := p.ownerArcValue(ctx, tx, ownerKind, ownerID)
	if err != nil {
		return nil, err
	}
	// An instance param names a row of its target's table (the architect's
	// ruling of 2026-11-30 on #2910), not a number in a fixed range.
	if ct.InstanceParam != "" {
		if err := checkInstanceRow(ctx, tx, ownerKind, arc, ct, instance); err != nil {
			return nil, err
		}
	}

	// A command writes its caused event and, when settleable, an intended
	// value on its target: both held to their keys' writer classes before
	// anything is recorded (ADR-0161), so a command type stored before its
	// target was refused at write still opens nothing on a key a command may
	// not write.
	if err := admitWrites(ctx, tx, writeEvent, gatewayWriter(writerclass.Command), []keyedWrite{{key: commandIssuedEvent, instance: instance}}); err != nil {
		return nil, err
	}
	if in.opensIntended {
		lane, target := writeProperty, ct.TargetPropertyType
		if ct.TargetMetricType != "" {
			lane, target = writeMetric, ct.TargetMetricType
		}
		if err := admitWrites(ctx, tx, lane, gatewayWriter(writerclass.Command), []keyedWrite{{key: target, instance: instance}}); err != nil {
			return nil, err
		}
	}

	// The caused event: a command-issued occurrence, origin=caused, carrying the
	// params. It stays stamped on the intended value as context, though the
	// value's lineage is the command itself now.
	var attrs any
	if len(params) > 0 {
		attrs = string(params)
	}
	// A power cycle's outlet or port stays off the timeline: it belongs to
	// the PDU or switch, which a reader of these events may not open.
	eventInstance := instance
	if in.route != nil && in.route.relationshipType == relationship.TypeConnection {
		eventInstance, attrs = "", nil
	}
	var causedID int64
	eventSQL := fmt.Sprintf(`insert into event (owner_kind, %s, event_type_id, instance, origin, message, attributes, provenance, source)
		values ($1, $2, (select id from event_type_in_effect() event_type where name = $6), $3, 'caused', $4, $5, 'observed', 'command')
		returning id`, col)
	msg := fmt.Sprintf("command %s issued", commandType)
	if err := tx.QueryRow(ctx, eventSQL, ownerKind, arc, eventInstance, msg, attrs, commandIssuedEvent).Scan(&causedID); err != nil {
		return nil, fmt.Errorf("storage: record caused event for %q: %w", commandType, err)
	}

	// The command row, issued: a command that sets nothing waits on its
	// outpost's execution report like any other, so it reads issued until the
	// outpost says it ran it (#1630).
	var cmd Command
	// The settle gate it was issued with is stamped on it (#2891), so
	// settlement judges it on that, whatever the type says later.
	cmdSQL := fmt.Sprintf(`insert into command (owner_kind, %s, command_type_id, instance, params, actor, caused_event_id, status,
			settle_after_seconds, settle_through, relationship_type, relationship_id, target_kind, target_id, target_instance, via_component_id)
		values ($1, $2, (select id from command_type_in_effect() command_type where name = $3), $4, $5, $6, $7, 'issued', $8, $9::jsonb,
			$10, $11::uuid, $12, $13::uuid, $14, $15::uuid)
		returning id, ts`, col)
	route := in.route.columns()
	if err := tx.QueryRow(ctx, cmdSQL, ownerKind, arc, commandType, instance, params, actorID, causedID,
		in.gate.After, schemaArg(in.gate.Through), route[0], route[1], route[2], route[3], route[4], route[5]).Scan(&cmd.ID, &cmd.TS); err != nil {
		return nil, fmt.Errorf("storage: insert command %q: %w", commandType, err)
	}

	// The intended value is on the owner, or on the component whose reading
	// settles it.
	intendedArc := arc
	if in.observedOn != "" {
		intendedArc = in.observedOn
	}

	// A settleable command opens the intended value as a series row (#591): the
	// want the device is told to be, which the observed value settles against.
	// Appended, never upserted, so every command's want is history; the row names
	// this command (its lineage) and keeps the caused event stamped.
	if in.opensIntended {
		if ct.TargetMetricType != "" {
			// The metric lane's intended rows are its declared tier (#1275),
			// on the owner's intended series of the target, started here when
			// this is its first command.
			metricSQL := fmt.Sprintf(`with series as (
					insert into metric_series (metric_type_id, owner_kind, %s, instance, provenance, source)
					values ((select id from metric_type_in_effect() metric_type where name = $3), $1, $2, $4, 'intended', 'command')
					on conflict (owner_id, metric_type_id, instance, provenance, source, collector_outpost_id, upstream_component_id, record_id, record_proposal)
						do update set source = excluded.source
					returning id)
				insert into metric_declared (series_id, value, event_id, command_id)
				select id, $5, $6, $7 from series`, col)
			if _, err := tx.Exec(ctx, metricSQL, ownerKind, arc, ct.TargetMetricType, instance, in.metricValue, causedID, cmd.ID); err != nil {
				return nil, fmt.Errorf("storage: open intended metric for %q: %w", commandType, err)
			}
		} else {
			propSQL := fmt.Sprintf(`insert into property (owner_kind, %s, property_type_id, instance, provenance, value, source, event_id, command_id)
				values ($1, $2, (select id from property_type_in_effect() property_type where name = $3), $4, 'intended',
				        $5::jsonb, 'command', $6, $7)`, col)
			if _, err := tx.Exec(ctx, propSQL, ownerKind, intendedArc, ct.TargetPropertyType, instance, []byte(in.value), causedID, cmd.ID); err != nil {
				return nil, fmt.Errorf("storage: open intended value for %q: %w", commandType, err)
			}
		}
		// The settle-check runs at the write, so a command whose window is
		// already past (a zero window) is recorded terminal in this transaction.
		// arc is already resolved above; passed through rather than left for
		// settleCheck to re-derive. `now` comes from the database (dbNow, #667),
		// which here is the very timestamp the intended row above was stamped
		// with, since both are this transaction's now().
		now, err := dbNow(ctx, tx)
		if err != nil {
			return nil, err
		}
		if err := p.settleCheck(ctx, tx, ct, ownerKind, arc, instance, now); err != nil {
			return nil, err
		}
	}
	if err := tx.QueryRow(ctx, `select status, settled_at from command where id = $1`, cmd.ID).Scan(&cmd.Status, &cmd.SettledAt); err != nil {
		return nil, fmt.Errorf("storage: reload command %d status: %w", cmd.ID, err)
	}

	// The sender's name stays on the command once that component is deleted.
	if r := in.route; r != nil {
		if _, err := tx.Exec(ctx, `update command c set via_name = v.name, via_label = v.label from component v where c.id = $1 and v.id = $2::uuid`, cmd.ID, r.viaID); err != nil {
			return nil, fmt.Errorf("storage: name the sender of command %d: %w", cmd.ID, err)
		}
	}

	audit := map[string]any{"command_type": commandType, "owner_kind": ownerKind, "owner": ownerID, "instance": instance}
	if r := in.route; r != nil {
		audit["relationship"], audit["relationship_type"], audit["via"] = r.relationshipID, r.relationshipType, r.viaID
	}
	if err := writeAuditRes(ctx, tx, actorID, "issue", "command", fmt.Sprintf("%d", cmd.ID), nil, audit); err != nil {
		return nil, err
	}

	cmd.OwnerKind, cmd.OwnerID, cmd.CommandType, cmd.Instance = ownerKind, ownerID, commandType, instance
	cmd.Params = copyRaw(params)
	cmd.CausedEventID = causedID
	return &cmd, nil
}

// CommandSettlement computes the settlement verdict for a command_type's target on an
// owner: none for a fire-and-forget command (no target), else Settle over the target
// series' latest intended value and the observation it is judged on (one series for an
// instanced intent, every instance for an owner-level one, ADR-0456) within the settle
// window. It is also
// the settle-check's read-side trigger: before computing, it sweeps the series'
// still-issued commands and records any terminal outcome it sees (settleCheck), so a
// command whose window expired since the last look is stamped here.
//
// ownerID is a RESOLVED id and this takes no scope, for the same reason
// IssueCommand does not (#749): its one caller is the issue route, which has
// already resolved this exact row through both the read and the command:issue
// sets and is now asking about the command it just recorded on it. A second set
// checked against the same row cannot narrow anything the resolve did not, and a
// read set checked here would be the wrong question anyway, since the row this
// verdict describes was reached by the ISSUE scope. A route that computes a
// settlement from somewhere other than an issue resolves its own target first,
// exactly as this one does.
func (p *PG) CommandSettlement(ctx context.Context, ownerKind, ownerID, commandType, instance string) (Settlement, error) {
	if _, ok := ownerContracts[ownerKind]; !ok {
		return "", ErrUnknownOwnerKind
	}
	ct, err := p.GetCommandType(ctx, commandType)
	if err != nil {
		return "", err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return "", fmt.Errorf("storage: begin settle check: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// The arc column, bound once inside this transaction from the id the caller
	// resolved, and threaded through every call below: passing it avoids three
	// separate re-derivations (settleCheck, twice through latestTargetValue),
	// each of which is then safe to resolve scope-blind because it is handed the
	// uuid, never the original possibly-ambiguous reference. Ruling 2 (#627) is
	// satisfied by there being no name resolve left on this path at all, rather
	// than by a scoped one: the reference this used to re-resolve is now an id.
	arc, err := p.ownerArcValue(ctx, tx, ownerKind, ownerID)
	if err != nil {
		return "", err
	}
	// One clock for both ends of the comparison, and the database's, since that
	// is where a sample's ts comes from (dbNow, #667). That is what the change
	// bought: the verdict is a fact about elapsed time on one server rather than
	// about skew between two hosts.
	//
	// What it does NOT buy is an ordering (#718). now() is transaction_timestamp,
	// and this runs at READ COMMITTED, so an IssueCommand that BEGAN after this
	// transaction did can still commit before a statement here takes its
	// snapshot: the intended row this then reads carries a ts later than this
	// now(), and now.Sub(intended.TS) is negative. Nothing downstream is wrong,
	// and deliberately so rather than by luck: a negative delta is less than any
	// positive window, which is `pending`, the right answer for a command issued
	// a moment ago, and a zero window never consults a timestamp at all
	// (ADR-0108). The claim this comment used to make, that the transaction's
	// now() is strictly later than the intended row's ts, is one the isolation
	// level does not give, and a future change that leaned on it would be wrong.
	now, err := dbNow(ctx, tx)
	if err != nil {
		return "", err
	}
	if err := p.settleCheck(ctx, tx, ct, ownerKind, arc, instance, now); err != nil {
		return "", err
	}
	verdict := SettlementNone
	// A power cycle's intended value is on the feeder (#3753), so its
	// verdict is the one recorded on it.
	if _, ok := supplyCarriers[ct.Name]; ok {
		if verdict, _, err = latestCommandVerdict(ctx, tx, ct, ownerKind, arc, instance); err != nil {
			return "", err
		}
	} else if ct.TargetPropertyType != "" || ct.TargetMetricType != "" {
		intended, err := p.latestTargetValue(ctx, tx, ct, ownerKind, arc, instance, "intended")
		if err != nil {
			return "", err
		}
		// The observation is the one the settle-check judged the command
		// behind that intent on (ADR-0456): an un-instanced intent reads the
		// endpoint its command was dispatched over, else every instance.
		series := instance
		if series == "" {
			if series, err = p.intendedSeries(ctx, tx, ct, ownerKind, arc, instance); err != nil {
				return "", err
			}
		}
		observed, err := p.judgedObservation(ctx, tx, ct, ownerKind, arc, series, intended, &observationReads{on: map[string]*CurrentValue{}})
		if err != nil {
			return "", err
		}
		verdict = Settle(intended, observed, ct.SettleWindowSeconds, now)
		// A command issued with a settle gate (#2891) is judged on more than
		// its observation, so its verdict is the one recorded on it: pending
		// while issued. So is any command's whose value matches but that was
		// not confirmed (#4348).
		recorded, gated, err := latestCommandVerdict(ctx, tx, ct, ownerKind, arc, instance)
		if err != nil {
			return "", err
		}
		if recorded != "" && (gated || verdict == SettlementSettled || recorded == SettlementUnconfirmed) {
			verdict = recorded
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("storage: commit settle check: %w", err)
	}
	return verdict, nil
}

// latestCommandVerdict is the verdict recorded on the newest command of ct on
// the series, pending while issued and empty when there is no command, and
// whether it was issued with a settle gate (#2891).
func latestCommandVerdict(ctx context.Context, q querier, ct *CommandType, ownerKind, arc, instance string) (verdict Settlement, gated bool, err error) {
	col, err := ownerColumn(ownerKind)
	if err != nil {
		return "", false, err
	}
	var status string
	err = q.QueryRow(ctx, fmt.Sprintf(`select status, settle_after_seconds is not null or settle_through is not null from command
		where owner_kind = $1 and %s = $2::uuid and command_type_id = $3::uuid and instance = $4 order by id desc limit 1`, col),
		ownerKind, arc, ct.ID, instance).Scan(&status, &gated)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("storage: newest %s on %s: %w", ct.Name, instance, err)
	}
	switch status {
	case "issued":
		return SettlementPending, gated, nil
	case "settled":
		return SettlementSettled, gated, nil
	case StatusSentNotConfirmed:
		return SettlementUnconfirmed, gated, nil
	}
	return SettlementFailed, gated, nil
}
