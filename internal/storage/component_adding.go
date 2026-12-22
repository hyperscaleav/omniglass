package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
)

// A component the Add a component page made is marked as being added until
// that page finishes it (#3546, ADR-3546). The page makes the component and its
// endpoint at the test step, before the operator is done, and a browser that
// closes or reloads cannot be relied on to take them back out. So the server
// owns the cleanup: a mark older than AddingTimeout is swept, with the
// component's endpoints, on the clock (ADR-0419).

// AddingTimeout is how long a component may stay marked as being added before
// the sweep removes it. Past it the add cannot be finished either, so the
// finish call and the sweep never act on the same row.
const AddingTimeout = 30 * time.Minute

// sweepAddingBatch bounds one pass. Abandoned adds are few; a backlog drains
// over the next passes.
const sweepAddingBatch = 100

// ErrComponentAddingExpired is a finish refused because the component has been
// marked as being added for longer than AddingTimeout: it is the sweep's now.
var ErrComponentAddingExpired = errors.New("storage: this component was being added for too long and is being removed; add it again")

// FinishAddingComponent clears the being-added mark on the component name
// addresses, in read and action, writing the audit row in the same
// transaction. A component already finished (or never marked) is returned as
// it is, with nothing written. One marked longer than AddingTimeout is
// ErrComponentAddingExpired, so the sweep never removes a row a finish just
// kept.
func (p *PG) FinishAddingComponent(ctx context.Context, actorID, name string, read, action scope.Set) (*Component, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin finish adding: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	before, err := resolveScoped(ctx, tx, componentConfig, name, read, action)
	if err != nil {
		return nil, err
	}
	var marked, expired bool
	// Locked, so a finish racing another reads the mark the first one left, and
	// judged by the database's clock, the one the sweep reads.
	if err := tx.QueryRow(ctx, `select adding_since is not null, coalesce(adding_since < now() - make_interval(secs => $2), false)
		from component where id = $1 for update`, before.ID, AddingTimeout.Seconds()).Scan(&marked, &expired); errors.Is(err, pgx.ErrNoRows) {
		// The sweep removed it after it resolved.
		return nil, ErrComponentNotFound
	} else if err != nil {
		return nil, fmt.Errorf("storage: lock component to finish adding: %w", err)
	}
	if expired {
		return nil, ErrComponentAddingExpired
	}
	if !marked {
		before.AddingSince = nil
		return before, nil
	}
	after, err := scanComponent(tx.QueryRow(ctx,
		`update component set adding_since = null, updated_at = now() where id = $1 returning `+componentCols, before.ID))
	if err != nil {
		return nil, fmt.Errorf("storage: finish adding component: %w", err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "finish_adding", "component", after.ID, before, after); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit finish adding: %w", err)
	}
	return after, nil
}

// SweepAbandonedAdds removes every component marked as being added for longer
// than AddingTimeout, endpoints first (a component that owns endpoints refuses
// its delete, #138), through the same delete paths an operator's delete takes,
// so every ripple and audit row is the same. The deletes are the system's: no
// actor, the whole fleet in scope. It returns how many components went. A
// component whose delete is refused (a child component was put under it) is
// left marked and named in the error; the rest of the pass still runs.
func (p *PG) SweepAbandonedAdds(ctx context.Context) (int, error) {
	rows, err := p.pool.Query(ctx, `select id::text from component
		where adding_since < now() - make_interval(secs => $1)
		order by adding_since limit $2`, AddingTimeout.Seconds(), sweepAddingBatch)
	if err != nil {
		return 0, fmt.Errorf("storage: list abandoned adds: %w", err)
	}
	ids, err := scanNames(rows, "abandoned adds")
	if err != nil {
		return 0, err
	}
	all := scope.Set{All: true}
	var (
		n    int
		errs []error
	)
	for _, id := range ids {
		// A component someone put a child under cannot be deleted, so its
		// endpoints are left alone too, and it is named in the error.
		var children int
		if err := p.pool.QueryRow(ctx, `select count(*) from component where parent_id = $1`, id).Scan(&children); err != nil {
			return n, fmt.Errorf("storage: children of abandoned add %s: %w", id, err)
		}
		if children > 0 {
			errs = append(errs, fmt.Errorf("abandoned add %s has %d child components; it is left for an operator", id, children))
			continue
		}
		eps, err := p.pool.Query(ctx, `select id::text from endpoint where component = $1 order by id`, id)
		if err != nil {
			return n, fmt.Errorf("storage: endpoints of abandoned add %s: %w", id, err)
		}
		epIDs, err := scanNames(eps, "endpoints of an abandoned add")
		if err != nil {
			return n, err
		}
		failed := false
		for _, ep := range epIDs {
			if err := p.DeleteEndpoint(ctx, "", ep, all, all); err != nil && !errors.Is(err, ErrEndpointNotFound) {
				errs = append(errs, fmt.Errorf("endpoint %s of abandoned add %s: %w", ep, id, err))
				failed = true
				break
			}
		}
		if failed {
			continue
		}
		if err := p.DeleteComponent(ctx, "", id, all, all); err != nil {
			if !errors.Is(err, ErrComponentNotFound) {
				errs = append(errs, fmt.Errorf("abandoned add %s: %w", id, err))
			}
			continue
		}
		n++
	}
	return n, errors.Join(errs...)
}
