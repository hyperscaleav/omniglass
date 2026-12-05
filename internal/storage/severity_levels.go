package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hyperscaleav/omniglass/internal/health"
	"github.com/hyperscaleav/omniglass/internal/scope"
)

// SeverityLevel is one named level of the severity catalog (#917,
// ADR-0050): an alarm and a rule name it, the console renders its label and
// color, and its rank compares it to the others (higher is more severe).
// Official levels ship with the boot seed and are read-only.
type SeverityLevel struct {
	ID    string
	Name  string
	Label string
	Color string
	Rank  int
	// HealthEffect is what an open alarm at this level does to its own
	// component: none, degraded or outage (#2558). Declared, never inferred
	// from rank.
	HealthEffect string
	Official     bool
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// SeverityLevelPatch carries an update's fields; nil is unchanged. A rename
// carries every alarm (and rule) naming the level with it.
type SeverityLevelPatch struct {
	Name  *string
	Label *string
	Color *string
	Rank  *int
	// HealthEffect, when set, changes what an open alarm at the level does to
	// its component; every component with such an alarm is recomputed.
	HealthEffect *string
}

// Severity level sentinels.
var (
	ErrSeverityLevelNotFound  = errors.New("storage: severity level not found")
	ErrSeverityLevelExists    = errors.New("storage: a severity level already has that name or rank")
	ErrSeverityLevelOfficial  = errors.New("storage: an official severity level is read-only")
	ErrSeverityLevelInvalid   = errors.New("storage: severity level is invalid")
	ErrSeverityLevelInUse     = errors.New("storage: severity level is in use by an alarm or an event rule")
	ErrSeverityLevelForbidden = errors.New("storage: writing a severity level needs an all-scope grant")
)

// SeverityColors is the palette a level's color is drawn from: the console
// maps each to a hue, so a level cannot name a color nothing renders.
var SeverityColors = map[string]bool{"gray": true, "blue": true, "green": true, "yellow": true, "orange": true, "red": true, "darkred": true}

func validateSeverityLevel(name, color string, rank int, effect string) error {
	if err := ValidateName("severity_level", name); err != nil {
		return fmt.Errorf("%w: %w", ErrSeverityLevelInvalid, err)
	}
	if !SeverityColors[color] {
		return fmt.Errorf("%w: color %q is not one of gray, blue, green, yellow, orange, red, darkred", ErrSeverityLevelInvalid, color)
	}
	if rank <= 0 {
		return fmt.Errorf("%w: rank must be positive", ErrSeverityLevelInvalid)
	}
	if !health.ValidEffect(effect) {
		return fmt.Errorf("%w: health_effect %q is not one of none, degraded, outage", ErrSeverityLevelInvalid, effect)
	}
	return nil
}

const severityLevelCols = `id, name, coalesce(label, ''), color, rank, health_effect, official, created_at, updated_at`

func scanSeverityLevel(row pgx.Row) (SeverityLevel, error) {
	var l SeverityLevel
	err := row.Scan(&l.ID, &l.Name, &l.Label, &l.Color, &l.Rank, &l.HealthEffect, &l.Official, &l.CreatedAt, &l.UpdatedAt)
	return l, err
}

// UpsertSeverityLevel installs an official level in the builtin namespace,
// authoritative over its own row only (the boot-seed bucket, #1431). An
// official level never takes over an operator's: one of the same name is left
// exactly as it is, and a rank a differently named operator level holds is
// refused, naming it, so a release that ships a new level in a gap an operator
// used stops the boot with what to change rather than silently overwriting or
// failing opaquely. Ranks under namespaces are settled with the search path
// (#1432).
func (p *PG) UpsertSeverityLevel(ctx context.Context, l SeverityLevel) error {
	if l.HealthEffect == "" {
		l.HealthEffect = health.DefaultEffect(l.Rank)
	}
	if err := validateSeverityLevel(l.Name, l.Color, l.Rank, l.HealthEffect); err != nil {
		return fmt.Errorf("storage: upsert severity level %q: %w", l.Name, err)
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin upsert severity level %q: %w", l.Name, err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var holder string
	err = tx.QueryRow(ctx, `select name from severity_level
		where rank = $2 and name <> $1 and not official limit 1`, l.Name, l.Rank).Scan(&holder)
	if err == nil {
		return fmt.Errorf("%w: the operator level %q holds the rank of the official level %q (rank %d); re-rank it",
			ErrSeverityLevelExists, holder, l.Name, l.Rank)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("storage: check severity level %q: %w", l.Name, err)
	}
	// The effect the row held before, to recompute the components behind a
	// change (an upgrade that declares info as none must not leave a
	// component stuck degraded).
	var before *string
	if err := tx.QueryRow(ctx, `select health_effect from severity_level where name = $1 and namespace = case when $2 then 'builtin' else 'local' end`,
		l.Name, l.Official).Scan(&before); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("storage: read severity level %q: %w", l.Name, err)
	}
	if _, err := tx.Exec(ctx, `insert into severity_level (namespace, name, label, color, rank, health_effect, official)
		values (case when $5 then 'builtin' else 'local' end, $1, $2, $3, $4, $6, $5)
		on conflict (name) do update set label = excluded.label, color = excluded.color,
			rank = excluded.rank, health_effect = excluded.health_effect, official = excluded.official, updated_at = now()
		where severity_level.namespace = excluded.namespace`,
		l.Name, labelOrNull(l.Label), l.Color, l.Rank, l.Official, l.HealthEffect); err != nil {
		if isUniqueViolation(err) {
			return fmt.Errorf("%w: another level holds rank %d", ErrSeverityLevelExists, l.Rank)
		}
		return fmt.Errorf("storage: upsert severity level %q: %w", l.Name, err)
	}
	if before != nil && *before != l.HealthEffect {
		if err := p.recomputeAtSeverityLevel(ctx, tx, l.Name); err != nil {
			return err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit upsert severity level %q: %w", l.Name, err)
	}
	return nil
}

// recomputeAtSeverityLevel recomputes the recorded health of every component
// with an open alarm at the level: health is recorded, not computed on read, so
// a change to what the level declares must move the components behind it in the
// same transaction.
func (p *PG) recomputeAtSeverityLevel(ctx context.Context, tx pgx.Tx, level string) error {
	// A component's alarm moves its component, a system's own (#3204) its
	// system directly.
	rows, err := tx.Query(ctx, `select distinct coalesce(component_id::text, ''), coalesce(system_id::text, '')
		from alarm where severity = $1 and cleared_at is null`, level)
	if err != nil {
		return fmt.Errorf("storage: components at severity level %q: %w", level, err)
	}
	var ids []string
	var systems []ownerRef
	for rows.Next() {
		var id, sys string
		if err := rows.Scan(&id, &sys); err != nil {
			rows.Close()
			return fmt.Errorf("storage: scan component at severity level: %w", err)
		}
		if sys != "" {
			systems = append(systems, ownerRef{ID: sys})
			continue
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		if err := p.RecomputeHealth(ctx, tx, id); err != nil {
			return fmt.Errorf("storage: recompute health after changing %q: %w", level, err)
		}
	}
	if len(systems) > 0 {
		if err := p.recomputeChain(ctx, tx, nil, systems, nil); err != nil {
			return fmt.Errorf("storage: recompute system health after changing %q: %w", level, err)
		}
	}
	return nil
}

// ListSeverityLevels lists the levels from least to most severe.
func (p *PG) ListSeverityLevels(ctx context.Context) ([]SeverityLevel, error) {
	rows, err := p.pool.Query(ctx, `select `+severityLevelCols+` from severity_level order by rank`)
	if err != nil {
		return nil, fmt.Errorf("storage: list severity levels: %w", err)
	}
	defer rows.Close()
	var out []SeverityLevel
	for rows.Next() {
		l, err := scanSeverityLevel(rows)
		if err != nil {
			return nil, fmt.Errorf("storage: scan severity level: %w", err)
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// GetSeverityLevel reads one level by name.
func (p *PG) GetSeverityLevel(ctx context.Context, name string) (*SeverityLevel, error) {
	l, err := scanSeverityLevel(p.pool.QueryRow(ctx, `select `+severityLevelCols+` from severity_level where name = $1`, name))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrSeverityLevelNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("storage: get severity level %q: %w", name, err)
	}
	return &l, nil
}

// CreateSeverityLevel adds an operator level, audited; it needs an all-scope
// create grant, since a level's rank moves health fleet-wide.
func (p *PG) CreateSeverityLevel(ctx context.Context, actorID string, l SeverityLevel, create scope.Set) (*SeverityLevel, error) {
	if !create.All {
		return nil, ErrSeverityLevelForbidden
	}
	if l.HealthEffect == "" {
		l.HealthEffect = health.DefaultEffect(l.Rank)
	}
	if err := validateSeverityLevel(l.Name, l.Color, l.Rank, l.HealthEffect); err != nil {
		return nil, err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin create severity level: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	created, err := scanSeverityLevel(tx.QueryRow(ctx, `insert into severity_level (name, label, color, rank, health_effect, official)
		values ($1, $2, $3, $4, $5, false) returning `+severityLevelCols, l.Name, labelOrNull(l.Label), l.Color, l.Rank, l.HealthEffect))
	if isUniqueViolation(err) {
		return nil, ErrSeverityLevelExists
	}
	if err != nil {
		return nil, fmt.Errorf("storage: insert severity level %q: %w", l.Name, err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "create", "severity_level", created.ID, nil, created); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit create severity level: %w", err)
	}
	return &created, nil
}

// lockMutableSeverityLevel reads a level for change under its row lock,
// refusing an official one.
func lockMutableSeverityLevel(ctx context.Context, tx pgx.Tx, name string) (SeverityLevel, error) {
	l, err := scanSeverityLevel(tx.QueryRow(ctx, `select `+severityLevelCols+` from severity_level where name = $1 for update`, name))
	if errors.Is(err, pgx.ErrNoRows) {
		return l, ErrSeverityLevelNotFound
	}
	if err != nil {
		return l, fmt.Errorf("storage: read severity level %q: %w", name, err)
	}
	if l.Official {
		return l, ErrSeverityLevelOfficial
	}
	return l, nil
}

// UpdateSeverityLevel patches an operator level, audited. A rename cascades
// to every alarm and rule naming it. It needs an all-scope update grant.
//
// Lock order: the event rules naming the level FOR UPDATE, then the level's
// row, then (an effect change) the health locks. An ingest batch holds the rules it
// judges by FOR SHARE (newRuleEvaluator) and its raise needs the level's key
// for the alarm's foreign key, so taking the level first would deadlock
// against such a batch: the rename's cascade waits on the batch's rule rows
// while the batch waits on the level. Taking the rules first waits the batch
// out instead, and no batch judging by them starts until this commits.
func (p *PG) UpdateSeverityLevel(ctx context.Context, actorID, name string, patch SeverityLevelPatch, action scope.Set) (*SeverityLevel, error) {
	if !action.All {
		return nil, ErrSeverityLevelForbidden
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin update severity level: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `select id from component_event_rule where severity = $1 order by id for update`, name); err != nil {
		return nil, fmt.Errorf("storage: lock rules at severity level %q: %w", name, err)
	}
	old, err := lockMutableSeverityLevel(ctx, tx, name)
	if err != nil {
		return nil, err
	}
	next := old
	if patch.Name != nil {
		next.Name = *patch.Name
	}
	if patch.Label != nil {
		next.Label = *patch.Label
	}
	if patch.Color != nil {
		next.Color = *patch.Color
	}
	if patch.Rank != nil {
		next.Rank = *patch.Rank
	}
	if patch.HealthEffect != nil {
		next.HealthEffect = *patch.HealthEffect
	}
	if err := validateSeverityLevel(next.Name, next.Color, next.Rank, next.HealthEffect); err != nil {
		return nil, err
	}
	updated, err := scanSeverityLevel(tx.QueryRow(ctx, `update severity_level
		set name = $2, label = $3, color = $4, rank = $5, health_effect = $6, updated_at = now() where id = $1 returning `+severityLevelCols,
		old.ID, next.Name, labelOrNull(next.Label), next.Color, next.Rank, next.HealthEffect))
	if isUniqueViolation(err) {
		return nil, ErrSeverityLevelExists
	}
	if err != nil {
		return nil, fmt.Errorf("storage: update severity level %q: %w", name, err)
	}
	// A change of the declared effect can move every component with an open
	// alarm at this level, and health is recorded, not computed on read:
	// recompute each one in this transaction. A re-rank no longer moves health.
	if updated.HealthEffect != old.HealthEffect {
		if err := p.recomputeAtSeverityLevel(ctx, tx, updated.Name); err != nil {
			return nil, err
		}
	}
	if err := writeAuditRes(ctx, tx, actorID, "update", "severity_level", old.ID, old, updated); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit update severity level: %w", err)
	}
	return &updated, nil
}

// DeleteSeverityLevel removes an operator level no alarm or rule names,
// audited; it needs an all-scope delete grant.
func (p *PG) DeleteSeverityLevel(ctx context.Context, actorID, name string, action scope.Set) error {
	if !action.All {
		return ErrSeverityLevelForbidden
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin delete severity level: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	old, err := lockMutableSeverityLevel(ctx, tx, name)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `delete from severity_level where id = $1`, old.ID); err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23503" {
			return ErrSeverityLevelInUse
		}
		return fmt.Errorf("storage: delete severity level %q: %w", name, err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "delete", "severity_level", old.ID, old, nil); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
