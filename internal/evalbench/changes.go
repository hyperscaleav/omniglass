package evalbench

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
)

// What a run did to the alarms, rule by rule, and how big its systems are
// (#3618). A kind's count of transitions says how much work the rules did;
// the fit also needs to know which rule's alarms moved, so each step
// counts the alarms each rule opened and cleared in its measured window. A
// system's cost grows with its members, so each step records how many
// members the systems of its fleet have.

// RuleChanges is one rule's alarm changes in a step's measured window: the
// alarms it opened and the alarms it cleared. Kind is the owner the rule
// binds to (component or system); Rule is its name, ID its id.
type RuleChanges struct {
	Kind    string `json:"kind"`
	Rule    string `json:"rule"`
	ID      string `json:"id"`
	Opened  int64  `json:"opened"`
	Cleared int64  `json:"cleared"`
}

// readAlarmChanges counts, for each rule that raised an alarm, the alarms
// raised and the alarms cleared since from (the database's time; the zero
// time counts them all), in rule order. A rule with no change in the window
// is left out.
func readAlarmChanges(ctx context.Context, conn *pgx.Conn, from time.Time) ([]RuleChanges, error) {
	rows, err := conn.Query(ctx, `
		select 'component', r.name, r.id::text, count(*) filter (where a.raised_at >= $1), count(*) filter (where a.cleared_at >= $1)
		from alarm a join component_event_rule r on r.id = a.raised_by_rule_id group by r.name, r.id
		union all
		select 'system', r.name, r.id::text, count(*) filter (where a.raised_at >= $1), count(*) filter (where a.cleared_at >= $1)
		from alarm a join system_event_rule r on r.id = a.system_event_rule_id group by r.name, r.id
		order by 1, 2, 3`, from)
	if err != nil {
		return nil, fmt.Errorf("evalbench: count the alarm changes by rule: %w", err)
	}
	defer rows.Close()
	var out []RuleChanges
	for rows.Next() {
		var c RuleChanges
		if err := rows.Scan(&c.Kind, &c.Rule, &c.ID, &c.Opened, &c.Cleared); err != nil {
			return nil, err
		}
		if c.Opened+c.Cleared > 0 {
			out = append(out, c)
		}
	}
	return out, rows.Err()
}

// MemberCount is how many systems have that many members.
type MemberCount struct {
	Members int `json:"members"`
	Systems int `json:"systems"`
}

// MembersPerSystem is the members (components in a slot) of the systems of a
// fleet: how many systems, the mean, the fewest and most, and the whole
// distribution, fewest members first.
type MembersPerSystem struct {
	Systems      int           `json:"systems"`
	Mean         float64       `json:"mean"`
	Min          int           `json:"min"`
	Max          int           `json:"max"`
	Distribution []MemberCount `json:"distribution"`
}

// membersOf is the distribution of the member counts, one per system; the
// zero value for no systems.
func membersOf(counts []int) MembersPerSystem {
	if len(counts) == 0 {
		return MembersPerSystem{}
	}
	by := map[int]int{}
	total := 0
	for _, n := range counts {
		by[n]++
		total += n
	}
	out := MembersPerSystem{Systems: len(counts), Mean: round2(float64(total) / float64(len(counts))),
		Min: slices.Min(counts), Max: slices.Max(counts)}
	for n, s := range by {
		out.Distribution = append(out.Distribution, MemberCount{Members: n, Systems: s})
	}
	sort.Slice(out.Distribution, func(i, j int) bool { return out.Distribution[i].Members < out.Distribution[j].Members })
	return out
}

// readMembers is the members of each fleet system of the database at conn, the
// platform's own system left out (as countSystems leaves it out).
func readMembers(ctx context.Context, conn *pgx.Conn) (MembersPerSystem, error) {
	rows, err := conn.Query(ctx, `select count(m.id)::int from system s left join system_type st on st.id = s.system_type_id
		left join membership_relationship m on m.downstream_system_id = s.id and m.upstream_component_id is not null
		where not (st.namespace is not distinct from 'builtin' and st.name is not distinct from 'platform')
		group by s.id`)
	if err != nil {
		return MembersPerSystem{}, fmt.Errorf("evalbench: count the members of each system: %w", err)
	}
	counts, err := pgx.CollectRows(rows, pgx.RowTo[int])
	if err != nil {
		return MembersPerSystem{}, err
	}
	return membersOf(counts), nil
}
