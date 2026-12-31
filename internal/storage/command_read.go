package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/redact"
	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/jackc/pgx/v5"
)

// A command's status, read back whole (#1155). The row records the wire
// (dispatched_at, executed_at, exec_error), the verdict (status, settled_at)
// and, since this read, the evidence and the why (reply, reason, settled_by,
// observed_value); what is derived here, never stored, is where an in-flight
// command sits right now (its phase) and how its binding says it settles
// (its settle mode), both functions of the row and the endpoint it rides.

// ErrCommandNotFound is a command that is not on the component it was read
// under: absent, or another component's. The route maps it to a 404, the
// same refusal a component outside the caller's scope gets.
var ErrCommandNotFound = errors.New("storage: command not found")

// Where an in-flight command sits: queued for its outpost, delivered to it (a
// binding that settles on observation, so the reply decides nothing),
// awaiting the reply that settles it, or awaiting the observation that does.
// A terminal command's phase is its status.
const (
	PhaseQueued              = "queued"
	PhaseDelivered           = "delivered"
	PhaseAwaitingReply       = "awaiting-reply"
	PhaseAwaitingObservation = "awaiting-observation"
)

// How a command's binding says it settles: from the component's reply, from
// the next observation of its target, or not at all (a fire-and-forget
// command sets nothing).
const (
	SettleModeReply       = "reply"
	SettleModeObservation = "observation"
	SettleModeNone        = "none"
)

// What decided a terminal command, recorded in settled_by: its execution
// report, an observation of its target, or its window closing on no evidence
// (the settle window, or a fire-and-forget command's delivery window). Issue
// is historical: before #1630 a fire-and-forget command read settled at its
// issue, and the column still admits the rows that did.
const (
	SettledByIssue = "issue"
	SettledByReply = "reply"
	// SettledByCheck is a power cycle the server did not send, since what
	// feeds its component had changed (#3753).
	SettledByCheck       = "check"
	SettledByObservation = "observation"
	SettledByWindow      = "window"
)

// The list's page bounds: a component's history is read newest first, a page
// at a time.
const (
	DefaultCommandListLimit = 50
	MaxCommandListLimit     = 500
)

// ReplyCap bounds a stored reply: a reply is evidence, a line or a small
// document, never a page, and it is read back on every command read.
const ReplyCap = 4096

// CommandRecord is one command read whole: what it was told, where it sits,
// what decided it and why, and who issued it.
type CommandRecord struct {
	ID          int64
	ComponentID string
	Component   string
	CommandType string
	Instance    string
	Params      json.RawMessage
	// Intended is the value the command set (its intended row, by the
	// command_id lineage), nil for a fire-and-forget command.
	Intended json.RawMessage
	// TargetKind is property or metric (the command type's target arm),
	// empty for a fire-and-forget command; Target is the key.
	TargetKind          string
	Target              string
	SettleWindowSeconds int
	// Deadline is when the settle window closes (a fire-and-forget command's
	// delivery window, #1630): past it, a command with no evidence is timed
	// out by the next sweep.
	Deadline   time.Time
	Status     string
	Phase      string
	SettleMode string
	SettledBy  string
	Reason     string
	ExecError  string
	// Reply is the component's answer, masked of credentials and capped; nil
	// until an execution report lands.
	Reply         *string
	ObservedValue json.RawMessage
	ObservedAt    *time.Time
	IssuedAt      time.Time
	DeliveredAt   *time.Time
	// FirstDeliveredAt is when an outpost first took it; DeliveredAt moves on a
	// redelivery, this does not (#1626).
	FirstDeliveredAt *time.Time
	// DeliveryCount is how many times an outpost has taken it: 0 queued, 1
	// delivered once, more when it went silent and was redelivered.
	DeliveryCount int
	ExecutedAt    *time.Time
	SettledAt     *time.Time
	// Endpoint is the endpoint the command rides: the one an outpost took it
	// over, else the one an outpost would (its driver binds the type). Empty
	// when no endpoint of the component can carry it.
	Endpoint       string
	EndpointID     string
	Outpost        string
	Driver         string
	IssuerID       string
	Issuer         string
	CausedEventID  *int64
	SettledEventID *int64
	// RelationshipType and RelationshipID are the relationship it was sent
	// through (#3633), empty for the component's own command. ViaID and Via
	// are the component that sends it. Once that one is deleted, ViaID is
	// empty and Via keeps its name.
	RelationshipType string
	RelationshipID   string
	ViaID            string
	Via              string
	ViaLabel         string
	// ViaHidden is a command whose sending component the reader may not read, or
	// one deleted since when the reader does not read every component. It is named by Via and ViaLabel, and the read selects
	// nothing else of it (#3869): not its id, the relationship, the endpoint,
	// outpost and driver that carry the command, or its answer.
	ViaHidden bool
}

// What a command says in place of an error or a reason that quotes a sending
// component its reader may not read.
const (
	hiddenViaError  = "it could not be sent"
	hiddenViaReason = "it was sent through a component you may not read, so what that component answered is not shown"
	// A power cycle is decided by the PDU's or switch's own reading.
	hiddenSettledReason   = "the reading that confirmed it is not shown"
	hiddenUnsettledReason = "the reading that decided it is not shown"
)

// CommandFilter narrows a component's command history: by recorded status,
// by when the command was issued (inclusive bounds), and a page size.
type CommandFilter struct {
	Status string
	Since  *time.Time
	Until  *time.Time
	Limit  int
}

// CommandPhase is where a command sits: its status once terminal; while
// issued, queued until an outpost takes it (when one can), then delivered or
// awaiting the reply (by how it settles) until its report lands, then
// awaiting the observation that settles it. A command no endpoint can carry
// is awaiting observation from its issue: no outpost will take it, and only a
// sample of its target (a push, a poll) can settle it. A fire-and-forget
// command (mode none) has no observation to wait on: it is queued until an outpost
// takes it, even when none can (its delivery window then times it out), and
// delivered until its report decides it (#1630). Pure.
func CommandPhase(status, mode string, delivered, executed, deliverable bool) string {
	if status != "issued" {
		return status
	}
	if mode == SettleModeNone {
		if delivered || executed {
			return PhaseDelivered
		}
		return PhaseQueued
	}
	switch {
	case executed || !deliverable:
		return PhaseAwaitingObservation
	case !delivered:
		return PhaseQueued
	case mode == SettleModeReply:
		return PhaseAwaitingReply
	default:
		return PhaseDelivered
	}
}

// SettleModeOf is how a command settles under its binding: reply when the
// binding settles from the response, else observation for a command that
// sets a value, else none. A nil binding (no driver carries it) settles on
// observation. Pure.
func SettleModeOf(b *driver.CommandBinding, settleable bool) string {
	if !settleable {
		return SettleModeNone
	}
	if b != nil && b.Settle != nil && b.Settle.From == driver.SettleFromResponse {
		return SettleModeReply
	}
	return SettleModeObservation
}

// commandRideSQL is the endpoint a command rides, as a lateral subquery over
// command c and command_type ct: the endpoint an outpost took it over, else the
// endpoint PendingOutpostCommands would pick (the first, by name, of the
// component's endpoints whose driver binds the type, or, for a command sent
// through a managing component, of that component's endpoints whose driver can
// send it, #3633). One row or none.
var commandRideSQL = `left join lateral (
		select e.id, e.name, pl.outpost_id, e.transport, e.driver_id from endpoint e
		join lateral endpoint_placement_for(array[e.id]) pl on pl.endpoint_id = e.id
		where e.id = c.dispatched_endpoint_id
		union all
		select cand.id, cand.name, pl.outpost_id, cand.transport, cand.driver_id from (
			select e.id, e.name, e.transport, e.driver_id from endpoint e join driver dr on dr.id = e.driver_id
			` + commandRouteJoins + `
			where c.dispatched_endpoint_id is null and c.owner_kind = 'component' and e.component = ` + carrierSQL + `
			  and ` + carriesSQL("dr.spec") + `
			order by e.name limit 1) cand
		join lateral endpoint_placement_for(array[cand.id]) pl on pl.endpoint_id = cand.id
		limit 1
	) ride on true`

// commandReadCols is the read shape, in the order scanCommandRecord reads it.
// The two intended-value subselects order by id, insertion order (#712): an
// intended row's ts is the database's now at the command's open, never a
// caller's (see latestIntendedSQL). What belongs to the sending component is
// selected only where sender.open says the reader may read it. The driver's id
// and spec are read for every row, to work out how the command settles, and
// never leave this file.
var commandReadCols = `c.id, c.ts, c.component_id::text, comp.name, ct.name, c.instance, c.params, c.status,
	c.dispatched_at, c.first_dispatched_at, c.delivery_count, c.executed_at, c.settled_at, case when sender.open or coalesce(c.exec_error, '') = '' then coalesce(c.exec_error, '') else '` + hiddenViaError + `' end,
	case when sender.open then c.reply end,
	case when not sender.open and c.relationship_type = 'connection' and c.settled_by = '` + SettledByObservation + `'
		then case when c.status = 'settled' then '` + hiddenSettledReason + `' else '` + hiddenUnsettledReason + `' end
		when sender.open or coalesce(c.reason, '') = '' or c.settled_by in ('` + SettledByObservation + `', '` + SettledByCheck + `') then coalesce(c.reason, '') else '` + hiddenViaReason + `' end,
	coalesce(c.settled_by, ''),
	case when sender.open or c.relationship_type is distinct from 'connection' then c.observed_value end,
	case when sender.open or c.relationship_type is distinct from 'connection' then c.observed_at end, c.caused_event_id, c.settled_event_id,
	coalesce(c.actor::text, ''), ` + userIdentCols("c.actor") + `,
	ct.settle_window_seconds, coalesce(pt.name, ''), coalesce(mt.name, ''),
	(select pr.value from property pr where pr.command_id = c.id and pr.provenance = 'intended' order by pr.id desc limit 1),
	(select m.value from metric_declared m where m.command_id = c.id order by m.id desc limit 1),
	ride.id is not null, case when sender.open then coalesce(ride.id::text, '') else '' end, case when sender.open then coalesce(ride.name, '') else '' end,
	case when sender.open then coalesce(` + collectorNameSQL("ride.outpost_id", "ride.transport") + `, '') else '' end,
	case when sender.open then coalesce(drv.name, '') else '' end, coalesce(drv.id::text, ''), drv.spec,
	coalesce(c.relationship_type, ''), case when sender.open then coalesce(c.relationship_id::text, '') else '' end,
	case when sender.open then coalesce(via.id::text, '') else '' end, coalesce(via.name, c.via_name, ''), coalesce(via.label, case when via.id is null then c.via_label end, ''), not sender.open,
	coalesce(route_key.name, '')`

// commandReadFrom joins what the read shape needs. sender.open is whether the
// reader may read the component that sent the command: true for a component's
// own command, and by pred over the sending component's id for one sent
// through another. It is worked out once for each command (offset 0).
func commandReadFrom(pred func(col string) string) string {
	return `from command c
	join command_type ct on ct.id = c.command_type_id
	join component comp on comp.id = c.component_id
	left join property_type pt on pt.id = ct.target_property_type_id
	left join metric_type mt on mt.id = ct.target_metric_type_id
	` + commandRideSQL + `
	left join driver drv on drv.id = ride.driver_id
	left join component via on via.id = c.via_component_id
	cross join lateral (select c.relationship_type is null or coalesce(` + pred(`via.id`) + `, false) as open offset 0) sender
	left join manages_relationship route on route.id = c.relationship_id
	left join property_type route_key on route_key.id = route.key_id`
}

// commandSelect opens a read of commands for a reader whose component:read set
// is read, its filter bound from $first, with the binds to append.
func commandSelect(read scope.Set, first int) (sql string, args []any, err error) {
	if err := checkScopeWiring(read, "component"); err != nil {
		return "", nil, err
	}
	f := newReadFilter(componentTable, read, first)
	return f.With + ` select ` + commandReadCols + ` ` + commandReadFrom(f.Pred), f.Args, nil
}

// specCache parses each driver spec once per read.
type specCache map[string]*driver.Spec

func (sc specCache) spec(driverID string, raw []byte) *driver.Spec {
	if driverID == "" || len(raw) == 0 {
		return nil
	}
	sp, seen := sc[driverID]
	if !seen {
		parsed, err := driver.Parse(raw)
		if err != nil {
			parsed = nil // a stored spec is validated at write; read nothing from corruption
		}
		sc[driverID], sp = parsed, parsed
	}
	return sp
}

func scanCommandRecord(row pgx.Row, specs specCache) (*CommandRecord, error) {
	var (
		r                              CommandRecord
		username, service, outpostName *string
		intendedProp                   []byte
		intendedMetric                 *float64
		propTarget, metricTarget       string
		spec                           []byte
		routeKey                       string
		carried                        bool
		driverID                       string
	)
	if err := row.Scan(&r.ID, &r.IssuedAt, &r.ComponentID, &r.Component, &r.CommandType, &r.Instance, &r.Params, &r.Status,
		&r.DeliveredAt, &r.FirstDeliveredAt, &r.DeliveryCount, &r.ExecutedAt, &r.SettledAt, &r.ExecError, &r.Reply, &r.Reason,
		&r.SettledBy, &r.ObservedValue, &r.ObservedAt, &r.CausedEventID, &r.SettledEventID,
		&r.IssuerID, &username, &service, &outpostName,
		&r.SettleWindowSeconds, &propTarget, &metricTarget, &intendedProp, &intendedMetric,
		&carried, &r.EndpointID, &r.Endpoint, &r.Outpost, &r.Driver, &driverID, &spec,
		&r.RelationshipType, &r.RelationshipID, &r.ViaID, &r.Via, &r.ViaLabel, &r.ViaHidden, &routeKey); err != nil {
		return nil, err
	}
	r.Issuer = userIdent(username, service, outpostName)
	// A row stored before replies were masked carries its execution error as
	// the outpost reported it; the labeled-pair pass runs on every read, a
	// no-op on text already masked.
	r.ExecError = redact.Keyed(r.ExecError)
	if r.Reply != nil {
		masked := redact.Keyed(*r.Reply)
		r.Reply = &masked
	}
	switch {
	case propTarget != "":
		r.TargetKind, r.Target = "property", propTarget
	case metricTarget != "":
		r.TargetKind, r.Target = "metric", metricTarget
	}
	switch {
	case len(intendedProp) > 0 && string(intendedProp) != "null":
		r.Intended = copyRaw(intendedProp)
	case intendedMetric != nil:
		r.Intended = json.RawMessage(strconv.FormatFloat(*intendedMetric, 'g', -1, 64))
	}
	var binding *driver.CommandBinding
	if sp := specs.spec(driverID, spec); sp != nil {
		if binding = ownBinding(sp, r.CommandType); r.RelationshipType == relationship.TypeConnection {
			binding = supplyBinding(sp, r.CommandType)
		} else if r.RelationshipType != "" {
			_, binding = sp.Managed(routeKey, r.CommandType, r.Target)
		}
	}
	r.SettleMode = SettleModeOf(binding, r.TargetKind != "" && r.Intended != nil)
	r.Deadline = r.IssuedAt.Add(time.Duration(r.SettleWindowSeconds) * time.Second)
	if r.SettleMode == SettleModeNone {
		r.Deadline = r.IssuedAt.Add(CommandDeliveryWindow)
	}
	r.Phase = CommandPhase(r.Status, r.SettleMode, r.DeliveredAt != nil, r.ExecutedAt != nil, carried)
	return &r, nil
}

// GetComponentCommand reads one command on a component, whole.
//
// componentID is RESOLVED, and this takes no scope, on the same contract as
// ListAlarms: the route resolves the component through the caller's read
// sets (the 404 versus 403 split) and binds it by id, and the command is
// then read only under that component, so a command id that belongs to
// another component is ErrCommandNotFound, the refusal an out-of-scope
// component gets. A command id is never a way around the component's scope.
//
// read is the caller's component:read set. It decides one thing: what the
// command says of the component that sent it (ViaHidden).
func (p *PG) GetComponentCommand(ctx context.Context, componentID string, id int64, read scope.Set) (*CommandRecord, error) {
	sel, scoped, err := commandSelect(read, 3)
	if err != nil {
		return nil, err
	}
	row := p.pool.QueryRow(ctx, sel+`
		where c.owner_kind = 'component' and c.component_id = $1 and c.id = $2`, append([]any{componentID, id}, scoped...)...)
	rec, err := scanCommandRecord(row, specCache{})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrCommandNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("storage: read command %d: %w", id, err)
	}
	if rec.Outpost, err = p.queuedCollectorName(ctx, rec.Outpost, rec.DeliveredAt != nil); err != nil {
		return nil, err
	}
	return rec, nil
}

// ListComponentCommands reads a component's command history, newest first,
// narrowed by f. It lists commands by their own ts: a history, not a series'
// current row, so the insertion-order rule of #712 does not apply. componentID
// is RESOLVED, and read is, as for GetComponentCommand. A limit outside 1..MaxCommandListLimit reads DefaultCommandListLimit or the
// ceiling.
func (p *PG) ListComponentCommands(ctx context.Context, componentID string, f CommandFilter, read scope.Set) ([]CommandRecord, error) {
	limit := f.Limit
	switch {
	case limit <= 0:
		limit = DefaultCommandListLimit
	case limit > MaxCommandListLimit:
		limit = MaxCommandListLimit
	}
	sel, scoped, err := commandSelect(read, 6)
	if err != nil {
		return nil, err
	}
	rows, err := p.pool.Query(ctx, sel+`
		where c.owner_kind = 'component' and c.component_id = $1
		  and ($2 = '' or c.status = $2)
		  and ($3::timestamptz is null or c.ts >= $3)
		  and ($4::timestamptz is null or c.ts <= $4)
		order by c.ts desc, c.id desc
		limit $5`, append([]any{componentID, f.Status, f.Since, f.Until, limit}, scoped...)...)
	if err != nil {
		return nil, fmt.Errorf("storage: list commands: %w", err)
	}
	defer rows.Close()
	specs := specCache{}
	out := []CommandRecord{}
	for rows.Next() {
		rec, err := scanCommandRecord(rows, specs)
		if err != nil {
			return nil, fmt.Errorf("storage: scan command: %w", err)
		}
		out = append(out, *rec)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	for i := range out {
		if out[i].Outpost, err = p.queuedCollectorName(ctx, out[i].Outpost, out[i].DeliveredAt != nil); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// storedText makes a component's text storable and servable as evidence:
// valid UTF-8 with no NUL (Postgres text holds neither), and cut at ReplyCap
// on a rune boundary, marked. Masking runs before this, on the whole text,
// so the cut can never split a credential out of a form the mask knows.
func storedText(s string) string {
	s = strings.ToValidUTF8(s, "�")
	s = strings.ReplaceAll(s, "\x00", "�")
	if len(s) <= ReplyCap {
		return s
	}
	cut := ReplyCap
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + " [truncated]"
}

// Withheld is what a component's text reads as when the server could not
// read the endpoint's secrets to mask it.
const Withheld = "[withheld: the endpoint's credentials could not be read to mask it]"

// endpointMask is the masker for what came back over an endpoint: every
// secret field the endpoint's driver inputs name (and a basic login's
// authorization value), in every form redact knows, then anything the text
// labels a credential. It fails closed: when the secrets cannot be read (no
// key provider, an envelope that will not open, a driver detached since the
// dispatch), the outpost that sent the text may still hold them, so every
// non-empty text is withheld rather than stored half-masked. A secret input
// that names nothing the component owns was delivered to the outpost as
// absence, so there is nothing of it to mask.
func (p *PG) endpointMask(ctx context.Context, q querier, endpointID string) func(string) string {
	secrets, err := p.endpointSecretValues(ctx, q, endpointID)
	if err != nil {
		slog.Warn("a command's reply is withheld: its endpoint's credentials could not be read to mask it",
			"facility", "command", "endpoint", endpointID, "error", err.Error())
		return func(s string) string {
			if s == "" {
				return s
			}
			return Withheld
		}
	}
	return func(s string) string { return redact.Text(s, secrets...) }
}

// endpointSecretValues unseals the secret fields an endpoint authenticates
// with, through the same lookup its outpost's worklist uses.
// An error is a secret that may exist and could not be read.
func (p *PG) endpointSecretValues(ctx context.Context, q querier, endpointID string) ([]string, error) {
	var spec, inputs []byte
	var componentID *string
	if err := q.QueryRow(ctx, `select d.spec, e.inputs, e.component::text from endpoint e join driver d on d.id = e.driver_id where e.id = $1`,
		endpointID).Scan(&spec, &inputs, &componentID); err != nil {
		return nil, fmt.Errorf("storage: the driver of endpoint %s: %w", endpointID, err)
	}
	refs, err := secretRefsOf(spec, inputs)
	if err != nil {
		return nil, err
	}
	if len(refs) == 0 {
		return nil, nil
	}
	if componentID == nil {
		return nil, fmt.Errorf("storage: endpoint %s names secrets but has no component", endpointID)
	}
	var out []string
	for _, ref := range refs {
		fields, shape, err := p.outpostSecretShaped(ctx, ref, *componentID)
		if errors.Is(err, ErrSecretNotFound) {
			continue // delivered to the outpost as absence: nothing of it to mask
		}
		if err != nil {
			return nil, err
		}
		for _, f := range shape.Fields {
			if f.Secret {
				out = append(out, fields[f.Name])
			}
		}
		out = append(out, redact.BasicAuth(fields["username"], fields["password"]))
	}
	return out, nil
}
