package storage

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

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

// SimThrough is the component a change was asked of when another one's simulation
// answers for it. Applied is whether it still answers for itself on another
// outpost, where what is stored on it is in force.
type SimThrough struct {
	ComponentID string
	Applied     bool
}

// SetSimImpairment records what is broken on a simulated component (by its
// already-resolved id, scope checked by the caller), audited in the same
// transaction, and returns it as stored (loss to hundredths, faults by name).
// It replaces the whole impairment, its device faults (#3175) with it; the
// zero impairment clears it, so a healthy device has no row. Whether a fault
// is one the component's family declares is the caller's to check. The component
// the change was asked of, when this one answers for it, takes the same change
// where its own is in force, and is cleared where nothing applies it, so a break
// left on it does not come back.
func (p *PG) SetSimImpairment(ctx context.Context, actorID, componentID string, imp impair.Impairment, through ...SimThrough) (impair.Impairment, error) {
	imp = imp.Normalized()
	if err := imp.Validate(); err != nil {
		return impair.Impairment{}, fmt.Errorf("%w: %v", ErrSimImpairmentInvalid, err)
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return impair.Impairment{}, fmt.Errorf("storage: begin set sim impairment: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	writes := map[string]impair.Impairment{componentID: imp}
	for _, t := range through {
		writes[t.ComponentID] = impair.Impairment{}
		if t.Applied {
			writes[t.ComponentID] = imp
		}
	}
	// In id order, so two changes that share a component take its row in turn.
	for _, id := range slices.Sorted(maps.Keys(writes)) {
		if err := setSimImpairmentTx(ctx, tx, actorID, id, writes[id], id == componentID); err != nil {
			return impair.Impairment{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return impair.Impairment{}, fmt.Errorf("storage: commit sim impairment: %w", err)
	}
	return imp, nil
}

// setSimImpairmentTx writes one component's impairment and its audit row. asked
// is whether it is the change itself, audited even when it changes nothing.
func setSimImpairmentTx(ctx context.Context, tx pgx.Tx, actorID, componentID string, imp impair.Impairment, asked bool) error {
	// The old value is read under the row's lock, so the audit's before
	// is the state this write replaced.
	var old impair.Impairment
	err := tx.QueryRow(ctx, `select unplugged, latency_ms, jitter_ms, loss_pct::float8, rate_kbit, faults
		from sim_impairment where component_id = $1 for update`, componentID).
		Scan(&old.Unplugged, &old.LatencyMs, &old.JitterMs, &old.LossPct, &old.RateKbit, &old.Faults)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("storage: sim impairment of %s: %w", componentID, err)
	}
	if !asked && old.Normalized().Equal(imp) {
		return nil
	}
	if imp.IsZero() {
		if _, err := tx.Exec(ctx, `delete from sim_impairment where component_id = $1`, componentID); err != nil {
			return fmt.Errorf("storage: clear sim impairment of %s: %w", componentID, err)
		}
	} else if _, err := tx.Exec(ctx, `insert into sim_impairment (component_id, unplugged, latency_ms, jitter_ms, loss_pct, rate_kbit, faults)
		values ($1, $2, $3, $4, $5, $6, $7)
		on conflict (component_id) do update set unplugged = excluded.unplugged, latency_ms = excluded.latency_ms,
			jitter_ms = excluded.jitter_ms, loss_pct = excluded.loss_pct, rate_kbit = excluded.rate_kbit, faults = excluded.faults,
			updated_at = now()`,
		componentID, imp.Unplugged, imp.LatencyMs, imp.JitterMs, imp.LossPct, imp.RateKbit, faultsJSON(imp.Faults)); err != nil {
		return fmt.Errorf("storage: set sim impairment of %s: %w", componentID, err)
	}
	return writeAuditRes(ctx, tx, actorID, "update", "sim_impairment", componentID, old, imp)
}
