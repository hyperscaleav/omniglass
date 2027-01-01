package storage

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/relationship"
)

// A service in a system's slot (#3756). A meeting platform does not sit in the
// systems it serves, so it never joins one: it fills a slot through the manages
// relationship that ties its record to the system, its link. A link fills the
// one open slot of its system that asks for this kind of service. That happens
// when the link is made (by hand, by an approval or by the seed), when a slot
// comes to ask for the service, and when a system takes a standard that does.
// The fill goes when its link ends.

// ServiceNotLinked refuses to put a service in a slot of a system none of its
// records is linked to.
type ServiceNotLinked struct{ Service, Slot string }

func (e *ServiceNotLinked) Error() string { return "storage: " + e.Refusal() }

// Refusal is what a person is told, by the names the console shows.
func (e *ServiceNotLinked) Refusal() string {
	return fmt.Sprintf("%s can't fill %s: it has no record linked to this system. Link one first", e.Service, e.Slot)
}

// serviceFillsLock is the lock every write that puts a service in a slot
// shares, and a write that changes what a slot asks for takes alone (Locking).
// A slot of a standard is one row for every system built to it, so such a write
// fills many systems at once: this one lock keeps every other fill out of its
// way, where a lock for each system would fill Postgres' lock table.
const serviceFillsLock = "slot_fill/services"

func shareServiceFills(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, `select pg_advisory_xact_lock_shared(hashtextextended($1, 0))`, serviceFillsLock); err != nil {
		return fmt.Errorf("storage: share the lock on services in slots: %w", err)
	}
	return nil
}

// serviceSystem is a service and a system it is linked to, or would be.
type serviceSystem struct{ service, system string }

// openSlot is a slot of a system a service fits: what to call it, and what is
// free in it.
type openSlot struct {
	id, name, label string
	capacity        *int
	// taken is the positions filled now, and inherited whether the slot is the
	// system's standard's.
	taken     []int32
	inherited bool
}

// next is the lowest free position, and whether the slot has one.
func (s *openSlot) next() (int, bool) {
	if s.capacity != nil && len(s.taken) >= *s.capacity {
		return 0, false
	}
	n := 1
	for slices.Contains(s.taken, int32(n)) {
		n++
	}
	return n, true
}

// slotFor is, for each service and system, the one open slot of the system the
// service fits, absent when none does or several do. A slot fits when it takes
// the service's component type, or one above it, or pins its product. One that
// takes anything never fits: it does not ask for a service. A service that fills
// a slot of the system already fits no other, and a component whose product is no
// service fits none. One statement, however many pairs, which reads the slots of
// those systems and none of the fleet's others.
func slotFor(ctx context.Context, q querier, pairs []serviceSystem) (map[serviceSystem]*openSlot, error) {
	out := map[serviceSystem]*openSlot{}
	if len(pairs) == 0 {
		return out, nil
	}
	services, systems := make([]string, len(pairs)), make([]string, len(pairs))
	for i, p := range pairs {
		services[i], systems[i] = p.service, p.system
	}
	rows, err := q.Query(ctx, `with recursive ask as (
			select distinct service, system from unnest($1::uuid[], $2::uuid[]) as t(service, system)
		), kind as materialized (
			select c.id as service, p.id as product, p.component_type_id as type_id
			from component c join product p on p.id = c.product_id and p.kind = '`+string(ProductService)+`'
			where c.id in (select service from ask)
		), up as (
			select product, type_id from kind
			union
			select u.product, t.parent_id from up u join component_type t on t.id = u.type_id where t.parent_id is not null
		), here as materialized (
			select s.id as system, r.id as slot from system s join system_slot r on r.owner_kind = 'standard' and r.standard_id = s.standard_id
			where s.id in (select system from ask) and r.holds = '`+SlotHoldsComponents+`'
			union all
			select r.system_id, r.id from system_slot r
			where r.owner_kind = 'system' and r.system_id in (select system from ask) and r.holds = '`+SlotHoldsComponents+`'
		), asks_for as materialized (
			select k.service, r.id, r.name, coalesce(r.label, r.name) as label, r.capacity, r.owner_kind
			from kind k cross join (select distinct slot from here) h join system_slot r on r.id = h.slot
			where (exists (select 1 from system_slot_type a where a.slot_id = r.id) or exists (select 1 from system_slot_product a where a.slot_id = r.id))
			  and (not exists (select 1 from system_slot_type a where a.slot_id = r.id)
				or exists (select 1 from system_slot_type a join up on up.type_id = a.component_type_id and up.product = k.product where a.slot_id = r.id))
			  and (not exists (select 1 from system_slot_product a where a.slot_id = r.id)
				or exists (select 1 from system_slot_product a where a.slot_id = r.id and a.product_id = k.product))
		), fits as (
			select a.service, a.system, r.id, r.name, r.label, r.capacity, r.owner_kind = 'standard' as inherited, f.taken,
				count(*) over (partition by a.service, a.system) as n
			from ask a join here on here.system = a.system
			join asks_for r on r.service = a.service and r.id = here.slot
			cross join lateral (select coalesce(array_agg(f.position), '{}') as taken from slot_fill f where f.system_id = a.system and f.slot_id = r.id) f
			where (r.capacity is null or cardinality(f.taken) < r.capacity)
			  and not exists (select 1 from `+fillRows+` h where h.system_id = a.system and h.component_id = a.service)
		)
		select service::text, system::text, id::text, name, label, capacity, taken, inherited from fits where n = 1`, services, systems)
	if err != nil {
		return nil, fmt.Errorf("storage: read the slots %d services fit: %w", len(pairs), err)
	}
	defer rows.Close()
	for rows.Next() {
		var p serviceSystem
		var s openSlot
		if err := rows.Scan(&p.service, &p.system, &s.id, &s.name, &s.label, &s.capacity, &s.taken, &s.inherited); err != nil {
			return nil, fmt.Errorf("storage: read the slots %d services fit: %w", len(pairs), err)
		}
		out[p] = &s
	}
	return out, rows.Err()
}

// holdSlotFor takes what filling a slot needs before a link is made (Locking,
// step 2): the lock every fill of a service shares, the system's staffing, and the position of the
// slot the service fits there. It returns that slot, nil for none. The slot and
// what is free in it then stay as they are until the transaction ends.
func holdSlotFor(ctx context.Context, tx pgx.Tx, p serviceSystem) (*openSlot, error) {
	if err := shareServiceFills(ctx, tx); err != nil {
		return nil, err
	}
	if err := lockSystemForStaffing(ctx, tx, p.system); err != nil {
		return nil, err
	}
	fits, err := slotFor(ctx, tx, []serviceSystem{p})
	if err != nil || fits[p] == nil {
		return nil, err
	}
	if err := lockAdvisory(ctx, tx, slotPositionLockKey(p.system, fits[p].id)); err != nil {
		return nil, err
	}
	// Read again under the lock: another component may have filled the slot while
	// this waited. One that is another slot now is not held.
	again, err := slotFor(ctx, tx, []serviceSystem{p})
	if err != nil {
		return nil, err
	}
	if s := again[p]; s != nil && s.id != fits[p].id {
		return nil, errFillSlotBusy
	}
	return again[p], nil
}

// linkFill is a fill to make: the link it hangs on, both its ends, and the slot
// and position it takes.
type linkFill struct {
	link, service, serviceName, system, systemName string
	slot                                           *openSlot
	position                                       int
}

// insertLinkFills writes the fills, one audit row for each when audited, and
// marks their systems due: a rule reads who is in a slot. No health is computed,
// since a system's health is what its alarms say, and those are the rules'. A few
// statements, however many fills.
func (p *PG) insertLinkFills(ctx context.Context, tx pgx.Tx, actorID string, audited bool, fills []linkFill) error {
	if len(fills) == 0 {
		return nil
	}
	systems, slots, links, positions := make([]string, len(fills)), make([]string, len(fills)), make([]string, len(fills)), make([]int32, len(fills))
	befores, afters := make([]any, len(fills)), make([]any, len(fills))
	for i, f := range fills {
		systems[i], slots[i], links[i], positions[i] = f.system, f.slot.id, f.link, int32(f.position)
		befores[i] = map[string]any{"system": f.systemName, "slot": f.slot.name, "component": f.serviceName, "assigned": false}
		afters[i] = map[string]any{"system": f.systemName, "slot": f.slot.name, "component": f.serviceName, "assigned": true, "position": f.position}
	}
	if _, err := tx.Exec(ctx, `insert into slot_fill (system_id, slot_id, manages_relationship_id, position)
		select * from unnest($1::uuid[], $2::uuid[], $3::uuid[], $4::int[])`, systems, slots, links, positions); err != nil {
		return mapSlotWriteErr(err)
	}
	if audited {
		if err := writeAuditMany(ctx, tx, actorID, "update", "slot_fill", slots, befores, afters); err != nil {
			return err
		}
	}
	slices.Sort(systems)
	systems = slices.Compact(systems)
	for _, id := range systems {
		p.noteChange(tx, "system", id)
	}
	return p.rerunRules(ctx, tx, dataChange{kind: changedMembers, systems: systems})
}

// fillByLink puts a service in the slot its new link fills, held by holdSlotFor.
func (p *PG) fillByLink(ctx context.Context, tx pgx.Tx, actorID string, link *Relationship, slot *openSlot) error {
	if slot == nil {
		return nil
	}
	n, ok := slot.next()
	if !ok {
		return errFillSlotBusy
	}
	return p.insertLinkFills(ctx, tx, actorID, relationship.Audited(link.By), []linkFill{{link: link.ID, service: link.UpstreamID, serviceName: link.UpstreamName,
		system: link.DownstreamID, systemName: link.DownstreamName, slot: slot, position: n}})
}

// fillFromLinks fills, by the links they already have, the slots these systems
// now ask a service for: of each link the one slot it fits, when wanted admits
// it. The oldest link goes first where a slot has room for fewer than fit. The
// caller holds every other fill of these systems off: serviceFillsLock alone, or
// the systems' staffing alone.
func (p *PG) fillFromLinks(ctx context.Context, tx pgx.Tx, actorID string, systems []string, wanted func(*openSlot) bool) error {
	if len(systems) == 0 {
		return nil
	}
	// The links are held as they stand (Locking, step 7): one that is ending is
	// waited for and left out.
	rows, err := tx.Query(ctx, `with l as materialized (
			select r.id, r.upstream_component_id, r.downstream_system_id, r.created_at from manages_relationship r
			where r.downstream_system_id = any($1::uuid[]) and r.ended_at is null
			  and exists (select 1 from component c join product pr on pr.id = c.product_id where c.id = r.upstream_component_id and pr.kind = '`+string(ProductService)+`')
			order by r.id for key share of r)
		select l.id::text, c.id::text, c.name, s.id::text, s.name, l.created_at
		from l join component c on c.id = l.upstream_component_id join system s on s.id = l.downstream_system_id
		order by l.created_at, l.id`, systems)
	if err != nil {
		return fmt.Errorf("storage: read the services of %d systems: %w", len(systems), err)
	}
	var fills []linkFill
	var pairs []serviceSystem
	var f linkFill
	var since time.Time
	seen := map[serviceSystem]bool{}
	if _, err := pgx.ForEachRow(rows, []any{&f.link, &f.service, &f.serviceName, &f.system, &f.systemName, &since}, func() error {
		pair := serviceSystem{f.service, f.system}
		if !seen[pair] {
			seen[pair] = true
			fills, pairs = append(fills, f), append(pairs, pair)
		}
		return nil
	}); err != nil {
		return fmt.Errorf("storage: read the services of %d systems: %w", len(systems), err)
	}
	fits, err := slotFor(ctx, tx, pairs)
	if err != nil {
		return err
	}
	// Two services that fit one slot of a system fill the same one here.
	type place struct{ system, slot string }
	shared := map[place]*openSlot{}
	out := fills[:0]
	for i, f := range fills {
		s := fits[pairs[i]]
		if s == nil || !wanted(s) {
			continue
		}
		at := place{f.system, s.id}
		if shared[at] == nil {
			shared[at] = s
		}
		f.slot = shared[at]
		var ok bool
		if f.position, ok = f.slot.next(); !ok {
			continue
		}
		f.slot.taken = append(f.slot.taken, int32(f.position))
		out = append(out, f)
	}
	return p.insertLinkFills(ctx, tx, actorID, true, out)
}

// endLinkFill takes a service out of the slot its link fills, as the link ends:
// audited, and what a rule held on the service there ends as replaced, as for any
// member taken out. A link that fills none costs one statement.
func (p *PG) endLinkFill(ctx context.Context, tx pgx.Tx, actorID string, link *Relationship) error {
	if link.Type != relationship.TypeManages || link.DownstreamKind != relationship.KindSystem {
		return nil
	}
	// Another live link of the service to the system keeps it in the slot. The
	// system is due: whether the service lists it is read over the links that are left.
	next, err := linkOf(ctx, tx, serviceSystem{link.UpstreamID, link.DownstreamID})
	if err != nil {
		return err
	}
	if next != "" {
		if err := moveLinkFill(ctx, tx, link.ID, next); err != nil {
			return err
		}
		return p.rerunRules(ctx, tx, dataChange{kind: changedMembers, systems: []string{link.DownstreamID}})
	}
	var fillID, slot string
	var position int
	err = tx.QueryRow(ctx, `delete from slot_fill f using system_slot r where f.manages_relationship_id = $1::uuid and r.id = f.slot_id
		returning f.id::text, r.name, f.position`, link.ID).Scan(&fillID, &slot, &position)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("storage: end the fill of a relationship: %w", err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "delete", "slot_fill", fillID,
		map[string]any{"system": link.DownstreamName, "slot": slot, "component": link.UpstreamName, "assigned": true, "position": position}, nil); err != nil {
		return err
	}
	return p.serviceLeft(ctx, tx, actorID, link.UpstreamID, ownerRef{ID: link.DownstreamID, Name: link.DownstreamName})
}

// serviceLeft follows a service taken out of a slot of a system: what a rule
// held on it there ends as replaced, and the system is due.
func (p *PG) serviceLeft(ctx context.Context, tx pgx.Tx, actorID, service string, system ownerRef) error {
	hctx, deferred := deferHealth(ctx)
	if err := p.clearReplacedTx(hctx, tx, actorID, system.ID, service); err != nil {
		return err
	}
	if err := p.rerunRules(ctx, tx, dataChange{kind: changedMembers, systems: []string{system.ID}}); err != nil {
		return err
	}
	deferred.systems.add(system)
	return deferred.flush(ctx, p, tx)
}

// moveLinkFill puts the fill of a link that ended onto the one that replaces it:
// the service gave the same system a new ID, so it stays in its slot.
func moveLinkFill(ctx context.Context, tx pgx.Tx, from, to string) error {
	if _, err := tx.Exec(ctx, `update slot_fill set manages_relationship_id = $2::uuid where manages_relationship_id = $1::uuid`, from, to); err != nil {
		return fmt.Errorf("storage: move a relationship's fill: %w", err)
	}
	return nil
}

// linkOf is the live link a service fills a system's slot through: the oldest,
// or empty for none.
func linkOf(ctx context.Context, q querier, p serviceSystem) (string, error) {
	var id string
	err := q.QueryRow(ctx, `select id::text from manages_relationship where upstream_component_id = $1::uuid and downstream_system_id = $2::uuid and ended_at is null
		order by created_at, id limit 1`, p.service, p.system).Scan(&id)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("storage: read a service's relationship to a system: %w", err)
	}
	return id, nil
}

// systemsLeftEmpty counts the systems a service's delete leaves with a slot
// nothing else fills.
func systemsLeftEmpty(ctx context.Context, q querier, service string) (int, error) {
	var n int
	if err := q.QueryRow(ctx, `select count(distinct f.system_id) from manages_relationship r join slot_fill f on f.manages_relationship_id = r.id
		where r.upstream_component_id = $1::uuid
		  and not exists (select 1 from slot_fill o where o.system_id = f.system_id and o.slot_id = f.slot_id and o.id <> f.id)`, service).Scan(&n); err != nil {
		return 0, fmt.Errorf("storage: count the slots %s leaves empty: %w", service, err)
	}
	return n, nil
}
