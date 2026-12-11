package storage

import (
	"context"
	"time"
)

// ExportSweepStreaksSerially is the sweep with its due streaks acted on one
// transaction each, as the per-mark-serial reference does: what a test holds
// the batched sweep (SweepEventRules) to.
func (p *PG) ExportSweepStreaksSerially(ctx context.Context, now time.Time) error {
	return p.sweepEventRulesWith(ctx, now, p.sweepStreaksSerially, nil)
}
