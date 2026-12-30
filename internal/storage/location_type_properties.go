package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/hyperscaleav/omniglass/internal/updatemask"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// LocationTypeProperty is one line of a location type's declared-property contract: the
// location type exposes this property, optionally with a default, optionally required.
// The property catalog owns data_type and validation, so neither is repeated
// here; a contract row only names the property and how the location type presents it.
type LocationTypeProperty struct {
	ID               string
	LocationTypeID   string
	PropertyTypeName string
	PropertyTypeID   string
	DefaultValue     json.RawMessage // nil when the contract sets no default
	Required         bool
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

// LocationTypePropertySpec is the write payload for one contract line. The property
// is addressed by name, so a spec is complete on its own: there is no separate
// create and update shape (a set is an upsert on the location type/property pair).
type LocationTypePropertySpec struct {
	PropertyTypeName string
	DefaultValue     json.RawMessage
	Required         bool
	// Patch names the fields a partial write changes; nil writes the whole line.
	Patch updatemask.Fields
}

const locationTypePropertyCols = `id, location_type_id, (select pr.name from property_type pr where pr.id = location_type_property.property_type_id) as property_type_name, location_type_property.property_type_id as property_type_id, default_value, required, created_at, updated_at`

func scanLocationTypeProperty(row pgx.Row) (*LocationTypeProperty, error) {
	var (
		pp  LocationTypeProperty
		def []byte // NULL when the contract sets no default
	)
	if err := row.Scan(&pp.ID, &pp.LocationTypeID, &pp.PropertyTypeName, &pp.PropertyTypeID, &def, &pp.Required, &pp.CreatedAt, &pp.UpdatedAt); err != nil {
		return nil, err
	}
	pp.DefaultValue = copyRaw(def)
	return &pp, nil
}

// mapLocationTypePropertyWriteErr translates Postgres constraint violations on a
// contract write into sentinels the caller already handles. The two foreign keys
// are told apart by constraint name so the fault names the side that is missing:
// an unknown location type is ErrTypeNotFound (what the official guard would have
// returned), an unknown property is the catalog's ErrPropertyNotFound.
func mapLocationTypePropertyWriteErr(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505": // unique_violation
			return ErrTypeExists
		case "23503": // foreign_key_violation
			if pgErr.ConstraintName == "location_type_property_property_type_id_fkey" {
				return ErrPropertyTypeNotFound
			}
			return ErrTypeNotFound
		}
	}
	return fmt.Errorf("storage: location type property write: %w", err)
}

// upsertLocationTypePropertyRow writes one contract line, keyed by the unique
// (location_type_id, property_type_name): the first write inserts, a later one revises the
// default and the required flag in place. Shared by the audited operator path
// and the boot-seed path so both keep the same semantics. It runs on any
// querier, so the seed path needs no transaction for its single statement.
func upsertLocationTypePropertyRow(ctx context.Context, q querier, locationTypeID string, spec LocationTypePropertySpec) (*LocationTypeProperty, error) {
	// The classifier-existence guard the product (resolveProductRef) and standard
	// (inline select) rows already had; without it an unknown location type on
	// the seed path was a raw not-null violation rather than ErrTypeNotFound.
	if err := requireCatalogRow(ctx, q, "location_type", locationTypeID); err != nil {
		return nil, err
	}
	if err := contractKeyRef(ctx, q, "property_type", spec.PropertyTypeName); err != nil {
		return nil, err
	}
	if err := requireProperty(ctx, q, spec.PropertyTypeName); err != nil {
		return nil, err
	}
	pp, err := scanLocationTypeProperty(q.QueryRow(ctx, `
		insert into location_type_property (location_type_id, property_type_id, default_value, required)
		values ((select id from `+refRows("location_type", locationTypeID)+` location_type where `+catalogRefCol(locationTypeID)+` = $1), (select id from `+refRows("property_type", spec.PropertyTypeName)+` property_type where `+catalogRefCol(spec.PropertyTypeName)+` = $2), $3, $4)
		on conflict (location_type_id, property_type_id) do update
			set default_value = excluded.default_value,
			    required      = excluded.required,
			    updated_at    = now()
		returning `+locationTypePropertyCols,
		locationTypeID, spec.PropertyTypeName, []byte(spec.DefaultValue), spec.Required))
	if err != nil {
		return nil, mapLocationTypePropertyWriteErr(err)
	}
	return pp, nil
}

// ListLocationTypeProperties returns a location type's declared-property contract, ordered
// by property name. A location type that declares nothing lists empty; an unknown
// location type is indistinguishable from one with an empty contract, since the read
// side has nothing to disclose.
func (p *PG) ListLocationTypeProperties(ctx context.Context, locationTypeID string) ([]LocationTypeProperty, error) {
	rows, err := p.pool.Query(ctx, `select `+locationTypePropertyCols+` from location_type_property where location_type_id = (select id from `+refRows("location_type", locationTypeID)+` location_type where `+catalogRefCol(locationTypeID)+` = $1) order by (select pr.name from property_type pr where pr.id = location_type_property.property_type_id)`, locationTypeID)
	if err != nil {
		return nil, fmt.Errorf("storage: list location type properties %q: %w", locationTypeID, err)
	}
	defer rows.Close()
	out := []LocationTypeProperty{}
	for rows.Next() {
		pp, err := scanLocationTypeProperty(rows)
		if err != nil {
			return nil, fmt.Errorf("storage: scan location type property: %w", err)
		}
		out = append(out, *pp)
	}
	return out, rows.Err()
}

// SetLocationTypeProperty declares a property on a location type (or revises the
// declaration), audited. An unknown location type is ErrTypeNotFound and an
// unknown property is ErrPropertyNotFound. The audit names the location type as the
// resource because the contract belongs to it, with the verb reflecting whether
// this write added the line or revised one already there.
//
// A SHIPPED location type's contract is writable, and the existence check here
// is deliberately not the official guard (#703). A contract line is a row of
// its own in its own table, not a column of the catalog row the fork covers,
// and nothing seeds one: every line in this table was declared by an operator.
// Flipping the shipped types to official when they adopted the fork would
// otherwise have withdrawn a working capability as a side effect, which is the
// one thing an ownership change must not do.
func (p *PG) SetLocationTypeProperty(ctx context.Context, actorID, locationTypeID string, spec LocationTypePropertySpec) (*LocationTypeProperty, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin set location type property: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := requireCatalogRow(ctx, tx, "location_type", locationTypeID); err != nil {
		return nil, err
	}
	// A reserved key is refused as such before its default is judged.
	if err := contractKeyRef(ctx, tx, "property_type", spec.PropertyTypeName); err != nil {
		return nil, err
	}
	if err := checkContractDefault(ctx, tx, spec.PropertyTypeName, spec.DefaultValue); err != nil {
		return nil, err
	}
	// The before-image decides create vs update and gives the audit its old side.
	var before any
	prior, err := scanLocationTypeProperty(tx.QueryRow(ctx,
		`select `+locationTypePropertyCols+` from location_type_property where location_type_id = (select id from `+refRows("location_type", locationTypeID)+` location_type where `+catalogRefCol(locationTypeID)+` = $1) and property_type_id = (select id from `+refRows("property_type", spec.PropertyTypeName)+` property_type where `+catalogRefCol(spec.PropertyTypeName)+` = $2)`+contractLineLock(spec.Patch),
		locationTypeID, spec.PropertyTypeName))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return nil, fmt.Errorf("storage: load location type property %q/%q: %w", locationTypeID, spec.PropertyTypeName, err)
	default:
		before = prior
	}
	if spec.Patch != nil {
		if before == nil {
			return nil, ErrTypeNotFound
		}
		keepContractFields(spec.Patch, prior.DefaultValue, prior.Required, &spec.DefaultValue, &spec.Required)
	}

	pp, err := upsertLocationTypePropertyRow(ctx, tx, locationTypeID, spec)
	if err != nil {
		return nil, err
	}
	verb := "create"
	if before != nil {
		verb = "update"
	}
	if err := writeAuditRes(ctx, tx, actorID, verb, "location_type", locationTypeID, before, pp); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit set location type property: %w", err)
	}
	return pp, nil
}

// DeleteLocationTypeProperty withdraws one property from a location type's contract,
// audited as an update to the location type. An undeclared property is
// ErrTypeNotFound. Shipped types are writable here for the reason
// SetLocationTypeProperty gives.
func (p *PG) DeleteLocationTypeProperty(ctx context.Context, actorID, locationTypeID, propertyName string) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin delete location type property: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := requireCatalogRow(ctx, tx, "location_type", locationTypeID); err != nil {
		return err
	}
	// Delete and capture the before-image in one statement, so the audit records
	// the withdrawn declaration and a missing row is caught without a second read.
	before, err := scanLocationTypeProperty(tx.QueryRow(ctx, `
		delete from location_type_property
		where location_type_id = (select id from `+refRows("location_type", locationTypeID)+` location_type where `+catalogRefCol(locationTypeID)+` = $1) and property_type_id = (select id from `+refRows("property_type", propertyName)+` property_type where `+catalogRefCol(propertyName)+` = $2)
		returning `+locationTypePropertyCols, locationTypeID, propertyName))
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrTypeNotFound
	}
	if err != nil {
		return fmt.Errorf("storage: delete location type property %q/%q: %w", locationTypeID, propertyName, err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "update", "location_type", locationTypeID, before, nil); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit delete location type property: %w", err)
	}
	return nil
}

// UpsertLocationTypeProperty installs one contract line for the boot-seed phase.
// Idempotent, and deliberately unaudited: a seed write is not an operator act.
// No location type contract ships today, so this is the lane a future one would
// arrive on rather than a writer with rows in flight.
func (p *PG) UpsertLocationTypeProperty(ctx context.Context, locationTypeID string, spec LocationTypePropertySpec) error {
	_, err := upsertLocationTypePropertyRow(ctx, p.pool, locationTypeID, spec)
	return err
}
