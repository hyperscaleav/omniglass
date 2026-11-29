package storage

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5"
)

// RekeyedReason is the reason an alarm open when its series moved to the
// empty instance was closed with (#2885, ADR-2877 point 2): the one-time
// migration 20261129014821 closes it, audited as the platform, and the rule
// raises afresh on the new key at the series' next sample.
const RekeyedReason = "re-keyed by ADR-2877"

// HealRekeyedHealth recomputes, at boot, the health of every component the
// re-key migration closed an alarm on whose recorded health has not moved
// since: the rollup is the server's to compute (recomputeChain), so the
// migration that closed the alarm in SQL left the component's recorded
// verdict, and its systems' and locations', as the open alarm made it. A
// component whose verdict a later write already recorded is passed. A
// recompute that finds the verdict unchanged records nothing, so such a
// component is read again at a later boot, at the cost of one recompute. It
// reports how many components it recomputed.
func (p *PG) HealRekeyedHealth(ctx context.Context) (int, error) {
	rows, err := p.pool.Query(ctx, `
		select distinct a.component_id::text from alarm a
		where a.cleared_at is not null and a.raised_by_rule_id is not null
		  and exists (select 1 from audit_log l where l.resource = 'alarm' and l.resource_id = a.id::text
			and l.verb = 'update' and l.new->>'reason' = $1)
		  and not exists (select 1 from property h where h.component_id = a.component_id
			and h.property_type_id = (select id from property_type_in_effect() t where t.name = $2)
			and h.instance = '' and h.provenance = 'calculated' and h.ts >= a.cleared_at)`,
		RekeyedReason, healthKey)
	if err != nil {
		return 0, fmt.Errorf("storage: read the components a re-key closed an alarm on: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return 0, fmt.Errorf("storage: read the components a re-key closed an alarm on: %w", err)
	}
	for _, id := range ids {
		err := pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error { return p.RecomputeHealth(ctx, tx, id) })
		if err != nil {
			slog.Warn("a component a re-key closed an alarm on could not have its health recomputed; its next alarm change recomputes it",
				"component", id, "error", err.Error())
		}
	}
	return len(ids), nil
}
