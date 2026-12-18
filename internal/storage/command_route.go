package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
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

// routeRelationshipsSQL is the live and ended relationships a command can go
// through, of both types, as one table: management (by record or port) and
// power (by outlet or port, no record key).
const routeRelationshipsSQL = `(select 'management' as type, id, upstream_component_id, upstream_instance, downstream_component_id, key_id, created_at, ended_at
		from management_relationship
	union all
	select 'power', id, upstream_component_id, upstream_instance, downstream_component_id, null::uuid, created_at, ended_at
		from power_relationship)`

// A power cycle's value is the upstream's: its intended row and its settle are
// on the outlet or port, not on the component that was asked. These are the
// series of a command (aliased c) as SQL: whose it is, and at what instance.
const (
	seriesKindSQL     = `(case when c.relationship_type = 'power' then 'component' else c.owner_kind end)`
	seriesInstanceSQL = `(case when c.relationship_type = 'power' then c.target_instance else c.instance end)`
)

// seriesOwnerSQL is the id of whose series command c is judged on, the owner's
// own column col or, for a power cycle, the upstream (the owner's own again
// once the upstream is deleted, so the cycle still times out).
func seriesOwnerSQL(col string) string {
	return `(case when c.relationship_type = 'power' then coalesce(c.via_component_id, c.` + col + `) else c.` + col + ` end)`
}

// issuedSeriesSQL is the issued commands of one series owner (the arguments
// $1 the owner kind, $2 its id, $3 the command type), each as its id and its
// series (commandSeriesSQL), in id order. It is two searches joined, not one
// search on seriesOwnerSQL: wrapping the owner column in a case would keep
// Postgres from using its index, and every settle would read every issued
// command of the type. Ordinary commands are found on their own column (and
// a power cycle whose upstream was deleted, which falls back to it); power
// cycles on via_component_id, through command_issued_power_via_idx. Each arm
// brings its own test of the rest: plain is the filter on an ordinary
// command and power the filter on a power cycle, either "" for none.
func issuedSeriesSQL(col, plain, power string) string {
	and := func(cond string) string {
		if cond == "" {
			return ""
		}
		return " and " + cond
	}
	return `select * from (
		select c.id, ` + commandSeriesSQL + ` from command c
		where c.status = 'issued' and c.owner_kind = $1 and c.` + col + ` = $2 and c.command_type_id = $3
		  and not (c.relationship_type = 'power' and c.via_component_id is not null)` + and(plain) + `
		union all
		select c.id, ` + commandSeriesSQL + ` from command c
		where c.status = 'issued' and c.relationship_type = 'power' and c.command_type_id = $3
		  and c.via_component_id = (select $2::uuid where $1::text = 'component')` + and(power) + `) series
		order by id`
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
		sent, merged, err := checkManagedParams(ctx, tx, m, ct, in)
		if err != nil {
			return nil, err
		}
		in.route = &commandRoute{relationshipType: m.relType, relationshipID: m.relationshipID,
			targetKind: "component", targetID: componentID, targetInstance: in.instance, viaID: m.id}
		if m.relType == relationship.TypePower {
			// The cycle's want is what the command that sends it wants: an
			// outlet or port on again after it was off. It is the upstream's
			// own series, at the outlet or port.
			if err := in.powerIntent(sent, merged, m); err != nil {
				return nil, err
			}
		}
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
	// relType is management or power; noun is what a power relationship's
	// instance is called ("outlet", "port").
	relType, noun            string
	relationshipID, id, name string
	// label is what a person reads the managing component as: its label, else its name.
	label                string
	instance, key, keyID string
	endpoint, reach      string
	how                  driver.ManagedCommand
	sends                driver.CommandBinding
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
	if err != nil {
		return nil, err
	}
	if len(managers) == 0 {
		return nil, noPowerRefusal(ctx, tx, ct, componentID)
	}
	if slices.ContainsFunc(managers, func(m commandManager) bool { return m.relType == relationship.TypePower }) {
		// Which supply to cut is not ours to guess, and this says nothing of
		// the ones it did not choose.
		if refusal, err := manySuppliesRefusal(ctx, tx, componentID); err != nil || refusal != nil {
			return nil, errOrRefusal(refusal, err)
		}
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
	// The power managers the caller may use are read out together, after the
	// permission check and not before it, by the one function the list of a
	// component's cycles uses too.
	var allowed []commandManager
	var allowedAt []int
	for i := range managers {
		if readable[managers[i].id] && issuable[managers[i].id] && managers[i].relType == relationship.TypePower {
			allowed, allowedAt = append(allowed, managers[i]), append(allowedAt, i)
		}
	}
	verdicts := map[int]powerVerdict{}
	if len(allowed) > 0 {
		vs, err := powerVerdicts(ctx, tx, ct, componentID, allowed, sc.ComponentRead)
		if err != nil {
			return nil, err
		}
		for j, i := range allowedAt {
			verdicts[i] = vs[j]
		}
	}
	for i := range managers {
		m := &managers[i]
		if !readable[m.id] || !issuable[m.id] {
			if readable[m.id] {
				forbidden = &CommandRouteRefusal{Forbidden: true, Reason: fmt.Sprintf("You may not send commands to %s, which this command goes through.", m.label)}
			} else if forbidden == nil {
				forbidden = &CommandRouteRefusal{Forbidden: true, Reason: "This command goes through another component. You may not send commands to it."}
			}
			continue
		}
		var why string
		if m.relType == relationship.TypePower {
			v := verdicts[i]
			if v.shared {
				return nil, &CommandRouteRefusal{Reason: v.why}
			}
			why = v.why
		} else {
			var err error
			if why, err = managerBlocked(ctx, tx, ct, m); err != nil {
				return nil, err
			}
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

// errOrRefusal is the error to return for a refusal or an error, a refusal
// never a typed nil.
func errOrRefusal(refusal *CommandRouteRefusal, err error) error {
	if err != nil {
		return err
	}
	return refusal
}

// manySuppliesRefusal is the refusal for a component with more than one live
// power relationship, nil otherwise. Which supply to cut is not for the server
// to guess.
func manySuppliesRefusal(ctx context.Context, q querier, componentID string) (*CommandRouteRefusal, error) {
	var live int
	if err := q.QueryRow(ctx, `select count(*) from power_relationship where downstream_component_id = $1::uuid and ended_at is null`, componentID).Scan(&live); err != nil {
		return nil, fmt.Errorf("storage: how many supplies feed %s: %w", componentID, err)
	}
	if live > 1 {
		return &CommandRouteRefusal{Reason: "This component has more than one power supply, so it cannot be power cycled from here yet."}, nil
	}
	return nil, nil
}

// powerVerdict is whether a power cycle can go through one feeding component
// now: why it cannot (empty when it can), and whether that is because the
// outlet or port also feeds something else, which ends the choice for good.
type powerVerdict struct {
	why    string
	shared bool
}

// powerVerdicts says, for each feeding component (a power manager the caller
// may use), why the cycle cannot go through it now: it has an outage alarm, its
// endpoint is down, the outlet or port was never reported or has ended, or it
// also feeds other components. It is the one place those are decided, for an
// issue (one manager) and for the list of a component's cycles (all of them),
// and it takes a fixed few statements however many managers there are.
// readable is the caller's component:read, which decides whom the shared-feed
// sentence names.
func powerVerdicts(ctx context.Context, q querier, ct *CommandType, componentID string, ms []commandManager, readable scope.Set) ([]powerVerdict, error) {
	ups, insts := make([]string, len(ms)), make([]string, len(ms))
	for i, m := range ms {
		ups[i], insts[i] = m.id, m.instance
	}
	out := make([]powerVerdict, len(ms))

	// Outage alarms, once for all of them.
	down := map[string]bool{}
	rows, err := q.Query(ctx, `select distinct a.component_id::text from alarm a join severity_level l on l.name = a.severity
		where a.component_id = any($1::uuid[]) and a.cleared_at is null and l.health_effect = 'outage'`, ups)
	if err != nil {
		return nil, fmt.Errorf("storage: which feeding components are down: %w", err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		down[id] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// What each says of its row. A cycle goes to a row the upstream has
	// reported, even one it now leaves out; the first complete read is no
	// reason to send one it has not.
	presence := make([]string, len(ms))
	prows, err := q.Query(ctx, `select a.n, case
			when count(ti.instance) = 0 then '`+presenceUnknown+`'
			when bool_or(ti.instance is not null and ti.ended_at is null and ti.missing_since is null) then '`+presenceLive+`'
			when bool_or(ti.instance is not null and ti.ended_at is null) then '`+presenceMissing+`'
			else '`+presenceEnded+`' end
		from unnest($1::uuid[], $2::text[]) with ordinality as a(up, inst, n)
		left join endpoint e on e.component = a.up
		left join table_instance ti on ti.endpoint_id = e.id and ti.instance = a.inst and `+tableEmitsKeySQL("e", "ti", "$3")+`
		group by a.n`, ups, insts, targetKey(ct))
	if err != nil {
		return nil, fmt.Errorf("storage: are the outlets listed: %w", err)
	}
	for prows.Next() {
		var n int
		var p string
		if err := prows.Scan(&n, &p); err != nil {
			prows.Close()
			return nil, err
		}
		presence[n-1] = p
	}
	prows.Close()
	if err := prows.Err(); err != nil {
		return nil, err
	}

	var ask []int
	for i, m := range ms {
		switch {
		case down[m.id]:
			out[i].why = fmt.Sprintf("%s powers this component and has an open outage alarm. It cannot cycle the power now.", capitalFirst(m.label))
		case m.reach == "down":
			out[i].why = fmt.Sprintf("%s powers this component and is not answering on %s. It cannot cycle the power now.", capitalFirst(m.label), m.endpoint)
		case presence[i] == presenceEnded:
			out[i].why = fmt.Sprintf("%s powers this component through %s %s, which has ended there. It cannot cycle the power.", capitalFirst(m.label), m.noun, m.instance)
		case presence[i] != presenceLive && presence[i] != presenceMissing:
			out[i].why = fmt.Sprintf("%s powers this component through %s %s, which it has never reported. It cannot cycle the power.", capitalFirst(m.label), m.noun, m.instance)
		default:
			ask = append(ask, i)
		}
	}
	if len(ask) == 0 {
		return out, nil
	}

	// What else each outlet or port feeds, once for all of them.
	aups, ainsts := make([]string, len(ask)), make([]string, len(ask))
	for j, i := range ask {
		aups[j], ainsts[j] = ms[i].id, ms[i].instance
	}
	srows, err := q.Query(ctx, `select a.n, r.downstream_component_id::text, coalesce(nullif(c.label, ''), c.name)
		from unnest($1::uuid[], $2::text[]) with ordinality as a(up, inst, n)
		join power_relationship r on r.upstream_component_id = a.up and r.upstream_instance = a.inst
			and r.downstream_component_id <> $3::uuid and r.ended_at is null
		join component c on c.id = r.downstream_component_id
		group by a.n, r.downstream_component_id, c.label, c.name
		order by a.n, coalesce(nullif(c.label, ''), c.name)`, aups, ainsts, componentID)
	if err != nil {
		return nil, fmt.Errorf("storage: what else the outlets feed: %w", err)
	}
	type other struct{ id, name string }
	others := map[int][]other{}
	var all []string
	for srows.Next() {
		var n int
		var o other
		if err := srows.Scan(&n, &o.id, &o.name); err != nil {
			srows.Close()
			return nil, err
		}
		others[n-1] = append(others[n-1], o)
		all = append(all, o.id)
	}
	srows.Close()
	if err := srows.Err(); err != nil {
		return nil, err
	}
	if len(all) == 0 {
		return out, nil
	}
	seen, err := inScopeIDs(ctx, q, componentTable, all, readable)
	if err != nil {
		return nil, err
	}
	for j, i := range ask {
		list := others[j]
		if len(list) == 0 {
			continue
		}
		m := ms[i]
		var named []string
		hidden := false
		for _, o := range list {
			if seen[o.id] {
				named = append(named, o.name)
			} else {
				hidden = true
			}
		}
		if hidden {
			named = append(named, "something else you cannot see")
		}
		noun := m.noun
		if noun == "" {
			noun = "outlet or port"
		}
		out[i] = powerVerdict{shared: true, why: fmt.Sprintf("%s %s of %s also powers %s. Cycling it would turn %s off too. To turn them all off, switch the %s from %s's page. If a power relationship is out of date, end it.",
			capitalFirst(noun), m.instance, m.label, joinWithAnd(named), themOrIt(len(list)), noun, m.label)}
	}
	return out, nil
}

// capitalFirst is s with its first letter a capital.
func capitalFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// themOrIt is the word for what a cycle would turn off too.
func themOrIt(n int) string {
	if n == 1 {
		return "it"
	}
	return "them"
}

// joinWithAnd is "a", "a and b", "a, b and c".
func joinWithAnd(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// noPowerRefusal is the refusal for a power cycle that cannot go anywhere: a
// component nothing is known to power, or one whose live power relationships
// are all with upstreams that cannot send this cycle. It is nil for any other
// command and for a component whose own driver binds the command. A command
// type is a power cycle when some driver's power provides names it; its
// instances say which word the sentence uses.
func noPowerRefusal(ctx context.Context, q querier, ct *CommandType, componentID string) error {
	var instances string
	var live, own bool
	err := q.QueryRow(ctx, `select coalesce((select pv->>'instances' from driver d,
				jsonb_array_elements(case when jsonb_typeof(d.spec->'provides') = 'array' then d.spec->'provides' else '[]'::jsonb end) pv
			where pv->>'type' = 'power' and pv->'operations' ? $1::text order by d.name limit 1), ''),
		exists (select 1 from power_relationship where downstream_component_id = $2::uuid and ended_at is null),
		exists (select 1 from endpoint e join driver dr on dr.id = e.driver_id where e.component = $2::uuid and `+ownBindingSQL("dr.spec", "$1::text")+`)`,
		ct.Name, componentID).Scan(&instances, &live, &own)
	if err != nil {
		return fmt.Errorf("storage: is %s a power cycle: %w", ct.Name, err)
	}
	if instances == "" || own {
		return nil
	}
	if live {
		// Something feeds it, but nothing that does can send this cycle: a
		// camera on a PoE port asked for the outlet cycle, or the other way. It
		// would be queued for no one and time out blaming the component's own
		// driver. The upstream is not named: the caller may not read it.
		return &CommandRouteRefusal{Reason: "What powers this component cannot do " + ct.Name + ", so it cannot be power cycled this way."}
	}
	what := "what powers this component"
	if instances == "ports" {
		what = "which network port powers this component"
	}
	return &CommandRouteRefusal{Reason: "Nothing says " + what + ". Add its power relationship first."}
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
// expression (relType the relationship's type); target may be null.
func managesBindingSQL(spec, relType, key, commandType, target string) string {
	return `exists (select 1 from jsonb_array_elements(case when jsonb_typeof(` + spec + `->'provides') = 'array' then ` + spec + `->'provides' else '[]'::jsonb end) pv
		where pv->>'type' = ` + relType + ` and coalesce(pv->'record_key'->>'key', '') = coalesce(` + key + `, '')
		  and (pv->'operations' ? ` + commandType + ` or pv->'declared_value_writes' ? ` + target + `))`
}

// commandTargetSQL is the key a command type (aliased ct) sets, null for
// none, over commandTargetJoins.
const commandTargetSQL = `coalesce(tp.name, tm.name)`
const commandTargetJoins = `left join property_type tp on tp.id = ct.target_property_type_id
		left join metric_type tm on tm.id = ct.target_metric_type_id`

// readManagers reads the live relationships that could carry the command to
// the component, oldest first, each with the one endpoint that would (the
// first by name, the pull's pick). It is a read: nothing is locked, so a list
// of a component's cycles can use it too.
func readManagers(ctx context.Context, q querier, ct *CommandType, componentID string) ([]commandManager, error) {
	rows, err := q.Query(ctx, `
		select r.type, r.id::text, up.id::text, up.name, coalesce(nullif(up.label, ''), up.name), r.upstream_instance, coalesce(k.name, ''), coalesce(r.key_id::text, ''),
			e.name, e.spec, coalesce(`+latestReachSQL("up.id", "e.name")+`, '')
		from `+routeRelationshipsSQL+` r
		join component up on up.id = r.upstream_component_id
		left join property_type k on k.id = r.key_id
		join lateral (select ep.name, dr.spec from endpoint ep join driver dr on dr.id = ep.driver_id
			where ep.component = up.id and `+managesBindingSQL("dr.spec", "r.type", "k.name", "$2::text", "$3::text")+`
			order by ep.name limit 1) e on true
		where r.downstream_component_id = $1::uuid and r.ended_at is null
		order by r.created_at, r.id`, componentID, ct.Name, targetKey(ct))
	if err != nil {
		return nil, fmt.Errorf("storage: what manages %s: %w", componentID, err)
	}
	defer rows.Close()
	var out []commandManager
	for rows.Next() {
		var m commandManager
		var spec []byte
		if err := rows.Scan(&m.relType, &m.relationshipID, &m.id, &m.name, &m.label, &m.instance, &m.key, &m.keyID, &m.endpoint, &spec, &m.reach); err != nil {
			return nil, fmt.Errorf("storage: scan what manages %s: %w", componentID, err)
		}
		sp, err := driver.Parse(spec)
		if err != nil {
			continue // a stored spec is validated at write; skip corruption
		}
		how, sends := sp.Routed(m.relType, m.key, ct.Name, targetKey(ct))
		if sends == nil {
			continue
		}
		m.how, m.sends = *how, *sends
		if pv := sp.RoutedProvide(m.relType, m.key); pv != nil {
			m.noun = strings.TrimSuffix(pv.Instances, "s")
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	return out, nil
}

// managersFor is readManagers with each relationship share-locked, so none
// ends between this read and the command's insert.
func managersFor(ctx context.Context, tx pgx.Tx, ct *CommandType, componentID string) ([]commandManager, error) {
	out, err := readManagers(ctx, tx, ct, componentID)
	if err != nil {
		return nil, err
	}
	for _, m := range out {
		table := "management_relationship"
		if m.relType == relationship.TypePower {
			table = "power_relationship"
		}
		if _, err := tx.Exec(ctx, `select 1 from `+table+` where id = $1::uuid for share`, m.relationshipID); err != nil {
			return nil, fmt.Errorf("storage: hold the relationship of %s: %w", m.name, err)
		}
	}
	return out, nil
}

// managerBlocked is why a managing component cannot pass a command on now, as
// the caller reads it; empty when it can. A power cycle is judged by
// powerVerdicts instead.
func managerBlocked(ctx context.Context, q querier, ct *CommandType, m *commandManager) (string, error) {
	var out bool
	if err := q.QueryRow(ctx, `select exists (select 1 from alarm a join severity_level l on l.name = a.severity
		where a.component_id = $1::uuid and a.cleared_at is null and l.health_effect = 'outage')`, m.id).Scan(&out); err != nil {
		return "", fmt.Errorf("storage: is %s down: %w", m.name, err)
	}
	if out {
		return fmt.Sprintf("%s manages this component and has an open outage alarm. It cannot pass the command on.", capitalFirst(m.label)), nil
	}
	if m.reach == "down" {
		return fmt.Sprintf("%s manages this component and is not answering on %s. It cannot pass the command on.", capitalFirst(m.label), m.endpoint), nil
	}
	presence, err := managedInstancePresence(ctx, q, m.id, m.keyID, m.instance)
	if err != nil {
		return "", err
	}
	switch presence {
	case presenceNeverReported:
		return fmt.Sprintf("%s manages this component as %s, which it has never reported. It cannot pass the command on.", capitalFirst(m.label), m.instance), nil
	case presenceEnded:
		return fmt.Sprintf("%s manages this component as %s, which has ended there. It cannot pass the command on.", capitalFirst(m.label), m.instance), nil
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
// observation relationship on the same record says it (live, then missing,
// then never reported, then ended); else
// the upstream's table rows; and unknown when nothing lists it.
func managedInstancePresence(ctx context.Context, q querier, upstreamID, keyID, instance string) (string, error) {
	var presence string
	err := q.QueryRow(ctx, `select `+managedPresenceSQL("$1::uuid", "nullif($2, '')::uuid", "$3"), upstreamID, keyID, instance).Scan(&presence)
	if err != nil {
		return "", fmt.Errorf("storage: is %s reported: %w", instance, err)
	}
	return presence, nil
}

// managedPresenceSQL is managedInstancePresence as an SQL expression over the
// upstream component, the record's key and its value or port (each an SQL
// expression). It serves one command; a list of relationships reads them all
// in one joined statement instead (readManagedPresence).
func managedPresenceSQL(upstream, key, instance string) string {
	observed := func(where string) string {
		return `exists (select 1 from observation_relationship ro left join observation_relationship_live lo on lo.relationship_id = ro.id
			where ro.upstream_component_id = ` + upstream + ` and ro.key_id = ` + key + ` and ro.value = ` + instance + where + `)`
	}
	listed := func(where string) string {
		return `exists (select 1 from endpoint eo join table_instance ti on ti.endpoint_id = eo.id
			where eo.component = ` + upstream + ` and ti.instance = ` + instance + where + `)`
	}
	return `case
		when ` + observed(` and ro.ended_at is null and lo.last_reported_at is not null and lo.missing_since is null`) + ` then '` + presenceLive + `'
		when ` + observed(` and ro.ended_at is null and lo.missing_since is not null`) + ` then '` + presenceMissing + `'
		when ` + observed(` and ro.ended_at is null`) + ` then '` + presenceNeverReported + `'
		when ` + observed(``) + ` then '` + presenceEnded + `'
		when ` + listed(` and ti.ended_at is null and ti.missing_since is null`) + ` then '` + presenceLive + `'
		when ` + listed(` and ti.ended_at is null`) + ` then '` + presenceMissing + `'
		when ` + listed(``) + ` then '` + presenceEnded + `'
		else '` + presenceUnknown + `' end`
}

// checkManagedParams holds the params the managing component's own command
// would carry to that command's schema, so one it cannot send is refused at
// the door. It returns that command's type and the params it would carry.
func checkManagedParams(ctx context.Context, q querier, m *commandManager, ct *CommandType, in *commandIssue) (*CommandType, json.RawMessage, error) {
	sent, err := scanCommandType(q.QueryRow(ctx, `select `+commandTypeCols+` from `+refRows("command_type", m.sends.CommandType)+` command_type where `+catalogRefCol(m.sends.CommandType)+` = $1`, m.sends.CommandType))
	if err != nil {
		return nil, nil, fmt.Errorf("storage: command type %s: %w", m.sends.CommandType, err)
	}
	for name, v := range m.how.ArgsFor(m.instance) {
		if given, ok := paramsMap(in.params)[name]; ok {
			raw, _ := json.Marshal(given)
			if !bytes.Equal(raw, v) {
				return nil, nil, fmt.Errorf("%w: %q is set by the component that manages this one; leave it out", ErrCommandParamsInvalid, name)
			}
		}
	}
	params, err := managedParams(m.how, m.instance, in.params, ct.ValueParam, sent.ValueParam, in.value, sent.ParamsSchema)
	if err != nil {
		return nil, nil, err
	}
	return sent, params, checkCommandParams(sent, params)
}

// managedParams is what the managing component's own command carries: the
// params the caller sent, with the intended value under the name that command
// reads it by, and the driver's own arguments for the instance over them. The
// driver names the instance as text, so one the command takes as a whole
// number (an outlet) is sent as a number. Pure.
func managedParams(how driver.ManagedCommand, instance string, params json.RawMessage, askedValueParam, sentValueParam string, value json.RawMessage, schema json.RawMessage) (json.RawMessage, error) {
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
		out[name] = wholeNumberIfAsked(schema, name, v)
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return nil, fmt.Errorf("storage: params for %s: %w", how.Command, err)
	}
	return raw, nil
}

// wholeNumberIfAsked is a text argument as a number when the command's schema
// says its param is an integer and the text is one. Pure.
func wholeNumberIfAsked(schema json.RawMessage, name string, v json.RawMessage) json.RawMessage {
	var text string
	if json.Unmarshal(v, &text) != nil {
		return v
	}
	var s struct {
		Properties map[string]struct {
			Type string `json:"type"`
		} `json:"properties"`
	}
	if json.Unmarshal(schema, &s) != nil || s.Properties[name].Type != "integer" {
		return v
	}
	if n, err := strconv.ParseInt(text, 10, 64); err == nil {
		return json.RawMessage(strconv.FormatInt(n, 10))
	}
	return v
}

// A routed command's value is confirmed by the component's own collection, or
// by what the sending component reports about it, and by no other observer.
// Its series (commandSeriesSQL) says so: ~<via component>/<instance>, the via
// component empty once it is deleted.
const routedSeriesSQL = `'~' || coalesce(c.via_component_id::text, '') || '/' || ` + seriesInstanceSQL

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
