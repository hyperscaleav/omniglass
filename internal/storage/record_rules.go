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
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hyperscaleav/omniglass/internal/rules"
)

// What a change of subject asks of the rules. A component or system that gained
// a record's values, or lost them, has a 'rules' row in record_value_move from
// the link's own transaction until all the values have moved. While it stands:
//
//   - a rule on current values evaluates as ever: the current values changed
//     hands with the link (giveSubject), and the write that made it woke those
//     rules (linked);
//   - a rule that looks back over time waits (waitsSQL), since the history it
//     would read is part here and part there.
//
// lookAgain ends the wait: every rule there evaluates once more.

// waitsSQL is whether the owner (an SQL expression of its id) has values still
// changing hands, so that no rule looks back over its history. It belongs in
// the statement that reads the history, which then sees both at one instant.
func waitsSQL(owner string) string {
	return `exists (select 1 from record_value_move w where w.lane = 'rules' and coalesce(w.component_id, w.system_id) = ` + owner + `)`
}

// noteRules has the owner's rules look again though no value moves: its link
// ended.
func noteRules(ctx context.Context, tx pgx.Tx, record, kind, owner string) error {
	component, system := relationshipEndArc(kind, owner)
	if _, err := tx.Exec(ctx, `insert into record_value_move (lane, record_id, component_id, system_id)
		values ('rules', nullif($1, '')::uuid, $2::uuid, $3::uuid)`, record, component, system); err != nil {
		return fmt.Errorf("storage: note whose rules look again: %w", err)
	}
	return nil
}

// noteServiceGone is noteLost and noteRules for everything the live links of a service name,
// as it is about to be deleted with all it reported.
func (p *PG) noteServiceGone(ctx context.Context, tx pgx.Tx, service string) error {
	for _, kind := range []string{rules.OwnerComponent, rules.OwnerSystem} {
		var owners []string
		if err := tx.QueryRow(ctx, `select coalesce(array_agg(distinct r.downstream_`+kind+`_id::text), '{}') from `+recordRows+` r
			where r.upstream_component_id = $1::uuid and r.ended_at is null and r.downstream_`+kind+`_id is not null`, service).Scan(&owners); err != nil {
			return fmt.Errorf("storage: read what the service's records were about: %w", err)
		}
		if err := p.noteLost(ctx, tx, kind, owners, service, ""); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `insert into record_value_move (lane, component_id, system_id)
		select distinct 'rules', r.downstream_component_id, r.downstream_system_id from `+recordRows+` r
		where r.upstream_component_id = $1::uuid and r.ended_at is null`, service); err != nil {
		return fmt.Errorf("storage: note what the service's records were about: %w", err)
	}
	return nil
}

// linked follows relationships made, once each has committed: the rules on
// current values evaluate what the records say now, and the rest of the values
// are filled in behind the write. A failure is said and costs a wait: the rules
// look again when the values are in, as they do when this process ends here.
func (p *PG) linked(ctx context.Context, relationships ...string) {
	if len(relationships) == 0 {
		return
	}
	if err := p.sampleWrite(ctx, "wake the rules of what was linked", func(ctx context.Context, tx pgx.Tx) error {
		var comps, systems []string
		if err := tx.QueryRow(ctx, `select coalesce(array_agg(distinct r.downstream_component_id::text) filter (where r.downstream_component_id is not null), '{}'),
				coalesce(array_agg(distinct r.downstream_system_id::text) filter (where r.downstream_system_id is not null), '{}')
			from `+recordRows+` r where r.id = any($1::uuid[])`, relationships).Scan(&comps, &systems); err != nil {
			return fmt.Errorf("storage: read what was linked: %w", err)
		}
		return p.wakeOwners(ctx, tx, comps, systems)
	}); err != nil {
		slog.Warn("the rules of a component just linked look at it later", "facility", "match", "error", err.Error())
	}
	p.settleRecordValues()
}

// wakeOwners has every rule that reads the components and systems evaluate what
// they say now, whatever was evaluated before: what reported a value, or whether
// anything does, has changed.
func (p *PG) wakeOwners(ctx context.Context, tx pgx.Tx, comps, systems []string) error {
	// The systems the components are in, and the systems the systems are in.
	rows, err := tx.Query(ctx, `select distinct downstream_system_id::text from membership_relationship
		where upstream_component_id = any($1::uuid[]) or upstream_system_id = any($2::uuid[])`, comps, systems)
	if err != nil {
		return fmt.Errorf("storage: read the systems of components whose values changed hands: %w", err)
	}
	in, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("storage: read the systems of components whose values changed hands: %w", err)
	}
	reading := slices.Compact(slices.Sorted(slices.Values(slices.Concat(systems, in))))
	return p.rerunRules(ctx, tx, dataChange{kind: changedValues, components: comps, systems: reading})
}

// wakeComponents evaluates again, on the newest value each series of comps says
// now, the series that enabled event rules read, in the write's transaction:
// each is marked due, and woken after the commit. With nil ports that is every
// series a rule reads. Otherwise the write changed what is connected to those
// ports, and only what port-reading rules need for them is read (portRulesSQL).
// lost is the ports that lost a network link, noted on the marks so the
// evaluation can close what the link was the cause of.
func (p *PG) wakeComponents(ctx context.Context, tx pgx.Tx, comps, ports, lost []string) error {
	if len(comps) == 0 {
		return nil
	}
	var err error
	// A port change (ports is not nil) reads only for the rules that read ports.
	portChange := ports != nil
	args := []any{comps}
	if portChange {
		args = append(args, ports)
	}
	// read is whether a rule of the lane reads the series at alias.
	read := func(alias, lane string) string {
		if portChange {
			return `exists (select 1 from ruled d where d.sample_key = t.name and d.sample_lane = '` + lane + `'
				and (` + alias + `.instance = any($2::text[]) or d.every))`
		}
		return `exists (select 1 from component_event_rule r where r.enabled and r.sample_key = t.name and r.sample_lane = '` + lane + `')`
	}
	// The property series a record's values are on are the ones stamped
	// observed. A port's rules also read a calculated property, which no batch
	// stamps, so for them the series are the rows' own.
	// Only a value something still reports is evaluated again, as a rule's other
	// reads count it (liveSampleSQL): one whose endpoint is gone is stored still,
	// and evaluating it would open an alarm from a reading nobody makes.
	transports, native := textArrayLiteral(transportNames()), textArrayLiteral(nativeKeys())
	properties := `select o.owner_id::text, 'property', t.name, o.instance, n.source, n.ts, 0, coalesce(n.value #>> '{}', '')
		from property_observed o join property_type_in_effect() t on t.id = o.property_type_id
		cross join lateral (select p.source, p.ts, p.value, p.upstream_component_id, p.record_id from property p
			where p.component_id = o.owner_id and p.property_type_id = o.property_type_id and p.instance = o.instance
				and p.provenance = o.provenance and ` + observerStampSQL("p.source", "p.upstream_component_id") + ` = o.observer
				and ` + rowStandsSQL("p", rules.OwnerComponent) + `
			order by p.ts desc, p.id desc limit 1) n
		where o.owner_id = any($1::uuid[]) and o.provenance in ('observed', 'calculated') and ` + read("o", "property") + `
			and (o.provenance <> 'observed' or ` + liveInstanceSQL("o.instance", "n.source", "n.upstream_component_id", "n.record_id", "n.ts",
		"'component'", "o.owner_id", transports, "t.name", native) + `)`
	if portChange {
		// Inside a write's transaction the cost must not grow with what a series
		// has ever said, so each step is one index probe: the instances of the
		// property, each instance's observers (observerWalkSQL), and each
		// observer's newest row, with the newest row no observer reported.
		const of = `p.component_id = w.component_id and p.property_type_id = w.type_id`
		const its = `x.component_id = s.component_id and x.property_type_id = s.type_id and x.instance = s.instance`
		properties = `(with recursive want as (select c.id as component_id, t.id as type_id, t.name
				from unnest($1::uuid[]) c(id) cross join property_type_in_effect() t
				where exists (select 1 from ruled d where d.sample_key = t.name and d.sample_lane = 'property')),
			walk as (
				select w.component_id, w.type_id, w.name, f.instance from want w cross join lateral (
					select p.instance from property p where ` + of + ` order by p.instance limit 1) f
				union all
				select w.component_id, w.type_id, w.name, f.instance from walk w cross join lateral (
					select p.instance from property p where ` + of + ` and p.instance > w.instance order by p.instance limit 1) f)
			select s.component_id::text, 'property', t.name, s.instance, n.source, n.ts, 0, coalesce(n.value #>> '{}', '')
			from walk s cross join lateral (select s.name) t cross join lateral (
				` + observerWalkSQL("s.component_id", "s.type_id", "s.instance") + `
				select o.source, o.ts, o.value from src cross join lateral (select q.source, q.ts, q.value from (
						` + newestObservedSQL("component_id", "s.component_id", "s.type_id", "s.instance", "src.source", "value") + `) q
					where ` + linkStandsSQL("q.upstream_component_id", "q.record_id", "q.ts", "'component'", "s.component_id") + `
						and ` + notOverSQL("q.upstream_component_id", "s.component_id", "s.type_id", "q.ts") + `
						and ` + liveInstanceSQL("s.instance", "q.source", "q.upstream_component_id", "q.record_id", "q.ts", "'component'", "s.component_id", transports, "s.name", native) + `
					order by q.ts desc, q.id desc limit 1) o
				union all
				-- A calculated value, under whatever was declared since. A calc
				-- rule writes its component's own value alone.
				select u.source, u.ts, u.value from (select * from property x where ` + its + ` and x.provenance = 'calculated'
						and s.instance = '' and exists (select 1 from component_calc_rule cr where cr.output_property_type_id = s.type_id)
					order by x.ts desc, x.id desc limit 1) u
					where ` + rowStandsSQL("u", rules.OwnerComponent) + `) n
			where ` + read("s", "property") + `)`
	}

	// A port change reads only the lanes a port rule is on: planning a read of
	// the metric lane locks every one of its partitions for the rest of the write.
	lanes := []string{string(rules.LaneMetric), string(rules.LaneProperty)}
	if portChange {
		if lanes, err = collectStrings(ctx, tx, portLanesSQL); err != nil {
			return fmt.Errorf("storage: read which rules read ports: %w", err)
		}
	}
	var reads []string
	if slices.Contains(lanes, string(rules.LaneMetric)) {
		days, err := p.metricLaneOf(ctx, tx)
		if err != nil {
			return err
		}
		reads = append(reads, `
		select s.owner_id::text, 'metric', t.name, s.instance, s.source, n.ts, n.value, ''
		from metric_series s join metric_type_in_effect() t on t.id = s.metric_type_id
		cross join lateral (`+metricNewestSQL("s.id", days)+`) n
		where s.owner_id = any($1::uuid[]) and s.owner_kind = 'component' and s.provenance in ('observed', 'calculated') and `+read("s", "metric")+`
			and `+seriesStandsSQL("s", "n.ts")+` and `+liveSampleSQL(transports, native))
	}
	if slices.Contains(lanes, string(rules.LaneProperty)) {
		reads = append(reads, properties, handSeriesSQL(read("s", "property")))
	}
	if len(reads) == 0 {
		return nil
	}
	query := strings.Join(reads, `
		union all
		`)
	if portChange {
		query = `with ruled as materialized (` + portRulesSQL + `)
		select * from (` + query + `) q`
	}
	rows, err := tx.Query(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("storage: read what components say now: %w", err)
	}
	newest := map[seriesMark]newestSample{}
	var m seriesMark
	var lane, text string
	var at time.Time
	var number float64
	if _, err := pgx.ForEachRow(rows, []any{&m.component, &lane, &m.key, &m.instance, &m.source, &at, &number, &text}, func() error {
		m.lane = rules.Lane(lane)
		n := newestSample{ts: at, value: number, unparked: true}
		if m.lane == rules.LaneProperty {
			n.value = text
		}
		if have, ok := newest[m]; !ok || at.After(have.ts) {
			newest[m] = n
		}
		return nil
	}); err != nil {
		return fmt.Errorf("storage: read what components say now: %w", err)
	}
	if len(newest) == 0 {
		return nil
	}
	series := make([]seriesMark, 0, len(newest))
	for m := range newest {
		series = append(series, m)
	}
	slices.SortFunc(series, compareMarks)
	c, ln, k, in, sr, tss := markColumns(series, func(m seriesMark) time.Time { return newest[m].ts })
	if _, err := tx.Exec(ctx, dueMarkAnywaySQL, c, ln, k, in, sr, tss); err != nil {
		return fmt.Errorf("storage: mark what components say now due: %w", err)
	}
	if len(lost) > 0 {
		// The rows the insert above wrote, and holds.
		if _, err := tx.Exec(ctx, `update component_event_due d set lost_ports = array(select distinct unnest(coalesce(d.lost_ports, '{}') || $6::text[]))
			from unnest($1::uuid[], $2::text[], $3::text[], $4::text[], $5::text[]) k(c, l, k, i, s)
			where d.component_id = k.c and d.lane = k.l and d.key = k.k and d.instance = k.i and d.source = k.s`, c, ln, k, in, sr, lost); err != nil {
			return fmt.Errorf("storage: note the ports that lost a link: %w", err)
		}
	}
	wakes := make([]Wake, len(series))
	for i, m := range series {
		wakes[i] = Wake{Lane: m.lane, Component: m.component, Key: m.key, Instance: m.instance, Source: m.source,
			TS: newest[m].ts, Value: newest[m].value, Unparked: true}
	}
	p.afterCommit(ctx, tx, func() {
		p.resolveEvalKeys(ctx, wakes)
		p.wakeHolder().Wake(ctx, wakes)
	}, true)
	return nil
}

// ClearReasonLinkEnded is why an alarm cleared that stood on a record's value
// alone: the record is not about the component any more.
const ClearReasonLinkEnded = "link_ended"

// lookedAgain is one 'rules' row: the component or system, whether the record
// left it rather than came to it, and whether the record's values still move.
type lookedAgain struct {
	id                int64
	component, system string
	left, moving      bool
	// gone is why a row of an endpoint or a driver was written (#4547), the
	// zero value on a link's.
	gone clearCause
}

// lookAgain has the rules look again at up to subjectSeriesAtOnce components
// and systems whose values have finished changing hands, and says whether it
// found any. What a rule holds on a value that left (an open alarm, a streak)
// it lets go of, as actorID, the alarm clearing with ClearReasonLinkEnded; what
// another value holds up stays. What a server that stops part way left, and what
// it could not let go of though a second try may (releaseMayPass), the next look
// does again: the component's row stays until then.
//
// only, when set, is the one component or system to look at, at once: a rule on
// its current values lets go before the record's older values have moved, and
// the look at them stays for later.
func (p *PG) lookAgain(ctx context.Context, actorID, only string) (bool, error) {
	looked, held, err := p.heldByLeft(ctx, only)
	if err != nil || len(looked) == 0 {
		return false, err
	}
	gone := map[string]clearCause{}
	for _, l := range looked {
		if l.gone.reason != "" && l.component != "" {
			gone[l.component] = l.gone
		}
	}
	kept := map[string]bool{}
	// A missing table row's alarm is kept: releaseSeries lets nothing go (instanceHeld).
	for _, h := range held {
		cause, ok := gone[h.component]
		if !ok {
			cause = clearCause{ClearReasonLinkEnded, "what it stood on was removed"}
		} else if ends, err := p.leftToTableEnd(ctx, h.component, h.instance); err != nil {
			return false, err
		} else if ends {
			continue
		}
		if _, err := p.releaseSeries(ctx, actorID, h, cause); err != nil {
			slog.Warn("a rule held on a record that left could not be released", "facility", "rules", "rule", h.ruleID, "component", h.component, "error", err.Error())
			kept[h.component] = kept[h.component] || releaseMayPass(ctx, err)
		}
	}
	var ids []int64
	var comps, systems, lost, lostSystems []string
	for _, l := range looked {
		if l.moving || kept[l.component] {
			continue
		}
		ids = append(ids, l.id)
		if l.gone.reason != "" && l.component != "" {
			lost = append(lost, l.component)
		} else if l.gone.reason != "" {
			lostSystems = append(lostSystems, l.system)
		}
		if l.component != "" {
			comps = append(comps, l.component)
		} else {
			systems = append(systems, l.system)
		}
	}
	if len(ids) == 0 {
		return false, nil
	}
	// The wait ends with the marks: an evaluation sees both or neither.
	return true, p.sampleWrite(ctx, "have rules look again", func(ctx context.Context, tx pgx.Tx) error {
		// A delete of one of them takes its row and then these (Locking).
		if _, err := tx.Exec(ctx, `select 1 from component where id = any($1::uuid[]) order by id for key share`, comps); err != nil {
			return fmt.Errorf("storage: hold the components the rules look at again: %w", err)
		}
		if _, err := tx.Exec(ctx, `select 1 from system where id = any($1::uuid[]) order by id for key share`, systems); err != nil {
			return fmt.Errorf("storage: hold the systems the rules look at again: %w", err)
		}
		if _, err := tx.Exec(ctx, `delete from record_value_move where id = any($1::bigint[])`, ids); err != nil {
			return fmt.Errorf("storage: end a wait for values: %w", err)
		}
		if len(lost)+len(lostSystems) > 0 {
			if err := lockLostValues(ctx, tx, slices.Concat(lost, lostSystems)...); err != nil {
				return err
			}
			if err := p.noteGone(ctx, tx, rules.OwnerComponent, sortedUnique(lost)); err != nil {
				return err
			}
			if err := p.noteGone(ctx, tx, rules.OwnerSystem, sortedUnique(lostSystems)); err != nil {
				return err
			}
		}
		if err := settleLost(ctx, tx, slices.Concat(comps, systems)); err != nil {
			return err
		}
		return p.wakeOwners(ctx, tx, sortedUnique(comps), sortedUnique(systems))
	})
}

// releaseMayPass is whether a release that failed may pass when it is tried again:
// another write held its locks, or the server or the database was going away.
// Any other failure is said and not kept: it would fail the same way on every
// pass, and rules that look back would wait there for good.
func releaseMayPass(ctx context.Context, err error) bool {
	var pg *pgconn.PgError
	return ctx.Err() != nil || isDeadlock(err) || errors.As(err, &pg) && pg.Code == "55P03" || DatabaseUnavailable(err)
}

func sortedUnique(ids []string) []string { return slices.Compact(slices.Sorted(slices.Values(ids))) }

// heldByLeft reads the 'rules' rows lookAgain takes, and every series a rule
// holds something on at a component a record left.
//
// An evaluation in flight may have read the record's value before the link
// ended and not have committed what it raised, so the read comes after every
// evaluation in flight has (waitOutEvaluations). One that starts after it reads
// the link as it is now (evaluateBatch).
func (p *PG) heldByLeft(ctx context.Context, only string) (looked []lookedAgain, held []ruleHeld, err error) {
	rows, err := p.pool.Query(ctx, `select m.id, coalesce(m.component_id::text, ''), coalesce(m.system_id::text, ''),
			coalesce(m.gone_reason, ''), coalesce(m.gone_detail, ''),
			m.record_id is null or not exists (select 1 from service_record s join `+recordRows+` r
				on r.upstream_component_id = s.service_id and r.key_id = s.key_id and r.value = s.value and r.ended_at is null
					and coalesce(r.downstream_component_id, r.downstream_system_id) = coalesce(m.component_id, m.system_id)
				where s.id = m.record_id), v.moving
		from record_value_move m
		cross join lateral (select exists (select 1 from record_value_move o where o.record_id = m.record_id and o.lane <> 'rules') as moving) v
		where m.lane = 'rules' and (coalesce(m.component_id, m.system_id) = nullif($1, '')::uuid or $1 = '' and not v.moving)
		order by m.id limit $2`, only, subjectSeriesAtOnce)
	if err != nil {
		return nil, nil, fmt.Errorf("storage: read whose rules look again: %w", err)
	}
	looked, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (l lookedAgain, err error) {
		return l, row.Scan(&l.id, &l.component, &l.system, &l.gone.reason, &l.gone.message, &l.left, &l.moving)
	})
	if err != nil {
		return nil, nil, fmt.Errorf("storage: read whose rules look again: %w", err)
	}
	var comps, left []string
	for _, l := range looked {
		if l.left {
			left = append(left, l.component+l.system)
		}
		if l.left && l.component != "" {
			comps = append(comps, l.component)
		}
	}
	if len(left) == 0 {
		return looked, nil, nil
	}
	// A system's rules are all looked at again by their mark, so there is
	// nothing in flight to wait for.
	if len(comps) > 0 {
		if err := p.waitOutEvaluations(ctx); err != nil {
			return nil, nil, err
		}
	}
	// When a value was last seen from a service that says nothing here now goes
	// with it. Each time held is one probe of its own series (saidBySQL).
	rows, err = p.pool.Query(ctx, `with gone as materialized (select o.owner_id, o.property_type_id, o.instance, o.observer from property_observed o
				where o.owner_id = any($2::uuid[]) and o.provenance = 'observed' and o.observer ~ '^[0-9a-f-]{36}/'
					and `+saidBySQL(rules.OwnerComponent)+` is null and `+saidBySQL(rules.OwnerSystem)+` is null),
			stamps as (delete from property_observed o using gone g where o.owner_id = g.owner_id and o.property_type_id = g.property_type_id
				and o.instance = g.instance and o.provenance = 'observed' and o.observer = g.observer)
		select distinct h.rule_id::text, h.component_id::text, h.instance from (select * from `+heldRulesSQL()+` f(rule_id, component_id, instance)
			union select rule_id, component_id, instance from component_event_rule_state) h
		where h.component_id = any($1::uuid[]) order by 1, 2, 3`, comps, left)
	if err != nil {
		return nil, nil, fmt.Errorf("storage: read what rules hold on a record that left: %w", err)
	}
	held, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (h ruleHeld, err error) {
		return h, row.Scan(&h.ruleID, &h.component, &h.instance)
	})
	if err != nil {
		return nil, nil, fmt.Errorf("storage: read what rules hold on a record that left: %w", err)
	}
	return looked, held, nil
}

// saidBySQL is one row that a last seen time o's service said of o's owner, of the
// kind, in o's series, null when none is left. As a value of its own with a limit it
// is always a probe of that series: as a "not exists" Postgres may read the whole
// table, or all the owner ever said, once for each time a link or a value ends.
func saidBySQL(kind string) string {
	return `(select p.id from property p where p.` + kind + `_id = o.` + kind + `_id and p.property_type_id = o.property_type_id and p.instance = o.instance
		and p.upstream_component_id::text = split_part(o.observer, '/', 1) order by p.ts desc limit 1)`
}

// evaluationWait is how long waitOutEvaluations waits before it leaves the look
// for a later pass. A test may give its gateway longer (PG.evaluationWait).
const evaluationWait = 2 * time.Second

// errEvaluationsInFlight is a wait for evaluations that ran out. What waited
// stays written down, and the next pass waits again.
var errEvaluationsInFlight = errors.New("storage: an evaluation begun before a link changed has not ended")

// waitOutEvaluations waits until every evaluation and every rule write in flight
// as it is called has ended. Each holds a row of component_event_rule from its
// first statement to its end, which shows as a lock on the table held by its
// transaction. It takes no lock of its own, so nothing ever waits for it, an
// evaluation that starts meanwhile least of all; and it waits only for those
// there were, so a busy fleet cannot keep it waiting.
func (p *PG) waitOutEvaluations(ctx context.Context) error {
	const holding = `select coalesce(array_agg(distinct virtualtransaction), '{}') from pg_locks where locktype = 'relation' and relation = 'component_event_rule'::regclass
		and database = (select oid from pg_database where datname = current_database()) and mode = 'RowShareLock' and granted
		and ($1::text[] is null or virtualtransaction = any($1::text[]))`
	var left []string
	pause, budget := time.Millisecond, evaluationWait
	if d := time.Duration(p.evaluationWait.Load()); d > 0 {
		budget = d
	}
	for giveUp := time.Now().Add(budget); ; pause = min(2*pause, 50*time.Millisecond) {
		if err := p.pool.QueryRow(ctx, holding, left).Scan(&left); err != nil {
			return fmt.Errorf("storage: read the evaluations in flight: %w", err)
		}
		if len(left) == 0 {
			return nil
		}
		if time.Now().After(giveUp) {
			return errEvaluationsInFlight
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pause):
		}
	}
}

// payDueStreaks acts, before a link ends, on every streak of its component that
// has run out, as the sweep would have had it come first: an end lets go of what
// the record held there, and must not swallow an alarm that was already owed.
func (p *PG) payDueStreaks(ctx context.Context, tx pgx.Tx, r *Relationship) error {
	if r.DownstreamKind != rules.OwnerComponent {
		return nil
	}
	now, err := dbNow(ctx, tx)
	if err != nil {
		return err
	}
	dues, err := dueStreaksOn(ctx, tx, now, r.DownstreamID)
	if err != nil || len(dues) == 0 {
		return err
	}
	return p.sweepStreaksIn(ctx, tx, dues)
}

// onceMoved runs a write that places a record, and when the record's values are
// still moving for the change before it, finishes that and runs it again. Two
// changes in flight at once could each claim one sample.
func onceMoved[T any](ctx context.Context, p *PG, write func() (T, error)) (T, error) {
	for {
		v, err := write()
		var moving *valuesMovingError
		if !errors.As(err, &moving) {
			return v, err
		}
		if err := p.settleRecord(ctx, moving.record); err != nil {
			return v, err
		}
	}
}

// valuesMovingError names the record whose values are still moving.
type valuesMovingError struct{ record string }

func (e *valuesMovingError) Error() string {
	return "storage: the values of record " + e.record + " are still changing hands"
}
