package storage

import "context"

// ToldPlaces is the places a notice about each system reaches people through.
func (p *PG) ToldPlaces(ctx context.Context, ids []string) (map[string][]string, error) {
	return systemPlaceChains(ctx, p.pool, ids)
}
