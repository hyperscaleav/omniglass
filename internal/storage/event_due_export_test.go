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
	return spendDue(ctx, tx, spend)
}

// ExportRekeyDueMarks re-keys the due marks of comps in tx, as a move does.
func ExportRekeyDueMarks(ctx context.Context, tx pgx.Tx, comps []string) error {
	return rekeyDueMarks(ctx, tx, comps)
}

// ExportBackstopBatch is the most due marks one backstop read takes.
const ExportBackstopBatch = backstopBatch
