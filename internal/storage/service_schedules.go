package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/servicehours"
)

// ServiceScheduleAlways is the built-in schedule every platform starts on: open
// around the clock, in UTC.
const ServiceScheduleAlways = "always"

// ServiceSchedule is one entry of the service schedule catalog (#4172): the
// hours a location or system is in service. Official entries ship with the boot seed and are
// read-only. Nothing reads the hours yet: availability counts them in a later
// slice.
type ServiceSchedule struct {
	ID         string
	Name       string
	Label      string
	Official   bool
	Definition servicehours.Definition
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// ServiceSchedulePatch carries an update's fields; nil is unchanged. Weekly
// and Dates replace the whole value when set.
type ServiceSchedulePatch struct {
	Name     *string
	Label    *string
	TimeZone *string
	Weekly   *servicehours.Week
	Dates    *[]servicehours.DateHours
}

// Service schedule sentinels.
var (
	ErrServiceScheduleNotFound  = errors.New("storage: service schedule not found")
	ErrServiceScheduleExists    = errors.New("storage: a service schedule already has that name")
	ErrServiceScheduleOfficial  = errors.New("storage: an official service schedule is read-only")
	ErrServiceScheduleInvalid   = errors.New("storage: service schedule is invalid")
	ErrServiceScheduleInUse     = errors.New("storage: service schedule is assigned to the platform, a location or a system")
	ErrServiceScheduleForbidden = errors.New("storage: writing a service schedule needs an all-scope grant")
)

func validateServiceSchedule(name string, def servicehours.Definition) error {
	if err := ValidateName("service_schedule", name); err != nil {
		return fmt.Errorf("%w: %w", ErrServiceScheduleInvalid, err)
	}
	if _, err := servicehours.Compile(def); err != nil {
		return fmt.Errorf("%w: %w", ErrServiceScheduleInvalid, err)
	}
	return nil
}

const serviceScheduleCols = `id, name, coalesce(label, ''), official, time_zone, weekly, dates, created_at, updated_at`

func scanServiceSchedule(row pgx.Row) (ServiceSchedule, error) {
	var (
		s            ServiceSchedule
		weekly, days []byte
	)
	if err := row.Scan(&s.ID, &s.Name, &s.Label, &s.Official, &s.Definition.TimeZone, &weekly, &days, &s.CreatedAt, &s.UpdatedAt); err != nil {
		return s, err
	}
	if err := json.Unmarshal(weekly, &s.Definition.Weekly); err != nil {
		return s, fmt.Errorf("storage: read the weekly hours of service schedule %q: %w", s.Name, err)
	}
	if err := json.Unmarshal(days, &s.Definition.Dates); err != nil {
		return s, fmt.Errorf("storage: read the dates of service schedule %q: %w", s.Name, err)
	}
	return s, nil
}

// serviceScheduleArgs is a definition as the two jsonb columns hold it.
func serviceScheduleArgs(def servicehours.Definition) (weekly, days []byte, err error) {
	if weekly, err = json.Marshal(def.Weekly); err != nil {
		return nil, nil, err
	}
	dates := def.Dates
	if dates == nil {
		dates = []servicehours.DateHours{}
	}
	days, err = json.Marshal(dates)
	return weekly, days, err
}

// UpsertServiceSchedule installs an official schedule in the builtin namespace,
// authoritative over its own row only (the boot-seed bucket, #1431): an
// operator's schedule of the same name is left exactly as it is.
func (p *PG) UpsertServiceSchedule(ctx context.Context, s ServiceSchedule) error {
	if err := validateServiceSchedule(s.Name, s.Definition); err != nil {
		return fmt.Errorf("storage: upsert service schedule %q: %w", s.Name, err)
	}
	weekly, days, err := serviceScheduleArgs(s.Definition)
	if err != nil {
		return fmt.Errorf("storage: encode service schedule %q: %w", s.Name, err)
	}
	if _, err := p.pool.Exec(ctx, `insert into service_schedule (namespace, name, label, official, time_zone, weekly, dates)
		values (case when $4 then 'builtin' else 'local' end, $1, $2, $4, $3, $5, $6)
		on conflict (name) do update set label = excluded.label, time_zone = excluded.time_zone,
			weekly = excluded.weekly, dates = excluded.dates, official = excluded.official, updated_at = now()
		where service_schedule.namespace = excluded.namespace`,
		s.Name, labelOrNull(s.Label), s.Definition.TimeZone, s.Official, weekly, days); err != nil {
		return fmt.Errorf("storage: upsert service schedule %q: %w", s.Name, err)
	}
	return nil
}

// ListServiceSchedules lists the catalog by name.
func (p *PG) ListServiceSchedules(ctx context.Context) ([]ServiceSchedule, error) {
	rows, err := p.pool.Query(ctx, `select `+serviceScheduleCols+` from service_schedule order by name`)
	if err != nil {
		return nil, fmt.Errorf("storage: list service schedules: %w", err)
	}
	defer rows.Close()
	var out []ServiceSchedule
	for rows.Next() {
		s, err := scanServiceSchedule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// GetServiceSchedule reads one entry by name or uuid.
func (p *PG) GetServiceSchedule(ctx context.Context, ref string) (*ServiceSchedule, error) {
	s, err := scanServiceSchedule(p.pool.QueryRow(ctx, `select `+serviceScheduleCols+` from service_schedule where `+catalogRefCol(ref)+` = $1`, ref))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrServiceScheduleNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("storage: get service schedule %q: %w", ref, err)
	}
	return &s, nil
}

// CreateServiceSchedule adds an operator schedule, audited. It needs an
// all-scope create grant: one entry reaches many places.
func (p *PG) CreateServiceSchedule(ctx context.Context, actorID string, s ServiceSchedule, create scope.Set) (*ServiceSchedule, error) {
	if !create.All {
		return nil, ErrServiceScheduleForbidden
	}
	if err := validateServiceSchedule(s.Name, s.Definition); err != nil {
		return nil, err
	}
	weekly, days, err := serviceScheduleArgs(s.Definition)
	if err != nil {
		return nil, fmt.Errorf("storage: encode service schedule %q: %w", s.Name, err)
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin create service schedule: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	created, err := scanServiceSchedule(tx.QueryRow(ctx, `insert into service_schedule (name, label, official, time_zone, weekly, dates)
		values ($1, $2, false, $3, $4, $5) returning `+serviceScheduleCols, s.Name, labelOrNull(s.Label), s.Definition.TimeZone, weekly, days))
	if isUniqueViolation(err) {
		return nil, ErrServiceScheduleExists
	}
	if err != nil {
		return nil, fmt.Errorf("storage: insert service schedule %q: %w", s.Name, err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "create", "service_schedule", created.ID, nil, created); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit create service schedule: %w", err)
	}
	return &created, nil
}

// lockMutableServiceSchedule reads an entry for change under its row lock,
// refusing an official one.
func lockMutableServiceSchedule(ctx context.Context, tx pgx.Tx, ref string) (ServiceSchedule, error) {
	s, err := scanServiceSchedule(tx.QueryRow(ctx, `select `+serviceScheduleCols+` from service_schedule where `+catalogRefCol(ref)+` = $1 for update`, ref))
	if errors.Is(err, pgx.ErrNoRows) {
		return s, ErrServiceScheduleNotFound
	}
	if err != nil {
		return s, fmt.Errorf("storage: read service schedule %q: %w", ref, err)
	}
	if s.Official {
		return s, ErrServiceScheduleOfficial
	}
	return s, nil
}

// UpdateServiceSchedule patches an operator schedule, audited; it needs an
// all-scope update grant. Every location assigned it follows at once, since an
// assignment holds the entry's id and not a copy of its hours.
func (p *PG) UpdateServiceSchedule(ctx context.Context, actorID, ref string, patch ServiceSchedulePatch, action scope.Set) (*ServiceSchedule, error) {
	if !action.All {
		return nil, ErrServiceScheduleForbidden
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin update service schedule: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	old, err := lockMutableServiceSchedule(ctx, tx, ref)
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
	if err := validateServiceSchedule(next.Name, next.Definition); err != nil {
		return nil, err
	}
	weekly, days, err := serviceScheduleArgs(next.Definition)
	if err != nil {
		return nil, fmt.Errorf("storage: encode service schedule %q: %w", next.Name, err)
	}
	updated, err := scanServiceSchedule(tx.QueryRow(ctx, `update service_schedule
		set name = $2, label = $3, time_zone = $4, weekly = $5, dates = $6, updated_at = now() where id = $1 returning `+serviceScheduleCols,
		old.ID, next.Name, labelOrNull(next.Label), next.Definition.TimeZone, weekly, days))
	if isUniqueViolation(err) {
		return nil, ErrServiceScheduleExists
	}
	if err != nil {
		return nil, fmt.Errorf("storage: update service schedule %q: %w", ref, err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "update", "service_schedule", old.ID, old, updated); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit update service schedule: %w", err)
	}
	return &updated, nil
}

// DeleteServiceSchedule removes an operator schedule nothing is assigned,
// audited; it needs an all-scope delete grant.
func (p *PG) DeleteServiceSchedule(ctx context.Context, actorID, ref string, action scope.Set) error {
	if !action.All {
		return ErrServiceScheduleForbidden
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin delete service schedule: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	old, err := lockMutableServiceSchedule(ctx, tx, ref)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `delete from service_schedule where id = $1`, old.ID); err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23503" {
			return ErrServiceScheduleInUse
		}
		return fmt.Errorf("storage: delete service schedule %q: %w", ref, err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "delete", "service_schedule", old.ID, old, nil); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
