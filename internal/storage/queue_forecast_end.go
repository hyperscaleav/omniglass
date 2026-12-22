package storage

import (
	"context"
	"fmt"

	"github.com/hyperscaleav/omniglass/internal/scope"
)

// EndQueueForecastAlarms ends the firings and closes the open alarms of the
// named rule on the queues for which ends(component, instance) is true, each with reason and message. It is for a forecast that is no longer
// written (#3613), or is now written on another server's component (#3435):
// nothing would ever clear what it left open. The alarm row
// stays as history, with the reason; the evaluator's own transition writes no
// audit row (#3357).
func (p *PG) EndQueueForecastAlarms(ctx context.Context, rule string, ends func(component, instance string) bool, reason, message string) error {
	r, err := p.GetEventRule(ctx, rule, scope.Set{All: true})
	if err != nil || r == nil {
		return err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin end queue forecast alarms: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	keep := func(o *ruleOwner, instance string) (bool, error) { return !ends(o.comp.ID, instance), nil }
	if err := p.endFiringsWith(ctx, tx, "", *r, "", keep, clearCause{reason: reason, message: message}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
