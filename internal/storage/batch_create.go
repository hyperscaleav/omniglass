package storage

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
)

// The batch creates (#2368, ADR-2368): many rows of one collection in one
// transaction, each the ordinary single create (createLocationTx,
// createSystemTx, createComponentTx) under the caller's own scope with its
// own audit row. Rows run in order, so a row naming a row created earlier in
// the same batch (a location's parent) resolves by name as it would after a
// commit. A refused row refuses the whole batch and a BatchError names it.
// validateOnly runs the same transaction and rolls it back, so a dry run
// refuses exactly what the write would. The batch id the audit rows carry is
// the context's (WithBatch).

// BatchError says which row of a batch refused it: Index is the row's position in
// the request, and Err is the cause its single create returned, so a caller
// maps it as that create maps it.
type BatchError struct {
	Index int
	Err   error
}

func (e *BatchError) Error() string {
	return fmt.Sprintf("requests[%d]: %v", e.Index, e.Err)
}

func (e *BatchError) Unwrap() error { return e.Err }

// batchCreate runs create for each spec, in order, in one transaction, and
// commits unless validateOnly. A refused row is a BatchError at its index.
func batchCreate[S, R any](ctx context.Context, p *PG, what string, specs []S, validateOnly bool,
	create func(context.Context, pgx.Tx, S) (R, error), finish func(context.Context, pgx.Tx) error) ([]R, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin batch create %s: %w", what, err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	out := make([]R, 0, len(specs))
	for i, spec := range specs {
		r, err := create(ctx, tx, spec)
		if err != nil {
			return nil, &BatchError{Index: i, Err: err}
		}
		out = append(out, r)
	}
	if finish != nil {
		if err := finish(ctx, tx); err != nil {
			return nil, err
		}
	}
	if validateOnly {
		return out, nil // the deferred rollback discards every write
	}
	if err := commitWrite(ctx, tx); err != nil {
		return nil, fmt.Errorf("storage: commit batch create %s: %w", what, err)
	}
	return out, nil
}

// BatchCreateLocations is CreateLocation for each spec, in order, in one
// transaction: a parent created earlier in the batch resolves by name.
func (p *PG) BatchCreateLocations(ctx context.Context, actorID string, specs []LocationSpec, read, create scope.Set, validateOnly bool) ([]*Location, error) {
	return batchCreate(ctx, p, "locations", specs, validateOnly, func(ctx context.Context, tx pgx.Tx, s LocationSpec) (*Location, error) {
		return p.createLocationTx(ctx, tx, actorID, s, read, create)
	}, nil)
}

// BatchCreateSystems is CreateSystem for each spec, in order, in one
// transaction. Health is recomputed once, after the last row, over every
// system the batch created (#915): see healthDeferral.
func (p *PG) BatchCreateSystems(ctx context.Context, actorID string, specs []SystemSpec, read, create, locationRead scope.Set, validateOnly bool) ([]*System, error) {
	deferred := newHealthDeferral()
	locked := false
	return batchCreate(ctx, p, "systems", specs, validateOnly, func(ctx context.Context, tx pgx.Tx, s SystemSpec) (*System, error) {
		if !locked {
			if err := lockOuterSystems(ctx, tx, specs, read); err != nil {
				return nil, err
			}
			locked = true
		}
		return p.createSystemTx(ctx, tx, actorID, s, read, create, locationRead, deferred)
	}, func(ctx context.Context, tx pgx.Tx) error {
		if err := deferred.flush(ctx, p, tx); err != nil {
			return fmt.Errorf("storage: batch create systems health: %w", err)
		}
		return nil
	})
}

// BatchCreateComponents is CreateComponent for each spec, in order, in one
// transaction. Whether joining a system gives the caller a right is asked once,
// after the last row (newJoins). The batch runs again, whole, when Postgres ends
// it as a deadlock.
func (p *PG) BatchCreateComponents(ctx context.Context, actorID string, specs []ComponentSpec, read, create, locationRead, systemRead, systemUpdate scope.Set, validateOnly bool) ([]*Component, error) {
	ctx = placeRightsGiven(ctx, read, create, locationRead, systemRead, systemUpdate)
	return retryDeadlock(ctx, func() ([]*Component, error) {
		joins := &newJoins{}
		return batchCreate(ctx, p, "components", specs, validateOnly, func(ctx context.Context, tx pgx.Tx, s ComponentSpec) (*Component, error) {
			if joins.row == 0 {
				if err := lockBatch(ctx, tx, specs); err != nil {
					return nil, err
				}
			}
			c, err := p.createComponentTx(ctx, tx, actorID, s, read, create, locationRead, systemRead, systemUpdate, joins)
			joins.row++
			return c, err
		}, func(ctx context.Context, tx pgx.Tx) error {
			if row, err := joins.refuseGains(ctx, tx); err != nil {
				return &BatchError{Index: row, Err: err}
			}
			return nil
		})
	})
}

// lockOuterSystems takes, before the first row of a batch, the staffing lock of
// every system the batch makes one inside, in id order. A row takes the label
// lock, and a standard change on an outer system holds its staffing lock while
// it waits on that one. A name no system has yet is left to its row, which
// refuses it or finds it made by an earlier row, unseen by anyone else.
func lockOuterSystems(ctx context.Context, tx pgx.Tx, specs []SystemSpec, read scope.Set) error {
	var ids []string
	for _, s := range specs {
		if s.MemberOf == nil {
			continue
		}
		outer, err := resolveOuterSystem(ctx, tx, *s.MemberOf, read, s.MemberOfWrite)
		var ambiguous *ErrAmbiguousName
		if errors.Is(err, ErrOuterSystemNotFound) || errors.Is(err, ErrOuterSystemForbidden) || errors.As(err, &ambiguous) {
			continue // the row that names it is refused, by its own number
		}
		if err != nil {
			return err
		}
		ids = append(ids, outer.ID)
	}
	slices.Sort(ids)
	for _, id := range slices.Compact(ids) {
		if err := lockSystemForStaffing(ctx, tx, id); err != nil {
			return err
		}
	}
	return nil
}

// lockBatch takes the placement lock for a batch of components when any of them
// needs it: one made in a system, or one whose product matches records. It runs
// before the first row. Each row then locks the names at its own location, and a
// move takes the placement lock before that name lock, so a batch that took the
// two the other way round could deadlock with it.
func lockBatch(ctx context.Context, tx pgx.Tx, specs []ComponentSpec) error {
	if slices.ContainsFunc(specs, func(s ComponentSpec) bool { return s.SystemName != nil }) {
		if err := lockJoins(ctx, tx); err != nil {
			return err
		}
	}
	asked := map[string]bool{}
	for _, s := range specs {
		if s.ProductName == nil || asked[*s.ProductName] {
			continue
		}
		asked[*s.ProductName] = true
		_, matches, err := productToMake(ctx, tx, *s.ProductName)
		if errors.Is(err, ErrProductNotFound) {
			continue // the row that names it is refused, by its own number
		}
		if err != nil {
			return err
		}
		if matches {
			return lockPlacementWrite(ctx, tx)
		}
	}
	return nil
}
