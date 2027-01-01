package storage

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
)

// Giving the values stored under a record their subject. A link says what a
// record is about from a time on, so every value the record sent in that time
// is about it, whatever it was about before. A purged link was never true, so
// the values that came through it go back to having no subject.
//
// It is in two parts. giveSubject runs in the link's own transaction: a metric
// series is one row however many samples it holds, so the series whose samples
// are all, or mostly, in the link's time change subject there, with the newest
// row of each property. What is left (samples on the wrong side of the start,
// and the rows of the other lanes) is written down in record_value_move, which
// SettleRecordValues works through (record_fill.go), a bounded slice a
// transaction. The rules then look again (record_rules.go).
//
// # What is worked out from a value
//
// A value's subject is stored on the value, so everything worked out from a
// value must hear when the subject changes. These hold something worked out
// from a value, and what a change of subject does to each. valueStores
// (record_stores_test.go) is the same list by table, and fails on a new table
// that is on neither side of it.
//
//   - metric_block, metric_trend: they go by series. One whose series goes
//     whole needs nothing; a split carries the blocks and hours that are whole
//     and has the rest folded again (metric_trend_dirty), in moveSamples.
//   - The hours a calc rule keeps folded (component_calc_rule_fold_hour,
//     system_calc_rule_fold_hour): calc_fold_dirty has them read again, for the
//     owner that gained and the one that lost, in giveSubject and moveSamples.
//   - property_state_trend, the time in state: the hours a property row leaves
//     or joins are marked in property_state_trend_dirty, in rowLaneOf.
//   - property_observed, when a property was last seen: stamped for the new
//     subject by startProperties, or kept on the record by keepStamps when a
//     purge leaves it no subject, and let go of by heldByLeft.
//   - Calculated values and their state: every calc rule of the owner, and of
//     the systems it is in, is marked, in wakeOwners.
//   - Component event rules (component_event_due, component_event_rule_state,
//     component_event_rule_firing, and alarm): marked by wakeOwners, and what
//     stood on a value that left is let go of by lookAgain. What an evaluator
//     remembers of a series is passed over (Wake.Unparked).
//   - System event rules (system_event_rule_due and what follows from it):
//     wakeOwners marks the owner's systems, or the system itself.
//   - Health, and the notifications under it, follow from the alarms.
//   - correlation_link, the links a related_to rule made: the component or
//     system it keeps for each end follows the event, in moveRows.
//
// What compares values does not take a service's: match_value holds what a
// component says of itself.

// subjectWindow is one change: the record, and what its values from start until
// until are about now (kind component or system by id, or record for none).
// was, when set, is what they must be about before, a component or a system by
// wasKind.
type subjectWindow struct {
	record, kind, id string
	wasKind, was     string
	start, until     time.Time
}

// ruled is the component or system whose rules look again once the window's
// values have moved: the one they are about now, or the one they were.
func (w subjectWindow) ruled() (kind, id string) {
	if w.kind == ownerRecord {
		return w.wasKind, w.was
	}
	return w.kind, w.id
}

// endOfTime is a window's end while its link lives.
var endOfTime = time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)

// storedSeries is one metric series of a record as giveSubject plans it.
type storedSeries struct {
	id             int64
	identity       string // type, instance, source and collector
	oldest, newest time.Time
	twin           int64 // the subject's own series of the same identity, 0 for none
}

// sampleMove is samples to carry from one series to another. A series not yet
// made is the negative of the id of the series it is made like.
type sampleMove struct {
	from, to    int64
	start, stop time.Time
}

// subjectPlan is what a window does to a record's series: those that change
// subject whole, those to make on the new subject and on the old one (each
// like the series named), and the samples to carry.
type subjectPlan struct {
	take, makeNew, makeOld []int64
	moves                  []sampleMove
}

// planSubject decides, for each series with a sample in the window, whether
// the series changes subject and leaves its other samples behind, or stays and
// gives up those in the window, whichever carries the shorter time. Pure.
func planSubject(all []storedSeries, start, until time.Time) subjectPlan {
	var p subjectPlan
	inside := func(s storedSeries) time.Duration { return minTime(s.newest, until).Sub(maxTime(s.oldest, start)) }
	outside := func(s storedSeries) time.Duration {
		return max(0, start.Sub(s.oldest)) + max(0, s.newest.Sub(until))
	}
	by := map[string][]storedSeries{}
	var order []string
	for _, s := range all {
		if s.newest.Before(start) || !s.oldest.Before(until) {
			continue
		}
		if by[s.identity] == nil {
			order = append(order, s.identity)
		}
		by[s.identity] = append(by[s.identity], s)
	}
	for _, k := range order {
		group := by[k]
		slices.SortFunc(group, func(a, b storedSeries) int {
			return cmp.Or(cmp.Compare(inside(b)-outside(b), inside(a)-outside(a)), cmp.Compare(a.id, b.id))
		})
		to := group[0].twin
		if s := group[0]; to == 0 && inside(s) >= outside(s) {
			p.take = append(p.take, s.id)
			to = s.id
			if s.oldest.Before(start) || !s.newest.Before(until) {
				p.makeOld = append(p.makeOld, s.id)
			}
			if s.oldest.Before(start) {
				p.moves = append(p.moves, sampleMove{s.id, -s.id, s.oldest, start})
			}
			if !s.newest.Before(until) {
				p.moves = append(p.moves, sampleMove{s.id, -s.id, until, endOfTime})
			}
			group = group[1:]
		} else if to == 0 {
			p.makeNew = append(p.makeNew, s.id)
			to = -s.id
		}
		for _, s := range group {
			p.moves = append(p.moves, sampleMove{s.id, to, maxTime(s.oldest, start), until})
		}
	}
	return p
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// valuesMovingSQL is whether a record (an SQL expression of its row's id) has
// values still moving for a change of link.
func valuesMovingSQL(record string) string {
	return `exists (select 1 from record_value_move v where v.record_id = ` + record + ` and v.lane <> 'rules')`
}

// recordOf is the row, "" when it has none, and the key of the record a
// relationship is about.
func recordOf(ctx context.Context, q querier, r *Relationship) (record, keyID string, err error) {
	if err := q.QueryRow(ctx, `select coalesce(s.id::text, ''), l.key_id::text from `+relationshipTable(r.Type)+` l
		left join service_record s on s.service_id = l.upstream_component_id and s.key_id = l.key_id and s.value = l.value
		where l.id = $1`, r.ID).Scan(&record, &keyID); err != nil {
		return "", "", fmt.Errorf("storage: read the relationship's record: %w", err)
	}
	return record, keyID, nil
}

// giveSubject makes what the record sent in the window about the window's
// subject. It costs the record's series, never its samples. The caller holds
// the service's records (holdRecords), so no landing is part way in, and has
// asked that no value is still moving for an earlier change (valuesMovingError):
// what a series holds is only known once they have moved.
func giveSubject(ctx context.Context, tx pgx.Tx, w subjectWindow) error {
	if w.record == "" {
		return nil
	}
	to := seriesOwner{kind: w.kind, id: w.id}
	if w.kind == ownerRecord {
		// A number of their own, so they never meet a series the record has.
		to.id = w.record
		if err := tx.QueryRow(ctx, `update service_record set proposal = proposal + 2 where id = $1 returning proposal - 1`, w.record).Scan(&to.proposal); err != nil {
			return fmt.Errorf("storage: read the record's proposals: %w", err)
		}
	} else {
		to.component, to.system = relationshipEndArc(w.kind, w.id)
	}
	all, err := recordSeries(ctx, tx, w, to)
	if err != nil {
		return err
	}
	plan := planSubject(all, w.start, w.until)
	made, err := moveSeries(ctx, tx, plan, to)
	if err != nil {
		return err
	}
	if err := noteMoves(ctx, tx, w, to, plan, made); err != nil {
		return err
	}
	if err := newestProperties(ctx, tx, w, to.component, to.system); err != nil {
		return err
	}
	if w.kind == ownerRecord {
		return keepStamps(ctx, tx, w)
	}
	return startProperties(ctx, tx, w, to.component, to.system)
}

// keepStamps gives a record the last reported times of the properties a purge
// takes back to it, from the component or system they leave. That one lets go
// of them (heldByLeft), and the next link copies them from here
// (startProperties). Without them no rule finds what the component or system
// says now (#4257).
func keepStamps(ctx context.Context, tx pgx.Tx, w subjectWindow) error {
	if _, err := tx.Exec(ctx, `
		insert into property_observed (record_id, property_type_id, instance, provenance, observer, observed_at)
		select r.id, o.property_type_id, o.instance, o.provenance, o.observer, o.observed_at
		from service_record r join property_observed o on o.owner_id = $2::uuid and o.provenance = 'observed'
			and o.observer like r.service_id::text || '/%'
		-- One row by the record's index, never its whole history.
		cross join lateral (select from property p where p.record_id = $1::uuid and p.property_type_id = o.property_type_id
			and p.instance = o.instance and p.provenance = 'observed'
			and regexp_replace(p.source, '^.*/', '') = substr(o.observer, strpos(o.observer, '/') + 1)
			order by p.ts desc, p.id desc limit 1) said
		where r.id = $1::uuid
		on conflict (owner_id, property_type_id, instance, provenance, observer) do update set observed_at = excluded.observed_at
			where property_observed.observed_at < excluded.observed_at`, w.record, w.was); err != nil {
		return fmt.Errorf("storage: keep when the record's properties were last reported: %w", err)
	}
	return nil
}

// seriesOwner is what a change of subject makes a series about: the component or
// system, or the record itself under a proposal number.
type seriesOwner struct {
	kind, id          string
	component, system any
	proposal          int
}

// recordSeries is the record's series that are not about the subject yet, each
// with the times of its first and last sample, raw or folded, and the subject's
// own series of the same identity.
func recordSeries(ctx context.Context, tx pgx.Tx, w subjectWindow, to seriesOwner) ([]storedSeries, error) {
	rows, err := tx.Query(ctx, `
		select s.id, concat_ws('/', s.metric_type_id, s.instance, s.source, s.collector_outpost_id), o.ts, n.ts, coalesce(t.id, 0)
		from metric_series s
		cross join lateral (select least((select m.ts from metric m where m.series_id = s.id order by m.ts limit 1),
			(select min(b.span_start) from metric_block b where b.series_id = s.id),
			(select h.hour from metric_trend h where h.series_id = s.id order by h.hour limit 1)) as ts) o
		cross join lateral (select greatest((select m.ts from metric m where m.series_id = s.id order by m.ts desc limit 1),
			(select max(`+blockSpanEnd("b")+`) - interval '1 millisecond' from metric_block b where b.series_id = s.id),
			(select h.hour from metric_trend h where h.series_id = s.id order by h.hour desc limit 1)) as ts) n
		left join metric_series t on $3::int = 0 and t.owner_id = $2::uuid and t.metric_type_id = s.metric_type_id and t.instance = s.instance
			and t.provenance = s.provenance and t.source = s.source and t.collector_outpost_id is not distinct from s.collector_outpost_id
			and t.upstream_component_id = s.upstream_component_id and t.record_id = s.record_id and t.record_proposal = 0
		where s.record_id = $1::uuid and s.owner_id <> $2::uuid and ($4 = '' or s.owner_id = nullif($4, '')::uuid) and o.ts is not null
		order by s.id`, w.record, to.id, to.proposal, w.was)
	if err != nil {
		return nil, fmt.Errorf("storage: read the record's series: %w", err)
	}
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (s storedSeries, err error) {
		return s, row.Scan(&s.id, &s.identity, &s.oldest, &s.newest, &s.twin)
	})
	if err != nil {
		return nil, fmt.Errorf("storage: read the record's series: %w", err)
	}
	return all, nil
}

// madeSeries is a series moveSeries made: the one it is like, and whether it is
// about what that one was about before (old) or about the new subject.
type madeSeries struct {
	like int64
	old  bool
}

// moveSeries gives the plan's whole series their subject and makes the ones it
// splits samples over. It returns the id of each it made.
func moveSeries(ctx context.Context, tx pgx.Tx, plan subjectPlan, to seriesOwner) (map[madeSeries]int64, error) {
	made := map[madeSeries]int64{}
	if len(plan.take) > 0 {
		// A series that changes subject whole changes what a calc rule keeps of
		// both owners' closed hours.
		if _, err := tx.Exec(ctx, `insert into calc_fold_dirty (owner_id, type_id, hour, gen)
			select d.owner_id, d.metric_type_id, '-infinity', nextval('calc_fold_dirty_gen')
			from (select distinct o.owner_id, s.metric_type_id from metric_series s
				cross join lateral (values (s.owner_id, s.owner_kind), ($2::uuid, $3::text)) o(owner_id, kind)
				where s.id = any($1::bigint[]) and o.kind <> 'record' order by 1, 2) d
			on conflict (owner_id, type_id, hour) do update set gen = excluded.gen, dirtied_at = excluded.dirtied_at`,
			plan.take, to.id, to.kind); err != nil {
			return nil, fmt.Errorf("storage: have what calc rules keep of the record's hours read again: %w", err)
		}
		// One that stays behind takes its place in the key as it goes: the same
		// statement reads what it was about and changes it.
		rows, err := tx.Query(ctx, `with was as materialized (select * from metric_series where id = any($2::bigint[])),
			took as (update metric_series t set owner_kind = $3, component_id = $4::uuid, system_id = $5::uuid, record_proposal = $6::int
				where t.id = any($1::bigint[]) returning t.id)
			select w.id, w.owner_kind, coalesce(w.component_id::text, ''), coalesce(w.system_id::text, ''), w.record_proposal
			from was w where (select count(*) from took) >= 0`,
			plan.take, plan.makeOld, to.kind, to.component, to.system, to.proposal)
		if err != nil {
			return nil, fmt.Errorf("storage: give the record's series their subject: %w", err)
		}
		type was struct {
			id                      int64
			kind, component, system string
			proposal                int
		}
		left, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (w was, err error) {
			return w, row.Scan(&w.id, &w.kind, &w.component, &w.system, &w.proposal)
		})
		if err != nil {
			return nil, fmt.Errorf("storage: give the record's series their subject: %w", err)
		}
		for _, w := range left {
			owner := seriesOwner{kind: w.kind, component: nullIfEmpty(w.component), system: nullIfEmpty(w.system), proposal: w.proposal}
			if err := seriesLike(ctx, tx, []int64{w.id}, true, owner, made); err != nil {
				return nil, err
			}
		}
	}
	return made, seriesLike(ctx, tx, plan.makeNew, false, to, made)
}

// seriesLike makes a series like each of likes, about owner, and notes its id.
func seriesLike(ctx context.Context, tx pgx.Tx, likes []int64, old bool, owner seriesOwner, made map[madeSeries]int64) error {
	if len(likes) == 0 {
		return nil
	}
	rows, err := tx.Query(ctx, `with l as (select l.*, nextval(pg_get_serial_sequence('metric_series', 'id')) as new_id from metric_series l where l.id = any($1::bigint[])),
		ins as (insert into metric_series (id, metric_type_id, owner_kind, component_id, system_id, instance, provenance, source,
				collector_outpost_id, upstream_component_id, record_id, record_proposal)
			overriding system value
			select l.new_id, l.metric_type_id, $2, $3::uuid, $4::uuid, l.instance, l.provenance, l.source,
				l.collector_outpost_id, l.upstream_component_id, l.record_id, $5::int from l returning id)
		select l.id, l.new_id from l join ins on ins.id = l.new_id`, likes, owner.kind, owner.component, owner.system, owner.proposal)
	if err != nil {
		return fmt.Errorf("storage: make the series the record's samples are split over: %w", err)
	}
	var like, id int64
	if _, err := pgx.ForEachRow(rows, []any{&like, &id}, func() error { made[madeSeries{like, old}] = id; return nil }); err != nil {
		return fmt.Errorf("storage: make the series the record's samples are split over: %w", err)
	}
	return nil
}

// noteMoves writes down what is left to move after the link's own transaction
// (record_value_move), and whose rules look again once it has. A lane with no
// row in the window has nothing to move, and a record that sent nothing in it
// leaves nothing to look at.
func noteMoves(ctx context.Context, tx pgx.Tx, w subjectWindow, to seriesOwner, plan subjectPlan, made map[madeSeries]int64) error {
	var from, into []int64
	var starts, stops []time.Time
	for _, m := range plan.moves {
		target := m.to
		if target < 0 {
			target = made[madeSeries{-m.to, -m.to == m.from && slices.Contains(plan.take, m.from)}]
		}
		from, into, starts, stops = append(from, m.from), append(into, target), append(starts, m.start), append(stops, m.stop)
	}
	has := func(lane string) string {
		return `select '` + lane + `' as lane where exists (select 1 from ` + lane + ` t where t.record_id = $1::uuid and t.ts >= $8::timestamptz and t.ts < $9::timestamptz)`
	}
	ruledComponent, ruledSystem := relationshipEndArc(w.ruled())
	if _, err := tx.Exec(ctx, `with lanes as materialized (`+has("event")+` union all `+has("log_line")+` union all `+has("property")+`)
		insert into record_value_move (lane, record_id, component_id, system_id, was_id, from_series, to_series, from_at, until_at)
		select 'metric', $1::uuid, $2::uuid, $3::uuid, null, u.f, u.t, u.a, u.b from unnest($4::bigint[], $5::bigint[], $6::timestamptz[], $7::timestamptz[]) as u(f, t, a, b)
		union all
		select l.lane, $1, $2, $3, nullif($10, '')::uuid, null, null, $8::timestamptz, $9::timestamptz from lanes l
		union all
		select 'rules', $1, $11::uuid, $12::uuid, null, null, null, null, null where $13::bool or exists (select 1 from lanes)`,
		w.record, to.component, to.system, from, into, starts, stops, w.start, w.until, w.was, ruledComponent, ruledSystem, len(plan.take)+len(plan.moves) > 0); err != nil {
		return fmt.Errorf("storage: note what is left of the record's values: %w", err)
	}
	return nil
}

// newestProperties gives the newest row of each of the record's properties its
// subject at once. It is what the property says now, and what a landing
// compares the next value with, so neither waits for the rest.
func newestProperties(ctx context.Context, tx pgx.Tx, w subjectWindow, component, system any) error {
	l := rowLaneOf("property")
	if _, err := tx.Exec(ctx, `with m as (select $2::uuid as component_id, $3::uuid as system_id, nullif($4, '')::uuid as was_id),
		k as materialized (
			select distinct n.id, m.component_id, m.system_id from m, property_observed o
			cross join lateral (select t.id, t.component_id, t.system_id from property t
				where t.record_id = $1::uuid and t.property_type_id = o.property_type_id and t.instance = o.instance and t.provenance = 'observed'
					and t.ts >= $5::timestamptz and t.ts < $6::timestamptz
					and regexp_replace(t.source, '^.*/', '') = regexp_replace(o.observer, '^.*/', '')
				order by t.ts desc, t.id desc limit 1) n
			where o.provenance = 'observed' and o.owner_id = any(`+recordOwnersSQL+`)),
		given as (update property t set `+l.change+` from k, m where t.id = k.id and `+l.owner+` returning `+l.returning+`)
		`+l.after, w.record, component, system, w.was, w.start, w.until); err != nil {
		return fmt.Errorf("storage: give the record's newest properties their subject: %w", err)
	}
	return nil
}

// recordOwnersSQL is every owner a record's ($1) properties were stamped seen
// on: itself and whatever it was linked to.
const recordOwnersSQL = `array(select $1::uuid union
	select coalesce(l.downstream_component_id, l.downstream_system_id) from service_record x join manages_relationship l
		on l.upstream_component_id = x.service_id and l.key_id = x.key_id and l.value = x.value where x.id = $1::uuid)`

// startProperties gives the subject each property as it stood when the window
// began. A property is stored only when it changes, so one steady since before
// the link has no row in its time.
func startProperties(ctx context.Context, tx pgx.Tx, w subjectWindow, component, system any) error {
	if _, err := tx.Exec(ctx, `
		with was as materialized (
			select o.property_type_id, o.instance, o.provenance, o.observer, max(o.observed_at) as observed_at
			from property_observed o join service_record r on r.id = $1::uuid
			where o.provenance = 'observed' and (o.record_id is not null or o.observer like r.service_id::text || '/%')
				-- By owner: the record itself, and what it was linked to.
				and o.owner_id = any(`+recordOwnersSQL+`)
			group by 1, 2, 3, 4
		), stamped as (
			insert into property_observed (component_id, system_id, property_type_id, instance, provenance, observer, observed_at)
			select $3::uuid, $4::uuid, property_type_id, instance, provenance, observer, observed_at from was
			on conflict (owner_id, property_type_id, instance, provenance, observer) do update set observed_at = excluded.observed_at
				where property_observed.observed_at < excluded.observed_at
		)
		insert into property (ts, owner_kind, component_id, system_id, record_id, property_type_id, instance, value, provenance, source, upstream_component_id)
		select $5::timestamptz, $2::text, $3::uuid, $4::uuid, $1::uuid, was.property_type_id, was.instance, n.value, 'observed', n.source, n.upstream_component_id
		from was cross join lateral (select p.value, p.source, p.upstream_component_id from property p
			where p.record_id = $1::uuid and p.property_type_id = was.property_type_id and p.instance = was.instance and p.ts < $5::timestamptz
				and p.provenance = 'observed' and regexp_replace(p.source, '^.*/', '') = substr(was.observer, strpos(was.observer, '/') + 1)
			order by p.ts desc, p.id desc limit 1) n
		where not exists (select 1 from property a where a.record_id = $1::uuid and a.property_type_id = was.property_type_id and a.instance = was.instance
			and a.ts = $5::timestamptz)`, w.record, w.kind, component, system, w.start); err != nil {
		return fmt.Errorf("storage: read the record's properties as its link started: %w", err)
	}
	return nil
}
