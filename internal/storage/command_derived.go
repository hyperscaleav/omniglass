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
// that names it. Three reads however many relationships there are.
func (p *PG) ListDerivedCommands(ctx context.Context, componentID string, sc CommandRouteScopes) ([]DerivedCommand, error) {
	rows, err := p.pool.Query(ctx, `
		select r.id::text, up.id::text, up.name, coalesce(nullif(up.label, ''), up.name), r.upstream_instance, dr.spec
		from power_relationship r
		join component up on up.id = r.upstream_component_id
		join endpoint e on e.component = up.id
		join driver dr on dr.id = e.driver_id
		where r.downstream_component_id = $1::uuid and r.ended_at is null
		order by r.created_at, r.id, e.name`, componentID)
	if err != nil {
		return nil, fmt.Errorf("storage: what feeds %s: %w", componentID, err)
	}
	defer rows.Close()
	var out []DerivedCommand
	seen := map[string]bool{}
	var types []string
	for rows.Next() {
		var rel, id, name, shown, instance string
		var spec []byte
		if err := rows.Scan(&rel, &id, &name, &shown, &instance, &spec); err != nil {
			return nil, fmt.Errorf("storage: scan what feeds %s: %w", componentID, err)
		}
		sp, err := driver.Parse(spec)
		if err != nil {
			continue
		}
		for _, pv := range sp.Provides {
			if pv.Type != relationship.TypePower {
				continue
			}
			for op := range pv.Operations {
				if seen[rel+"/"+op] {
					continue
				}
				seen[rel+"/"+op] = true
				out = append(out, DerivedCommand{CommandType: op, RelationshipID: rel, ViaID: id, ViaName: name, viaShown: shown,
					Noun: strings.TrimSuffix(pv.Instances, "s"), Instance: instance})
				types = append(types, op)
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	if len(out) == 0 {
		return nil, nil
	}
	labels := map[string]string{}
	lr, err := p.pool.Query(ctx, `select name, label from command_type_in_effect() command_type where name = any($1::text[])`, types)
	if err != nil {
		return nil, fmt.Errorf("storage: label the derived commands: %w", err)
	}
	defer lr.Close()
	for lr.Next() {
		var n, l string
		if err := lr.Scan(&n, &l); err != nil {
			return nil, err
		}
		labels[n] = l
	}
	if err := lr.Err(); err != nil {
		return nil, err
	}
	lr.Close()
	ids := make([]string, len(out))
	for i, d := range out {
		ids[i] = d.ViaID
	}
	readable, err := inScopeIDs(ctx, p.pool, componentTable, ids, sc.ComponentRead)
	if err != nil {
		return nil, err
	}
	issuable, err := inScopeIDs(ctx, p.pool, componentTable, ids, sc.CommandIssue)
	if err != nil {
		return nil, err
	}
	kept := out[:0]
	for _, d := range out {
		label, ok := labels[d.CommandType]
		if !ok || !readable[d.ViaID] {
			continue
		}
		d.Label = fmt.Sprintf("%s through %s, %s %s", derivedSentence(label), d.viaShown, d.Noun, d.Instance)
		d.Allowed = issuable[d.ViaID]
		if !d.Allowed {
			d.Reason = "you may not send commands to " + d.viaShown
		}
		kept = append(kept, d)
	}
	slices.SortStableFunc(kept, func(a, b DerivedCommand) int { return strings.Compare(a.CommandType, b.CommandType) })
	return kept, nil
}
