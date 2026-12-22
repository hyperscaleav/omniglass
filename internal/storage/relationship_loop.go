package storage

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// relationshipLoop is the engine's one loop check (ADR-3624 decision 11): it
// reports whether a new relationship from upID to downID, in a type's table,
// would close a loop of that type. It would when downID is upID, or when
// downID is already upstream of upID at any depth: following the type's rows
// from upID to its upstreams, and theirs, reaches downID. upCol and downCol are the end columns of the kind
// the loop runs through: component for a loop of managing components, system
// for a loop of member systems. The caller holds the type's lock
// (relationshipLoopLock), so the rows it reads are settled.
func relationshipLoop(ctx context.Context, tx pgx.Tx, table, upCol, downCol, upID, downID string) (bool, error) {
	if upID == downID {
		return true, nil
	}
	var loop bool
	if err := tx.QueryRow(ctx, `with recursive up(id) as (
			select `+upCol+` from `+table+` where `+downCol+` = $1 and `+upCol+` is not null and ended_at is null
			union
			select r.`+upCol+` from `+table+` r join up on r.`+downCol+` = up.id where r.`+upCol+` is not null and r.ended_at is null
		)
		select exists (select 1 from up where id = $2)`, upID, downID).Scan(&loop); err != nil {
		return false, fmt.Errorf("storage: check %s for a loop: %w", table, err)
	}
	return loop, nil
}

// relationshipLoopLock takes the one lock every write that could close a loop
// of a type takes, so two such writes run one after the other and the second
// sees the first's row.
func relationshipLoopLock(ctx context.Context, tx pgx.Tx, relType string) error {
	return lockAdvisory(ctx, tx, "relationship:"+relType)
}
