package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/hyperscaleav/omniglass/internal/collection/probekeys"
	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/jackc/pgx/v5"
)

// A command can reach a component through another one that manages it (#3633,
// Epic #3624): a UCC platform reboots a codec it lists, or sets its volume.
// The command stays the codec's: its row, its events, its hold and its value
// are all on the codec. The row also names the management relationship it goes
// through, and the component that sends it (the via component), whose outpost
// pulls it. How it is sent (which of the sender's own commands, with which
// params) is the sending driver's to say, and is read when it is delivered.

// CommandRouteRefusal is a command that would go through a managing component
// and may not: the caller cannot command that component (Forbidden), or the
// component cannot pass it on now. Reason is written for the person asking,
// and names the managing component only to someone who may read it.
type CommandRouteRefusal struct {
	Forbidden bool
	Reason    string
}

func (e *CommandRouteRefusal) Error() string { return "storage: command refused: " + e.Reason }

// CommandRouteScopes is what the caller may do to a managing component: a
// command that goes through one needs command:issue on it as well as on the
// component it is for, and component:read to be told its name.
type CommandRouteScopes struct{ ComponentRead, CommandIssue scope.Set }

// commandRoute is the relationship one command goes through and what it acts on.
type commandRoute struct {
	relationshipType, relationshipID string
	targetKind, targetID             string
	targetInstance                   string
	viaID                            string
}

// columns is the route as the command row stores it, all null for none.
func (r *commandRoute) columns() [6]any {
	if r == nil {
		return [6]any{}
	}
	var instance any
	if r.targetInstance != "" {
		instance = r.targetInstance
	}
	return [6]any{r.relationshipType, r.relationshipID, r.targetKind, r.targetID, instance, r.viaID}
}

// IssueComponentCommand issues a command to a component the way it can be
// sent: the component's own command while its own polls are up, else the one a
// component that manages it can send for it, else the component's own again (it
// waits in the queue, and times out with the reason). componentID is resolved,
// and the caller's command:issue on it already checked, as for IssueCommand;
// sc is checked here against the managing component.
func (p *PG) IssueComponentCommand(ctx context.Context, actorID, componentID, commandType, instance string, value, params json.RawMessage, sc CommandRouteScopes) (*Command, error) {
	ct, err := p.GetCommandType(ctx, commandType)
	if err != nil {
		return nil, err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin issue component command: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	m, err := p.chooseManager(ctx, tx, ct, componentID, sc)
	if err != nil {
		return nil, err
	}
	if m == nil || m.sends.CommandType != ct.Name {
		if err := checkCommandParams(ct, params); err != nil {
			return nil, err
		}
	}
	in, err := newCommandIssue(ct, instance, value, params)
	if err != nil {
		return nil, err
	}
	if m != nil {
		if err := checkManagedParams(ctx, tx, m, ct, in); err != nil {
			return nil, err
		}
		in.route = &commandRoute{relationshipType: relationship.TypeManagement, relationshipID: m.relationshipID,
			targetKind: "component", targetID: componentID, targetInstance: in.instance, viaID: m.id}
	}
	cmd, err := p.recordIssue(ctx, tx, actorID, "component", componentID, in)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit issue component command: %w", err)
	}
	return cmd, nil
}

// commandManager is a live management relationship a command could go through:
// the managing component, the instance the managed one is on, and how its
// driver sends the command.
type commandManager struct {
	relationshipID, id, name string
	instance, key, keyID     string
	endpoint, reach          string
	how                      driver.ManagedCommand
	sends                    driver.CommandBinding
}

// chooseManager is the managing component a command to componentID goes
// through, nil for the component's own command. The permission on a manager is
// checked before anything about it is read out, so a refusal tells a caller
// who cannot read the manager nothing about it. Of several managers the oldest
// relationship that the caller may use and that can pass the command on wins;
// with none, the refusal is the first usable one's.
func (p *PG) chooseManager(ctx context.Context, tx pgx.Tx, ct *CommandType, componentID string, sc CommandRouteScopes) (*commandManager, error) {
	ownUp, err := ownCommandUp(ctx, tx, ct.Name, componentID)
	if err != nil || ownUp {
		return nil, err
	}
	managers, err := managersFor(ctx, tx, ct, componentID)
	if err != nil || len(managers) == 0 {
		return nil, err
	}
	ids := make([]string, len(managers))
	for i, m := range managers {
		ids[i] = m.id
	}
	readable, err := inScopeIDs(ctx, tx, componentTable, ids, sc.ComponentRead)
	if err != nil {
		return nil, err
	}
	issuable, err := inScopeIDs(ctx, tx, componentTable, ids, sc.CommandIssue)
	if err != nil {
		return nil, err
	}
	var forbidden, blocked *CommandRouteRefusal
	for i := range managers {
		m := &managers[i]
		if !readable[m.id] || !issuable[m.id] {
			if readable[m.id] {
				forbidden = &CommandRouteRefusal{Forbidden: true, Reason: fmt.Sprintf("this command goes through %s, which you may not send commands to", m.name)}
			} else if forbidden == nil {
				forbidden = &CommandRouteRefusal{Forbidden: true, Reason: "this command goes through another component, which you may not send commands to"}
			}
			continue
		}
		why, err := managerBlocked(ctx, tx, m)
		if err != nil {
			return nil, err
		}
		if why == "" {
			return m, nil
		}
		if blocked == nil {
			blocked = &CommandRouteRefusal{Reason: why}
		}
	}
	if blocked != nil {
		return nil, blocked
	}
	return nil, forbidden
}

// latestReachSQL is an endpoint's newest own up or down reading (component
// and name SQL expressions), null with none.
func latestReachSQL(component, name string) string {
	return `(select pr.value #>> '{}' from property pr
		where pr.owner_kind = 'component' and pr.component_id = ` + component + ` and pr.instance = ` + name + ` and pr.provenance = 'observed'
		  and pr.property_type_id = (select id from property_type where namespace = 'builtin' and name = '` + probekeys.EndpointReachable + `')
		order by pr.ts desc, pr.id desc limit 1)`
}

// ownCommandUp reports whether the component can take the command itself now:
// the endpoint that would carry it (the first by name whose driver has the
// command, the pull's pick) last read up.
func ownCommandUp(ctx context.Context, q querier, commandType, componentID string) (bool, error) {
	var up bool
	err := q.QueryRow(ctx, `select coalesce(`+latestReachSQL("e.component", "e.name")+` = 'up', false)
		from endpoint e join driver dr on dr.id = e.driver_id
		where e.component = $1::uuid and `+ownBindingSQL("dr.spec", "$2::text")+`
		order by e.name limit 1`, componentID, commandType).Scan(&up)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("storage: can %s take %s itself: %w", componentID, commandType, err)
	}
	return up, nil
}

// ownBindingSQL is whether a driver spec has a command of its own for a
// command type (SQL expressions).
func ownBindingSQL(spec, commandType string) string {
	return `jsonb_path_exists(` + spec + `, '$.commands[*] ? (@.command_type == $ct)', jsonb_build_object('ct', ` + commandType + `))`
}

// managesBindingSQL is whether a driver spec can send a command type to a
// component it manages (driver.Spec.Managed in SQL): a management entry on
// the relationship's key (empty on a port) with an operation for the type, or
// a declared value write of the key it sets. Every argument is a SQL
// expression; target may be null.
func managesBindingSQL(spec, key, commandType, target string) string {
	return `exists (select 1 from jsonb_array_elements(case when jsonb_typeof(` + spec + `->'provides') = 'array' then ` + spec + `->'provides' else '[]'::jsonb end) pv
		where pv->>'type' = '` + relationship.TypeManagement + `' and coalesce(pv->'record_key'->>'key', '') = coalesce(` + key + `, '')
		  and (pv->'operations' ? ` + commandType + ` or pv->'declared_value_writes' ? ` + target + `))`
}

// commandTargetSQL is the key a command type (aliased ct) sets, null for
// none, over commandTargetJoins.
const commandTargetSQL = `coalesce(tp.name, tm.name)`
const commandTargetJoins = `left join property_type tp on tp.id = ct.target_property_type_id
		left join metric_type tm on tm.id = ct.target_metric_type_id`

// managersFor reads the live management relationships that could carry the
// command to the component, oldest first, each with the one endpoint that
// would (the first by name, the pull's pick). It share-locks each
// relationship, so none ends between this read and the command's insert.
func managersFor(ctx context.Context, tx pgx.Tx, ct *CommandType, componentID string) ([]commandManager, error) {
	rows, err := tx.Query(ctx, `
		select r.id::text, up.id::text, up.name, r.upstream_instance, coalesce(k.name, ''), coalesce(r.key_id::text, ''),
			e.name, e.spec, coalesce(`+latestReachSQL("up.id", "e.name")+`, '')
		from management_relationship r
		join component up on up.id = r.upstream_component_id
		left join property_type k on k.id = r.key_id
		join lateral (select ep.name, dr.spec from endpoint ep join driver dr on dr.id = ep.driver_id
			where ep.component = up.id and `+managesBindingSQL("dr.spec", "k.name", "$2::text", "$3::text")+`
			order by ep.name limit 1) e on true
		where r.downstream_component_id = $1::uuid and r.ended_at is null
		order by r.created_at, r.id
		for share of r`, componentID, ct.Name, targetKey(ct))
	if err != nil {
		return nil, fmt.Errorf("storage: what manages %s: %w", componentID, err)
	}
	defer rows.Close()
	var out []commandManager
	for rows.Next() {
		var m commandManager
		var spec []byte
		if err := rows.Scan(&m.relationshipID, &m.id, &m.name, &m.instance, &m.key, &m.keyID, &m.endpoint, &spec, &m.reach); err != nil {
			return nil, fmt.Errorf("storage: scan what manages %s: %w", componentID, err)
		}
		sp, err := driver.Parse(spec)
		if err != nil {
			continue // a stored spec is validated at write; skip corruption
		}
		how, sends := sp.Managed(m.key, ct.Name, targetKey(ct))
		if sends == nil {
			continue
		}
		m.how, m.sends = *how, *sends
		out = append(out, m)
	}
	return out, rows.Err()
}

// managerBlocked is why a managing component cannot pass a command on now, as
// the caller reads it; empty when it can.
func managerBlocked(ctx context.Context, q querier, m *commandManager) (string, error) {
	var out bool
	if err := q.QueryRow(ctx, `select exists (select 1 from alarm a join severity_level l on l.name = a.severity
		where a.component_id = $1::uuid and a.cleared_at is null and l.health_effect = 'outage')`, m.id).Scan(&out); err != nil {
		return "", fmt.Errorf("storage: is %s down: %w", m.name, err)
	}
	if out {
		return fmt.Sprintf("%s manages this component and has an open outage alarm, so it cannot pass the command on", m.name), nil
	}
	if m.reach == "down" {
		return fmt.Sprintf("%s manages this component and is not answering on %s, so it cannot pass the command on", m.name, m.endpoint), nil
	}
	presence, err := managedInstancePresence(ctx, q, m.id, m.keyID, m.instance)
	if err != nil {
		return "", err
	}
	switch presence {
	case presenceNeverReported:
		return fmt.Sprintf("%s manages this component as %s, which it has never reported, so it cannot pass the command on", m.name, m.instance), nil
	case presenceEnded:
		return fmt.Sprintf("%s manages this component as %s, which has ended there, so it cannot pass the command on", m.name, m.instance), nil
	}
	return "", nil
}

// What an upstream says about an instance it lists.
const (
	presenceLive          = "live"
	presenceMissing       = "missing"
	presenceEnded         = "ended"
	presenceNeverReported = "never_reported"
	presenceUnknown       = "unknown"
)

// managedInstancePresence is the presence of the instance a management
// relationship is on (a record by its key, or a port, keyID then empty): the
// observation relationship on the same record says it, live over ended; else
// an identity binding that has brought a value in; else the upstream's table
// rows; else never reported for a bound identity with no value, and unknown
// when nothing lists it. The identity binding arm is here only until bindings
// become observation relationships.
func managedInstancePresence(ctx context.Context, q querier, upstreamID, keyID, instance string) (string, error) {
	var presence string
	err := q.QueryRow(ctx, `
		with observed as (
			select r.ended_at, l.last_reported_at from observation_relationship r
			left join observation_relationship_live l on l.relationship_id = r.id
			where r.upstream_component_id = $1::uuid and r.key_id = nullif($2, '')::uuid and r.value = $3),
		bound as (
			select coalesce(b.component_id, b.system_id) as owner from identity_binding b
			where b.observed_by_id = $1::uuid and b.property_type_id = nullif($2, '')::uuid and b.value = $3),
		listed as (
			select ti.ended_at, ti.missing_since from endpoint e join table_instance ti on ti.endpoint_id = e.id
			where e.component = $1::uuid and ti.instance = $3)
		select case
			when exists (select 1 from observed where ended_at is null and last_reported_at is not null) then '`+presenceLive+`'
			when exists (select 1 from observed where ended_at is null) then '`+presenceNeverReported+`'
			when exists (select 1 from observed) then '`+presenceEnded+`'
			when exists (select 1 from bound where exists (select 1 from property_observed o where o.owner_id = bound.owner and o.observer like $1::text || '/%')
				or exists (select 1 from metric_series s where s.owner_id = bound.owner and s.observed_by_id = $1::uuid)) then '`+presenceLive+`'
			when exists (select 1 from listed where ended_at is null and missing_since is null) then '`+presenceLive+`'
			when exists (select 1 from listed where ended_at is null) then '`+presenceMissing+`'
			when exists (select 1 from listed) then '`+presenceEnded+`'
			when exists (select 1 from bound) then '`+presenceNeverReported+`'
			else '`+presenceUnknown+`' end`, upstreamID, keyID, instance).Scan(&presence)
	if err != nil {
		return "", fmt.Errorf("storage: is %s reported: %w", instance, err)
	}
	return presence, nil
}

// checkManagedParams holds the params the managing component's own command
// would carry to that command's schema, so one it cannot send is refused at
// the door.
func checkManagedParams(ctx context.Context, q querier, m *commandManager, ct *CommandType, in *commandIssue) error {
	sent, err := scanCommandType(q.QueryRow(ctx, `select `+commandTypeCols+` from `+refRows("command_type", m.sends.CommandType)+` command_type where `+catalogRefCol(m.sends.CommandType)+` = $1`, m.sends.CommandType))
	if err != nil {
		return fmt.Errorf("storage: command type %s: %w", m.sends.CommandType, err)
	}
	for name, v := range m.how.ArgsFor(m.instance) {
		if given, ok := paramsMap(in.params)[name]; ok {
			raw, _ := json.Marshal(given)
			if !bytes.Equal(raw, v) {
				return fmt.Errorf("%w: %q is set by the component that manages this one; leave it out", ErrCommandParamsInvalid, name)
			}
		}
	}
	params, err := managedParams(m.how, m.instance, in.params, ct.ValueParam, sent.ValueParam, in.value)
	if err != nil {
		return err
	}
	return checkCommandParams(sent, params)
}

// managedParams is what the managing component's own command carries: the
// params the caller sent, with the intended value under the name that command
// reads it by, and the driver's own arguments for the instance over them. Pure.
func managedParams(how driver.ManagedCommand, instance string, params json.RawMessage, askedValueParam, sentValueParam string, value json.RawMessage) (json.RawMessage, error) {
	out := paramsMap(params)
	if out == nil {
		out = map[string]any{}
	}
	if askedValueParam != "" {
		delete(out, askedValueParam)
	}
	if sentValueParam != "" && len(bytes.TrimSpace(value)) > 0 {
		out[sentValueParam] = value
	}
	for name, v := range how.ArgsFor(instance) {
		out[name] = v
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return nil, fmt.Errorf("storage: params for %s: %w", how.Command, err)
	}
	return raw, nil
}

// A routed command's value is confirmed by the component's own collection, or
// by what the sending component reports about it, and by no other observer.
// Its series (commandSeriesSQL) says so: ~<via component>/<instance>, the via
// component empty once it is deleted.
const routedSeriesSQL = `'~' || coalesce(c.via_component_id::text, '') || '/' || c.instance`

// routedSeries reads a series routedSeriesSQL names; false for any other.
func routedSeries(series string) (via, instance string, ok bool) {
	rest, ok := strings.CutPrefix(series, "~")
	if !ok {
		return "", "", false
	}
	via, instance, ok = strings.Cut(rest, "/")
	if !ok || (via != "" && !isUUID(via)) {
		return "", "", false
	}
	return via, instance, true
}

// confirmingValue is the observation a routed command is settled on: of the
// live values at its instance that the component's own collection or the
// sending component brought in, the newest that agrees with the intended
// value, else the newest. values is newest first. Pure.
func confirmingValue(intended *CurrentValue, values []CurrentValue, via, instance string) *CurrentValue {
	var seen []CurrentValue
	for _, v := range values {
		if v.Instance == instance && (v.observedBy == "" || v.observedBy == via) {
			seen = append(seen, v)
		}
	}
	return agreeingValue(intended, seen)
}
