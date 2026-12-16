package storage

import "context"

// ExportHorizon is a reconcile's horizon, fed by the bounds Postgres gives.
type ExportHorizon struct{ h reconcileHorizon }

// Pass asks Postgres what a reconcile pass asks and records newest id hi.
func (e *ExportHorizon) Pass(ctx context.Context, p *PG, hi int64) (int64, error) {
	own, err := p.passTransaction(ctx)
	if err != nil {
		return 0, err
	}
	var xmin uint64
	if err := p.pool.QueryRow(ctx, `select `+oldestRunningSQL).Scan(&xmin); err != nil {
		return 0, err
	}
	return e.h.pass(hi, xmin, own), nil
}
