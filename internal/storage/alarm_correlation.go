package storage

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/internal/correlate"
	"github.com/jackc/pgx/v5"
)

// Alarm correlation (#2895, ADR-2895, ADR-4174). An alarm on a component is
// caused by one on its upstream only where a correlation rule says so
// (correlate.Rule: what each of the two alarms' rules reads, what the
// connection between them carries, the longest time between the two events).
// Its root_alarm_id names the root alarm, a chain flattened to one root, and
// its cause columns the direct cause, the rule that linked it and the
// relationship it went through. Any other alarm is a root.
// internal/correlate is the one chooser (#3632): storage keeps the rules in
// memory (ruleSet), reads a round's inputs in one statement and records what
// correlate.Decide answers. It is evaluated when the alarm opens, and again for
// every open alarm downstream when an alarm that can explain others opens, so
// one outage gives one answer whichever of its alarms opens first.
//
// A caused alarm stays its own row. What it changes is who is told:
// its notifications are written suppressed with a neutral reason (ADR-1318's
// primitive, causedSuppression), and the console groups it under the
// root.

// ruleSet is the correlation rules that are on, as one version of the table has
// them, and the two statements made from them. The rules go into the statements
// as literals, so Postgres plans each for the rules there are and no round reads
// them from the table. A set is never changed: a rule write makes a new one.
type ruleSet struct {
	version int64
	rules   []correlate.Rule
	// round reads a round's inputs (roundInputsSQL), and marks is
	// markMovedRoots's statement.
	round, marks string
}

func newRuleSet(version int64, rules []correlate.Rule) *ruleSet {
	return &ruleSet{version: version, rules: rules, round: roundInputsSQL(rules), marks: movedRootsSQL(rules)}
}

// readRuleSet reads the rules that are on and their version, in one statement.
func readRuleSet(ctx context.Context, q querier) (*ruleSet, error) {
	rows, err := q.Query(ctx, `select coalesce((select version from correlation_rule_version), 0), coalesce(r.id::text, ''), coalesce(r.name, ''), coalesce(r.official, false),
			coalesce(r.event_sample_key, ''), coalesce(r.related_sample_key, ''), coalesce(r.related_alarm_effect, ''), r.protocols, coalesce(r.same_port, false), coalesce(r.time_limit, interval '0')
		from (select) one left join correlation_rule r on r.enabled and r.cause and r.side = 'upstream' and r.related_caused is null
			and r.event_event_type = '' and r.related_event_type = ''
		order by r.name, r.id`)
	if err != nil {
		return nil, fmt.Errorf("storage: read the correlation rules: %w", err)
	}
	var version int64
	var rules []correlate.Rule
	var r correlate.Rule
	if _, err := pgx.ForEachRow(rows, []any{&version, &r.ID, &r.Name, &r.Shipped, &r.Event, &r.Related, &r.Effect, &r.Protocols, &r.SamePort, &r.TimeLimit}, func() error {
		if r.ID != "" {
			rules = append(rules, r)
		}
		r = correlate.Rule{}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("storage: read the correlation rules: %w", err)
	}
	return newRuleSet(version, rules), nil
}

// literalSQL is s as a string of SQL.
func literalSQL(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

func literalsSQL(ss []string) string {
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = literalSQL(s)
	}
	return strings.Join(out, ", ")
}

// causeRowsSQL is the rules as rows of SQL, one for each: the related event's
// value, what the connection carries, whether it is about a port, the value the
// event's rule reads and what the related alarm must do to its component.
func causeRowsSQL(rules []correlate.Rule) string {
	if len(rules) == 0 {
		return "select null::text, null::text[], false, null::text, null::text where false"
	}
	rows := make([]string, len(rules))
	for i, r := range rules {
		rows[i] = fmt.Sprintf("(%s, array[%s]::text[], %t, %s, %s)", literalSQL(r.Related), literalsSQL(r.Protocols), r.SamePort, literalSQL(r.Event), literalSQL(r.Effect))
	}
	return "values " + strings.Join(rows, ", ")
}

// ruleKeys are the values the rules name, each once.
func ruleKeys(rules []correlate.Rule, keep func(correlate.Rule) []string) []string {
	var out []string
	for _, r := range rules {
		for _, k := range keep(r) {
			if !slices.Contains(out, k) {
				out = append(out, k)
			}
		}
	}
	return out
}

// anyOfSQL is whether col is one of keys.
func anyOfSQL(col string, keys []string) string {
	if len(keys) == 0 {
		return "false"
	}
	return col + " in (" + literalsSQL(keys) + ")"
}

// roundInputsSQL reads, in one statement, what the root chooser reads for a
// round's raised component alarms $1. cause is the correlation rules, and
// named_rule the event rules that read a value one of them names. An
// alarm of any other event rule, or raised by hand, causes nothing and nothing
// causes it. It walks as the chooser does, along the rules, each component
// passed with the value it would show there. An alarm's port is its instance
// when it reads a value a rule about a port names: any other alarm's instance
// explains nothing. With $2, each raised alarm that can cause others walks
// down, and the open, unpromoted alarms below it that it can cause are the
// round's to adopt: lockAdopted then locks them, and leaves out one another
// transaction holds, never waiting on it (adoption runs inside an ingest that may
// hold health locks, and waiting would invert ClearAlarm's row-then-health order).
// One that happened too long ago for any of it is left alone: longer than
// correlate.NoticeGap before the oldest alarm the raise could pass
// on (earliest: the raise itself, those above it, and the roots they name),
// unless the open root it names is at or below the raise and so may move.
// Then the edges above the raised and adoptable alarms' components (the union
// keeps a cycle finite; the causes of one value are merged first, so each
// component's edges are looked up once), and the open alarms a rule can read on
// a component there: the value its event rule reads, what its level does to its
// component, its port, and its own root while that root is
// still open and it is unpromoted (a root cleared or gone passes nothing on,
// so the alarm stands as a root), and the root it names as stored, open or
// not, with when that happened (adoption reads them), and its cause as stored.
// The raised alarms are always among them.
//
// A row's first column says what it is: an edge, an alarm, a shipped value an
// operator's own type of the same name has taken the place of, which the
// shipped rules then do not read, or the version of the rules, which tells a
// server that holds an older set to read them again.
func roundInputsSQL(rules []correlate.Rule) string {
	port := "''"
	if keys := ruleKeys(rules, func(r correlate.Rule) []string {
		if r.SamePort {
			return []string{r.Related}
		}
		return nil
	}); len(keys) > 0 {
		port = `(case when ` + anyOfSQL("k.key", keys) + ` and a.dedup_key like 'rule:%' then ` + ruleKeyInstanceSQL("a.dedup_key") + ` else '' end)`
	}
	shipped := ruleKeys(rules, func(r correlate.Rule) []string {
		if r.Shipped {
			return []string{r.Event, r.Related}
		}
		return nil
	})
	taken := make([]string, 0, 3)
	for _, t := range []string{"metric_type", "property_type", "event_type"} {
		taken = append(taken, `select name from `+t+` where namespace = 'local' and `+anyOfSQL("name", shipped))
	}
	return `
	with recursive cause(key, protocols, on_port, causes, effect) as (` + causeRowsSQL(rules) + `
	), named_rule(id, key) as materialized (
		select r.id, r.sample_key from component_event_rule r
		where ` + anyOfSQL("r.sample_key", ruleKeys(rules, func(r correlate.Rule) []string { return []string{r.Event, r.Related} })) + `
	), mine as (
		select a.id, a.component_id, coalesce(k.key, '') as key, l.health_effect as effect, ` + port + ` as port
		from alarm a join severity_level l on l.name = a.severity left join named_rule k on k.id = a.raised_by_rule_id
		where a.id = any($1::uuid[]) and a.component_id is not null
	), expl as (
		select distinct m.component_id as src, m.key, m.port from mine m
		where $2 and exists (select 1 from cause c where c.key = m.key and (c.effect = '' or c.effect = m.effect) and (not c.on_port or m.port <> ''))
	), down(src, src_key, port, id, key, depth) as (
		select src, key, port, src, key, 0 from expl
		union
		select down.src, down.src_key, down.port, d.dependent_component_id, c.causes, down.depth + 1
		from down join cause c on c.key = down.key
		join connection_edge d on d.provider_component_id = down.id and d.protocol = any(c.protocols) and (not c.on_port or down.depth > 0 or d.provider_port = down.port)
		where down.depth < 64
	), above(id, key) as (
		select src, key from expl
		union
		select d.provider_component_id, c.key from above join cause c on c.causes = above.key
		join connection_edge d on d.dependent_component_id = above.id and d.protocol = any(c.protocols)
	), earliest(at) as (
		select min(least(coalesce(a.event_at, a.raised_at), coalesce(r.event_at, r.raised_at))) - make_interval(secs => ` + fmt.Sprint(correlate.NoticeGap.Seconds()) + `)
		from alarm a join named_rule k on k.id = a.raised_by_rule_id left join alarm r on r.id = a.root_alarm_id
		where a.component_id in (select id from above) and a.cleared_at is null
	), adopt as (
		select a.id, a.component_id, k.key from down x
		join alarm a on a.component_id = x.id join named_rule k on k.id = a.raised_by_rule_id and k.key = x.key
		left join alarm r on r.id = a.root_alarm_id
		where x.id <> x.src and a.cleared_at is null and a.promoted_at is null and a.id <> all($1::uuid[])
		  and (coalesce(a.event_at, a.raised_at) >= (select at from earliest)
			or (r.id is not null and r.cleared_at is null and (x.src, x.src_key, x.port, r.component_id) in (select src, src_key, port, id from down)))
	), up(id, key) as (
		select component_id, key from (select component_id, key from mine union select component_id, key from adopt) s
		union
		select d.provider_component_id, c.key from up join cause c on c.causes = up.key
		join connection_edge d on d.dependent_component_id = up.id and d.protocol = any(c.protocols)
	)
	select distinct 'edge', d.dependent_component_id::text, d.provider_component_id::text, d.protocol, coalesce(d.provider_port, ''),
		null::timestamptz, '', '', false, '', null::timestamptz, '', '', '', '', '', '', '', 0::bigint
	from up join (select causes, array_agg(distinct p) as protocols from cause, unnest(protocols) as p group by causes) c on c.causes = up.key
	join connection_edge d on d.dependent_component_id = up.id and d.protocol = any(c.protocols)
	union all
	select 'alarm', a.id::text, a.component_id::text, ` + port + `, coalesce(a.raised_by_rule_id::text, ''),
		coalesce(a.event_at, a.raised_at), l.health_effect,
		case when r.cleared_at is null and a.promoted_at is null then coalesce(r.id::text, '') else '' end,
		a.id in (select id from adopt), coalesce(r.id::text, ''), coalesce(r.event_at, r.raised_at), coalesce(k.key, ''),
		coalesce(a.cause_alarm_id::text, ''), coalesce(a.correlation_rule_id::text, ''), coalesce(a.cause_component_id::text, ''),
		coalesce(a.cause_protocol, ''), coalesce(a.cause_port, ''), '', 0
	from alarm a join severity_level l on l.name = a.severity
	left join named_rule k on k.id = a.raised_by_rule_id left join alarm r on r.id = a.root_alarm_id
	where a.component_id in (select id from up) and a.cleared_at is null and (k.id is not null or a.id = any($1::uuid[]))
	union all
	select 'taken', '', '', '', '', null, '', '', false, '', null, '', '', '', '', '', '', t.name, 0 from (` + strings.Join(taken, " union ") + `) t
	union all
	select 'version', '', '', '', '', null, '', '', false, '', null, '', '', '', '', '', '', '', coalesce((select version from correlation_rule_version), 0)`
}

// read reads a round's inputs as the chooser takes them, and the version of the
// rules in the database at that moment.
func (s *ruleSet) read(ctx context.Context, q querier, raised []string, adopt bool) (correlate.Round, int64, error) {
	round := correlate.Round{Raised: raised, Adopting: adopt}
	var version int64
	taken := map[string]bool{}
	rows, err := q.Query(ctx, s.round, raised, adopt)
	if err != nil {
		return round, 0, err
	}
	var kind, a, b, c, d, effect, root, named, key, takenKey string
	var cause correlate.Cause
	var since, namedSince *time.Time
	var adoptable bool
	var is int64
	if _, err := pgx.ForEachRow(rows, []any{&kind, &a, &b, &c, &d, &since, &effect, &root, &adoptable, &named, &namedSince, &key,
		&cause.Alarm, &cause.Rule, &cause.Via, &cause.Protocol, &cause.Port, &takenKey, &is}, func() error {
		switch kind {
		case "edge":
			round.Edges = append(round.Edges, correlate.Edge{Dependent: a, Upstream: b, Protocol: c, Port: d})
		case "alarm":
			x := correlate.Alarm{ID: a, Component: b, Key: key, Instance: c, EventRule: d, Since: *since, Effect: effect, Root: root, Named: named, Cause: cause}
			if namedSince != nil {
				x.NamedSince = *namedSince
			}
			round.Alarms = append(round.Alarms, x)
			if adoptable {
				round.Adopt = append(round.Adopt, a)
			}
		case "taken":
			taken[takenKey] = true
		case "version":
			version = is
		}
		return nil
	}); err != nil {
		return round, 0, err
	}
	for _, r := range s.rules {
		if !r.Shipped || !taken[r.Event] && !taken[r.Related] {
			round.Rules = append(round.Rules, r)
		}
	}
	return round, version, nil
}

// errNotCorrelated is a round whose inputs could not be read, with the
// transaction still good: whatever asked goes on with no link.
var errNotCorrelated = errors.New("storage: the alarms could not be correlated")

// correlationWait is how long a raise waits for its round's inputs. Past it the
// alarm stands alone and people are told.
const correlationWait = 5 * time.Second

// readRound reads a round's inputs and the set of rules they were read by. It
// reads inside a savepoint, so an error leaves the transaction good and comes
// back as errNotCorrelated: a rule that cannot be asked must never lose an
// alarm. wait, when not zero, is the longest the read may take. A set older
// than the database's is read again and the round with it.
func (p *PG) readRound(ctx context.Context, tx pgx.Tx, raised []string, adopt bool, wait time.Duration) (correlate.Round, *ruleSet, error) {
	if test := p.correlationWait.Load(); test > 0 && wait > 0 {
		wait = time.Duration(test)
	}
	begin, end := `savepoint correlation`, `release savepoint correlation`
	if wait > 0 {
		begin += fmt.Sprintf(`; select set_config('omniglass.statement_timeout', current_setting('statement_timeout'), true); set local statement_timeout = %d`, wait.Milliseconds())
		end = `select set_config('statement_timeout', current_setting('omniglass.statement_timeout'), true); ` + end
	}
	if _, err := tx.Exec(ctx, begin, pgx.QueryExecModeSimpleProtocol); err != nil {
		return correlate.Round{}, nil, fmt.Errorf("storage: begin the root inputs: %w", err)
	}
	round, set, err := p.readRoundIn(ctx, tx, raised, adopt)
	if err == nil {
		if _, err := tx.Exec(ctx, end, pgx.QueryExecModeSimpleProtocol); err != nil {
			return correlate.Round{}, nil, fmt.Errorf("storage: end the root inputs: %w", err)
		}
		return round, set, nil
	}
	err = fmt.Errorf("the root inputs of %d alarms: %w", len(raised), err)
	if _, back := tx.Exec(ctx, `rollback to savepoint correlation; release savepoint correlation`, pgx.QueryExecModeSimpleProtocol); back != nil {
		return correlate.Round{}, nil, fmt.Errorf("storage: %w", err)
	}
	return correlate.Round{}, nil, fmt.Errorf("%w: %w", errNotCorrelated, err)
}

func (p *PG) readRoundIn(ctx context.Context, tx pgx.Tx, raised []string, adopt bool) (correlate.Round, *ruleSet, error) {
	set := p.correlation.Load()
	for range 4 {
		if set == nil {
			var err error
			if set, err = readRuleSet(ctx, tx); err != nil {
				return correlate.Round{}, nil, err
			}
			if set.version == 0 {
				return correlate.Round{}, nil, errors.New("no correlation rule has been written yet: the boot seed writes them")
			}
			p.correlation.Store(set)
		}
		round, version, err := set.read(ctx, tx, raised, adopt)
		if err != nil {
			return correlate.Round{}, nil, err
		}
		if version == set.version {
			return round, set, nil
		}
		set = nil
	}
	return correlate.Round{}, nil, errors.New("the correlation rules changed at every read")
}

// rootingRows is where a set of alarms stands, as parallel lists by alarm, the
// parameters rootingSQL reads.
type rootingRows struct {
	ids, roots, causes, rules, vias, protocols, ports []string
}

func rowsOf(m map[string]correlate.Rooting) rootingRows {
	r := rootingRows{ids: slices.Sorted(maps.Keys(m))}
	for _, id := range r.ids {
		x := m[id]
		r.roots, r.causes, r.rules = append(r.roots, x.Root), append(r.causes, x.Alarm), append(r.rules, x.Rule)
		r.vias, r.protocols, r.ports = append(r.vias, x.Via), append(r.protocols, x.Protocol), append(r.ports, x.Port)
	}
	return r
}

func (r rootingRows) args(more ...any) []any {
	return append([]any{r.ids, r.roots, r.causes, r.rules, r.vias, r.protocols, r.ports}, more...)
}

// rootingSQL is the rows of a rootingRows, its parameters the first seven, and
// setCauseSQL writes one's cause over the alarm a. A rule or an alarm deleted
// meanwhile leaves an id nothing answers to, which every read takes for none.
const rootingSQL = `unnest($1::uuid[], $2::text[], $3::text[], $4::text[], $5::text[], $6::text[], $7::text[]) as t(id, root, cause, rule, via, protocol, port)`

const setCauseSQL = `cause_alarm_id = nullif(t.cause, '')::uuid, correlation_rule_id = nullif(t.rule, '')::uuid,
			cause_component_id = nullif(t.via, '')::uuid, cause_protocol = nullif(t.protocol, ''), cause_port = nullif(t.port, '')`

// rootRoundTx roots a round's raised component alarms, raised in the order
// given, together, in sets: one read (readRound), the one chooser
// (correlate.Decide, which judges them in that order), one write for the
// raised alarms' roots (an alarm already rooted or closed since is left as it
// is) and, with adopt, one for the open alarms below the raised alarms that
// explain others whose roots or causes move. The components whose alarms got
// another root are marked for the sweep's health recompute (markHealthDue,
// #3102): their health locks are not waited on while their alarm rows are held.
// It reports each raised alarm it rooted, to its root. A skipped (locked) alarm
// keeps its root, or none, until it is evaluated again (the delivery tick evaluates
// its queued raise; ADR-2895 point 3). One still under an alarm that got a new
// root here is marked for the sweep's check (markBelowMoved, #3741), and so is
// every alarm that got one (markMovedRoots, #4132).
//
// When the inputs cannot be read, in time or at all, no alarm is linked: each
// stands alone and people are told.
func (p *PG) rootRoundTx(ctx context.Context, tx pgx.Tx, raised []string, adopt bool) (map[string]string, error) {
	if len(raised) == 0 {
		return nil, nil
	}
	round, set, err := p.readRound(ctx, tx, raised, adopt, correlationWait)
	if errors.Is(err, errNotCorrelated) {
		slog.Warn("alarms were not checked for a cause, so each stands alone", "facility", "rules", "alarms", len(raised), "error", err.Error())
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := lockAdopted(ctx, tx, &round); err != nil {
		return nil, err
	}
	d := correlate.Decide(round)
	rooted := map[string]string{}
	var changed []string
	if len(d.Raised) > 0 {
		rows, err := tx.Query(ctx, `update alarm a set root_alarm_id = t.root::uuid, root_gone = false, `+setCauseSQL+`, updated_at = now()
			from `+rootingSQL+`
			where a.id = t.id and a.root_alarm_id is null and a.cleared_at is null
			returning a.id::text, a.root_alarm_id::text`, rowsOf(d.Raised).args()...)
		if err != nil {
			return nil, fmt.Errorf("storage: root %d raised alarms: %w", len(d.Raised), err)
		}
		var id, root string
		if _, err := pgx.ForEachRow(rows, []any{&id, &root}, func() error { rooted[id] = root; return nil }); err != nil {
			return nil, fmt.Errorf("storage: root %d raised alarms: %w", len(d.Raised), err)
		}
		// With adopt the raised alarms are new, so nothing names one yet. The
		// delivery tick asks without it, for an alarm that has been open.
		if !adopt {
			changed = slices.Sorted(maps.Keys(rooted))
		}
	}
	if len(d.Adopted) > 0 {
		if _, err := tx.Exec(ctx, `update alarm a set root_alarm_id = nullif(t.root, '')::uuid,
				root_gone = case when t.root <> '' then false else a.root_gone end, `+setCauseSQL+`, updated_at = now()
			from `+rootingSQL+`
			where a.id = t.id and a.cleared_at is null`, rowsOf(d.Adopted).args()...); err != nil {
			return nil, fmt.Errorf("storage: adopt %d alarms: %w", len(d.Adopted), err)
		}
		moved := map[string]bool{}
		for _, a := range round.Alarms {
			if now, ok := d.Adopted[a.ID]; ok && now.Root != a.Named {
				changed = append(changed, a.ID)
				moved[a.Component] = true
			}
		}
		if err := markHealthDue(ctx, tx, moved); err != nil {
			return nil, err
		}
	}
	if err := markBelowMoved(ctx, tx, changed); err != nil {
		return nil, err
	}
	if err := markMovedRoots(ctx, tx, set, changed); err != nil {
		return nil, err
	}
	return rooted, nil
}

// movedRootsSQL is markMovedRoots's statement for these rules.
func movedRootsSQL(rules []correlate.Rule) string {
	return `with cause(key, protocols, on_port, causes, effect) as (` + causeRowsSQL(rules) + `)
		insert into alarm_root_recheck_due (component_id)
		select distinct a.component_id from unnest($1::uuid[]) as m(id) join alarm a on a.id = m.id
		join component_event_rule r on r.id = a.raised_by_rule_id
		where a.component_id is not null and exists (select 1 from connection_edge d join cause c on d.protocol = any(c.protocols)
			where d.provider_component_id = a.component_id and c.key = r.sample_key)`
}

// lockAdopted locks the open alarms a round may move and drops from it each one
// another transaction holds, or changed since it was read. It waits on no row.
// The read does not lock them: it runs inside a savepoint, and a row locked in
// one and then written outside it needs a shared lock record (a multixact) of
// its own, thousands of them for a large outage (#4174).
func lockAdopted(ctx context.Context, tx pgx.Tx, round *correlate.Round) error {
	if len(round.Adopt) == 0 {
		return nil
	}
	named := map[string]string{}
	for _, a := range round.Alarms {
		named[a.ID] = a.Named
	}
	roots := make([]string, len(round.Adopt))
	for i, id := range round.Adopt {
		roots[i] = named[id]
	}
	held, err := collectStrings(ctx, tx, `select a.id::text from alarm a join unnest($1::uuid[], $2::text[]) as o(id, root) on o.id = a.id
		where a.cleared_at is null and a.promoted_at is null and a.root_alarm_id is not distinct from nullif(o.root, '')::uuid
		for no key update of a skip locked`, round.Adopt, roots)
	if err != nil {
		return fmt.Errorf("storage: lock %d alarms an outage may take in: %w", len(roots), err)
	}
	mine := map[string]bool{}
	for _, id := range held {
		mine[id] = true
	}
	round.Adopt = slices.DeleteFunc(round.Adopt, func(id string) bool { return !mine[id] })
	return nil
}

// markMovedRoots marks, for the sweep's root check, the components of moved,
// alarms this transaction put under another root (#4132). An alarm opening below
// one at that moment may name it, or the root it had, and not have committed, so
// markBelowMoved cannot see it. The sweep checks a mark a second time once every
// older transaction has ended, and finds it then.
// Only a component something can sit behind is marked: one that a relationship
// leads down from, by a protocol a correlation rule travels along from the value
// the alarm's rule reads. It reads, and inserts marks, and waits on no one.
func markMovedRoots(ctx context.Context, tx pgx.Tx, set *ruleSet, moved []string) error {
	if len(moved) == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, set.marks, moved); err != nil {
		return fmt.Errorf("storage: mark %d alarms that got a new root: %w", len(moved), err)
	}
	return nil
}

// markBelowMoved marks, for the sweep's root check (recheckRoots), the
// components of the open caused alarms that still name one of moved, alarms
// this transaction gave a new root (#3741), as their root, or as their direct
// cause with a root that is no longer that alarm's. A chain names one root, so
// they should name the new one too. They are not moved here: that would lock
// their rows. This reads them and inserts marks, and waits on no one. Call it
// after the moved alarms' roots are written, so one that moved with them is left
// out.
//
// Each path that gives an alarm a new root calls it, but for the sweep's own
// check: that one reads everything below what it checks and moves it together.
// A clear and a promotion need no mark: they give no alarm another root.
//
// The moved alarms are read first, on their own. Joined to the alarms that name
// them, the whole list was searched again for each of those: seconds, for an
// outage that takes in thousands (#4174).
func markBelowMoved(ctx context.Context, tx pgx.Tx, moved []string) error {
	if len(moved) == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `with m as materialized (select id, root_alarm_id from alarm where id = any($1::uuid[]))
		insert into alarm_root_recheck_due (component_id)
		select a.component_id from m join alarm a on a.root_alarm_id = m.id
		where m.root_alarm_id is not null
			and a.component_id is not null and a.cleared_at is null and a.promoted_at is null
		union
		select a.component_id from m join alarm a on a.cause_alarm_id = m.id
		where a.root_alarm_id is not null and a.root_alarm_id <> coalesce(m.root_alarm_id, m.id)
			and a.component_id is not null and a.cleared_at is null and a.promoted_at is null`, moved); err != nil {
		return fmt.Errorf("storage: mark the alarms below %d moved ones: %w", len(moved), err)
	}
	return nil
}

// splitRoots is a map of alarm to root as two parallel lists, by alarm.
func splitRoots(m map[string]string) ([]string, []string) {
	ids := slices.Sorted(maps.Keys(m))
	roots := make([]string, len(ids))
	for i, id := range ids {
		roots[i] = m[id]
	}
	return ids, roots
}

// rootNow is where the chooser puts an open component alarm now, whatever root
// it names today, the zero value for a root of its own, and the rules it was
// asked by. It writes nothing. When it cannot be asked it stands alone.
func (p *PG) rootNow(ctx context.Context, tx pgx.Tx, alarmID string) (correlate.Rooting, *ruleSet, error) {
	round, set, err := p.readRound(ctx, tx, []string{alarmID}, false, correlationWait)
	if errors.Is(err, errNotCorrelated) {
		slog.Warn("an alarm whose root cleared was not checked for another cause, so it stands alone", "facility", "rules", "alarm", alarmID, "error", err.Error())
		return correlate.Rooting{}, nil, nil
	}
	if err != nil {
		return correlate.Rooting{}, nil, err
	}
	return correlate.Decide(round).Raised[alarmID], set, nil
}

// CausedSuppressed is the reason a caused alarm's notification is
// written suppressed with (#3100). It is neutral on purpose: a notification
// row is read under its own alarm's component scope, and the root may be on
// a component its reader cannot open, so the root is never denormalized into
// it. A read names the root through the alarm, under the reader's scope.
const CausedSuppressed = "caused by an upstream outage: its root alarm notifies for it"

// causedSuppression is the reason a transition of alarmID is written
// suppressed because the alarm is a caused alarm (#3100), "" when it is not:
// the alarm names a root, and the transition is its raise, or a clear of a
// raise that was never announced (every raise row suppressed, or none
// written). A raise still queued counts as announced, so its clear is
// queued too, and the delivery tick, which takes the older raise first,
// judges the clear again once the raise has settled. An alarm
// whose raise did reach people always has its clear told.
func causedSuppression(ctx context.Context, q querier, alarmID, transition string) (string, error) {
	out, err := causedSuppressions(ctx, q, []string{alarmID}, transition)
	if err != nil {
		return "", err
	}
	return out[alarmID], nil
}

// causedRootSQL, over an alarm row in an UPDATE ... RETURNING, is its
// root while it is a caused alarm (named, not promoted), ” otherwise: what a
// clear's audit image names (#3101).
// CausedCleared and CausedPromoted are what a caused alarm's clear
// and promotion read as on its timeline (#3101). Neutral, as the suppression
// reason is: the timeline is read under the alarm's own scope, and the root
// is named through the alarm read, within the reader's.
const (
	CausedCleared  = "cleared while caused by an upstream outage"
	CausedPromoted = "its root cleared and it is still failing: now a root of its own, told as raised"
)

const causedRootSQL = `case when promoted_at is null then coalesce(root_alarm_id::text, '') else '' end`

// dueCausedSQL selects the open caused alarms due for promotion at $1:
// root cleared, the raising rule's fire sustain run since, no clear pending
// on its series; or root gone (its row deleted, or the relationship that
// made it explain the alarm removed: root_gone, alarm_root_gone.sql), which
// waits on no sustain, as a system alarm's does (systemRootLostSQL). An alarm
// that never had a root has root_gone false and is never due. promoteDue
// lists them; promoteOne rechecks one.
var dueCausedSQL = `select a.id::text from alarm a
		left join alarm r on r.id = a.root_alarm_id
		left join component_event_rule er on er.id = a.raised_by_rule_id
		where a.cleared_at is null and a.promoted_at is null and a.component_id is not null
		  and ((r.cleared_at is not null and r.cleared_at + coalesce(er.fire_sustain, interval '0') <= $1)
			or (a.root_alarm_id is null and a.root_gone))
		  and not exists (select 1 from component_event_rule_state s where s.rule_id = a.raised_by_rule_id
			and s.component_id = a.component_id and s.instance = ` + ruleKeyInstanceSQL("a.dedup_key") + ` and s.pending = 'clear')`

// promoteDue promotes, as of now, every open caused alarm whose root has
// cleared and which is still failing once its raising rule's fire sustain
// has run since that clear (#3101, ADR-2895): still failing is its rule
// still firing with no clear pending on its series. Each is promoted in its
// own transaction (promoteOne). The sweep calls it.
func (p *PG) promoteDue(ctx context.Context, now time.Time) error {
	rows, err := p.pool.Query(ctx, dueCausedSQL+` order by a.id`, now)
	if err != nil {
		return fmt.Errorf("storage: due promotions: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("storage: due promotions: %w", err)
	}
	for _, id := range ids {
		if err := p.promoteOne(ctx, id, now); err != nil {
			slog.Warn("a caused alarm whose root cleared was not promoted", "facility", "rules", "alarm", id, "error", err.Error())
		}
	}
	return nil
}

// promoteOne judges one due caused alarm again under its series' rule lock and
// its row lock: still open, unpromoted, its root cleared. If another outage
// upstream now explains it, it is re-pointed there and stays a caused alarm;
// otherwise it is promoted, audited, health recomputed, and announced as
// raised through the one queue seam, as a snooze's end announces (ADR-1318).
func (p *PG) promoteOne(ctx context.Context, alarmID string, now time.Time) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin promote: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := noJIT(ctx, tx); err != nil {
		return err
	}
	var compID, compName, dedup, root string
	var ruleID *string
	if err := tx.QueryRow(ctx, `select a.component_id::text, c.name, a.dedup_key, a.raised_by_rule_id::text, coalesce(a.root_alarm_id::text, '')
		from alarm a join component c on c.id = a.component_id where a.id = $1::uuid`, alarmID).Scan(&compID, &compName, &dedup, &ruleID, &root); err != nil {
		return fmt.Errorf("storage: read alarm %s: %w", alarmID, err)
	}
	if ruleID != nil {
		if err := lockAdvisory(ctx, tx, ruleSeriesLockKey(*ruleID, compID, ruleKeyInstance(dedup))); err != nil {
			return err
		}
	}
	// The row lock in its own statement, then the recheck in the next, so
	// the recheck reads past whatever the lock waited on (a READ COMMITTED
	// statement keeps the snapshot it began with): a clear or another
	// replica's promotion committed meanwhile is seen. The recheck repeats
	// promoteDue's whole test, sustain and no clear pending included.
	if _, err := tx.Exec(ctx, `select 1 from alarm where id = $1::uuid for no key update`, alarmID); err != nil {
		return fmt.Errorf("storage: lock alarm %s: %w", alarmID, err)
	}
	var due bool
	if err := tx.QueryRow(ctx, `select exists (`+dueCausedSQL+` and a.id = $2::uuid)`, now, alarmID).Scan(&due); err != nil {
		return fmt.Errorf("storage: recheck alarm %s: %w", alarmID, err)
	}
	if !due {
		return nil
	}
	other, set, err := p.rootNow(ctx, tx, alarmID)
	if err != nil {
		return err
	}
	if other.Root != "" && other.Root != alarmID {
		if _, err := tx.Exec(ctx, `update alarm a set root_alarm_id = t.root::uuid, root_gone = false, `+setCauseSQL+`, updated_at = now()
			from `+rootingSQL+` where a.id = t.id`, rowsOf(map[string]correlate.Rooting{alarmID: other}).args()...); err != nil {
			return fmt.Errorf("storage: re-root alarm %s: %w", alarmID, err)
		}
		// One below it, asked before it in this sweep, may name it by now.
		if err := markBelowMoved(ctx, tx, []string{alarmID}); err != nil {
			return err
		}
		// Its root had cleared or was gone, so one opening below it now names it.
		if err := markMovedRoots(ctx, tx, set, []string{alarmID}); err != nil {
			return err
		}
		if err := p.RecomputeHealth(ctx, tx, compID); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	var promoted time.Time
	if err := tx.QueryRow(ctx, `update alarm set promoted_at = now(), updated_at = now()
		where id = $1::uuid and cleared_at is null and promoted_at is null returning promoted_at`, alarmID).Scan(&promoted); errors.Is(err, pgx.ErrNoRows) {
		return nil
	} else if err != nil {
		return fmt.Errorf("storage: promote alarm %s: %w", alarmID, err)
	}
	if err := writeAlarmAudit(ctx, tx, "", "promote", alarmID, map[string]any{"promoted_at": nil, "root_alarm_id": root},
		map[string]any{"component": compName, "dedup_key": dedup, "promoted_at": promoted, "root_alarm_id": root, "Message": CausedPromoted}); err != nil {
		return err
	}
	if err := p.RecomputeHealth(ctx, tx, compID); err != nil {
		return err
	}
	if err := p.queueNotificationsTx(ctx, tx, compID, alarmID, TransitionRaised); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// takeRootRechecksSQL takes the marks due a check and reports their
// components. A transaction that was open when a relationship went may have
// read it already and commit a quiet alarm later, so each mark is checked
// twice. The first check stamps it with the sweep's own transaction id, which
// is given out after the removal committed. The second runs once every
// transaction with a lower id has ended: it sees all they wrote, and the mark
// goes. (The stamp is not the snapshot's xmax: that is one past the newest
// finished transaction, and a newer one may still be running.) Postgres
// counts the open transactions of the whole server, so a long one anywhere
// only makes the second check later. A mark another server holds is skipped:
// that server is checking it.
const takeRootRechecksSQL = `with due as (
		select ctid as at, component_id, recheck_after is not null as last from alarm_root_recheck_due
		where recheck_after is null or recheck_after <= pg_snapshot_xmin(pg_current_snapshot())
		for update skip locked
	), gone as (
		delete from alarm_root_recheck_due m using due where m.ctid = due.at and due.last
	), kept as (
		update alarm_root_recheck_due m set recheck_after = pg_current_xact_id() from due where m.ctid = due.at and not due.last
	)
	select distinct component_id::text from due`

// recheckRoots checks again the open caused alarms below every marked
// component (alarm_root_recheck_due): one whose relationship was removed or
// changed, which the trigger on connection_edge marks (#3663), one with a
// caused alarm when the defined causes shipped, or when they became rules,
// which those migrations marked (#3737, #4174), one with an alarm under another
// that got a new root (markBelowMoved, #3741), or one whose alarm got one
// (markMovedRoots, #4132). The alarms to check are the open, unpromoted ones
// on it and on everything below it that name a still-open root. They are read
// together and decided together (correlate.Recheck): the same root, nothing
// to do; another open alarm, it moves there and stays quiet; none, its root
// is dropped, which sets root_gone, and promoteDue, next in the sweep, tells
// it once, after asking again what roots it. A read that fails moves nothing:
// what is already grouped stays so, and the marks are there for the next sweep.
//
// A switch can have thousands of alarms below it, so no alarm is locked while
// the answers are worked out: the one write at the end takes the rows that
// move, and only where the alarm still names the root it was read with. It
// waits on no row and no health lock: the components whose cause moved are
// marked for the sweep's health recompute, and one whose alarm another
// transaction holds, or changed since, is marked for another check. The
// marks go in the same transaction as the work, so a failure leaves them for
// the next sweep.
func (p *PG) recheckRoots(ctx context.Context) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin root recheck: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	marked, err := collectStrings(ctx, tx, takeRootRechecksSQL)
	if err != nil {
		return fmt.Errorf("storage: take root rechecks: %w", err)
	}
	if len(marked) == 0 {
		return nil
	}
	if err := p.recheckBelow(ctx, tx, marked); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// recheckBelow is recheckRoots for the marked components it took, in tx.
func (p *PG) recheckBelow(ctx context.Context, tx pgx.Tx, marked []string) error {
	if err := noJIT(ctx, tx); err != nil {
		return err
	}
	ids, err := collectStrings(ctx, tx, `with recursive down(id, depth) as (
			select unnest($1::uuid[]), 0
			union
			select d.dependent_component_id, down.depth + 1 from connection_edge d join down on d.provider_component_id = down.id where down.depth < 64
		)
		select a.id::text from alarm a join alarm r on r.id = a.root_alarm_id and r.cleared_at is null
		where a.component_id in (select id from down) and a.cleared_at is null and a.promoted_at is null
		order by a.id`, marked)
	if err != nil {
		return fmt.Errorf("storage: alarms to check for a root: %w", err)
	}
	if len(ids) == 0 {
		return nil
	}
	round, _, err := p.readRound(ctx, tx, ids, false, 0)
	if err != nil {
		return err
	}
	return moveRoots(ctx, tx, round, correlate.Recheck(round))
}

// moveRoots writes the roots and causes recheckRoots decided, in one statement.
func moveRoots(ctx context.Context, tx pgx.Tx, round correlate.Round, move map[string]correlate.Rooting) error {
	if len(move) == 0 {
		return nil
	}
	was := map[string]correlate.Alarm{}
	for _, a := range round.Alarms {
		was[a.ID] = a
	}
	to := rowsOf(move)
	old := make([]string, len(to.ids))
	for i, id := range to.ids {
		old[i] = was[id].Root
	}
	wrote, err := collectStrings(ctx, tx, `with t as (
			select t.*, o.root as old from `+rootingSQL+` join unnest($1::uuid[], $8::uuid[]) as o(id, root) on o.id = t.id
		), mine as (
			select a.id from alarm a join t on t.id = a.id
			where a.root_alarm_id = t.old and a.cleared_at is null and a.promoted_at is null
			for no key update of a skip locked
		)
		update alarm a set root_alarm_id = nullif(t.root, '')::uuid, root_gone = (t.root = ''), `+setCauseSQL+`, updated_at = now()
		from t where a.id = t.id and a.id in (select id from mine) returning a.id::text`, to.args(old)...)
	if err != nil {
		return fmt.Errorf("storage: move %d alarms off their roots: %w", len(to.ids), err)
	}
	moved, done := map[string]bool{}, map[string]bool{}
	for _, id := range wrote {
		done[id] = true
		if move[id].Root != was[id].Root {
			moved[was[id].Component] = true
		}
	}
	var again []string
	for _, id := range to.ids {
		if !done[id] {
			again = append(again, was[id].Component)
		}
	}
	if len(again) > 0 {
		if _, err := tx.Exec(ctx, `insert into alarm_root_recheck_due (component_id) select distinct unnest($1::uuid[])`, again); err != nil {
			return fmt.Errorf("storage: mark root rechecks: %w", err)
		}
	}
	return markHealthDue(ctx, tx, moved)
}

// noJIT keeps Postgres from compiling this transaction's statements. It
// prices the walk over relationships (roundInputsSQL) far above what it costs
// and, with its default on, compiles it each time: about 50 ms for a read of
// 1 ms, once for each alarm a sweep tells (#3609 asks this of every evaluator
// statement).
func noJIT(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, `set local jit = off`); err != nil {
		return fmt.Errorf("storage: turn jit off: %w", err)
	}
	return nil
}

// collectStrings runs a query of one text column and returns its rows.
func collectStrings(ctx context.Context, q querier, sql string, args ...any) ([]string, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// markHealthDue marks components whose cause moved under a write that must
// not wait on their health locks (#3102): plain inserts, which wait on no
// one. recomputeHealthDue, on the sweep, recomputes them.
func markHealthDue(ctx context.Context, q txQuerier, ids map[string]bool) error {
	if len(ids) == 0 {
		return nil
	}
	list := make([]string, 0, len(ids))
	for id := range ids {
		list = append(list, id)
	}
	if _, err := q.Exec(ctx, `insert into health_recompute_due (component_id) select unnest($1::uuid[])`, list); err != nil {
		return fmt.Errorf("storage: mark health due: %w", err)
	}
	return nil
}

// recomputeHealthDue recomputes, each in its own transaction, the health of
// every marked component, clearing its marks there: a mark written after
// the read waits for the next sweep. A component gone since is dropped.
func (p *PG) recomputeHealthDue(ctx context.Context) error {
	rows, err := p.pool.Query(ctx, `select distinct component_id::text from health_recompute_due`)
	if err != nil {
		return fmt.Errorf("storage: read health due: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("storage: read health due: %w", err)
	}
	for _, id := range ids {
		if err := p.recomputeOneDue(ctx, id); err != nil {
			slog.Warn("a component's health could not be recomputed; its mark stays for the next sweep", "facility", "health", "component", id, "error", err.Error())
		}
	}
	return nil
}

func (p *PG) recomputeOneDue(ctx context.Context, id string) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin health due: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `delete from health_recompute_due where component_id = $1::uuid`, id); err != nil {
		return fmt.Errorf("storage: clear health due %s: %w", id, err)
	}
	var exists bool
	if err := tx.QueryRow(ctx, `select exists (select 1 from component where id = $1::uuid)`, id).Scan(&exists); err != nil {
		return fmt.Errorf("storage: health due %s: %w", id, err)
	}
	if exists {
		if err := p.RecomputeHealth(ctx, tx, id); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
