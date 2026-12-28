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

// systemsAt is systemPlaceSQL read from the other end: the systems at the
// locations ids, and which one each is at, as two lists side by side. With
// beneath, the locations under those count too. It is the systems with the
// location as their own, then the systems inside those that have none, and so
// on down, as many levels as system_place looks up. It starts from the
// locations, so it reads the systems at them and no others, where asking
// system_place about every system would read them all.
// TestSystemsAtALocationMatchWhereEachSystemIs holds the two to one answer.
//
// It is a read of its own, and what reads the health of the systems takes the
// two lists: Postgres guesses the rows of a recursive walk at many times what
// it finds, and over that guess it compiles the statement around it, for most of
// a second at a location of 3,000 (TestQueryCostOfASystemGoingDownAmongManyAtItsLocation).
func systemsAt(ctx context.Context, q querier, ids []string, beneath bool) (places, systems []string, err error) {
	err = q.QueryRow(ctx, `with recursive loc(id) as (
			select unnest($1::uuid[])
			union
			select c.id from location c join loc on c.parent_id = loc.id where $2
		), placed(place, id, hops) as (
			select s.location_id, s.id, 1 from system s where s.location_id in (select id from loc)
			union all
			select o.place, s.id, o.hops + 1 from placed o join system s on s.parent_id = o.id
			where s.location_id is null and o.hops < 64
		) select coalesce(array_agg(place::text), '{}'), coalesce(array_agg(id::text), '{}') from placed`, ids, beneath).Scan(&places, &systems)
	if err != nil {
		return nil, nil, fmt.Errorf("storage: systems at %d locations: %w", len(ids), err)
	}
	return places, systems, nil
}

// systemPlace is where one system is, nil when it is placed nowhere.
func systemPlace(ctx context.Context, q querier, id string) (*string, error) {
	places, err := systemPlaces(ctx, q, []string{id})
	if err != nil {
		return nil, err
	}
	if at, ok := places[id]; ok {
		return &at, nil
	}
	return nil, nil
}

// systemsPlacedBy is the system id and every system placed by it: those inside
// it with no location of their own, all the way down. When id's place changes,
// so does theirs.
func systemsPlacedBy(ctx context.Context, q querier, id string) ([]ownerRef, error) {
	rows, err := q.Query(ctx, `with recursive sub(id) as (
			select $1::uuid
			union
			select s.id from system s join sub on s.parent_id = sub.id where s.location_id is null
		) select s.id, s.name from sub join system s on s.id = sub.id`, id)
	if err != nil {
		return nil, fmt.Errorf("storage: systems placed by %s: %w", id, err)
	}
	defer rows.Close()
	return scanOwnerRefs(rows, "systems placed by another")
}
