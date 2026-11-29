package storage

import (
	"context"
	"fmt"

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
	return fmt.Sprintf(`(select min(ti.missing_since) from endpoint he join table_instance ti on ti.endpoint_id = he.id
		where he.component = %[1]s and ti.instance = %[2]s and ti.ended_at is null and ti.missing_since is not null
		  and not exists (select 1 from endpoint le join table_instance l on l.endpoint_id = le.id
			where le.component = %[1]s and l.instance = %[2]s and l.ended_at is null and l.missing_since is null))`, component, instance)
}

// alarmHeldSinceSQL is the hold on the alarm aliased a: an open rule alarm
// on a named instance, held since its instance went missing; null for any
// other alarm (a cleared one, a hand-raised one, a rule's alarm on its
// component's own value).
func alarmHeldSinceSQL() string {
	inst := ruleKeyInstanceSQL("a.dedup_key")
	return `(case when a.cleared_at is null and a.raised_by_rule_id is not null and a.dedup_key like 'rule:%' and ` + inst + ` <> ''
		then ` + instanceHeldSinceSQL("a.component_id", inst) + ` end)`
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
// whose last is a hold gets a resume (the instance returned). Each is an
// audit row on the alarm from the platform, in the batch's transaction; the
// alarm row itself is not written, so the hold takes no lock an alarm's
// raise or clear contends on. Reading the last line makes it idempotent:
// a further read without the row writes nothing.
func recordAlarmHolds(ctx context.Context, tx pgx.Tx, task string) error {
	inst := ruleKeyInstanceSQL("a.dedup_key")
	if _, err := tx.Exec(ctx, `with open as (
			select a.id, a.component_id, a.dedup_key, `+inst+` as instance, `+instanceHeldSinceSQL("a.component_id", inst)+` as since,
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
		   or (o.since is null and o.last = '`+auditVerbHold+`')`, task); err != nil {
		return fmt.Errorf("storage: land batch: record the holds of the alarms on the table of task %s: %w", task, err)
	}
	return nil
}
