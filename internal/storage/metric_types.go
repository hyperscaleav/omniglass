package storage

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/updatemask"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// MetricType is a canonical registered signal on the metric lane of the catalog
// (#587): a numeric series key (int/float) carrying the numeric facts, unit and
// precision, that the property lane never holds. FusionPolicy is raw jsonb passed
// through. Official marks a seed-owned, read-only metric type.
type MetricType struct {
	// ID is the uuid primary key; Name is the renameable handle (ADR-0062). A
	// metric type is addressed by name on the wire, and the id is the stable form
	// the contract and telemetry foreign keys store.
	ID string
	// Namespace is who named the type (#318, ADR-0318): builtin for the
	// platform's, local for the operator's, or another the operator chose.
	Namespace    string
	Name         string
	Label        string
	DataType     string
	Unit         *string
	Precision    *int
	FusionPolicy []byte
	Description  string
	Official     bool
	// RetentionDays is the type's own retention window in days, overriding
	// its lane's; nil is the lane's (#417). Set by SetMetricTypeRetention,
	// official types included.
	RetentionDays *int
	// WrittenBy is the calc rule that writes this metric, nil when none
	// does (#1019). Read beside the type, never stored or audited.
	WrittenBy *CalcWriter `json:"-"`
	// WriterClass is who may write this metric (ADR-0161): resolved from its
	// name and WrittenBy, never stored, so it cannot drift from what a write
	// is held to.
	WriterClass writerclass.Class `json:"-"`
}

// Sentinels for metric_type CRUD. Official (seed-owned) metric types are read-only.
var (
	ErrMetricTypeNotFound = errors.New("storage: metric type not found")
	ErrMetricTypeExists   = errors.New("storage: metric type name already exists")
	ErrMetricTypeOfficial = errors.New("storage: official metric type is read-only")
	ErrMetricTypeInvalid  = errors.New("storage: metric type is invalid")
)

// MetricTypeSpec is the create input for a metric type.
type MetricTypeSpec struct {
	Name        string
	Label       string
	DataType    string
	Unit        *string
	Precision   *int
	Description string
}

// The metric_type fields a PATCH can write, spelled as the wire body spells
// them, because an update_mask names wire fields (ADR-0091).
const (
	MetricTypeFieldLabel       = "label"
	MetricTypeFieldDescription = "description"
	MetricTypeFieldUnit        = "unit"
	MetricTypeFieldPrecision   = "precision"
)

// MetricTypePatchFields is every field a metric_type PATCH lets a write set, in
// the order a refusal lists them.
var MetricTypePatchFields = []string{
	MetricTypeFieldLabel, MetricTypeFieldDescription, MetricTypeFieldUnit, MetricTypeFieldPrecision,
}

// MetricTypePatch carries the mutable fields of a metric-type update; a nil field
// is unchanged. DataType is fixed at create (a series' type must not shift under
// its consumers).
//
// Precision is a nullable integer, which has no empty value to overload, so it
// clears by being named in Write with a nil pointer (#1189, ADR-0091). The
// NOT NULL text columns (description, unit) clear to "" as they always did.
type MetricTypePatch struct {
	Label       *string
	Description *string
	Unit        *string
	Precision   *int
	// Write is the resolved update_mask: the fields this write writes. NIL means
	// the caller sent no mask, read as the implied mask of the fields the patch
	// populated. A NON-NIL empty set names no fields and writes nothing.
	Write updatemask.Fields
}

// Populated is the patch's implied mask: the fields it carries a value for.
// Exported because the API resolves the wire mask against the same patch it is
// about to write, so "populated" is defined once for both layers.
func (p MetricTypePatch) Populated() updatemask.Fields {
	f := updatemask.Fields{}
	populatedIf(f, MetricTypeFieldLabel, p.Label != nil)
	populatedIf(f, MetricTypeFieldDescription, p.Description != nil)
	populatedIf(f, MetricTypeFieldUnit, p.Unit != nil)
	populatedIf(f, MetricTypeFieldPrecision, p.Precision != nil)
	return f
}

func (p MetricTypePatch) writeFields() updatemask.Fields {
	if p.Write != nil {
		return p.Write
	}
	return updatemask.Implied(p.Populated())
}

var metricTypeCols = `id, name, coalesce(label, ''), data_type, unit, "precision", fusion_policy, description, official, retention_days, ` +
	calcWriterCol("output_metric_type_id", "metric_type") + `, namespace`

func scanMetricType(row pgx.Row) (*MetricType, error) {
	var mt MetricType
	var writer []byte
	if err := row.Scan(&mt.ID, &mt.Name, &mt.Label, &mt.DataType, &mt.Unit, &mt.Precision, &mt.FusionPolicy, &mt.Description, &mt.Official, &mt.RetentionDays, &writer, &mt.Namespace); err != nil {
		return nil, err
	}
	mt.WrittenBy = parseCalcWriter(writer)
	mt.WriterClass = classOf(mt.Name, mt.WrittenBy)
	return &mt, nil
}

// UpsertMetricType installs an official metric type, authoritative on conflict
// (the boot-seed bucket): an operator's custom metric types (official=false) are
// keyed by a distinct name and untouched. Mirrors UpsertPropertyType.
func (p *PG) UpsertMetricType(ctx context.Context, mt MetricType) error {
	_, err := p.pool.Exec(ctx, `
		insert into metric_type (namespace, name, label, data_type, unit, "precision", fusion_policy, description, official)
		values (case when $8 then 'builtin' else 'local' end, $1, $2, $3, $4, $5, $6, $7, $8)
		on conflict (namespace, name) do update set
			label = excluded.label, data_type = excluded.data_type,
			unit = excluded.unit, "precision" = excluded."precision",
			fusion_policy = excluded.fusion_policy, description = excluded.description,
			official = excluded.official`,
		mt.Name, labelOrNull(mt.Label), mt.DataType, mt.Unit, mt.Precision, mt.FusionPolicy, mt.Description, mt.Official)
	if err != nil {
		return fmt.Errorf("storage: upsert metric type %q: %w", mt.Name, err)
	}
	return nil
}

// ListMetricTypes returns every registered metric type (official and custom). No
// scope.Set: the catalog is fleet-wide reference data, not a scoped resource.
func (p *PG) ListMetricTypes(ctx context.Context) ([]MetricType, error) {
	rows, err := p.pool.Query(ctx, metricTypeListSQL)
	if err != nil {
		return nil, fmt.Errorf("storage: list metric types: %w", err)
	}
	defer rows.Close()
	var out []MetricType
	for rows.Next() {
		mt, err := scanMetricType(rows)
		if err != nil {
			return nil, fmt.Errorf("storage: scan metric type: %w", err)
		}
		out = append(out, *mt)
	}
	return out, rows.Err()
}

// GetMetricType returns one metric type by name. The catalog is fleet-wide
// reference data, so there is no scope injection.
func (p *PG) GetMetricType(ctx context.Context, name string) (*MetricType, error) {
	if err := RejectAddressForm("metric_type", name); err != nil {
		return nil, err
	}
	mt, err := scanMetricType(p.pool.QueryRow(ctx, `select `+metricTypeCols+` from `+refRows("metric_type", name)+` metric_type where `+catalogRefCol(name)+` = $1`, name))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrMetricTypeNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("storage: get metric type %q: %w", name, err)
	}
	return mt, nil
}

// guardMetricTypeMutable loads a metric type's official flag by name:
// ErrMetricTypeNotFound if absent, ErrMetricTypeOfficial if seed-owned. Update and
// delete call it first.
func guardMetricTypeMutable(ctx context.Context, q querier, name string) error {
	if err := RejectAddressForm("metric_type", name); err != nil {
		return err
	}
	var official bool
	err := q.QueryRow(ctx, `select official from `+refRows("metric_type", name)+` metric_type where `+catalogRefCol(name)+` = $1`, name).Scan(&official)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrMetricTypeNotFound
	}
	if err != nil {
		return fmt.Errorf("storage: load metric type %q: %w", name, err)
	}
	if official {
		return ErrMetricTypeOfficial
	}
	return nil
}

// CreateMetricType inserts a custom (official=false) metric type and audits it.
// The name must be a valid canonical key. A duplicate name is ErrMetricTypeExists.
func (p *PG) CreateMetricType(ctx context.Context, actorID string, spec MetricTypeSpec) (*MetricType, error) {
	if err := ValidateName("metric_type", spec.Name); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrMetricTypeInvalid, err)
	}
	if err := reservedName(spec.Name); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrMetricTypeInvalid, err)
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin create metric type: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Cross-catalog uniqueness, the mirror of the check in CreatePropertyType: the
	// three ingest catalogs (property, metric, event) share one resolution
	// namespace, and a name in two of them resolves to nothing at ingest, so refuse
	// it here where the operator can still choose a different one.
	var clash bool
	if err := tx.QueryRow(ctx,
		`select exists (select 1 from property_type_in_effect() property_type where name = $1)
		     or exists (select 1 from event_type_in_effect() event_type where name = $1)`, spec.Name).Scan(&clash); err != nil {
		return nil, fmt.Errorf("storage: check catalog clash for %q: %w", spec.Name, err)
	}
	if clash {
		return nil, ErrMetricTypeExists
	}

	// The insert returns the generated id so the audit row can key on the primary
	// key, which survives a later rename, rather than on the name.
	var mtID string
	if err := tx.QueryRow(ctx,
		`insert into metric_type (name, label, data_type, unit, "precision", description, official)
		 values ($1, $2, $3, $4, $5, $6, false)
		 returning id`,
		spec.Name, labelOrNull(spec.Label), spec.DataType, spec.Unit, spec.Precision, spec.Description).Scan(&mtID); err != nil {
		if isUniqueViolation(err) {
			return nil, ErrMetricTypeExists
		}
		return nil, fmt.Errorf("storage: insert metric type %q: %w", spec.Name, err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "create", "metric_type", mtID, nil, spec); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit create metric type: %w", err)
	}
	return p.GetMetricType(ctx, spec.Name)
}

// UpdateMetricType patches a custom metric type's mutable fields (nil unchanged)
// and audits it. Official metric types are read-only; an unknown name is
// ErrMetricTypeNotFound.
func (p *PG) UpdateMetricType(ctx context.Context, actorID, name string, patch MetricTypePatch) (*MetricType, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin update metric type: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := guardMetricTypeMutable(ctx, tx, name); err != nil {
		return nil, err
	}
	before, err := catalogAuditImage(ctx, tx, "metric_type", name)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrMetricTypeNotFound
		}
		return nil, fmt.Errorf("storage: audit image metric_type %q: %w", name, err)
	}
	w := patch.writeFields()
	setLabel, labelVal := labelPatch(maskedPtr(w, MetricTypeFieldLabel, patch.Label))
	// precision is a case on the write set, not a coalesce: a coalesce reads a
	// nil value as "unchanged", which is what made a set precision permanent.
	if _, err := tx.Exec(ctx, `
		update metric_type set
			label = case when $6::boolean then $2 else label end,
			description  = coalesce($3, description),
			unit         = coalesce($4, unit),
			"precision"  = case when $7::boolean then $5 else "precision" end
		where id = (select id from `+refRows("metric_type", name)+` metric_type where `+catalogRefCol(name)+` = $1)`,
		name, labelVal, maskedPtr(w, MetricTypeFieldDescription, patch.Description), maskedPtr(w, MetricTypeFieldUnit, patch.Unit),
		patch.Precision, setLabel, w.Has(MetricTypeFieldPrecision)); err != nil {
		return nil, fmt.Errorf("storage: update metric type %q: %w", name, err)
	}
	mt, err := scanMetricType(tx.QueryRow(ctx, `select `+metricTypeCols+` from `+refRows("metric_type", name)+` metric_type where `+catalogRefCol(name)+` = $1`, name))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrMetricTypeNotFound
		}
		return nil, fmt.Errorf("storage: reload metric type %q: %w", name, err)
	}
	after, err := catalogAuditImage(ctx, tx, "metric_type", name)
	if err != nil {
		return nil, fmt.Errorf("storage: audit image metric_type %q: %w", name, err)
	}
	// A metric type is addressed by name, but the audit row keys on the uuid the
	// before-image already carries: a rename must not orphan the trail.
	if err := writeAuditRes(ctx, tx, actorID, "update", "metric_type", auditImageID(before), before, after); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit update metric type: %w", err)
	}
	return mt, nil
}

// DeleteMetricType removes a custom metric type and audits it. Official metric
// types are read-only, and one with stored values or an open alarm reading it is
// kept (TypeHeldError).
func (p *PG) DeleteMetricType(ctx context.Context, actorID, name string) (err error) {
	// Any of the waits under holdMetricSeries' limit may be the one that ran out.
	defer func() {
		if lockTimedOut(err) {
			err = ErrTypeBusy
		}
	}()
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin delete metric type: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := guardMetricTypeMutable(ctx, tx, name); err != nil {
		return err
	}
	// Looked at before the writers are held, so a refused delete stops none.
	held := func() error {
		return refuseHeldType(ctx, tx, rules.LaneMetric, "metric_type", name, metricTypeHeldSQL)
	}
	if err := held(); err != nil {
		return err
	}
	if err := holdMetricSeries(ctx, tx); err != nil {
		return err
	}
	if err := held(); err != nil {
		return err
	}
	before, err := catalogAuditImage(ctx, tx, "metric_type", name)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrMetricTypeNotFound
		}
		return fmt.Errorf("storage: audit image metric_type %q: %w", name, err)
	}
	// A savepoint, so a refused delete leaves the transaction readable for
	// naming the calc rules that hold the key.
	if _, err := tx.Exec(ctx, `savepoint type_delete`); err != nil {
		return fmt.Errorf("storage: savepoint: %w", err)
	}
	if err := keepsWhens(ctx, tx, name, func() error {
		// Its series have nothing left in them.
		if _, err := tx.Exec(ctx, `delete from metric_series where metric_type_id = $1`, auditImageID(before)); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `delete from metric_type where id = (select id from `+refRows("metric_type", name)+` metric_type where `+catalogRefCol(name)+` = $1)`, name)
		return err
	}); err != nil {
		if _, rerr := tx.Exec(ctx, `rollback to savepoint type_delete`); rerr == nil {
			if inUse := calcOutputInUse(ctx, tx, rules.LaneMetric, name, err); inUse != nil {
				return inUse
			}
			if typeValueFK(err) {
				return &TypeHeldError{Key: name}
			}
		}
		return fmt.Errorf("storage: delete metric type %q: %w", name, err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "delete", "metric_type", auditImageID(before), before, nil); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit delete metric type: %w", err)
	}
	return nil
}
