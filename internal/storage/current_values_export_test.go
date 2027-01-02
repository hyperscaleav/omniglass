package storage

import "context"

// ExportSystemOwnValues is the read a system rule makes of its systems' own values.
func (p *PG) ExportSystemOwnValues(ctx context.Context, systems, props, metrics []string) (map[string]map[string]string, error) {
	return p.systemOwnValues(ctx, p.pool, systems, props, metrics)
}
