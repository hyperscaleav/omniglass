package storage

import (
	"context"

	"github.com/hyperscaleav/omniglass/internal/scope"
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

// ExportToldAndReadable answers both questions the who-is-told check must keep
// the same, for owners of kind (components or systems): which of userIDs a
// notification about each owner may reach, and which of them can open it. Each
// is keyed by owner, then user.
func (p *PG) ExportToldAndReadable(ctx context.Context, kind string, owners, userIDs []string) (told, readable map[string]map[string]bool, err error) {
	a, err := accessMany(ctx, p.pool, kind, owners, userIDs)
	if err != nil {
		return nil, nil, err
	}
	tbl, _ := scopeKindTable(kind)
	told, readable = map[string]map[string]bool{}, map[string]map[string]bool{}
	for _, o := range owners {
		told[o], readable[o] = a.readers(o, userIDs), map[string]bool{}
		for _, u := range userIDs {
			ok, err := inScopeTree(ctx, p.pool, tbl, o, scope.Resolve(a.grants[u], a.idx, kind, "read"))
			if err != nil {
				return nil, nil, err
			}
			if ok {
				readable[o][u] = true
			}
		}
	}
	return told, readable, nil
}

// ExportQueueRaises queues the notifications of alarms just raised, each on the
// owner of the same index, as the tick that raised them does.
func (p *PG) ExportQueueRaises(ctx context.Context, kind string, owners, alarms []string) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	asks := make([]notifyAsk, len(alarms))
	for i := range alarms {
		asks[i] = notifyAsk{owner: owners[i], alarm: alarms[i]}
	}
	if err := p.queueNotificationsMany(ctx, tx, kind, TransitionRaised, asks); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
