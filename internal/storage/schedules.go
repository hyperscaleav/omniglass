package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hyperscaleav/omniglass/internal/schedule"
	"github.com/hyperscaleav/omniglass/internal/scope"
)

// ScheduleAlways is the built-in schedule every platform starts on: open
// around the clock, in UTC.
const ScheduleAlways = "always"

// Schedule is one entry of the schedule catalog (#4172): the
// hours a location or system is in service. Official entries ship with the boot seed and are
// read-only. Nothing reads the hours yet: availability counts them in a later
// slice.
type Schedule struct {
	ID         string
	Name       string
	Label      string
	Official   bool
	Definition schedule.Definition
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// SchedulePatch carries an update's fields; nil is unchanged. Weekly
// and Dates replace the whole value when set.
type SchedulePatch struct {
	Name     *string
	Label    *string
	TimeZone *string
	Weekly   *schedule.Week
	Dates    *[]schedule.DateHours
}

// Schedule sentinels.
var (
	ErrScheduleNotFound  = errors.New("storage: schedule not found")
	ErrScheduleExists    = errors.New("storage: a schedule already has that name")
	ErrScheduleOfficial  = errors.New("storage: an official schedule is read-only")
	ErrScheduleInvalid   = errors.New("storage: schedule is invalid")
	ErrScheduleInUse     = errors.New("storage: schedule is used by service hours")
	ErrScheduleForbidden = errors.New("storage: writing a schedule needs an all-scope grant")
)

func validateSchedule(name string, def schedule.Definition) error {
	if err := ValidateName("schedule", name); err != nil {
		return fmt.Errorf("%w: %w", ErrScheduleInvalid, err)
	}
	if _, err := schedule.Compile(def); err != nil {
		return fmt.Errorf("%w: %w", ErrScheduleInvalid, err)
	}
	return nil
}

const scheduleCols = `id, name, coalesce(label, ''), official, time_zone, weekly, dates, created_at, updated_at`

func scanSchedule(row pgx.Row) (Schedule, error) {
	var (
		s            Schedule
		weekly, days []byte
	)
	if err := row.Scan(&s.ID, &s.Name, &s.Label, &s.Official, &s.Definition.TimeZone, &weekly, &days, &s.CreatedAt, &s.UpdatedAt); err != nil {
		return s, err
	}
	if err := json.Unmarshal(weekly, &s.Definition.Weekly); err != nil {
		return s, fmt.Errorf("storage: read the weekly hours of schedule %q: %w", s.Name, err)
	}
	if err := json.Unmarshal(days, &s.Definition.Dates); err != nil {
		return s, fmt.Errorf("storage: read the dates of schedule %q: %w", s.Name, err)
	}
	return s, nil
}

// scheduleArgs is a definition as the two jsonb columns hold it.
func scheduleArgs(def schedule.Definition) (weekly, days []byte, err error) {
	if weekly, err = json.Marshal(def.Weekly); err != nil {
		return nil, nil, err
	}
	dates := def.Dates
	if dates == nil {
		dates = []schedule.DateHours{}
	}
	days, err = json.Marshal(dates)
	return weekly, days, err
}

// UpsertSchedule installs an official schedule in the builtin namespace,
// authoritative over its own row only (the boot-seed bucket, #1431): an
// operator's schedule of the same name is left exactly as it is.
func (p *PG) UpsertSchedule(ctx context.Context, s Schedule) error {
	if err := validateSchedule(s.Name, s.Definition); err != nil {
		return fmt.Errorf("storage: upsert schedule %q: %w", s.Name, err)
	}
	weekly, days, err := scheduleArgs(s.Definition)
	if err != nil {
		return fmt.Errorf("storage: encode schedule %q: %w", s.Name, err)
	}
	if _, err := p.pool.Exec(ctx, `insert into schedule (namespace, name, label, official, time_zone, weekly, dates)
		values (case when $4 then 'builtin' else 'local' end, $1, $2, $4, $3, $5, $6)
		on conflict (name) do update set label = excluded.label, time_zone = excluded.time_zone,
			weekly = excluded.weekly, dates = excluded.dates, official = excluded.official, updated_at = now()
		where schedule.namespace = excluded.namespace`,
		s.Name, labelOrNull(s.Label), s.Definition.TimeZone, s.Official, weekly, days); err != nil {
		return fmt.Errorf("storage: upsert schedule %q: %w", s.Name, err)
	}
	return nil
}

// ListSchedules lists the catalog by name.
func (p *PG) ListSchedules(ctx context.Context) ([]Schedule, error) {
	rows, err := p.pool.Query(ctx, `select `+scheduleCols+` from schedule order by name`)
	if err != nil {
		return nil, fmt.Errorf("storage: list schedules: %w", err)
	}
	defer rows.Close()
	var out []Schedule
	for rows.Next() {
		s, err := scanSchedule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// GetSchedule reads one entry by name or uuid.
func (p *PG) GetSchedule(ctx context.Context, ref string) (*Schedule, error) {
	s, err := scanSchedule(p.pool.QueryRow(ctx, `select `+scheduleCols+` from schedule where `+catalogRefCol(ref)+` = $1`, ref))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrScheduleNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("storage: get schedule %q: %w", ref, err)
	}
	return &s, nil
}

// CreateSchedule adds an operator schedule, audited. It needs an
// all-scope create grant: one entry reaches many places.
func (p *PG) CreateSchedule(ctx context.Context, actorID string, s Schedule, create scope.Set) (*Schedule, error) {
	if !create.All {
		return nil, ErrScheduleForbidden
	}
	if err := validateSchedule(s.Name, s.Definition); err != nil {
		return nil, err
	}
	weekly, days, err := scheduleArgs(s.Definition)
	if err != nil {
		return nil, fmt.Errorf("storage: encode schedule %q: %w", s.Name, err)
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin create schedule: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	created, err := scanSchedule(tx.QueryRow(ctx, `insert into schedule (name, label, official, time_zone, weekly, dates)
		values ($1, $2, false, $3, $4, $5) returning `+scheduleCols, s.Name, labelOrNull(s.Label), s.Definition.TimeZone, weekly, days))
	if isUniqueViolation(err) {
		return nil, ErrScheduleExists
	}
	if err != nil {
		return nil, fmt.Errorf("storage: insert schedule %q: %w", s.Name, err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "create", "schedule", created.ID, nil, created); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit create schedule: %w", err)
	}
	return &created, nil
}

// lockMutableSchedule reads an entry for change under its row lock,
// refusing an official one.
func lockMutableSchedule(ctx context.Context, tx pgx.Tx, ref string) (Schedule, error) {
	s, err := scanSchedule(tx.QueryRow(ctx, `select `+scheduleCols+` from schedule where `+catalogRefCol(ref)+` = $1 for update`, ref))
	if errors.Is(err, pgx.ErrNoRows) {
		return s, ErrScheduleNotFound
	}
	if err != nil {
		return s, fmt.Errorf("storage: read schedule %q: %w", ref, err)
	}
	if s.Official {
		return s, ErrScheduleOfficial
	}
	return s, nil
}

// UpdateSchedule patches an operator schedule, audited; it needs an
// all-scope update grant. Everything that uses it follows at once, since the
// service hours hold the schedule's id and not a copy of its hours.
func (p *PG) UpdateSchedule(ctx context.Context, actorID, ref string, patch SchedulePatch, action scope.Set) (*Schedule, error) {
	if !action.All {
		return nil, ErrScheduleForbidden
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin update schedule: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	old, err := lockMutableSchedule(ctx, tx, ref)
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
	if patch.TimeZone != nil {
		next.Definition.TimeZone = *patch.TimeZone
	}
	if patch.Weekly != nil {
		next.Definition.Weekly = *patch.Weekly
	}
	if patch.Dates != nil {
		next.Definition.Dates = *patch.Dates
	}
	if err := validateSchedule(next.Name, next.Definition); err != nil {
		return nil, err
	}
	weekly, days, err := scheduleArgs(next.Definition)
	if err != nil {
		return nil, fmt.Errorf("storage: encode schedule %q: %w", next.Name, err)
	}
	updated, err := scanSchedule(tx.QueryRow(ctx, `update schedule
		set name = $2, label = $3, time_zone = $4, weekly = $5, dates = $6, updated_at = now() where id = $1 returning `+scheduleCols,
		old.ID, next.Name, labelOrNull(next.Label), next.Definition.TimeZone, weekly, days))
	if isUniqueViolation(err) {
		return nil, ErrScheduleExists
	}
	if err != nil {
		return nil, fmt.Errorf("storage: update schedule %q: %w", ref, err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "update", "schedule", old.ID, old, updated); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit update schedule: %w", err)
	}
	return &updated, nil
}

// DeleteSchedule removes an operator schedule nothing uses,
// audited; it needs an all-scope delete grant.
func (p *PG) DeleteSchedule(ctx context.Context, actorID, ref string, action scope.Set) error {
	if !action.All {
		return ErrScheduleForbidden
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin delete schedule: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	old, err := lockMutableSchedule(ctx, tx, ref)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `delete from schedule where id = $1`, old.ID); err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23503" {
			return ErrScheduleInUse
		}
		return fmt.Errorf("storage: delete schedule %q: %w", ref, err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "delete", "schedule", old.ID, old, nil); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
