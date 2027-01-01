package storage

import "context"

// ExportRecheckGone rechecks a delivered power cycle whose command row is gone,
// as a delete between a pull's read and its stamp leaves it.
func (p *PG) ExportRecheckGone(ctx context.Context, id int64) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	_, _, err = p.recheckSupplies(ctx, tx, []dispatch{{id: id, supply: &supplyDispatch{}}}, []int64{id}, []string{""})
	return err
}

// ExportOpenCommandsOn is what ingest asks of one component's reading of a key.
func (p *PG) ExportOpenCommandsOn(ctx context.Context, arc, key string) (int, error) {
	open, err := openCommandsOn(ctx, p.pool, []commandReading{{ownerKind: "component", arc: arc, key: key}})
	return len(open), err
}
