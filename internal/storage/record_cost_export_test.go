package storage

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/rules"
)

// ExportReadCalcInput reads one property input of a component as a calc rule
// reads it (readCalcInput), in tx, so a test can measure what it costs.
func ExportReadCalcInput(ctx context.Context, tx pgx.Tx, componentID, key, keyID string) ([]any, error) {
	vs, _, _, err := readCalcInput(ctx, tx, calcOwner{kind: rules.OwnerComponent, id: componentID},
		rules.TypedInput{Key: key, KeyID: keyID, Lane: rules.LaneProperty, ValueType: rules.ValueText}, false, "14")
	return vs, err
}
