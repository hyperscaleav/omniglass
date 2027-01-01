package storage

import (
	"context"
	"fmt"
)

// systemPlaces is where each of ids is, for a page of rows that name systems.
// It is the system's own location and no other's (#4569). A system with none
// gets no entry.
func systemPlaces(ctx context.Context, q querier, ids []string) (map[string]string, error) {
	out := map[string]string{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := q.Query(ctx, `select id::text, location_id::text from system
		where id = any($1::uuid[]) and location_id is not null`, distinctIDs(ids))
	if err != nil {
		return nil, fmt.Errorf("storage: resolve where %d systems are: %w", len(ids), err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, at string
		if err := rows.Scan(&id, &at); err != nil {
			return nil, fmt.Errorf("storage: scan where a system is: %w", err)
		}
		out[id] = at
	}
	return out, rows.Err()
}
