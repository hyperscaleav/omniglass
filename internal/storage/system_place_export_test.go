package storage

import (
	"context"
	"fmt"
)

// ExportSystemsAt is the systems at each of the locations, as the health
// rollup finds them (systemsAt): system id to location id.
func (p *PG) ExportSystemsAt(ctx context.Context, locations []string) (map[string]string, error) {
	places, systems, err := systemsAt(ctx, p.pool, locations, false)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for i, id := range systems {
		if _, twice := out[id]; twice {
			return nil, fmt.Errorf("system %s is listed twice", id)
		}
		out[id] = places[i]
	}
	return out, nil
}
