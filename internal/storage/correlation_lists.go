package storage

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/correlate"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
)

// The lists a when can read of what is around each event's component, upstream
// and downstream, two steps out (#4578, ADR-4578). They say what those
// components are doing as the rule is asked, so unlike the saved values they are
// read live: once for a whole round, only the steps and keys the rules name, for
// the components they can be asked about, and not at all when no rule that reads
// a list applies to the round.

// listSides is the components of a round whose lists its rules may read: the
// ends of the edges a rule with a list goes along, as far as something is open
// at or above them for the rule to name.
func (s *ruleSet) listSides(round correlate.Round) []string {
	if !s.whens.any() {
		return nil
	}
	up := map[string][]string{} // the components that depend on each
	for _, e := range round.Edges {
		up[e.Upstream] = append(up[e.Upstream], e.Dependent)
	}
	reached := map[string]bool{}
	var walk []string
	reach := func(c string) {
		if !reached[c] {
			reached[c] = true
			walk = append(walk, c)
		}
	}
	for _, a := range round.Alarms {
		reach(a.Component)
	}
	for i := 0; i < len(walk); i++ {
		for _, c := range up[walk[i]] {
			reach(c)
		}
	}
	want := map[string]bool{}
	for _, r := range s.rules {
		w := s.whens.of[formOf(r)]
		if w == nil || !w.ReadsAround() {
			continue
		}
		event, related := w.AroundRead()
		for _, e := range round.Edges {
			if !slices.Contains(r.Protocols, e.Protocol) {
				continue
			}
			at, from := e.Dependent, e.Upstream
			if r.Downstream {
				at, from = e.Upstream, e.Dependent
			}
			if !reached[from] {
				continue
			}
			if event {
				want[at] = true
			}
			if related {
				want[from] = true
			}
		}
	}
	var out []string
	for c := range want {
		out = append(out, c)
	}
	slices.Sort(out)
	return out
}

// listWorld is what the lists of a round's components are made from.
type listWorld struct {
	correlate.World
	looked map[string]bool
	// A large outage asks the same lists of one cause for every alarm under it.
	made  map[listKey]*rules.CorrelationAround
	cache rules.NeighborCache
}

type listKey struct {
	when      *rules.CorrelationWhen
	side      int
	component string
	since     time.Time
}

// of is the lists w reads of a side's component against an outage that began at
// since, nil for a component nobody looked at.
func (l *listWorld) of(w *rules.CorrelationWhen, side int, component string, since time.Time) *rules.CorrelationAround {
	if l == nil || !l.looked[component] {
		return nil
	}
	key := listKey{w, side, component, since}
	made := l.made[key]
	if made == nil {
		made = w.Around(side, &l.World, component, since, l.cache)
		l.made[key] = made
	}
	return made
}

// listReads is what the rules' whens name between them: each path as the
// protocols of its two steps, and the keys asked of a member.
type listReads struct {
	down1, down2  []bool
	first, second []string // second is "" for a path of one step
	keys          []string
	seenPath      map[rules.CorrelationPath]bool
}

func (l *listReads) add(w *rules.CorrelationWhen) {
	for side := range 2 {
		for _, p := range w.Paths(side) {
			l.addPath(p)
		}
	}
	for _, k := range w.Has() {
		if !slices.Contains(l.keys, k) {
			l.keys = append(l.keys, k)
		}
	}
}

func (l *listReads) addPath(p rules.CorrelationPath) {
	if l.seenPath == nil {
		l.seenPath = map[rules.CorrelationPath]bool{}
	}
	if l.seenPath[p] {
		return
	}
	l.seenPath[p] = true
	protocols := func(s rules.CorrelationStep) []string {
		if s.Protocol == rules.StepPower {
			return correlate.PowerProtocols()
		}
		return []string{s.Protocol} // "" where there is no second step
	}
	for _, first := range protocols(p.First) {
		for _, second := range protocols(p.Second) {
			l.down1, l.first = append(l.down1, p.First.Downstream), append(l.first, first)
			l.down2, l.second = append(l.down2, p.Second.Downstream), append(l.second, second)
		}
	}
}

// everyPath adds every path a when can name.
func (l *listReads) everyPath() {
	var steps []rules.CorrelationStep
	for _, p := range connection.Protocols() {
		steps = append(steps, rules.CorrelationStep{Protocol: p.Name}, rules.CorrelationStep{Downstream: true, Protocol: p.Name})
	}
	for _, first := range steps {
		l.addPath(rules.CorrelationPath{First: first})
		for _, second := range steps {
			l.addPath(rules.CorrelationPath{First: first, Second: second})
		}
	}
}

// listReads is what the whens of the rules name.
func (s *ruleSet) listReads() listReads {
	out := listReads{}
	for _, r := range s.rules {
		if w := s.whens.of[formOf(r)]; w != nil {
			out.add(w)
		}
	}
	return out
}

// listWorldSQL reads, in one statement, the connections one and two steps from
// the components $1 along the paths ($2 to $5: each step's direction and
// protocol), what endpoint-reachable says now of each series (from
// property_observed) of each component at their far ends and when that was last
// checked, and which of the keys $8 each of those reports. $6
// and $7 are what liveInstanceSQL reads. Only what seen admits is read, so a
// component its reader may not open is not in the lists at all.
func listWorldSQL(seen readFilter) string {
	ends := seen.Pred("d.dependent_component_id") + ` and ` + seen.Pred("d.provider_component_id")
	const columns = `d.dependent_component_id as dep, d.provider_component_id as up, d.protocol, coalesce(d.provider_port, '') as port, coalesce(d.connection_id, d.host_dependency_id) as id`
	return withFilter(seen, `path as materialized (
		select * from unnest($2::bool[], $3::text[], $4::bool[], $5::text[]) as p(down1, first, down2, second)
	), one as materialized (
		select `+columns+`, p.down1, p.first, case when p.down1 then d.dependent_component_id else d.provider_component_id end as far
		from (select distinct down1, first from path) p
		join connection_edge d on d.protocol = p.first and d.provider_component_id = any($1::uuid[])
		where p.down1 and `+ends+`
		union
		select `+columns+`, p.down1, p.first, d.provider_component_id
		from (select distinct down1, first from path) p
		join connection_edge d on d.protocol = p.first and d.dependent_component_id = any($1::uuid[])
		where not p.down1 and `+ends+`
	), mid as materialized (
		select distinct far, down1, first from one
	), two as materialized (
		select `+columns+`, d.dependent_component_id as far from mid m
		join path p on p.down1 = m.down1 and p.first = m.first and p.down2 and p.second <> ''
		join connection_edge d on d.provider_component_id = m.far and d.protocol = p.second
		where `+ends+`
		union
		select `+columns+`, d.provider_component_id from mid m
		join path p on p.down1 = m.down1 and p.first = m.first and not p.down2 and p.second <> ''
		join connection_edge d on d.dependent_component_id = m.far and d.protocol = p.second
		where `+ends+`
	), edge as materialized (
		select dep, up, protocol, port, id from one
		union
		select dep, up, protocol, port, id from two
	), member(id) as materialized (
		select far from one union select far from two
	)`) + `
	select 'edge', e.dep::text, e.up::text, e.protocol, e.port, ''::text, null::timestamptz, null::timestamptz from edge e
	union all
	select 'read', s.component_id::text, s.instance, coalesce(r.value, ''), '', '', r.ts, s.at
	from (
		select o.component_id, o.property_type_id, o.instance, t.name, max(o.observed_at) as at
		from property_observed o join property_type_in_effect() t on t.id = o.property_type_id
		where o.component_id in (select id from member) and t.name = '` + correlate.ReachableKey + `'
		group by o.component_id, o.property_type_id, o.instance, t.name
	) s
	cross join lateral (
		-- Each series' newest standing row, one probe of property_series_idx: the
		-- cost must not grow with what a series has ever said.
		select p.value #>> '{}' as value, p.ts from property p
		where p.component_id = s.component_id and p.property_type_id = s.property_type_id and p.instance = s.instance
			and p.provenance in ('observed', 'calculated')
			and (p.provenance <> 'observed' or ` + liveInstanceSQL("p.instance", "p.source", "p.upstream_component_id", "p.record_id", "p.ts", "'component'", "p.component_id", "$6::text[]", "s.name", "$7::text[]") + `)
			and ` + notOverSQL("p.upstream_component_id", "p.component_id", "p.property_type_id", "p.ts") + `
		order by p.ts desc, p.id desc limit 1
	) r
	union all
	select 'has', m.id::text, t.name, '', '', '', null, null from member m
	join metric_type_in_effect() t on t.name = any($8::text[])
	where exists (select 1 from metric_series s where s.owner_kind = 'component' and s.owner_id = m.id and s.metric_type_id = t.id)
	union all
	select 'has', m.id::text, t.name, '', '', '', null, null from member m
	join property_type_in_effect() t on t.name = any($8::text[])
	where exists (select 1 from property_observed o where o.component_id = m.id and o.property_type_id = t.id)`
}

// readListWorld reads the lists' world for the components given, as far as read
// admits.
func readListWorld(ctx context.Context, q querier, components []string, reads listReads, read scope.Set) (*listWorld, error) {
	w := &listWorld{World: correlate.World{Has: map[string]map[string]bool{}, Readings: map[string]correlate.Reading{}},
		looked: map[string]bool{}, made: map[listKey]*rules.CorrelationAround{}, cache: rules.NeighborCache{}}
	for _, c := range components {
		w.looked[c] = true
	}
	seen := newReadFilter(componentTable, read, 9)
	args := append([]any{components, reads.down1, reads.first, reads.down2, reads.second, transportNames(), nativeKeys(), reads.keys}, seen.Args...)
	rows, err := q.Query(ctx, listWorldSQL(seen), args...)
	if err != nil {
		return nil, fmt.Errorf("storage: read what is around %d components: %w", len(components), err)
	}
	instances := map[string][]correlate.Reading{}
	var kind, a, b, c, d, e string
	var ts, checked *time.Time
	if _, err := pgx.ForEachRow(rows, []any{&kind, &a, &b, &c, &d, &e, &ts, &checked}, func() error {
		switch kind {
		case "edge":
			w.Edges = append(w.Edges, correlate.Edge{Dependent: a, Upstream: b, Protocol: c, Port: d})
		case "read":
			// A change lands its row at once, while the stamp may lag behind it.
			at := *ts
			if seenAt := observedSince(checked, at); seenAt != nil {
				at = *seenAt
			}
			instances[a] = append(instances[a], correlate.Reading{Down: c == "down", Up: c == "up", Changed: *ts, Read: at})
		case "has":
			if w.Has[a] == nil {
				w.Has[a] = map[string]bool{}
			}
			w.Has[a][b] = true
		}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("storage: read what is around %d components: %w", len(components), err)
	}
	for component, in := range instances {
		w.Readings[component] = correlate.FoldReadings(in)
	}
	return w, nil
}

// listsFrom is where a round's lists are read from: the components read admits
// and, for alarms asked one at a time, what the batch has read already.
type listsFrom struct {
	read  scope.Set
	batch listBatch
}

// listBatch is the lists one batch has read, by the rules and the components
// they are of: alarms released together are mostly under one cause, and one read
// serves every round whose components it looked at.
type listBatch map[listBatchKey]*listWorld

type listBatchKey struct {
	set   *ruleSet
	sides string
}

// loadLists reads, into run, the lists a round's rules may read, as far as from
// admits.
func (s *ruleSet) loadLists(ctx context.Context, q querier, round correlate.Round, run *whenRun, from listsFrom) error {
	sides := s.listSides(round)
	if len(sides) == 0 {
		return nil
	}
	key := listBatchKey{s, strings.Join(sides, " ")}
	for read, w := range from.batch {
		if read.set == s && w.covers(sides) {
			run.lists = w
			return nil
		}
	}
	w, err := readListWorld(ctx, q, sides, s.listReads(), from.read)
	if err != nil {
		return err
	}
	if from.batch != nil {
		from.batch[key] = w
	}
	run.lists = w
	return nil
}

// covers reports whether the lists of every one of components were read.
func (l *listWorld) covers(components []string) bool {
	return !slices.ContainsFunc(components, func(c string) bool { return !l.looked[c] })
}

// readsLists reports whether a rule reads a list of components.
func (s *ruleSet) readsLists() bool {
	if s == nil || !s.whens.any() {
		return false
	}
	return slices.ContainsFunc(s.rules, func(r correlate.Rule) bool {
		w := s.whens.of[formOf(r)]
		return w != nil && w.ReadsAround()
	})
}

// apartFromLists is the rules no list rule could have named an alarm instead of:
// those on a value and a protocol that none of them is on.
func (s *ruleSet) apartFromLists() []string {
	if !s.readsLists() {
		return []string{}
	}
	type link struct{ event, protocol string }
	listed := map[link]bool{}
	for _, r := range s.rules {
		if w := s.whens.of[formOf(r)]; w != nil && w.ReadsAround() {
			for _, protocol := range r.Protocols {
				listed[link{r.Event, protocol}] = true
			}
		}
	}
	rivals, ids := map[string]bool{}, []string{}
	for _, r := range s.rules {
		rivals[r.ID] = rivals[r.ID] || slices.ContainsFunc(r.Protocols, func(protocol string) bool { return listed[link{r.Event, protocol}] })
	}
	for id, rival := range rivals {
		if !rival {
			ids = append(ids, id)
		}
	}
	return ids
}

// readAhead reads into batch, at once, the lists of every component the alarms
// due a promotion may be asked about: they are under one cause or many, and read
// one at a time they cost a walk of the same neighbors for each. What cannot be
// read here is read by each promotion.
func (p *PG) readAhead(ctx context.Context, due []string, batch listBatch) {
	if len(due) < 2 || !p.correlation.Load().readsLists() {
		return
	}
	err := pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		if err := noJIT(ctx, tx); err != nil {
			return err
		}
		_, _, err := p.readRoundAs(ctx, tx, due, false, retryWait, &listsFrom{scope.Set{All: true}, batch})
		return err
	})
	if err != nil {
		slog.Warn("what is around the released alarms was not read ahead, so each reads its own", "facility", "rules", "alarms", len(due), "error", err.Error())
	}
}

// sharpenRules is the rules whose answer can change with what other components
// show: each form with a list, and its time limit, as parallel lists. Some may
// also fit an alarm they did not as it opened, with the lists unread, and those
// come apart (keys), with the values their events are read from: every rule a
// person wrote, and a shipped one where no rule in force fits an unread list on
// the same value and relationship (as with "Upstream down" off). Asking about
// ungrouped alarms costs a read every sweep, so it is done only then.
func (s *ruleSet) sharpenRules() (ids []string, limits []time.Duration, keys []string, within []time.Duration) {
	if s == nil || !s.whens.any() {
		return nil, nil, nil, nil
	}
	type link struct {
		event, protocol string
		downstream      bool
	}
	unread := map[link]bool{}
	for _, r := range s.rules {
		if w := s.whens.of[formOf(r)]; w != nil && r.Shipped && r.Until == 0 && w.ReadsAround() && fitsUnread(w) {
			for _, protocol := range r.Protocols {
				unread[link{r.Event, protocol, r.Downstream}] = true
			}
		}
	}
	for _, r := range s.rules {
		w := s.whens.of[formOf(r)]
		if w == nil || !w.ReadsAround() {
			continue
		}
		ids, limits = append(ids, r.ID), append(limits, r.TimeLimit)
		if !r.Shipped || slices.ContainsFunc(r.Protocols, func(protocol string) bool { return !unread[link{r.Event, protocol, r.Downstream}] }) {
			keys, within = append(keys, r.Event), append(within, r.TimeLimit)
		}
	}
	return ids, limits, keys, within
}

// fitsUnread reports whether a shipped when holds with its lists unread, as an
// alarm opens.
func fitsUnread(w *rules.CorrelationWhen) bool {
	holds, err := w.Holds(rules.CorrelationPair{Around: [2]*rules.CorrelationAround{noLists, noLists}})
	return err == nil && holds
}

// sharpenDueSQL is the open alarms that opened, at $3, within the time limit of a
// rule that reads a list (after $6, the earliest of those), read through
// alarm_opened_idx: past that the reason
// stays as it is. Of those, each one grouped by one of the rules $1 within that
// rule's time limit ($2), with its direct cause still open. And, for each value
// $4 such a rule may newly fit, each one on it that opened within
// that rule's time limit ($5): with no cause, or grouped by any rule with its
// direct cause still open, since a rule that reads no list may have grouped it
// as it opened, before a rule that reads one could fit.
const sharpenDueSQL = `with recent as materialized (
		select a.id, a.correlation_rule_id, a.raised_by_rule_id, a.root_alarm_id, a.root_gone, a.cause_alarm_id,
			greatest(a.raised_at, a.event_at) as opened
		from alarm a
		where a.cleared_at is null and a.promoted_at is null
			and greatest(a.raised_at, a.event_at) > $6::timestamptz
	)
	select a.id::text from unnest($1::uuid[], $2::interval[]) as r(id, within)
	join recent a on a.correlation_rule_id = r.id and a.root_alarm_id is not null and a.opened > $3::timestamptz - r.within
	join alarm c on c.id = a.cause_alarm_id and c.cleared_at is null
	union
	select a.id::text from unnest($4::text[], $5::interval[]) as r(key, within)
	join component_event_rule e on e.sample_key = r.key
	join recent a on a.raised_by_rule_id = e.id and a.opened > $3::timestamptz - r.within
	left join alarm c on c.id = a.cause_alarm_id
	where (a.root_alarm_id is null and not a.root_gone) or (a.root_alarm_id is not null and c.cleared_at is null and c.id is not null)
	order by 1`

// sharpenReasons asks again, by what other components show by now, the alarms a
// rule with a list grouped or may yet group (#4578). The lists are read here, once
// for all of them, and not as each alarm opens. A reason gets sharper (the rule named is
// another one, and nobody is told), or a component shows the cause is not why the
// alarm opened, and it comes apart: the sweep's promotion then tells people of it.
// With no such rule, or no such alarm, it is one small read or none.
func (p *PG) sharpenReasons(ctx context.Context, now time.Time) error {
	set := p.correlation.Load()
	var ids, keys []string
	var limits, within []time.Duration
	if set != nil {
		if ids, limits, keys, within = set.sharpenRules(); len(ids) == 0 {
			return nil
		}
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin reason check: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if set == nil {
		// Just started: no alarm has had the rules read yet. Read them in no more
		// time than a round's read is given: the sweep must not wait on them.
		err := p.inCorrelationSavepoint(ctx, tx, retryWait, func() (err error) {
			set, err = readRuleSet(ctx, tx)
			return err
		})
		if errors.Is(err, errNotCorrelated) {
			slog.Warn("the rules could not be read to check the reasons again", "facility", "rules", "error", err.Error())
			return nil
		}
		if err != nil {
			return err
		}
		if set.version == 0 {
			return nil
		}
		p.correlation.CompareAndSwap(nil, set)
		if ids, limits, keys, within = set.sharpenRules(); len(ids) == 0 {
			return nil
		}
	}
	due, err := collectStrings(ctx, tx, sharpenDueSQL, ids, limits, now, keys, within, now.Add(-slices.Max(append(slices.Clone(limits), within...))))
	if err != nil {
		return fmt.Errorf("storage: alarms whose reason may change: %w", err)
	}
	if len(due) == 0 {
		return nil
	}
	if err := noJIT(ctx, tx); err != nil {
		return err
	}
	round, set, err := p.readRound(ctx, tx, due, false, retryWait)
	if errors.Is(err, errNotCorrelated) {
		// They keep the reason they have, and the next sweep asks again.
		slog.Warn("the reasons of alarms could not be checked again", "facility", "rules", "alarms", len(due), "error", err.Error())
		return nil
	}
	if err != nil {
		return err
	}
	move := correlate.Again(round)
	if err := moveRoots(ctx, tx, round, move); err != nil {
		return err
	}
	var changed []string
	for _, a := range round.Alarms {
		if to, ok := move[a.ID]; ok && to.Root != a.Root {
			changed = append(changed, a.ID)
		}
	}
	// One behind a moved alarm may name the root it had, or sit under it now.
	if err := markBelowMoved(ctx, tx, changed); err != nil {
		return err
	}
	if err := markMovedRoots(ctx, tx, set, changed, true); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// reasonTextsSQL is the whens that name a list, of each form, now or past, of the
// rules that grouped the alarms $1 and of every rule in force: which of them was
// named turns on what each of them reads.
const reasonTextsSQL = `with asked as (select correlation_rule_id as id from alarm where id = any($1::uuid[]) and correlation_rule_id is not null)
	select id::text, "when" from correlation_rule where (enabled or id in (select id from asked)) and "when" ~ 'upstream|downstream'
	union
	select rule_id::text, "when" from past_correlation_rule where rule_id in (select id from asked) and "when" ~ 'upstream|downstream'`

// reasonReadsSQL is which of the grouped alarms $1, by a rule not in $6, can have had their rule chosen
// by what a component its reader may not open shows: one a step or two along the
// paths ($2 to $5, as listWorldSQL has them) from any component
// on the way from the alarm's up to its cause's. What is two steps from a
// component in the middle is looked at once, however many reach it.
func reasonReadsSQL(seen readFilter) string {
	return withFilter(seen, `reach as materialized (
		select * from unnest($2::bool[], $3::text[], $4::bool[], $5::text[]) as p(down1, first, down2, second)
	), asked as materialized (
		select a.id, a.component_id as c0, a.cause_component_id as via, coalesce(ca.component_id, a.cause_component_id) as stop
		from alarm a left join alarm ca on ca.id = a.cause_alarm_id
		where a.id = any($1::uuid[]) and a.correlation_rule_id is not null and not a.correlation_rule_id = any($6::uuid[]) and a.component_id is not null
	), pair as (
		select distinct c0, stop from asked
	), up(c0, stop, c) as (
		select c0, stop, c0 from pair
		union
		select u.c0, u.stop, d.provider_component_id from up u
			join connection_edge d on d.dependent_component_id = u.c
			where u.c is distinct from u.stop
	), path(c0, stop, c) as (
		select c0, stop, stop from pair where stop is not null
		union
		select p.c0, p.stop, u.c from path p
			join connection_edge d on d.provider_component_id = p.c
			join up u on u.c0 = p.c0 and u.stop is not distinct from p.stop and u.c = d.dependent_component_id
	), side as materialized (
		select a.id, s.c from asked a, unnest(array[a.c0, a.via, a.stop]) s(c) where s.c is not null
		union
		select a.id, p.c from asked a join path p on p.c0 = a.c0 and p.stop = a.stop
	), one as materialized (
		select distinct c from side
	), hop as materialized (
		select one.c, p.down1, p.first, d.dependent_component_id as m from one
			join (select distinct down1, first from reach where down1) p on true
			join connection_edge d on d.provider_component_id = one.c and d.protocol = p.first
		union
		select one.c, p.down1, p.first, d.provider_component_id from one
			join (select distinct down1, first from reach where not down1) p on true
			join connection_edge d on d.dependent_component_id = one.c and d.protocol = p.first
	), mid as materialized (
		select distinct m, down1, first from hop
	), closed as materialized (
		select h.m, h.down1, h.first from mid h
			where exists (select 1 from reach p join connection_edge d on d.provider_component_id = h.m and d.protocol = p.second
				where p.down1 = h.down1 and p.first = h.first and p.down2 and not (`+seen.Pred("d.dependent_component_id")+`))
			or exists (select 1 from reach p join connection_edge d on d.dependent_component_id = h.m and d.protocol = p.second
				where p.down1 = h.down1 and p.first = h.first and not p.down2 and not (`+seen.Pred("d.provider_component_id")+`))
	), shut as materialized (
		select c from hop where not (`+seen.Pred("hop.m")+`)
		union
		select hop.c from hop join closed using (m, down1, first)
	)
	select distinct side.id::text from side where side.c in (select c from shut)`)
}

// ReasonReads is which of the alarms have a reason read off other components
// (#4578) of which read does not admit every one. That reader is not told the
// reason.
func (p *PG) ReasonReads(ctx context.Context, alarmIDs []string, read scope.Set) (map[string]bool, error) {
	rows, err := p.pool.Query(ctx, reasonTextsSQL, alarmIDs)
	if err != nil {
		return nil, fmt.Errorf("storage: the rules behind the reasons of %d alarms: %w", len(alarmIDs), err)
	}
	var id, text string
	var forms [][2]string
	if _, err := pgx.ForEachRow(rows, []any{&id, &text}, func() error { forms = append(forms, [2]string{id, text}); return nil }); err != nil {
		return nil, fmt.Errorf("storage: the rules behind the reasons of %d alarms: %w", len(alarmIDs), err)
	}
	if len(forms) == 0 {
		return map[string]bool{}, nil
	}
	// One read of the catalog for every form, however many there are.
	catalog, err := catalogEnvSpec(ctx, p.pool, nil)
	if err != nil {
		return nil, err
	}
	// Once any rule reads the lists, the name of every rule turns on them: one
	// that reads none is named only where those did not fit. So every grouped
	// alarm they could have named is checked, against what they read.
	var reads listReads
	listed := false
	for _, f := range forms {
		w, err := whenIn(catalog, f[1])
		switch {
		case err != nil:
			reads.everyPath() // what it read cannot be told, so take all it could
		case !w.ReadsAround():
			continue
		default:
			reads.add(w)
		}
		listed = true
	}
	if !listed {
		return map[string]bool{}, nil
	}
	seen := newReadFilter(componentTable, read, 7)
	args := append([]any{alarmIDs, reads.down1, reads.first, reads.down2, reads.second, p.correlation.Load().apartFromLists()}, seen.Args...)
	// The planner guesses this walk far too large and would compile it, which on
	// a long list takes many times as long as running it.
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin the read of what %d reasons were read from: %w", len(alarmIDs), err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := noJIT(ctx, tx); err != nil {
		return nil, err
	}
	ids, err := collectStrings(ctx, tx, reasonReadsSQL(seen), args...)
	if err != nil {
		return nil, fmt.Errorf("storage: what the reasons of %d alarms were read from: %w", len(alarmIDs), err)
	}
	out := make(map[string]bool, len(ids))
	for _, id := range ids {
		out[id] = true
	}
	return out, nil
}
