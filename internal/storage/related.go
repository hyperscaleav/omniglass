package storage

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/correlate"
	"github.com/hyperscaleav/omniglass/internal/rules"
)

// Related events (#4198, ADR-4198). A related_to correlation rule links two
// events and shows each on the other. A link changes nothing else: this file
// writes related_candidate, related_state and correlation_link and no other
// table, so a link never groups an alarm, holds back or adds a notification,
// moves a root or moves health.
//
// Landing an event and opening an alarm do nothing for it. A pass on the
// server's clock (LinkRelated) reads the events written since the last one,
// copies those a rule could link into related_candidate, and links them. With no
// related_to rule on, a pass is one small read.
//
// For each event a rule's event side names, the link is to the nearest event of
// the related side received at or before it, within the rule's time limit. With
// none before, it is the nearest received after, within the smaller of the limit
// and correlate.NoticeGap, as a cause may be noticed after what it caused. The
// times are the server's (event.received_at), never a sender's. The choice is a
// function of what was received, so it is the same whichever the pass saw first:
// a later pass replaces a link only with a better one.

const (
	// relatedLock is the advisory lock a pass holds, so two servers never read
	// past each other's uncommitted candidates and miss a pair.
	relatedLock = `select pg_advisory_xact_lock(hashtext('omniglass.related'))`
	// relatedBlock is how many event ids one step of a backfill reads, and how far
	// behind the newest id a backfill leaves its mark for inserts not yet committed.
	relatedBlock = 10_000
	// relatedWhenTries is how many related events a rule with a when tries for one
	// event, nearest first.
	relatedWhenTries = 100
)

// relatedRule is a related_to rule as a pass reads it.
type relatedRule struct {
	CorrelationRule
	linkedSince time.Time
	when        *rules.CorrelationWhen
}

// after is how long after an event its related one may be received.
func (r *relatedRule) after() time.Duration { return min(r.TimeLimit, correlate.NoticeGap) }

// LinkRelated makes the links the related_to rules ask for among the events
// written since the last call.
func (p *PG) LinkRelated(ctx context.Context) error {
	var version int64
	var on, kept bool
	if err := p.pool.QueryRow(ctx, `select coalesce((select version from correlation_rule_version), 0),
			exists (select 1 from correlation_rule where enabled and type = 'related_to'),
			exists (select 1 from related_state)`).Scan(&version, &on, &kept); err != nil {
		return fmt.Errorf("storage: read the related_to rules: %w", err)
	}
	if !on {
		if !kept {
			return nil
		}
		// The last such rule went off: drop what was kept to match by. Links stay.
		if _, err := p.pool.Exec(ctx, `delete from related_candidate; delete from related_state`); err != nil {
			return fmt.Errorf("storage: drop the events kept for related_to rules: %w", err)
		}
		return nil
	}
	// A transaction id above every insert begun before this pass, for the
	// horizon (reconcileHorizon).
	own, err := p.passTransaction(ctx)
	if err != nil {
		return err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin linking related events: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := noJIT(ctx, tx); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, relatedLock); err != nil {
		return fmt.Errorf("storage: wait for the other matching pass: %w", err)
	}
	list, err := relatedRules(ctx, tx)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		return nil
	}
	var types, keys []string
	var longest time.Duration
	for _, r := range list {
		for _, t := range []string{r.Event.EventType, r.Related.EventType} {
			if t != "" {
				types = append(types, t)
			}
		}
		for _, k := range []string{r.Event.SampleKey, r.Related.SampleKey} {
			if k != "" {
				keys = append(keys, k)
			}
		}
		longest = max(longest, r.TimeLimit)
	}
	var newest, mark int64
	var xmin uint64
	var read *int64
	if err := tx.QueryRow(ctx, `select coalesce((select max(id) from event), 0), `+oldestRunningSQL+`,
			(select event_id from related_state where rules_version = $1)`, version).Scan(&newest, &xmin, &read); err != nil {
		return fmt.Errorf("storage: read how far the events were matched: %w", err)
	}
	var fresh []int64
	if read == nil {
		// A rule was written: take in what is already there, as far back as the
		// longest time limit looks.
		if fresh, err = backfillCandidates(ctx, tx, newest, longest+correlate.NoticeGap, types, keys); err != nil {
			return err
		}
		mark = max(0, newest-relatedBlock)
		p.relatedHorizon.forget(newest)
	} else {
		if fresh, err = takeCandidates(ctx, tx, *read, newest, time.Time{}, types, keys); err != nil {
			return err
		}
		mark = max(*read, p.relatedHorizon.pass(newest, xmin, own), newest-reconcileSpan)
		p.relatedHorizon.forget(mark)
	}
	if len(fresh) > 0 {
		run := newWhenRun()
		for _, r := range list {
			if err := linkRule(ctx, tx, r, fresh, run); err != nil {
				return err
			}
		}
	}
	if _, err := tx.Exec(ctx, `delete from related_candidate where received_at < now() - $1::interval`, longest+correlate.NoticeGap+time.Hour); err != nil {
		return fmt.Errorf("storage: drop events too old to link: %w", err)
	}
	if _, err := tx.Exec(ctx, `insert into related_state (rules_version, event_id) values ($1, $2)
		on conflict (only_row) do update set rules_version = excluded.rules_version, event_id = excluded.event_id`, version, mark); err != nil {
		return fmt.Errorf("storage: keep how far the events were matched: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit linking related events: %w", err)
	}
	return nil
}

// relatedRules is the related_to rules that are on. One whose when no longer
// compiles links nothing.
func relatedRules(ctx context.Context, q querier) ([]*relatedRule, error) {
	rows, err := q.Query(ctx, `select `+correlationRuleCols+`, r.linked_since from correlation_rule r where r.enabled and r.type = 'related_to' order by r.name, r.id`)
	if err != nil {
		return nil, fmt.Errorf("storage: read the related_to rules: %w", err)
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*relatedRule, error) {
		var r relatedRule
		c := &r.CorrelationRule
		err := row.Scan(&c.ID, &c.Name, &c.Label, &c.Description, &c.Event.SampleKey, &c.Event.EventType,
			&c.Related.SampleKey, &c.Related.EventType, &c.Related.AlarmEffect, &c.Related.Caused, &c.Relationship.Side, &c.Relationship.Protocols, &c.Relationship.SamePort,
			&c.TimeLimit, &c.When, &c.Type, &c.Enabled, &c.Official, &c.CreatedAt, &c.UpdatedAt, &c.since, &r.linkedSince)
		return &r, err
	})
	if err != nil {
		return nil, fmt.Errorf("storage: read the related_to rules: %w", err)
	}
	out := list[:0]
	for _, r := range list {
		if r.When != "" {
			if r.when, err = compiledWhen(ctx, q, r.When); err != nil {
				slog.Warn("a correlation rule's when does not compile, so the rule links nothing", "facility", "rules", "rule", r.Name, "error", err.Error())
				continue
			}
		}
		out = append(out, r)
	}
	return out, nil
}

// takeCandidates copies the events with an id in (from, to] that a rule could
// link, received at or after since, and returns those it had not copied before.
// An alarm's opening event brings the value its rule reads and what its severity
// does to its component. Events of a location or an outpost are never linked.
func takeCandidates(ctx context.Context, q querier, from, to int64, since time.Time, types, keys []string) ([]int64, error) {
	rows, err := q.Query(ctx, `insert into related_candidate (event_id, received_at, event_type, sample_key, effect, instance, component_id, system_id, alarm_id)
		select e.id, e.received_at, coalesce(et.name, ''), coalesce(r.sample_key, ''), coalesce(l.health_effect, ''), e.instance, e.component_id, e.system_id, a.id
		from event e left join (select id, name from event_type_in_effect() event_type) et on et.id = e.event_type_id
		left join alarm a on a.id = e.alarm_id and a.opening_event_id = e.id
		left join component_event_rule r on r.id = a.raised_by_rule_id and a.component_id is not null
		left join severity_level l on l.name = a.severity
		where e.id > $1 and e.id <= $2 and e.received_at >= $3 and num_nonnulls(e.component_id, e.system_id) = 1
			and (et.name = any($4::text[]) or r.sample_key = any($5::text[]))
		on conflict (event_id) do nothing returning event_id`, from, to, since, textArray(types), textArray(keys))
	if err != nil {
		return nil, fmt.Errorf("storage: read the events to link: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return nil, fmt.Errorf("storage: read the events to link: %w", err)
	}
	return ids, nil
}

// backfillCandidates takes the events received within the last back, walking
// the ids down from newest a block at a time, so that it needs no index of its
// own on event. It returns every candidate then held, for the rules just written
// to be asked over.
func backfillCandidates(ctx context.Context, q querier, newest int64, back time.Duration, types, keys []string) ([]int64, error) {
	var since time.Time
	if err := q.QueryRow(ctx, `select now() - $1::interval`, back).Scan(&since); err != nil {
		return nil, fmt.Errorf("storage: read the clock: %w", err)
	}
	for hi := newest; hi > 0; hi -= relatedBlock {
		if _, err := takeCandidates(ctx, q, hi-relatedBlock, hi, since, types, keys); err != nil {
			return nil, err
		}
		var older bool
		if err := q.QueryRow(ctx, `select coalesce(max(received_at) < $3, true) from event where id > $1 and id <= $2`, hi-relatedBlock, hi, since).Scan(&older); err != nil {
			return nil, fmt.Errorf("storage: read how old the events are: %w", err)
		}
		if older {
			break
		}
	}
	rows, err := q.Query(ctx, `select event_id from related_candidate`)
	if err != nil {
		return nil, fmt.Errorf("storage: read the events to link: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

// relatedPair is one choice a rule has for one event.
type relatedPair struct {
	event, related           int64
	alarm, relatedAlarm      *string
	isAfter                  bool
	gap                      time.Duration
	protocol, port, depPort  string
	eventFacts, relatedFacts string
	component, relatedComp   *string
}

// linkRule links what rule r links among pairs that hold one of fresh, as the
// event or as the related one.
func linkRule(ctx context.Context, tx pgx.Tx, r *relatedRule, fresh []int64, run *whenRun) error {
	args := []any{fresh, r.linkedSince, r.TimeLimit, r.after()}
	arg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	side := func(alias string, e CorrelationEvent) string {
		if e.SampleKey != "" {
			return alias + ".alarm_id is not null and " + alias + ".sample_key = " + arg(e.SampleKey)
		}
		return alias + ".event_type = " + arg(e.EventType)
	}
	eventSide, relatedSide := side("e", r.Event), side("x", r.Related.CorrelationEvent)
	if r.Related.AlarmEffect != "" {
		relatedSide += " and x.effect = " + arg(r.Related.AlarmEffect)
	}
	// peers is where e's related events can be: a component or a system, with
	// what the connection carries and its ports. Each is then one short index
	// read for the nearest, however busy the rest of the install is.
	var peers, samePort string
	if r.Relationship.Side == CorrelationSameSystem {
		peers = `(select c.component_id, c.system_id, '' as protocol, '' as provider_port, '' as dependent_port from (
			select e.component_id, e.system_id
			union select n.upstream_component_id, null from membership_relationship m
				join membership_relationship n on n.downstream_system_id = m.downstream_system_id where m.upstream_component_id = e.component_id
			union select null, m.downstream_system_id from membership_relationship m where m.upstream_component_id = e.component_id
			union select m.upstream_component_id, null from membership_relationship m where m.downstream_system_id = e.system_id) c)`
	} else {
		mine, theirs := "dependent_component_id", "provider_component_id"
		if r.Relationship.Side == "downstream" {
			mine, theirs = theirs, mine
		}
		peers = `(select c.` + theirs + ` as component_id, null::uuid as system_id, c.protocol,
			coalesce(c.provider_port, '') as provider_port, coalesce(c.dependent_port, '') as dependent_port from connection_edge c
			where c.` + mine + ` = e.component_id and c.protocol = any(` + arg(r.Relationship.Protocols) + `::text[])`
		if r.Relationship.SamePort {
			// The port is the one the event about the dependent component names.
			if r.Relationship.Side == "downstream" {
				peers += ` and c.provider_port = e.instance`
			} else {
				samePort = ` and x.instance = d.provider_port`
			}
		}
		peers += `)`
	}
	most := 1
	if r.when != nil {
		most = relatedWhenTries
	}
	limit := arg(most)
	// nearest is the related events at one peer nearest to e, before it and after.
	nearest := func(column string) string {
		one := func(window, direction string) string {
			return `(select x.event_id, x.alarm_id, x.received_at, x.component_id from related_candidate x
				where x.` + column + ` = d.` + column + ` and ` + relatedSide + samePort + ` and ` + window + `
					and x.event_id <> e.event_id and (e.alarm_id is null or x.alarm_id is distinct from e.alarm_id)
				order by x.received_at ` + direction + `, x.event_id limit ` + limit + `)`
		}
		return one(`x.received_at <= e.received_at and x.received_at >= e.received_at - $3::interval`, "desc") + ` union all ` +
			one(`x.received_at > e.received_at and x.received_at <= e.received_at + $4::interval`, "asc")
	}
	facts := func(alarm, component string) string {
		if r.when == nil {
			return "''"
		}
		return `coalesce((select ` + factsSQL + ` from alarm a where a.id = p.` + alarm + `),
			(select json_build_object('type', t.name, 'product', n.name)::text from component c
				left join product n on n.id = c.product_id left join component_type t on t.id = n.component_type_id where c.id = p.` + component + `), '{}')`
	}
	distinct := "distinct on (event_id)"
	if r.when != nil {
		distinct = ""
	}
	id := arg(r.ID)
	// The events to choose for: the fresh ones, and those a fresh related event
	// could now be the best choice of. One already linked to an event before it
	// can only be bettered by one received nearer before it, never by a later one.
	query := `with span as (select min(x.received_at) as lo, max(x.received_at) as hi from related_candidate x
			where x.event_id = any($1::bigint[]) and ` + relatedSide + `),
		ask as (
			select e.* from related_candidate e where e.event_id = any($1::bigint[]) and e.received_at >= $2 and ` + eventSide + `
			union
			select e.* from related_candidate e, span
			where span.lo is not null and e.received_at >= greatest($2, span.lo - $4::interval) and e.received_at <= span.hi + $3::interval and ` + eventSide + `
				and not (e.received_at < span.lo and exists (select 1 from correlation_link l where l.rule_id = ` + id + `::uuid and l.event_id = e.event_id and not l.is_after))),
		pair as (
			select e.event_id, x.event_id as related_event_id, e.alarm_id::text as alarm_id, x.alarm_id::text as related_alarm_id,
				x.received_at > e.received_at as is_after, greatest(x.received_at - e.received_at, e.received_at - x.received_at) as gap,
				d.protocol, d.provider_port, d.dependent_port, e.component_id as event_component, e.alarm_id as event_alarm,
				x.component_id as related_component, x.alarm_id as other_alarm
			from ask e
			join lateral ` + peers + ` d on true
			join lateral (` + nearest("component_id") + ` union all ` + nearest("system_id") + `) x on true),
		ranked as (select *, row_number() over (partition by event_id order by is_after, gap, related_event_id, protocol, provider_port, dependent_port) as place from pair)
		select ` + distinct + ` event_id, related_event_id, alarm_id, related_alarm_id, is_after, gap, protocol, provider_port, dependent_port,
			` + facts("event_alarm", "event_component") + ` as event_facts, ` + facts("other_alarm", "related_component") + ` as related_facts
		from ranked p where place <= ` + arg(relatedWhenTries) + ` order by event_id, place`
	rows, err := tx.Query(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("storage: match rule %s: %w", r.Name, err)
	}
	pairs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (relatedPair, error) {
		var x relatedPair
		err := row.Scan(&x.event, &x.related, &x.alarm, &x.relatedAlarm, &x.isAfter, &x.gap, &x.protocol, &x.port, &x.depPort, &x.eventFacts, &x.relatedFacts)
		return x, err
	})
	if err != nil {
		return fmt.Errorf("storage: match rule %s: %w", r.Name, err)
	}
	return writeLinks(ctx, tx, r, firstHeld(r, pairs, run))
}

// firstHeld is each event's first pair, in the order given, that the rule's
// when holds for. A when that cannot answer does not hold.
func firstHeld(r *relatedRule, pairs []relatedPair, run *whenRun) []relatedPair {
	var out []relatedPair
	for _, x := range pairs {
		if len(out) > 0 && out[len(out)-1].event == x.event {
			continue
		}
		if r.when != nil && !holds(r, x, run) {
			continue
		}
		out = append(out, x)
	}
	return out
}

func holds(r *relatedRule, x relatedPair, run *whenRun) bool {
	if run.left <= 0 {
		run.warn(r.Name, errWhensTookTooLong)
		return false
	}
	pair := rules.CorrelationPair{Protocol: x.protocol, EventPort: x.depPort, RelatedPort: x.port}
	if r.Relationship.Side == "downstream" {
		pair.EventPort, pair.RelatedPort = x.port, x.depPort
	}
	var err error
	if pair.Event, err = parseFacts(x.eventFacts); err == nil {
		pair.Related, err = parseFacts(x.relatedFacts)
	}
	if err != nil {
		run.warn(r.Name, err)
		return false
	}
	began := time.Now()
	ok, err := r.when.Holds(pair)
	run.left -= time.Since(began)
	if err != nil && !errors.Is(err, rules.ErrValueNotSaved) && !errors.Is(err, rules.ErrValueNotReported) && !errors.Is(err, rules.ErrValueSeveral) {
		run.warn(r.Name, err)
	}
	return ok && err == nil
}

// writeLinks links each pair, in one statement. An event the rule already linked
// keeps its link unless this one is better. The rows it names are read again with
// a key share lock, so one deleted meanwhile is left out and not refused.
func writeLinks(ctx context.Context, tx pgx.Tx, r *relatedRule, pairs []relatedPair) error {
	if len(pairs) == 0 {
		return nil
	}
	n := len(pairs)
	events, related := make([]int64, n), make([]int64, n)
	alarms, others := make([]string, n), make([]string, n)
	after, gaps := make([]bool, n), make([]time.Duration, n)
	for i, x := range pairs {
		events[i], related[i], after[i], gaps[i] = x.event, x.related, x.isAfter, x.gap
		alarms[i], others[i] = derefOrEmpty(x.alarm), derefOrEmpty(x.relatedAlarm)
	}
	if _, err := tx.Exec(ctx, `insert into correlation_link as l (rule_id, rule_name, event_id, related_event_id, alarm_id, related_alarm_id, is_after, gap)
		select $1::uuid, $2, t.event_id, t.related_event_id, nullif(t.alarm, '')::uuid, nullif(t.other, '')::uuid, t.is_after, t.gap
		from unnest($3::bigint[], $4::bigint[], $5::text[], $6::text[], $7::boolean[], $8::interval[]) as t(event_id, related_event_id, alarm, other, is_after, gap)
		where exists (select 1 from event where id = t.event_id for key share) and exists (select 1 from event where id = t.related_event_id for key share)
		on conflict (rule_id, event_id) do update set rule_name = excluded.rule_name, related_event_id = excluded.related_event_id,
			related_alarm_id = excluded.related_alarm_id, is_after = excluded.is_after, gap = excluded.gap, linked_at = now()
		where (excluded.is_after, excluded.gap, excluded.related_event_id) < (l.is_after, l.gap, l.related_event_id)`,
		r.ID, r.Name, events, related, alarms, others, after, gaps); err != nil {
		return fmt.Errorf("storage: link rule %s: %w", r.Name, err)
	}
	return nil
}

func derefOrEmpty(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
