package storage

import (
	"context"
	"errors"
	"fmt"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/jackc/pgx/v5"
)

// Membership sentinels. Occupied is the delete-refused answer, kept distinct from
// the generic ErrReferenced because here the gateway DOES know the cause: a
// membership is only ever held open by a slot fill.
var (
	ErrMemberNotFound = errors.New("storage: component is not a member of this system")
	ErrMemberOccupied = errors.New("storage: member still fills a slot in this system")
)

// Member is a component's membership of a system (#3636: a membership
// relationship, the component upstream and the system downstream). IsPrimary
// marks the one that
// answers a question asked without a system in hand; it is a default for
// context-free callers, not a resolution rule.
//
// SystemCount is how many systems this component belongs to in total, carried on
// every row because "is this shared" is a fact about the component that a single
// binding cannot answer. Without it a reader has only IsPrimary, and those are
// different questions: a component whose default is here can still serve three
// other systems, and a surface that inferred sharing from the default would call
// that one exclusive.
type Member struct {
	ID string
	// SystemID and ComponentID are the NAMES of the two ends (the field names
	// predate ADR-0062, when the name was the address); SystemUUID and
	// ComponentUUID are the uuids, which is what a console that must
	// disambiguate a same-named system across placements needs (#645's class:
	// a name-only wire gives the console nothing to address by).
	SystemID      string
	ComponentID   string
	SystemUUID    string
	ComponentUUID string
	// SystemLabel and ComponentLabel are each end's label, "" when it has none.
	SystemLabel    string
	ComponentLabel string
	IsPrimary      bool
	SystemCount    int
	// ComponentHealth is the component's own recorded verdict (#940), the
	// same read the fleet view's dots make: a system's view polls its members'
	// health off its members read rather than the whole fleet view.
	ComponentHealth string
}

// memberCols is the read shape. systemOpen and componentOpen are the SQL
// conditions under which the reader may open each end: outside one, the read
// selects that end's name and label and nothing else of it (ADR-4472). What a
// membership says of its component (its health, how many systems it is in and
// whether this is its primary) is the component's.
func memberCols(systemOpen, componentOpen string) string {
	return `m.id, s.name, coalesce(s.label, ''), c.name, coalesce(c.label, ''), ` +
		openOnly(systemOpen, `s.id::text`, `''`) + `, ` + openOnly(componentOpen, `c.id::text`, `''`) + `, ` +
		openOnly(componentOpen, `m.is_primary`, `false`) + `, ` +
		openOnly(componentOpen, `(select count(*) from membership_relationship peer where peer.upstream_component_id = m.upstream_component_id)`, `0`) + `, ` +
		openOnly(componentOpen, latestComponentHealth("c"), `''`)
}

// memberFrom joins both ends back to their names, because a membership is
// displayed as "this component, in this system" and the row stores ids. The
// join to component keeps a child system's membership out: these are a
// system's components.
const memberFrom = ` from membership_relationship m
	join system s on s.id = m.downstream_system_id
	join component c on c.id = m.upstream_component_id`

func scanMember(row pgx.Row) (*Member, error) {
	var m Member
	if err := row.Scan(&m.ID, &m.SystemID, &m.SystemLabel, &m.ComponentID, &m.ComponentLabel, &m.SystemUUID, &m.ComponentUUID, &m.IsPrimary, &m.SystemCount, &m.ComponentHealth); err != nil {
		return nil, err
	}
	return &m, nil
}

// AddMember binds a component into a system, idempotently. The first membership a
// component gets becomes its primary with nobody asking: a component in exactly
// one system, which is nearly all of them, must never surface the concept. A
// later membership does not steal that default.
//
// Both ends are scope-checked (#510): read and action are the caller's
// system:read and system:update sets, componentRead and componentAction its
// component:read and component:update sets. A membership writes onto its
// component (its primary, its label, the system band of its cascade), so a
// caller that may write the system but not the component binds nothing.
func (p *PG) AddMember(ctx context.Context, actorID, systemName, componentName string, read, action, componentRead, componentAction scope.Set) error {
	// It moves the component's cascade (ownersMoved), taking rule rows and
	// calc marks that can cross a batch's locks: retried whole on a deadlock
	// abort, as DeleteComponent is (#3329).
	ctx = placeRightsGiven(ctx, read, action, componentRead, componentAction)
	_, err := retryDeadlock(ctx, func() (struct{}, error) {
		return struct{}{}, p.addMemberOnce(ctx, actorID, systemName, componentName, read, action, componentRead, componentAction)
	})
	return err
}

func (p *PG) addMemberOnce(ctx context.Context, actorID, systemName, componentName string, read, action, componentRead, componentAction scope.Set) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin add member: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	systemID, componentID, err := p.resolveMembershipEnds(ctx, tx, systemName, componentName, read, action, componentRead, componentAction)
	if err != nil {
		return err
	}
	// The label lock before the insert, not at the cascade below: the insert's
	// foreign key shares the system's row, and a label cascade holding the lock
	// waits for that row FOR UPDATE (#1214).
	if err := lockMemberPlace(ctx, tx, componentID); err != nil {
		return err
	}
	// The before-image is read under the component's membership lock (which
	// lockMemberWrite already holds), so it is the state this bind replaces.
	before, err := memberImage(ctx, tx, systemID, componentID, systemName, componentName)
	if err != nil {
		return err
	}
	watch, err := watchPlaces(ctx, tx, componentTable, componentID)
	if err != nil {
		return err
	}
	if _, err := addMemberTx(ctx, tx, systemID, componentID); err != nil {
		return err
	}
	if err := watch.gained(ctx, tx); err != nil {
		return err
	}
	// A component's label can read its PRIMARY system's type (#685), and the
	// first membership a component gets becomes that primary with nobody
	// asking, so a bind is a label write path. Restamped here rather than
	// inside addMemberTx because CreateComponent's own stamp already runs after
	// its membership, and a cascade there would render the same row twice.
	if err := p.cascadeComponentLabel(ctx, tx, componentID); err != nil {
		return err
	}
	after, err := memberImage(ctx, tx, systemID, componentID, systemName, componentName)
	if err != nil {
		return err
	}
	if err := p.memberMoved(ctx, tx, systemID, componentID); err != nil {
		return err
	}
	if err := writeMemberAudit(ctx, tx, actorID, "update", before, after); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit add member: %w", err)
	}
	return nil
}

// memberMoved is what a component joining or leaving a system moves beyond
// the membership itself. Its primary system may have moved, and with it what
// it resolves its variables to (#3255). The system's rules read every
// component in it, in a slot or not (#3696), so the system is marked due, and
// its health is written again, since which roots are outside the system turns
// on its members. The marks go after the rule rows (ownersMoved's order) and
// one recompute goes last (#3489).
func (p *PG) memberMoved(ctx context.Context, tx pgx.Tx, systemID, componentID string) error {
	hctx, deferred := deferHealth(ctx)
	if err := p.ownersMoved(hctx, tx, []string{componentID}, nil); err != nil {
		return err
	}
	if err := p.rerunRules(ctx, tx, dataChange{kind: changedMembers, systems: []string{systemID}}); err != nil {
		return err
	}
	deferred.systems.add(ownerRef{ID: systemID})
	return deferred.flush(ctx, p, tx)
}

// addMemberTx is the insert on its own, so the fill path can make a
// component a member of the system whose slot it fills within the same
// transaction rather than making the operator say it twice. Takes both ids
// directly: every caller (AddMember, the fill) has already resolved them, so
// there is no name left to re-derive an id from, ambiguously or otherwise
// (#627). It returns the membership's id, new or already there.
func addMemberTx(ctx context.Context, q txQuerier, systemID, componentID string) (string, error) {
	// Whether this membership becomes the default is decided by reading the
	// component's other memberships, which is compare-then-act and therefore wrong
	// under READ COMMITTED without serializing it: two rooms claiming a component
	// at the same instant would each see none and each claim the default, and the
	// partial unique index would then fail the loser's write outright rather than
	// letting it become an ordinary member. Two rooms wired at once is an ordinary
	// afternoon, so this is not a corner.
	if err := lockMemberComponent(ctx, q, componentID); err != nil {
		return "", err
	}
	// The primary is the row's own absence of competition: it is the default only
	// when this component has no membership yet. The platform guard (#1625)
	// rides the same statement, so a create into a system pays no extra round
	// trip for it: the platform system admits no member this way (outpost
	// registration and a server's boot write their own), and an outpost's or a
	// server's platform component joins no other system. The insert lands only when neither holds.
	var platformSystem, platformComponent bool
	var id *string
	if err := q.QueryRow(ctx, `
		with guard as (
			select exists(select 1 from system s join system_type st on st.id = s.system_type_id
				where s.id = $1::uuid and st.namespace = 'builtin' and st.name = $3) as platform_system,
			`+platformComponentExists("$2")+` as platform_component
		), ins as (
			insert into membership_relationship (downstream_system_id, upstream_component_id, is_primary, by)
			select $1::uuid, $2::uuid, not exists (select 1 from membership_relationship where upstream_component_id = $2::uuid), 'hand'
			from guard where not platform_system and not platform_component
			on conflict (downstream_system_id, upstream_component_id) where upstream_component_id is not null do nothing
			returning id
		)
		select platform_system, platform_component,
			coalesce((select id from ins), (select id from membership_relationship
				where downstream_system_id = $1::uuid and upstream_component_id = $2::uuid))::text
		from guard`,
		systemID, componentID, platformTypeName).Scan(&platformSystem, &platformComponent, &id); err != nil {
		return "", fmt.Errorf("storage: add member: %w", err)
	}
	switch {
	case platformSystem:
		return "", ErrPlatformMemberReserved
	case platformComponent:
		return "", ErrPlatformComponentReserved
	case id == nil:
		return "", fmt.Errorf("storage: add member %s to %s: no membership", componentID, systemID)
	}
	return *id, nil
}

// RemoveMember ends a component's membership of a system. Refused while the
// component still fills a slot there: the fill hangs on the membership.
//
// componentRead and componentAction are the caller's component:read and
// component:update sets (#510): unbinding moves the component's primary and
// restamps its label, so it is a write on the component as well as on the
// system. See resolveMembershipEndsForRemoval for how each is used.
func (p *PG) RemoveMember(ctx context.Context, actorID, systemName, componentName string, read, action, componentRead, componentAction scope.Set) error {
	// It moves the component's cascade (ownersMoved), taking rule rows and
	// calc marks that can cross a batch's locks: retried whole on a deadlock
	// abort, as DeleteComponent is (#3329).
	ctx = placeRightsGiven(ctx, read, action, componentRead, componentAction)
	_, err := retryDeadlock(ctx, func() (struct{}, error) {
		return struct{}{}, p.removeMemberOnce(ctx, actorID, systemName, componentName, read, action, componentRead, componentAction)
	})
	return err
}

func (p *PG) removeMemberOnce(ctx context.Context, actorID, systemName, componentName string, read, action, componentRead, componentAction scope.Set) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin remove member: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	systemID, componentID, err := p.resolveMembershipEndsForRemoval(ctx, tx, systemName, componentName, read, action, componentRead, componentAction)
	if err != nil {
		return err
	}
	if err := refusePlatformMembership(ctx, tx, systemID, componentID); err != nil {
		return err
	}
	if err := lockMemberPlace(ctx, tx, componentID); err != nil {
		return err
	}
	before, err := memberImage(ctx, tx, systemID, componentID, systemName, componentName)
	if err != nil {
		return err
	}
	var staffing int
	if err := tx.QueryRow(ctx, `
		select count(*) from slot_fill f join membership_relationship m on m.id = f.membership_relationship_id
		where f.system_id = $1::uuid
		  and m.upstream_component_id = $2::uuid`,
		systemID, componentID).Scan(&staffing); err != nil {
		return fmt.Errorf("storage: count member slots: %w", err)
	}
	if staffing > 0 {
		return ErrMemberOccupied
	}
	watch, err := watchPlaces(ctx, tx, componentTable, componentID)
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `delete from membership_relationship
		where downstream_system_id = $1::uuid
		  and upstream_component_id = $2::uuid`,
		systemID, componentID)
	if err != nil {
		return fmt.Errorf("storage: remove member: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrMemberNotFound
	}
	// The default cannot be left pointing at a membership that no longer exists. If
	// exactly one remains it becomes the default, which is the same rule that gave
	// the first membership its default: a component with one system never carries
	// an unanswered question.
	if err := promoteSolePrimary(ctx, tx, componentID); err != nil {
		return err
	}
	if err := watch.gained(ctx, tx); err != nil {
		return err
	}
	// Unbinding moves the primary twice over: away from the system just
	// removed, and (via the promotion above) possibly onto the sole survivor.
	// Either way what .SystemTypeLabel reads has changed (#685).
	if err := p.cascadeComponentLabel(ctx, tx, componentID); err != nil {
		return err
	}
	if err := p.memberMoved(ctx, tx, systemID, componentID); err != nil {
		return err
	}
	if err := writeMemberAudit(ctx, tx, actorID, "delete", before, nil); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit remove member: %w", err)
	}
	return nil
}

// memberImage is one membership as its audit image (ADR-1442): both ends by
// name (and the component by id, since the row's resource_id is the system's),
// whether the component is a member at all, and whether this is its default. A
// bind's before-image is the non-member (member and is_primary false), so the
// row says what the write moved. Read in the caller's transaction, under the
// component's membership lock.
func memberImage(ctx context.Context, q querier, systemID, componentID, systemName, componentName string) (map[string]any, error) {
	member, primary := true, false
	var id string
	err := q.QueryRow(ctx, `select id::text, is_primary from membership_relationship where downstream_system_id = $1::uuid and upstream_component_id = $2::uuid`,
		systemID, componentID).Scan(&id, &primary)
	if errors.Is(err, pgx.ErrNoRows) {
		member = false
	} else if err != nil {
		return nil, fmt.Errorf("storage: read member: %w", err)
	}
	img := map[string]any{
		"type": "membership", "system": systemName, "system_id": systemID, "component": componentName, "component_id": componentID,
		"member": member, "is_primary": primary,
	}
	if member {
		img["id"] = id
	}
	return img, nil
}

// writeMemberAudit writes one membership write's audit row under the
// relationship resource, keyed by the membership's id (#3636): before is the
// image the write replaced, after the one it left, either nil.
func writeMemberAudit(ctx context.Context, tx pgx.Tx, actorID, verb string, before, after map[string]any) error {
	membershipID, _ := after["id"].(string)
	if membershipID == "" {
		membershipID, _ = before["id"].(string)
	}
	return writeAuditRes(ctx, tx, actorID, verb, "relationship", membershipID, before, after)
}

// lockMemberComponent serializes every write that can move a component's default.
// The component is the unit because the default is a property of the component,
// not of one binding, and it is the same key from either side of the relation.
// Keyed on the id, not the name: two components could share a name once #627
// lands, and a name-keyed lock would serialize two unrelated components'
// writes against each other for no reason (or, worse, none at all, if it
// still let both interleave because the string happened to differ from the
// row it should have matched).
func lockMemberComponent(ctx context.Context, q txQuerier, componentID string) error {
	return lockAdvisory(ctx, q, "membership/"+componentID)
}

// lockMemberWrite is lockMemberComponent for a write that restamps the
// component's label afterwards: the label lock first, then the component's. The
// order is the same on every such path (bind, unbind, re-default, a system's
// release), because two of them taking the pair in opposite orders on one
// component would deadlock on each other, and a bind that took the label lock
// only at its cascade would hold the system row's key share while it waited
// (#1214). CreateComponent's bind does not use it: its component is new, so no
// other write can name it, and it restamps by its own row without the lock.
func lockMemberWrite(ctx context.Context, q txQuerier, componentID string) error {
	if err := lockLabelRecompute(ctx, q); err != nil {
		return err
	}
	return lockMemberComponent(ctx, q, componentID)
}

// lockMemberPlace is lockMemberWrite, then the placement lock, for a write that
// can change the component's primary system: a component with no location of
// its own sits where that system does, so the write is a move (#4446).
func lockMemberPlace(ctx context.Context, q txQuerier, componentID string) error {
	if err := lockMemberWrite(ctx, q, componentID); err != nil {
		return err
	}
	return lockPlacementWrite(ctx, q)
}

// promoteSolePrimary makes a component's only remaining membership its default,
// when losing one left it without a default and with nothing to choose between.
// Takes the component's id directly (see addMemberTx).
func promoteSolePrimary(ctx context.Context, q txQuerier, componentID string) error {
	if _, err := q.Exec(ctx, `
		update membership_relationship set is_primary = true
		where upstream_component_id = $1::uuid
		  and not exists (select 1 from membership_relationship p
		                  where p.upstream_component_id = $1::uuid and p.is_primary)
		  and (select count(*) from membership_relationship c
		       where c.upstream_component_id = $1::uuid) = 1`,
		componentID); err != nil {
		return fmt.Errorf("storage: promote sole primary: %w", err)
	}
	return nil
}

// releaseSystemMembers ends every membership of a system that is about to be
// deleted, and it exists because the database was already doing this and
// nobody could hook it: the membership's system foreign key is ON DELETE
// CASCADE, so a delete has always taken the memberships with it, silently and
// outside every consequence the gateway attaches to losing one. The system's
// own slot fills go first, since each hangs on a membership.
//
// Two of those consequences are the whole point. A component whose DEFAULT
// membership was in this system reads a different .SystemTypeLabel afterwards
// (#685), so its stored label is stale the moment the row goes; and a component
// left holding exactly one membership has to have it promoted, or it carries an
// unanswered question forever, which is the rule AddMember and RemoveMember
// both already enforce. Deleting the rows here rather than letting the cascade
// do it is what makes both reachable: the cascade fires during the parent's
// own DELETE, by which point the membership rows are gone and unreadable.
//
// The lock is taken over every affected component, not only the defaulted ones,
// for the same reason addMemberTx takes it: deciding a default by reading the
// other memberships is compare-then-act, so a concurrent AddMember reading this
// system's membership as still present would decline the default that this
// delete is about to vacate, and the component would end with none.
func (p *PG) releaseSystemMembers(ctx context.Context, tx pgx.Tx, systemID string) error {
	ids, err := memberComponentIDs(ctx, tx, systemID)
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		return nil
	}
	if err := lockLabelRecompute(ctx, tx); err != nil {
		return err
	}
	for _, id := range ids {
		if err := lockMemberComponent(ctx, tx, id); err != nil {
			return err
		}
	}
	// A member left with one other system falls to it, and sits where it does.
	if err := lockPlacementWrite(ctx, tx); err != nil {
		return err
	}
	watch, err := watchPlaces(ctx, tx, componentTable, ids...)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `delete from slot_fill where system_id = $1::uuid`, systemID); err != nil {
		return fmt.Errorf("storage: release system fills: %w", err)
	}
	if _, err := tx.Exec(ctx, `delete from membership_relationship where downstream_system_id = $1::uuid`, systemID); err != nil {
		return fmt.Errorf("storage: release system members: %w", err)
	}
	for _, id := range ids {
		if err := promoteSolePrimary(ctx, tx, id); err != nil {
			return err
		}
	}
	if err := watch.gained(ctx, tx); err != nil {
		return err
	}
	// One recompute over the whole released set, not one per component: a
	// system can hold a room's worth of them, and the restamp is the same
	// engine either way (see cascadeComponentLabels).
	return p.cascadeComponentLabels(ctx, tx, ids)
}

// memberComponentIDs reads the components bound into a system, ids only, for a
// caller about to change every one of their memberships at once.
func memberComponentIDs(ctx context.Context, q querier, systemID string) ([]string, error) {
	rows, err := q.Query(ctx, `select upstream_component_id from membership_relationship
		where downstream_system_id = $1::uuid and upstream_component_id is not null`, systemID)
	if err != nil {
		return nil, fmt.Errorf("storage: read system members: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("storage: scan system member id: %w", err)
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// SetPrimaryMember moves the default to this membership. The move is one
// statement per side inside one transaction, so there is never a moment with two
// defaults (which the partial unique index would refuse) or none.
//
// The component is resolved among this system's members, the same resolve
// RemoveMember makes, and must be inside componentAction, the caller's
// component:update set (#510): the default decides which system's band every
// cascade on the component reads, which is a write on the component.
func (p *PG) SetPrimaryMember(ctx context.Context, actorID, systemName, componentName string, read, action, componentRead, componentAction scope.Set) error {
	// It moves the component's cascade (ownersMoved), taking rule rows and
	// calc marks that can cross a batch's locks: retried whole on a deadlock
	// abort, as DeleteComponent is (#3329).
	ctx = placeRightsGiven(ctx, read, action, componentRead, componentAction)
	_, err := retryDeadlock(ctx, func() (struct{}, error) {
		return struct{}{}, p.setPrimaryMemberOnce(ctx, actorID, systemName, componentName, read, action, componentRead, componentAction)
	})
	return err
}

func (p *PG) setPrimaryMemberOnce(ctx context.Context, actorID, systemName, componentName string, read, action, componentRead, componentAction scope.Set) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin set primary member: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	systemID, componentID, err := p.resolveMembershipEndsForRemoval(ctx, tx, systemName, componentName, read, action, componentRead, componentAction)
	if err != nil {
		return err
	}
	if err := lockMemberPlace(ctx, tx, componentID); err != nil {
		return err
	}
	before, err := memberImage(ctx, tx, systemID, componentID, systemName, componentName)
	if err != nil {
		return err
	}
	watch, err := watchPlaces(ctx, tx, componentTable, componentID)
	if err != nil {
		return err
	}
	// One with no location of its own sits where its primary system does, so
	// this moves it.
	var moves bool
	if err := tx.QueryRow(ctx, `select component_chain_place($1::uuid) is null`, componentID).Scan(&moves); err != nil {
		return fmt.Errorf("storage: read where the member sits: %w", err)
	}
	if moves {
		if err := refuseShared(ctx, tx, componentID, nil, componentAction, ErrSharedMove); err != nil {
			return err
		}
	}
	// Clear first: the index permits at most one primary per component, so the old
	// one has to go before the new one lands.
	if _, err := tx.Exec(ctx, `
		update membership_relationship set is_primary = false
		where upstream_component_id = $1::uuid and is_primary
		  and downstream_system_id <> $2::uuid`,
		componentID, systemID); err != nil {
		return fmt.Errorf("storage: clear primary member: %w", err)
	}
	tag, err := tx.Exec(ctx, `
		update membership_relationship set is_primary = true
		where upstream_component_id = $1::uuid
		  and downstream_system_id = $2::uuid`,
		componentID, systemID)
	if err != nil {
		return fmt.Errorf("storage: set primary member: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrMemberNotFound
	}
	if err := watch.gained(ctx, tx); err != nil {
		return err
	}
	// Re-defaulting is the purest case of the membership write path: nothing
	// about the component or its systems changed except WHICH one answers a
	// question asked without a system in hand, and that is exactly what
	// .SystemTypeLabel reads (#685).
	if err := p.cascadeComponentLabel(ctx, tx, componentID); err != nil {
		return err
	}
	after, err := memberImage(ctx, tx, systemID, componentID, systemName, componentName)
	if err != nil {
		return err
	}
	// The component's primary system may have moved, and with it what it
	// resolves its variables to (#3255).
	if err := p.ownersMoved(ctx, tx, []string{componentID}, nil); err != nil {
		return err
	}
	if err := writeMemberAudit(ctx, tx, actorID, "update", before, after); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit set primary member: %w", err)
	}
	return nil
}

// ListMembers returns every component bound into a system, ordered by name.
// read admits the system; compRead, the caller's component:read set, decides
// which members they may open: outside it the row is the component's name and
// label and nothing else (ADR-4472), no ComponentUUID among what it leaves out.
func (p *PG) ListMembers(ctx context.Context, systemName string, read, compRead scope.Set) ([]Member, error) {
	if err := checkScopeWiring(compRead, "component"); err != nil {
		return nil, err
	}
	sys, err := scopedGet(ctx, p, systemConfig, systemName, read)
	if err != nil {
		return nil, err
	}
	f := newReadFilter(componentTable, compRead, 2)
	return p.listMembers(ctx, f, `true`, f.Pred(`c.id`), `m.downstream_system_id = $1::uuid order by c.name, c.id`, sys.ID)
}

// ComponentMemberships returns every system a component is bound into, ordered
// by name. This is the many-valued direction, and the one the old single
// pointer could not express: a shared device answers with every system it
// serves. read admits the component, and whoever may read it is told the name
// and label of each system it is in (#3869). sysRead, the caller's system:read
// set, decides which of them they may open: outside it the row carries no
// SystemUUID, which the query never selects for it, and nothing else of the
// system is read at all.
func (p *PG) ComponentMemberships(ctx context.Context, componentName string, read, sysRead scope.Set) ([]Member, error) {
	if err := checkScopeWiring(sysRead, "system"); err != nil {
		return nil, err
	}
	c, err := scopedGet(ctx, p, componentConfig, componentName, read)
	if err != nil {
		return nil, err
	}
	f := newReadFilter(systemTable, sysRead, 2)
	return p.listMembers(ctx, f, f.Pred(`s.id`), `true`, `m.upstream_component_id = $1::uuid order by s.name, s.id`, c.ID)
}

// listMembers lists the memberships where admits (binding arg as $1), each end
// open as memberCols reads it. f is the read filter the closable end uses.
func (p *PG) listMembers(ctx context.Context, f readFilter, systemOpen, componentOpen, where, arg string) ([]Member, error) {
	sql := `select ` + memberCols(systemOpen, componentOpen) + memberFrom + ` where ` + where
	if f.With != "" {
		sql = f.With + ` ` + sql
	}
	rows, err := p.pool.Query(ctx, sql, append([]any{arg}, f.Args...)...)
	if err != nil {
		return nil, fmt.Errorf("storage: list members: %w", err)
	}
	defer rows.Close()
	var out []Member
	for rows.Next() {
		m, err := scanMember(rows)
		if err != nil {
			return nil, fmt.Errorf("storage: scan member: %w", err)
		}
		out = append(out, *m)
	}
	return out, rows.Err()
}

// resolveMembershipEnds checks both ends of a binding about to be written, and
// returns both ids, resolved once here rather than left for the caller to
// re-derive from a name (ambiguous the moment two rows share it, #627).
//
// The system resolves in read and must be inside action, the caller's
// system:read and system:update sets: out of read is the non-disclosing
// ErrSystemNotFound, readable but out of action ErrSystemForbidden (#736).
//
// The component resolves the same way on its own tier (#510), in componentRead
// and then componentAction, the caller's component:read and component:update
// sets: out of componentRead is ErrComponentNotFound, readable but out of
// componentAction ErrComponentForbidden. It used to resolve by existence alone,
// which let a user scoped to one system bind a component it could not even
// read, make that system the component's primary, and inject its own system-band
// variables and tags onto it through the cascade. A membership writes onto both
// of its ends, so it costs a write on both. Ambiguity is judged inside
// componentRead, so a refusal's candidates are rows this caller may read and need
// no redaction.
//
// AddMember and assignSlotTx's component only: a write naming a component that is
// already bound here resolves it among the members (resolveMembershipEndsForRemoval).
func (p *PG) resolveMembershipEnds(ctx context.Context, q txQuerier, systemName, componentName string, read, action, componentRead, componentAction scope.Set) (systemID, componentID string, err error) {
	sys, err := resolveScoped(ctx, q, systemConfig, systemName, read, action)
	if err != nil {
		return "", "", err // ErrSystemNotFound out of read scope, ErrSystemForbidden out of action scope
	}
	c, err := resolvePlacementWriteRef(ctx, q, componentConfig, componentName, componentRead, componentAction)
	if err != nil {
		return "", "", err // ErrComponentNotFound out of componentRead, ErrComponentForbidden out of componentAction
	}
	return sys.ID, c.ID, nil
}

// resolveMembershipEndsForRemoval resolves the same pair for a write naming a
// component that is already bound into this system (RemoveMember,
// SetPrimaryMember): the system in read then action, as resolveMembershipEnds
// resolves it, and the component among this system's members through
// resolveRelatedComponent, so a member the caller cannot read answers exactly
// as a name matching nothing does (#3040).
func (p *PG) resolveMembershipEndsForRemoval(ctx context.Context, q txQuerier, systemName, componentName string, read, action, componentRead, componentAction scope.Set) (systemID, componentID string, err error) {
	sys, err := resolveScoped(ctx, q, systemConfig, systemName, read, action)
	if err != nil {
		return "", "", err
	}
	c, err := resolveRelatedComponent(ctx, q, componentName, componentRead, componentAction, ErrMemberNotFound, func(id string) (bool, error) {
		var ok bool
		err := q.QueryRow(ctx, `select exists(
			select 1 from membership_relationship
			where downstream_system_id = $1::uuid and upstream_component_id = $2::uuid)`,
			sys.ID, id).Scan(&ok)
		return ok, err
	})
	if err != nil {
		return "", "", err
	}
	return sys.ID, c.ID, nil
}

// resolveRelatedComponent resolves the component a write names through a
// relation it already holds to a system the caller writes: a member being
// unbound or re-defaulted (RemoveMember, SetPrimaryMember), an occupant being
// unassigned (UnassignSlot). related reports whether a component holds the
// relation; notRelated is the relation's own not-found.
//
// Scope decides first (ruling 2 of #627, and #3040): the reference narrows to
// the components inside componentRead, the caller's component:read set, before
// the relation or ambiguity is judged, so a component the caller cannot read
// is never a candidate, whatever relation it holds. Of the readable matches:
//
//   - one holding the relation: it, once inside componentAction, the caller's
//     component:update set (#510), else ErrComponentForbidden, a truthful 403
//     because the caller may read the component;
//   - none holding it, but one the caller may read: notRelated, a real row the
//     caller can open that is just not related here;
//   - none the caller may read: ErrComponentNotFound, the answer a name matching
//     nothing gets, so the route never tells a member or an occupant the caller
//     cannot read from a component that does not exist. The relation's own read
//     (a system's members, a slot's occupants) names only what the caller's
//     component:read admits (#3032), so it is a row the caller was never shown.
//
// Ambiguity is judged among the readable related rows only (two same-named
// members, both readable), so the refusal names each candidate by its dotted
// address, as a bind's does (#697): every one is a row the caller may read.
func resolveRelatedComponent(ctx context.Context, q querier, ref string, componentRead, componentAction scope.Set, notRelated error, related func(id string) (bool, error)) (*Component, error) {
	if err := checkScopeWiring(componentRead, "component"); err != nil {
		return nil, err
	}
	all, err := loadByRef(ctx, q, componentConfig, ref)
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(all))
	for i, c := range all {
		ids[i] = c.ID
	}
	readable, err := inScopeIDs(ctx, q, componentTable, ids, componentRead)
	if err != nil {
		return nil, err
	}
	var seen, within []*Component
	for _, c := range all {
		if !readable[c.ID] {
			continue
		}
		seen = append(seen, c)
		ok, err := related(c.ID)
		if err != nil {
			return nil, err
		}
		if ok {
			within = append(within, c)
		}
	}
	c, err := resolveMatches(componentConfig, ref, within)
	switch {
	case errors.Is(err, ErrComponentNotFound) && len(seen) > 0:
		return nil, notRelated
	case err != nil:
		return nil, withAddresses(ctx, q, componentTable, err)
	}
	if err := requireComponentAction(ctx, q, c.ID, componentAction); err != nil {
		return nil, err
	}
	return c, nil
}

// requireComponentAction refuses a write through an already-related component
// (a member being unbound or re-defaulted, an occupant being unassigned) that
// sits outside the caller's component action set (#510). It is the action half
// of the read-then-action split alone: resolveRelatedComponent made the read
// half, so a component this refuses is one the caller may read.
func requireComponentAction(ctx context.Context, q querier, componentID string, componentAction scope.Set) error {
	ok, err := inScopeTree(ctx, q, componentConfig.table, componentID, componentAction)
	if err != nil {
		return err
	}
	if !ok {
		return ErrComponentForbidden
	}
	return nil
}
