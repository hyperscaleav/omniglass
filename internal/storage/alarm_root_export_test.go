package storage

import (
	"context"
	"time"
)

// ExportRecheckRoots is the sweep's check of the alarms below a removed
// relationship, by itself.
func (p *PG) ExportRecheckRoots(ctx context.Context) error {
	_, err := p.recheckRoots(ctx, time.Now())
	return err
}

// ExportRetryCauseChecks runs the failed checks due at now, as the sweep does.
func (p *PG) ExportRetryCauseChecks(ctx context.Context, now time.Time) error {
	return p.retryCauseChecks(ctx, now)
}

// ExportRootRound finds the root of one open alarm as its raise does, and
// takes in the open alarms below it, in a transaction of its own.
func (p *PG) ExportRootRound(ctx context.Context, alarmID string) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := noJIT(ctx, tx); err != nil {
		return err
	}
	if _, err := p.rootRoundTx(ctx, tx, []string{alarmID}, true); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ExportRoundTakes is the open alarms the round of one open alarm would lock
// and look at again, in a transaction that is thrown away.
func (p *PG) ExportRoundTakes(ctx context.Context, alarmID string) ([]string, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	round, _, err := p.readRound(ctx, tx, []string{alarmID}, true, 0)
	return round.Adopt, err
}
