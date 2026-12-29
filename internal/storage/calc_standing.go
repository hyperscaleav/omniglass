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

// calcValueRef names a calculated value on an owner: the rule its row says
// wrote it, and the type it is of.
type calcValueRef struct{ rule, typeID string }

// calcStandings reads the standing of each value of one lane on one owner, in
// one statement. An owner kind no calc rule runs on has none.
func (p *PG) calcStandings(ctx context.Context, ownerKind, ownerID string, lane rules.Lane, refs []calcValueRef) (map[calcValueRef]CalcStanding, error) {
	if len(refs) == 0 || (ownerKind != rules.OwnerComponent && ownerKind != rules.OwnerSystem) {
		return nil, nil
	}
	ruleIDs, typeIDs := make([]string, len(refs)), make([]string, len(refs))
	for i, r := range refs {
		ruleIDs[i], typeIDs[i] = r.rule, r.typeID
	}
	t := calcTierOf(ownerKind)
	// A table row that has ended, or whose endpoint was deleted, is gone for good, not a value to wait for, so
	// it is no problem of the values worked out from the others.
	staleLive := `exists (select 1 from jsonb_to_recordset(s.stale) as l(component text, instance text)
			where coalesce(l.instance, '') = ''
			or exists (select 1 from endpoint e join table_instance ti on ti.endpoint_id = e.id
				where e.component = l.component::uuid and ti.instance = l.instance and ti.ended_at is null)
			or not (exists (select 1 from endpoint e join table_instance ti on ti.endpoint_id = e.id
					where e.component = l.component::uuid and ti.instance = l.instance and ti.ended_at is not null)
				or exists (select 1 from deleted_endpoint_instance d where d.component_id = l.component::uuid and d.instance = l.instance)))`
	rows, err := p.pool.Query(ctx, `select x.id::text, x.type_id::text, case when x.stands is not null then s.computed_at end,
			case when s.rule_id is null then '`+CalcProblemNotRunning+`'
			     when s.error <> '' then '`+CalcProblemFailing+`'
			     when s.no_members_since is not null then '`+CalcProblemNoMembers+`'
			     when s.stale <> '[]'::jsonb and (s.value is null or `+staleLive+`) then '`+CalcProblemStaleInput+`'
			     when s.missing <> '[]'::jsonb then '`+CalcProblemMissingInput+`'
			     when x.stands < now() - $4::interval then '`+CalcProblemOverdue+`'
			     else '' end
		from (select v.id, v.type_id, `+calcWorkedOutSQL(t, lane, "v.id", "v.type_id", "$1::uuid")+` as stands
			from unnest($2::uuid[], $3::uuid[]) as v(id, type_id)) x
		left join `+t.rule+` r on r.id = x.id and r.`+calcOutputCol(lane)+` = x.type_id
		left join `+t.state+` s on s.rule_id = r.id and s.`+t.ownerCol+` = $1::uuid`, ownerID, ruleIDs, typeIDs, CalcStaleAfter)
	if err != nil {
		return nil, fmt.Errorf("storage: calculated values' standing: %w", err)
	}
	defer rows.Close()
	out := make(map[calcValueRef]CalcStanding, len(refs))
	for rows.Next() {
		var ref calcValueRef
		var s CalcStanding
		if err := rows.Scan(&ref.rule, &ref.typeID, &s.At, &s.Problem); err != nil {
			return nil, fmt.Errorf("storage: scan calculated value's standing: %w", err)
		}
		out[ref] = s
	}
	return out, rows.Err()
}
