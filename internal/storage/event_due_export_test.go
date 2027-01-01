package storage

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/rules"
)

// ExportDueMark is one component event due mark, for a test.
type ExportDueMark struct {
	Lane                             string
	Component, Key, Instance, Source string
	TS                               time.Time
}

// ExportSpendDue spends due marks in tx, as an evaluation's transaction does.
func ExportSpendDue(ctx context.Context, tx pgx.Tx, marks []ExportDueMark) error {
	spend := map[seriesMark]time.Time{}
	for _, m := range marks {
		spend[seriesMark{rules.Lane(m.Lane), m.Component, m.Key, m.Instance, m.Source}] = m.TS
	}
	return spendDue(ctx, tx, spend, nil)
}

// ExportSpendRead spends due marks as an evaluation that looked at each series
// read ports as having lost a link, and evaluated it or not.
func ExportSpendRead(ctx context.Context, tx pgx.Tx, marks []ExportDueMark, ports []string, evaluated bool) error {
	spend, read := map[seriesMark]time.Time{}, map[seriesMark]passRead{}
	for _, m := range marks {
		k := seriesMark{rules.Lane(m.Lane), m.Component, m.Key, m.Instance, m.Source}
		spend[k], read[k] = m.TS, passRead{evaluated: evaluated, ports: ports}
	}
	return spendDue(ctx, tx, spend, read)
}

// ExportRekeyDueMarks re-keys the due marks of comps in tx, as a move does.
func ExportRekeyDueMarks(ctx context.Context, tx pgx.Tx, comps []string) error {
	return rekeyDueMarks(ctx, tx, comps)
}

// ExportBackstopBatch is the most due marks one backstop read takes.
const ExportBackstopBatch = backstopBatch

// ExportWriteDueMarks writes a landing's due marks in tx, each mark carrying
// value at its TS, and reports for each mark written whether the write
// unparked it. compare treats every key as one whose unchanged sample moves
// nothing (the on-change path); without it every mark is forced.
func ExportWriteDueMarks(ctx context.Context, p *PG, tx pgx.Tx, marks []ExportDueMark, value float64, compare bool) (map[ExportDueMark]bool, error) {
	ws := make([]wake, len(marks))
	safe := map[string]bool{}
	for i, m := range marks {
		ws[i] = wake{mark: seriesMark{rules.Lane(m.Lane), m.Component, m.Key, m.Instance, m.Source}, s: newestSample{ts: m.TS, value: value}}
		safe[m.Key] = compare
	}
	out, err := p.writeDueMarksOnChange(ctx, tx, ws, safe)
	if err != nil {
		return nil, err
	}
	got := map[ExportDueMark]bool{}
	for _, w := range out {
		got[ExportDueMark{Lane: string(w.mark.lane), Component: w.mark.component, Key: w.mark.key, Instance: w.mark.instance, Source: w.mark.source}] = w.s.unparked
	}
	return got, nil
}

// ExportLockDue takes due marks in tx as an evaluation does before its series
// locks (lockDue).
func ExportLockDue(ctx context.Context, tx pgx.Tx, marks []ExportDueMark) error {
	lock := map[seriesMark]time.Time{}
	for _, m := range marks {
		lock[seriesMark{rules.Lane(m.Lane), m.Component, m.Key, m.Instance, m.Source}] = m.TS
	}
	_, err := lockDue(ctx, tx, lock)
	return err
}

// ExportLockRuleSeries takes a rule's series lock on a component's instance in
// tx, as an evaluation does after its marks.
func ExportLockRuleSeries(ctx context.Context, tx pgx.Tx, ruleID, componentID, instance string) error {
	return lockAdvisory(ctx, tx, ruleSeriesLockKey(ruleID, componentID, instance))
}

// ExportWakeChangedValues wakes a component's rules as a change of its values
// through a record does.
func ExportWakeChangedValues(ctx context.Context, p *PG, componentID string) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := p.rerunRules(ctx, tx, dataChange{kind: changedValues, components: []string{componentID}}); err != nil {
		return err
	}
	return commitWrite(ctx, tx)
}
