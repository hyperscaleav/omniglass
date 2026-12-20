package storage

import (
	"context"
	"fmt"
)

// upstreamThroughSQL is the type of the relationship (manages, schedules) a
// row that came through an upstream component relates its owner by (#3633,
// #3739): the word the row names that component with, managed by or
// scheduled by. up is the row's upstream component id and comp and sys its
// owner's component and system id, each an SQL expression ("null" for a kind
// the row cannot have). A live row wins over an ended one, then manages over
// schedules, as a value's origin reads it (originLookup); a row whose pair has
// no relationship left reads empty, which the API says as managed by.
func upstreamThroughSQL(up, comp, sys string) string {
	return `coalesce((select r.relationship_type from ` + recordRows + ` r
		where r.upstream_component_id = ` + up + `
		  and (r.downstream_component_id = ` + comp + ` or r.downstream_system_id = ` + sys + `)
		order by r.ended_at is null desc, r.relationship_type limit 1), '')`
}

// UpstreamThroughs answers how each upstream component relates to an owner it
// reported on (see Gateway), in one read for every pair.
func (p *PG) UpstreamThroughs(ctx context.Context, pairs [][2]string) (map[[2]string]string, error) {
	out := make(map[[2]string]string, len(pairs))
	var ups, owners []string
	for _, pr := range pairs {
		if isUUID(pr[0]) && isUUID(pr[1]) {
			ups, owners = append(ups, pr[0]), append(owners, pr[1])
		}
	}
	if len(ups) == 0 {
		return out, nil
	}
	rows, err := p.pool.Query(ctx, `select u.up::text, u.owner::text, `+upstreamThroughSQL("u.up", "u.owner", "u.owner")+`
		from (select distinct up, owner from unnest($1::uuid[], $2::uuid[]) as x(up, owner)) u`, ups, owners)
	if err != nil {
		return nil, fmt.Errorf("storage: upstream relationship types: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var up, owner, through string
		if err := rows.Scan(&up, &owner, &through); err != nil {
			return nil, fmt.Errorf("storage: scan upstream relationship type: %w", err)
		}
		if through != "" {
			out[[2]string{up, owner}] = through
		}
	}
	return out, rows.Err()
}
