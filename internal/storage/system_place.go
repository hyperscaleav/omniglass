package storage

import (
	"context"
	"fmt"
)

// systemPlaceSQL is the uuid of the location a system is at, as an expression
// over a row of the system table: its own location, or, when it has none, that
// of the nearest system above it that has one (#4030). Null when none does. sys
// is the table's name or alias in the query around it.
//
// The rule is the SQL function system_place, which the record matching and the
// approvals already place a system by, so every read agrees on where a system
// is. It is worked out as it is read and never stored: location_id stays the
// system's own, so a caller can still tell a system with none. The function is
// asked only about a system with no location and a parent, so a placed system
// costs nothing more.
func systemPlaceSQL(sys string) string {
	return `case when ` + sys + `.location_id is null and ` + sys + `.parent_id is not null then system_place(` + sys + `.id) else ` + sys + `.location_id end`
}

// systemPlaces is where each of ids is, by systemPlaceSQL, for a page of rows
// that name systems. A system placed nowhere gets no entry.
func systemPlaces(ctx context.Context, q querier, ids []string) (map[string]string, error) {
	out := map[string]string{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := q.Query(ctx, `select id::text, place::text from (
			select s.id, `+systemPlaceSQL("s")+` as place from system s where s.id = any($1::uuid[])
		) placed where place is not null`, distinctIDs(ids))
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
