package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/jackc/pgx/v5"
)

// Settlement is the computed state of a command's effect: never stored,
// always derived from the intended value it opened, the observed value the device
// reports, and the command_type's settle window (the driver's fact about how long
// the device takes to actuate). This is what turns the series' want/told/is
// pivot into a command-settlement judgment. The verdict stays computed; what a
// settle-check SEES it records onto the command row as a terminal status (#590),
// the same way health records its transitions at the write that evaluates them.
type Settlement string

const (
	// SettlementNone: nothing was commanded (no intended value), so there is
	// nothing to settle.
	SettlementNone Settlement = "none"
	// SettlementPending: still within the settle window since the command was
	// issued, so a difference from observed is not yet drift (the device is given
	// time to actuate).
	SettlementPending Settlement = "pending"
	// SettlementSettled: past the window, the observed value matches the intended
	// one, so the command took effect.
	SettlementSettled Settlement = "settled"
	// SettlementFailed: past the window, the observed value does not match the
	// intended one (or is absent), so the command did not take effect.
	SettlementFailed Settlement = "failed"
	// SettlementUnconfirmed: the command ended sent, not confirmed (#4494). It
	// is the recorded status, never computed from the series.
	SettlementUnconfirmed Settlement = StatusSentNotConfirmed
)

// Settle computes a command's settlement verdict. Pure: the whole judgment is a
// function of the intended value and its time, the observed value, the window, and
// now. A match observed at or after the intent is settled at once (ADR-0141);
// otherwise, within the window the verdict is pending, and past it a match is
// settled and anything else is failed. A nil intended value is none (nothing was
// told).
//
// A window of zero is terminal BY CONSTRUCTION, never by arithmetic (#667). It is
// the documented way to say "settle immediately", which is a statement about
// intent rather than about time, and it is exactly the setting the arithmetic
// served worst: at zero the comparison reduces to `now.Sub(intended.TS) < 0`,
// true only when the sample is stamped AHEAD of now, so the verdict for the most
// decisive setting in the catalog was decided by whatever skew separated the two
// values. Callers now supply a `now` read from the database, the same clock the
// sample's ts comes from, which closes the skew for every other window; this
// branch is what makes the zero case independent of the clock rather than merely
// agreeing with it.
func Settle(intended, observed *CurrentValue, windowSeconds int, now time.Time) Settlement {
	if intended == nil {
		return SettlementNone
	}
	// The evidence settles it as soon as it arrives (ADR-0141): an observation
	// taken at or after the intent that matches it. The window bounds the wait,
	// not the settling.
	if observed != nil && !observed.TS.Before(intended.TS) && sameValue(observed.Value, intended.Value) {
		return SettlementSettled
	}
	if windowSeconds > 0 && now.Sub(intended.TS) < time.Duration(windowSeconds)*time.Second {
		return SettlementPending
	}
	if observed != nil && sameValue(observed.Value, intended.Value) {
		return SettlementSettled
	}
	return SettlementFailed
}

// dbNow reads the caller's transaction timestamp: the one clock a settlement
// comparison is allowed to use (#667).
//
// Settle compares `now` against a sample's ts, and every ts on the telemetry
// tables defaults to Postgres's now(), so a `now` taken with time.Now() in the
// server process put two clocks on the two ends of one comparison. On a real
// deployment the database is not on the server's host and the two do not agree;
// the operator-visible cost was a command that genuinely failed being reported
// pending, on every zero-window command, decided by which way the skew ran.
//
// now() is transaction_timestamp, which is the point: a settle-check running
// inside the transaction that just opened the intended value reads exactly the
// ts that row was stamped with, so the two ends of the comparison are one
// reading of one clock rather than two readings that happen to be close. It also
// keeps `settled_at` in the same currency as the `now()` the execution report
// stamps `executed_at` with.
//
// Settle itself stays pure and still takes `now` as an argument. What changed is
// who supplies it, which is the repo's own rule about the clock being an edge
// concern pushed out of the core.
func dbNow(ctx context.Context, q querier) (time.Time, error) {
	if b, ok := q.(*batchTx); ok {
		return b.clock(ctx)
	}
	var now time.Time
	if err := q.QueryRow(ctx, `select now()`).Scan(&now); err != nil {
		return time.Time{}, fmt.Errorf("storage: read database time: %w", err)
	}
	return now.UTC(), nil
}

// settleCheck is the explicit settle-check write path (#590). Settlement has no
// stored state to piggyback on a data write, so the check runs wherever the
// verdict is evaluated (at issue, and on every CommandSettlement read): it sweeps
// the still-issued commands of one series, judges each against its own intended
// row (the command_id lineage) and the observation it is judged on
// (judgedObservation, ADR-0456), and stamps the terminal status with
// settled_at in the caller's transaction. A pending
// command stays issued; a command that opened no intended row (fire-and-
// forget) is decided by its execution report, so here it only times out, once
// its delivery window passes with no report (#1630).
// ownerID is resolved once here, via ownerArcValue (uuid-or-name, ADR-0062;
// ambiguity-safe for component/system/location, #627), and the resolved arc
// threaded into judgeCommands below rather than left for it to re-derive.
// An unknown owner folds to "nothing to settle" (nil), matching the old inline
// subquery's silent no-match: settleCheck runs inside IssueCommand and
// CommandSettlement, neither of which must start hard-erroring on an owner
// check this function never used to perform.
func (p *PG) settleCheck(ctx context.Context, q txQuerier, ct *CommandType, ownerKind, ownerID, instance string, now time.Time) error {
	col, err := ownerColumn(ownerKind)
	if err != nil {
		return err
	}
	arc, err := p.ownerArcValue(ctx, q, ownerKind, ownerID)
	if isOwnerNotFound(err) {
		return nil
	} else if err != nil {
		return err
	}
	// Each command is judged on its series (commandSeriesSQL): its own
	// instance, else the endpoint it was dispatched over, else none, an
	// owner-level intent judged on every instance (ADR-0456).
	sql := fmt.Sprintf(`select c.id, `+commandSeriesSQL+`, `+supplyArcSQL+`
		from command c
		where c.status = 'issued' and c.owner_kind = $1 and c.%s = $2
		  and c.command_type_id = $3 and c.instance = $4
		order by c.id`, col)
	pending, err := p.pendingCommands(ctx, q, sql, ownerKind, arc, ct.ID, instance)
	if err != nil {
		return fmt.Errorf("storage: settle check %s/%s: %w", ownerID, ct.Name, err)
	}
	return p.judgeCommands(ctx, q, ct, ownerKind, arc, pending, now)
}

// commandSeriesSQL is the series a command (aliased c) is judged on
// (ADR-0456): its own instance when it names one; else the endpoint that
// carries it, as `@<endpoint>` (observerSeries), where that driver's
// observations of the target land, at the empty instance with the endpoint
// as their source (ADR-2877, #2885): the one
// it was dispatched over (#900), or, before an outpost takes it, the one queued
// to carry it (the endpoint commandRideSQL and PendingOutpostCommands pick: the
// first by name whose driver binds the type); else the empty string, an
// owner-level intent no endpoint can carry, judged on every observed instance
// of its target (agreeingValue). A command sent through a managing component
// has a series of its own (routedSeriesSQL).
const commandSeriesSQL = `case when c.relationship_type = 'connection' then c.instance
	when c.relationship_id is not null then ` + routedSeriesSQL + ` else coalesce(nullif(c.instance, ''),
	(select '@' || e.name from endpoint e where e.id = c.dispatched_endpoint_id),
	(select '@' || e.name from endpoint e join driver dr on dr.id = e.driver_id
		where c.dispatched_endpoint_id is null and c.owner_kind = 'component' and e.component = c.component_id
		  and jsonb_path_exists(dr.spec, '$.commands[*] ? (@.command_type == $ct)',
			jsonb_build_object('ct', (select ct.name from command_type ct where ct.id = c.command_type_id)))
		order by e.name limit 1),
	'') end`

// supplyArcSQL is pendingCommand.arc: a power cycle's feeder, else empty.
const supplyArcSQL = `(case when c.relationship_type = 'connection' then coalesce(c.via_component_id, c.component_id)::text else '' end)`

// pendingCommand is an issued command and the series instance its target is
// observed on (empty for every instance, commandSeriesSQL).
type pendingCommand struct {
	id       int64
	instance string
	// arc is the component whose readings settle it, empty for the owner.
	arc string
}

// observedArc is whose readings settle pc, a command owned by arc. Pure.
func (pc pendingCommand) observedArc(arc string) string {
	if pc.arc != "" {
		return pc.arc
	}
	return arc
}

func (p *PG) pendingCommands(ctx context.Context, q querier, sql string, args ...any) ([]pendingCommand, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []pendingCommand
	for rows.Next() {
		var pc pendingCommand
		if err := rows.Scan(&pc.id, &pc.instance, &pc.arc); err != nil {
			return nil, err
		}
		out = append(out, pc)
	}
	return out, rows.Err()
}

// judgeCommands settles each pending command against its own intended row
// and the observation of its target it is judged on (judgedObservation),
// stamping a terminal verdict with settled_at; a pending verdict leaves it
// issued. A command with no intended row (fire-and-forget) has no
// observation to wait on: its execution report decides it, so here it is
// only timed out, by the window, once its delivery window has passed with no
// report (#1630).
func (p *PG) judgeCommands(ctx context.Context, q txQuerier, ct *CommandType, ownerKind, arc string, pending []pendingCommand, now time.Time) error {
	shared := &observationReads{on: map[string]*CurrentValue{}}
	owner := arc
	for _, pc := range pending {
		// A power cycle reads another component, so it shares no reads.
		arc, reads := pc.observedArc(owner), shared
		if pc.arc != "" {
			reads = &observationReads{on: map[string]*CurrentValue{}}
		}
		intended, err := p.commandIntendedValue(ctx, q, ct, pc.id)
		if err != nil {
			return err
		}
		var o settlementOutcome
		if intended == nil {
			due, err := p.deliveryWindowPassed(ctx, q, pc.id, now)
			if err != nil {
				return err
			}
			if !due {
				continue
			}
			stop, err := p.commandStop(ctx, q, pc.id)
			if err != nil {
				return err
			}
			o = settlementOutcome{status: "timed-out", by: SettledByWindow,
				reason: deliveryTimeoutWords(ct.Name, stop.delivered, stop.carried, stop.endpoint, stop.outpost)}
			if why := stop.stranded(); why != "" {
				o.reason = why
			}
		} else {
			observed, err := p.judgedObservation(ctx, q, ct, ownerKind, arc, pc.instance, intended, reads)
			if err != nil {
				return err
			}
			verdict, why, err := p.commandVerdict(ctx, q, ct, ownerKind, arc, pc, intended, observed, now)
			if err != nil {
				return err
			}
			if verdict == SettlementPending {
				continue
			}
			if why == reasonNeverRun {
				if why, err = p.timeoutReason(ctx, q, ct, pc.id); err != nil {
					return err
				}
			}
			if why != "" {
				o = settlementOutcome{status: "timed-out", by: SettledByWindow, observed: observed, reason: why}
			} else if o, err = p.observationOutcome(ctx, q, ct, pc.id, verdict, intended, observed); err != nil {
				return err
			}
			if o, err = p.unreportedOutcome(ctx, q, ct, pc.id, intended, observed, o); err != nil {
				return err
			}
			// A named instance with no live reading may be one a complete
			// read no longer sees: its stale reading did not count, so the
			// reason says so (the architect's ruling of 2026-11-29, #2890).
			if instance, source := observerSeries(pc.instance); o.status == "timed-out" && instance != "" && source == "" {
				state, at, err := instanceAbsence(ctx, q, ownerKind, arc, instance, ct.TargetPropertyType+ct.TargetMetricType)
				if err != nil {
					return err
				}
				if words := absentInstanceWords(instance, state, at); words != "" {
					o.reason = words + "; " + o.reason
				}
			}
		}
		if intended != nil && o.observed != nil {
			if o.observed, err = observedAsOf(ctx, q, ct, ownerKind, arc, pc.id, intended.TS, now, o.observed); err != nil {
				return err
			}
		}
		if intended != nil {
			if o, err = lostAnswerOutcome(ctx, q, pc.id, o); err != nil {
				return err
			}
		}
		if err := recordOutcome(ctx, q, pc.id, o, now); err != nil {
			return err
		}
	}
	return nil
}

// lostAnswerOutcome is what a verdict makes of a command whose answer was lost
// (#4494): one reported run with an error and still waiting on a reading. A
// reading that matches settles it. Anything else ends sent, not confirmed,
// whatever value is read. It can only judge a report it has: a command whose
// window closes before the report arrives is timed out (unreportedOutcome),
// so in neither order does a lost answer read as failed.
func lostAnswerOutcome(ctx context.Context, q querier, id int64, o settlementOutcome) (settlementOutcome, error) {
	if o.status == "settled" {
		return o, nil
	}
	var execErr string
	if err := q.QueryRow(ctx, `select coalesce(exec_error, '') from command where id = $1 and executed_at is not null`, id).Scan(&execErr); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return o, nil // never reported: nobody knows that it was sent
		}
		return o, fmt.Errorf("storage: the report of command %d: %w", id, err)
	}
	if execErr == "" {
		return o, nil
	}
	return settlementOutcome{status: StatusSentNotConfirmed, by: SettledByWindow,
		reason: noAnswerWords(execErr) + "; " + o.reason}, nil
}

// commandVerdict judges one command on its observation: Settle, or, for a
// command issued with a settle gate (#2891), gatedVerdict on the instance's
// last complete-read confirmation and whether its through value was seen. A
// reason is a timeout it names.
//
// A verdict of settled stands only once the command is known to have run
// (#4348), and only where its outpost cannot say which readings came after the
// run (#4335): where it can, the reading itself settles the command as it
// arrives (confirmCommands), and a value that merely matches proves nothing.
func (p *PG) commandVerdict(ctx context.Context, q querier, ct *CommandType, ownerKind, arc string, pc pendingCommand,
	intended, observed *CurrentValue, now time.Time) (Settlement, string, error) {
	issued, ran, listed, gate, err := commandGate(ctx, q, pc.id)
	if err != nil {
		return "", "", err
	}
	verdict, why := Settle(intended, observed, ct.SettleWindowSeconds, now), ""
	if !gate.empty() {
		if verdict, why, err = p.gateVerdict(ctx, q, ct, ownerKind, arc, pc, intended, observed, issued, ran, gate, now); err != nil {
			return "", "", err
		}
	}
	// Which came first, the command or the value, is the server's to say, by the
	// order it stored them: an outpost's clock may be wrong either way.
	if gate.empty() && ct.TargetPropertyType != "" && observed != nil && sameValue(observed.Value, intended.Value) && insideWindow(issued, ct.SettleWindowSeconds, now) {
		since, err := landedSince(ctx, q, ct, ownerKind, arc, pc.id, observed)
		if err != nil {
			return "", "", err
		}
		if verdict = SettlementPending; since {
			verdict = SettlementSettled
		}
	}
	if verdict == SettlementSettled {
		verdict, why = provenVerdict(issued, ran, listed, ct.SettleWindowSeconds, now)
	}
	return verdict, why, nil
}

// provenVerdict is what a matching value makes of a command: settled only while
// the window is open and once its run was reported by an outpost that cannot
// say which readings came after it; else pending, and past the window a timeout
// with the reason. What could settle it by then has: a reading and a report
// each settle it as they arrive. Pure.
func provenVerdict(issued time.Time, ran *time.Time, listed bool, window int, now time.Time) (Settlement, string) {
	switch open := insideWindow(issued, window, now); {
	case open && ran != nil && !listed:
		return SettlementSettled, ""
	case open:
		return SettlementPending, ""
	case ran == nil:
		return SettlementFailed, reasonNeverRun
	case !insideWindow(issued, window, *ran):
		return SettlementFailed, fmt.Sprintf("the outpost reported running it only after its %s settle window closed", windowText(window))
	}
	return SettlementFailed, fmt.Sprintf("no reading taken after it ran showed the intended value within its %s settle window", windowText(window))
}

// gateVerdict is commandVerdict for a command issued with a settle gate.
func (p *PG) gateVerdict(ctx context.Context, q querier, ct *CommandType, ownerKind, arc string, pc pendingCommand,
	intended, observed *CurrentValue, issued time.Time, ran *time.Time, gate settleGate, now time.Time) (Settlement, string, error) {
	instance, _ := observerSeries(pc.instance)
	match := observed != nil && sameValue(observed.Value, intended.Value)
	var confirmed *time.Time
	var err error
	if gate.After != nil {
		if confirmed, err = confirmedAt(ctx, q, ownerKind, arc, instance, ct.TargetPropertyType+ct.TargetMetricType); err != nil {
			return "", "", err
		}
	} else if observed != nil {
		confirmed = &observed.TS
	}
	seen := false
	if gate.through() && ct.TargetPropertyType != "" {
		if seen, err = throughSeen(ctx, q, ct, ownerKind, arc, instance, gate.Through, pc.id); err != nil {
			return "", "", err
		}
	}
	verdict, why := gatedVerdict(gate, match, confirmed, ran, seen, issued, ct.SettleWindowSeconds, now)
	return verdict, why, nil
}

// deliveryWindowPassed reports a command issued longer ago than its delivery
// window (CommandDeliveryWindow) with no execution report: the server will
// not hand it to an outpost again, so nothing can still report it.
func (p *PG) deliveryWindowPassed(ctx context.Context, q querier, id int64, now time.Time) (bool, error) {
	var issued time.Time
	var executed bool
	if err := q.QueryRow(ctx, `select ts, executed_at is not null from command where id = $1`, id).Scan(&issued, &executed); err != nil {
		return false, fmt.Errorf("storage: delivery window of command %d: %w", id, err)
	}
	return !executed && now.Sub(issued) > CommandDeliveryWindow, nil
}

// observationReads holds what one settle-check has read of a target's
// observed series, so commands sharing a series read it once: the latest per
// named series, and every instance's latest for the owner-level ones.
type observationReads struct {
	on        map[string]*CurrentValue
	every     []CurrentValue
	readEvery bool
}

// judgedObservation is the observation a command is judged against
// (ADR-0456). A command with a series (commandSeriesSQL: its own instance,
// or the endpoint it was dispatched over) reads that series alone and never
// another. A named instance counts only while it is live (ADR-2877 point 6,
// the architect's ruling of 2026-11-29 on #2890): its newest live reading,
// from whichever observer, read through the one liveness test the
// owner-level reads apply, so a table row a complete read no longer sees
// (missing) or one that ended settles nothing on its last reading. One with none is an owner-level intent: it reads every observed
// instance of its target and is judged on the one that agrees, else the
// newest (agreeingValue).
func (p *PG) judgedObservation(ctx context.Context, q querier, ct *CommandType, ownerKind, arc, series string, intended *CurrentValue, reads *observationReads) (*CurrentValue, error) {
	if series != "" {
		if observed, seen := reads.on[series]; seen {
			return observed, nil
		}
		var observed *CurrentValue
		if via, instance, ok := routedSeries(series); ok {
			if err := reads.readLive(ctx, p, q, ct, ownerKind, arc); err != nil {
				return nil, err
			}
			// Never shared: it is the value that agrees with this intent.
			return confirmingValue(intended, reads.every, via, instance), nil
		} else if instance, source := observerSeries(series); source == "" {
			if err := reads.readLive(ctx, p, q, ct, ownerKind, arc); err != nil {
				return nil, err
			}
			observed = newestAt(instance, reads.every)
		} else {
			var err error
			if observed, err = p.latestTargetValue(ctx, q, ct, ownerKind, arc, series, "observed"); err != nil {
				return nil, err
			}
		}
		reads.on[series] = observed
		return observed, nil
	}
	if err := reads.readLive(ctx, p, q, ct, ownerKind, arc); err != nil {
		return nil, err
	}
	return agreeingValue(intended, reads.every), nil
}

// readLive reads every live instance's current observation of the target
// once per settle-check (latestObservedTargetValues).
func (r *observationReads) readLive(ctx context.Context, p *PG, q querier, ct *CommandType, ownerKind, arc string) error {
	if r.readEvery {
		return nil
	}
	every, err := p.latestObservedTargetValues(ctx, q, ct, ownerKind, arc)
	if err != nil {
		return err
	}
	r.every, r.readEvery = every, true
	return nil
}

// newestAt is the newest live observation at one instance, from whichever
// observer; values is newest first, as latestObservedTargetValues returns
// it. Nil when the instance has no live observation. Pure.
func newestAt(instance string, values []CurrentValue) *CurrentValue {
	for i := range values {
		if values[i].Instance == instance {
			return &values[i]
		}
	}
	return nil
}

// The states a named instance with no live row can be in (instanceAbsence).
const (
	instanceAbsentMissing = "missing"
	instanceAbsentEnded   = "ended"
)

// instanceAbsence is whether a component's instance is a row no complete
// read of a table emitting key (the command's target) sees now: missing since when (instanceHeldSinceSQL, the one
// test the alarm hold applies), else ended at when, every row of it on the
// component's endpoints having ended. Empty for an instance with a live row,
// or one no table reads (a static or a pushed instance). Only a component
// has endpoints, so any other owner's instance is never absent.
func instanceAbsence(ctx context.Context, q querier, ownerKind, arc, instance, key string) (string, time.Time, error) {
	if ownerKind != "component" {
		return "", time.Time{}, nil
	}
	var missing, ended *time.Time
	if err := q.QueryRow(ctx, `select `+instanceHeldSinceForKeySQL("$1::uuid", "$2", "$3")+`,
		(select max(ti.ended_at) from endpoint e join table_instance ti on ti.endpoint_id = e.id
			where e.component = $1::uuid and ti.instance = $2 and `+tableEmitsKeySQL("e", "ti", "$3")+`
			having bool_and(ti.ended_at is not null))`,
		arc, instance, key).Scan(&missing, &ended); err != nil {
		return "", time.Time{}, fmt.Errorf("storage: is instance %s missing: %w", instance, err)
	}
	switch {
	case missing != nil:
		return instanceAbsentMissing, missing.UTC(), nil
	case ended != nil:
		return instanceAbsentEnded, ended.UTC(), nil
	}
	return "", time.Time{}, nil
}

// absentInstanceWords is the clause a settlement reason gains for a command
// on an absent instance (instanceAbsence), in the alarm hold's spelling of
// the time; empty for a present one. Pure.
func absentInstanceWords(instance, state string, at time.Time) string {
	when := at.UTC().Format("2006-01-02 15:04") + " UTC"
	switch state {
	case instanceAbsentMissing:
		return fmt.Sprintf("instance %s missing since %s, so its last reading does not count", instance, when)
	case instanceAbsentEnded:
		return fmt.Sprintf("instance %s ended at %s, so its last reading does not count", instance, when)
	}
	return ""
}

// observerSeries splits a series commandSeriesSQL names into the instance
// and the source it reads: `@<endpoint>` is the endpoint's own observation
// of the component's value (the empty instance, that source); any other is
// an instance, from any source, a managed command's (routedSeriesSQL) too.
func observerSeries(series string) (instance, source string) {
	if _, instance, ok := routedSeries(series); ok {
		return instance, ""
	}
	if ep, ok := strings.CutPrefix(series, "@"); ok {
		return "", ep
	}
	return series, ""
}

// intendedSeries is the series the command behind an owner's latest intended
// row of a target on instance is judged on (commandSeriesSQL), so the
// computed verdict reads the observation the recorded one did: empty for no
// row, a row no command opened, or an owner-level intent no endpoint can carry.
func (p *PG) intendedSeries(ctx context.Context, q querier, ct *CommandType, ownerKind, arc, instance string) (string, error) {
	col, err := ownerColumn(ownerKind)
	if err != nil {
		return "", err
	}
	key := ct.TargetPropertyType
	sql := fmt.Sprintf(`select coalesce((select `+commandSeriesSQL+` from command c where c.id = s.command_id), '')
		from property s
		where s.owner_kind = $1 and s.%[1]s = $2
		  and s.property_type_id = (select k.id from property_type_in_effect() k where k.name = $3)
		  and s.instance = $4 and s.provenance = 'intended'
		order by s.id desc
		limit 1`, col)
	if ct.TargetMetricType != "" {
		// The metric lane's intended rows are its declared tier (#1275).
		key = ct.TargetMetricType
		sql = `select coalesce((select ` + commandSeriesSQL + ` from command c where c.id = d.command_id), '')
		from metric_series s
		join metric_declared d on d.series_id = s.id
		where ` + metricSeriesWhere("s", "$1", "$2::uuid", "(select k.id from metric_type_in_effect() k where k.name = $3)") + `
		  and s.instance = $4 and s.provenance = 'intended'
		order by d.id desc
		limit 1`
	}
	var series string
	err = q.QueryRow(ctx, sql, ownerKind, arc, key, instance).Scan(&series)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("storage: series of the latest intended %s: %w", key, err)
	}
	return series, nil
}

// SweepCommandSettlements judges every issued command whose window has
// passed, so a command nothing else settles reaches timed-out (or failed)
// without waiting for another command or read: a settleable command past its
// settle window, a fire-and-forget one (which only its execution report
// settles) past the delivery window the pending query shares (deliveryTTL,
// #1630). It ends the command holds that are over (endCommandHolds) too. The
// server runs it on a short interval.
func (p *PG) SweepCommandSettlements(ctx context.Context) error {
	rows, err := p.pool.Query(ctx, `select distinct c.owner_kind,
			coalesce(c.component_id, c.system_id, c.location_id, c.outpost_id)::text, ct.name, c.instance
		from command c join command_type ct on ct.id = c.command_type_id
		where c.status = 'issued' and (c.ts < now() - case when `+commandOpensIntendedSQL+`
			then make_interval(secs => ct.settle_window_seconds) else interval '`+deliveryTTL+`' end
			-- A delayed command (#2891) read by an outpost that sends no
			-- ids of the commands it ran is judged each sweep once its
			-- delay has passed.
			or (c.settle_after_seconds is not null and c.ts < now() - make_interval(secs => c.settle_after_seconds)))`)
	if err != nil {
		return fmt.Errorf("storage: sweep settlements: %w", err)
	}
	type series struct{ ownerKind, arc, commandType, instance string }
	var due []series
	for rows.Next() {
		var s series
		if err := rows.Scan(&s.ownerKind, &s.arc, &s.commandType, &s.instance); err != nil {
			rows.Close()
			return fmt.Errorf("storage: sweep scan: %w", err)
		}
		due = append(due, s)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("storage: sweep settlements: %w", err)
	}
	// One series failing does not starve the rest: each is its own
	// transaction, and the failures come back together.
	var errs []error
	if err := p.endCommandHolds(ctx); err != nil {
		errs = append(errs, err)
	}
	for _, s := range due {
		if err := p.sweepSeries(ctx, s.ownerKind, s.arc, s.commandType, s.instance); err != nil {
			errs = append(errs, fmt.Errorf("storage: sweep %s %s: %w", s.commandType, s.arc, err))
		}
	}
	return errors.Join(errs...)
}

func (p *PG) sweepSeries(ctx context.Context, ownerKind, arc, commandType, instance string) error {
	ct, err := p.GetCommandType(ctx, commandType)
	if err != nil {
		return err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	now, err := dbNow(ctx, tx)
	if err != nil {
		return err
	}
	if err := p.settleCheck(ctx, tx, ct, ownerKind, arc, instance, now); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// commandTargetedProperties is the set of property and metric types some
// command type targets: the observations settlement has to look at. A batch that carries
// the set (IngestBatch.CommandTargeted, #1299) answers from it.
func commandTargetedProperties(ctx context.Context, q querier) (map[string]bool, error) {
	if b, ok := q.(*batchTx); ok && b.targeted != nil {
		return b.targeted, nil
	}
	rows, err := q.Query(ctx, commandTargetedSQL)
	if err != nil {
		return nil, fmt.Errorf("storage: command-targeted properties: %w", err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out[n] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// An ingest batch reads them once for all its property writes (#1582).
	if b, ok := q.(*batchTx); ok {
		b.targeted = out
	}
	return out, nil
}

// commandIntendedValue reads the intended row one command opened, by its
// command_id lineage on the target lane, or nil when the command opened none.
// The metric lane's double renders as canonical float text so Settle's byte
// equality is float equality.
func (p *PG) commandIntendedValue(ctx context.Context, q querier, ct *CommandType, commandID int64) (*CurrentValue, error) {
	cv := CurrentValue{Provenance: "intended"}
	switch {
	case ct.TargetMetricType != "":
		var v float64
		err := q.QueryRow(ctx, `select value, ts from metric_declared where command_id = $1 order by id desc limit 1`,
			commandID).Scan(&v, &cv.TS)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, fmt.Errorf("storage: intended metric for command %d: %w", commandID, err)
		}
		cv.Value = json.RawMessage(strconv.FormatFloat(v, 'g', -1, 64))
	case ct.TargetPropertyType != "":
		var value []byte
		err := q.QueryRow(ctx, `select `+declaredCurrentExpr+`, ts from property where command_id = $1 order by id desc limit 1`,
			commandID).Scan(&value, &cv.TS)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, fmt.Errorf("storage: intended value for command %d: %w", commandID, err)
		}
		cv.Value = copyRaw(value)
	default:
		return nil, nil
	}
	return &cv, nil
}

// latestTargetValue reads the latest series row of a command_type's target for
// one provenance, on whichever lane the target arc names (nil for no target).
// ownerID here is always an already-resolved arc (a uuid), never the
// caller's original possibly-ambiguous reference: settleCheck's own callers
// (IssueCommand, CommandSettlement) both resolve the owner once, within
// their own scope, before passing the arc down through settleCheck to here.
// A uuid resolve is never ambiguous (it is a primary key lookup), so an all
// scope is passed through rather than threading one more scope parameter
// down a chain that never needs to narrow twice.
func (p *PG) latestTargetValue(ctx context.Context, q querier, ct *CommandType, ownerKind, ownerID, instance, provenance string) (*CurrentValue, error) {
	instance, source := observerSeries(instance)
	switch {
	case ct.TargetMetricType != "":
		return p.latestMetricValue(ctx, q, ownerKind, ownerID, ct.TargetMetricType, instance, source, provenance)
	case ct.TargetPropertyType != "":
		return p.latestValue(ctx, q, ownerKind, ownerID, ct.TargetPropertyType, instance, source, provenance, scope.Set{All: true})
	default:
		return nil, nil
	}
}

// latestMetricValue is latestValue's numeric-lane twin: the latest metric row by
// (type, owner, instance, provenance), the double rendered as canonical float
// text so the settlement comparison is float equality. ownerID is resolved
// once, folding an unknown owner to nil (see latestValue in current_values.go).
func (p *PG) latestMetricValue(ctx context.Context, q querier, ownerKind, ownerID, key, instance, source, provenance string) (*CurrentValue, error) {
	if _, err := ownerColumn(ownerKind); err != nil {
		return nil, err
	}
	arc, err := p.ownerArcValue(ctx, q, ownerKind, ownerID)
	if isOwnerNotFound(err) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	// The newest row of every series of the key's (a series per source and
	// collecting outpost), from the tier the provenance lives in: the declared
	// tier for intended rows, the hot tier for the rest (#1275).
	// The intended tier orders by insertion (`id desc`), every other lane by
	// `ts desc, id desc`: an intended row's ts is the database's, never a
	// caller's, while an outpost supplies the hot tier's (#712, seriesOrderSQL).
	lane, err := p.metricLane(ctx, q)
	if err != nil {
		return nil, err
	}
	newest := metricNewestSQL("s.id", lane)
	order := "n.ts desc, n.id desc"
	if provenance == "intended" {
		newest = `select d.ts, d.id, d.value from metric_declared d where d.series_id = s.id order by d.id desc limit 1`
		order = "n.id desc"
	}
	sql := `select n.value, n.ts, s.provenance from metric_series s
		cross join lateral (` + newest + `) n
		where ` + metricSeriesWhere("s", "$1", "$2::uuid", "(select k.id from metric_type_in_effect() k where k.name = $3)") + `
		  and s.instance = $4 and s.provenance = $5 and ($6 = '' or s.source = $6)
		order by ` + order + `
		limit 1`
	var (
		cv CurrentValue
		v  float64
	)
	err = q.QueryRow(ctx, sql, ownerKind, arc, key, instance, provenance, source).Scan(&v, &cv.TS, &cv.Provenance)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("storage: latest metric value %s/%s[%s]: %w", ownerID, key, instance, err)
	}
	cv.Value = json.RawMessage(strconv.FormatFloat(v, 'g', -1, 64))
	cv.Instance = instance
	return &cv, nil
}
