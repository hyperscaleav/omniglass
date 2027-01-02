package storage

import (
	"context"
	"errors"
	"fmt"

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
//  2. slots: the lock every service on its way into one shares, which a write
//     that changes what a slot asks for takes alone (serviceFillsLock), then a
//     system's staffing (systemStaffingLockKey), then a slot's positions
//     (lockFillSlots, slotPositionLockKey)
//  3. the label lock, then a component's member lock (lockMemberWrite), then
//     the placement lock (lockPlacementWrite)
//  4. a service's records (recordServiceLock): shared for a landing, alone for
//     a write that places a record, ends or purges a link, or deletes the
//     service
//  5. rows that others name: a component's, a product's, by id
//  6. a record: its lock (recordLockKey), its unmatched_record row, its
//     service_record row, then the loop lock (relationshipLoopLock)
//  7. a relationship's row, by id, then the lock on what owners lose with a link
//     (lostValuesLock): shared for an end or a new link, which then takes each
//     owner's (lockLostValues), alone for a delete of a service that has live links
//  8. a system's evaluating lock and its rules' (evaluateSystemRules says their
//     own order), then event rule rows, by id
//  9. calc marks (component_calc_rule_pending), by rule and owner
//  10. property series: the locks they share, all at once and sorted
//     (lockPropertySeries), then a manages relationship's live row, by id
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
// out: FOR UPDATE, which a delete takes. So a write that touches rows a
// component's delete takes with it waits for the delete, or the delete for it,
// before either holds anything the other wants: a link's end and purge take both
// ends' rows FOR KEY SHARE at step 5 (lockLink), as an approval that moves a link
// does for the link it ends (lockLinkedTo), and a delete takes the lock of
// the component's own records (4) before its row, so no landing is half-way
// through writing under them.
//
// # A service in a slot
//
// A service fills a system's slot through its link to the system (#3756). A write
// that makes the link holds the slot first (holdSlotFor, step 2) and the
// service's records after (4), so the slot it was shown is the one it fills, and
// no other write puts the service in a second slot there. Its fill goes with the
// link under the service's records alone: no one is put in the place it leaves
// before that commits, so an end and a delete take no lock at step 2 for it, and
// a platform that fills a slot on thousands of systems goes without a lock for
// each. A slot that comes to ask for a service, and a system that takes a
// standard, read the links that stand and hold their rows (7) key share, so one
// that is ending is waited for.
//
// # Letting go of what a record held
//
// Two steps of a link's change run on their own, after it has committed, so the
// change holds none of their locks (record_rules.go):
//
//   - The read of what rules hold on a record that left (heldByLeft) waits for
//     the evaluations and rule writes in flight as it starts, and takes no lock
//     for it, so nothing waits on it (waitOutEvaluations).
//   - The last step (lookAgain) takes 5 key share, for the components and then the
//     systems it looks at, then the rows of record_value_move it is done with,
//     then 7 where a value is gone (#4547), then 9 and 11. A component delete
//     takes those rows with it, and waits for this step at 5.
//
// Moving the stored values (SettleRecordValues) takes the rows of
// record_value_move it works on, by id, then the block fold lock, then the rows
// it moves.
//
// # Who takes what
//
//	component delete        1, 2, 3, 4, 5 for update, 7 when it has live links
//	outpost delete          3, then 4, 5 for update and 7 for its platform component
//	move, join, leave       3, 9, 11 (a location, a system or a component, a component's system)
//	system joins a system   3, 6, 8, 9, 11
//	system delete           2, 3, 9, 11
//	rule create, edit       1, 5 (what it binds), 8, 11, 12, 13
//	rule bind, unbind       1, 5, 8, 11, 12, 13
//	landing                 4 shared, 6 (a record not seen before), 9, 10, its rows, 11
//	link end                4, 5 key share, 6, 7, 8, 12, 13
//	link create             2 for a system, 4, 6, 7
//	link purge              4, 5 key share, 6, 7
//	matching pass           6
//	record presence         9, 10, 11
//	server identity         9, 10, 11
//	record prune            6 (service_record rows, by service, key and value)
//	record time to live     6 (unmatched_record rows, then on their own service_record rows; passes over held ones)
//	approval                2 for a system, 4, 5 key share when it moves a link, 6, 7, 8, 12, 13
//	slot assign             2, 3 for a member or 4 for a service, 13
//	system put in a slot    2, 6, 13
//	slot unassign           2, 8, 13
//	slot declare            2, 7 key share, 13
//	standard taken          2, 7 key share, 13
//	event evaluation        8 shared, 11, 12, 13
//
// # What still crosses
//
// These few cannot follow the order. Each is short and rare, and every write
// in them is run again whole when Postgres ends it (retryDeadlock for a
// person's write, sampleWrite for a landing or a move of values, the next pass
// for a background one), so none is lost and no person sees it.
//
//   - A landing writes its unmatched records' rows (6) after its marks (9) and
//     series (10), once it knows what landed. No write takes 9 or 10 while it
//     holds a record.
//   - A write that moves a component (a move, a join, a leave, a slot assign, a
//     system joining a system, a system delete) marks the calc rules it reaches (9) after the event rules'
//     due marks (11).
//   - A calc tick holds the mark it spends while its output marks the next
//     rule (calc_eval.go).
//   - An evaluation, a rule write, a landing or a move of values can hold a
//     component's marks, streak rows or values before it inserts a row that
//     names the component, and a delete of that same component takes those rows
//     after the component's.
//   - An owner's delete evaluates the rules its variables reached after its own
//     row is gone (ownerVariablesGone).

// lockLink takes what an end or a purge of the relationship id needs before the
// relationship's own row (Locking): its service's records, both ends' rows and
// its record. A relationship on no record, or that is not there, locks nothing,
// and the write that asked says so.
func lockLink(ctx context.Context, tx pgx.Tx, id string) error {
	if !isUUID(id) {
		return nil
	}
	var up, key, value string
	var ends []string
	err := tx.QueryRow(ctx, `select r.upstream_component_id::text, r.key_id::text, r.value, array_remove(array[r.upstream_component_id::text, r.downstream_component_id::text], null)
		from `+recordRows+` r where r.id = $1::uuid`, id).Scan(&up, &key, &value, &ends)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("storage: read what a relationship is on: %w", err)
	}
	if err := lockAdvisory(ctx, tx, recordServiceLock(up)); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `select 1 from component where id = any($1::uuid[]) order by id for key share`, ends); err != nil {
		return fmt.Errorf("storage: lock a relationship's ends: %w", err)
	}
	return holdRecords(ctx, tx, up, recordRef{key, value})
}

// lockLinkedTo takes what ending the links that stand on a service's records
// needs before the records (Locking): the service's records' lock, and the rows
// of the service and of each component those links lead to.
func lockLinkedTo(ctx context.Context, tx pgx.Tx, service string, recs []recordRef) error {
	if err := lockAdvisory(ctx, tx, recordServiceLock(service)); err != nil {
		return err
	}
	keys, values := make([]string, len(recs)), make([]string, len(recs))
	for i, r := range recs {
		keys[i], values[i] = r.keyID, r.value
	}
	if _, err := tx.Exec(ctx, `select 1 from component where id = $1::uuid or id = any(array(
			select r.downstream_component_id from unnest($2::uuid[], $3::text[]) as u(key_id, value)
			join `+recordRows+` r on r.upstream_component_id = $1::uuid and r.key_id = u.key_id and r.value = u.value and r.ended_at is null))
		order by id for key share`, service, keys, values); err != nil {
		return fmt.Errorf("storage: lock what the records are linked to: %w", err)
	}
	return nil
}
