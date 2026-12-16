package storage

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/jackc/pgx/v5"
)

// An alarm on a table instance (#2888, ADR-2877 point 5). A rule's alarm is
// keyed by the instance it judged (ruleDedupKey), and a table instance is a
// row: live while a complete read of its table sees it, missing since the
// first complete read without it, ended after its expiry, by an operator, or
// when its table or endpoint goes away (table_instances.go). An open alarm on
// an instance that goes missing is held: never resolved by the absence (a
// missing row has no live sample, so nothing judges it clear, and nothing
// releases it for having none), and annotated with since when it has been
// missing, on the alarm read and as a hold line on its timeline. A row that
// returns lifts the hold (a resume line), the alarm still open, judged by
// its next sample as any is. When the instance ends its firings end and the
// alarm clears with the end's reason, audited on the clear.

// instanceHeldSinceSQL is since when a component's instance is missing:
// the earliest missing time of its rows not ended on the component's
// endpoints, while none of them is live (one table still seeing the row is
// the row there); null when it has no missing row or one is live. A row not
// ended is live or missing (recordTableReads marks every row a complete read
// lacks), so live is a row with no missing time. component and instance are
// SQL expressions. It is the one test of a hold: the alarm read and the hold
// lines both apply it.
func instanceHeldSinceSQL(component, instance string) string {
	return instanceHeldSinceForKeySQL(component, instance, "")
}

// instanceHeldSinceForKeySQL is instanceHeldSinceSQL over the rows of the
// tables whose polls emit key (an SQL expression; "" for every table): an
// alarm on a key is held by its own table's row, never by another table's
// row that shares the instance's name (the architect's ruling of 2026-11-30
// on #2910).
func instanceHeldSinceForKeySQL(component, instance, key string) string {
	emits := func(e, ti string) string {
		if key == "" {
			return "true"
		}
		return tableEmitsKeySQL(e, ti, key)
	}
	return fmt.Sprintf(`(select min(ti.missing_since) from endpoint he join table_instance ti on ti.endpoint_id = he.id
		where he.component = %[1]s and ti.instance = %[2]s and ti.ended_at is null and ti.missing_since is not null and %[3]s
		  and not exists (select 1 from endpoint le join table_instance l on l.endpoint_id = le.id
			where le.component = %[1]s and l.instance = %[2]s and l.ended_at is null and l.missing_since is null and %[4]s))`,
		component, instance, emits("he", "ti"), emits("le", "l"))
}

// tableEmitsKeySQL is whether the table of row ti (an alias), read by
// endpoint e (an alias), has a poll that emits key (an SQL expression).
func tableEmitsKeySQL(e, ti, key string) string {
	return `jsonb_path_exists((select d.spec from driver d where d.id = ` + e + `.driver_id),
			'$.polls[*] ? (@.name == $f).emits[*] ? (@.name == $k)', jsonb_build_object('f', ` + ti + `.function_name, 'k', ` + key + `::text))`
}

// alarmHeldSinceSQL is the hold on the alarm aliased a: an open rule alarm
// on a named instance, held since its instance went missing; null for any
// other alarm (a cleared one, a hand-raised one, a rule's alarm on its
// component's own value).
// alarmRuleKeySQL is the key of the rule that raised the alarm aliased a.
const alarmRuleKeySQL = `(select k.sample_key from component_event_rule k where k.id = a.raised_by_rule_id)`

func alarmHeldSinceSQL() string {
	inst := ruleKeyInstanceSQL("a.dedup_key")
	return `(case when a.cleared_at is null and a.raised_by_rule_id is not null and a.dedup_key like 'rule:%' and ` + inst + ` <> ''
		then ` + instanceHeldSinceForKeySQL("a.component_id", inst, alarmRuleKeySQL) + ` end)`
}

// The audit verbs of a hold, on the alarm (the timeline's hold and resume
// lines).
const (
	auditVerbHold   = "hold"
	auditVerbResume = "resume"
)

// recordAlarmHolds brings the hold lines of the open rule alarms on the
// component whose table the task reads up to date, after a complete read of
// it (recordTableReads): an alarm now held whose last hold line is not a
// hold gets one (the instance missing since when), and one no longer held
// whose last is a hold gets a resume (the instance returned) only when a
// row of it is live: an ended row is no longer held either, and its release
// (a separate transaction, retried by the sweep) writes the clear instead. Each is an
// audit row on the alarm from the platform, in the batch's transaction; the
// alarm row itself is not written, so the hold takes no lock an alarm's
// raise or clear contends on. Reading the last line makes it idempotent:
// a further read without the row writes nothing.
func recordAlarmHolds(ctx context.Context, tx pgx.Tx, task string) error {
	inst := ruleKeyInstanceSQL("a.dedup_key")
	if _, err := tx.Exec(ctx, `with open as (
			select a.id, a.component_id, a.dedup_key, `+inst+` as instance, `+instanceHeldSinceForKeySQL("a.component_id", inst, alarmRuleKeySQL)+` as since,
				exists (select 1 from endpoint le join table_instance l on l.endpoint_id = le.id
					where le.component = a.component_id and l.instance = `+inst+` and l.ended_at is null and l.missing_since is null
					  and `+tableEmitsKeySQL("le", "l", alarmRuleKeySQL)+`) as live,
				(select l.verb from audit_log l where l.resource = 'alarm' and l.resource_id = a.id::text
					and l.verb in ('`+auditVerbHold+`', '`+auditVerbResume+`') order by l.seq desc limit 1) as last,
				(select l.new->'instance_missing_since' from audit_log l where l.resource = 'alarm' and l.resource_id = a.id::text
					and l.verb = '`+auditVerbHold+`' order by l.seq desc limit 1) as was
			from task k join endpoint e on e.id = k.endpoint_id join alarm a on a.component_id = e.component
			where k.id = $1 and a.cleared_at is null and a.raised_by_rule_id is not null and a.dedup_key like 'rule:%' and `+inst+` <> '')
		insert into audit_log (verb, resource, resource_id, old, new)
		select case when o.since is not null then '`+auditVerbHold+`' else '`+auditVerbResume+`' end, 'alarm', o.id::text,
			jsonb_build_object('instance_missing_since', case when o.since is null then o.was end),
			jsonb_build_object('component', c.name, 'dedup_key', o.dedup_key, 'instance', o.instance, 'instance_missing_since', o.since,
				'Message', case when o.since is not null
					then format('instance %s missing since %s UTC; the alarm is held until it returns or ends', o.instance,
						to_char(o.since at time zone 'UTC', 'YYYY-MM-DD HH24:MI'))
					else format('instance %s returned', o.instance) end)
		from open o join component c on c.id = o.component_id
		where (o.since is not null and o.last is distinct from '`+auditVerbHold+`')
		   or (o.since is null and o.live and o.last = '`+auditVerbHold+`')`, task); err != nil {
		return fmt.Errorf("storage: land batch: record the holds of the alarms on the table of task %s: %w", task, err)
	}
	return nil
}

// clearCause is why a rule's alarm cleared when it was not its rule's
// clearing sample: the reason its clear's audit row carries, and the
// sentence the alarm's timeline reads. The zero cause is a plain clear.
type clearCause struct{ reason, message string }

// ClearReasonEndpointGone is the reason an alarm on a series clears with
// when the endpoint observing it is deleted (#2888); the other reasons an
// instance's end gives are its end_reason (EndReasonExpired,
// EndReasonOperator, EndReasonTableGone).
const ClearReasonEndpointGone = "endpoint_gone"

// instanceEndCause is the cause an alarm on instance clears with when the
// instance ended for reason (a table_instance end_reason). Pure.
func instanceEndCause(reason, instance string) clearCause {
	switch reason {
	case EndReasonExpired:
		return clearCause{reason, "instance " + instance + " expired"}
	case EndReasonOperator:
		return clearCause{reason, "instance " + instance + " ended by an operator"}
	case EndReasonTableGone:
		return clearCause{reason, "instance " + instance + "'s table is no longer read"}
	}
	return clearCause{reason, "instance " + instance + " ended"}
}

// endpointGoneCause is the cause an alarm clears with when the endpoint
// named observed its series and was deleted. Pure.
func endpointGoneCause(endpoint string) clearCause {
	return clearCause{ClearReasonEndpointGone, "endpoint " + endpoint + " deleted"}
}

// instanceHeld reports whether the component's instance is missing
// (instanceHeldSinceSQL), so an alarm on it is held. A live row is not a
// hold: a series with a live row and no live sample (every sample refused
// since) is released as any series with no observer is.
func instanceHeld(ctx context.Context, tx pgx.Tx, componentID, instance, key string) (bool, error) {
	if instance == "" {
		return false, nil
	}
	var held bool
	if err := tx.QueryRow(ctx, `select `+instanceHeldSinceForKeySQL("$1::uuid", "$2", "$3")+` is not null`, componentID, instance, key).Scan(&held); err != nil {
		return false, fmt.Errorf("storage: whether instance %s of %s is missing: %w", instance, componentID, err)
	}
	return held, nil
}

// ruleHeld is one place a rule holds something on a component: a firing, or
// an open alarm (one with no firing behind it, raised by an older binary).
type ruleHeld struct {
	ruleID, component, instance string
}

// heldRulesSQL is every (rule, component, instance) a rule holds a firing
// or an open alarm at, as the relation held(rule_id, component_id,
// instance).
func heldRulesSQL() string {
	return `(select f.rule_id, f.component_id, f.instance from component_event_rule_firing f
		union
		select a.raised_by_rule_id, a.component_id, ` + ruleKeyInstanceSQL("a.dedup_key") + ` from alarm a
		where a.cleared_at is null and a.raised_by_rule_id is not null and a.dedup_key like 'rule:%')`
}

// endedHeld is a place a rule holds something on an instance that has
// ended, with the reason of its latest end.
type endedHeld struct {
	ruleHeld
	reason string
}

// releaseEndedInstances lets go of what the rules hold on every instance
// that has ended (#2888, ADR-2877 point 5): a rule's firing or open alarm on
// an instance whose rows on the component's endpoints, in the tables whose
// polls emit the rule's key, have all ended (one ended row, none not ended) ends, its alarm clearing with the latest end's
// reason, audited as actorID ("" the platform). With component and instance
// set it is one instance's (an operator's end); else every instance's (the
// expiry sweep's, which also catches up an end whose release a crash cut
// off). Each series is its own transaction, under the lock order every rule
// path takes (the rule's row, then the series lock), and re-judged there
// (judgeSeriesTx): a series still observed elsewhere is judged by that
// observer instead, and one whose row came back is left to it. One series
// that cannot be released is logged and passed, the next sweep retrying it.
// It returns how many series it released.
func (p *PG) releaseEndedInstances(ctx context.Context, actorID, component, instance string) (int64, error) {
	// Only an unended row of a table whose poll emits the rule's key keeps
	// the rule: a row of another table that shares the instance's name (an
	// output 3 beside an input 3) does not hold it (the architect's ruling
	// of 2026-11-30 on #2910). The ended row is any table's: the spec that
	// ended it may no longer emit the key under that table's name (a renamed
	// or dropped poll ends its rows as table_gone), and judgeSeriesTx re-checks
	// each candidate under its series lock with the key-aware hold, so an
	// ended row of another table never frees a series its own table holds.
	emitsKey := func(e, ti string) string { return tableEmitsKeySQL(e, ti, "r.sample_key") }
	rows, err := p.pool.Query(ctx, `select distinct on (h.rule_id, h.component_id, h.instance)
			h.rule_id::text, h.component_id::text, h.instance, ti.end_reason
		from `+heldRulesSQL()+` h(rule_id, component_id, instance)
		join component_event_rule r on r.id = h.rule_id
		join endpoint e on e.component = h.component_id
		join table_instance ti on ti.endpoint_id = e.id and ti.instance = h.instance and ti.ended_at is not null
		where h.instance <> '' and ($1::uuid is null or (h.component_id = $1::uuid and h.instance = $2))
		  and not exists (select 1 from endpoint oe join table_instance o on o.endpoint_id = oe.id
			where oe.component = h.component_id and o.instance = h.instance and o.ended_at is null and `+emitsKey("oe", "o")+`)
		order by h.rule_id, h.component_id, h.instance, ti.ended_at desc`, nullIfEmpty(component), instance)
	if err != nil {
		return 0, fmt.Errorf("storage: read the rules held on ended instances: %w", err)
	}
	ended, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (endedHeld, error) {
		var h endedHeld
		return h, row.Scan(&h.ruleID, &h.component, &h.instance, &h.reason)
	})
	if err != nil {
		return 0, fmt.Errorf("storage: read the rules held on ended instances: %w", err)
	}
	var released int64
	for _, h := range ended {
		ok, err := p.releaseSeries(ctx, actorID, h.ruleHeld, instanceEndCause(h.reason, h.instance))
		if err != nil {
			slog.Warn("a rule held on an ended instance could not be released; the next sweep retries it",
				"facility", "rules", "rule", h.ruleID, "component", h.component, "instance", h.instance, "error", err.Error())
			continue
		}
		if ok {
			released++
		}
	}
	return released, nil
}

// releaseSeries re-judges one series a rule holds on an ended instance, in
// its own transaction, releasing it with cause when nothing observes it.
func (p *PG) releaseSeries(ctx context.Context, actorID string, h ruleHeld, cause clearCause) (bool, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("storage: begin release series: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `set local lock_timeout = '2s'`); err != nil {
		return false, err
	}
	r, err := scanEventRule(tx.QueryRow(ctx, `select `+eventRuleCols+` from component_event_rule where id = $1 for share`, h.ruleID))
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("storage: release series: reread rule %s: %w", h.ruleID, err)
	}
	if !r.Enabled {
		return false, nil
	}
	// The marks the release may park before the series lock (lockReleaseDue).
	if err := lockReleaseDue(ctx, tx, h.component, []EventRule{r}, [][]string{{h.instance}}); err != nil {
		return false, err
	}
	if err := lockAdvisory(ctx, tx, ruleSeriesLockKey(r.ID, h.component, h.instance)); err != nil {
		return false, err
	}
	m := newRuleMatcher(p, nil)
	o, err := m.ownerFacts(ctx, tx, h.component)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	r, _ = m.bound(r, o, h.instance)
	released, err := p.judgeSeriesTx(ctx, tx, actorID, r, o, h.instance, true, cause)
	if err != nil {
		return false, err
	}
	return released, tx.Commit(ctx)
}

// heldOn is the rules (enabled, locked FOR UPDATE in id order) holding a
// firing or an open alarm on the component, with each instance they hold
// it at, the due marks a release of theirs may park (lockReleaseDue), every
// series lock taken in order, and the component's health
// lock after them: the lock order every rule path takes, entered before the
// endpoint delete that removes an observer (DeleteEndpoint), so the delete
// never holds the endpoint's row while waiting on a lock an ingest holding
// that row's key share already has. FOR UPDATE, as a rule write and a
// component's reselect take them (reselectCandidates): an ingest holds the
// rules it judges FOR SHARE and then takes its series locks in its samples'
// order, so under a share lock the delete's sorted series locks could cross
// a batch's and deadlock; FOR UPDATE waits for that batch to commit, and a
// batch after it waits for the delete, which then sees what it landed.
func (p *PG) heldOn(ctx context.Context, tx pgx.Tx, componentID string) ([]EventRule, [][]string, error) {
	rows, err := tx.Query(ctx, `select h.rule_id::text, h.instance from `+heldRulesSQL()+` h(rule_id, component_id, instance)
		where h.component_id = $1::uuid order by 1, 2`, componentID)
	if err != nil {
		return nil, nil, fmt.Errorf("storage: read the rules held on %s: %w", componentID, err)
	}
	held, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (ruleHeld, error) {
		h := ruleHeld{component: componentID}
		return h, row.Scan(&h.ruleID, &h.instance)
	})
	if err != nil || len(held) == 0 {
		return nil, nil, err
	}
	ids := make([]string, 0, len(held))
	for _, h := range held {
		ids = append(ids, h.ruleID)
	}
	rrows, err := tx.Query(ctx, `select `+eventRuleCols+` from component_event_rule where id = any($1::uuid[]) and enabled order by id for update`, slices.Compact(ids))
	if err != nil {
		return nil, nil, fmt.Errorf("storage: lock the rules held on %s: %w", componentID, err)
	}
	var rs []EventRule
	for rrows.Next() {
		r, err := scanEventRule(rrows)
		if err != nil {
			rrows.Close()
			return nil, nil, err
		}
		rs = append(rs, r)
	}
	rrows.Close()
	if err := rrows.Err(); err != nil {
		return nil, nil, err
	}
	insts := make([][]string, len(rs))
	for i, r := range rs {
		for _, h := range held {
			if h.ruleID == r.ID {
				insts[i] = append(insts[i], h.instance)
			}
		}
	}
	// The marks a release may park, before the series locks (lockReleaseDue).
	if err := lockReleaseDue(ctx, tx, componentID, rs, insts); err != nil {
		return nil, nil, err
	}
	keys := []string{}
	for i, r := range rs {
		for _, in := range insts[i] {
			keys = append(keys, ruleSeriesLockKey(r.ID, componentID, in))
		}
	}
	slices.Sort(keys)
	for _, k := range keys {
		if err := lockAdvisory(ctx, tx, k); err != nil {
			return nil, nil, err
		}
	}
	if len(rs) > 0 {
		// As its recompute takes it, the fleet's lock alone included: asked for
		// later, that one deadlocks (lockHealthComponents).
		if _, err := lockHealthComponents(ctx, tx, []string{componentID}, 0); err != nil {
			return nil, nil, err
		}
	}
	return rs, insts, nil
}

// observedBy keeps, of the series heldOn returned, the ones the endpoint
// (by uuid and name) observes now (a live sample of its, a probe key's
// instance naming it, or a row of its tables not ended, a missing one
// included), read before the endpoint is deleted: the series its delete can
// leave with no observer. A series nothing of the endpoint's speaks for is
// no business of this delete.
func (p *PG) observedBy(ctx context.Context, tx pgx.Tx, componentID, endpointID, endpoint string, rs []EventRule, insts [][]string) ([]EventRule, [][]string, error) {
	var outR []EventRule
	var outI [][]string
	for i, r := range rs {
		var kept []string
		for _, in := range insts[i] {
			newest, err := p.newestSamples(ctx, tx, r.SampleLane, r.SampleKey, componentID, in)
			if err != nil {
				return nil, nil, err
			}
			if in == endpoint || slices.ContainsFunc(newest, func(s seriesSample) bool { return s.observer == endpoint }) {
				kept = append(kept, in)
				continue
			}
			var row bool
			if err := tx.QueryRow(ctx, `select exists (select 1 from table_instance where endpoint_id = $1::uuid and instance = $2 and ended_at is null)`,
				endpointID, in).Scan(&row); err != nil {
				return nil, nil, fmt.Errorf("storage: whether endpoint %s reads instance %s: %w", endpoint, in, err)
			}
			if row {
				kept = append(kept, in)
			}
		}
		if len(kept) > 0 {
			outR, outI = append(outR, r), append(outI, kept)
		}
	}
	return outR, outI, nil
}

// releaseDeletedObserver re-judges, in the endpoint delete's transaction and
// after it, each series of the endpoint's component a rule held and the
// endpoint observed (heldOn locked them, observedBy chose them): one the deleted endpoint alone observed has no live sample
// left, so its firing ends and its alarm clears with the endpoint gone,
// audited as the deleter; one another observer still speaks for is judged
// by it; and one whose instance still has a row on another endpoint (a
// missing row, holding its alarm) is left alone.
func (p *PG) releaseDeletedObserver(ctx context.Context, tx pgx.Tx, actorID, componentID, endpoint string, rs []EventRule, insts [][]string) error {
	if len(rs) == 0 {
		return nil
	}
	m := newRuleMatcher(p, nil)
	o, err := m.ownerFacts(ctx, tx, componentID)
	if err != nil {
		return err
	}
	for i, rule := range rs {
		for _, in := range insts[i] {
			// The rule as its bindings make it on the instance; one no
			// binding reaches any more still lets go of what it held there.
			r, _ := m.bound(rule, o, in)
			if _, err := p.judgeSeriesTx(ctx, tx, actorID, r, o, in, true, endpointGoneCause(endpoint)); err != nil {
				return err
			}
		}
	}
	return nil
}
