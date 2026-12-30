package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/variable"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Variable-layer sentinel errors, mapped by the API to status: the non-disclosing
// 404, the readable-but-not-actionable 403, and the request faults (422).
var (
	ErrVariableNotFound      = errors.New("storage: variable not found")
	ErrVariableForbidden     = errors.New("storage: action not permitted on this variable")
	ErrVariableExists        = errors.New("storage: variable name already exists at this scope")
	ErrVariableOwnerNotFound = errors.New("storage: variable owner not found")
	ErrVariableValueInvalid  = errors.New("storage: variable value invalid for its type")
	// ErrVariableRefused is a well-formed write the platform refuses for
	// what it would do: a platform calc-window, or its delete, leaving the
	// default window past what a rule reading it can read (#3172).
	ErrVariableRefused  = errors.New("storage: variable write refused")
	ErrUnknownValueType = errors.New("storage: unknown value_type")
	// ErrPlatformForbidden is a change to a platform variable or secret by a
	// caller without the platform right for it (canPlatform). It comes wrapped
	// with the row's own ErrVariableForbidden or ErrSecretForbidden.
	ErrPlatformForbidden = errors.New("storage: the caller may not change the whole install")
	// ErrPlatformReach is the same change by a caller who has the platform right
	// but holds the variable or secret right over less than everything. It comes
	// wrapped the same way.
	ErrPlatformReach = errors.New("storage: the caller's right on this kind of row does not reach the whole install")
)

// Variable is one cascaded, plaintext value: its name (the cascade key), its
// declared value_type, its owner on the exclusive arc, and its jsonb value. Unlike
// a secret, the value is shown in the clear (no encryption, no masking).
type Variable struct {
	ID        string
	Name      string
	Label     string          // the friendly string an operator reads; empty falls back to Name
	ValueType string          // string | int | float | bool | json
	OwnerKind string          // platform | component | system | location
	OwnerID   *string         // the owning entity id; nil for the platform singleton
	OwnerName string          // the owning entity's name (empty for platform), for display
	Value     json.RawMessage // the jsonb value, typed by ValueType
	CreatedAt time.Time
	UpdatedAt time.Time
}

// VariableSpec is the create input. OwnerName is the owning entity's name
// (resolved to its id), nil for a platform variable. Value is the jsonb value,
// validated against ValueType before any write.
type VariableSpec struct {
	Name      string
	Label     string
	ValueType string
	OwnerKind string
	OwnerName *string
	Value     json.RawMessage
	// OwnerRead is the caller's read scope on the owner's tier
	// (<owner_kind>:read). It grants nothing: it only picks the refusal for an
	// owner outside the create scope, so one the caller cannot read answers as
	// one that does not exist (#3040).
	OwnerRead scope.Set
}

// VariablePatch is the update input: nil fields unchanged. A variable's name,
// type and owner are fixed at creation, so the two things an operator can move
// are its value and its label, and they are separate instructions. A nil Label
// leaves the column alone and an empty one clears it, which is what keeps a
// value edit from silently wiping a label.
type VariablePatch struct {
	Value json.RawMessage
	Label *string
}

// ResolvedVariable is one entry in a component's effective-variables cascade: the
// winning-or-shadowed variable, the owner it comes from, and where that owner sits
// in the chain. Band orders the tiers (0 platform, 1 location, 2 system, 3
// component) and Depth is the distance up that tier's tree; the highest band then
// lowest depth wins. Winner marks the resolved value; the shadowed entries come
// back too so the surface can teach the override.
type ResolvedVariable struct {
	ID        string
	Name      string
	Label     string
	ValueType string
	OwnerKind string
	OwnerID   *string
	OwnerName string
	Band      int
	Depth     int
	Winner    bool
	Value     json.RawMessage
}

const variableCols = `id, name, coalesce(label, ''), value_type, owner_kind, component_id, system_id, location_id, value, created_at, updated_at`

// CreateVariable writes a new variable at its owner scope. The value_type and the
// value are validated (app-level typing), the owner is resolved and scope-checked
// (a platform variable needs an all create scope; a scoped one needs its owner
// within the create scope), and the row plus its audit are written in one
// transaction. The calc-window variable is the default window (#3172): its
// value must be one (checkDefaultWindowValue), and its write re-marks every
// rule reading the default (defaultWindowWritten); UpdateVariable and
// DeleteVariable do the same. A write of a name rule criteria read evaluates
// those rules again under it, or is refused (variableWritten, #3255). Either
// can cross the locks of a tick or a batch acting on the same rules, so every
// variable write is retried whole on a deadlock abort (retryDeadlock).
func (p *PG) CreateVariable(ctx context.Context, actorID string, spec VariableSpec, create scope.Set) (*Variable, error) {
	return retryDeadlock(ctx, func() (*Variable, error) { return p.createVariableOnce(ctx, actorID, spec, create) })
}

// createVariableOnce is one attempt at CreateVariable's transaction.
func (p *PG) createVariableOnce(ctx context.Context, actorID string, spec VariableSpec, create scope.Set) (*Variable, error) {
	if err := ValidateName("variable", spec.Name); err != nil {
		return nil, err
	}
	vt, err := variable.ParseValueType(spec.ValueType)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnknownValueType, err)
	}
	if err := variable.ValidateValue(vt, spec.Value); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrVariableValueInvalid, err)
	}
	if err := checkDefaultWindowValue(spec.Name, spec.ValueType, spec.Value); err != nil {
		return nil, err
	}

	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin create variable: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// The name's lock first, the head of the order rule_variables.go
	// documents.
	if err := lockAdvisory(ctx, tx, variableNameLockKey(spec.Name)); err != nil {
		return nil, err
	}

	ownerID, err := p.resolveVariableOwner(ctx, tx, spec.OwnerKind, spec.OwnerName, create, spec.OwnerRead)
	if err != nil {
		return nil, err
	}

	// The owner's row before the variable's (lockVariableOwner).
	if err := lockVariableOwner(ctx, tx, spec.OwnerKind, ownerID); err != nil {
		return nil, err
	}
	compID, sysID, locID := arcColumns(spec.OwnerKind, ownerID)
	v, err := scanVariableRow(tx.QueryRow(ctx, `
		insert into variable (name, label, value_type, owner_kind, component_id, system_id, location_id, value)
		values ($1, $2, $3, $4, $5, $6, $7, $8)
		returning `+variableCols,
		spec.Name, labelOrNull(spec.Label), spec.ValueType, spec.OwnerKind, compID, sysID, locID, []byte(spec.Value)))
	if err != nil {
		return nil, mapVariableWriteErr(err)
	}
	if err := p.variableWritten(ctx, tx, variableWrite{name: v.Name, valueType: v.ValueType, ownerKind: v.OwnerKind, ownerID: v.OwnerID}); err != nil {
		return nil, err
	}
	if v.Name == rules.DefaultWindowVariable {
		if err := p.defaultWindowWritten(ctx, tx, v.OwnerKind == "platform", false); err != nil {
			return nil, err
		}
	}
	if err := writeAuditRes(ctx, tx, actorID, "create", "variable", v.ID, nil, auditVariable(v)); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit create variable: %w", err)
	}
	v.OwnerName = ownerNameOf(spec.OwnerName)
	return v, nil
}

// ListVariables returns the variables whose owner the read scope reaches, the
// way ListSecrets does (#4228): the scope is part of the query, a root reaches
// the owners of its own tier at and below it, and a platform variable shows
// only to a read of everything. Rows are ordered by the label an operator reads
// with the unlabelled last and the name breaking ties (D4, #613); the cascade
// projection below is ordered by NAME instead, because there the name is the
// cascade key that groups a winner with the candidates it shadows rather than a
// display order.
func (p *PG) ListVariables(ctx context.Context, read scope.Set) ([]Variable, error) {
	sel := `
		select ` + variableColsQualified("v") + `,
		       coalesce(c.name, sy.name, l.name, '') as owner_name
		from variable v
		left join component c on v.component_id = c.id
		left join system    sy on v.system_id   = sy.id
		left join location  l on v.location_id  = l.id`
	// Both arms order the same way.
	const order = ` order by v.label nulls last, v.name`
	var rows pgx.Rows
	var err error
	if read.All {
		rows, err = p.pool.Query(ctx, sel+order)
	} else {
		inclusive, excluded, selfIDs := arcScopeArgs(read)
		rows, err = p.pool.Query(ctx,
			arcScopeCTEs(1, 2)+sel+` where `+arcScopePredicate("v", 3)+order,
			inclusive, excluded, selfIDs)
	}
	if err != nil {
		return nil, fmt.Errorf("storage: list variables: %w", err)
	}
	defer rows.Close()
	var out []Variable
	for rows.Next() {
		v, name, err := scanVariableListRow(rows)
		if err != nil {
			return nil, err
		}
		v.OwnerName = name
		out = append(out, *v)
	}
	return out, rows.Err()
}

// UpdateVariable replaces a variable's value, validated against its fixed
// value_type, and patches its label, audited. Both are optional and independent:
// a nil value leaves the stored one alone (so a relabel is not a value write),
// and a nil label leaves the column alone while an empty one clears it. Name,
// type, and owner are fixed at creation. Requires the
// owner within the action scope; an unknown or out-of-scope id is
// ErrVariableNotFound. canPlatform is the caller's platform:update permission: a
// variable at the platform tier is install-wide, so an all-scoped caller without
// it is ErrVariableForbidden.
func (p *PG) UpdateVariable(ctx context.Context, actorID, ref string, patch VariablePatch, read, action scope.Set, canPlatform bool) (*Variable, error) {
	return retryDeadlock(ctx, func() (*Variable, error) {
		return p.updateVariableOnce(ctx, actorID, ref, patch, read, action, canPlatform)
	})
}

// updateVariableOnce is one attempt at UpdateVariable's transaction.
func (p *PG) updateVariableOnce(ctx context.Context, actorID, ref string, patch VariablePatch, read, action scope.Set, canPlatform bool) (*Variable, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin update variable: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	row, err := p.variableRowForAction(ctx, tx, ref, read, action, canPlatform)
	if err != nil {
		return nil, err
	}
	if patch.Value != nil {
		vt, err := variable.ParseValueType(row.valueType)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrUnknownValueType, err)
		}
		if err := variable.ValidateValue(vt, patch.Value); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrVariableValueInvalid, err)
		}
		if err := checkDefaultWindowValue(row.name, row.valueType, patch.Value); err != nil {
			return nil, err
		}
	}
	// The name's lock before the row's (rule_variables.go); the name is fixed
	// at creation, so the row read unlocked above names it still.
	if err := lockAdvisory(ctx, tx, variableNameLockKey(row.name)); err != nil {
		return nil, err
	}
	// The owner's row before the variable's (lockVariableOwner).
	if err := lockVariableOwner(ctx, tx, row.ownerKind, row.ownerID); err != nil {
		return nil, err
	}
	// The before-image, read under the row lock the update then takes (ADR-1442).
	before, err := scanVariableRow(tx.QueryRow(ctx, `select `+variableCols+` from variable where id = $1 for update`, row.id))
	if err != nil {
		return nil, mapVariableWriteErr(err)
	}
	setLabel, labelVal := labelPatch(patch.Label)
	v, err := scanVariableRow(tx.QueryRow(ctx, `
		update variable set
			value = coalesce($2, value),
			label = case when $4::boolean then $3 else label end,
			updated_at = now()
		where id = $1
		returning `+variableCols, row.id, nullableJSON(patch.Value), labelVal, setLabel))
	if err != nil {
		return nil, mapVariableWriteErr(err)
	}
	if v.OwnerName, err = arcOwnerName(ctx, tx, v.OwnerKind, v.OwnerID); err != nil {
		return nil, err
	}
	if patch.Value != nil {
		if err := p.variableWritten(ctx, tx, variableWrite{name: v.Name, valueType: v.ValueType, ownerKind: v.OwnerKind, ownerID: v.OwnerID}); err != nil {
			return nil, err
		}
	}
	if v.Name == rules.DefaultWindowVariable && patch.Value != nil {
		if err := p.defaultWindowWritten(ctx, tx, v.OwnerKind == "platform", false); err != nil {
			return nil, err
		}
	}
	if err := writeAuditRes(ctx, tx, actorID, "update", "variable", v.ID, auditVariable(before), auditVariable(v)); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit update variable: %w", err)
	}
	return v, nil
}

// DeleteVariable removes a variable by id, audited. The owner must be within the
// action scope (all for a platform variable); an unknown id or one out of read scope
// is the non-disclosing ErrVariableNotFound. canPlatform is the caller's
// platform:delete permission, required to remove a variable at the platform tier.
func (p *PG) DeleteVariable(ctx context.Context, actorID, ref string, read, action scope.Set, canPlatform bool) error {
	_, err := retryDeadlock(ctx, func() (struct{}, error) {
		return struct{}{}, p.deleteVariableOnce(ctx, actorID, ref, read, action, canPlatform)
	})
	return err
}

// deleteVariableOnce is one attempt at DeleteVariable's transaction.
func (p *PG) deleteVariableOnce(ctx context.Context, actorID, ref string, read, action scope.Set, canPlatform bool) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin delete variable: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	row, err := p.variableRowForAction(ctx, tx, ref, read, action, canPlatform)
	if err != nil {
		return err
	}
	// Named so the delete and the audit row visibly key on the same thing, the
	// variable's primary key, rather than on whatever the caller passed in.
	variableID := row.id
	// The name's lock before the row's (rule_variables.go).
	if err := lockAdvisory(ctx, tx, variableNameLockKey(row.name)); err != nil {
		return err
	}
	if err := lockVariableOwner(ctx, tx, row.ownerKind, row.ownerID); err != nil {
		return err
	}
	// `delete ... returning` is the whole subject (label included), read under the
	// delete's own row lock, so the audit row reads the same once the variable is gone.
	before, err := scanVariableRow(tx.QueryRow(ctx, `delete from variable where id = $1 returning `+variableCols, variableID))
	if err != nil {
		return fmt.Errorf("storage: delete variable: %w", err)
	}
	if err := p.variableWritten(ctx, tx, variableWrite{name: before.Name, valueType: before.ValueType, ownerKind: before.OwnerKind,
		ownerID: before.OwnerID, deleted: true}); err != nil {
		return err
	}
	if before.Name == rules.DefaultWindowVariable {
		if err := p.defaultWindowWritten(ctx, tx, before.OwnerKind == "platform", true); err != nil {
			return err
		}
	}
	if err := writeAuditRes(ctx, tx, actorID, "delete", "variable", variableID, auditVariable(before), nil); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit delete variable: %w", err)
	}
	return nil
}

// ResolveVariables returns the effective variables for a component: every variable
// that resolves onto it down the structural cascade (platform -> location tree ->
// system tree -> component tree, deepest and most-specific winning), with the
// shadowed candidates included so the surface can teach the override. The
// component must be within the read scope; an out-of-scope component is the
// non-disclosing ErrComponentNotFound.
func (p *PG) ResolveVariables(ctx context.Context, componentID string, read scope.Set) ([]ResolvedVariable, error) {
	in, err := inScopeTree(ctx, p.pool, componentTable, componentID, read)
	if err != nil {
		return nil, err
	}
	if !in {
		return nil, ErrComponentNotFound
	}
	rows, err := p.pool.Query(ctx, resolveVariablesSQL, componentID, nil)
	if err != nil {
		return nil, fmt.Errorf("storage: resolve variables: %w", err)
	}
	defer rows.Close()
	var out []ResolvedVariable
	for rows.Next() {
		var (
			r         ResolvedVariable
			ownerID   *string
			ownerName string
			rnk       int
			value     []byte
		)
		if err := rows.Scan(&r.ID, &r.Name, &r.Label, &r.ValueType, &r.OwnerKind, &ownerID,
			&r.Band, &r.Depth, &rnk, &ownerName, &value); err != nil {
			return nil, fmt.Errorf("storage: scan resolved variable: %w", err)
		}
		r.OwnerID = ownerID
		r.OwnerName = ownerName
		r.Winner = rnk == 1
		r.Value = append(json.RawMessage(nil), value...)
		out = append(out, r)
	}
	return out, rows.Err()
}

// variableCascadeCTE walks the three owner trees up from an owner, a
// component ($1) or a system ($2), the other null, and tags each owner with
// its cascade band and depth (owners). A component seeds the system tree from
// its PRIMARY membership and the location tree from its own location; a system
// seeds the system tree from itself and the location tree from its location,
// and has no component tree. Both null leaves the platform alone. The CYCLE
// guards protect against a corrupted parent edge. A consumer appends its own
// CTEs and select, joining variable to owners.
const variableCascadeCTE = `
with recursive
target as (
    select id, name, location_id from component where id = $1::uuid
),
-- Seeded from the component's PRIMARY membership, the same rule the tag cascade
-- uses: single-valued, because the rank below has no tiebreaker after depth.
seed_sys as (
    select s.id
    from system s
    join membership_relationship m on m.downstream_system_id = s.id
    join target t on t.id = m.upstream_component_id
    where m.is_primary
    union all
    select id from system where id = $2::uuid
),
seed_loc as (
    select location_id as id from target where location_id is not null
    union all
    select location_id from system where id = $2::uuid and location_id is not null
),
comp_chain(id, depth) as (
    select id, 0 from component where id = $1::uuid
    union all
    select c.parent_id, cc.depth + 1
    from component c join comp_chain cc on c.id = cc.id
    where c.parent_id is not null
) cycle id set comp_cyc using comp_path,
sys_chain(id, depth) as (
    select id, 0 from seed_sys
    union all
    select s.parent_id, sc.depth + 1
    from system s join sys_chain sc on s.id = sc.id
    where s.parent_id is not null
) cycle id set sys_cyc using sys_path,
loc_chain(id, depth) as (
    select id, 0 from seed_loc
    union all
    select l.parent_id, lc.depth + 1
    from location l join loc_chain lc on l.id = lc.id
    where l.parent_id is not null
) cycle id set loc_cyc using loc_path,
owners(owner_kind, owner_id, band, depth) as (
                select 'platform',  null::uuid, 0, 0
    union all   select 'location',  id,         1, depth from loc_chain
    union all   select 'system',    id,         2, depth from sys_chain
    union all   select 'component', id,         3, depth from comp_chain
)`

// resolveVariablesSQL resolves every variable onto a component ($1; $2 null)
// down the cascade (variableCascadeCTE): it joins the variables owned at the
// owners' scopes and ranks per name (highest band, then nearest depth wins).
// It returns the winner and every shadowed candidate, each with its owner's
// label.
const resolveVariablesSQL = variableCascadeCTE + `,
ranked as (
    select v.id, v.name, coalesce(v.label, '') as label, v.value_type, v.owner_kind, o.owner_id, o.band, o.depth, v.value,
           row_number() over (partition by v.name order by o.band desc, o.depth asc) as rnk
    from variable v
    join owners o
      on o.owner_kind = v.owner_kind
     and o.owner_id is not distinct from coalesce(v.component_id, v.system_id, v.location_id)
)
select r.id, r.name, r.label, r.value_type, r.owner_kind, r.owner_id, r.band, r.depth, r.rnk,
       coalesce(c.name, sy.name, l.name, '') as owner_name,
       r.value
from ranked r
left join component c on r.owner_kind = 'component' and c.id = r.owner_id
left join system    sy on r.owner_kind = 'system'   and sy.id = r.owner_id
left join location  l on r.owner_kind = 'location'  and l.id = r.owner_id
order by r.name, r.band desc, r.depth asc`

// --- helpers -----------------------------------------------------------------

// resolveVariableOwner turns an owner kind + optional name into the owning id,
// enforcing the create scope: a platform variable needs an all create scope; a
// scoped one resolves its owner in the matching tree through
// resolveCreateParentRef, the three-way split every row a write names takes
// (ADR-1964): within the create scope first (ruling 2, #627: ambiguity is
// judged inside create, so the resulting id is never one the caller could not
// otherwise reach), and only on refusal within ownerRead, the caller's read
// scope on the owner's tier, to pick the refusal (#3040). An owner that does
// not exist and one outside ownerRead are the one ErrVariableOwnerNotFound;
// one the caller may read but not create a variable on is
// ErrVariableForbidden. Returns a nil id for a platform owner.
func (p *PG) resolveVariableOwner(ctx context.Context, q querier, kind string, name *string, create, ownerRead scope.Set) (*string, error) {
	if kind == "platform" {
		if !create.All {
			return nil, fmt.Errorf("%w: %w", ErrVariableForbidden, ErrPlatformReach)
		}
		return nil, nil
	}
	if name == nil {
		return nil, ErrVariableOwnerNotFound
	}
	var (
		id  string
		err error
	)
	switch kind {
	case "component":
		var c *Component
		c, err = resolveCreateParentRef(ctx, q, componentConfig, *name, "variable", ownerRead, create)
		if c != nil {
			id = c.ID
		}
	case "system":
		var s *System
		s, err = resolveCreateParentRef(ctx, q, systemConfig, *name, "variable", ownerRead, create)
		if s != nil {
			id = s.ID
		}
	case "location":
		var l *Location
		l, err = resolveCreateParentRef(ctx, q, locationConfig, *name, "variable", ownerRead, create)
		if l != nil {
			id = l.ID
		}
	default:
		return nil, ErrVariableOwnerNotFound
	}
	if err != nil {
		if errors.Is(err, ErrComponentForbidden) || errors.Is(err, ErrSystemForbidden) || errors.Is(err, ErrLocationForbidden) {
			return nil, ErrVariableForbidden
		}
		if errors.Is(err, ErrComponentNotFound) || errors.Is(err, ErrSystemNotFound) || errors.Is(err, ErrLocationNotFound) {
			return nil, ErrVariableOwnerNotFound
		}
		return nil, err
	}
	return &id, nil
}

// variableRow is the raw scanned variable used by the action-scoped read paths
// (update, delete) before the mutation.
type variableRow struct {
	id        string
	name      string
	valueType string
	ownerKind string
	ownerID   *string
	value     json.RawMessage
}

// variableRowForAction fetches a variable by id and enforces the read-then-action
// scope split on its owner: read (owner in read scope, else the non-disclosing
// not-found) then the action (owner in action scope, else forbidden). A platform
// variable needs the all scope on each leg, plus the caller's platform permission
// for the action (canPlatform): the tier is install-wide, so scope alone does not
// carry it. Only the stored row knows its tier, which is why the permission is
// resolved by the API and passed in here rather than checked on the request body.
//
// ref is the variable's uuid or its name (#1133): `<name>`, or
// `<owner>/<name>`. A name resolves to the uuid first, among the variables this
// caller may read, so the split below runs on the resolved row exactly as it
// does for a uuid.
func (p *PG) variableRowForAction(ctx context.Context, q querier, ref string, read, action scope.Set, canPlatform bool) (variableRow, error) {
	var (
		row            variableRow
		comp, sys, loc *string
		value          []byte
	)
	id, err := ownedIDByRef(ctx, q, variableOwned, ref, read, scope.Set{})
	if err != nil {
		return variableRow{}, err
	}
	err = q.QueryRow(ctx, `
		select id, name, value_type, owner_kind, component_id, system_id, location_id, value
		from variable where id = $1`, id).
		Scan(&row.id, &row.name, &row.valueType, &row.ownerKind, &comp, &sys, &loc, &value)
	if errors.Is(err, pgx.ErrNoRows) {
		return variableRow{}, ErrVariableNotFound
	}
	if err != nil {
		return variableRow{}, fmt.Errorf("storage: get variable: %w", err)
	}
	row.ownerID = firstNonNil(comp, sys, loc)
	row.value = append(json.RawMessage(nil), value...)
	if ok, err := p.variableOwnerInScope(ctx, q, row.ownerKind, row.ownerID, read); err != nil {
		return variableRow{}, err
	} else if !ok {
		return variableRow{}, ErrVariableNotFound
	}
	if row.ownerKind == "platform" && !canPlatform {
		return variableRow{}, fmt.Errorf("%w: %w", ErrVariableForbidden, ErrPlatformForbidden)
	}
	if row.ownerKind == "platform" && !action.All {
		return variableRow{}, fmt.Errorf("%w: %w", ErrVariableForbidden, ErrPlatformReach)
	}
	if ok, err := p.variableOwnerInScope(ctx, q, row.ownerKind, row.ownerID, action); err != nil {
		return variableRow{}, err
	} else if !ok {
		return variableRow{}, ErrVariableForbidden
	}
	return row, nil
}

// variableOwnerInScope reports whether a variable's owner falls within a scope
// set: a platform variable needs the all scope; a scoped one defers to the owner
// tree.
func (p *PG) variableOwnerInScope(ctx context.Context, q querier, kind string, id *string, set scope.Set) (bool, error) {
	if kind == "platform" {
		return set.All, nil
	}
	if id == nil {
		return false, nil
	}
	tbl, ok := scopeKindTable(kind)
	if !ok {
		return false, nil
	}
	return inScopeTree(ctx, q, tbl, *id, set)
}

// scanVariableRow scans a CREATE/UPDATE returning-row into a Variable.
func scanVariableRow(row pgx.Row) (*Variable, error) {
	var (
		v              Variable
		comp, sys, loc *string
		value          []byte
	)
	if err := row.Scan(&v.ID, &v.Name, &v.Label, &v.ValueType, &v.OwnerKind, &comp, &sys, &loc, &value, &v.CreatedAt, &v.UpdatedAt); err != nil {
		return nil, err
	}
	v.OwnerID = firstNonNil(comp, sys, loc)
	v.Value = append(json.RawMessage(nil), value...)
	return &v, nil
}

func scanVariableListRow(row pgx.Row) (*Variable, string, error) {
	var (
		v              Variable
		comp, sys, loc *string
		value          []byte
		ownerName      string
	)
	if err := row.Scan(&v.ID, &v.Name, &v.Label, &v.ValueType, &v.OwnerKind, &comp, &sys, &loc, &value, &v.CreatedAt, &v.UpdatedAt, &ownerName); err != nil {
		return nil, "", err
	}
	v.OwnerID = firstNonNil(comp, sys, loc)
	v.Value = append(json.RawMessage(nil), value...)
	return &v, ownerName, nil
}

func variableColsQualified(alias string) string {
	return alias + ".id, " + alias + ".name, coalesce(" + alias + ".label, ''), " + alias + ".value_type, " + alias + ".owner_kind, " +
		alias + ".component_id, " + alias + ".system_id, " + alias + ".location_id, " +
		alias + ".value, " + alias + ".created_at, " + alias + ".updated_at"
}

// auditVariable is the audit projection (ADR-1442): the whole variable, value
// included, so an update row shows the value it moved and a delete row keeps
// the value it removed. A variable is not a secret; those are their own resource
// and never project a plaintext.
func auditVariable(v *Variable) map[string]any {
	return map[string]any{
		"name":       v.Name,
		"label":      v.Label,
		"value_type": v.ValueType,
		"value":      v.Value,
		"owner_kind": v.OwnerKind,
		"owner_id":   v.OwnerID,
	}
}

func mapVariableWriteErr(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return ErrVariableExists
	}
	return fmt.Errorf("storage: variable write: %w", err)
}
