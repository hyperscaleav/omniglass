package storage

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/relationship"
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

// insideSQL is what is inside a system (#4544): itself, the systems that are
// its members, in a slot or not, the systems it is the parent of, and theirs,
// at any depth. It is the body of a recursive CTE inside(top, id), where seed
// selects the first rows, a system as both top and id. The walk goes from each
// system it holds to the next by index, the lateral join keeping it from ever
// reading every membership, and union ends a stored loop.
func insideSQL(seed string) string {
	return seed + `
		union
		select inside.top, next.id from inside cross join lateral (
			select c.id from system c where c.parent_id = inside.id
			union all
			select m.upstream_system_id from membership_relationship m
			where m.downstream_system_id = inside.id and m.upstream_system_id is not null and m.ended_at is null
		) as next(id)`
}

// SystemLoopError is a write that would put a system inside one it already
// holds, or inside itself, as a child or as a member.
type SystemLoopError struct {
	Inner string // the system the write would put inside Outer
	Outer string
}

func (e *SystemLoopError) Error() string {
	if e.Inner == e.Outer {
		return e.Inner + " cannot go inside itself"
	}
	return fmt.Sprintf("%s cannot go inside %s: %s already holds %s", e.Inner, e.Outer, e.Inner, e.Outer)
}

// Is keeps a refused move an ErrSystemCycle.
func (e *SystemLoopError) Is(target error) bool { return target == ErrSystemCycle }

// systemLoop is the one loop check for systems: putting innerID inside outerID,
// as its child or its member, closes a loop when outerID is innerID or is
// already inside it, through either. It takes the lock every such write takes
// (relationshipLoopLock), so two at once run one after the other and the second
// sees the first's row. A write that only restates a row already there skips it.
func systemLoop(ctx context.Context, tx pgx.Tx, innerID, outerID string) (bool, error) {
	if innerID == outerID {
		return true, nil
	}
	if err := relationshipLoopLock(ctx, tx, relationship.TypeMembership); err != nil {
		return false, err
	}
	var loop bool
	if err := tx.QueryRow(ctx, `with recursive inside(top, id) as (`+insideSQL(`select $1::uuid, $1::uuid`)+`)
		select exists (select 1 from inside where id = $2::uuid)`, innerID, outerID).Scan(&loop); err != nil {
		return false, fmt.Errorf("storage: check systems for a loop: %w", err)
	}
	return loop, nil
}
