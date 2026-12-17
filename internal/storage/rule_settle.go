package storage

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// A rule write settles what the rule holds, and that can be an alarm on every
// component of a fleet. One lock for each alarm fills Postgres's one lock
// table (about 13,000 locks as it ships), and the write then fails each time it
// is tried (#3701). settlingRules is how such a write takes a few locks however
// many alarms it moves.

// settlingKey carries a ruleSettling on a ctx.
type settlingKey struct{}

// ruleSettling is what a rule write holds and what it still owes.
type ruleSettling struct {
	held    map[string]bool // ids of the rules whose rows it holds FOR UPDATE
	notices []alarmNotice   // the component alarms it moved, to be announced
}

func settlingFrom(ctx context.Context) *ruleSettling {
	s, _ := ctx.Value(settlingKey{}).(*ruleSettling)
	return s
}

// settlingRules runs settle for a write that holds the rows of the rules ids
// FOR UPDATE. On the ctx settle gets:
//
//   - A series of those rules takes no lock of its own (lockRuleSeries). Every
//     other writer of a series shares its rule's row before it locks the series,
//     so the row alone keeps them all out. The one that does not is a
//     caused alarm's promotion (promoteOne): it locks the alarm's row and checks
//     the alarm again, so it and this write take turns on that row.
//   - Each health recompute waits for one at the end, which locks the fleet once
//     past maxHealthLocks owners.
//   - Each notification waits for one batch after that, which locks the snoozes
//     once past maxSnoozeLocks alarms. Health comes first: a hand clear holds
//     its component's health when it asks for the alarm's snooze.
//
// A deferral the caller already carries keeps the health work.
func (p *PG) settlingRules(ctx context.Context, tx pgx.Tx, ids []string, settle func(context.Context) error) error {
	s := &ruleSettling{held: make(map[string]bool, len(ids))}
	for _, id := range ids {
		s.held[id] = true
	}
	sctx := context.WithValue(ctx, settlingKey{}, s)
	var health *healthDeferral
	if d := deferredHealthFrom(ctx); d == nil || d.flushed {
		sctx, health = deferHealth(sctx)
	}
	if err := settle(sctx); err != nil {
		return err
	}
	if health != nil {
		if err := health.flush(ctx, p, tx); err != nil {
			return err
		}
	}
	return p.queueBatchNotifications(ctx, tx, "component", s.notices)
}

// lockRuleSeries takes a rule's series lock, unless the write on ctx holds the
// rule's row alone (settlingRules).
func lockRuleSeries(ctx context.Context, q txQuerier, ruleID, componentID, instance string) error {
	if s := settlingFrom(ctx); s != nil && s.held[ruleID] {
		return nil
	}
	return lockAdvisory(ctx, q, ruleSeriesLockKey(ruleID, componentID, instance))
}
