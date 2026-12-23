package storage

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/jackc/pgx/v5"
)

// # Locking
//
// This is the one place that says in which order a write takes its locks.
// Two writes that take two locks in opposite orders each wait on what the
// other holds, and Postgres ends one of them after a second. A note beside a
// lock says why that lock is there; the order is here. A new lock, or a new
// writer, goes on this list first, then in the code.
// TestEveryWriterTakesItsLocksInOrder reads the statements each writer
// below sends and holds them to it.
//
// # The order
//
//  1. variable names (lockVariableNames)
//  2. slot positions (lockFillSlots, slotPositionLockKey)
//  3. the label lock, then a component's member lock (lockMemberWrite), then
//     the placement lock (lockPlacementWrite)
//  4. the rules' keys (lockRuleKeys): shared for a write that ends a record's
//     link, and for a component's or an outpost's delete; exclusive for one that
//     can put an event rule on a key
//  5. rows that others name: a component's, a product's, by id
//  6. a record: its lock (recordLockKey), its unmatched_record row, its
//     service_record row, then the loop lock (relationshipLoopLock)
//  7. a relationship's row, by id
//  8. event rule rows, by id
//  9. calc marks (component_calc_rule_pending), by rule and owner
//  10. property series, sorted (lockPropertySeries)
//  11. due marks (component_event_due), in dueMarkOrderSQL's order
//  12. rule series, sorted (ruleSeriesLockKey)
//  13. health (lockHealthOwners), then notifications and snoozes
//
// A write may pass over a step, and may ask again for a lock it holds.
// system_event_rule_due only ever gains rows, so a mark there waits on
// nothing and has no place in the order.
//
// # A component's row
//
// Every insert that names a component holds that component's row FOR KEY
// SHARE, wherever in the order the insert falls. Key shares pass each other
// and pass an update, so they matter only against the one lock that keeps them
// out: FOR UPDATE, which a delete and one prune take. Three rules keep them apart.
//
//   - A write that holds a component's row FOR UPDATE takes no lock of
//     another component. Retention's prune of a service's kept records
//     (PruneKeptRecords) is one: it takes that row, then the service's own records
//     (6), to be sure no landing is half-way through writing under one. A delete is the
//     other, which is why a service's delete is two steps, each its
//     own transaction. It first ends the live links of the service's records
//     (endServiceLinks), as a person's end does: that locks the linked
//     components' marks and series, and holds the service's row only FOR KEY
//     SHARE. Then, with no live link left, it takes the row FOR UPDATE and
//     deletes it.
//   - A write that touches rows a component's delete takes (a service's
//     records, a link at either end) takes the component's row FOR KEY SHARE
//     first (step 5): a link's end and purge both ends' (lockLinkEnds), and a
//     link's creation, an approval, the matching pass and a landing that
//     carries records the service's (lockServiceRows, lockRecordServices). So
//     it waits for the delete, or the delete for it, before either holds
//     anything the other wants.
//   - A link's row is held FOR NO KEY UPDATE to end it, which lets a landing
//     that notes the link was reported pass. Only a purge, which deletes the
//     row, takes it FOR UPDATE.
//
// # Who takes what
//
//	component delete, ending links  4 shared, 5 key share, 7, 8, 9, 11, 12, 13
//	component delete, the row       1, 2, 3, 4 shared, 5 for update
//	outpost delete                  3, then as a component's: its platform component
//	rule create, edit, seed         1, 4 exclusive, 5 (what it binds), 8, 11, 12, 13
//	rule bind, unbind               1, 5, 8, 11, 12, 13
//	landing                         5 key share (its records' services), 9, 10,
//	                                its rows, 6, 11
//	link end                        4 shared, 5 key share, 7, 8, 9, 11, 12, 13
//	link create                     5 key share, 6, 9, 11
//	link purge                      5 key share, 7, 11
//	matching pass                   5 key share, 6, 9, 11
//	approval                        4 shared, 5 key share, 6, 7, 8, 9, 11, 12, 13
//	event evaluation                8 shared, 11, 12, 13
//	kept record prune               5 for update, 6
//
// # What still crosses
//
// These few cannot follow the order. Each is short and rare, and every write
// in them is run again whole when Postgres ends it (retryDeadlock for a
// person's write, sampleWrite for a landing, the next pass for a background
// one), so none is lost and no person sees it.
//
//   - A landing writes its records' rows (6) after its marks (9), once it knows
//     what landed.
//   - An approval that moves a link ends the old one, through 13, and then
//     makes the new one, which marks another component (9, 11).
//   - A calc tick holds the mark it spends while its output marks the next
//     rule (calc_eval.go).
//   - An evaluation, a landing or an approval can hold a component's marks,
//     streak rows or link before it inserts a row that names the component,
//     and a delete of that same component takes those rows after the
//     component's.
//   - An owner's delete evaluates the rules its variables reached after its own
//     row is gone (ownerVariablesGone).

// lockServiceRows takes, in tx, the rows of the services ids FOR KEY SHARE, by
// id: step 5 of Locking for a write that goes on to touch what a service keeps
// about its records. An id that names no component locks nothing.
func lockServiceRows(ctx context.Context, tx pgx.Tx, ids ...string) error {
	if len(ids) == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `select 1 from component where id = any($1::uuid[]) order by id for key share`, ids); err != nil {
		return fmt.Errorf("storage: lock the services' rows: %w", err)
	}
	return nil
}

// lockRecordServices is lockServiceRows for a landing: the service of every
// record its groups carry a row, an unmatched record or a field of. One
// statement for the batch, and none for a batch that names no record.
func lockRecordServices(ctx context.Context, tx pgx.Tx, groups []landGroup) error {
	seen := map[string]bool{}
	note := func(kept bool, id string) {
		if kept && isUUID(id) {
			seen[id] = true
		}
	}
	for _, g := range groups {
		for _, ev := range g.Properties {
			note(ev.Record != nil, ev.OwnerID)
		}
		for _, ev := range g.Metrics {
			note(ev.Record != nil, ev.OwnerID)
		}
		for _, ev := range g.Events {
			note(ev.Record != nil, ev.OwnerID)
		}
		for _, l := range g.LogLines {
			_, _, kept := ParseRecordInstance(l.Instance)
			note(kept, l.OwnerID)
		}
		for _, u := range g.Unmatched {
			note(true, u.ManagedByID)
		}
		for _, r := range g.Records {
			note(true, r.ServiceID)
		}
	}
	return lockServiceRows(ctx, tx, slices.Sorted(maps.Keys(seen))...)
}
