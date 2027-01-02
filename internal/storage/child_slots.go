package storage

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hyperscaleav/omniglass/internal/health"
	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/scope"
)

// A system in a slot on another system (#3657). A slot holds components or
// systems; one that holds systems is filled by other systems through their
// membership (#3636), any system the caller may write, each counting toward it by its alarms, the way a component does: it
// satisfies the slot unless it has an open outage-level alarm. So a child's
// health never moves the outer system's; its alarms do, through the rules that
// check the slot.

// Slot holds values.
const (
	SlotHoldsComponents = "components"
	SlotHoldsSystems    = "systems"
)

// Slot holds sentinels. ErrSlotHolds is a holds value that is neither;
// ErrSlotHoldsChange is a change of what a slot holds while it has members;
// ErrSlotHoldsMismatch is a requirement in the other kind's words (accepted
// types on a slot for systems, accepted standards on one for components).
var (
	ErrSlotHolds         = errors.New("storage: a slot holds components or systems")
	ErrSlotHoldsChange   = errors.New("storage: a slot with members keeps what it holds")
	ErrSlotHoldsMismatch = errors.New("storage: a slot's requirement does not match what it holds")
	// ErrChildAssignmentMissing is an unassign of a child system that was
	// not filling the slot; it is an ErrAssignmentMissing.
	ErrChildAssignmentMissing = fmt.Errorf("%w: child system", ErrAssignmentMissing)
)

// slotStandardsSQL is the standards a slot (its id expression) accepts, by
// name, ordered; empty when it names none.
func slotStandardsSQL(slotID string) string {
	return `coalesce((select array_agg(st.name order by st.name) from system_slot_standard ss join standard st on st.id = ss.standard_id
		where ss.slot_id = ` + slotID + `), '{}')`
}

// SlotHoldsShortfall is a member offered to a slot that holds the other
// kind: a component to a slot for systems, or a system to a slot for
// components.
type SlotHoldsShortfall struct {
	Slot   string
	Holds  string
	Member string
	Kind   string // the member's kind: component or system
}

func (e *SlotHoldsShortfall) Error() string {
	return fmt.Sprintf("storage: slot %q holds %s; %q is a %s", e.Slot, e.Holds, e.Member, e.Kind)
}

// StandardShortfall is a child offered to a slot whose accepted standards
// do not include the one it is built to (or it is built to none).
type StandardShortfall struct {
	Child         string
	Standard      string // "" when built to none
	Slot          string
	WantStandards []string
}

func (e *StandardShortfall) Error() string {
	built := "built to no standard"
	if e.Standard != "" {
		built = fmt.Sprintf("built to %q", e.Standard)
	}
	return fmt.Sprintf("storage: system %q is %s; slot %q wants a system built to %s", e.Child, built, e.Slot, strings.Join(e.WantStandards, " or "))
}

// ChildSystemAssigned is a second fill on one system: a system fills at most
// one slot on a given system. Parent is the system whose
// slot it fills, and ParentID its id, so a caller who cannot read that
// system can be told less.
type ChildSystemAssigned struct {
	Child    string
	Parent   string
	ParentID string
	Slot     string
}

func (e *ChildSystemAssigned) Error() string {
	return fmt.Sprintf("storage: system %q fills slot %q in %q; unassign it from the slot first", e.Child, e.Slot, e.Parent)
}

// slotHolds is what a slot holds and the standards it accepts, by id and
// name.
func slotHolds(ctx context.Context, q querier, slotID string) (holds string, standards []slotRef, err error) {
	var ids, names []string
	if err := q.QueryRow(ctx, `select r.holds,
			coalesce(array_agg(st.id::text order by st.name) filter (where st.id is not null), '{}'),
			coalesce(array_agg(st.name order by st.name) filter (where st.id is not null), '{}')
		from system_slot r left join system_slot_standard ss on ss.slot_id = r.id left join standard st on st.id = ss.standard_id
		where r.id = $1 group by r.id`, slotID).Scan(&holds, &ids, &names); err != nil {
		return "", nil, fmt.Errorf("storage: what slot %s holds: %w", slotID, err)
	}
	for i := range ids {
		standards = append(standards, slotRef{ID: uuid.MustParse(ids[i]), Name: names[i]})
	}
	return holds, standards, nil
}

// lockSlotHolds is slotHolds with the slot's row locked FOR SHARE until
// commit, so a declaration switching what the slot holds waits for the
// assignment and then sees its member (SetSystemSlot's empty check), and an
// assignment behind such a switch reads what it committed.
func lockSlotHolds(ctx context.Context, tx pgx.Tx, slotID string) (string, []slotRef, error) {
	if _, err := tx.Exec(ctx, `select 1 from system_slot where id = $1 for share`, slotID); err != nil {
		return "", nil, fmt.Errorf("storage: lock slot %s for staffing: %w", slotID, err)
	}
	return slotHolds(ctx, tx, slotID)
}

// resolveChild resolves the system a child assignment names: first by name
// among the systems already in the outer one that the caller may read, when one
// alone has that name, else
// as any system reference. Either way it is resolved in the caller's
// system:read, then must be inside its system:update: an assignment writes onto
// the child as well as the outer system, since the child can then not be
// deleted.
func resolveChild(ctx context.Context, q querier, outerID, childRef string, read, action scope.Set) (*System, error) {
	ref := childRef
	rows, err := q.Query(ctx, `select o.id::text from membership_relationship m join system o on o.id = m.upstream_system_id
		where m.downstream_system_id = $1::uuid and o.name = $2`, outerID, childRef)
	if err != nil {
		return nil, fmt.Errorf("storage: resolve %s in system %s: %w", childRef, outerID, err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("storage: resolve %s in system %s: %w", childRef, outerID, err)
	}
	readable, err := inScopeTreeMany(ctx, q, systemTable, ids, read)
	if err != nil {
		return nil, err
	}
	if ids = inScopeOnly(ids, readable); len(ids) == 1 {
		ref = ids[0]
	}
	return resolveScoped(ctx, q, systemConfig, ref, read, action)
}

// childAssignmentImage is the audit image of one child's place in one slot
// of its parent (ADR-1442), as assignmentImage is a component's.
func childAssignmentImage(ctx context.Context, q txQuerier, systemID, slotID, childID, systemName, slotName, childName string) (map[string]any, error) {
	img := map[string]any{"system": systemName, "slot": slotName, "child_system": childName, "assigned": false}
	var position int
	err := q.QueryRow(ctx, `select ra.position from `+fillRows+` ra
		where ra.system_id = $1::uuid and ra.slot_id = $2 and ra.child_system_id = $3::uuid`, systemID, slotID, childID).Scan(&position)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return img, nil
	case err != nil:
		return nil, fmt.Errorf("storage: read child assignment image %s/%s/%s: %w", systemName, slotName, childName, err)
	}
	img["assigned"], img["position"] = true, position
	return img, nil
}

// AssignChildSystem puts a system in a slot of another system (#3657), which
// makes it a member of that system (#3636). It need not sit inside it: any
// system the caller may write fills a slot on any other. A name is looked up
// among the system's own children first. Refused when the system it would fill
// is already inside the child, or is the child (SystemLoopError, systemLoop),
// when the slot holds components (SlotHoldsShortfall), when the slot names
// standards and the child is built to none of them (StandardShortfall), when
// the child already fills another slot on the parent (ChildSystemAssigned), or
// when the slot is full. Both systems resolve in read and must be inside action, the
// caller's system:read and system:update. Idempotent. Audited in the same
// transaction.
//
// Lock order: the parent's staffing lock, its slot's position lock, the loop
// lock, then the child's row FOR SHARE, so a move or delete of the child waits for the
// assignment, and one that committed first is seen; then the slot's row FOR
// SHARE, so what it holds stays put (lockSlotHolds); then the parent's due
// mark, then its health lock (recomputeChain). The child's own health is
// not touched: the parent counts it by its alarms.
func (p *PG) AssignChildSystem(ctx context.Context, actorID, systemName, slotName, childName string, read, action scope.Set) error {
	_, err := retryDeadlock(ctx, func() (struct{}, error) {
		return struct{}{}, p.assignChildOnce(ctx, actorID, systemName, slotName, childName, read, action)
	})
	return p.orSystemGone(ctx, err, systemName, read, action)
}

func (p *PG) assignChildOnce(ctx context.Context, actorID, systemName, slotName, childName string, read, action scope.Set) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin assign child system: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	sys, err := resolveScoped(ctx, tx, systemConfig, systemName, read, action)
	if err != nil {
		return err
	}
	child, err := resolveChild(ctx, tx, sys.ID, childName, read, action)
	if err != nil {
		return err
	}
	// A fill is a membership write (#3636): the platform system takes no
	// operator system as a member, and joins no operator system (#1625).
	for _, id := range []string{sys.ID, child.ID} {
		if ok, err := isPlatformSystem(ctx, tx, id); err != nil {
			return err
		} else if ok {
			return ErrPlatformMemberReserved
		}
	}
	if err := lockSystemForStaffing(ctx, tx, sys.ID); err != nil {
		return err
	}
	slotID, slotDisplay, _, _, err := p.resolveSlot(ctx, tx, sys.ID, slotName)
	if err != nil {
		return err
	}
	if err := lockAdvisory(ctx, tx, slotPositionLockKey(sys.ID, slotID)); err != nil {
		return err
	}
	// Before the child's row is locked: a move of the child holds the loop lock
	// while it waits for that row. A child that is a member already adds nothing.
	if err := relationshipLoopLock(ctx, tx, relationship.TypeMembership); err != nil {
		return err
	}
	var member bool
	if err := tx.QueryRow(ctx, `select exists (select 1 from membership_relationship
		where downstream_system_id = $1::uuid and upstream_system_id = $2::uuid)`, sys.ID, child.ID).Scan(&member); err != nil {
		return fmt.Errorf("storage: check whether %s is a member of %s: %w", child.Name, sys.Name, err)
	}
	if !member {
		loop, err := systemLoop(ctx, tx, child.ID, sys.ID)
		if err != nil {
			return err
		}
		if loop {
			return &SystemLoopError{Inner: child.Name, Outer: sys.Name}
		}
	}
	var standardID, standardName *string
	if err := tx.QueryRow(ctx, `select s.standard_id::text, st.name from system s
		left join standard st on st.id = s.standard_id where s.id = $1::uuid for share of s`, child.ID).Scan(&standardID, &standardName); err != nil {
		return fmt.Errorf("storage: lock child system %s: %w", child.ID, err)
	}
	holds, standards, err := lockSlotHolds(ctx, tx, slotID)
	if err != nil {
		return err
	}
	if holds != SlotHoldsSystems {
		return &SlotHoldsShortfall{Slot: slotName, Holds: holds, Member: child.Name, Kind: "system"}
	}
	if len(standards) > 0 {
		ok := false
		for _, st := range standards {
			ok = ok || (standardID != nil && *standardID == st.ID.String())
		}
		if !ok {
			e := &StandardShortfall{Child: child.Name, Slot: slotName, WantStandards: slotRefNames(standards)}
			if standardName != nil {
				e.Standard = *standardName
			}
			return e
		}
	}
	var held string
	err = tx.QueryRow(ctx, `select r.name from `+fillRows+` ra join system_slot r on r.id = ra.slot_id
		where ra.system_id = $1::uuid and ra.child_system_id = $2::uuid and ra.slot_id <> $3`, sys.ID, child.ID, slotID).Scan(&held)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return fmt.Errorf("storage: check where child %s is assigned: %w", child.Name, err)
	default:
		return &ChildSystemAssigned{Child: child.Name, Parent: sys.Name, ParentID: sys.ID, Slot: held}
	}
	var here bool
	if err := tx.QueryRow(ctx, `select exists (select 1 from `+fillRows+` ra
		where ra.system_id = $1::uuid and ra.slot_id = $2 and ra.child_system_id = $3::uuid)`, sys.ID, slotID, child.ID).Scan(&here); err != nil {
		return fmt.Errorf("storage: check child assignment %s/%s: %w", systemName, slotName, err)
	}
	if here {
		return tx.Commit(ctx)
	}
	var capacity *int
	var have int
	if err := tx.QueryRow(ctx, `select r.capacity, (select count(*) from slot_fill ra where ra.system_id = $1::uuid and ra.slot_id = $2)
		from system_slot r where r.id = $2`, sys.ID, slotID).Scan(&capacity, &have); err != nil {
		return fmt.Errorf("storage: slot capacity check %s/%s: %w", systemName, slotID, err)
	}
	if capacity != nil && have >= *capacity {
		return &CapacityFullShortfall{Slot: slotDisplay, System: systemName, Have: have, Capacity: *capacity}
	}
	before, err := childAssignmentImage(ctx, tx, sys.ID, slotID, child.ID, sys.Name, slotName, child.Name)
	if err != nil {
		return err
	}
	// The child becomes a member of the system whose slot it fills (#3636):
	// the fill hangs on that membership. Then the lowest free position, as a
	// component's fill takes it.
	membershipID, err := addChildMemberTx(ctx, tx, sys.ID, child.ID)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `insert into slot_fill (system_id, slot_id, membership_relationship_id, position)
		select $1::uuid, $2, $3::uuid, coalesce(min(g.n), 1)
		from generate_series(1, (select count(*) + 1 from slot_fill where system_id = $1::uuid and slot_id = $2)) g(n)
		where not exists (select 1 from slot_fill ra where ra.system_id = $1::uuid and ra.slot_id = $2 and ra.position = g.n)`,
		sys.ID, slotID, membershipID); err != nil {
		return mapSlotWriteErr(err)
	}
	after, err := childAssignmentImage(ctx, tx, sys.ID, slotID, child.ID, sys.Name, slotName, child.Name)
	if err != nil {
		return err
	}
	if err := writeAuditRes(ctx, tx, actorID, "update", "slot_fill", slotID, before, after); err != nil {
		return err
	}
	// The parent's slot gained a member its rules read: it is due.
	if err := p.rerunRules(ctx, tx, dataChange{kind: changedMembers, systems: []string{sys.ID}}); err != nil {
		return err
	}
	if err := p.recomputeChain(ctx, tx, nil, []ownerRef{{ID: sys.ID, Name: sys.Name}}, nil); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit assign child system: %w", err)
	}
	return nil
}

// UnassignChildSystem takes a system out of a slot that holds systems
// (#3657): ErrAssignmentMissing when it was not filling it. Both systems
// resolve in read and must be inside action. What the outer system's rules held on
// the child as a member ends as replaced, as for a component leaving.
// Audited in the same transaction.
func (p *PG) UnassignChildSystem(ctx context.Context, actorID, systemName, slotName, childName string, read, action scope.Set) error {
	_, err := retryDeadlock(ctx, func() (struct{}, error) {
		return struct{}{}, p.unassignChildOnce(ctx, actorID, systemName, slotName, childName, read, action)
	})
	return err
}

func (p *PG) unassignChildOnce(ctx context.Context, actorID, systemName, slotName, childName string, read, action scope.Set) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin unassign child system: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	sys, err := resolveScoped(ctx, tx, systemConfig, systemName, read, action)
	if err != nil {
		return err
	}
	child, err := resolveChild(ctx, tx, sys.ID, childName, read, action)
	if err != nil {
		return err
	}
	if err := lockSystemForStaffing(ctx, tx, sys.ID); err != nil {
		return err
	}
	slotID, _, _, _, err := p.resolveSlot(ctx, tx, sys.ID, slotName)
	if err != nil {
		return err
	}
	if err := lockAdvisory(ctx, tx, slotPositionLockKey(sys.ID, slotID)); err != nil {
		return err
	}
	before, err := childAssignmentImage(ctx, tx, sys.ID, slotID, child.ID, sys.Name, slotName, child.Name)
	if err != nil {
		return err
	}
	// The fill goes, and with it the child's membership: a child system is a
	// member of a system while it fills one of its slots.
	var assignmentID, membershipID string
	if err := tx.QueryRow(ctx, `delete from slot_fill f using membership_relationship m
		where m.id = f.membership_relationship_id
		  and f.system_id = $1::uuid and f.slot_id = $2 and m.upstream_system_id = $3::uuid
		returning f.id, m.id`, sys.ID, slotID, child.ID).Scan(&assignmentID, &membershipID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrChildAssignmentMissing
		}
		return fmt.Errorf("storage: unassign child system: %w", err)
	}
	if _, err := tx.Exec(ctx, `delete from membership_relationship where id = $1::uuid`, membershipID); err != nil {
		return fmt.Errorf("storage: end child membership: %w", err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "delete", "slot_fill", assignmentID, before, nil); err != nil {
		return err
	}
	hctx, deferred := deferHealth(ctx)
	if err := p.clearReplacedTx(hctx, tx, actorID, sys.ID, child.ID); err != nil {
		return err
	}
	if err := p.rerunRules(ctx, tx, dataChange{kind: changedMembers, systems: []string{sys.ID}}); err != nil {
		return err
	}
	deferred.systems.add(ownerRef{ID: sys.ID, Name: sys.Name})
	if err := deferred.flush(ctx, p, tx); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit unassign child system: %w", err)
	}
	return nil
}

// errFillSlotBusy ends an attempt that found a slot to lock busy: a delete's,
// which an assign holds, or a fill's, which changed under it (holdSlotFor).
// retryDeadlock runs the write again from the start.
var errFillSlotBusy = errors.New("storage: a slot this write must hold is busy or has changed")

// lockFillSlots takes the position lock of every slot the filler fills, in one
// sorted statement, before the delete takes any other lock. An assign takes the
// slot's position lock and then the label and member locks, so a delete that
// took those first and the position locks after would wait on an assign that
// waits on it. column is upstream_component_id or upstream_system_id. The fills
// are read again under the member locks (releaseFills), so a fill that lands in
// between is still seen.
func lockFillSlots(ctx context.Context, tx pgx.Tx, column, fillerID string) error {
	if column != "upstream_component_id" && column != "upstream_system_id" {
		return fmt.Errorf("storage: lock fill slots of %q", column)
	}
	if _, err := tx.Exec(ctx, `select pg_advisory_xact_lock(hashtextextended(k, 0)) from (
		select distinct 'slot_fill/' || f.system_id::text || '/' || f.slot_id::text as k
		from slot_fill f join membership_relationship m on m.id = f.membership_relationship_id
		where m.`+column+` = $1::uuid order by 1) s`, fillerID); err != nil {
		return fmt.Errorf("storage: lock the slots %s fills: %w", fillerID, err)
	}
	return nil
}

// releaseFills ends every slot fill the component or system given holds, in
// the delete's own transaction (#3755). A system may fill a slot on any other,
// so the one who fills it can sit where its admin has no write on the system
// that holds the slot, and a delete must not wait on a step that admin cannot
// take. Each ended fill gets its audit row, and the system that held the slot
// is marked due, since its rules read the filler. The membership itself ends
// with the delete, and relationship_history keeps it. column names the filler:
// upstream_component_id or upstream_system_id. The caller holds the filler's
// row lock.
func (p *PG) releaseFills(ctx context.Context, tx pgx.Tx, actorID, column, fillerID string) error {
	if column != "upstream_component_id" && column != "upstream_system_id" {
		return fmt.Errorf("storage: release fills of %q", column)
	}
	byLink := ""
	if column == "upstream_component_id" {
		byLink = `
			union all select f.id, true from slot_fill f join manages_relationship l on l.id = f.manages_relationship_id where l.upstream_component_id = $1::uuid`
	}
	rows, err := tx.Query(ctx, `with held(id, by_link) as (
			select f.id, false from slot_fill f join membership_relationship m on m.id = f.membership_relationship_id where m.`+column+` = $1::uuid`+byLink+`)
		select f.id::text, f.system_id::text, f.slot_id::text, s.name, sl.name, coalesce(c.name, cs.name), h.by_link
		from held h join slot_fill f on f.id = h.id
		join system s on s.id = f.system_id
		join system_slot sl on sl.id = f.slot_id
		left join component c on c.id = $1::uuid
		left join system cs on cs.id = $1::uuid
		order by s.name, sl.name, f.id`, fillerID)
	if err != nil {
		return fmt.Errorf("storage: fills of %s: %w", fillerID, err)
	}
	type fill struct {
		ID, systemID, slotID, system, slot, filler string
		byLink                                     bool
	}
	var fills []fill
	for rows.Next() {
		var x fill
		if err := rows.Scan(&x.ID, &x.systemID, &x.slotID, &x.system, &x.slot, &x.filler, &x.byLink); err != nil {
			rows.Close()
			return fmt.Errorf("storage: scan fill of %s: %w", fillerID, err)
		}
		fills = append(fills, x)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("storage: fills of %s: %w", fillerID, err)
	}
	if len(fills) == 0 {
		return nil
	}
	// The position locks the assign and unassign paths take, so a fill being
	// placed or moved in the slot is not raced. lockFillSlots took the ones for
	// the fills it saw, and asking again for those succeeds at once. A slot it
	// did not see (a fill that landed since) is only tried: waiting for it now
	// would hold the label lock against an assign that holds that slot, so a
	// busy one ends the attempt and the delete starts over from lockFillSlots.
	//
	// A service's own fills need none of them (#3756): only a write that holds the
	// service's records puts it in a slot, and the delete holds those (Locking,
	// step 4). A platform fills a slot on every system it serves, and Postgres has
	// no room for a lock on each.
	keys := make([]string, 0, len(fills))
	ids := make([]string, 0, len(fills))
	for _, x := range fills {
		if !x.byLink {
			keys = append(keys, slotPositionLockKey(x.systemID, x.slotID))
		}
		ids = append(ids, x.ID)
	}
	slices.Sort(keys)
	keys = slices.Compact(keys)
	var all bool
	if err := tx.QueryRow(ctx, `select coalesce(bool_and(got), true) from (select pg_try_advisory_xact_lock(hashtextextended(k, 0)) as got from unnest($1::text[]) as t(k)) s`, keys).Scan(&all); err != nil {
		return fmt.Errorf("storage: lock the slots of %s: %w", fillerID, err)
	}
	if !all {
		return errFillSlotBusy
	}
	// The fills read above were read before their locks: an unassign that held
	// one may have ended its fill since, so the delete takes only the fills
	// still there, and one already gone counts as ended with no second row.
	drows, err := tx.Query(ctx, `delete from slot_fill where id = any($1::uuid[]) returning id::text, position`, ids)
	if err != nil {
		return fmt.Errorf("storage: end the fills of %s: %w", fillerID, err)
	}
	ended := map[string]int{}
	for drows.Next() {
		var id string
		var position int
		if err := drows.Scan(&id, &position); err != nil {
			drows.Close()
			return fmt.Errorf("storage: scan ended fill of %s: %w", fillerID, err)
		}
		ended[id] = position
	}
	drows.Close()
	if err := drows.Err(); err != nil {
		return fmt.Errorf("storage: end the fills of %s: %w", fillerID, err)
	}
	auditIDs := make([]string, 0, len(ended))
	befores := make([]any, 0, len(ended))
	parents := make([]string, 0, len(ended))
	var staffed []string // the systems it sat in, whose calc rules read it
	for _, x := range fills {
		position, ok := ended[x.ID]
		if !ok {
			continue
		}
		before := map[string]any{"system": x.system, "slot": x.slot, "assigned": true, "position": position}
		if column == "upstream_component_id" {
			before["component"] = x.filler
		} else {
			before["child_system"] = x.filler
		}
		auditIDs = append(auditIDs, x.ID)
		befores = append(befores, before)
		parents = append(parents, x.systemID)
		if !x.byLink {
			staffed = append(staffed, x.systemID)
		}
	}
	if len(parents) == 0 {
		return nil
	}
	if err := writeAuditDeletes(ctx, tx, actorID, "slot_fill", auditIDs, befores); err != nil {
		return err
	}
	slices.Sort(parents)
	parents = slices.Compact(parents)
	if err := p.rerunRules(ctx, tx, dataChange{kind: changedMembers, systems: parents}); err != nil {
		return err
	}
	slices.Sort(staffed)
	return p.rerunRules(ctx, tx, dataChange{kind: changedStaffing, systems: slices.Compact(staffed)})
}

// markParentsOfFaults marks due each parent whose slot holds one of systems
// whose health, by its alarms now or as last recorded, is not healthy
// (#3657, #3696): the outer system's rules read the child's open alarms, and the
// skip's fingerprint reads none, so the mark is durable, as
// staffedMarkingFaults writes a member component's. It costs one statement
// when no system given fills a slot.
func (p *PG) markParentsOfFaults(ctx context.Context, q txQuerier, systems []string) error {
	rows, err := q.Query(ctx, `select distinct m.upstream_system_id::text from membership_relationship m
		join slot_fill f on f.membership_relationship_id = m.id
		where m.upstream_system_id = any($1::uuid[]) order by 1`, systems)
	if err != nil {
		return fmt.Errorf("storage: children in slots among %d systems: %w", len(systems), err)
	}
	children, err := scanNames(rows, "children in slots")
	if err != nil || len(children) == 0 {
		return err
	}
	own, err := systemAlarmInputsMany(ctx, q, children)
	if err != nil {
		return err
	}
	faulty := make([]bool, len(children))
	for i, id := range children {
		faulty[i] = health.SystemValue(own[id]) != health.Healthy
	}
	tag, err := q.Exec(ctx, `
		with x as (
			select c.id, c.faulty or coalesce(l.v, $4::text) <> $4::text as faulty
			from unnest($1::uuid[], $2::bool[]) as c(id, faulty)
			left join lateral (select p.value #>> '{}' as v from property p
				where p.system_id = c.id and p.property_type_id = (select id from property_type_in_effect() property_type where name = $3::text)
				  and p.instance = '' and p.provenance = 'calculated'
				order by p.id desc limit 1) l on true),
		parent as (
			select distinct ra.system_id from `+fillRows+` ra join x on x.id = ra.child_system_id and x.faulty)
		insert into system_event_rule_due (system_id, by_change)
		select s.id, $5 from system s join parent f on f.system_id = s.id
		where exists (select 1 from system_event_rule_binding b where b.platform or b.system_id = s.id or b.standard_id = s.standard_id)
		   or exists (select 1 from system_event_rule_firing rf where rf.system_id = s.id)
		   or exists (select 1 from alarm a where a.system_id = s.id and a.cleared_at is null and a.system_event_rule_id is not null)`, children, faulty, healthKey, health.Healthy.String(), byChange(ctx))
	if err != nil {
		return fmt.Errorf("storage: mark the parents of %d children: %w", len(children), err)
	}
	standardRuleMarks.Add(tag.RowsAffected())
	return nil
}

// childStandardAccepted reports whether a child is built to one of a slot's
// accepted standards; a slot naming none accepts any child.
func childStandardAccepted(ctx context.Context, q querier, childID string, standards []slotRef) (bool, error) {
	if len(standards) == 0 {
		return true, nil
	}
	var std *string
	if err := q.QueryRow(ctx, `select standard_id::text from system where id = $1::uuid`, childID).Scan(&std); err != nil {
		return false, fmt.Errorf("storage: standard of child %s: %w", childID, err)
	}
	for _, st := range standards {
		if std != nil && *std == st.ID.String() {
			return true, nil
		}
	}
	return false, nil
}

// healthChildMembers is the systems in a system that sysRead admits, for its
// health report (#3657): each with its health by its open alarms (what a slot
// counts), the slot it fills and those alarms. One in no slot counts for
// nothing (#4569).
func (p *PG) healthChildMembers(ctx context.Context, q txQuerier, systemID string, sysRead scope.Set) ([]HealthMember, error) {
	f := newReadFilter(systemTable, sysRead, 2)
	rows, err := q.Query(ctx, f.With+`
		select cs.id::text, cs.name, coalesce(r.name, '') from membership_relationship m
		join system cs on cs.id = m.upstream_system_id
		left join slot_fill ra on ra.membership_relationship_id = m.id
		left join system_slot r on r.id = ra.slot_id
		where m.downstream_system_id = $1::uuid and m.ended_at is null and `+f.Pred("cs.id")+`
		order by cs.name, cs.id`, append([]any{systemID}, f.Args...)...)
	if err != nil {
		return nil, fmt.Errorf("storage: child members of %s: %w", systemID, err)
	}
	var out []HealthMember
	var ids []string
	for rows.Next() {
		m := HealthMember{Kind: "system"}
		if err := rows.Scan(&m.ID, &m.Name, &m.Slot); err != nil {
			rows.Close()
			return nil, fmt.Errorf("storage: scan child member: %w", err)
		}
		m.OutsideSlot = m.Slot == ""
		out = append(out, m)
		ids = append(ids, m.ID)
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(out) == 0 {
		return out, err
	}
	own, err := systemAlarmInputsMany(ctx, q, ids)
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Health = health.SystemValue(own[out[i].ID]).String()
		if out[i].Alarms, err = p.openSystemAlarms(ctx, q, out[i].ID, scope.Set{}, sysRead); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// addChildMemberTx makes a child system a member of a system, or finds the
// membership it already has, and returns its id (#3636).
func addChildMemberTx(ctx context.Context, q txQuerier, systemID, childID string) (string, error) {
	var id string
	if err := q.QueryRow(ctx, `
		with ins as (
			insert into membership_relationship (downstream_system_id, upstream_system_id, by)
			values ($1::uuid, $2::uuid, 'hand')
			on conflict (downstream_system_id, upstream_system_id) where upstream_system_id is not null do nothing
			returning id
		)
		select coalesce((select id from ins), (select id from membership_relationship
			where downstream_system_id = $1::uuid and upstream_system_id = $2::uuid))::text`,
		systemID, childID).Scan(&id); err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23503" {
			return "", ErrSystemNotFound // one of the two was deleted under this write
		}
		return "", fmt.Errorf("storage: make %s a member of %s: %w", childID, systemID, err)
	}
	return id, nil
}
