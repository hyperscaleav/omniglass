package storage

import (
	"context"
)

// ExportQueueBothWays queues the notifications of alarms (each on the owner of
// the same index, all of kind) for transition twice, each in a transaction it
// rolls back: once as one batch (queueBatchNotifications), once an alarm at a
// time (queueOwnerNotificationsTx). It returns the rows each wrote, as
// comparable lines, after deleting what the alarms had queued before.
func (p *PG) ExportQueueBothWays(ctx context.Context, kind, transition string, owners, alarms []string) (batch, single []string, err error) {
	run := func(each bool) ([]string, error) {
		tx, err := p.pool.Begin(ctx)
		if err != nil {
			return nil, err
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if _, err := tx.Exec(ctx, `delete from notification where alarm_id = any($1::uuid[])`, alarms); err != nil {
			return nil, err
		}
		if each {
			for i := range alarms {
				if err := p.queueOwnerNotificationsTx(ctx, tx, alarmOwner{kind: kind, id: owners[i]}, alarms[i], transition); err != nil {
					return nil, err
				}
			}
		} else {
			ns := make([]alarmNotice, len(alarms))
			for i := range alarms {
				ns[i] = alarmNotice{owners[i], alarms[i], transition}
			}
			if err := p.queueBatchNotifications(ctx, tx, kind, ns); err != nil {
				return nil, err
			}
		}
		rows, err := tx.Query(ctx, `select concat_ws('|', alarm_id, transition, rule_name, coalesce(target_name, ''), channel,
				coalesce(recipient_name, ''), status, coalesce(last_error, ''), subject, text, facts::text)
			from notification where alarm_id = any($1::uuid[]) order by 1`, alarms)
		if err != nil {
			return nil, err
		}
		return scanNames(rows, "queued rows")
	}
	if batch, err = run(false); err != nil {
		return nil, nil, err
	}
	single, err = run(true)
	return batch, single, err
}
