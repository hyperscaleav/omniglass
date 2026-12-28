package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hyperscaleav/omniglass/internal/scope"
)

// A service schedule is assigned to the platform, a location or a system, on
// the cascade's exclusive owner arc, and everything beneath inherits it: the
// closest assignment wins (#4172). The answer is worked out on every read from
// the assignments; nothing is stored on the location or system.
//
// For a system the order is: the system itself, the systems it sits inside
// (nearest first), the location it is placed at and that location's parents
// (nearest first), then the platform. A system inside another with no location
// of its own is placed where its outer system is. A system placed nowhere
// reaches no location and falls to the platform. A component has no assignment
// of its own: it follows its primary system, else the location it is placed
// at.
//
// The platform always has one assignment (the boot seed writes it), so the
// platform tier is replaced and never removed. If a database somehow has none,
// the answer is still the built-in "always".

var (
	// ErrServiceScheduleAssignmentNotFound is a removal of an assignment the
	// owner does not have.
	ErrServiceScheduleAssignmentNotFound = errors.New("storage: service schedule assignment not found")
	// ErrServiceScheduleAssignmentForbidden is a write at the platform tier
	// without platform:update.
	ErrServiceScheduleAssignmentForbidden = errors.New("storage: action not permitted on this service schedule assignment")
)

// ServiceScheduleRef names a catalog entry beside the row that uses it.
type ServiceScheduleRef struct {
	ID    string
	Name  string
	Label string
}

// ServiceScheduleAssignment is the stored assignment: one per owner.
type ServiceScheduleAssignment struct {
	ID              string
	OwnerKind       string
	OwnerID         *string
	OwnerName       string
	ServiceSchedule ServiceScheduleRef
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// ServiceScheduleCandidate is one assignment that reaches a location or system: the winner
// or a shadowed one. Band orders the tiers as the cascade does (0 platform, 1
// location, 2 system) and Depth is the distance up that tier's tree.
type ServiceScheduleCandidate struct {
	AssignmentID    string
	OwnerKind       string
	OwnerID         *string
	OwnerName       string
	OwnerLabel      string
	Band            int
	Depth           int
	ServiceSchedule ServiceScheduleRef
	Winner          bool
}

// ResolvedServiceSchedule is the schedule that applies to a location or system and where it
// came from, with every assignment that reaches the location or system, the winner first.
type ResolvedServiceSchedule struct {
	// Schedule is the winning entry in full.
	Schedule   ServiceSchedule
	Candidates []ServiceScheduleCandidate
}

// Source is the winning candidate: the assignment the answer came from.
func (r *ResolvedServiceSchedule) Source() ServiceScheduleCandidate {
	if len(r.Candidates) == 0 {
		return ServiceScheduleCandidate{OwnerKind: "platform"}
	}
	return r.Candidates[0]
}

func auditServiceScheduleAssignment(a *ServiceScheduleAssignment) map[string]any {
	return map[string]any{
		"owner_kind":          a.OwnerKind,
		"owner_id":            a.OwnerID,
		"owner_name":          a.OwnerName,
		"service_schedule":    a.ServiceSchedule.Name,
		"service_schedule_id": a.ServiceSchedule.ID,
	}
}

const serviceScheduleAssignmentCols = `a.id, a.owner_kind, coalesce(a.location_id, a.system_id)::text,
	coalesce(l.name, s.name, ''), sc.id, sc.name, coalesce(sc.label, ''), a.created_at, a.updated_at`

const serviceScheduleAssignmentFrom = `from service_schedule_assignment a
	join service_schedule sc on sc.id = a.service_schedule_id
	left join location l on l.id = a.location_id
	left join system s on s.id = a.system_id`

func scanServiceScheduleAssignment(row pgx.Row) (*ServiceScheduleAssignment, error) {
	var a ServiceScheduleAssignment
	if err := row.Scan(&a.ID, &a.OwnerKind, &a.OwnerID, &a.OwnerName,
		&a.ServiceSchedule.ID, &a.ServiceSchedule.Name, &a.ServiceSchedule.Label, &a.CreatedAt, &a.UpdatedAt); err != nil {
		return nil, err
	}
	return &a, nil
}

// serviceScheduleOwnerID resolves the owner an assignment names, with the
// read-then-action split the owner's own tier gives every write: out of read
// scope is the tier's not-found, readable but outside the write scope its
// forbidden. The platform names no row and needs platform:update (canPlatform).
// Returns the owner's id, nil for the platform.
func (p *PG) serviceScheduleOwnerID(ctx context.Context, q querier, kind, owner string, read, action scope.Set, canPlatform bool) (*string, error) {
	switch kind {
	case "platform":
		if !canPlatform {
			return nil, ErrServiceScheduleAssignmentForbidden
		}
		return nil, nil
	case "location", "system":
		id, err := p.resolveTargetID(ctx, q, kind, owner, read, action)
		if err != nil {
			return nil, err
		}
		return &id, nil
	}
	return nil, ErrUnknownOwnerKind
}

// serviceScheduleArc is the arc columns for an owner: the location and system
// ids, one of them set for its kind.
func serviceScheduleArc(kind string, id *string) (loc, sys *string) {
	switch kind {
	case "location":
		return id, nil
	case "system":
		return nil, id
	}
	return nil, nil
}

func serviceScheduleAssignmentAt(ctx context.Context, q querier, kind string, ownerID *string, lock bool) (*ServiceScheduleAssignment, error) {
	loc, sys := serviceScheduleArc(kind, ownerID)
	sql := `select ` + serviceScheduleAssignmentCols + ` ` + serviceScheduleAssignmentFrom + `
		where a.owner_kind = $1 and a.location_id is not distinct from $2::uuid and a.system_id is not distinct from $3::uuid`
	if lock {
		sql += ` for update of a`
	}
	a, err := scanServiceScheduleAssignment(q.QueryRow(ctx, sql, kind, loc, sys))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrServiceScheduleAssignmentNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("storage: read service schedule assignment: %w", err)
	}
	return a, nil
}

// SetServiceScheduleAssignment assigns a schedule (by name or uuid) to the
// platform (owner empty), a location or a system (owner by name or uuid). One
// assignment per owner, so it creates the assignment or changes the one there,
// and the audit row says which. The owner resolves with the read-then-action
// split of its own tier, and the platform needs canPlatform (platform:update).
// A schedule that is not in the catalog is ErrServiceScheduleNotFound.
func (p *PG) SetServiceScheduleAssignment(ctx context.Context, actorID, kind, owner, schedule string, read, action scope.Set, canPlatform bool) (*ServiceScheduleAssignment, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin set service schedule assignment: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	ownerID, err := p.serviceScheduleOwnerID(ctx, tx, kind, owner, read, action, canPlatform)
	if err != nil {
		return nil, err
	}
	var scheduleID string
	if err := tx.QueryRow(ctx, `select id::text from service_schedule where `+catalogRefCol(schedule)+` = $1 for share`, schedule).Scan(&scheduleID); errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrServiceScheduleNotFound
	} else if err != nil {
		return nil, fmt.Errorf("storage: read service schedule %q: %w", schedule, err)
	}
	before, err := serviceScheduleAssignmentAt(ctx, tx, kind, ownerID, true)
	if err != nil && !errors.Is(err, ErrServiceScheduleAssignmentNotFound) {
		return nil, err
	}
	loc, sys := serviceScheduleArc(kind, ownerID)
	var id string
	var inserted bool
	switch kind {
	case "platform":
		err = tx.QueryRow(ctx, `
			insert into service_schedule_assignment (owner_kind, service_schedule_id) values ('platform', $1)
			on conflict (owner_kind) where owner_kind = 'platform' do update set service_schedule_id = excluded.service_schedule_id, updated_at = now()
			returning id::text, xmax = 0`, scheduleID).Scan(&id, &inserted)
	case "location":
		err = tx.QueryRow(ctx, `
			insert into service_schedule_assignment (owner_kind, location_id, service_schedule_id) values ('location', $1, $2)
			on conflict (location_id) where location_id is not null do update set service_schedule_id = excluded.service_schedule_id, updated_at = now()
			returning id::text, xmax = 0`, loc, scheduleID).Scan(&id, &inserted)
	default:
		err = tx.QueryRow(ctx, `
			insert into service_schedule_assignment (owner_kind, system_id, service_schedule_id) values ('system', $1, $2)
			on conflict (system_id) where system_id is not null do update set service_schedule_id = excluded.service_schedule_id, updated_at = now()
			returning id::text, xmax = 0`, sys, scheduleID).Scan(&id, &inserted)
	}
	if err != nil {
		if pgErr := (*pgconn.PgError)(nil); errors.As(err, &pgErr) && pgErr.Code == "23503" && pgErr.ConstraintName == "service_schedule_assignment_service_schedule_id_fkey" {
			return nil, ErrServiceScheduleNotFound
		}
		return nil, fmt.Errorf("storage: set service schedule assignment: %w", err)
	}
	after, err := scanServiceScheduleAssignment(tx.QueryRow(ctx, `select `+serviceScheduleAssignmentCols+` `+serviceScheduleAssignmentFrom+` where a.id = $1`, id))
	if err != nil {
		return nil, fmt.Errorf("storage: read service schedule assignment: %w", err)
	}
	verb := "update"
	var old any
	if inserted {
		verb = "create"
	} else if before != nil {
		old = auditServiceScheduleAssignment(before)
	}
	if err := writeAuditRes(ctx, tx, actorID, verb, "service_schedule_assignment", after.ID, old, auditServiceScheduleAssignment(after)); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit set service schedule assignment: %w", err)
	}
	return after, nil
}

// DeleteServiceScheduleAssignment removes a location's or a system's
// assignment, so the location or system uses what resolves above. The scope split is
// SetServiceScheduleAssignment's. An owner with no assignment is
// ErrServiceScheduleAssignmentNotFound. The platform's cannot be removed.
func (p *PG) DeleteServiceScheduleAssignment(ctx context.Context, actorID, kind, owner string, read, action scope.Set) error {
	if kind != "location" && kind != "system" {
		return ErrUnknownOwnerKind
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin delete service schedule assignment: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	ownerID, err := p.serviceScheduleOwnerID(ctx, tx, kind, owner, read, action, false)
	if err != nil {
		return err
	}
	before, err := serviceScheduleAssignmentAt(ctx, tx, kind, ownerID, true)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `delete from service_schedule_assignment where id = $1`, before.ID); err != nil {
		return fmt.Errorf("storage: delete service schedule assignment: %w", err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "delete", "service_schedule_assignment", before.ID, auditServiceScheduleAssignment(before), nil); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// EnsurePlatformServiceSchedule gives the platform its starting assignment when
// it has none: the boot seed's step, which never replaces an operator's choice.
func (p *PG) EnsurePlatformServiceSchedule(ctx context.Context, schedule string) error {
	_, err := p.pool.Exec(ctx, `insert into service_schedule_assignment (owner_kind, service_schedule_id)
		select 'platform', id from service_schedule where name = $1
		on conflict (owner_kind) where owner_kind = 'platform' do nothing`, schedule)
	if err != nil {
		return fmt.Errorf("storage: assign the platform service schedule %q: %w", schedule, err)
	}
	return nil
}

// GetPlatformServiceSchedule reads the platform's assignment.
func (p *PG) GetPlatformServiceSchedule(ctx context.Context) (*ServiceScheduleAssignment, error) {
	return serviceScheduleAssignmentAt(ctx, p.pool, "platform", nil, false)
}

// resolveServiceScheduleSQL walks the trees up from a location or system and lists every
// assignment that reaches it, highest band then nearest first, so the first row
// is the winner. $1 is a location, $2 a system, $3 a component; one is set.
// A component follows its PRIMARY membership (the rule the variable cascade
// uses, single-valued so the ordering needs no tiebreak) and takes its location
// from that system. Its own location counts only when it has no primary system.
// A system with no location
// of its own is placed where the nearest system around it is. variableCascadeCTE
// is not reused: it cannot start from a location and gives a system inside
// another no location at all, and a service schedule must reach it.
const resolveServiceScheduleSQL = `
with recursive
target as (
    select id, location_id from component where id = $3::uuid
),
seed_sys as (
    select m.downstream_system_id as id
    from membership_relationship m join target t on t.id = m.upstream_component_id
    where m.is_primary
    union all
    select id from system where id = $2::uuid
),
sys_chain(id, depth) as (
    select id, 0 from seed_sys
    union all
    select s.parent_id, sc.depth + 1
    from system s join sys_chain sc on s.id = sc.id
    where s.parent_id is not null
) cycle id set sys_cyc using sys_path,
placed(id, nearness) as (
    select id, 0 from location where id = $1::uuid
    union all
    select location_id, 0 from target
    where location_id is not null
      and not exists (select 1 from membership_relationship m where m.upstream_component_id = target.id and m.is_primary)
    union all
    select s.location_id, 1 + sc.depth from sys_chain sc join system s on s.id = sc.id where s.location_id is not null
),
seed_loc as (
    select id from placed order by nearness limit 1
),
loc_chain(id, depth) as (
    select id, 0 from seed_loc
    union all
    select l.parent_id, lc.depth + 1
    from location l join loc_chain lc on l.id = lc.id
    where l.parent_id is not null
) cycle id set loc_cyc using loc_path,
owners(owner_kind, owner_id, band, depth) as (
                select 'platform', null::uuid, 0, 0
    union all   select 'location', id,         1, depth from loc_chain
    union all   select 'system',   id,         2, depth from sys_chain
)
select a.id::text, o.owner_kind, o.owner_id::text, coalesce(l.name, s.name, ''),
       coalesce(nullif(btrim(l.label), ''), nullif(btrim(s.label), ''), l.name, s.name, ''), o.band, o.depth,
       sc.id::text, sc.name, coalesce(sc.label, '')
from service_schedule_assignment a
join owners o on o.owner_kind = a.owner_kind
 and o.owner_id is not distinct from coalesce(a.location_id, a.system_id)
join service_schedule sc on sc.id = a.service_schedule_id
left join location l on o.owner_kind = 'location' and l.id = o.owner_id
left join system   s on o.owner_kind = 'system'   and s.id = o.owner_id
order by o.band desc, o.depth asc`

// ResolveServiceSchedule is the schedule that applies to a location, a system
// or a component, and every assignment that reaches it, the winner first. The
// location must be within the read scope; one outside is the tier's
// non-disclosing not-found.
func (p *PG) ResolveServiceSchedule(ctx context.Context, kind, id string, read scope.Set) (*ResolvedServiceSchedule, error) {
	var tbl scopeTable
	var notFound error
	args := [3]any{nil, nil, nil}
	switch kind {
	case "location":
		tbl, notFound, args[0] = locationTable, ErrLocationNotFound, id
	case "system":
		tbl, notFound, args[1] = systemTable, ErrSystemNotFound, id
	case "component":
		tbl, notFound, args[2] = componentTable, ErrComponentNotFound, id
	default:
		return nil, ErrUnknownOwnerKind
	}
	in, err := inScopeTree(ctx, p.pool, tbl, id, read)
	if err != nil {
		return nil, err
	}
	if !in {
		return nil, notFound
	}
	rows, err := p.pool.Query(ctx, resolveServiceScheduleSQL, args[0], args[1], args[2])
	if err != nil {
		return nil, fmt.Errorf("storage: resolve service schedule: %w", err)
	}
	out := &ResolvedServiceSchedule{}
	for rows.Next() {
		var c ServiceScheduleCandidate
		if err := rows.Scan(&c.AssignmentID, &c.OwnerKind, &c.OwnerID, &c.OwnerName, &c.OwnerLabel, &c.Band, &c.Depth,
			&c.ServiceSchedule.ID, &c.ServiceSchedule.Name, &c.ServiceSchedule.Label); err != nil {
			rows.Close()
			return nil, fmt.Errorf("storage: scan service schedule candidate: %w", err)
		}
		out.Candidates = append(out.Candidates, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	ref := ServiceScheduleAlways
	if len(out.Candidates) > 0 {
		out.Candidates[0].Winner = true
		ref = out.Candidates[0].ServiceSchedule.ID
	}
	sched, err := p.GetServiceSchedule(ctx, ref)
	if err != nil {
		return nil, err
	}
	out.Schedule = *sched
	return out, nil
}
