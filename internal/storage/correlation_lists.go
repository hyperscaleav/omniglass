package storage

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/correlate"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
)

// The two lists a when can read of a component, what it powers and its peers on
// the network (#4578, ADR-4578). They say what those components are doing as the
// rule is asked, so unlike the saved values they are read live: once for a whole
// round, for the components a rule that reads a list can be asked about, and not
// at all when no such rule applies to the round.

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
		if w == nil || !w.ReadsLists() {
			continue
		}
		event, related := w.ListsRead()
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
	made map[listKey]*rules.CorrelationLists
}

type listKey struct {
	component string
	since     time.Time
}

// of is the lists of a component against an outage that began at since, nil for
// one nobody looked at.
func (w *listWorld) of(component string, since time.Time) *rules.CorrelationLists {
	if w == nil || !w.looked[component] {
		return nil
	}
	key := listKey{component, since}
	if made := w.made[key]; made != nil {
		return made
	}
	members := func(in []correlate.Member) []rules.CorrelationMember {
		out := make([]rules.CorrelationMember, len(in))
		for i, m := range in {
			out[i] = rules.CorrelationMember{Down: m.Down, Answers: m.Answers}
		}
		return out
	}
	powers, peers := w.Lists(component, since)
	made := &rules.CorrelationLists{Powers: members(powers), NetworkPeers: members(peers)}
	w.made[key] = made
	return made
}

// listWorldSQL reads, in one statement, the connections around the components
// $1, what endpoint-reachable says of each component at their other ends and
// when that was last checked, and which of them run on a battery. $2 is the
// protocols that feed a component, $3 the network protocol, $4 and $5 what
// liveInstanceSQL reads. Only what seen admits is read, so a component its
// reader may not open is not in the lists at all.
func listWorldSQL(seen readFilter) string {
	return withFilter(seen, `edge as materialized (
		select d.dependent_component_id as dep, d.provider_component_id as up, d.protocol, coalesce(d.provider_port, '') as port
		from connection_edge d
		where (d.dependent_component_id in (select f.dependent_component_id from connection_edge f
					where f.provider_component_id = any($1::uuid[]) and f.protocol = any($2::text[])) and d.protocol = any($2::text[])
				or d.dependent_component_id = any($1::uuid[]) and d.protocol = $3
				or d.protocol = $3 and d.provider_component_id in (select f.provider_component_id from connection_edge f
					where f.dependent_component_id = any($1::uuid[]) and f.protocol = $3))
			and `+seen.Pred("d.dependent_component_id")+` and `+seen.Pred("d.provider_component_id")+`
	), member(id) as materialized (
		select dep from edge
	)`) + `
	select distinct 'edge', e.dep::text, e.up::text, e.protocol, e.port, ''::text, null::timestamptz, null::timestamptz from edge e
	union all
	select 'read', r.component_id::text, r.instance, coalesce(r.value, ''), '', '', r.ts, o.at
	from (
		select distinct on (p.component_id, p.instance) p.component_id, p.instance, p.property_type_id, p.value #>> '{}' as value, p.ts
		from property p join property_type_in_effect() t on t.id = p.property_type_id
		where p.component_id in (select id from member) and t.name = '` + correlate.ReachableKey + `' and p.provenance in ('observed', 'calculated')
			and (p.provenance <> 'observed' or ` + liveInstanceSQL("p.instance", "p.source", "p.upstream_component_id", "p.record_id", "p.ts", "'component'", "p.component_id", "$4::text[]", "t.name", "$5::text[]") + `)
			and ` + notOverSQL("p.upstream_component_id", "p.component_id", "p.property_type_id", "p.ts") + `
		order by p.component_id, p.instance, p.ts desc, p.id desc
	) r
	left join lateral (
		select max(o.observed_at) as at from property_observed o
		where o.component_id = r.component_id and o.property_type_id = r.property_type_id and o.instance = r.instance
	) o on true
	union all
	select 'battery', m.id::text, '', '', '', '', null, null from member m
	where exists (select 1 from metric_series s join metric_type_in_effect() t on t.id = s.metric_type_id
		where s.owner_kind = 'component' and s.owner_id = m.id and t.name = 'battery-charge')`
}

// readListWorld reads the lists' world for the components given, as far as read
// admits.
func readListWorld(ctx context.Context, q querier, components []string, read scope.Set) (*listWorld, error) {
	w := &listWorld{World: correlate.World{Battery: map[string]bool{}, Readings: map[string]correlate.Reading{}}, looked: map[string]bool{}, made: map[listKey]*rules.CorrelationLists{}}
	for _, c := range components {
		w.looked[c] = true
	}
	seen := newReadFilter(componentTable, read, 6)
	args := append([]any{components, correlate.PowerProtocols(), correlate.NetworkProtocol, transportNames(), nativeKeys()}, seen.Args...)
	rows, err := q.Query(ctx, listWorldSQL(seen), args...)
	if err != nil {
		return nil, fmt.Errorf("storage: read what %d components power and share a network with: %w", len(components), err)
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
		case "battery":
			w.Battery[a] = true
		}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("storage: read what %d components power and share a network with: %w", len(components), err)
	}
	for component, in := range instances {
		w.Readings[component] = correlate.FoldReadings(in)
	}
	return w, nil
}

// loadLists reads, into run, the lists a round's rules may read, as far as read
// admits.
func (s *ruleSet) loadLists(ctx context.Context, q querier, round correlate.Round, run *whenRun, read scope.Set) error {
	sides := s.listSides(round)
	if len(sides) == 0 {
		return nil
	}
	w, err := readListWorld(ctx, q, sides, read)
	if err != nil {
		return err
	}
	run.lists = w
	return nil
}

// sharpenRules is the rules whose answer can change with what other components
// show: each form with a list, and its time limit, as parallel lists. The ones a
// person wrote also come apart (own), with the values their events are read from:
// one of those may fit an alarm it did not as the alarm opened, with the lists
// unread, where a shipped one cannot (the shipped "Upstream down" fits an unread
// list wherever the other shipped ones could fit a read one).
func (s *ruleSet) sharpenRules() (ids []string, limits []time.Duration, keys []string, within []time.Duration) {
	if s == nil || !s.whens.any() {
		return nil, nil, nil, nil
	}
	for _, r := range s.rules {
		if w := s.whens.of[formOf(r)]; w != nil && w.ReadsLists() {
			ids, limits = append(ids, r.ID), append(limits, r.TimeLimit)
			if !r.Shipped {
				keys, within = append(keys, r.Event), append(within, r.TimeLimit)
			}
		}
	}
	return ids, limits, keys, within
}

// sharpenDueSQL is the open alarms grouped by one of the rules $1, each within
// that rule's time limit ($2) of opening, at $3, and with its direct cause
// still open: past that the reason stays as it is. And, for each value $4 a
// person's rule with a list explains, the open alarms on it with no cause that
// opened within that rule's time limit ($5).
const sharpenDueSQL = `select a.id::text from unnest($1::uuid[], $2::interval[]) as r(id, within)
	join alarm a on a.correlation_rule_id = r.id and a.cleared_at is null and a.promoted_at is null and a.root_alarm_id is not null
		and coalesce(a.event_at, a.raised_at) > $3::timestamptz - r.within
	join alarm c on c.id = a.cause_alarm_id and c.cleared_at is null
	union
	select a.id::text from unnest($4::text[], $5::interval[]) as r(key, within)
	join component_event_rule e on e.sample_key = r.key
	join alarm a on a.raised_by_rule_id = e.id and a.cleared_at is null and a.promoted_at is null and a.root_alarm_id is null and not a.root_gone
		and coalesce(a.event_at, a.raised_at) > $3::timestamptz - r.within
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
	due, err := collectStrings(ctx, tx, sharpenDueSQL, ids, limits, now, keys, within)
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

// reasonReadsSQL is which of the alarms $1, grouped by a rule whose when names a
// list ($2), can have had that reason read from a component its reader may not
// open. The components a list can be read from are what each component on the
// way from the alarm's up to its cause's powers ($3), what it gets its network
// from ($4) and the others that do. It looks at every form of the rule, and
// matches the words and not what compiles, so it can only withhold too many.
// The others on a switch are looked at once for the switch, not once for each
// component on it.
func reasonReadsSQL(seen readFilter) string {
	return withFilter(seen, `listed as (
		select id from correlation_rule where "when" ~ $2
		union select rule_id from past_correlation_rule where "when" ~ $2
	), asked as materialized (
		select a.id, a.component_id as c0, a.cause_component_id as via, coalesce(ca.component_id, a.cause_component_id) as stop
		from alarm a left join alarm ca on ca.id = a.cause_alarm_id
		where a.id = any($1::uuid[]) and a.correlation_rule_id in (select id from listed) and a.component_id is not null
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
	), net as materialized (
		select one.c, d.provider_component_id as p from one
			join connection_edge d on d.dependent_component_id = one.c and d.protocol = $4
	), switch as materialized (
		select s.p from (select distinct p from net) s where exists (select 1 from connection_edge o
			where o.provider_component_id = s.p and o.protocol = $4 and not (`+seen.Pred("o.dependent_component_id")+`))
	), shut as materialized (
		select net.c from net where net.p in (select p from switch) or not (`+seen.Pred("net.p")+`)
		union
		select one.c from one join connection_edge d on d.provider_component_id = one.c and d.protocol = any($3::text[])
			where not (`+seen.Pred("d.dependent_component_id")+`)
	)
	select distinct side.id::text from side where side.c in (select c from shut)`)
}

// ReasonReads is which of the alarms have a reason read off other components
// (#4578) of which read does not admit every one. That reader is not told the
// reason.
func (p *PG) ReasonReads(ctx context.Context, alarmIDs []string, read scope.Set) (map[string]bool, error) {
	seen := newReadFilter(componentTable, read, 5)
	args := append([]any{alarmIDs, rules.ListPowers + "|" + rules.ListNetworkPeers,
		correlate.PowerProtocols(), correlate.NetworkProtocol}, seen.Args...)
	ids, err := collectStrings(ctx, p.pool, reasonReadsSQL(seen), args...)
	if err != nil {
		return nil, fmt.Errorf("storage: what the reasons of %d alarms were read from: %w", len(alarmIDs), err)
	}
	out := make(map[string]bool, len(ids))
	for _, id := range ids {
		out[id] = true
	}
	return out, nil
}
