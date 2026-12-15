package evalbench

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// The correctness digest: the outcomes the rules left behind at the run's
// end, and only outcomes, read by name (never by id, which differ between
// databases), with no timestamp and no order of arrival, so two runs of one
// seed on the wall clock match. It covers:
//
//   - alarms: per owner kind, owner (the component's or system's name; an
//     alarm's owner arc admits no other), raising rule, instance and
//     severity, how many were raised and whether one is open. The instance
//     is the alarm's dedup key past its rule's id: a series instance for a
//     component rule's alarm, and for a system rule's the fill's slots with
//     each member named by its component's name.
//   - rule_events: per owner (a component's, system's or location's name),
//     rule, event type and instance, how many fire and clear events the
//     rules wrote.
//   - component_calc and system_calc: per calc rule and owner, its final
//     recorded state, the value rounded to its output's precision, and its
//     error. The windowed rules the bench adds to cost reads by window class
//     (windowCalcPrefix) are left out here and in the output sections: they
//     are costed, not asserted, and their value depends on whether the
//     digest is read before or after a window's boundary, which no run
//     waits for.
//   - component_calc_output and system_calc_output: per calc rule and owner
//     that wrote its output (raw metric or property rows naming the rule as
//     their source rule), the newest output sample's value, rounded to the
//     output's precision on the metric lane. A candidate that records calc
//     state but never writes the output, or leaves a stale output behind,
//     differs here. How many output samples a rule wrote is not hashed: on
//     the wall clock it is timing (a run whose first calc tick beats the
//     first landing writes the fleet's seeded value first, one row more),
//     not an outcome.
//   - deliveries: per action rule, owner (a component's or system's name),
//     transition, channel, target and person, and status, how many alarms
//     the action rules wrote a notice of. An alarm told twice counts once: one
//     whose root clears while it is still failing is told as raised again
//     when it is promoted, and whether a run reaches that depends on when its
//     ticks fell (#3656). An alarm no notice was written of, or one sent to
//     another target, differs. Sent and suppressed are hashed as one settled
//     state: whether a row is suppressed or sent is decided again when it is
//     delivered (#3100), so the same outcome can end either way by timing
//     alone. So this section cannot tell an alarm held quiet for good from
//     one that was told; untold does. Queued, failed and any other status
//     stay apart, so a run that queued a row the others did not, or left
//     one undelivered, differs.
//   - untold: each alarm open at the end that should have been told by then
//     and was not, per action rule, target and person it has a raised notice
//     for (untoldSQL). A correct run has none. It lists only the untold,
//     since listing the told would turn on timing: an alarm whose root has
//     just cleared is promoted, and told, a tick sooner or later. Cleared
//     alarms are left out, as whether their raise was sent is the timing
//     deliveries describes.
//   - component_event_firings and system_event_firings: per rule and owner
//     (and instance, on a component), the firings held at the end.
//
// A candidate's digest must equal per-mark-serial's on the same input: one
// that drops work (an alarm never raised, a calc output never written)
// differs. It does not cover streaks (a streak pending at the end is
// timing, not an outcome), when an outcome came, an output's folded blocks
// (no fold runs in a bench run), nor the unchanged-output rewrite a metric
// calc output gets once its newest row is 12 hours old (calcOutputRefresh),
// which no run of the bench's length reaches.

// DigestVersion is what the digest covers, bumped whenever a section is
// added or a section's rows change: digests of two versions are never
// compared.
const DigestVersion = 6

// calcValueSQL is a calc state's value, rounded to its output metric's
// precision (six places when the type names none), else its text.
func calcValueSQL(state, metric string) string {
	return `case when jsonb_typeof(` + state + `.value) = 'number'
		then round((` + state + `.value #>> '{}')::numeric, coalesce(` + metric + `.precision, 6))::text
		else coalesce(` + state + `.value::text, '') end`
}

// calcOutputSQL is, for each calc rule of a tier (its rule table, the
// owner's table and the owner column a sample names it by) and each owner
// it wrote its output on, the newest output sample's value, metric and
// property lanes alike (a rule's output is on one).
// where is a condition on the rule r, "true" for every rule.
func calcOutputSQL(ruleTable, ownerTable, ownerCol, where string) string {
	return `select r.name, o.name, (array_agg(round(m.value::numeric, coalesce(mt.precision, 6))::text order by m.ts desc, m.id desc))[1]
		from metric m join metric_series s on s.id = m.series_id join ` + ruleTable + ` r on r.id = m.source_rule_id
		join ` + ownerTable + ` o on o.id = s.` + ownerCol + ` join metric_type mt on mt.id = s.metric_type_id
		where ` + where + `
		group by 1, 2
		union all
		select r.name, o.name, (array_agg(p.value::text order by p.ts desc, p.id desc))[1]
		from property p join ` + ruleTable + ` r on r.id = p.source_rule_id join ` + ownerTable + ` o on o.id = p.` + ownerCol + `
		where ` + where + `
		group by 1, 2
		order by 1, 2`
}

// assertedCalcSQL is the condition on a component calc rule r that it is
// asserted: not one of the bench's windowed rules, which are costed only.
const assertedCalcSQL = `r.name not like '` + windowCalcPrefix + `%'`

// settledStatusSQL is a notification row's status in the digest: sent and
// suppressed are one settled state, every other status its own.
const settledStatusSQL = `case when n.status in ('sent', 'suppressed') then 'settled' else n.status end`

// alarmInstanceSQL is the instance of the alarm aliased a: its dedup key
// past the rule's id ("rule:<id>:<instance>" on a component rule's,
// "standard-rule:<id>:<slot>=<member>,..." on a system rule's, each member
// named by its component's name), else the whole key (a hand-raised alarm's).
const alarmInstanceSQL = `case
		when a.dedup_key ~ '^rule:[0-9a-f-]{36}' then regexp_replace(a.dedup_key, '^rule:[0-9a-f-]{36}:?', '')
		when a.dedup_key ~ '^standard-rule:[0-9a-f-]{36}:' then coalesce((
			select string_agg(split_part(f.part, '=', 1) || '=' || coalesce(fc.name, split_part(f.part, '=', 2)), ',' order by f.ord)
			from unnest(string_to_array(regexp_replace(a.dedup_key, '^standard-rule:[0-9a-f-]{36}:', ''), ',')) with ordinality f(part, ord)
			left join component fc on fc.id::text = split_part(f.part, '=', 2)), '')
		else a.dedup_key end`

// promotionGrace is how long past its due time an alarm may wait to be
// promoted before the digest calls it untold. It is past the margin by which
// a wall-clock run may lag and still be compared (holdMargin, 10 seconds at
// the default ticks), so a correct run that is late is void, never untold.
const promotionGrace = `interval '30 seconds'`

// untoldSQL is the alarms open at the end that stand on their own, with a
// raised notice to a target or person that was never sent. An alarm stands on
// its own with no root, or promoted, or once its promotion is overdue: its
// root cleared, its rule's fire sustain run since and promotionGrace more (a
// system rule's is the longest of its own and its bindings', so the test never
// calls one early), no clear pending, and no member of it still waiting under
// the same root. A notice still queued is on its way, and deliveries hashes it
// apart.
const untoldSQL = `select n.rule_name, coalesce(c.name, s.name, ''), coalesce(cr.name, sr.name, ''), ` + alarmInstanceSQL + `,
			n.channel, n.target_name, coalesce(n.recipient_name, '')
		from alarm a join notification n on n.alarm_id = a.id and n.transition = 'raised'
		left join alarm r on r.id = a.root_alarm_id
		left join component c on c.id = a.component_id left join system s on s.id = a.system_id
		left join component_event_rule cr on cr.id = a.raised_by_rule_id left join system_event_rule sr on sr.id = a.system_event_rule_id
		where a.cleared_at is null and (a.root_alarm_id is null or a.promoted_at is not null or (
			r.cleared_at + greatest(interval '0', cr.fire_sustain, sr.fire_sustain,
				(select max(b.fire_sustain) from system_event_rule_binding b where b.rule_id = sr.id)) + ` + promotionGrace + ` < now()
			and not exists (select 1 from component_event_rule_state st where st.rule_id = cr.id and st.component_id = a.component_id
				and st.pending = 'clear' and st.instance = regexp_replace(a.dedup_key, '^rule:[0-9a-f-]{36}:?', ''))
			and not exists (select 1 from system_event_rule_state st where st.rule_id = sr.id and st.system_id = a.system_id
				and st.pending = 'clear' and st.identity = regexp_replace(a.dedup_key, '^standard-rule:[0-9a-f-]{36}:', ''))
			and not exists (select 1 from alarm_slot x join alarm m on m.component_id = x.component_id or m.system_id = x.child_system_id
				where x.alarm_id = a.id and m.root_alarm_id = a.root_alarm_id and m.cleared_at is null and m.promoted_at is null)))
		group by 1, 2, 3, 4, 5, 6, 7, a.id
		having not bool_or(n.status in ('sent', 'queued'))
		order by 1, 2, 3, 4, 5, 6, 7`

// digestSections are the sections and the query each reads; every query
// returns text columns, ordered.
var digestSections = []struct{ name, sql string }{
	{"alarms", `select a.owner_kind, case a.owner_kind when 'component' then c.name when 'system' then s.name end,
			coalesce(cr.name, sr.name, ''), ` + alarmInstanceSQL + `, a.severity,
			count(*)::text, case when bool_or(a.cleared_at is null) then 'open' else 'cleared' end
		from alarm a left join component c on c.id = a.component_id left join system s on s.id = a.system_id
		left join component_event_rule cr on cr.id = a.raised_by_rule_id left join system_event_rule sr on sr.id = a.system_event_rule_id
		group by 1, 2, 3, 4, 5 order by 1, 2, 3, 4, 5`},
	{"rule_events", `select e.owner_kind, coalesce(c.name, s.name, l.name, ''), coalesce(e.source_rule, ''), coalesce(t.name, ''), e.instance,
			count(*)::text
		from event e left join component c on c.id = e.component_id left join system s on s.id = e.system_id
		left join location l on l.id = e.location_id left join event_type t on t.id = e.event_type_id
		where e.derived_by_rule_id is not null or e.source_rule is not null
		group by 1, 2, 3, 4, 5 order by 1, 2, 3, 4, 5`},
	{"component_calc", `select r.name, c.name, ` + calcValueSQL("st", "m") + `, coalesce(st.error, '')
		from component_calc_rule_state st join component_calc_rule r on r.id = st.rule_id join component c on c.id = st.component_id
		left join metric_type m on m.id = r.output_metric_type_id
		where ` + assertedCalcSQL + `
		order by 1, 2`},
	{"system_calc", `select r.name, s.name, ` + calcValueSQL("st", "m") + `, coalesce(st.error, '')
		from system_calc_rule_state st join system_calc_rule r on r.id = st.rule_id join system s on s.id = st.system_id
		left join metric_type m on m.id = r.output_metric_type_id
		order by 1, 2`},
	{"component_calc_output", calcOutputSQL("component_calc_rule", "component", "component_id", assertedCalcSQL)},
	{"system_calc_output", calcOutputSQL("system_calc_rule", "system", "system_id", "true")},
	{"deliveries", `select n.rule_name, coalesce(c.name, s.name, ''), n.transition, n.channel, n.target_name, coalesce(n.recipient_name, ''), ` + settledStatusSQL + `,
			count(distinct n.alarm_id)::text
		from notification n left join component c on c.id = n.component_id left join system s on s.id = n.system_id
		group by 1, 2, 3, 4, 5, 6, 7 order by 1, 2, 3, 4, 5, 6, 7`},
	{"untold", untoldSQL},
	{"component_event_firings", `select r.name, c.name, f.instance
		from component_event_rule_firing f join component_event_rule r on r.id = f.rule_id join component c on c.id = f.component_id
		order by 1, 2, 3`},
	{"system_event_firings", `select r.name, s.name, count(*)::text
		from system_event_rule_firing f join system_event_rule r on r.id = f.rule_id join system s on s.id = f.system_id
		group by 1, 2 order by 1, 2`},
}

// Digest is the hash and the rows each section hashed.
type Digest struct {
	SHA256 string         `json:"sha256"`
	Rows   map[string]int `json:"rows"`
}

// readDigest reads every section and hashes it.
func readDigest(ctx context.Context, conn *pgx.Conn) (Digest, error) {
	sections := make([][]string, len(digestSections))
	names := make([]string, len(digestSections))
	for i, sec := range digestSections {
		names[i] = sec.name
		lines, err := readSection(ctx, conn, sec.sql)
		if err != nil {
			return Digest{}, fmt.Errorf("evalbench: digest %s: %w", sec.name, err)
		}
		sections[i] = lines
	}
	return hashSections(names, sections), nil
}

// readSection is a section query's rows, each one line of its fields
// joined by tabs.
func readSection(ctx context.Context, conn *pgx.Conn, sql string) ([]string, error) {
	rows, err := conn.Query(ctx, sql)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var lines []string
	for rows.Next() {
		vals, err := rows.Values()
		if err != nil {
			return nil, err
		}
		fields := make([]string, len(vals))
		for j, v := range vals {
			fields[j] = fmt.Sprint(v)
		}
		lines = append(lines, strings.Join(fields, "\t"))
	}
	return lines, rows.Err()
}

// hashSections hashes named sections of lines, each section headed by its
// name, so a row cannot move between sections unseen.
func hashSections(names []string, sections [][]string) Digest {
	h := sha256.New()
	d := Digest{Rows: map[string]int{}}
	for i, name := range names {
		fmt.Fprintf(h, "## %s\n", name)
		for _, line := range sections[i] {
			fmt.Fprintf(h, "%s\n", line)
		}
		d.Rows[name] = len(sections[i])
	}
	d.SHA256 = hex.EncodeToString(h.Sum(nil))
	return d
}
