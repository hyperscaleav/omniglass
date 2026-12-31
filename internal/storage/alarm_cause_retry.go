package storage

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/hyperscaleav/omniglass/internal/correlate"
	"github.com/jackc/pgx/v5"
)

// A check for a cause that failed or took too long as alarms opened
// (errNotCorrelated) left them ungrouped, and whatever they explain with them.
// Its marks in alarm_root_recheck_due name those alarms, and the rule sweep
// runs the check again (#4413).

const (
	// retryWait is how long a check run again may take to read its inputs:
	// longer than the first (correlationWait), which a raise waits on, and half
	// the 30 s after which a sweep that has not finished raises the server's
	// own alarm.
	retryWait = 15 * time.Second
	// retryBatch is the most alarms one sweep checks again. The rest stay due
	// for the next.
	retryBatch = 1000
	// retryFirst is the pause before the first try, which doubles up to
	// retryLast.
	retryFirst = 5 * time.Second
	retryLast  = 5 * time.Minute
)

// markFailedCheck marks the alarms of a round that could not be checked, to be
// checked again, unless one waits for that already. The pause runs from now, not from when the transaction began:
// the check that failed may have taken all of correlationWait.
func markFailedCheck(ctx context.Context, tx pgx.Tx, raised []string) error {
	if _, err := tx.Exec(ctx, `insert into alarm_root_recheck_due (component_id, failed_alarm_id, next_try_at)
		select component_id, id, clock_timestamp() + make_interval(secs => $2) from alarm
		where id = any($1::uuid[]) and component_id is not null
			and not exists (select 1 from alarm_root_recheck_due d where d.failed_alarm_id = alarm.id)`, raised, retryFirst.Seconds()); err != nil {
		return fmt.Errorf("storage: mark %d alarms to check for a cause again: %w", len(raised), err)
	}
	return nil
}

// retryLaterSQL puts off the next try of the checks of the alarms $1, by $2
// seconds doubled for each try made, up to $3 seconds. The pause runs from when
// the try ended: a slow one would outlast a pause counted from when the sweep
// began, at $4, which is later only where a test says so.
const retryLaterSQL = `update alarm_root_recheck_due set tries = tries + 1,
	next_try_at = greatest($4::timestamptz, clock_timestamp()) + make_interval(secs => least($2::float8 * power(2, least(tries + 1, 30)), $3::float8))
	where failed_alarm_id = any($1::uuid[])`

// retryBusySQL puts off by $2 seconds the checks of the alarms $1, which met a
// row other work held. Nothing failed, so it is not counted as a try and holds
// up no other check.
const retryBusySQL = `update alarm_root_recheck_due set next_try_at = greatest($3::timestamptz, clock_timestamp()) + make_interval(secs => $2)
	where failed_alarm_id = any($1::uuid[])`

// retryCauseChecks runs the failed checks again, together and in a transaction
// of its own. The sweep calls it once one is due at now and no try's pause is
// still running (takeRootRechecksSQL). Those not due yet, new ones, go with it,
// after those that are: which alarm a loop of connections puts first hangs on judging them
// in one round, and one judged alone would go under another still unchecked. A mark another server holds is skipped: that
// server is running it. The check is run inside a savepoint, so one that fails
// again, in its read or in a write, is put off for longer while this server
// still holds its mark. A mark goes once its alarm is checked, or has closed.
func (p *PG) retryCauseChecks(ctx context.Context, now time.Time) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin cause check: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := noJIT(ctx, tx); err != nil {
		return err
	}
	taken, err := collectStrings(ctx, tx, `select failed_alarm_id::text from alarm_root_recheck_due
		where failed_alarm_id is not null
		order by next_try_at <= $1 desc, next_try_at, failed_alarm_id limit $2 for update skip locked`, now, retryBatch)
	if err != nil {
		return fmt.Errorf("storage: take the checks for a cause: %w", err)
	}
	if len(taken) == 0 {
		return nil
	}
	// In the order they opened, which the chooser judges them in: in a loop of
	// connections the first stays the root.
	open, err := collectStrings(ctx, tx, `select id::text from alarm where id = any($1::uuid[]) and cleared_at is null order by raised_at, id`, taken)
	if err != nil {
		return fmt.Errorf("storage: alarms to check for a cause: %w", err)
	}
	// done are the marks that go: first those whose alarm has closed.
	done := slices.DeleteFunc(slices.Clone(taken), func(id string) bool { return slices.Contains(open, id) })
	var later []string
	var failed error
	if len(open) > 0 {
		try, err := tx.Begin(ctx)
		if err != nil {
			return fmt.Errorf("storage: begin cause check: %w", err)
		}
		checked, err := p.checkAgain(ctx, try, open)
		if err != nil {
			failed = err
			if back := try.Rollback(ctx); back != nil {
				return errors.Join(failed, back)
			}
		} else if err := try.Commit(ctx); err != nil {
			return fmt.Errorf("storage: end cause check: %w", err)
		}
		done = append(done, checked...)
		later = slices.DeleteFunc(open, func(id string) bool { return slices.Contains(checked, id) })
	}
	if _, err := tx.Exec(ctx, `delete from alarm_root_recheck_due where failed_alarm_id = any($1::uuid[])`, done); err != nil {
		return fmt.Errorf("storage: drop %d checks for a cause: %w", len(done), err)
	}
	putOff, args := retryBusySQL, []any{later, retryFirst.Seconds(), now}
	if failed != nil {
		putOff, args = retryLaterSQL, []any{later, retryFirst.Seconds(), retryLast.Seconds(), now}
	}
	if _, err := tx.Exec(ctx, putOff, args...); err != nil {
		return fmt.Errorf("storage: put off %d checks for a cause: %w", len(later), err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit cause check: %w", err)
	}
	if failed != nil {
		return fmt.Errorf("storage: check %d alarms for a cause again: %w", len(later), failed)
	}
	return nil
}

// checkAgain is rootRoundTx for alarms that have been open since their check
// failed. Their rows are locked after the read, waiting on none, so that none
// clears while the alarms below it are put under it; one cleared or busy is
// left out. It reports the alarms that are fully checked: none when an alarm
// below was busy, so that the whole round is tried again.
func (p *PG) checkAgain(ctx context.Context, tx pgx.Tx, alarms []string) ([]string, error) {
	round, set, err := p.readRound(ctx, tx, alarms, true, retryWait)
	if err != nil {
		return nil, err
	}
	mine, err := collectStrings(ctx, tx, `select id::text from alarm where id = any($1::uuid[]) and cleared_at is null
		for no key update skip locked`, alarms)
	if err != nil {
		return nil, fmt.Errorf("storage: lock %d alarms to check: %w", len(alarms), err)
	}
	held := map[string]bool{}
	for _, id := range alarms {
		held[id] = true
	}
	for _, id := range mine {
		delete(held, id)
	}
	// The round's list is the caller's, which still needs every alarm in it.
	round.Raised = slices.DeleteFunc(slices.Clone(round.Raised), func(id string) bool { return held[id] })
	round.Alarms = slices.DeleteFunc(round.Alarms, func(a correlate.Alarm) bool { return held[a.ID] })
	rooted, busy, err := p.rootBy(ctx, tx, round, set, true, false)
	if err != nil {
		return nil, err
	}
	// The raise recomputes its own alarms' health. These are marked instead.
	comps := map[string]bool{}
	for _, a := range round.Alarms {
		if rooted[a.ID] != "" {
			comps[a.Component] = true
		}
	}
	if err := markHealthDue(ctx, tx, comps); err != nil {
		return nil, err
	}
	if len(busy) > 0 {
		return nil, nil
	}
	return mine, nil
}
