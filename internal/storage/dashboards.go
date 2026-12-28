package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
)

// The dashboard catalog (#1829, ADR-1829): a named set of widgets on a grid.
// It is shared by the whole install, so a read takes no scope and a write
// takes an all-scope grant, as a rule's does: changing one changes what
// everybody sees. A widget holds the query it reads by, never the data, so
// what a row returns is the same for every reader and their scope is applied
// when the query runs (view_read.go).
//
// The API owns the document's shape (internal/api/dashboard_document.go).
// Here the variables and the widgets are JSON arrays kept as they were given.

// Dashboard is one stored dashboard. TemplateRef is nil when it names none.
// Revision starts at 1 and goes up with every write, so a caller can tell
// that what they read has changed since.
type Dashboard struct {
	ID            string
	Name          string
	Label         string
	Description   string
	SchemaVersion int
	TemplateRef   json.RawMessage
	Variables     json.RawMessage
	Widgets       json.RawMessage
	Revision      int
	Official      bool
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// DashboardSpec is the create input; Name is fixed at creation.
type DashboardSpec struct {
	Name          string
	Label         string
	Description   string
	SchemaVersion int
	TemplateRef   json.RawMessage
	Variables     json.RawMessage
	Widgets       json.RawMessage
}

// Dashboard sentinels.
var (
	ErrDashboardNotFound  = errors.New("storage: dashboard not found")
	ErrDashboardExists    = errors.New("storage: a dashboard with this name already exists")
	ErrDashboardOfficial  = errors.New("storage: an official dashboard is read-only")
	ErrDashboardForbidden = errors.New("storage: writing a dashboard needs an all-scope grant")
	ErrDashboardInvalid   = errors.New("storage: dashboard is invalid")
)

const (
	dashboardHeadCols = `id, name, coalesce(label, ''), description, schema_version, revision, official, created_at, updated_at`
	dashboardCols     = dashboardHeadCols + `, template_ref, variables, widgets`
)

func scanDashboard(row pgx.Row) (*Dashboard, error) {
	var d Dashboard
	if err := row.Scan(&d.ID, &d.Name, &d.Label, &d.Description, &d.SchemaVersion, &d.Revision, &d.Official, &d.CreatedAt, &d.UpdatedAt,
		&d.TemplateRef, &d.Variables, &d.Widgets); err != nil {
		return nil, err
	}
	return &d, nil
}

// jsonArray is a list as it is stored: an empty one when none was given.
func jsonArray(raw json.RawMessage) string {
	if len(raw) == 0 {
		return "[]"
	}
	return string(raw)
}

// jsonOrNull is a value as it is stored: null when none was given.
func jsonOrNull(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	return string(raw)
}

// ListDashboards returns every dashboard by name, without the template
// reference, the variables or the widgets: a list names dashboards, and a
// document can be large.
func (p *PG) ListDashboards(ctx context.Context) ([]Dashboard, error) {
	rows, err := p.pool.Query(ctx, `select `+dashboardHeadCols+` from dashboard order by name, namespace`)
	if err != nil {
		return nil, fmt.Errorf("storage: list dashboards: %w", err)
	}
	out := []Dashboard{}
	var d Dashboard
	if _, err := pgx.ForEachRow(rows, []any{&d.ID, &d.Name, &d.Label, &d.Description, &d.SchemaVersion, &d.Revision, &d.Official, &d.CreatedAt, &d.UpdatedAt}, func() error {
		out = append(out, d)
		return nil
	}); err != nil {
		return nil, fmt.Errorf("storage: list dashboards: %w", err)
	}
	return out, nil
}

// GetDashboard reads one dashboard, whole, by name or uuid.
func (p *PG) GetDashboard(ctx context.Context, ref string) (*Dashboard, error) {
	if err := RejectAddressForm("dashboard", ref); err != nil {
		return nil, err
	}
	d, err := scanDashboard(p.pool.QueryRow(ctx, `select `+dashboardCols+` from `+refRows("dashboard", ref)+` d where `+catalogRefCol(ref)+` = $1`, ref))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrDashboardNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("storage: get dashboard %q: %w", ref, err)
	}
	return d, nil
}

// CreateDashboard adds an operator's dashboard (official false), audited. It
// needs an all-scope create grant.
func (p *PG) CreateDashboard(ctx context.Context, actorID string, spec DashboardSpec, create scope.Set) (*Dashboard, error) {
	if !create.All {
		return nil, ErrDashboardForbidden
	}
	if err := ValidateName("dashboard", spec.Name); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrDashboardInvalid, err)
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin create dashboard: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	d, err := scanDashboard(tx.QueryRow(ctx, `
		insert into dashboard (name, label, description, schema_version, template_ref, variables, widgets, official)
		values ($1, $2, $3, $4, $5::jsonb, $6::jsonb, $7::jsonb, false) returning `+dashboardCols,
		spec.Name, labelOrNull(spec.Label), spec.Description, spec.SchemaVersion,
		jsonOrNull(spec.TemplateRef), jsonArray(spec.Variables), jsonArray(spec.Widgets)))
	if isUniqueViolation(err) {
		return nil, ErrDashboardExists
	}
	if err != nil {
		return nil, fmt.Errorf("storage: insert dashboard %q: %w", spec.Name, err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "create", "dashboard", d.ID, nil, d); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit create dashboard: %w", err)
	}
	return d, nil
}

// lockMutableDashboard reads a dashboard for change under its row lock,
// refusing an official one.
func lockMutableDashboard(ctx context.Context, tx pgx.Tx, ref string) (*Dashboard, error) {
	if err := RejectAddressForm("dashboard", ref); err != nil {
		return nil, err
	}
	d, err := scanDashboard(tx.QueryRow(ctx, `select `+dashboardCols+` from dashboard where id = (select r.id from `+refRows("dashboard", ref)+` r where r.`+catalogRefCol(ref)+` = $1) for update`, ref))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrDashboardNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("storage: read dashboard %q: %w", ref, err)
	}
	if d.Official {
		return nil, ErrDashboardOfficial
	}
	return d, nil
}

// UpdateDashboard changes an operator's dashboard, audited. It needs an
// all-scope update grant. edit changes the row it is handed, read under its
// lock, so two people each changing one widget both keep their change; an
// error from it is returned as it is and nothing is stored. edit runs inside
// the transaction, so it must be quick and must not call the Gateway. It may
// change the label, the description, the schema version, the variables and
// the widgets; anything else it changes is ignored.
func (p *PG) UpdateDashboard(ctx context.Context, actorID, ref string, action scope.Set, edit func(*Dashboard) error) (*Dashboard, error) {
	if !action.All {
		return nil, ErrDashboardForbidden
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin update dashboard: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	before, err := lockMutableDashboard(ctx, tx, ref)
	if err != nil {
		return nil, err
	}
	next := *before
	if err := edit(&next); err != nil {
		return nil, err
	}
	after, err := scanDashboard(tx.QueryRow(ctx, `
		update dashboard set label = $2, description = $3, schema_version = $4, variables = $5::jsonb, widgets = $6::jsonb, revision = revision + 1, updated_at = now()
		where id = $1 returning `+dashboardCols,
		before.ID, labelOrNull(next.Label), next.Description, next.SchemaVersion, jsonArray(next.Variables), jsonArray(next.Widgets)))
	if err != nil {
		return nil, fmt.Errorf("storage: update dashboard %q: %w", ref, err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "update", "dashboard", before.ID, before, after); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit update dashboard: %w", err)
	}
	return after, nil
}

// DeleteDashboard removes an operator's dashboard, audited. It needs an
// all-scope delete grant.
func (p *PG) DeleteDashboard(ctx context.Context, actorID, ref string, action scope.Set) error {
	if !action.All {
		return ErrDashboardForbidden
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin delete dashboard: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	before, err := lockMutableDashboard(ctx, tx, ref)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `delete from dashboard where id = $1`, before.ID); err != nil {
		return fmt.Errorf("storage: delete dashboard %q: %w", ref, err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "delete", "dashboard", before.ID, before, nil); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
