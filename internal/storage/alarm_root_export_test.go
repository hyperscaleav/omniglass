package storage

import "context"

// ExportRecheckRoots is the sweep's check of the alarms below a removed
// relationship, by itself.
func (p *PG) ExportRecheckRoots(ctx context.Context) error { return p.recheckRoots(ctx) }
