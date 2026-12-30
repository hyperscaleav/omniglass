package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// User groups: a group holds role x scope grants that its members inherit,
// so an admin assigns access to a team once instead of per user. Membership is
// static (an explicit join) and flat (a group does not contain groups). A group
// grant lives in the same user_grant table as a direct grant (keyed by
// group_id instead of user_id); the grant loader unions them into a
// member's pr.Grants, so inheritance needs no change to flatten or scope
// resolution. Managing groups is all-scope admin work, like the user
// directory, so these require an all-scope grant (checked here, gated by a
// user_group capability on the route).

// ErrGroupNotFound is returned when no group has the given id.
var ErrGroupNotFound = errors.New("storage: group not found")

// ErrGroupGrantsExceed is returned when the group carries a grant whose rights the
// caller does not hold (admitToGroup).
var ErrGroupGrantsExceed = errors.New("storage: the group's grants exceed the caller's")

// ErrGroupExists is returned when a group name is already taken.
var ErrGroupExists = errors.New("storage: group name already exists")

// Group is a named set of users that share inherited grants.
type Group struct {
	ID          string
	Name        string
	Label       string
	Description string
	CreatedAt   time.Time
	UpdatedAt   time.Time
	// MemberCount and GrantCount are populated by the list/get reads (0 from create
	// and update, which return the fresh row before any membership or grants), so a
	// list surface can show a group's size and reach without a per-row fetch.
	MemberCount int
	GrantCount  int
}

// GroupSpec is the input to create a group.
type GroupSpec struct {
	Name        string
	Label       string
	Description string
}

// GroupPatch updates a group's presentational fields. There is deliberately no
// Name: a rename is RenameGroup, its own act under its own permission, because it
// breaks the references an operator stored outside this system.
type GroupPatch struct {
	Label       *string
	Description *string
}

// GroupMember is a lightweight view of a user in a group's roster: the two
// facts a roster shows, kept apart.
//
// Name is the user's IDENTIFIER, whichever kind it is (a person's username,
// a machine user's name, an outpost's name), resolved by userIdent.
// Label is the friendly string, which only a human has a column for and
// which is empty when nobody set one. The field that used to carry both is why
// #563 renamed `service.label`.
type GroupMember struct {
	UserID string
	Kind   string
	Name   string
	Label  string
	// Source is local (an admin added it) or idp (synced from an identity
	// provider's groups claim, #2363); Issuer names the provider of an idp row.
	Source string
	Issuer string
}

const groupCols = `id, name, coalesce(label, ''), coalesce(description, ''), created_at, updated_at`

// groupColsWithCounts adds the member and grant counts as correlated subqueries,
// aliasing the table `g`, for the list and get reads that display a group's size.
const groupColsWithCounts = `g.id, g.name, coalesce(g.label, ''), coalesce(g.description, ''), g.created_at, g.updated_at,
	(select count(*) from user_group_member m where m.group_id = g.id),
	(select count(*) from user_grant pg where pg.group_id = g.id)`

func scanGroupFull(row interface{ Scan(...any) error }) (*Group, error) {
	var g Group
	if err := row.Scan(&g.ID, &g.Name, &g.Label, &g.Description, &g.CreatedAt, &g.UpdatedAt, &g.MemberCount, &g.GrantCount); err != nil {
		return nil, err
	}
	return &g, nil
}

func scanGroup(row interface{ Scan(...any) error }) (*Group, error) {
	var g Group
	if err := row.Scan(&g.ID, &g.Name, &g.Label, &g.Description, &g.CreatedAt, &g.UpdatedAt); err != nil {
		return nil, err
	}
	return &g, nil
}

// CreateGroup creates a user group, audited. Requires an all-scope grant. A
// duplicate name is ErrGroupExists.
func (p *PG) CreateGroup(ctx context.Context, actorID string, spec GroupSpec, action scope.Set) (*Group, error) {
	if !action.All {
		return nil, ErrUserForbidden
	}
	if err := ValidateName("user_group", spec.Name); err != nil {
		return nil, err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin create group: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	g, err := scanGroup(tx.QueryRow(ctx,
		`insert into user_group (name, label, description) values ($1, $2, $3) returning `+groupCols,
		spec.Name, labelOrNull(spec.Label), nullize(spec.Description)))
	if err != nil {
		return nil, mapGroupWriteErr(err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "create", "user_group", g.ID, nil, g); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit create group: %w", err)
	}
	return g, nil
}

// ListGroups returns every group, ordered by name. Requires an all-scope grant.
func (p *PG) ListGroups(ctx context.Context, read scope.Set) ([]Group, error) {
	if !read.All {
		return nil, ErrUserForbidden
	}
	rows, err := p.pool.Query(ctx, `select `+groupColsWithCounts+` from user_group g order by g.name`)
	if err != nil {
		return nil, fmt.Errorf("storage: list groups: %w", err)
	}
	defer rows.Close()
	out := []Group{}
	for rows.Next() {
		g, err := scanGroupFull(rows)
		if err != nil {
			return nil, fmt.Errorf("storage: scan group: %w", err)
		}
		out = append(out, *g)
	}
	return out, rows.Err()
}

// GetGroup resolves one group by reference, its uuid or its name (#1133).
// Requires an all-scope grant, checked before the reference is resolved; an
// unknown one is ErrGroupNotFound.
func (p *PG) GetGroup(ctx context.Context, ref string, read scope.Set) (*Group, error) {
	if !read.All {
		return nil, ErrUserForbidden
	}
	id, err := groupIDByRef(ctx, p.pool, ref)
	if err != nil {
		return nil, err
	}
	g, err := scanGroupFull(p.pool.QueryRow(ctx, `select `+groupColsWithCounts+` from user_group g where g.id = $1`, id))
	if err != nil {
		return nil, notFoundOr(err, ErrGroupNotFound)
	}
	return g, nil
}

// UpdateGroup patches a group's presentational fields, audited. An unknown id is
// ErrGroupNotFound.
func (p *PG) UpdateGroup(ctx context.Context, actorID, groupRef string, patch GroupPatch, action scope.Set) (*Group, error) {
	if !action.All {
		return nil, ErrUserForbidden
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin update group: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	groupID, err := groupIDByRef(ctx, tx, groupRef)
	if err != nil {
		return nil, err
	}

	before, err := scanGroup(tx.QueryRow(ctx, `select `+groupCols+` from user_group where id = $1 for update`, groupID))
	if err != nil {
		return nil, notFoundOr(err, ErrGroupNotFound)
	}
	display, desc := before.Label, before.Description
	if patch.Label != nil {
		display = *patch.Label
	}
	if patch.Description != nil {
		desc = *patch.Description
	}
	after, err := scanGroup(tx.QueryRow(ctx,
		`update user_group set label = $2, description = $3, updated_at = now() where id = $1 returning `+groupCols,
		groupID, labelOrNull(display), nullize(desc)))
	if err != nil {
		return nil, mapGroupWriteErr(err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "update", "user_group", groupID, before, after); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit update group: %w", err)
	}
	return after, nil
}

// RenameGroup moves a group's name, requiring the same all-scope grant UpdateGroup
// does (group management is all-scope admin work, like the user directory).
//
// Separate from the patch because a rename is a separate act: it breaks the
// references an operator stored outside this system. Nothing inside breaks, since
// membership and grants both key on the group's uuid, which is also why the audit
// row keys on that uuid rather than on the name it just moved.
func (p *PG) RenameGroup(ctx context.Context, actorID, groupRef, newName string, action scope.Set, validateOnly bool) (*Group, error) {
	if !action.All {
		return nil, ErrUserForbidden
	}
	if err := ValidateName("user_group", newName); err != nil {
		return nil, err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin rename group: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	groupID, err := groupIDByRef(ctx, tx, groupRef)
	if err != nil {
		return nil, err
	}

	before, err := scanGroup(tx.QueryRow(ctx, `select `+groupCols+` from user_group where id = $1 for update`, groupID))
	if err != nil {
		return nil, notFoundOr(err, ErrGroupNotFound)
	}
	after, err := scanGroup(tx.QueryRow(ctx,
		`update user_group set name = $2, updated_at = now() where id = $1 returning `+groupCols,
		before.ID, newName))
	if err != nil {
		return nil, mapGroupWriteErr(err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "rename", "user_group", after.ID, before, after); err != nil {
		return nil, err
	}
	if validateOnly {
		return after, nil // the dry run: checked against the real rows, rolled back
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit rename group: %w", err)
	}
	return after, nil
}

// DeleteGroup removes a group (and, by cascade, its memberships and group
// grants), audited. Requires an all-scope grant; an unknown id is
// ErrGroupNotFound.
func (p *PG) DeleteGroup(ctx context.Context, actorID, groupRef string, action scope.Set) error {
	if !action.All {
		return ErrUserForbidden
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin delete group: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	groupID, err := groupIDByRef(ctx, tx, groupRef)
	if err != nil {
		return err
	}

	before, err := scanGroup(tx.QueryRow(ctx, `select `+groupCols+` from user_group where id = $1`, groupID))
	if err != nil {
		return notFoundOr(err, ErrGroupNotFound)
	}
	// A notification target that notifies the group holds it (#1341): the
	// refusal names the target, as a bound secret's does.
	if err := boundTarget(ctx, tx, "user_group_id", groupID, "user group"); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `delete from user_group where id = $1`, groupID); err != nil {
		if isForeignKeyViolation(err) {
			if berr := boundTarget(ctx, p.pool, "user_group_id", groupID, "user group"); berr != nil {
				return berr
			}
		}
		return fmt.Errorf("storage: delete group: %w", err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "delete", "user_group", groupID, before, nil); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// AddGroupMember adds a user to a group, audited and idempotent (re-adding
// an existing member is a no-op). Requires an all-scope grant, checked before
// either reference resolves: the group by uuid or name, the user by uuid,
// username, or a machine user's name (#1133). covers checks the group's grants
// (admitToGroup); a group it refuses is ErrGroupGrantsExceed.
func (p *PG) AddGroupMember(ctx context.Context, actorID, groupRef, userRef string, action scope.Set, covers RoleCover) error {
	if !action.All {
		return ErrUserForbidden
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin add member: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	groupID, userID, err := p.memberRefs(ctx, tx, groupRef, userRef)
	if err != nil {
		return err
	}
	if err := admitToGroup(ctx, tx, groupID, covers); err != nil {
		return err
	}

	// An admin's add is a local membership. A row the provider brought (idp)
	// becomes local, so it stops following the provider; a local row is a
	// no-op (#2363).
	var prior struct {
		source string
		issuer *string
	}
	err = tx.QueryRow(ctx, `select source, issuer from user_group_member where group_id = $1 and user_id = $2 for update`,
		groupID, userID).Scan(&prior.source, &prior.issuer)
	switch {
	case err == nil && prior.source == MemberSourceLocal:
		return tx.Commit(ctx) // already a member: nothing changed, nothing to audit
	case err == nil:
		if _, err := tx.Exec(ctx, `update user_group_member set source = 'local', issuer = null where group_id = $1 and user_id = $2`,
			groupID, userID); err != nil {
			return fmt.Errorf("storage: make member local: %w", err)
		}
		old := groupMemberImage{GroupID: groupID, UserID: userID, Source: prior.source}
		if prior.issuer != nil {
			old.Issuer = *prior.issuer
		}
		if err := writeAuditRes(ctx, tx, actorID, "update", "user_group_member", groupID, old,
			groupMemberImage{GroupID: groupID, UserID: userID, Source: MemberSourceLocal}); err != nil {
			return err
		}
		return tx.Commit(ctx)
	case !errors.Is(err, pgx.ErrNoRows):
		return fmt.Errorf("storage: read member: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`insert into user_group_member (group_id, user_id) values ($1, $2)`, groupID, userID); err != nil {
		return mapMemberWriteErr(err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "create", "user_group_member", groupID, nil,
		groupMemberImage{GroupID: groupID, UserID: userID, Source: MemberSourceLocal}); err != nil {
		return err
	}
	if err := dropForeignLinksOfOwners(ctx, tx, actorID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// RemoveGroupMember removes a user from a group, audited. Requires an
// all-scope grant, checked before either reference resolves (as AddGroupMember).
// Removing a non-member is a no-op.
func (p *PG) RemoveGroupMember(ctx context.Context, actorID, groupRef, userRef string, action scope.Set) error {
	if !action.All {
		return ErrUserForbidden
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin remove member: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	groupID, userID, err := p.memberRefs(ctx, tx, groupRef, userRef)
	if err != nil {
		return err
	}

	old := groupMemberImage{GroupID: groupID, UserID: userID}
	var issuer *string
	err = tx.QueryRow(ctx, `delete from user_group_member where group_id = $1 and user_id = $2 returning source, issuer`,
		groupID, userID).Scan(&old.Source, &issuer)
	if errors.Is(err, pgx.ErrNoRows) {
		return tx.Commit(ctx)
	}
	if err != nil {
		return fmt.Errorf("storage: remove member: %w", err)
	}
	if issuer != nil {
		old.Issuer = *issuer
	}
	if err := writeAuditRes(ctx, tx, actorID, "delete", "user_group_member", groupID, old, nil); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ListGroupMembers returns the users in a group. Requires an all-scope grant.
func (p *PG) ListGroupMembers(ctx context.Context, groupRef string, read scope.Set) ([]GroupMember, error) {
	if !read.All {
		return nil, ErrUserForbidden
	}
	groupID, err := groupIDByRef(ctx, p.pool, groupRef)
	if err != nil {
		return nil, err
	}
	// A group can hold people and machine users, and a roster shows two
	// different facts about each: its NAME, the identifier that says which
	// user this is, and its label, the friendly string a human may
	// have been given and a machine user has no column for.
	//
	// This read used to return one field for both, `coalesce(h.label,
	// s.label, '')`, which crossed a friendly string and an identifier in one
	// fallback chain and is the clearest illustration of why #563 renamed that
	// column: written out after the rename it reads `coalesce(h.label,
	// s.name, '')`, and the mistake is on the page. The fix is not a better chain,
	// it is two columns, each meaning one thing, with the renderer choosing.
	//
	// The join shape, not the sub-select one: a roster has no LIMIT, and the
	// sub-selects cost 3011 buffer hits over 500 members where these joins cost
	// 15 (user_ident.go carries the measurement).
	rows, err := p.pool.Query(ctx,
		`select p.id, p.kind, `+userIdentJoinedCols("pi")+`, coalesce(h.label, ''), m.source, coalesce(m.issuer, '')
		   from user_group_member m
		   join users p on p.id = m.user_id
		   left join person h on h.user_id = p.id`+userIdentJoins("pi", "p.id")+`
		  where m.group_id = $1
		  order by coalesce(`+userIdentJoinedSQL("pi")+`, p.id::text)`, groupID)
	if err != nil {
		return nil, fmt.Errorf("storage: list members: %w", err)
	}
	defer rows.Close()
	out := []GroupMember{}
	for rows.Next() {
		var m GroupMember
		var username, serviceName, outpostName *string
		if err := rows.Scan(&m.UserID, &m.Kind, &username, &serviceName, &outpostName, &m.Label, &m.Source, &m.Issuer); err != nil {
			return nil, fmt.Errorf("storage: scan member: %w", err)
		}
		m.Name = userIdent(username, serviceName, outpostName)
		out = append(out, m)
	}
	return out, rows.Err()
}

// ListGroupsForUser returns the groups a user belongs to, for showing
// where inherited access comes from. Requires an all-scope grant.
func (p *PG) ListGroupsForUser(ctx context.Context, userID string, read scope.Set) ([]Group, error) {
	if !read.All {
		return nil, ErrUserForbidden
	}
	rows, err := p.pool.Query(ctx,
		`select `+groupColsPrefixed("g")+`
		   from user_group_member m join user_group g on g.id = m.group_id
		  where m.user_id = $1 order by g.name`, userID)
	if err != nil {
		return nil, fmt.Errorf("storage: list user groups: %w", err)
	}
	defer rows.Close()
	out := []Group{}
	for rows.Next() {
		g, err := scanGroup(rows)
		if err != nil {
			return nil, fmt.Errorf("storage: scan group: %w", err)
		}
		out = append(out, *g)
	}
	return out, rows.Err()
}

// CreateGroupGrant assigns a role x scope to a group, audited. Its members
// inherit it. Requires an all-scope grant; the escalation cover-check (a granter
// may not grant above its own tier) is applied by the API handler, as for a
// direct grant. Validation mirrors CreateGrant.
func (p *PG) CreateGroupGrant(ctx context.Context, actorID, groupRef string, spec GrantSpec, action scope.Set) (*Grant, error) {
	if !action.All {
		return nil, ErrUserForbidden
	}
	if spec.ScopeOp == "" {
		spec.ScopeOp = scope.OpSubtree
	}
	if spec.ScopeOp != scope.OpSubtree && spec.ScopeOp != scope.OpSubtreeExclRoot && spec.ScopeOp != scope.OpSelf {
		return nil, ErrBadScope
	}
	if spec.ScopeKind == "all" {
		spec.ScopeID = ""
		spec.ScopeOp = scope.OpSubtree
	} else if spec.ScopeID == "" {
		return nil, ErrBadScope
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin create group grant: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// Locked, so a mapping cannot land between the owner guard and the grant.
	groupID, err := lockGroup(ctx, tx, groupRef)
	if err != nil {
		return nil, err
	}

	if spec.ScopeKind != "all" {
		if spec.ScopeID, err = resolveScopeRoot(ctx, tx, spec.ScopeKind, spec.ScopeID); err != nil {
			return nil, err
		}
	}

	if err := refuseAmbiguousRole(ctx, tx, spec.Role); err != nil {
		return nil, err
	}
	var gid string
	err = tx.QueryRow(ctx,
		`insert into user_grant (group_id, role_id, scope_kind, scope_id, scope_op) values ($1, (select id from `+refRows("role", spec.Role)+` role where `+catalogRefCol(spec.Role)+` = $2), $3, $4, $5) returning id`,
		groupID, spec.Role, spec.ScopeKind, nullize(spec.ScopeID), spec.ScopeOp).Scan(&gid)
	if err != nil {
		return nil, mapGrantWriteErr(err)
	}
	// The owner guard's grant side (ADR-2361 point 4): a group an identity
	// provider's groups map into may not carry an owner grant, at any scope.
	var ownerOnMapped bool
	if err := tx.QueryRow(ctx, `select `+ownerGrantOnGroupSQL+` and exists (select 1 from user_group_idp_mapping where group_id = $1)`,
		groupID).Scan(&ownerOnMapped); err != nil {
		return nil, fmt.Errorf("storage: owner guard: %w", err)
	}
	if ownerOnMapped {
		return nil, ErrGroupMappingOwner
	}
	g := Grant{ID: gid, Role: spec.Role, ScopeKind: spec.ScopeKind, ScopeOp: spec.ScopeOp, GroupID: &groupID}
	if spec.ScopeID != "" {
		g.ScopeID = &spec.ScopeID
	}
	if err := writeAuditRes(ctx, tx, actorID, "create", "user_grant", gid, nil, g); err != nil {
		return nil, err
	}
	if err := dropForeignLinksOfOwners(ctx, tx, actorID); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit create group grant: %w", err)
	}
	return &g, nil
}

// RevokeGroupGrant deletes one grant from a group, audited. Requires an all-scope
// grant. An unknown grant (for that group) is ErrGrantNotFound.
func (p *PG) RevokeGroupGrant(ctx context.Context, actorID, groupRef, grantID string, action scope.Set) error {
	if !action.All {
		return ErrUserForbidden
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin revoke group grant: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	groupID, err := groupIDByRef(ctx, tx, groupRef)
	if err != nil {
		return err
	}

	var g Grant
	err = tx.QueryRow(ctx,
		`select id, (select name from role where id = user_grant.role_id), scope_kind, scope_id, scope_op from user_grant where id = $1 and group_id = $2`,
		grantID, groupID).Scan(&g.ID, &g.Role, &g.ScopeKind, &g.ScopeID, &g.ScopeOp)
	if err != nil {
		return notFoundOr(err, ErrGrantNotFound)
	}
	if _, err := tx.Exec(ctx, `delete from user_grant where id = $1`, grantID); err != nil {
		return fmt.Errorf("storage: delete group grant: %w", err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "delete", "user_grant", grantID, g, nil); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ListGroupGrants returns a group's grants. Requires an all-scope grant.
func (p *PG) ListGroupGrants(ctx context.Context, groupRef string, read scope.Set) ([]Grant, error) {
	if !read.All {
		return nil, ErrUserForbidden
	}
	groupID, err := groupIDByRef(ctx, p.pool, groupRef)
	if err != nil {
		return nil, err
	}
	rows, err := p.pool.Query(ctx,
		`select id, (select name from role where id = user_grant.role_id), scope_kind, scope_id, scope_op from user_grant where group_id = $1 order by created_at`, groupID)
	if err != nil {
		return nil, fmt.Errorf("storage: list group grants: %w", err)
	}
	defer rows.Close()
	out := []Grant{}
	for rows.Next() {
		var g Grant
		if err := rows.Scan(&g.ID, &g.Role, &g.ScopeKind, &g.ScopeID, &g.ScopeOp); err != nil {
			return nil, fmt.Errorf("storage: scan group grant: %w", err)
		}
		g.GroupID = &groupID
		out = append(out, g)
	}
	return out, rows.Err()
}

func groupColsPrefixed(a string) string {
	return a + ".id, " + a + ".name, coalesce(" + a + ".label, ''), coalesce(" + a + ".description, ''), " + a + ".created_at, " + a + ".updated_at"
}

// notFoundOr maps a no-rows result (or a malformed-uuid lookup, which identifies
// no row) to the given not-found error, and wraps anything else.
func notFoundOr(err error, nf error) error {
	var pgErr *pgconn.PgError
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return nf
	case errors.As(err, &pgErr) && pgErr.Code == "22P02": // malformed uuid text: no such row
		return nf
	default:
		return fmt.Errorf("storage: lookup: %w", err)
	}
}

// mapGroupWriteErr translates a duplicate group name into ErrGroupExists.
func mapGroupWriteErr(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return ErrGroupExists
	}
	return fmt.Errorf("storage: write group: %w", err)
}

// mapMemberWriteErr translates a foreign-key violation (unknown group or
// user) into ErrGroupNotFound / ErrUserNotFound.
func mapMemberWriteErr(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23503" {
		if pgErr.ConstraintName == "user_group_member_user_id_fkey" {
			return ErrUserNotFound
		}
		return ErrGroupNotFound
	}
	return fmt.Errorf("storage: add member: %w", err)
}

// RoleCover reports whether the caller holds the rights of every role named, each
// by its uuid. The API answers it (the caller's permissions are its to know); the
// gateway asks it inside the write it guards.
type RoleCover func(roleIDs []string) bool

// admitToGroup is the one check on who may put anyone in a group, by adding a
// member or by mapping a provider group: whoever does hands on every grant the
// group carries, so covers must hold for all their roles. It holds the group's
// row for the rest of the transaction, as a grant to the group does, so no grant
// lands between the check and the write.
func admitToGroup(ctx context.Context, tx pgx.Tx, groupID string, covers RoleCover) error {
	if _, err := lockGroup(ctx, tx, groupID); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `select distinct role_id::text from user_grant where group_id = $1`, groupID)
	if err != nil {
		return fmt.Errorf("storage: read group grants: %w", err)
	}
	roleIDs, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("storage: scan group grants: %w", err)
	}
	if !covers(roleIDs) {
		return ErrGroupGrantsExceed
	}
	return nil
}

// memberRefs resolves a membership write's two references: the group by uuid or
// name, the user by uuid, username or machine user name. Its callers run
// it after the all-scope check.
func (p *PG) memberRefs(ctx context.Context, q querier, groupRef, userRef string) (groupID, userID string, err error) {
	if groupID, err = groupIDByRef(ctx, q, groupRef); err != nil {
		return "", "", err
	}
	if userID, err = userIDByRef(ctx, q, userRef); err != nil {
		return "", "", err
	}
	return groupID, userID, nil
}
