package storage

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/sim/impair"
)

// ErrSimImpairmentInvalid is an impairment the network could not apply (a
// negative latency, jitter above latency, loss past 100%).
var ErrSimImpairmentInvalid = errors.New("storage: invalid simulator impairment")

// GetSimImpairment reads what is broken on a simulated component, by its
// already-resolved id; a healthy device reads as the zero impairment.
func (p *PG) GetSimImpairment(ctx context.Context, componentID string) (impair.Impairment, error) {
	var imp impair.Impairment
	err := p.pool.QueryRow(ctx, `select unplugged, latency_ms, jitter_ms, loss_pct::float8, rate_kbit, faults
		from sim_impairment where component_id = $1`, componentID).
		Scan(&imp.Unplugged, &imp.LatencyMs, &imp.JitterMs, &imp.LossPct, &imp.RateKbit, &imp.Faults)
	if errors.Is(err, pgx.ErrNoRows) {
		return impair.Impairment{}, nil
	}
	if err != nil {
		return impair.Impairment{}, fmt.Errorf("storage: sim impairment of %s: %w", componentID, err)
	}
	return imp.Normalized(), nil
}

// faultsJSON is a component's planted faults as the column stores them: an
// array, empty for none.
func faultsJSON(fs []impair.ComponentFault) []impair.ComponentFault {
	if fs == nil {
		return []impair.ComponentFault{}
	}
	return fs
}

// SetSimImpairment records what is broken on a simulated component (by its
// already-resolved id, scope checked by the caller), audited in the same
// transaction, and returns it as stored (loss to hundredths, faults by name).
// It replaces the whole impairment, its device faults (#3175) with it; the
// zero impairment clears it, so a healthy device has no row. Whether a fault
// is one the component's family declares is the caller's to check. through is the
// component the change was asked of when this one answers for it everywhere:
// whatever was left on that one is applied by nothing, so it is cleared with the
// write, and does not come back when it answers for itself again.
func (p *PG) SetSimImpairment(ctx context.Context, actorID, componentID string, imp impair.Impairment, through ...string) (impair.Impairment, error) {
	imp = imp.Normalized()
	if err := imp.Validate(); err != nil {
		return impair.Impairment{}, fmt.Errorf("%w: %v", ErrSimImpairmentInvalid, err)
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return impair.Impairment{}, fmt.Errorf("storage: begin set sim impairment: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// The old value is read under the row's lock, so the audit's before
	// is the state this write replaced.
	var old impair.Impairment
	err = tx.QueryRow(ctx, `select unplugged, latency_ms, jitter_ms, loss_pct::float8, rate_kbit, faults
		from sim_impairment where component_id = $1 for update`, componentID).
		Scan(&old.Unplugged, &old.LatencyMs, &old.JitterMs, &old.LossPct, &old.RateKbit, &old.Faults)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return impair.Impairment{}, fmt.Errorf("storage: sim impairment of %s: %w", componentID, err)
	}
	if imp.IsZero() {
		if _, err := tx.Exec(ctx, `delete from sim_impairment where component_id = $1`, componentID); err != nil {
			return impair.Impairment{}, fmt.Errorf("storage: clear sim impairment of %s: %w", componentID, err)
		}
	} else if _, err := tx.Exec(ctx, `insert into sim_impairment (component_id, unplugged, latency_ms, jitter_ms, loss_pct, rate_kbit, faults)
		values ($1, $2, $3, $4, $5, $6, $7)
		on conflict (component_id) do update set unplugged = excluded.unplugged, latency_ms = excluded.latency_ms,
			jitter_ms = excluded.jitter_ms, loss_pct = excluded.loss_pct, rate_kbit = excluded.rate_kbit, faults = excluded.faults,
			updated_at = now()`,
		componentID, imp.Unplugged, imp.LatencyMs, imp.JitterMs, imp.LossPct, imp.RateKbit, faultsJSON(imp.Faults)); err != nil {
		return impair.Impairment{}, fmt.Errorf("storage: set sim impairment of %s: %w", componentID, err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "update", "sim_impairment", componentID, old, imp); err != nil {
		return impair.Impairment{}, err
	}
	for _, throughID := range through {
		var left impair.Impairment
		err := tx.QueryRow(ctx, `delete from sim_impairment where component_id = $1
			returning unplugged, latency_ms, jitter_ms, loss_pct::float8, rate_kbit, faults`, throughID).
			Scan(&left.Unplugged, &left.LatencyMs, &left.JitterMs, &left.LossPct, &left.RateKbit, &left.Faults)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return impair.Impairment{}, fmt.Errorf("storage: clear sim impairment of %s: %w", throughID, err)
		}
		if err := writeAuditRes(ctx, tx, actorID, "update", "sim_impairment", throughID, left, impair.Impairment{}); err != nil {
			return impair.Impairment{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return impair.Impairment{}, fmt.Errorf("storage: commit sim impairment: %w", err)
	}
	return imp, nil
}
