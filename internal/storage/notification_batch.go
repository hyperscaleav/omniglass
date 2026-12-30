package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/rbac"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/sandbox"
	"github.com/hyperscaleav/omniglass/internal/scope"
)

// Queueing the notifications of many alarm transitions at once (#3447): the
// transitions of one owner kind and one transition are judged together, so the
// rules, the platform flags, the facts, the severity ranks, the readers and
// subscribers, the snoozes, the caused-alarm checks and the opt-outs are each
// read once for all of them, and every row they queue is written in one
// statement. One alarm's transition is a batch of one: there is no second
// path to drift from this one.

// notifyAsk is one alarm transition to queue for: the alarm and what it is on.
type notifyAsk struct{ owner, alarm string }

// queueNotificationsMany writes the notifications asks cause on transition,
// all on owners of kind, in the caller's transaction: for every enabled action
// rule on the transition whose when holds over an alarm's facts, one row per
// enabled target, each alarm exactly as it would be queued alone. A caller
// that must not fail for a notification runs it under a savepoint.
func (p *PG) queueNotificationsMany(ctx context.Context, tx pgx.Tx, kind, transition string, asks []notifyAsk) error {
	rows, err := p.planNotifications(ctx, tx, kind, transition, asks, false)
	if err != nil || len(rows) == 0 {
		return err
	}
	return insertNotificationsMany(ctx, tx, kind, transition, rows)
}

// planNotifications is the rows queueNotificationsMany writes, writing none. With
// apart, each alarm is taken to stand alone, so the rows are those people would get
// if nothing caused it, and nothing is locked: what the preview of a correlation
// rule says (#4197).
func (p *PG) planNotifications(ctx context.Context, tx pgx.Tx, kind, transition string, asks []notifyAsk, apart bool) ([]notifyRow, error) {
	if len(asks) == 0 {
		return nil, nil
	}
	rs, err := rulesOn(ctx, tx, transition, !apart)
	if err != nil || len(rs) == 0 {
		return nil, err
	}
	owners := make([]string, len(asks))
	for i, a := range asks {
		owners[i] = a.owner
	}
	owners = distinctIDs(owners)
	// The shipped rule's when is platform alone (#1987), and most transitions
	// are on fleet owners: the platform flags are read first, so a rule that
	// can hold only on a platform owner costs no facts elsewhere.
	platform, err := platformOwners(ctx, tx, kind, owners)
	if err != nil {
		return nil, err
	}
	type item struct {
		ask      notifyAsk
		rs       []queuedRule
		platform bool
	}
	var items []item
	for _, a := range asks {
		list := rs
		if !platform[a.owner] {
			list = slices.DeleteFunc(slices.Clone(rs), func(r queuedRule) bool { return platformOnly(r.when) })
		}
		if len(list) > 0 {
			items = append(items, item{ask: a, rs: list, platform: platform[a.owner]})
		}
	}
	if len(items) == 0 {
		return nil, nil
	}
	pairs := make([]notifyAsk, len(items))
	for i, it := range items {
		pairs[i] = it.ask
	}
	facts, err := p.factsMany(ctx, tx, kind, pairs, transition)
	if err != nil {
		return nil, err
	}
	ranks, err := severityRanks(ctx, tx)
	if err != nil {
		return nil, err
	}
	eng, err := p.notificationEngine(ctx, tx)
	if err != nil {
		return nil, err
	}
	// A personal rule is gated by its owner's read scope BEFORE its when runs
	// (ADR-1341, decision 2): an alarm outside that scope is never matched, so
	// neither a delivery nor the when's result (a failure is a row too) can
	// tell the owner anything about it. Every rule owner is judged against
	// every alarm's owner in one set-based pass.
	var ruleOwners []string
	for _, r := range rs {
		if r.ownerID != "" && !slices.Contains(ruleOwners, r.ownerID) {
			ruleOwners = append(ruleOwners, r.ownerID)
		}
	}
	var subs map[string]map[string]bool
	if len(ruleOwners) > 0 {
		if subs, err = subscribersMany(ctx, tx, kind, owners, ruleOwners); err != nil {
			return nil, err
		}
	}
	type fired struct {
		r                             queuedRule
		status, subject, text, reason string
	}
	type judged struct {
		ask       notifyAsk
		factsJSON []byte
		fires     []fired
	}
	var all []judged
	var personTargets []string
	for _, it := range items {
		fr := facts[it.ask.alarm]
		in := actionInputRanked(it.platform, fr.data, ranks[fr.data["Severity"]])
		factsJSON, err := json.Marshal(fr.data)
		if err != nil {
			return nil, fmt.Errorf("storage: encode notification facts: %w", err)
		}
		j := judged{ask: it.ask, factsJSON: factsJSON}
		for _, r := range it.rs {
			if r.ownerID != "" && !subs[it.ask.owner][r.ownerID] {
				continue
			}
			f := fired{r: r, status: NotificationQueued}
			when, err := rules.CompileWhen(r.when)
			holds := false
			if err == nil {
				holds, err = when.Holds(in)
			}
			switch {
			case err != nil:
				f.status, f.reason = NotificationFailed, "the rule's when did not run: "+err.Error()
			case !holds:
				continue
			default:
				f.subject, f.text, err = renderNotification(eng, r.subject, r.text, fr.data)
				if err != nil {
					f.status, f.reason = NotificationFailed, "the notification did not render: "+RuleRefusal(err)
				}
			}
			j.fires = append(j.fires, f)
			for i, k := range r.targetKinds {
				if isPersonKind(k) && !slices.Contains(personTargets, r.targetIDs[i]) {
					personTargets = append(personTargets, r.targetIDs[i])
				}
			}
		}
		if len(j.fires) > 0 {
			all = append(all, j)
		}
	}
	if len(all) == 0 {
		return nil, nil
	}
	// A snoozed alarm (#1318, ADR-1318): every row a firing rule would send or
	// deliver is written suppressed with the reason instead, on every channel.
	// A rule that failed stays failed, so a broken rule is still visible
	// during a snooze. An alarm caused by an upstream's outage (#3100, ADR-2895)
	// is suppressed the same way, with a neutral reason (the root is named at
	// read time, within the reader's scope): its raise, and the clear of a
	// raise that was never announced.
	alarms := make([]string, len(all))
	for i, j := range all {
		alarms[i] = j.ask.alarm
	}
	reasons, err := alarmSnoozes(ctx, tx, alarms, !apart)
	if err != nil {
		return nil, err
	}
	var unsnoozed []string
	for _, a := range alarms {
		if reasons[a] == "" {
			unsnoozed = append(unsnoozed, a)
		}
	}
	if apart {
		unsnoozed = nil
	}
	caused, err := causedSuppressions(ctx, tx, unsnoozed, transition)
	if err != nil {
		return nil, err
	}
	for a, r := range caused {
		reasons[a] = r
	}
	var firing []*queuedRule
	byID := map[string]*queuedRule{}
	for _, j := range all {
		for _, f := range j.fires {
			if byID[f.r.id] == nil {
				r := f.r
				byID[r.id] = &r
				firing = append(firing, &r)
			}
		}
	}
	if err := loadOptOuts(ctx, tx, firing); err != nil {
		return nil, err
	}
	var people map[string]map[string][]recipient
	if len(personTargets) > 0 {
		var on []string
		for _, j := range all {
			on = append(on, j.ask.owner)
		}
		if people, err = recipientsMany(ctx, tx, kind, distinctIDs(on), personTargets); err != nil {
			return nil, err
		}
	}
	var out []notifyRow
	for _, j := range all {
		reason := reasons[j.ask.alarm]
		for _, f := range j.fires {
			if reason != "" && f.status == NotificationQueued {
				f.status, f.reason = NotificationSuppressed, reason
			}
			r := f.r
			r.optedOut = byID[r.id].optedOut
			for _, row := range rowsFor(r, f.status, people[j.ask.owner]) {
				rr := r
				row.rule, row.subject, row.text, row.reason = &rr, f.subject, f.text, f.reason
				out = append(out, notifyRow{queuedRow: row, ask: j.ask, facts: j.factsJSON})
			}
		}
	}
	return out, nil
}

// notifyRow is one row to queue with the alarm it is about and its facts.
type notifyRow struct {
	queuedRow
	ask   notifyAsk
	facts []byte
}

// insertNotificationsMany writes every row a batch of transitions queues, of
// one owner kind and one transition, in one statement whatever their number.
func insertNotificationsMany(ctx context.Context, tx pgx.Tx, kind, transition string, rows []notifyRow) error {
	n := len(rows)
	cols := make([][]*string, 15)
	for i := range cols {
		cols[i] = make([]*string, n)
	}
	str := func(v string) *string { return &v }
	for i, x := range rows {
		vals := []*string{str(x.rule.id), str(x.rule.name), str(x.rule.typeID), str(x.rule.typeName), str(x.subject), str(x.text),
			str(x.reason), str(x.targetID), str(x.targetName), str(x.status), str(x.channel), x.recipientID, x.recipientName,
			str(x.ask.alarm), str(x.ask.owner)}
		for c, v := range vals {
			cols[c][i] = v
		}
	}
	facts := make([]string, n)
	for i, x := range rows {
		facts[i] = string(x.facts)
	}
	owner := `x.owner::uuid, null::uuid`
	if kind == "system" {
		owner = `null::uuid, x.owner::uuid`
	}
	if _, err := tx.Exec(ctx, `insert into notification (alarm_id, component_id, system_id, transition, rule_id, rule_name,
			notification_type_id, type_name, target_id, target_name, subject, text, facts, status, last_error,
			channel, recipient_user_id, recipient_name, sent_at)
		select x.alarm::uuid, `+owner+`, $1, x.rule_id::uuid, x.rule_name, x.type_id::uuid, x.type_name, nullif(x.target_id, '')::uuid, x.target_name,
			x.subject, x.text, x.facts::jsonb, x.status, nullif(x.reason, ''), x.channel, x.rid::uuid, x.rname, case when x.status = 'sent' then now() end
		from unnest($2::text[], $3::text[], $4::text[], $5::text[], $6::text[], $7::text[], $8::text[], $9::text[], $10::text[],
			$11::text[], $12::text[], $13::text[], $14::text[], $15::text[], $16::text[], $17::text[])
			with ordinality as x(rule_id, rule_name, type_id, type_name, subject, text, reason, target_id, target_name, status, channel, rid, rname,
				alarm, owner, facts, ord)
		order by x.ord`,
		transition, cols[0], cols[1], cols[2], cols[3], cols[4], cols[5], cols[6], cols[7], cols[8], cols[9], cols[10], cols[11], cols[12],
		cols[13], cols[14], facts); err != nil {
		return fmt.Errorf("storage: queue notifications: %w", err)
	}
	return nil
}

// platformOwners is which of owners (components or systems, by kind) are
// Omniglass's own (#1987), in one statement.
func platformOwners(ctx context.Context, q querier, kind string, owners []string) (map[string]bool, error) {
	out := make(map[string]bool, len(owners))
	if len(owners) == 0 {
		return out, nil
	}
	sql := `select o::text from unnest($1::uuid[]) as t(o) where ` + platformComponentExists("t.o")
	if kind == "system" {
		sql = `select s.id::text from system s join system_type st on st.id = s.system_type_id
			where s.id = any($1::uuid[]) and st.namespace = 'builtin' and st.name = '` + platformTypeName + `'`
	}
	rows, err := q.Query(ctx, sql, owners)
	if err != nil {
		return nil, fmt.Errorf("storage: platform owners of %d alarms: %w", len(owners), err)
	}
	ids, err := scanNames(rows, "platform owners")
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		out[id] = true
	}
	return out, nil
}

// severityRanks is every severity level's rank, by name.
func severityRanks(ctx context.Context, q querier) (map[string]int, error) {
	rows, err := q.Query(ctx, `select name, rank from severity_level`)
	if err != nil {
		return nil, fmt.Errorf("storage: severity ranks: %w", err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var name string
		var rank int
		if err := rows.Scan(&name, &rank); err != nil {
			return nil, fmt.Errorf("storage: severity ranks: %w", err)
		}
		out[name] = rank
	}
	return out, rows.Err()
}

// actionInputRanked is the action site's input for a fact map: the facts in
// snake_case, the severity's rank (read by the caller), and whether the owner
// is one of Omniglass's own (#1987).
func actionInputRanked(platform bool, f sandbox.Data, rank int) rules.ActionInput {
	return rules.ActionInput{Platform: platform,
		Component: f["Component"], ComponentLabel: f["ComponentLabel"], ComponentType: f["ComponentType"], Location: f["Location"],
		Severity: f["Severity"], SeverityLabel: f["SeverityLabel"], Message: f["Message"], Transition: f["Transition"],
		RaisedAt: f["RaisedAt"], ClearedAt: f["ClearedAt"], Rule: f["Rule"], Link: f["Link"],
		System: f["System"], SystemLabel: f["SystemLabel"], Slots: f["Slots"], Services: f["Services"], SeverityRank: rank,
	}
}

// factResult is one alarm's fact map and the transition it was built for.
type factResult struct {
	data       sandbox.Data
	transition string
}

// factsMany reads the fact maps of many alarms, each on its owner of kind, for
// a transition ("" reads each alarm's own state), in a fixed handful of
// statements: the alarms with their owners, the owners' placements, the
// platform settings, and, on the component tier, each product's label chain
// once. An alarm not on its owner is ErrAlarmNotFound.
func (p *PG) factsMany(ctx context.Context, q querier, kind string, asks []notifyAsk, transition string) (map[string]factResult, error) {
	switch transition {
	case "", TransitionRaised, TransitionCleared:
	default:
		return nil, fmt.Errorf("%w: transition must be raised or cleared", ErrNotificationTypeInvalid)
	}
	var as, os []string
	for _, a := range asks {
		if !isUUID(a.alarm) || !isUUID(a.owner) {
			return nil, ErrAlarmNotFound
		}
		as, os = append(as, a.alarm), append(os, a.owner)
	}
	rows := map[string]alarmFactRow{}
	products := map[string]string{} // alarm -> product
	if kind == "system" {
		rs, err := q.Query(ctx, `
			select a.id::text, s.id::text, s.name, coalesce(s.label, ''),
				a.severity, coalesce(sl.label, ''), a.message, a.raised_at, a.cleared_at, coalesce(`+alarmRuleNameSQL+`, ''),
				coalesce((select string_agg(x.slot_name, ', ' order by x.slot_name) from alarm_slot x where x.alarm_id = a.id and x.slot_name <> ''), ''),
				coalesce((select string_agg(distinct coalesce(nullif(c.label, ''), c.name), ', ') from alarm_slot x
					join component c on c.id = x.component_id join product p on p.id = c.product_id and p.kind = 'service' where x.alarm_id = a.id), '')
			from unnest($1::uuid[], $2::uuid[]) as t(a, o)
			join alarm a on a.id = t.a and a.system_id = t.o
			join system s on s.id = a.system_id
			left join severity_level sl on sl.name = a.severity
			left join system_event_rule r on r.id = a.system_event_rule_id`, as, os)
		if err != nil {
			return nil, fmt.Errorf("storage: read %d system alarms' facts: %w", len(as), err)
		}
		for rs.Next() {
			var f alarmFactRow
			if err := rs.Scan(&f.alarmID, &f.systemID, &f.system, &f.systemLabel,
				&f.severity, &f.severityLabel, &f.message, &f.raisedAt, &f.clearedAt, &f.rule, &f.slots, &f.services); err != nil {
				rs.Close()
				return nil, fmt.Errorf("storage: read system alarm facts: %w", err)
			}
			rows[f.alarmID] = f
		}
		rs.Close()
		if err := rs.Err(); err != nil {
			return nil, fmt.Errorf("storage: read system alarm facts: %w", err)
		}
	} else {
		rs, err := q.Query(ctx, `
			select a.id::text, c.id::text, c.name, coalesce(c.label, ''), c.product_id::text,
				a.severity, coalesce(sl.label, ''), a.message, a.raised_at, a.cleared_at, coalesce(r.name, '')
			from unnest($1::uuid[], $2::uuid[]) as t(a, o)
			join alarm a on a.id = t.a and a.component_id = t.o
			join component c on c.id = a.component_id
			left join severity_level sl on sl.name = a.severity
			left join component_event_rule r on r.id = a.raised_by_rule_id`, as, os)
		if err != nil {
			return nil, fmt.Errorf("storage: read %d alarms' facts: %w", len(as), err)
		}
		for rs.Next() {
			var f alarmFactRow
			var productID *string
			if err := rs.Scan(&f.alarmID, &f.componentID, &f.component, &f.componentLabel, &productID,
				&f.severity, &f.severityLabel, &f.message, &f.raisedAt, &f.clearedAt, &f.rule); err != nil {
				rs.Close()
				return nil, fmt.Errorf("storage: read alarm facts: %w", err)
			}
			rows[f.alarmID] = f
			if productID != nil {
				products[f.alarmID] = *productID
			}
		}
		rs.Close()
		if err := rs.Err(); err != nil {
			return nil, fmt.Errorf("storage: read alarm facts: %w", err)
		}
	}
	for _, a := range as {
		if _, ok := rows[a]; !ok {
			return nil, fmt.Errorf("storage: notification facts for alarm %s: %w", a, ErrAlarmNotFound)
		}
	}
	types := map[string]string{} // product -> type name
	for _, prod := range products {
		if _, done := types[prod]; done {
			continue
		}
		in, err := componentLabelChain(ctx, q, prod)
		if err != nil && !errors.Is(err, ErrProductNotFound) {
			return nil, err
		}
		types[prod] = in.typeName
	}
	locations := map[string]string{}
	if kind == "system" {
		places, err := systemPlacements(ctx, q, os)
		if err != nil {
			return nil, err
		}
		for id, pl := range places {
			locations[id] = pl.locationLabel
		}
	} else {
		places, err := componentPlacements(ctx, q, os)
		if err != nil {
			return nil, err
		}
		for id, pl := range places {
			locations[id] = pl.locationLabel
		}
	}
	st, err := p.platformSettings(ctx, q)
	if err != nil {
		return nil, err
	}
	out := make(map[string]factResult, len(rows))
	for _, a := range asks {
		f := rows[a.alarm]
		f.transition = transition
		if transition == "" {
			f.transition = TransitionRaised
			if f.clearedAt != nil {
				f.transition = TransitionCleared
			}
		}
		if prod, ok := products[a.alarm]; ok {
			f.typeName = types[prod]
		}
		f.location = locations[a.owner]
		f.consoleURL = st.Notification.ConsoleURL
		out[a.alarm] = factResult{data: alarmFactData(f), transition: f.transition}
	}
	return out, nil
}

// access is what judging users against many owners of one kind takes: the
// users' effective grants and the role index, read once, and each owner's
// ancestry and placement, read in one statement each for all of them.
type access struct {
	kind   string
	grants map[string][]scope.Grant
	idx    rbac.RoleIndex
	chain  map[string][]string
	placed map[string][]string
}

func accessMany(ctx context.Context, q querier, kind string, owners, userIDs []string) (*access, error) {
	a := &access{kind: kind, grants: make(map[string][]scope.Grant, len(userIDs))}
	if err := eachUserGrant(ctx, q, userIDs, func(owner string, g Grant) {
		sg := scope.Grant{Role: g.Role, ScopeKind: g.ScopeKind, ScopeOp: g.ScopeOp}
		if g.ScopeID != nil {
			sg.ScopeID = *g.ScopeID
		}
		a.grants[owner] = append(a.grants[owner], sg)
	}); err != nil {
		return nil, err
	}
	var err error
	if a.idx, err = roleIndexOf(ctx, q); err != nil {
		return nil, err
	}
	chainOf, placeOf := componentChains, componentPlaceChains
	if kind == "system" {
		chainOf, placeOf = systemChains, systemPlaceChains
	}
	if a.chain, err = chainOf(ctx, q, owners); err != nil {
		return nil, err
	}
	if a.placed, err = placeOf(ctx, q, owners); err != nil {
		return nil, err
	}
	return a, nil
}

// readers is which of userIDs can read owner (admitReaders).
func (a *access) readers(owner string, userIDs []string) map[string]bool {
	return admitReaders(a.kind, userIDs, a.grants, a.idx, a.chain[owner], a.placed[owner])
}

// subscribers is which of the personal rule owners may be told about owner
// (#1353): they read it, and they still hold notification:subscribe.
func (a *access) subscribers(owner string, ruleOwners []string) map[string]bool {
	out := a.readers(owner, ruleOwners)
	for id := range out {
		roles := make([]string, 0, len(a.grants[id]))
		for _, g := range a.grants[id] {
			roles = append(roles, g.Role)
		}
		if !a.idx.Flatten(roles).Allows("notification", "subscribe") {
			delete(out, id)
		}
	}
	return out
}

// subscribersMany is subscribersOf for many owners of one kind: by owner, the
// personal rule owners who may be told about it.
func subscribersMany(ctx context.Context, q querier, kind string, owners, ruleOwners []string) (map[string]map[string]bool, error) {
	a, err := accessMany(ctx, q, kind, owners, ruleOwners)
	if err != nil {
		return nil, err
	}
	out := make(map[string]map[string]bool, len(owners))
	for _, o := range owners {
		out[o] = a.subscribers(o, ruleOwners)
	}
	return out, nil
}

// recipientsMany is recipientsFor for many owners of one kind: by owner, by
// target uuid, the people a person target reaches who may read that owner.
// The targets are expanded once, and every member judged against every owner
// from one read of their grants.
func recipientsMany(ctx context.Context, q querier, kind string, owners, targetIDs []string) (map[string]map[string][]recipient, error) {
	members, ids, err := expandTargets(ctx, q, targetIDs)
	if err != nil {
		return nil, err
	}
	out := make(map[string]map[string][]recipient, len(owners))
	for _, o := range owners {
		out[o] = map[string][]recipient{}
	}
	if len(members) == 0 {
		return out, nil
	}
	a, err := accessMany(ctx, q, kind, owners, ids)
	if err != nil {
		return nil, err
	}
	for _, o := range owners {
		admitted := a.readers(o, ids)
		for _, m := range members {
			if admitted[m.r.id] {
				out[o][m.target] = append(out[o][m.target], m.r)
			}
		}
	}
	return out, nil
}

// targetMember is one person a target names.
type targetMember struct {
	target string
	r      recipient
}

// ownerChains runs a recursive ancestry or placement statement over many
// owners: each row is (owner, id), in the statement's order.
func ownerChains(ctx context.Context, q querier, what, sql string, owners []string) (map[string][]string, error) {
	out := make(map[string][]string, len(owners))
	if len(owners) == 0 {
		return out, nil
	}
	rows, err := q.Query(ctx, sql, owners)
	if err != nil {
		return nil, fmt.Errorf("storage: %s: %w", what, err)
	}
	defer rows.Close()
	for rows.Next() {
		var o, id string
		if err := rows.Scan(&o, &id); err != nil {
			return nil, fmt.Errorf("storage: scan %s: %w", what, err)
		}
		out[o] = append(out[o], id)
	}
	return out, rows.Err()
}

// componentChains is each component's ancestry, itself first, walked once
// (cycle-guarded, as inScopeTree's walk is). A component that does not exist
// has an empty chain, which no rooted scope admits.
func componentChains(ctx context.Context, q querier, ids []string) (map[string][]string, error) {
	return ownerChains(ctx, q, "component ancestry", `
		with recursive anc(start, id, parent_id, depth) as (
			select id, id, parent_id, 0 from component where id = any($1::uuid[])
			union all
			select anc.start, c.id, c.parent_id, anc.depth + 1 from component c join anc on c.id = anc.parent_id
		) cycle id set is_cycle using path
		select start::text, id::text from anc where not is_cycle order by start, depth`, ids)
}

// systemChains is componentChains on the system tier.
func systemChains(ctx context.Context, q querier, ids []string) (map[string][]string, error) {
	return ownerChains(ctx, q, "system ancestry", `
		with recursive anc(start, id, parent_id, depth) as (
			select id, id, parent_id, 0 from system where id = any($1::uuid[])
			union all
			select anc.start, s.id, s.parent_id, anc.depth + 1 from system s join anc on s.id = anc.parent_id
		) cycle id set is_cycle using path
		select start::text, id::text from anc where not is_cycle order by start, depth`, ids)
}

// componentPlaceChains is, for each component, the locations it is
// effectively placed in, each with its ancestors (#2554). It mirrors
// placedCTEs: a component in the ancestry (itself first up) is placed at its
// own location, or, with none, at its primary system's location or that of a
// system above that one; a placed ancestor places its descendants. A
// component placed nowhere has an empty chain, which no location root admits.
func componentPlaceChains(ctx context.Context, q querier, ids []string) (map[string][]string, error) {
	return ownerChains(ctx, q, "component placement", `
		with recursive anc(start, id, parent_id) as (
			select id, id, parent_id from component where id = any($1::uuid[])
			union all
			select anc.start, c.id, c.parent_id from component c join anc on c.id = anc.parent_id
		) cycle id set is_cycle using path,
		psys(start, id, parent_id) as (
			select a.start, s.id, s.parent_id from anc a
			  join component c on c.id = a.id and c.location_id is null
			  join membership_relationship m on m.upstream_component_id = c.id and m.is_primary
			  join system s on s.id = m.downstream_system_id
			union all
			select psys.start, s.id, s.parent_id from system s join psys on s.id = psys.parent_id
		) cycle id set is_cycle2 using path2,
		placed(start, id) as (
			select a.start, c.location_id from anc a join component c on c.id = a.id where c.location_id is not null
			union
			select ps.start, s.location_id from psys ps join system s on s.id = ps.id where s.location_id is not null
		),
		up(start, id, parent_id) as (
			select pl.start, l.id, l.parent_id from placed pl join location l on l.id = pl.id
			union all
			select up.start, l.id, l.parent_id from location l join up on l.id = up.parent_id
		) cycle id set is_cycle3 using path3
		select distinct start::text, id::text from up where not is_cycle3 order by 1, 2`, ids)
}

// systemPlaceChains is, for each system, the locations it is placed in, each
// with its ancestors: its own location and that of every system above it. It
// mirrors placedCTEs, where a location reaches the systems placed there and all
// the systems inside them, so who is told is who can read (#4442). A system
// placed nowhere has an empty chain, which no location root admits.
func systemPlaceChains(ctx context.Context, q querier, ids []string) (map[string][]string, error) {
	return ownerChains(ctx, q, "system placement", `
		with recursive anc(start, id, parent_id, location_id) as (
			select id, id, parent_id, location_id from system where id = any($1::uuid[])
			union all
			select anc.start, s.id, s.parent_id, s.location_id from system s join anc on s.id = anc.parent_id
		) cycle id set is_cycle using path,
		placed as (select distinct start, location_id from anc where location_id is not null),
		up(start, id, parent_id) as (
			select pl.start, l.id, l.parent_id from placed pl join location l on l.id = pl.location_id
			union all
			select up.start, l.id, l.parent_id from location l join up on l.id = up.parent_id
		) cycle id set loc_cycle using loc_path
		select start::text, id::text from up where not loc_cycle`, ids)
}

// alarmSnoozes is alarmSnooze for many alarms: the snooze in force on each,
// by alarm id, as the reason a row about it is suppressed (absent when it is
// not snoozed). With lock it first takes each alarm's snooze lock SHARED, in
// key order, to the end of the caller's transaction (alarmSnooze says why), or
// one lock for all of them past maxSnoozeLocks.
func alarmSnoozes(ctx context.Context, q txQuerier, alarmIDs []string, lock bool) (map[string]string, error) {
	out := map[string]string{}
	if len(alarmIDs) == 0 {
		return out, nil
	}
	rows, err := q.Query(ctx, `select id::text, coalesce(component_id, system_id)::text, dedup_key, component_id is not null
		from alarm where id = any($1::uuid[])`, alarmIDs)
	if err != nil {
		return nil, fmt.Errorf("storage: read %d alarms' snooze keys: %w", len(alarmIDs), err)
	}
	var ids, owners, keys []string
	var onComponent []bool
	for rows.Next() {
		var id, owner, key string
		var comp bool
		if err := rows.Scan(&id, &owner, &key, &comp); err != nil {
			rows.Close()
			return nil, fmt.Errorf("storage: read alarm snooze keys: %w", err)
		}
		ids, owners, keys, onComponent = append(ids, id), append(owners, owner), append(keys, key), append(onComponent, comp)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: read alarm snooze keys: %w", err)
	}
	if len(ids) == 0 {
		return out, nil
	}
	if lock {
		locks := make([]string, len(ids))
		for i := range ids {
			locks[i] = snoozeLockKey(owners[i], keys[i])
		}
		sort.Strings(locks)
		locks = slices.Compact(locks)
		if len(locks) > maxSnoozeLocks {
			// Too many to lock one by one: every snooze at once.
			locks = []string{snoozeFleetLock}
		}
		if _, err := q.Exec(ctx, `select pg_advisory_xact_lock_shared(hashtextextended(k, 0)) from unnest($1::text[]) as k`, locks); err != nil {
			return nil, fmt.Errorf("storage: lock the snoozes on %d alarms: %w", len(ids), err)
		}
	}
	rows, err = q.Query(ctx, `select t.a::text, s.snoozed_until, `+userIdentCols("s.snoozed_by")+`
		from unnest($1::uuid[], $2::uuid[], $3::text[], $4::bool[]) as t(a, o, k, comp)
		join alarm_snooze s on s.dedup_key = t.k and s.snoozed_until > now()
			and ((t.comp and s.component_id = t.o) or (not t.comp and s.system_id = t.o))`, ids, owners, keys, onComponent)
	if err != nil {
		return nil, fmt.Errorf("storage: read the snoozes on %d alarms: %w", len(ids), err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var until time.Time
		var username, serviceName, outpostName *string
		if err := rows.Scan(&id, &until, &username, &serviceName, &outpostName); err != nil {
			return nil, fmt.Errorf("storage: read alarm snoozes: %w", err)
		}
		out[id] = SnoozeReason(until, userIdent(username, serviceName, outpostName))
	}
	return out, rows.Err()
}

// causedSuppressions is causedSuppression for many alarms on one
// transition: the neutral reason each caused alarm's rows are suppressed with, by
// alarm id (absent for an alarm that is not one, or for the clear of a raise
// that was announced). An alarm whose root was deleted, or stopped explaining
// it, is still one until it is promoted (dueCausedSQL,
// dueSystemCausedSQL), so one that closes first closes as quietly as it
// opened.
func causedSuppressions(ctx context.Context, q querier, alarmIDs []string, transition string) (map[string]string, error) {
	out := map[string]string{}
	if len(alarmIDs) == 0 {
		return out, nil
	}
	rows, err := q.Query(ctx, `select a.id::text, exists (select 1 from notification n where n.alarm_id = a.id and n.transition = 'raised'
			and n.status <> 'suppressed')
		from alarm a where a.id = any($1::uuid[]) and a.promoted_at is null
		  and (a.root_alarm_id is not null or a.root_gone)`, alarmIDs)
	if err != nil {
		return nil, fmt.Errorf("storage: caused alarms among %d alarms: %w", len(alarmIDs), err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var announced bool
		if err := rows.Scan(&id, &announced); err != nil {
			return nil, fmt.Errorf("storage: caused alarms: %w", err)
		}
		if transition != TransitionRaised && announced {
			continue
		}
		out[id] = CausedSuppressed
	}
	return out, rows.Err()
}
