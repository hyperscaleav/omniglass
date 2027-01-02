package storage

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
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
	// relatedBlock is how many event ids one step of finding where to start reads.
	relatedBlock = 10_000
	// relatedStep is how many event ids one committed step links.
	relatedStep = 2_000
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

// relatedFollowsSQL carries events that changed component or system (given, in
// moveRows) to the links and the candidates that hold where they are. An event
// that is now on neither has no owner, and no read names one for it.
const relatedFollowsSQL = `
		candidates as (update related_candidate c set component_id = g.component_id, system_id = g.system_id from given g where c.event_id = g.id returning 1),
		links as (update correlation_link l set
				owner_id = case when a.id is null then l.owner_id else coalesce(a.component_id, a.system_id) end,
				related_owner_id = case when b.id is null then l.related_owner_id else coalesce(b.component_id, b.system_id) end
			from (select l2.rule_id, l2.event_id from correlation_link l2 join given g on g.id = l2.event_id
				union select l3.rule_id, l3.event_id from correlation_link l3 join given g on g.id = l3.related_event_id) k
			join correlation_link x on x.rule_id = k.rule_id and x.event_id = k.event_id
			left join given a on a.id = x.event_id left join given b on b.id = x.related_event_id
			where l.rule_id = k.rule_id and l.event_id = k.event_id returning 1),`

// LinkRelated makes the links the related_to rules ask for among the events
// written since the last call. It works in steps that each commit, so a pass cut
// short keeps what it did and the next goes on from there.
func (p *PG) LinkRelated(ctx context.Context) error {
	var on, kept bool
	if err := p.pool.QueryRow(ctx, `select exists (select 1 from correlation_rule where enabled and type = 'related_to'),
			exists (select 1 from related_state)`).Scan(&on, &kept); err != nil {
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
	pass := &relatedPass{own: own}
	for {
		done, err := p.linkRelatedStep(ctx, pass)
		if err != nil || done {
			return err
		}
	}
}

// relatedPass is what one call of LinkRelated carries from step to step.
type relatedPass struct {
	own uint64
	// safe is the highest id the mark may move to; read is how far this call has
	// read, which the mark lags while inserts below it may not be committed.
	safe, read int64
	version    int64
	begun      bool
}

// linkRelatedStep links the next relatedStep event ids in one transaction, and
// says whether the newest is reached.
func (p *PG) linkRelatedStep(ctx context.Context, pass *relatedPass) (bool, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("storage: begin linking related events: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := noJIT(ctx, tx); err != nil {
		return false, err
	}
	if _, err := tx.Exec(ctx, relatedLock); err != nil {
		return false, fmt.Errorf("storage: wait for the other matching pass: %w", err)
	}
	list, err := relatedRules(ctx, tx)
	if err != nil {
		return false, err
	}
	if len(list) == 0 {
		return true, nil
	}
	var types, keys []string
	var longest time.Duration
	for _, r := range list {
		for _, e := range entriesOf(&r.CorrelationRule) {
			if e.EventType != "" {
				types = append(types, e.EventType)
			} else {
				keys = append(keys, e.SampleKey)
			}
		}
		longest = max(longest, r.TimeLimit)
	}
	var version, newest int64
	var xmin uint64
	var mark, marked *int64
	if err := tx.QueryRow(ctx, `select coalesce((select version from correlation_rule_version), 0), coalesce((select max(id) from event), 0), `+oldestRunningSQL+`,
			(select event_id from related_state), (select rules_version from related_state)`).Scan(&version, &newest, &xmin, &mark, &marked); err != nil {
		return false, fmt.Errorf("storage: read how far the events were matched: %w", err)
	}
	if !pass.begun {
		pass.safe = max(p.relatedHorizon.pass(newest, xmin, pass.own), newest-reconcileSpan)
	}
	// from is where this step reads on from, and held where the mark stands now.
	var from, held int64
	switch {
	case mark == nil || *marked != version:
		// A rule was written: take in again what is already there, as far back
		// as the longest time limit looks.
		if from, err = relatedStart(ctx, tx, newest, longest+correlate.NoticeGap); err != nil {
			return false, err
		}
		if _, err := tx.Exec(ctx, `delete from related_candidate`); err != nil {
			return false, fmt.Errorf("storage: drop the events kept for the older rules: %w", err)
		}
		held = from
	case pass.begun && pass.version == version:
		from, held = max(pass.read, *mark), *mark
	default:
		from, held = *mark, *mark
	}
	to := min(from+relatedStep, newest)
	fresh, err := takeCandidates(ctx, tx, from, to, types, keys)
	if err != nil {
		return false, err
	}
	if len(fresh) > 0 {
		for _, r := range list {
			// Each rule has its own time for its when, so one rule's does not
			// use up another's.
			if err := linkRule(ctx, tx, r, fresh, newWhenRun()); err != nil {
				return false, err
			}
		}
	}
	done := to >= newest
	if done {
		if _, err := tx.Exec(ctx, `delete from related_candidate where received_at < now() - $1::interval`, longest+correlate.NoticeGap+time.Hour); err != nil {
			return false, fmt.Errorf("storage: drop events too old to link: %w", err)
		}
	}
	next := max(held, min(to, pass.safe))
	if _, err := tx.Exec(ctx, `insert into related_state (rules_version, event_id) values ($1, $2)
		on conflict (only_row) do update set rules_version = excluded.rules_version, event_id = excluded.event_id`, version, next); err != nil {
		return false, fmt.Errorf("storage: keep how far the events were matched: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("storage: commit linking related events: %w", err)
	}
	pass.begun, pass.version, pass.read = true, version, to
	p.relatedHorizon.forget(next)
	return done, nil
}

// relatedStart is the event id to read on from so that every event received
// within the last back is read. It walks down from newest a block of ids at a
// time, so that it needs no index of its own on event, and over any run of ids
// with no event in it. A block of events written before received_at was kept is
// as old as any.
func relatedStart(ctx context.Context, q querier, newest int64, back time.Duration) (int64, error) {
	hi := newest
	for hi > 0 {
		var older bool
		var below int64
		if err := q.QueryRow(ctx, `select coalesce((select coalesce(max(received_at) < now() - $3::interval, count(*) > 0) from event where id > $1 and id <= $2), false),
				coalesce((select max(id) from event where id <= $1), 0)`, hi-relatedBlock, hi, back).Scan(&older, &below); err != nil {
			return 0, fmt.Errorf("storage: read how old the events are: %w", err)
		}
		if older {
			return hi, nil
		}
		hi = below
	}
	return 0, nil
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
		err := row.Scan(&c.ID, &c.Name, &c.Label, &c.Description, &c.Event, &c.Related, &c.Relationship.Side, &c.Relationship.Protocols,
			&c.TimeLimit, &c.When, &c.Type, &c.Enabled, &c.Official, &c.CreatedAt, &c.UpdatedAt, &c.since, &c.CopyOf, &r.linkedSince)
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
// link, and returns those it had not copied before.
// An alarm's opening event brings the value its rule reads and what its severity
// does to its component. Events of a location or an outpost are never linked.
func takeCandidates(ctx context.Context, q querier, from, to int64, types, keys []string) ([]int64, error) {
	rows, err := q.Query(ctx, `insert into related_candidate (event_id, received_at, event_type, sample_key, effect, instance, component_id, system_id, alarm_id)
		select e.id, e.received_at, coalesce(et.name, ''), coalesce(r.sample_key, ''), coalesce(l.health_effect, ''), e.instance, e.component_id, e.system_id, a.id
		from event e left join (select id, name from event_type_in_effect() event_type) et on et.id = e.event_type_id
		left join alarm a on a.id = e.alarm_id and a.opening_event_id = e.id
		left join component_event_rule r on r.id = a.raised_by_rule_id and a.component_id is not null
		left join severity_level l on l.name = a.severity
		where e.id > $1 and e.id <= $2 and e.received_at is not null and num_nonnulls(e.component_id, e.system_id) = 1
			and (et.name = any($3::text[]) or r.sample_key = any($4::text[]))
		on conflict (event_id) do nothing returning event_id`, from, to, textArray(types), textArray(keys))
	if err != nil {
		return nil, fmt.Errorf("storage: read the events to link: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return nil, fmt.Errorf("storage: read the events to link: %w", err)
	}
	return ids, nil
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
	// The event is any one of the rule's list, and the related event any one of
	// the other. A link is still one a rule and event: the nearest of them all.
	// Two entries on the component depended on may differ in same_port.
	downstream := r.Relationship.Side == "downstream"
	var events, onPort []string
	for _, e := range sortedEvents(r.Event) {
		is := side("e", e)
		events = append(events, "("+is+")")
		if !e.SamePort {
			onPort = append(onPort, "("+is+")")
		}
	}
	eventSide := "(" + strings.Join(events, " or ") + ")"
	// related is each entry of the related side: what picks its events.
	var related []string
	for _, x := range sortedRelated(r.Related) {
		is := side("x", x.CorrelationEvent)
		if x.AlarmEffect != "" {
			is += " and x.effect = " + arg(x.AlarmEffect)
		}
		if x.SamePort {
			is += " and x.instance = d.provider_port"
		}
		related = append(related, is)
	}
	// anyRelated is relatedSide without the port, which only a join to d has.
	var anyRelated []string
	for _, x := range sortedRelated(r.Related) {
		is := side("x", x.CorrelationEvent)
		if x.AlarmEffect != "" {
			is += " and x.effect = " + arg(x.AlarmEffect)
		}
		anyRelated = append(anyRelated, "("+is+")")
	}
	relatedSide := "(" + strings.Join(anyRelated, " or ") + ")"
	// peers is where e's related events can be: a component or a system, with
	// what the connection carries and its ports. Each is then one short index
	// read for the nearest, however busy the rest of the install is.
	var peers string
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
		if downstream && len(onPort) < len(events) {
			// The port is the one the event about the component depended on names.
			port := `c.provider_port = e.instance`
			if len(onPort) > 0 {
				port = `(` + strings.Join(onPort, " or ") + ` or ` + port + `)`
			}
			peers += ` and ` + port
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
		one := func(is, window, direction string) string {
			return `(select x.event_id, x.alarm_id, x.received_at, x.component_id from related_candidate x
				where x.` + column + ` = d.` + column + ` and ` + is + ` and ` + window + `
					and x.event_id <> e.event_id and (e.alarm_id is null or x.alarm_id is distinct from e.alarm_id)
				order by x.received_at ` + direction + `, x.event_id limit ` + limit + `)`
		}
		// A read for each entry, so each stays one short read of an index. An event
		// two entries name is one candidate, so it takes one of the tries.
		var entries []string
		for _, is := range related {
			entries = append(entries, one(is, `x.received_at <= e.received_at and x.received_at >= e.received_at - $3::interval`, "desc")+
				` union all `+one(is, `x.received_at > e.received_at and x.received_at <= e.received_at + $4::interval`, "asc"))
		}
		if len(entries) == 1 {
			return entries[0]
		}
		// A set operation reads left to right, so each entry is bracketed.
		return `select * from (` + strings.Join(entries, `) before_and_after union select * from (`) + `) before_and_after`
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
	// Each end's component or system is kept on the link, so that a read finds
	// the ones a reader may not open without reading every link.
	if _, err := tx.Exec(ctx, `insert into correlation_link as l (rule_id, rule_name, event_id, related_event_id, alarm_id, related_alarm_id, is_after, gap, owner_id, related_owner_id)
		select $1::uuid, $2, t.event_id, t.related_event_id, nullif(t.alarm, '')::uuid, nullif(t.other, '')::uuid, t.is_after, t.gap,
			coalesce(e.component_id, e.system_id), coalesce(r.component_id, r.system_id)
		from unnest($3::bigint[], $4::bigint[], $5::text[], $6::text[], $7::boolean[], $8::interval[]) as t(event_id, related_event_id, alarm, other, is_after, gap)
		join event e on e.id = t.event_id
		join event r on r.id = t.related_event_id
		where (t.alarm = '' or exists (select 1 from alarm where id = nullif(t.alarm, '')::uuid for key share))
			and (t.other = '' or exists (select 1 from alarm where id = nullif(t.other, '')::uuid for key share))
		for share of e, r
		on conflict (rule_id, event_id) do update set rule_name = excluded.rule_name, related_event_id = excluded.related_event_id,
			related_alarm_id = excluded.related_alarm_id, related_owner_id = excluded.related_owner_id, is_after = excluded.is_after, gap = excluded.gap, linked_at = now()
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
