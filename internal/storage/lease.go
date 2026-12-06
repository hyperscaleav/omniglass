package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Leases (ADR-0419 as amended, #3301): a named lease is one row, taken, renewed
// and released by single statements judged by the database's now(), so two
// servers whose clocks disagree still agree on who holds it. epoch is the
// fencing token: each taking increments it, a release keeps it, so it only
// grows, and a write that carries the epoch it ran under can be refused once
// another server has taken the lease.

// Lease is one lease row as read.
type Lease struct {
	Holder string
	Epoch  int64
	// ExpiresIn is how long until the lease expires, by the database's clock;
	// negative once it has.
	ExpiresIn time.Duration
}

func micros(d time.Duration) int64 { return d.Microseconds() }

// TakeLease takes the lease name for holder when nobody holds it: no row, a
// released row, a row past its expiry by the database clock, or a row this
// holder already holds (it let go locally). The epoch grows by one. A previous
// run time in the future, and a next-due time more than every ahead, are
// clamped, so a host whose clock ran ahead holds the job off for one interval
// at most. It returns the new epoch, when the job last finished (zero when
// unknown), how long until it is next due (zero or negative when due), and
// whether the lease was taken.
func (p *PG) TakeLease(ctx context.Context, name, holder string, lease, every time.Duration) (epoch int64, ranAt time.Time, nextIn time.Duration, taken bool, err error) {
	var ran *time.Time
	var next *int64
	err = p.pool.QueryRow(ctx, `
		INSERT INTO public.lease AS l (name, holder, epoch, expires_at)
		VALUES ($1, $2, 1, now() + $3 * interval '1 microsecond')
		ON CONFLICT (name) DO UPDATE SET
			holder     = EXCLUDED.holder,
			epoch      = l.epoch + 1,
			expires_at = EXCLUDED.expires_at,
			ran_at     = CASE WHEN l.ran_at > now() THEN now() ELSE l.ran_at END,
			next_at    = CASE WHEN l.next_at > now() + $4 * interval '1 microsecond'
			                  THEN now() + $4 * interval '1 microsecond' ELSE l.next_at END
		WHERE l.holder = '' OR l.holder = EXCLUDED.holder OR l.expires_at < now()
		RETURNING l.epoch, l.ran_at,
			(extract(epoch FROM l.next_at - now()) * 1000000)::bigint`,
		name, holder, micros(lease), micros(every)).Scan(&epoch, &ran, &next)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, time.Time{}, 0, false, nil
	}
	if err != nil {
		return 0, time.Time{}, 0, false, fmt.Errorf("storage: take lease %s: %w", name, err)
	}
	if ran != nil {
		ranAt = *ran
	}
	if next != nil {
		nextIn = time.Duration(*next) * time.Microsecond
	}
	return epoch, ranAt, nextIn, true, nil
}

// RenewLease extends a lease its holder still holds under epoch, by lease from
// the database's now. A non-nil finished also records the job as finished now
// and next due after that wait. It reports false when the lease was taken by
// another holder (a different holder or epoch).
func (p *PG) RenewLease(ctx context.Context, name, holder string, epoch int64, lease time.Duration, finished *time.Duration) (bool, error) {
	var wait *int64
	if finished != nil {
		w := micros(*finished)
		wait = &w
	}
	tag, err := p.pool.Exec(ctx, `
		UPDATE public.lease SET
			expires_at = now() + $4 * interval '1 microsecond',
			ran_at     = CASE WHEN $5::bigint IS NULL THEN ran_at ELSE now() END,
			next_at    = CASE WHEN $5::bigint IS NULL THEN next_at
			                  ELSE now() + $5::bigint * interval '1 microsecond' END
		WHERE name = $1 AND holder = $2 AND epoch = $3`,
		name, holder, epoch, micros(lease), wait)
	if err != nil {
		return false, fmt.Errorf("storage: renew lease %s: %w", name, err)
	}
	return tag.RowsAffected() == 1, nil
}

// ReleaseLease lets go of a lease the holder holds under epoch, so another
// server takes it at once. The epoch and the job's times stay.
func (p *PG) ReleaseLease(ctx context.Context, name, holder string, epoch int64) error {
	if _, err := p.pool.Exec(ctx, `
		UPDATE public.lease SET holder = '' WHERE name = $1 AND holder = $2 AND epoch = $3`,
		name, holder, epoch); err != nil {
		return fmt.Errorf("storage: release lease %s: %w", name, err)
	}
	return nil
}

// ReadLease reads a lease by name; ok is false when it has never been taken.
func (p *PG) ReadLease(ctx context.Context, name string) (l Lease, ok bool, err error) {
	var in int64
	err = p.pool.QueryRow(ctx, `
		SELECT holder, epoch, (extract(epoch FROM expires_at - now()) * 1000000)::bigint
		FROM public.lease WHERE name = $1`, name).Scan(&l.Holder, &l.Epoch, &in)
	if errors.Is(err, pgx.ErrNoRows) {
		return Lease{}, false, nil
	}
	if err != nil {
		return Lease{}, false, fmt.Errorf("storage: read lease %s: %w", name, err)
	}
	l.ExpiresIn = time.Duration(in) * time.Microsecond
	return l, true, nil
}
