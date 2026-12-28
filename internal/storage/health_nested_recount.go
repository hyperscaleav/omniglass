package storage

import (
	"context"
	"fmt"
	"slices"
)

// nestedRecountBatch is how many locations one transaction of the recount
// names. Each brings the locations above it, so it stays far under
// maxHealthLocks.
const nestedRecountBatch = 200

// recountNestedHealth works out again, once in each server's life, the health
// of every location that has a system inside another with no location of its
// own, and of every location above it (#4061). A server from before #4061 left
// such a system out, so an upgraded install can hold a location recorded
// healthy over a system that is down, until something else there changes.
//
// It records a transition, at the time it runs, only where the health recorded
// last is wrong, and changes no row already there. So a second server, or the
// next start, finds nothing to write, and there is no mark to keep of an install
// that has had it. A server of the older version still running beside a new one
// can record the old answer again; the next start puts it right.
//
// It runs on the tick, after the server is up, and a pass that fails is tried
// again on the next one.
func (p *PG) recountNestedHealth(ctx context.Context) error {
	if p.nestedRecounted.Load() {
		return nil
	}
	rows, err := p.pool.Query(ctx, `select distinct at.place::text from (
			select `+systemPlaceSQL("s")+` as place from system s where s.location_id is null and s.parent_id is not null
		) at where at.place is not null order by 1`)
	if err != nil {
		return fmt.Errorf("storage: locations with a system inside another: %w", err)
	}
	places, err := scanNames(rows, "locations with a system inside another")
	if err != nil {
		return err
	}
	for batch := range slices.Chunk(places, nestedRecountBatch) {
		if err := p.recountLocations(ctx, batch); err != nil {
			return err
		}
	}
	p.nestedRecounted.Store(true)
	return nil
}

// recountLocations recomputes the health of locations and of every location
// above them, in a transaction of its own.
func (p *PG) recountLocations(ctx context.Context, ids []string) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin a recount of location health: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	refs := make([]ownerRef, len(ids))
	for i, id := range ids {
		refs[i] = ownerRef{ID: id}
	}
	if err := p.recomputeChain(ctx, tx, nil, nil, refs); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit a recount of location health: %w", err)
	}
	return nil
}
