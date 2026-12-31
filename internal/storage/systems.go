package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// System-layer sentinel errors, mirroring the location set: the non-disclosing
// 404, the readable-but-not-actionable 403, and the request faults.
var (
	ErrSystemNotFound         = errors.New("storage: system not found")
	ErrSystemForbidden        = errors.New("storage: action not permitted on this system")
	ErrSystemOccupied         = errors.New("storage: system has child systems")
	ErrSystemExists           = errors.New("storage: system name already exists")
	ErrParentSystemNotFound   = errors.New("storage: parent system not found")
	ErrSystemCycle            = errors.New("storage: cannot move a system under itself or a descendant")
	ErrUnknownStandard        = errors.New("storage: unknown standard")
	ErrParentStandardNotFound = errors.New("storage: parent standard not found")
	// ErrUnknownSystemType is a create or patch naming a system_type that
	// resolves to nothing. Deliberately separate from ErrUnknownStandard: the
	// two fields answer different questions (what this system is for versus
	// which contract it is built to), so a refusal that named the wrong one
	// would send an operator to the wrong picker.
	ErrUnknownSystemType = errors.New("storage: unknown system_type")

	// ErrSystemRootForbidden and ErrParentSystemForbidden are the system
	// tier's twins of ErrComponentRootForbidden and ErrParentComponentForbidden
	// (#1499): a root create no grant admits, and a parent the caller can read
	// but not write under. Each wraps ErrSystemForbidden.
	ErrSystemRootForbidden   = fmt.Errorf("storage: a root system needs an all-scoped create grant or a location the create grants reach: %w", ErrSystemForbidden)
	ErrParentSystemForbidden = fmt.Errorf("storage: the parent system is readable but outside the write scope: %w", ErrSystemForbidden)

	// ErrSystemBindForbidden is a component create naming a system the caller may
	// READ but not UPDATE. It is separate from ErrSystemForbidden because it is
	// about a reference in a create's BODY rather than about the row the request
	// addresses, and the two want different words: the generic one becomes a bare
	// "forbidden" on the component route, where this one names the scope the bind
	// resolves in and the recovery that needs no grant at all.
	//
	// It is deliberately NOT ErrSystemNotFound. That refusal is the right answer
	// for a system the caller cannot see (it must not learn the row exists), and
	// the wrong one here, where the caller can GET the row and would read "system
	// not found" as a platform defect instead of as the missing grant it is.
	ErrSystemBindForbidden = errors.New("storage: the system named on this create is outside the caller's system:update scope")

	// ErrSystemExistsUnderParent / ErrSystemExistsInLocation / ErrSystemExistsUnplaced
	// name which placement bucket a 23505 collided in, mirroring the component
	// set: #627 scopes name uniqueness to placement, not the whole fleet. Each
	// wraps ErrSystemExists via %w, so errors.Is(err, ErrSystemExists) still
	// matches any of them generically.
	ErrSystemExistsUnderParent = fmt.Errorf("storage: a system with this name already exists under this parent: %w", ErrSystemExists)
	ErrSystemExistsInLocation  = fmt.Errorf("storage: a system with this name already exists at this location: %w", ErrSystemExists)
	ErrSystemExistsUnplaced    = fmt.Errorf("storage: an unplaced system with this name already exists: %w", ErrSystemExists)
)

// Standard is the contract a system is built to (huddle room, classroom,
// auditorium): the system-side counterpart of product for a component. Beyond
// the catalog shape (id, official, label) it carries an optional parent
// standard, so a variant inherits from a base one exactly as
// product.parent_product_id does. The catalog lists alphabetically by
// label; there is no ordering field.
type Standard struct {
	// ID is the uuid primary key and Name the renameable name (ADR-0062).
	ID                 string
	Name               string
	Official           bool
	Label              string
	ParentStandardID   *string
	ParentStandardName *string
	// LabelRule is this standard's label rule (#682), the most specific
	// tier a system's label resolves through: null defers to the system_type
	// chain, and then to the global tier.
	LabelRule *string
	// Map is the standard's room-layout declaration (#791, ADR-0128), the raw
	// jsonb value ({aspect, positions:[{slot, position, x, y}]}); nil when the
	// standard declares none. Display data: nothing queries into it.
	Map json.RawMessage
}

// StandardMap is the parsed shape of Standard.Map, used for validation on
// write and by any Go reader; the wire carries the raw value.
type StandardMap struct {
	// Aspect is width over height of the room's drawing space.
	Aspect float64 `json:"aspect"`
	// Positions place each slot position in normalized space: x and y in
	// [0, 1], position 1-based (matching position_labels).
	Positions []StandardMapPosition `json:"positions"`
}

type StandardMapPosition struct {
	// Role is the slot name. The field was formerly "slot"; both keys are
	// accepted on read so existing stored blobs remain valid.
	Role     string  `json:"role,omitempty"`
	Slot     string  `json:"slot,omitempty"`
	Position int     `json:"position"`
	X        float64 `json:"x"`
	Y        float64 `json:"y"`
}

// positionName returns the slot identifier from a map position, accepting
// either the canonical "role" key or the legacy "slot" key.
func (p StandardMapPosition) positionName() string {
	if p.Role != "" {
		return p.Role
	}
	return p.Slot
}

// ErrStandardMapInvalid is a map declaration that fails validation: a
// non-positive aspect, a coordinate outside [0, 1], a position below 1, or a
// duplicate (slot, position) pair.
var ErrStandardMapInvalid = errors.New("storage: standard map invalid")

// ValidateStandardMap is validateStandardMap for a caller outside storage:
// the template loader holds a shipped map to the rule a write applies.
func ValidateStandardMap(raw json.RawMessage) error { return validateStandardMap(raw) }

// validateStandardMap parses and checks a map declaration. A JSON null is
// valid and means "clear the declaration".
func validateStandardMap(raw json.RawMessage) error {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var m StandardMap
	if err := json.Unmarshal(raw, &m); err != nil {
		return fmt.Errorf("%w: %v", ErrStandardMapInvalid, err)
	}
	if m.Aspect <= 0 {
		return fmt.Errorf("%w: aspect must be positive", ErrStandardMapInvalid)
	}
	seen := map[string]bool{}
	for _, pos := range m.Positions {
		name := pos.positionName()
		if name == "" || pos.Position < 1 || pos.X < 0 || pos.X > 1 || pos.Y < 0 || pos.Y > 1 {
			return fmt.Errorf("%w: position %s/%d out of bounds", ErrStandardMapInvalid, name, pos.Position)
		}
		key := fmt.Sprintf("%s/%d", name, pos.Position)
		if seen[key] {
			return fmt.Errorf("%w: duplicate position %s", ErrStandardMapInvalid, key)
		}
		seen[key] = true
	}
	return nil
}

// System is a composition of components (the service tree): name-addressable,
// nestable via parent_id, optionally located at a location, and optionally
// conforming to a standard. StandardID is nil for a one-off system, mirroring
// component.product_id: a system that matches no standard carries only its own
// ad-hoc values.
//
// SystemTypeID/SystemTypeName are the use classifier (meeting,
// teaching, signage), the system-side counterpart of a product's
// component_type and a different question from the standard: the type says what
// this system is for, the standard says which contract it is built to. Both
// forms are carried for the same reason the standard pair is, the uuid being
// the stable handle and the name the one an operator reads. Nullable, and
// nullable it stays until the floor slice.
type System struct {
	ID    string
	Name  string
	Label string
	// NameGenerated is the NAME's pen (#686), the same shape and polarity
	// component's has carried since #627: true means the platform minted this
	// name from the system_type's stem and a later act on the row (a move, a
	// reclassify, :resetName) re-mints it; false means an operator typed it
	// and only :resetName hands it back. False for every row that existed
	// before the generator reached this tier.
	NameGenerated bool
	// Ordinal is the number the generator allocated for this row's name
	// (#686, the system-tier twin of #681's component column). nil means the
	// platform owns no number here: an operator typed the name, or renamed the
	// row and took the pen (:rename nulls this in the same statement it clears
	// NameGenerated). The two always agree, which the recompute-and-compare
	// invariant test pins.
	//
	// A SUPPRESSED first name stores 1 while carrying no digits (ADR-0101):
	// "board-meeting" is ordinal 1 and "board-meeting-2" is ordinal 2. That the two can
	// differ is exactly why the number is a column of its own rather than
	// something a reader picks back out of the name.
	//
	// A storage fact, not a wire field: a label rule reads it server-side, and
	// the console learns who holds the pen from NameGenerated.
	Ordinal *int
	// LabelGenerated is the label's pen (#682), mirroring
	// name_generated's polarity: true means the platform owns the field and a
	// write re-renders it from the resolved rule. Setting the label by hand
	// clears it; clearing the field returns it.
	LabelGenerated bool
	StandardID     *string
	StandardName   *string
	SystemTypeID   *string
	SystemTypeName *string
	ParentID       *string
	LocationID     *string
	// MemberCount is how many components are bound into this system. It comes from
	// membership_relationship, not from any pointer on the component: membership is the
	// relation that says what is in a system, and reading it from anywhere else is
	// how a fully staffed system came to report zero components.
	MemberCount int
	// The names the API addresses placement by; the ids above are internal.
	ParentName   *string
	LocationName *string
	// ParentLabel and LocationLabel are those rows' labels, "" where a row has
	// none or there is no row.
	ParentLabel   string
	LocationLabel string
	// Path, PathSegments, and Renders are the dotted address and its two
	// display-only compact forms (#627 Task 15), attached by attachSystemPaths
	// after every GET or LIST fetch; see Component's own Path field for the
	// full reasoning (write paths leave this zero-value).
	Path         string
	PathSegments []string
	Renders      Renders
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// SystemSpec is the create input. ParentName nil makes a root system (which only
// an all-scoped create grant may place); LocationName optionally places it at a
// location; StandardID optionally names the contract it is built to and
// SystemTypeID what it is for, each by name or uuid.
type SystemSpec struct {
	Name         string
	Label        string
	StandardID   *string
	SystemTypeID *string
	ParentName   *string
	LocationName *string
	// ExpectedName is the create form's precondition (#702): the name the form
	// previewed and locked its name field on. Nil is no precondition. See
	// ComponentSpec.ExpectedName for why it is the name and not the ordinal, and
	// why it is still not the name field.
	ExpectedName *string
}

// SystemPatch is the update input: nil fields unchanged. StandardID follows the
// house three-state convention, nil unchanged and an explicit empty string
// CLEARS it (converting a classified system to a one-off).
//
// There is deliberately no Name here. A rename is RenameSystem, its own act under
// its own permission, because it breaks the references an operator stored outside
// this system. There is deliberately no LocationName or ParentName here either
// (#627 Task 13): a placement change is its own act, MoveSystem, gated by
// system:move rather than system:update; see that function's doc comment.
// SystemTypeID follows the same three-state convention StandardID does, and for
// the same reason: reclassifying a room and un-classifying it are different
// acts, and coalesce alone cannot tell "omitted" from "clear".
type SystemPatch struct {
	Label        *string
	StandardID   *string
	SystemTypeID *string
}

// SystemMove is the :move input: nil fields unchanged, an explicit empty string
// clears (lifting a placed system out of its location, or making a nested
// system a root), a name sets. ParentName is cycle-guarded and scope-injected:
// the new parent must be inside the caller's move scope and must not be the
// system itself or one of its own descendants. Clearing ParentName to root
// requires an all-scoped move grant (see MoveSystem's doc comment for why).
type SystemMove struct {
	LocationName *string
	ParentName   *string
	// Match is the caller's update scopes: a move under a service's location
	// gives it more to match, with the members that have no location of their
	// own (guardMatchedMove, #3760).
	Match MatchUse
}

// --- standard catalog -------------------------------------------------------

// parent_standard_id stores a uuid; the parent's handle is projected beside it,
// as the fleet arcs do.
const standardCols = `id, name, official, coalesce(label, ''), parent_standard_id,
	(select p.name from standard p where p.id = standard.parent_standard_id) as parent_handle, label_rule, map`

func scanStandard(row pgx.Row) (*Standard, error) {
	var st Standard
	var mapRaw []byte
	if err := row.Scan(&st.ID, &st.Name, &st.Official, &st.Label, &st.ParentStandardID, &st.ParentStandardName, &st.LabelRule, &mapRaw); err != nil {
		return nil, err
	}
	if len(mapRaw) > 0 && string(mapRaw) != "null" {
		st.Map = json.RawMessage(mapRaw)
	}
	return &st, nil
}

// mapStandardWriteErr translates Postgres constraint violations on a standard
// write into the catalog sentinels: a duplicate id is ErrTypeExists, and the
// only foreign key a standard carries is its parent, so an FK violation is
// ErrParentStandardNotFound rather than an opaque 500.
func mapStandardWriteErr(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505": // unique_violation
			return ErrTypeExists
		case "23503": // foreign_key_violation
			return ErrParentStandardNotFound
		}
	}
	return fmt.Errorf("storage: standard write: %w", err)
}

// UpsertStandard installs or updates a standard by id. Idempotent:
// re-running the same id updates it in place.
func (p *PG) UpsertStandard(ctx context.Context, st Standard) error {
	_, err := p.pool.Exec(ctx, `
		insert into standard (namespace, name, official, label, parent_standard_id, label_rule)
		values (case when $2 then 'builtin' else 'local' end, $1, $2, $3,
			(select id from standard where name = nullif($4, '') and namespace = case when $2 then 'builtin' else 'local' end), $5)
		on conflict (namespace, name) do update
			set official           = excluded.official,
			    label       = excluded.label,
			    parent_standard_id = excluded.parent_standard_id,
			    label_rule         = excluded.label_rule,
			    updated_at         = now()`,
		st.Name, st.Official, labelOrNull(st.Label), st.ParentStandardID, nilIfEmpty(st.LabelRule))
	if err != nil {
		return fmt.Errorf("storage: upsert standard %q: %w", st.ID, err)
	}
	return nil
}

// ListStandards returns every standard, ordered alphabetically by label,
// with unlabelled rows last and the name breaking ties (#613; see ListVendors for
// why `nulls last` is written out).
func (p *PG) ListStandards(ctx context.Context) ([]Standard, error) {
	rows, err := p.pool.Query(ctx, `select `+standardCols+` from standard order by label nulls last, name`)
	if err != nil {
		return nil, fmt.Errorf("storage: list standards: %w", err)
	}
	defer rows.Close()
	out := []Standard{}
	for rows.Next() {
		st, err := scanStandard(rows)
		if err != nil {
			return nil, fmt.Errorf("storage: scan standard: %w", err)
		}
		out = append(out, *st)
	}
	return out, rows.Err()
}

// GetStandard resolves one standard by id. An unknown id is ErrTypeNotFound.
func (p *PG) GetStandard(ctx context.Context, id string) (*Standard, error) {
	st, err := scanStandard(p.pool.QueryRow(ctx, `select `+standardCols+` from `+refRows("standard", id)+` standard where `+catalogRefCol(id)+` = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrTypeNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("storage: get standard %q: %w", id, err)
	}
	return st, nil
}

// StandardPatch carries the mutable fields of a standard update; a nil field is
// left unchanged.
type StandardPatch struct {
	Label *string
	// ParentStandardID is the three-state string (#1189): nil leaves the parent,
	// a handle or uuid sets it, and "" clears it back to a standalone standard.
	ParentStandardID *string
	LabelRule        *string
	// Map: nil leaves the declaration untouched; a JSON null clears it; any
	// other value replaces it (validated, ErrStandardMapInvalid).
	Map *json.RawMessage
}

// CreateStandard inserts a custom (official=false) standard and audits it. A
// duplicate id is ErrTypeExists; an unknown parent is ErrParentStandardNotFound.
func (p *PG) CreateStandard(ctx context.Context, actorID string, st Standard) (*Standard, error) {
	if err := ValidateName("standard", st.Name); err != nil {
		return nil, err
	}
	if err := validateLabelRule(st.LabelRule); err != nil {
		return nil, err
	}
	st.Official = false
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin create standard: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if st.ParentStandardID != nil && *st.ParentStandardID != "" {
		var known bool
		if err := tx.QueryRow(ctx, `select true from `+refRows("standard", *st.ParentStandardID)+` standard where `+catalogRefCol(*st.ParentStandardID)+` = $1`, *st.ParentStandardID).Scan(&known); err != nil {
			return nil, ErrParentStandardNotFound
		}
	}
	created, err := scanStandard(tx.QueryRow(ctx, `
		insert into standard (name, official, label, parent_standard_id, label_rule)
		values ($1, false, $2, (select id from standard where id::text = $3 or id = (select e.id from standard_in_effect() e where e.name = $3)), $4)
		returning `+standardCols,
		st.Name, labelOrNull(st.Label), st.ParentStandardID, nilIfEmpty(st.LabelRule)))
	if err != nil {
		return nil, mapStandardWriteErr(err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "create", "standard", created.ID, nil, created); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit create standard: %w", err)
	}
	return created, nil
}

// UpdateStandard patches a custom standard's label or parent (nil fields
// unchanged) and audits it. Official rows are read-only (ErrTypeOfficial); an
// unknown id is ErrTypeNotFound; an unknown parent is ErrParentStandardNotFound.
func (p *PG) UpdateStandard(ctx context.Context, actorID, id string, patch StandardPatch) (*Standard, error) {
	if err := validateLabelRule(patch.LabelRule); err != nil {
		return nil, err
	}
	if patch.Map != nil {
		if err := validateStandardMap(*patch.Map); err != nil {
			return nil, err
		}
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin update standard: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := guardTypeMutable(ctx, tx, "standard", id); err != nil {
		return nil, err
	}
	before, err := catalogAuditImage(ctx, tx, "standard", id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTypeNotFound
		}
		return nil, fmt.Errorf("storage: audit image standard %q: %w", id, err)
	}
	// A named parent must exist. The CASE below reads an unresolved name as null,
	// which would CLEAR the parent, so an unknown one is refused here instead of
	// being left to resolve to nothing.
	if patch.ParentStandardID != nil && *patch.ParentStandardID != "" {
		var known bool
		if err := tx.QueryRow(ctx, `select true from `+refRows("standard", *patch.ParentStandardID)+` standard where `+catalogRefCol(*patch.ParentStandardID)+` = $1`, *patch.ParentStandardID).Scan(&known); err != nil {
			return nil, ErrParentStandardNotFound
		}
	}
	setLabel, labelVal := labelPatch(patch.Label)
	st, err := scanStandard(tx.QueryRow(ctx, `
		update standard set
			label       = case when $5::boolean then $2 else label end,
			-- Three states, like label_rule below: omitted leaves the parent, an
			-- explicit empty string clears it, a name or uuid resolves and sets
			-- it. The name-or-uuid resolve stays inside the non-null branch.
			parent_standard_id = case
				when $3::text is null then parent_standard_id
				when $3 = '' then null
				else (select id from standard where id::text = $3 or id = (select e.id from standard_in_effect() e where e.name = $3))
			end,
			-- An explicit empty string CLEARS the rule; see UpdateComponentType's
			-- own label_rule CASE for why this is not a coalesce.
			label_rule         = case
				when $4::text is null then label_rule
				when $4 = '' then null
				else $4::text
			end,
			-- The map patch mirrors label_rule's three-way CASE: absent leaves
			-- it, JSON null clears it, a value replaces it.
			map                = case
				when $6::boolean then nullif($7::jsonb, 'null'::jsonb)
				else map
			end,
			updated_at         = now()
		where id = (select id from `+refRows("standard", id)+` t where `+catalogRefCol(id)+` = $1)
		returning `+standardCols,
		id, labelVal, patch.ParentStandardID, patch.LabelRule, setLabel, patch.Map != nil, mapPatchValue(patch.Map)))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTypeNotFound
		}
		return nil, mapStandardWriteErr(err)
	}
	after, err := catalogAuditImage(ctx, tx, "standard", id)
	if err != nil {
		return nil, fmt.Errorf("storage: audit image standard %q: %w", id, err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "update", "standard", st.ID, before, after); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit update standard: %w", err)
	}
	return st, nil
}

// DeleteStandard removes a custom standard, refusing an official row and a row
// still referenced by a system. Child standards are not a refusal: the parent FK
// is ON DELETE SET NULL, so a variant survives its base as a standalone.
//
// The in-use count and the delete are compare-then-act, and a system moved or
// created onto this standard between them would be nulled by the foreign key: a
// standard change that skips the carry, its audit and its health recompute
// (#506). So the delete takes the slot-name lock first, as every write that
// changes which slots a system has does, and then the standard's own row for
// update before it counts: a standard change waits on the first, and a create's
// foreign-key check on the second, so the delete either sees the system that
// landed and refuses, or runs first and the write onto it fails cleanly.
func (p *PG) DeleteStandard(ctx context.Context, actorID, id string) error {
	lock := func(ctx context.Context, q txQuerier) error {
		if err := lockSlotNames(ctx, q); err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `select 1 from standard where id = (select r.id from `+refRows("standard", id)+` r where r.`+catalogRefCol(id)+` = $1) for update`, id); err != nil {
			return fmt.Errorf("storage: lock standard %s: %w", id, err)
		}
		return nil
	}
	return deleteTypeRowLocked(ctx, p, lock, "standard", "standard", actorID, id, typeRef{table: "system", col: "standard_id"})
}

// --- system CRUD -------------------------------------------------------------

// The system_type handle is a live subselect, not a stored copy: the row is
// pinned by uuid, so renaming the catalog row moves the projected name with it
// and can never orphan the classification.
const systemCols = `id, name, coalesce(label, ''), name_generated, ordinal, label_generated, standard_id,
	(select st.name from standard st where st.id = system.standard_id) as standard_handle,
	system_type_id,
	(select ty.name from system_type ty where ty.id = system.system_type_id) as system_type_handle,
	parent_id, location_id,
	(select count(*) from membership_relationship m where m.downstream_system_id = system.id and m.upstream_component_id is not null) as member_count,
	(select array[p.name, coalesce(p.label, '')] from system p where p.id = system.parent_id) as parent_name,
	(select array[l.name, coalesce(l.label, '')] from location l where l.id = system.location_id) as location_name,
	created_at, updated_at`

func scanSystem(row pgx.Row) (*System, error) {
	var s System
	var parent, location []string
	if err := row.Scan(&s.ID, &s.Name, &s.Label, &s.NameGenerated, &s.Ordinal, &s.LabelGenerated, &s.StandardID, &s.StandardName,
		&s.SystemTypeID, &s.SystemTypeName, &s.ParentID, &s.LocationID,
		&s.MemberCount, &parent, &location, &s.CreatedAt, &s.UpdatedAt); err != nil {
		return nil, err
	}
	s.ParentName, s.ParentLabel = nameAndLabel(parent)
	s.LocationName, s.LocationLabel = nameAndLabel(location)
	return &s, nil
}

// attachSystemPaths fills every s's Path/.PathSegments/.Renders (#627 Task
// 15), in one batch walk however long the page (#643). A system's address
// has the identical shape a component's does (its own plane root's location,
// never a location derived from anything else), but it deliberately passes
// RenderBare nil and "" even now that BOTH halves of the substitution exist:
// system_type carries an abbrev (ADR-0096) and #686 gives a generated system a
// stored ordinal.
//
// The reason is D3's suppression (ADR-0101). RenderBare stamps
// "<abbrev><ordinal>" whenever it is given both, with no shape check, which is
// what makes #654's guarantee structural for a component. A suppressed system
// name carries no digits while owning ordinal 1, so wiring this would render
// "brd1" for a room whose name is "boardroom", putting a number on a physical
// label that appears nowhere in the entity's name: the exact defect the ordinal
// column's own migration cites as the thing NOT to do. Making it correct means
// teaching the render which mint produced the name, which is a rendering
// decision this slice does not need and should not guess at. full is unused
// here (nothing to gate: the walk is the whole cost); it exists so this
// matches scopedConfig.attachPaths' shared signature, which
// attachComponentPaths' own full does need (review finding 3,
// task-15-review.md #2).
func attachSystemPaths(ctx context.Context, q querier, ss []*System, full bool) error {
	_ = full
	if len(ss) == 0 {
		return nil
	}
	ids := make([]string, 0, len(ss))
	for _, s := range ss {
		ids = append(ids, s.ID)
	}
	paths, err := PathsOf(ctx, q, systemTable, ids)
	if err != nil {
		return err
	}
	for _, s := range ss {
		segs := paths[s.ID]
		s.PathSegments = segs
		s.Path = strings.Join(segs, ".")
		s.Renders = Renders{Dash: RenderDash(segs), Bare: RenderBare(segs, nil, "")}
	}
	return nil
}

// systemConfig drives the generic scoped-CRUD helpers for the system tree.
//
// beforeDelete releases the memberships. The database would take them anyway
// (ON DELETE CASCADE), which is exactly the problem: a membership disappearing
// moves a component's default and stales the label that reads its type, and
// neither consequence can be attached to a cascade the gateway never sees.
// Releasing them explicitly, one step ahead of the row's own delete, makes this
// the same act RemoveMember performs and subject to the same rules.
//
// afterDelete records the room's recovery. A location's verdict is the rollup of
// the systems in it, so deleting the system that was dragging it down improves it,
// and that improvement is a transition an operator has to be able to read back. The
// system's own rows go with it (cascade), but the location's history is the
// location's, and it has to say when it got better.
var systemConfig = scopedConfig[System]{
	table: systemTable, cols: systemCols, resource: "system",
	scan: scanSystem, idOf: func(s *System) string { return s.ID },
	notFound: ErrSystemNotFound, forbidden: ErrSystemForbidden, occupied: ErrSystemOccupied,
	attachPaths: attachSystemPaths,
	beforeDelete: func(ctx context.Context, p *PG, tx pgx.Tx, actorID string, before *System) error {
		// The platform system outlives every operator act (#1625).
		if err := refusePlatformSystem(ctx, tx, before.ID); err != nil {
			return err
		}
		// The slots it fills first, as an assignment takes them: their position
		// locks come before the label lock (see Locking in label_recompute.go).
		if err := lockFillSlots(ctx, tx, "upstream_system_id", before.ID); err != nil {
			return err
		}
		// The label lock before any row, as a move takes it: releasing the
		// members below needs it, and a label cascade holding it goes on to
		// lock this system's row (see Locking in label_recompute.go).
		if err := lockLabelRecompute(ctx, tx); err != nil {
			return err
		}
		// A system filling a slot on another leaves it with the delete
		// (#3755): its admin may not be able to update the system that holds
		// the slot. Its row first, so an assignment racing the delete waits
		// or is seen.
		if _, err := tx.Exec(ctx, `select 1 from system where id = $1 for update`, before.ID); err != nil {
			return fmt.Errorf("storage: lock system %s for delete: %w", before.ID, err)
		}
		if err := p.releaseFills(ctx, tx, actorID, "upstream_system_id", before.ID); err != nil {
			return err
		}
		return p.releaseSystemMembers(ctx, tx, before.ID)
	},
	afterDelete: func(ctx context.Context, p *PG, q txQuerier, before *System) error {
		if before.LocationID == nil {
			return nil // placed nowhere: its removal rolls up to nothing
		}
		// The place it left recounts: a system left alone there reads as the
		// place again (#872).
		tx, ok := q.(pgx.Tx)
		if !ok {
			return fmt.Errorf("storage: system delete cascade needs a transaction")
		}
		if err := p.cascadeSiblingSystemLabels(ctx, tx, *before.LocationID); err != nil {
			return err
		}
		// The id is already in hand (before.LocationID); recordHealth binds
		// it directly (see ownerRef), so no lookup is needed at all, not even
		// for the name: this used to fetch one solely to populate a field
		// nothing downstream reads.
		return p.recomputeChain(ctx, q, nil, nil, []ownerRef{{ID: *before.LocationID}})
	},
}

// ListSystems returns the systems in the caller's read scope (shared read path).
func (p *PG) ListSystems(ctx context.Context, read scope.Set) ([]System, error) {
	return scopedList(ctx, p, systemConfig, read)
}

// GetSystem resolves a system by name within the caller's read scope; absent or
// out of scope is the same non-disclosing ErrSystemNotFound.
func (p *PG) GetSystem(ctx context.Context, name string, read scope.Set) (*System, error) {
	return scopedGet(ctx, p, systemConfig, name, read)
}

// CreateSystem inserts a system under an optional parent and optional location,
// writing the audit row in the same transaction. A root system requires an all
// create scope, or a location in the create scope's cross-tier roots (#1498,
// placeAdmits); a child requires the parent within the create scope.
//
// spec.Name empty is not an error (#686): it is the operator handing the pen to
// the platform, which mints the system_type chain's stem plus the lowest free
// ordinal in this placement, suppressing the ordinal on the first of its stem
// in the bucket (ADR-0101). An unclassified system cannot be named that way
// (ErrSystemTypeRequiredForName): the stem lives on the catalog row.
//
// locationRead is the PLACEMENT's scope, the same one the draft render takes
// for the same reference (#700): create says who may write a system, this says
// which locations it may be placed at, because the label this stamps reads the
// location's own. See resolvePlacementRef.
func (p *PG) CreateSystem(ctx context.Context, actorID string, spec SystemSpec, read, create, locationRead scope.Set) (*System, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin create system: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	s, err := p.createSystemTx(ctx, tx, actorID, spec, read, create, locationRead, nil)
	if err != nil {
		return nil, err
	}
	if err := commitWrite(ctx, tx); err != nil {
		return nil, fmt.Errorf("storage: commit create system: %w", err)
	}
	return s, nil
}

// resolveSystemParent is resolveComponentParent on the system tier:
// ErrParentSystemForbidden for a readable parent outside write, and
// ErrParentSystemNotFound for an unreadable or absent one (#1964).
func resolveSystemParent(ctx context.Context, q querier, ref string, read, write scope.Set) (*System, error) {
	parent, err := resolveCreateParentRef(ctx, q, systemConfig, ref, "system", read, write)
	switch {
	case errors.Is(err, ErrSystemNotFound):
		return nil, ErrParentSystemNotFound
	case errors.Is(err, ErrSystemForbidden):
		return nil, ErrParentSystemForbidden
	}
	return parent, err
}

// resolveSystemPlace resolves where a system create lands, its parent and its
// location (each nil when not named), refusing a place the create scope does
// not admit. The check a create given slots makes first answers the same for a
// whole batch at once (planPlaces, #3306): a change here is one there too, and
// TestPlanReachAgreesWithTheWrite holds the two together.
func resolveSystemPlace(ctx context.Context, q querier, spec SystemSpec, read, create, locationRead scope.Set) (*System, *Location, error) {
	var parent *System
	if spec.ParentName == nil {
		// A root is placed by its location alone (see createComponentTx).
		if !rootPlaceable(create, spec.LocationName != nil) {
			return nil, nil, ErrSystemRootForbidden
		}
	} else {
		// The three-way split on the parent (#1964), as createComponentTx.
		var err error
		if parent, err = resolveSystemParent(ctx, q, *spec.ParentName, read, create); err != nil {
			return nil, nil, err
		}
		// The platform system takes no child system (#1625).
		if err := refusePlatformSystem(ctx, q, parent.ID); err != nil {
			return nil, nil, err
		}
	}

	// Resolve the optional located-at location by name to its id, within the
	// caller's location:read scope (#700). The bind is CROSS-tier, so create
	// (resolved for "system") could never match a location's own ancestor chain,
	// but the label the create stamps reads that location's LABEL, so the set that
	// decides is the caller's read scope on the location tier. Out of scope is
	// the same non-disclosing ErrLocationNotFound an absent one gives, which is
	// what :renderLabel already answers for the identical reference.
	if spec.LocationName == nil {
		return parent, nil, nil
	}
	loc, err := resolvePlacementRef(ctx, q, locationConfig, *spec.LocationName, locationRead)
	if err != nil {
		return nil, nil, err // ErrLocationNotFound -> mapped to 422 by the API
	}
	if spec.ParentName == nil {
		if ok, err := placeAdmits(ctx, q, loc.ID, create); err != nil {
			return nil, nil, err
		} else if !ok {
			return nil, nil, ErrSystemRootForbidden
		}
	}
	return parent, loc, nil
}

// createSystemTx is CreateSystem inside a transaction the caller owns, so a composite write (adding
// a simulated system) can create it alongside the rest and commit once. A composite passes a
// non-nil deferred to record the opening verdict once, at its own end (#915); nil recomputes here.
func (p *PG) createSystemTx(ctx context.Context, tx pgx.Tx, actorID string, spec SystemSpec, read, create, locationRead scope.Set, deferred *healthDeferral) (*System, error) {

	// An operator-typed name is validated now, before any other resolve, so a
	// bad slug fails fast (the existing behavior). A generated name is
	// validated too, but later, inside generateName itself, the one place every
	// generation call site funnels through: it is not knowable until the type
	// and the placement resolve below, and an invariant a comment asserts
	// rather than a callee enforces is exactly the shape that let "-1" through
	// review the first time.
	if spec.Name != "" {
		if err := ValidateName("system", spec.Name); err != nil {
			return nil, err
		}
	}

	parent, loc, err := resolveSystemPlace(ctx, tx, spec, read, create, locationRead)
	if err != nil {
		return nil, err
	}
	var parentID, locationID *string
	if parent != nil {
		parentID = &parent.ID
	}
	if loc != nil {
		locationID = &loc.ID
	}

	// standard is a catalog, not a scoped tree: resolve by id (a standard's id is
	// its name) with a plain lookup. An unknown id is ErrUnknownStandard -> 422;
	// the FK below is the belt-and-suspenders.
	var standardID *string
	if spec.StandardID != nil {
		var sid string
		err := tx.QueryRow(ctx, `select id from `+refRows("standard", *spec.StandardID)+` standard where `+catalogRefCol(*spec.StandardID)+` = $1`, *spec.StandardID).Scan(&sid)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrUnknownStandard
		} else if err != nil {
			return nil, fmt.Errorf("storage: resolve standard %q: %w", *spec.StandardID, err)
		}
		standardID = &sid
	}

	// system_type is a catalog on the same footing: resolved by name or uuid,
	// an unknown ref refused here as ErrUnknownSystemType (-> 422) rather than
	// left to surface as an opaque foreign-key error at insert time.
	var systemTypeID *string
	if spec.SystemTypeID != nil {
		var tid string
		err := tx.QueryRow(ctx, `select id from `+refRows("system_type", *spec.SystemTypeID)+` system_type where `+catalogRefCol(*spec.SystemTypeID)+` = $1`, *spec.SystemTypeID).Scan(&tid)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrUnknownSystemType
		} else if err != nil {
			return nil, fmt.Errorf("storage: resolve system_type %q: %w", *spec.SystemTypeID, err)
		}
		// The platform type names one system, the boot seed's (#1625).
		if err := refusePlatformType(ctx, tx, tid); err != nil {
			return nil, err
		}
		systemTypeID = &tid
	}

	// name empty means "generate one" (#686): resolved now, after the type and
	// the placement are both known, since the stem comes from the system_type
	// chain and the ordinal from siblings in this exact bucket.
	name := spec.Name
	generated := name == ""
	// nil unless the platform picked the name: an operator-typed name has no
	// ordinal the platform owns, and the column says so by being absent.
	var ordinal *int
	if generated {
		genName, n, err := generateNameForSystemType(ctx, tx, systemTypeID, parentID, locationID, nil)
		if err != nil {
			return nil, err
		}
		name, ordinal = genName, &n
	}
	// The form's precondition (#702), checked under the lock that allocated the
	// number and before the insert. See CreateComponent's own call.
	if err := confirmDraftedName(spec.ExpectedName, ordinal, name); err != nil {
		return nil, err
	}

	// An empty label hands the LABEL's pen to the platform (#682); the
	// row is inserted with no label and stamped once its classification is
	// resolvable, which is now.
	s, err := scanSystem(tx.QueryRow(ctx, `
		insert into system (name, label, standard_id, system_type_id, parent_id, location_id, name_generated, ordinal, label_generated)
		values ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		returning `+systemCols,
		name, labelOrNull(spec.Label), standardID, systemTypeID, parentID, locationID, generated, ordinal, strings.TrimSpace(spec.Label) == ""))
	if err != nil {
		return nil, mapSystemWriteErr(err)
	}
	if s, err = p.stampSystemLabel(ctx, tx, s); err != nil {
		return nil, err
	}
	// Its arrival may make the place shared: the siblings already there name
	// their kind from now on (#872).
	if s.LocationID != nil {
		if err := p.cascadeSiblingSystemLabels(ctx, tx, *s.LocationID); err != nil {
			return nil, err
		}
	}
	if err := writeAuditRes(ctx, tx, actorID, "create", "system", s.ID, nil, s); err != nil {
		return nil, err
	}
	// A system inherits its standard's slots the instant it exists, and nobody is
	// assigned yet, so it is usually born impaired. Recording the opening verdict is
	// what gives its history a defined beginning: without it the first transition would be
	// whatever a later write happened to notice.
	//
	// s.ID, not s.Name: the row this transaction just inserted is passed by
	// its own id, never re-resolved by name. Under scoped name uniqueness
	// (#627) the name this system was just given may already be shared by
	// another system elsewhere, and recomputeSystems' own name-to-id
	// resolution would then refuse the ambiguous reference (ErrAmbiguousName)
	// for a create that has nothing ambiguous about it: the row it means is
	// the one it is holding.
	// A system born into a rule's selector: its calc rules compute on the next
	// tick (over no members until slots are staffed).
	// Its standard rules read its members and slots (#3207).
	if err := p.markStandardRulesDue(ctx, tx, s.ID); err != nil {
		return nil, err
	}
	if err := markSystemCalcRules(ctx, tx, s.ID); err != nil {
		return nil, err
	}
	if err := p.recomputeOrDefer(ctx, tx, deferred, nil, []ownerRef{{ID: s.ID, Name: s.Name}}); err != nil {
		return nil, err
	}
	return s, nil
}

// UpdateSystem patches a system by name with the three-way scope split and
// systemIsDescendant reports whether candidateID is targetID or a descendant of
// it: the cycle guard for a reparent, which must not move a system under itself or
// one of its own children. Mirrors componentIsDescendant on the system tree.
func (p *PG) systemIsDescendant(ctx context.Context, q querier, targetID, candidateID string) (bool, error) {
	var ok bool
	err := q.QueryRow(ctx, `
		with recursive sub(id) as (
			select id from system where id = $1
			union all
			select s.id from system s join sub on s.parent_id = sub.id
		) cycle id set is_cycle using path
		select exists(select 1 from sub where id = $2)`,
		targetID, candidateID).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("storage: system descendant check: %w", err)
	}
	return ok, nil
}

// UpdateSystem patches a system by name with the three-way scope split and
// in-transaction audit, recomputing health when the standard moved (it swaps
// the whole inherited slot set, so the verdict can flip in either direction).
// A standard move is refused when the new standard declares a slot name the
// system declares itself (ADR-0503), and carries the system's staffing onto
// the new standard's slots of the same names, releasing the rest (ADR-0506).
//
// Placement (a relocate or a reparent) is NOT here (#627 Task 13): it is its
// own act, MoveSystem, gated by system:move. See that function's doc comment,
// including for why a relocate keeps recomputing health there.
func (p *PG) UpdateSystem(ctx context.Context, actorID, name string, patch SystemPatch, read, action scope.Set) (*System, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin update system: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	before, err := p.resolveSystemForAction(ctx, tx, name, read, action)
	if err != nil {
		return nil, err
	}
	standardPatchID, err := resolveStandardPatch(ctx, tx, patch.StandardID)
	if err != nil {
		return nil, err
	}
	// The console resends the standard on every save, so a standard the patch
	// names but does not move is treated as omitted: the edit takes no lock
	// for it, carries nothing, and never reverts a change a concurrent write
	// made in the meantime. Only an actual move takes the locks a standard
	// change needs, first (the reads above take none): the slot-name lock
	// (#503: it swaps the system's inherited slots, so it is a write a
	// collision can come from) and the system's staffing lock exclusive
	// (#506: no staffing write is mid-flight while its staffing is carried).
	// Under them nothing else can move the standard, so the before-image and
	// the target are read again and judged on what is really there.
	if patch.StandardID != nil && sameOptional(before.StandardID, standardPatchID) {
		patch.StandardID, standardPatchID = nil, nil
	}
	// standardMoves is the decision every standard-change step keys on below
	// (the collision check, the carry, the calc mark and the recompute), never
	// a comparison of the unlocked before-image with the row the update
	// returns: a save that resent the standard it read, racing a change that
	// committed in between, sees the change in its returned row but took none
	// of the locks a change needs, and the change it raced has already carried
	// and recomputed.
	standardMoves := false
	if patch.StandardID != nil {
		if err := lockSlotNames(ctx, tx); err != nil {
			return nil, err
		}
		// The new standard's slots may ask for a service that manages the system.
		if err := shareServiceFills(ctx, tx); err != nil {
			return nil, err
		}
		if err := lockSystemStandardChange(ctx, tx, before.ID); err != nil {
			return nil, err
		}
		if before, err = p.resolveSystemForAction(ctx, tx, before.ID, read, action); err != nil {
			return nil, err
		}
		if standardPatchID, err = resolveStandardPatch(ctx, tx, patch.StandardID); err != nil {
			return nil, err
		}
		if sameOptional(before.StandardID, standardPatchID) {
			patch.StandardID, standardPatchID = nil, nil
		}
		standardMoves = patch.StandardID != nil
		// A system event rule's standard binding reaches the systems built
		// to its standard, so the move takes its old and new standards' rows
		// FOR SHARE before its own row: a binding written on either waits
		// for the move, or the move for it, and neither marks or settles by
		// a picture the other is changing (evaluateSystemRules' lock order).
		if standardMoves {
			if err := lockStandardRows(ctx, tx, "share", nullText(before.StandardID), nullText(standardPatchID)); err != nil {
				return nil, err
			}
		}
	}
	// Moving onto a standard that declares a name the system declares itself
	// would make the name mean two slots here (#503, ADR-0503). Judged only on
	// an actual move, so an unrelated edit that resends the current standard
	// is never refused over a collision written before the rule.
	if standardPatchID != nil {
		if err := standardMoveCollision(ctx, tx, before.ID, before.Name, *standardPatchID); err != nil {
			return nil, err
		}
	}
	var systemTypePatchID *string
	if patch.SystemTypeID != nil && *patch.SystemTypeID != "" {
		var tid string
		if err := tx.QueryRow(ctx, `select id from `+refRows("system_type", *patch.SystemTypeID)+` system_type where `+catalogRefCol(*patch.SystemTypeID)+` = $1`, *patch.SystemTypeID).Scan(&tid); err != nil {
			return nil, ErrUnknownSystemType
		}
		systemTypePatchID = &tid
	}
	// The platform system keeps its type and takes no standard; no other
	// system takes the platform type (#1625). Its label stays the operator's.
	if platform, err := isPlatformSystem(ctx, tx, before.ID); err != nil {
		return nil, err
	} else if platform {
		if patch.StandardID != nil || (patch.SystemTypeID != nil && !sameOptional(before.SystemTypeID, systemTypePatchID)) {
			return nil, ErrPlatformSystemReserved
		}
	} else if systemTypePatchID != nil {
		if err := refusePlatformType(ctx, tx, *systemTypePatchID); err != nil {
			return nil, err
		}
	}
	// A reclassify that leaves the system still platform-named (#686) may no
	// longer fit its old stem: a "board-meeting" reclassified as a teaching room needs
	// the teaching stem, not the one it was minted from. before.NameGenerated
	// is the read of record; an operator-typed name (RenameSystem clears the
	// flag forever) is never touched by a reclassify. Computed before the write
	// so the name, the ordinal and the classification all land in one UPDATE
	// and one audit image.
	//
	// Un-classifying (an explicit empty string) reaches the generator with no
	// type and is refused there, by the generator rather than by a branch here:
	// a platform-owned name has no source once the type is gone, and silently
	// keeping the name while quietly handing back the pen would be a change of
	// ownership nobody asked for. :rename claims the name first, and then the
	// unclassify goes through.
	//
	// The guard is the STEM the mint reads actually moving, not the field being
	// present in the patch and not the classification id changing either, and
	// both halves of that are load-bearing rather than tidy. The console sends
	// system_type_id on every save (web/src/pages/Systems.tsx keys it always, so
	// an unclassify can clear), so a presence test re-mints on an edit to the
	// label alone; and an id test re-mints on a reclassify between two
	// types that inherit ONE stem from a shared ancestor, which the mint cannot
	// tell apart because it never reads the id (#706). With a lower ordinal
	// freed in the meantime by a rename, either re-mint MOVES THE NAME:
	// "board-meeting-2" becomes "board-meeting" under system:update, with no rename
	// asked for and possibly no system:rename grant held. The mint reads the
	// stem and the bucket, and neither of those patches changes either, which is
	// the derivation ADR-0101 records. systemTypeStemMoved is the system-tier
	// twin of the component tier's productStemMoved, so both tiers now spell one
	// rule over their own path to a stem.
	var (
		namePatch    *string
		ordinalPatch *int
	)
	if patch.SystemTypeID != nil && before.NameGenerated {
		moved, err := systemTypeStemMoved(ctx, tx, before.SystemTypeID, systemTypePatchID)
		if err != nil {
			return nil, err
		}
		if moved {
			newName, newOrdinal, err := generateNameForSystemType(ctx, tx, systemTypePatchID, before.ParentID, before.LocationID, &before.ID)
			if err != nil {
				return nil, err
			}
			namePatch, ordinalPatch = &newName, &newOrdinal
		}
	}
	setLabel, labelVal := labelPatch(patch.Label)
	after, err := scanSystem(tx.QueryRow(ctx, `
		update system set
			name    = coalesce($8, name),
			ordinal = coalesce($9::integer, ordinal),
			-- Two parameters rather than one overloaded: $10 says whether the
			-- caller named the field, $2 is the value, and an empty or
			-- whitespace-only value is already SQL NULL by the time it gets here
			-- (labelOrNull, ADR-0118). Typing a label takes the pen ($7),
			-- clearing it hands the pen back (#682).
			label = case when $10::boolean then $2 else label end,
			label_generated = $7,
			-- standard_id follows the house patch convention: a nil field is left
			-- unchanged, and a provided empty string CLEARS the column, which is how a
			-- classified system is converted back to a one-off. coalesce alone cannot
			-- express the difference between "omitted" and "clear".
			standard_id  = case
				when $3::text is null then standard_id
				when $3 = '' then null
				else $4::uuid
			end,
			-- system_type_id, same three states: omitted leaves the classification
			-- alone, "" un-classifies the system (legal while the column is
			-- nullable), a ref reclassifies it.
			system_type_id = case
				when $5::text is null then system_type_id
				when $5 = '' then null
				else $6::uuid
			end,
			updated_at   = now()
		where id = $1
		returning `+systemCols,
		before.ID, labelVal, patch.StandardID, standardPatchID, patch.SystemTypeID, systemTypePatchID,
		labelPen(before.LabelGenerated, patch.Label), namePatch, ordinalPatch, setLabel))
	if err != nil {
		return nil, mapSystemWriteErr(err)
	}
	// A reclassify changes the standard and system_type facts a rule reads, and
	// clearing the label hands the pen back; both are settled by now, so the
	// stamp runs before the audit image is taken (#682).
	if after, err = p.stampSystemLabel(ctx, tx, after); err != nil {
		return nil, err
	}
	// A system's TYPE is a fact its member components read (.SystemTypeLabel,
	// #685), so a reclassify stales every one of them. Bounded by the system's
	// own membership rather than by the fleet, which is why it cascades here
	// instead of waiting for the recompute verb. The label lock is taken before
	// any health lock below, the fixed order that keeps the two from
	// deadlocking (see label_recompute.go).
	if !sameOptional(before.SystemTypeID, after.SystemTypeID) {
		if err := p.cascadeSystemMemberLabels(ctx, tx, after.ID); err != nil {
			return nil, err
		}
	}
	if err := writeAuditRes(ctx, tx, actorID, "update", "system", after.ID, before, after); err != nil {
		return nil, err
	}
	// A standard move swaps the system's inherited slots, so its staffing is
	// carried onto the slots that still exist and released from the rest
	// (#506, ADR-0506), before the recompute below reads it. The update above
	// holds the system's row, which is what keeps a staffing write out until
	// this commits.
	if standardMoves {
		if err := p.carryStaffing(ctx, tx, actorID, after.ID, after.Name, after.StandardID); err != nil {
			return nil, err
		}
		// What the new standard asks a service for is filled by the links the
		// system already has (#3756). A slot of its own asked before the move.
		if err := p.fillFromLinks(ctx, tx, actorID, []string{after.ID}, func(s *openSlot) bool { return s.inherited }); err != nil {
			return nil, err
		}
	}
	// Detected against the before-image the update already loaded rather than
	// against the patch (a patch that sets a field to what it already held
	// changes nothing).
	// A retype moves the system in or out of rules' selectors, a new standard
	// moves its slots and members: either way its calc rules recompute.
	if !sameOptional(before.SystemTypeID, after.SystemTypeID) || standardMoves {
		// Its standard rules read its members and slots (#3207).
		if err := p.markSystemsChanged(ctx, tx, after.ID); err != nil {
			return nil, err
		}
		if err := markSystemCalcRules(ctx, tx, after.ID); err != nil {
			return nil, err
		}
	}
	if standardMoves {
		// after.ID, not after.Name: see CreateSystem's comment on the same
		// shape. A rename in the same patch (not possible today, but the
		// principle holds) would make this doubly wrong if it read the name.
		if err := p.recomputeMovedSystem(ctx, tx, after.ID); err != nil {
			return nil, err
		}
	}
	if err := commitWrite(ctx, tx); err != nil {
		return nil, fmt.Errorf("storage: commit update system: %w", err)
	}
	return after, nil
}

// resolveStandardPatch resolves a patch's standard reference to the standard's
// id: nil for an omitted field and for an explicit clear (the empty string, a
// one-off system), ErrUnknownStandard for a reference nothing matches.
func resolveStandardPatch(ctx context.Context, q querier, ref *string) (*string, error) {
	if ref == nil || *ref == "" {
		return nil, nil
	}
	var id string
	if err := q.QueryRow(ctx, `select id from `+refRows("standard", *ref)+` standard where `+catalogRefCol(*ref)+` = $1`, *ref).Scan(&id); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrUnknownStandard
		}
		return nil, fmt.Errorf("storage: resolve standard %s: %w", *ref, err)
	}
	return &id, nil
}

// RenameSystem moves a system's name, scoped exactly as UpdateSystem is (the same
// read-then-action split, so an unreadable target is a non-disclosing not-found and
// a readable-but-unactionable one is forbidden).
//
// Separate from the patch because a rename is a separate act: it breaks the
// references an operator stored outside this system. Nothing inside breaks (every
// arc holds the uuid), which is also why the audit row keys on that uuid rather
// than on the name it just moved.
//
// Health is not recomputed: its records address their owner by id, so the history
// follows the row without being touched, and no verdict depends on a name.
//
// name_generated is always cleared to false here, whether or not it was already
// (#686, the rule component's rename has followed since #627): an operator who
// types a specific name is claiming the pen, and a rename is the one act whose
// entire point is an operator-chosen name. A later move or reclassify then
// leaves this name alone; :resetName is how an operator hands the pen back.
//
// ordinal goes to NULL in the same statement. The platform allocated a number
// for a name that no longer exists, and there is no number it owns for the one
// the operator chose, whatever digits that name happens to contain.
func (p *PG) RenameSystem(ctx context.Context, actorID, name, newName string, read, action scope.Set, validateOnly bool) (*System, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin rename system: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	before, err := p.resolveSystemForAction(ctx, tx, name, read, action)
	if err != nil {
		return nil, err
	}
	// The platform system keeps its reserved name and stays unplaced (#1625).
	if err := refusePlatformSystem(ctx, tx, before.ID); err != nil {
		return nil, err
	}
	if err := ValidateName("system", newName); err != nil {
		return nil, err
	}
	after, err := scanSystem(tx.QueryRow(ctx,
		`update system set name = $2, name_generated = false, ordinal = null, updated_at = now() where id = $1 returning `+systemCols,
		before.ID, newName))
	if err != nil {
		return nil, mapSystemWriteErr(err)
	}
	// .Name is a fact a rule can read, so a platform-owned label follows the
	// rename (#682), and so is the ordinal this write just cleared (#686).
	if after, err = p.stampSystemLabel(ctx, tx, after); err != nil {
		return nil, err
	}
	if err := writeAuditRes(ctx, tx, actorID, "rename", "system", after.ID, before, after); err != nil {
		return nil, err
	}
	// validateOnly is the dry run (:rename validate_only): every check above,
	// the unique index included, has run against the real rows, and the
	// deferred rollback writes nothing, audit row and outpost notice included.
	if validateOnly {
		return after, nil
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit rename system: %w", err)
	}
	return after, nil
}

// ResetSystemName hands the pen back to the platform (#686), the system-tier
// twin of ResetComponentName: it regenerates the name from the system's CURRENT
// type and placement, the exact rule a nameless create applies, and marks the
// result name_generated again, recording the ordinal it was minted from. It
// does not matter whether the name was already platform-owned or an operator
// had typed one: either way the answer is a fresh mint. Scoped exactly as
// RenameSystem (the same read-then-action split), because it is the same act
// from the permission's point of view: it changes the name, gated by
// system:rename, no new token.
//
// An unclassified system is refused (ErrSystemTypeRequiredForName -> 422)
// rather than left half-reset: there is no stem to mint from, and a reset that
// silently kept the operator's name while claiming the pen would be a lie about
// who owns the field.
//
// The audit verb is "reset", distinct from "rename": the row records what
// actually happened (the platform picked the name, not the caller), the same
// reasoning that gave move its own verb apart from update.
func (p *PG) ResetSystemName(ctx context.Context, actorID, name string, read, action scope.Set) (*System, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin reset system name: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	before, err := p.resolveSystemForAction(ctx, tx, name, read, action)
	if err != nil {
		return nil, err
	}
	// The platform system keeps its reserved name and stays unplaced (#1625).
	if err := refusePlatformSystem(ctx, tx, before.ID); err != nil {
		return nil, err
	}
	newName, newOrdinal, err := generateNameForSystemType(ctx, tx, before.SystemTypeID, before.ParentID, before.LocationID, &before.ID)
	if err != nil {
		return nil, err
	}
	after, err := scanSystem(tx.QueryRow(ctx,
		`update system set name = $2, name_generated = true, ordinal = $3, updated_at = now() where id = $1 returning `+systemCols,
		before.ID, newName, newOrdinal))
	if err != nil {
		return nil, mapSystemWriteErr(err)
	}
	// Same pair as a rename, in the other direction: a fresh name and a freshly
	// allocated ordinal, both facts a rule reads, so a platform-owned label
	// follows (#682).
	if after, err = p.stampSystemLabel(ctx, tx, after); err != nil {
		return nil, err
	}
	if err := writeAuditRes(ctx, tx, actorID, "reset", "system", after.ID, before, after); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit reset system name: %w", err)
	}
	return after, nil
}

// MoveSystem relocates and/or reparents a system by name, the same three-way
// scope split as UpdateSystem, in its own transaction with its own DISTINCT
// audit verb ("move", not "update"). Its own act, not a PATCH field (#627 Task
// 13), for the reason the ADR states: a PATCH that cleared parent_id lifted a
// row out of every subtree scope with no check, while creating the same root
// requires an all-scoped grant. Clearing ParentName to root here now requires
// action.All (mirroring CreateSystem's own root check), the guard the old
// UpdateSystem never had.
//
// The cycle guard and the resolveScopedRef ambiguity-inside-scope ordering
// (ruling 2, #627) both carry over unchanged from the old UpdateSystem
// reparent branch: dropping them here, rather than moving them, would delete
// the only entry point for a system reparent and make the guard unreachable.
//
// Health: a reparent (moving within the system tree) does not move health, as
// before (the rollup runs system -> location, not through the system tree). A
// relocate (a location change) DOES still recompute, both ends, exactly as
// UpdateSystem's old combined patch did: TestHealthMovesOnRelocation is the
// proof this is load-bearing, not incidental, so "a placement move never
// recomputes health" (true for every component move, and for a system
// reparent) does NOT generalize to a system's own location field, which the
// health rollup depends on directly.
//
// A move changes what the system, its subtree and their primary members
// resolve their variables to, so it evaluates them again as a variable write
// does (ownersMoved, #3255), retried whole on a deadlock abort.
func (p *PG) MoveSystem(ctx context.Context, actorID, name string, move SystemMove, read, action, locationRead scope.Set) (*System, error) {
	ctx = placeRightsGiven(ctx, read, action, locationRead)
	return retryDeadlock(ctx, func() (*System, error) {
		return p.moveSystemOnce(ctx, actorID, name, move, read, action, locationRead)
	})
}

// moveSystemOnce is one attempt at MoveSystem's transaction.
func (p *PG) moveSystemOnce(ctx context.Context, actorID, name string, move SystemMove, read, action, locationRead scope.Set) (*System, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin move system: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// A move under a service that matches gives it this system and the
	// components in it with no location of their own (#3760): the placement
	// lock holds every other move still until this one has been checked.
	if err := lockPlacementWrite(ctx, tx); err != nil {
		return nil, err
	}

	before, err := p.resolveSystemForAction(ctx, tx, name, read, action)
	if err != nil {
		return nil, err
	}
	matchedBefore, err := servicesOverSystem(ctx, tx, before.ID)
	if err != nil {
		return nil, err
	}
	// The platform system keeps its reserved name and stays unplaced (#1625).
	if err := refusePlatformSystem(ctx, tx, before.ID); err != nil {
		return nil, err
	}
	// The location arrives as a name and the column holds an id, so the three-state
	// value is resolved before the statement: nil stays nil (unchanged), "" stays ""
	// (clear), and a named location becomes its id.
	locationPatch := move.LocationName
	if move.LocationName != nil && *move.LocationName != "" {
		// resolvePlacementRef, exactly as the create binds it (#700): the
		// destination is cross-tier, so action (resolved for "system") can never
		// match it, and the stamp below re-renders this system's label from the
		// DESTINATION's, so a relocate hands back a location's label the same
		// way a create into it does. The caller's location:read scope is what
		// decides whether it may.
		loc, err := resolvePlacementRef(ctx, tx, locationConfig, *move.LocationName, locationRead)
		if err != nil {
			return nil, err // ErrLocationNotFound -> mapped to 422 by the API
		}
		locationPatch = &loc.ID
	}
	// A move INTO a location takes the label lock before it writes (#2552): the
	// foreign key's KEY SHARE on the location does not conflict with a relabel's
	// NO KEY UPDATE, so without it the stamp below could read the location's
	// pre-edit label while the cascade's scan snapshot predates this row.
	// Queued behind the cascade, the stamp reads the committed label; ahead of it,
	// the cascade's scan sees the row. Taken before this transaction locks any
	// row, so it closes no cycle with a cascade (see Locking in label_recompute.go).
	if locationPatch != nil && *locationPatch != "" {
		if err := lockLabelRecompute(ctx, tx); err != nil {
			return nil, err
		}
	}
	// The parent is a reparent within the system tree: resolve within the
	// caller's action scope (resolveSystemParent, the create's own split),
	// which requires the new parent inside that scope, judges ambiguity inside
	// it too, and refuses a parent outside read as if it did not exist; then
	// cycle-guard against moving the system under itself or a descendant. nil
	// leaves the parent untouched.
	parentPatch := move.ParentName
	if move.ParentName != nil {
		if *move.ParentName == "" {
			// Clearing to root: the same authorization CreateSystem already
			// enforces for a root system. The old UpdateSystem patch let ANY
			// action-scoped (not necessarily all-scoped) caller clear parent_id
			// to NULL, lifting the system out of every subtree scope with no
			// check at all; this closes that gap.
			if !action.All {
				return nil, ErrSystemForbidden
			}
		} else {
			parent, err := resolveSystemParent(ctx, tx, *move.ParentName, read, action)
			if err != nil {
				return nil, err
			}
			if err := refusePlatformSystem(ctx, tx, parent.ID); err != nil {
				return nil, err
			}
			descendant, err := p.systemIsDescendant(ctx, tx, before.ID, parent.ID)
			if err != nil {
				return nil, err
			}
			if descendant {
				return nil, ErrSystemCycle
			}
			parentPatch = &parent.ID
		}
	}
	// A still-platform-owned name (#686) is scoped to the OLD placement's
	// siblings; a move changes that bucket, so the ordinal (and with it whether
	// the ordinal appears at all, since the first of a stem in a bucket is
	// bare) may no longer be what a fresh generate would pick. The type does
	// not change on a move, so in the common case only the ordinal shifts, but
	// the stem is re-resolved from before.SystemTypeID's chain anyway: one
	// rule, no special case. An operator-typed name is left exactly where the
	// operator put it.
	//
	// effLocationID/effParentID decode the same three-state patches the UPDATE's
	// own CASE expressions apply (nil unchanged, "" clear, else set), computed
	// here in Go because the generator needs the DESTINATION bucket to scan
	// siblings in, not the placement the row reads right now.
	//
	// The guard is the BUCKET actually moving, not merely the row being
	// platform-named, and it is the reclassify defect ADR-0101 records wearing
	// the other verb's clothes: a :move that re-states the placement the system
	// already has (the console's shape, and this verb's own documented no-op
	// when neither field is supplied) changes no input to the mint, and
	// re-minting anyway MOVES the name whenever a lower ordinal was freed in the
	// meantime, with no rename requested and possibly no system:rename grant
	// held. The comparison is on the bucket rather than on the two pointers
	// because a parent WINS over a location: relocating a parented system leaves
	// it in the same parent bucket, so its name must not move either.
	var (
		namePatch    *string
		ordinalPatch *int
	)
	if before.NameGenerated {
		effLocationID := before.LocationID
		if locationPatch != nil {
			if *locationPatch == "" {
				effLocationID = nil
			} else {
				v := *locationPatch
				effLocationID = &v
			}
		}
		effParentID := before.ParentID
		if parentPatch != nil {
			if *parentPatch == "" {
				effParentID = nil
			} else {
				v := *parentPatch
				effParentID = &v
			}
		}
		from := systemNameScope(before.ParentID, before.LocationID)
		to := systemNameScope(effParentID, effLocationID)
		if from.bucket != to.bucket {
			newName, newOrdinal, err := generateNameForSystemType(ctx, tx, before.SystemTypeID, effParentID, effLocationID, &before.ID)
			if err != nil {
				return nil, err
			}
			namePatch, ordinalPatch = &newName, &newOrdinal
		}
	}
	if locationPatch != nil || (parentPatch != nil && before.LocationID == nil) {
		// The components that take their place from it move too.
		if err := refuseSharedAlong(ctx, tx, func() ([]string, []string, error) { return systemBrings(ctx, tx, before.ID) }); err != nil {
			return nil, err
		}
	}
	watch, err := watchPlaces(ctx, tx, systemTable, before.ID)
	if err != nil {
		return nil, err
	}
	after, err := scanSystem(tx.QueryRow(ctx, `
		update system set
			name        = coalesce($4, name),
			-- The number the new name was minted from, recorded with it: a move
			-- changes the bucket, so the old bucket's ordinal is no more true of
			-- the row than the old name was.
			ordinal     = coalesce($5::integer, ordinal),
			location_id = case
				when $2::text is null then location_id
				when $2 = '' then null
				else $2::uuid
			end,
			parent_id   = case
				when $3::text is null then parent_id
				when $3 = '' then null
				else $3::uuid
			end,
			updated_at  = now()
		where id = $1
		returning `+systemCols,
		before.ID, locationPatch, parentPatch, namePatch, ordinalPatch))
	if err != nil {
		return nil, mapSystemWriteErr(err)
	}
	matchedAfter, err := servicesOverSystem(ctx, tx, after.ID)
	if err != nil {
		return nil, err
	}
	if err := guardMatchedMove(ctx, tx, matchedBefore, matchedAfter, func() ([]string, []string, error) {
		return systemBrings(ctx, tx, after.ID)
	}, move.Match); err != nil {
		return nil, err
	}
	if err := watch.gained(ctx, tx); err != nil {
		return nil, err
	}
	if err := requireRightAtNewPlace(ctx, tx, systemTable, after.ID, locationPatch, action); err != nil {
		return nil, err
	}
	// A relocate changes .LocationLabel, which a rule reads (#685). This was
	// the one write path on these three tiers that stamped no label at all,
	// correctly so while a system's map carried nothing a move could touch; the
	// placement key is what made it a write path.
	if after, err = p.stampSystemLabel(ctx, tx, after); err != nil {
		return nil, err
	}
	// The place it left and the place it joined each recount (#872).
	if !sameOptional(before.LocationID, after.LocationID) {
		var places []string
		for _, l := range []*string{before.LocationID, after.LocationID} {
			if l != nil {
				places = append(places, *l)
			}
		}
		if err := p.cascadeSiblingSystemLabels(ctx, tx, places...); err != nil {
			return nil, err
		}
		if after, err = p.stampSystemLabel(ctx, tx, after); err != nil {
			return nil, err
		}
	}
	// The rules read again below can move health, and so does the move itself:
	// one recompute at the end, over both, so the health locks are taken once
	// in their order (#3489).
	hctx, deferred := deferHealth(ctx)
	if !sameOptional(before.ParentID, after.ParentID) || !sameOptional(before.LocationID, after.LocationID) {
		if err := p.ownersMoved(hctx, tx, nil, []string{after.ID}); err != nil {
			return nil, err
		}
	}
	if err := writeAuditRes(ctx, tx, actorID, "move", "system", after.ID, before, after); err != nil {
		return nil, err
	}
	// The location moves the system's contribution from one rollup to another,
	// so BOTH are recomputed: the one it left may have just improved. See the
	// doc comment above for why this survives the "a move never recomputes
	// health" invariant that holds everywhere else.
	if movedLocation := !sameOptional(before.LocationID, after.LocationID); movedLocation {
		var left []string
		if before.LocationID != nil {
			// The id is already in hand; no lookup needed at all (see
			// systemConfig.afterDelete for the same shape).
			left = append(left, *before.LocationID)
		}
		if err := p.recomputeMovedSystem(hctx, tx, after.ID, left...); err != nil {
			return nil, err
		}
	}
	if err := deferred.flush(ctx, p, tx); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit move system: %w", err)
	}
	return after, nil
}

// DeleteSystem removes a system, same three-way split, refused while it has
// child systems (the occupancy rule; member-component re-home is deferred).
func (p *PG) DeleteSystem(ctx context.Context, actorID, name string, read, action scope.Set) error {
	// Its variables go with it, re-evaluating what they reached, which can
	// cross a batch's locks: retried whole on a deadlock abort.
	ctx = placeRightsGiven(ctx, read, action)
	// The connections only this system claims end with it (#3809), in the
	// same transaction, and their ports are judged again once it commits.
	ended, err := retryDeadlock(ctx, func() ([]Relationship, error) {
		var ended []Relationship
		cfg := systemConfig
		cfg.beforeDelete = func(ctx context.Context, p *PG, tx pgx.Tx, actorID string, before *System) error {
			if err := systemConfig.beforeDelete(ctx, p, tx, actorID, before); err != nil {
				return err
			}
			var err error
			ended, err = releaseSystemClaims(ctx, tx, actorID, before.ID)
			return err
		}
		err := scopedDelete(ctx, p, cfg, actorID, name, read, action)
		return ended, err
	})
	if err != nil {
		return err
	}
	for i := range ended {
		p.rejudgePortRules(ctx, &ended[i])
	}
	return nil
}

func (p *PG) resolveSystemForAction(ctx context.Context, q querier, name string, read, action scope.Set) (*System, error) {
	return resolveScoped(ctx, q, systemConfig, name, read, action)
}

// SystemNameTaken reports whether name is already used within the placement a
// create would actually land in (#627: the unique constraint is scoped to
// placement, not global). parentRef wins over locationRef, mirroring
// CreateSystem's own placement resolution: a parent makes it a child
// (system_parent_name_key), no parent but a location makes it a room-level
// system (system_location_name_key), and neither is the unplaced/root bucket
// (system_orphan_name_key). Gated at the API by system:update. The parent
// resolves within read (system:read) and the location within locationRead,
// while availability stays bucket-wide; see ComponentNameTaken (#3008).
func (p *PG) SystemNameTaken(ctx context.Context, name string, parentRef, locationRef *string, read, locationRead scope.Set) (bool, error) {
	var exists bool
	switch {
	case parentRef != nil && *parentRef != "":
		parent, err := resolvePlacementRef(ctx, p.pool, systemConfig, *parentRef, read)
		if err != nil {
			return false, err
		}
		if err := p.pool.QueryRow(ctx, `select exists(select 1 from system where parent_id = $1 and name = $2)`, parent.ID, name).Scan(&exists); err != nil {
			return false, fmt.Errorf("storage: system name taken: %w", err)
		}
	case locationRef != nil && *locationRef != "":
		loc, err := resolvePlacementRef(ctx, p.pool, locationConfig, *locationRef, locationRead)
		if err != nil {
			return false, err
		}
		if err := p.pool.QueryRow(ctx, `select exists(select 1 from system where parent_id is null and location_id = $1 and name = $2)`, loc.ID, name).Scan(&exists); err != nil {
			return false, fmt.Errorf("storage: system name taken: %w", err)
		}
	default:
		if err := p.pool.QueryRow(ctx, `select exists(select 1 from system where parent_id is null and location_id is null and name = $1)`, name).Scan(&exists); err != nil {
			return false, fmt.Errorf("storage: system name taken: %w", err)
		}
	}
	return exists, nil
}

func mapSystemWriteErr(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			switch pgErr.ConstraintName {
			case idxSystemParentName:
				return ErrSystemExistsUnderParent
			case idxSystemLocationName:
				return ErrSystemExistsInLocation
			case idxSystemOrphanName:
				return ErrSystemExistsUnplaced
			}
			return ErrSystemExists
		case "23503":
			switch pgErr.ConstraintName {
			// The standard FK keeps its original constraint name through the
			// system_type -> standard_id column rename (Postgres renames the column,
			// not the constraint), so both names are the same reference; a future
			// schema squash would emit the standard_id one.
			case "system_system_type_fkey", "system_standard_id_fkey":
				return ErrUnknownStandard
			// NOT the same constraint as the two above, despite how it reads:
			// those name the STANDARD foreign key (system_type was the old
			// column name for standard_id, ADR-0048), while this one names the
			// system_type catalog that came back as its own table (ADR-0096).
			// The _id_ makes them distinct strings, which is why the reuse is
			// safe at the schema level; it is only the prose that collides.
			case "system_system_type_id_fkey":
				return ErrUnknownSystemType
			case "system_location_id_fkey":
				// The located-at location was removed between resolve and insert
				// (a race); report it like the resolve-time miss (422).
				return ErrLocationNotFound
			}
		}
	}
	return fmt.Errorf("storage: system write: %w", err)
}

// mapPatchValue renders the map patch for the SQL CASE: nil becomes SQL null
// (the CASE ignores it anyway), a value passes through as its raw JSON.
func mapPatchValue(m *json.RawMessage) any {
	if m == nil {
		return nil
	}
	return string(*m)
}
