package storage

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/relationship"
)

// DerivedCommand is a command a component has through what feeds it: the
// power cycle through its PDU outlet, or the PoE cycle through its switch port
// (#3753). It is the same command a person issues by its type; this says which
// relationship it would go through, so the console can word the choice.
type DerivedCommand struct {
	CommandType    string
	Label          string // "Power cycle through Power Conditioner, outlet 3"
	RelationshipID string
	ViaID, ViaName string
	viaShown       string // the label where it has one
	Noun, Instance string // "outlet", "3"
	// Allowed is false when the caller may not send commands to the feeding
	// component; Reason then says so.
	Allowed bool
	Reason  string
}

// derivedSentence is how a command type's label reads inside a sentence: the
// first word as written, the rest lower case ("PoE Cycle" is "PoE cycle").
func derivedSentence(label string) string {
	words := strings.Fields(label)
	for i := 1; i < len(words); i++ {
		words[i] = strings.ToLower(words[i])
	}
	return strings.Join(words, " ")
}

// ListDerivedCommands reads a component's live power relationships and the
// power operations the feeding component's drivers declare (the commands it can
// send to what it feeds). The feeding component's permission is checked before
// anything about it is read out, as IssueComponentCommand does: one the caller
// cannot read is left out, and one it may not command is listed with a reason
// that names it. For each cycle the caller may send, what an issue would
// refuse now (too many supplies, an outlet that feeds others, one never
// reported, a supply that is down) comes back as allowed false with the same
// reason, from the same functions the issue runs. Anything that changes after
// is still the 409 at issue time. It takes a few statements for each command
// type and none for each relationship.
func (p *PG) ListDerivedCommands(ctx context.Context, componentID string, sc CommandRouteScopes) ([]DerivedCommand, error) {
	rows, err := p.pool.Query(ctx, `
		select distinct dr.spec
		from power_relationship r
		join endpoint e on e.component = r.upstream_component_id
		join driver dr on dr.id = e.driver_id
		where r.downstream_component_id = $1::uuid and r.ended_at is null`, componentID)
	if err != nil {
		return nil, fmt.Errorf("storage: what feeds %s: %w", componentID, err)
	}
	defer rows.Close()
	ops := map[string]bool{}
	for rows.Next() {
		var spec []byte
		if err := rows.Scan(&spec); err != nil {
			return nil, fmt.Errorf("storage: scan what feeds %s: %w", componentID, err)
		}
		sp, err := driver.Parse(spec)
		if err != nil {
			continue
		}
		for _, pv := range sp.Provides {
			if pv.Type == relationship.TypePower {
				for op := range pv.Operations {
					ops[op] = true
				}
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	if len(ops) == 0 {
		return nil, nil
	}
	names := make([]string, 0, len(ops))
	for op := range ops {
		names = append(names, op)
	}
	slices.Sort(names)

	var out []DerivedCommand
	var tooMany *CommandRouteRefusal
	supplies := false
	for _, name := range names {
		ct, err := p.GetCommandType(ctx, name)
		if err != nil {
			continue // a driver names a type the catalog lacks: nothing to offer
		}
		ms, err := readManagers(ctx, p.pool, ct, componentID)
		if err != nil {
			return nil, err
		}
		ms = slices.DeleteFunc(ms, func(m commandManager) bool { return m.relType != relationship.TypePower })
		if len(ms) == 0 {
			continue
		}
		ids := make([]string, len(ms))
		for i, m := range ms {
			ids[i] = m.id
		}
		readable, err := inScopeIDs(ctx, p.pool, componentTable, ids, sc.ComponentRead)
		if err != nil {
			return nil, err
		}
		issuable, err := inScopeIDs(ctx, p.pool, componentTable, ids, sc.CommandIssue)
		if err != nil {
			return nil, err
		}
		if !supplies {
			if tooMany, err = manySuppliesRefusal(ctx, p.pool, componentID); err != nil {
				return nil, err
			}
			supplies = true
		}
		var asked []commandManager
		var askedAt []int
		for i, m := range ms {
			if readable[m.id] && issuable[m.id] && tooMany == nil {
				asked, askedAt = append(asked, m), append(askedAt, i)
			}
		}
		verdicts := map[int]powerVerdict{}
		if len(asked) > 0 {
			vs, err := powerVerdicts(ctx, p.pool, ct, componentID, asked, sc.ComponentRead)
			if err != nil {
				return nil, err
			}
			for j, i := range askedAt {
				verdicts[i] = vs[j]
			}
		}
		for i, m := range ms {
			if !readable[m.id] {
				continue
			}
			d := DerivedCommand{CommandType: name, RelationshipID: m.relationshipID, ViaID: m.id, ViaName: m.name, viaShown: m.label,
				Noun: m.noun, Instance: m.instance, Allowed: true,
				Label: fmt.Sprintf("%s through %s, %s %s", derivedSentence(ct.Label), m.label, m.noun, m.instance)}
			switch {
			case !issuable[m.id]:
				d.Allowed, d.Reason = false, "You may not send commands to "+m.label+"."
			case tooMany != nil:
				d.Allowed, d.Reason = false, tooMany.Reason
			case verdicts[i].why != "":
				d.Allowed, d.Reason = false, verdicts[i].why
			}
			out = append(out, d)
		}
	}
	return out, nil
}
