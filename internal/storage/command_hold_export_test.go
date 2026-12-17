package storage

import "context"

// ExportEndCommandHolds is the hold half of SweepCommandSettlements.
func (p *PG) ExportEndCommandHolds(ctx context.Context) error { return p.endCommandHolds(ctx) }
