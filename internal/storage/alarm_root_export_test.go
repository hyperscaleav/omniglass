package storage

import "context"

// ExportRecheckRoots is the sweep's check of the alarms below a removed
// relationship, by itself.
func (p *PG) ExportRecheckRoots(ctx context.Context) error { return p.recheckRoots(ctx) }

// ExportRootRound finds the root of one open alarm as its raise does, and
// takes in the open alarms below it, in a transaction of its own.
func (p *PG) ExportRootRound(ctx context.Context, alarmID string) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := noJIT(ctx, tx); err != nil {
		return err
	}
	if _, err := rootRoundTx(ctx, tx, []string{alarmID}, true); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ExportRoundTakes is the open alarms the round of one open alarm would lock
// and look at again, in a transaction that is thrown away.
func (p *PG) ExportRoundTakes(ctx context.Context, alarmID string) ([]string, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	round, _, err := readRound(ctx, tx, []string{alarmID}, true)
	return round.Adopt, err
}

// ExportCollectStrings reads a query's one text column.
var ExportCollectStrings = collectStrings

// ExportRelationshipReads is the busy reads of what a component relies on, by
// name, each with arguments that start at one component.
func ExportRelationshipReads(component string) map[string][]any {
	one := []string{component}
	return map[string][]any{
		"the root round":            {roundInputsSQL, one, true},
		"the recheck":               {quietBelowSQL, one},
		"the walk of a reboot":      {holdWalkSQL, one, []bool{false}},
		"the walk of a power cycle": {holdWalkSQL, one, []bool{true}},
	}
}
