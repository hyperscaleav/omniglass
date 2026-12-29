package storage

import (
	"context"
	"fmt"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
)

// Why a calculated value may no longer be true (#4268): what stopped its rule
// from working it out on this owner, or what the rule had to leave out.
const (
	CalcProblemFailing      = "failing"       // the last computation gave an error
	CalcProblemNoMembers    = "no_members"    // the system has no member to read
	CalcProblemStaleInput   = "stale_input"   // an input was not seen inside CalcStaleAfter
	CalcProblemMissingInput = "missing_input" // an input has no value
	CalcProblemOverdue      = "overdue"       // not worked out inside CalcStaleAfter, though due
	CalcProblemNotRunning   = "not_running"   // the rule is off, unbound or gone
)

// CalcStanding is where a calculated value stands on one owner: when its rule
// last worked it out, and what is wrong with it, "" when nothing is. A value is
// stored only when it moves, so its sample's time says when it last changed,
// never whether it still stands.
type CalcStanding struct {
	At      *time.Time
	Problem string
}

// calcStandings reads the standing of each rule's value on one owner, by rule
// id, in one statement. An owner kind no calc rule runs on has none.
func (p *PG) calcStandings(ctx context.Context, ownerKind, ownerID string, ruleIDs []string) (map[string]CalcStanding, error) {
	if len(ruleIDs) == 0 || (ownerKind != rules.OwnerComponent && ownerKind != rules.OwnerSystem) {
		return nil, nil
	}
	t := calcTierOf(ownerKind)
	rows, err := p.pool.Query(ctx, `select x.id::text, case when x.stands is not null then s.computed_at end,
			case when s.rule_id is null then '`+CalcProblemNotRunning+`'
			     when s.error <> '' then '`+CalcProblemFailing+`'
			     when s.no_members_since is not null then '`+CalcProblemNoMembers+`'
			     when s.stale <> '[]'::jsonb then '`+CalcProblemStaleInput+`'
			     when s.missing <> '[]'::jsonb then '`+CalcProblemMissingInput+`'
			     when x.stands < now() - $3::interval then '`+CalcProblemOverdue+`'
			     else '' end
		from (select r.id, `+calcWorkedOutSQL(t, "r.id", "$1::uuid")+` as stands
			from (select distinct unnest($2::uuid[]) as id) r) x
		left join `+t.state+` s on s.rule_id = x.id and s.`+t.ownerCol+` = $1::uuid`, ownerID, ruleIDs, CalcStaleAfter)
	if err != nil {
		return nil, fmt.Errorf("storage: calculated values' standing: %w", err)
	}
	defer rows.Close()
	out := make(map[string]CalcStanding, len(ruleIDs))
	for rows.Next() {
		var id string
		var s CalcStanding
		if err := rows.Scan(&id, &s.At, &s.Problem); err != nil {
			return nil, fmt.Errorf("storage: scan calculated value's standing: %w", err)
		}
		out[id] = s
	}
	return out, rows.Err()
}
