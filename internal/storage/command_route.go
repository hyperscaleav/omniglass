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
// are all on the codec. The row also names the manages relationship it goes
// through, and the component that sends it (the via component), whose outpost
// pulls it. How it is sent (which of the sender's own commands, with which
// params) is the sending driver's to say, and is read when it is delivered.

// CommandRouteRefusal is a command that would go through a managing component
// and may not: the link to it stands on a value someone typed or pushed and the caller
// may not command the managing component (Forbidden), or the managing
// component cannot pass it on now. Reason is written for the person asking. It
// names the managing component by its name alone, since the caller may not be
// able to read it (#3889).
type CommandRouteRefusal struct {
	Forbidden bool
	Reason    string
}

func (e *CommandRouteRefusal) Error() string { return "storage: command refused: " + e.Reason }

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
// and the caller's command:issue on it already checked, as for IssueCommand.
// That is the whole check when the link to the manager stands on the
// component's own word: a command the component hands to its manager is the
// component's, so the caller needs nothing on the manager (#3889). A link a
// match made from a value someone typed or pushed is the one case that also
// needs managerIssue, the caller's command:issue, to reach the manager:
// whoever may edit or push to the component could have set it to point the
// platform at a device of someone else's.
func (p *PG) IssueComponentCommand(ctx context.Context, actorID, componentID, commandType, instance string, value, params json.RawMessage, managerIssue scope.Set) (*Command, error) {
	ct, err := p.GetCommandType(ctx, commandType)
	if err != nil {
		return nil, err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin issue component command: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	m, err := p.chooseManager(ctx, tx, ct, componentID, managerIssue)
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
		in.route = &commandRoute{relationshipType: relationship.TypeManages, relationshipID: m.relationshipID,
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

// commandManager is a live manages relationship a command could go through:
// the managing component, the instance the managed one is on, how its driver
// sends the command, and whether the link stands on the component's own word
// (made by hand, or by a match on a value the component's own outpost read).
type commandManager struct {
	relationshipID, id, name string
	instance, key, keyID     string
	reach                    string
	ownWord                  bool
	how                      driver.ManagedCommand
	sends                    driver.CommandBinding
}

// chooseManager is the managing component a command to componentID goes
// through, nil for the component's own command. It asks nothing of the
// caller's grants on a manager whose link stands on the component's own word
// (#3889); one that stands on a value someone typed or pushed needs managerIssue to
// reach it. Of several managers the oldest relationship the caller may use
// and that can pass the command on wins; with none, the refusal is the oldest
// usable one's, else the oldest forbidden one's.
func (p *PG) chooseManager(ctx context.Context, tx pgx.Tx, ct *CommandType, componentID string, managerIssue scope.Set) (*commandManager, error) {
	ownUp, err := ownCommandUp(ctx, tx, ct.Name, componentID)
	if err != nil || ownUp {
		return nil, err
	}
	managers, err := managersFor(ctx, tx, ct, componentID)
	if err != nil {
		return nil, err
	}
	var typed []string
	for _, m := range managers {
		if !m.ownWord {
			typed = append(typed, m.id)
		}
	}
	issuable := map[string]bool{}
	if len(typed) > 0 {
		if issuable, err = inScopeIDs(ctx, tx, componentTable, typed, managerIssue); err != nil {
			return nil, err
		}
	}
	var forbidden, blocked *CommandRouteRefusal
	for i := range managers {
		m := &managers[i]
		if !m.ownWord && !issuable[m.id] {
			if forbidden == nil {
				forbidden = &CommandRouteRefusal{Forbidden: true, Reason: fmt.Sprintf("%s manages this component only because of a value someone typed or pushed for it, "+
					"so a command through %s needs your permission to send commands to %s too", m.name, m.name, m.name)}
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
	if forbidden != nil {
		return nil, forbidden
	}
	return nil, nil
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
// component it manages (driver.Spec.Managed in SQL): a manages entry for a
// component on the relationship's key with an operation for the type, or a
// declared value write of the key it sets. Every argument is a SQL
// expression; target may be null.
func managesBindingSQL(spec, key, commandType, target string) string {
	return `exists (select 1 from jsonb_array_elements(case when jsonb_typeof(` + spec + `->'provides') = 'array' then ` + spec + `->'provides' else '[]'::jsonb end) pv
		where pv->>'type' = '` + relationship.TypeManages + `' and pv->>'for' = '` + relationship.KindComponent + `' and pv->'record_key'->>'key' = ` + key + `
		  and (pv->'operations' ? ` + commandType + ` or pv->'declared_value_writes' ? ` + target + `))`
}

// commandTargetSQL is the key a command type (aliased ct) sets, null for
// none, over commandTargetJoins.
const commandTargetSQL = `coalesce(tp.name, tm.name)`
const commandTargetJoins = `left join property_type tp on tp.id = ct.target_property_type_id
		left join metric_type tm on tm.id = ct.target_metric_type_id`

// managersFor reads the live manages relationships that could carry the
// command to the component, oldest first, each with the one endpoint that
// would (the first by name, the pull's pick). It share-locks each
// relationship, so none ends between this read and the command's insert.
//
// A link stands on the component's own word when no match made it (a person
// who may update both ends made it by hand), or when the component's own
// outpost read a value the record says on a compared field from its endpoint
// (match_value.polled). Any other link a match made stands on a value a person
// typed on the component, one pushed for it to /telemetry:push, or one another
// service sent, and any of them could point the platform at a device that is
// not this one.
func managersFor(ctx context.Context, tx pgx.Tx, ct *CommandType, componentID string) ([]commandManager, error) {
	rows, err := tx.Query(ctx, `
		select r.id::text, up.id::text, up.name, r.upstream_instance, k.name, r.key_id::text,
			e.spec, coalesce(`+latestReachSQL("up.id", "e.name")+`, ''),
			not exists (select 1 from manages_match mm where mm.relationship_id = r.id)
			or exists (select 1 from service_record_field f
				join match_value v on v.key_id = f.field_key_id and v.value = f.said_value
				where f.service_id = r.upstream_component_id and f.key_id = r.key_id and f.value = r.value and f.compared
				  and v.owner_id = r.downstream_component_id and not v.declared and v.polled)
		from manages_relationship r
		join component up on up.id = r.upstream_component_id
		join property_type k on k.id = r.key_id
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
		if err := rows.Scan(&m.relationshipID, &m.id, &m.name, &m.instance, &m.key, &m.keyID, &spec, &m.reach, &m.ownWord); err != nil {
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

// managerBlocked is why a managing component cannot pass a command on now,
// empty when it can. It names the manager by its name and says nothing else of
// it (not its endpoint, nor the record it knows the component by), since the
// caller may not be able to read it (#3889).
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
		return fmt.Sprintf("%s manages this component and is not answering, so it cannot pass the command on", m.name), nil
	}
	presence, err := managedRecordPresence(ctx, q, m.relationshipID)
	if err != nil {
		return "", err
	}
	switch presence {
	case presenceNeverReported:
		return fmt.Sprintf("%s manages this component but has never reported it, so it cannot pass the command on", m.name), nil
	case presenceEnded:
		return fmt.Sprintf("%s no longer manages this component, so it cannot pass the command on", m.name), nil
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

// managedRecordPresence is the presence of the record a live manages
// relationship is on, as its own row says: live, missing or never reported.
func managedRecordPresence(ctx context.Context, q querier, relationshipID string) (string, error) {
	var presence string
	err := q.QueryRow(ctx, `select case when l.last_reported_at is null then '`+presenceNeverReported+`'
			when l.missing_since is not null then '`+presenceMissing+`' else '`+presenceLive+`' end
		from manages_relationship r left join manages_relationship_live l on l.relationship_id = r.id
		where r.id = $1::uuid`, relationshipID).Scan(&presence)
	if errors.Is(err, pgx.ErrNoRows) {
		return presenceEnded, nil
	}
	if err != nil {
		return "", fmt.Errorf("storage: is the record of %s reported: %w", relationshipID, err)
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
		if v.Instance == instance && (v.managedBy == "" || v.managedBy == via) {
			seen = append(seen, v)
		}
	}
	return agreeingValue(intended, seen)
}
