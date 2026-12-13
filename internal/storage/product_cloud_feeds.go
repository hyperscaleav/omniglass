package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// ProductCloudFeed is one cloud that feeds a product (#3562, ADR-3556): a
// cloud driver, and the match key (a registered property type, for example
// ucc-device-id) the cloud names the product's devices by. A product has at
// most one line per cloud driver.
type ProductCloudFeed struct {
	ID         string
	ProductID  string
	DriverID   string
	DriverName string
	MatchKey   string
	MatchKeyID string
	CreatedAt  time.Time
}

const productCloudFeedCols = `f.id, f.product_id, f.driver_id, d.name, pt.name, f.property_type_id, f.created_at`

const productCloudFeedFrom = ` from product_cloud_feed f
	join driver d on d.id = f.driver_id
	join property_type pt on pt.id = f.property_type_id`

func scanProductCloudFeed(row pgx.Row) (*ProductCloudFeed, error) {
	var f ProductCloudFeed
	if err := row.Scan(&f.ID, &f.ProductID, &f.DriverID, &f.DriverName, &f.MatchKey, &f.MatchKeyID, &f.CreatedAt); err != nil {
		return nil, err
	}
	return &f, nil
}

// productCloudFeedAudit is the audit image of a feed line, by name.
type productCloudFeedAudit struct {
	Driver   string `json:"driver"`
	MatchKey string `json:"match_key"`
}

func (f *ProductCloudFeed) audit() productCloudFeedAudit {
	return productCloudFeedAudit{Driver: f.DriverName, MatchKey: f.MatchKey}
}

// productIDOf resolves a product's name or uuid to its uuid, ErrTypeNotFound
// when it names none.
func productIDOf(ctx context.Context, q querier, ref string) (string, error) {
	var id string
	err := q.QueryRow(ctx, `select id from `+refRows("product", ref)+` product where `+catalogRefCol(ref)+` = $1`, ref).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrTypeNotFound
	}
	if err != nil {
		return "", fmt.Errorf("storage: resolve product %q: %w", ref, err)
	}
	return id, nil
}

// ListProductCloudFeeds returns the clouds that feed a product, ordered by
// driver name. An unknown product is ErrTypeNotFound.
func (p *PG) ListProductCloudFeeds(ctx context.Context, productID string) ([]ProductCloudFeed, error) {
	pid, err := productIDOf(ctx, p.pool, productID)
	if err != nil {
		return nil, err
	}
	rows, err := p.pool.Query(ctx, `select `+productCloudFeedCols+productCloudFeedFrom+` where f.product_id = $1 order by d.name`, pid)
	if err != nil {
		return nil, fmt.Errorf("storage: list product cloud feeds %q: %w", productID, err)
	}
	defer rows.Close()
	out := []ProductCloudFeed{}
	for rows.Next() {
		f, err := scanProductCloudFeed(rows)
		if err != nil {
			return nil, fmt.Errorf("storage: scan product cloud feed: %w", err)
		}
		out = append(out, *f)
	}
	return out, rows.Err()
}

// SetProductCloudFeed names a cloud driver as feeding a product by a match
// key, or revises the key of a line already there, audited as an update to the
// product. Official products are read-only (ErrTypeOfficial); an unknown
// product is ErrTypeNotFound, an unknown driver ErrProductRefNotFound, and a
// match key that is no registered property type ErrIdentityBindingKeyUnregistered.
func (p *PG) SetProductCloudFeed(ctx context.Context, actorID, productID, driver, matchKey string) (*ProductCloudFeed, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin set product cloud feed: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := guardTypeMutable(ctx, tx, "product", productID); err != nil {
		return nil, err
	}
	pid, err := productIDOf(ctx, tx, productID)
	if err != nil {
		return nil, err
	}
	driverID, err := resolveDriverRef(ctx, tx, driver)
	if err != nil {
		return nil, err
	}
	keyID, err := identityKeyID(ctx, tx, matchKey)
	if err != nil {
		return nil, err
	}
	var before *ProductCloudFeed
	prior, err := scanProductCloudFeed(tx.QueryRow(ctx, `select `+productCloudFeedCols+productCloudFeedFrom+`
		where f.product_id = $1 and f.driver_id = $2`, pid, driverID))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return nil, fmt.Errorf("storage: load product cloud feed: %w", err)
	default:
		before = prior
	}
	var id string
	if err := tx.QueryRow(ctx, `
		insert into product_cloud_feed (product_id, driver_id, property_type_id) values ($1, $2, $3)
		on conflict (product_id, driver_id) do update set property_type_id = excluded.property_type_id
		returning id`, pid, driverID, keyID).Scan(&id); err != nil {
		return nil, mapProductCloudFeedWriteErr(err)
	}
	after, err := scanProductCloudFeed(tx.QueryRow(ctx, `select `+productCloudFeedCols+productCloudFeedFrom+` where f.id = $1`, id))
	if err != nil {
		return nil, fmt.Errorf("storage: read product cloud feed: %w", err)
	}
	var old any
	if before != nil {
		old = before.audit()
	}
	if err := writeAuditRes(ctx, tx, actorID, "update", "product", pid, old, after.audit()); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit set product cloud feed: %w", err)
	}
	return after, nil
}

// DeleteProductCloudFeed takes a cloud driver off a product's feeds, audited as
// an update to the product. Official products are read-only (ErrTypeOfficial);
// a cloud that does not feed the product is ErrTypeNotFound.
func (p *PG) DeleteProductCloudFeed(ctx context.Context, actorID, productID, driver string) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin delete product cloud feed: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := guardTypeMutable(ctx, tx, "product", productID); err != nil {
		return err
	}
	pid, err := productIDOf(ctx, tx, productID)
	if err != nil {
		return err
	}
	driverID, err := resolveDriverRef(ctx, tx, driver)
	if err != nil {
		return ErrTypeNotFound // no such driver, so no line under it
	}
	before, err := scanProductCloudFeed(tx.QueryRow(ctx, `select `+productCloudFeedCols+productCloudFeedFrom+`
		where f.product_id = $1 and f.driver_id = $2`, pid, driverID))
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrTypeNotFound
	}
	if err != nil {
		return fmt.Errorf("storage: load product cloud feed: %w", err)
	}
	if _, err := tx.Exec(ctx, `delete from product_cloud_feed where id = $1`, before.ID); err != nil {
		return fmt.Errorf("storage: delete product cloud feed: %w", err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "update", "product", pid, before.audit(), nil); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit delete product cloud feed: %w", err)
	}
	return nil
}

func mapProductCloudFeedWriteErr(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23503" {
		return ErrProductRefNotFound
	}
	return fmt.Errorf("storage: product cloud feed write: %w", err)
}
