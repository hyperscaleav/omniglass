package storage

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// WithLandHook runs hook in a landing's transaction, after its readings are
// judged and before it commits.
func WithLandHook(ctx context.Context, hook func(context.Context, pgx.Tx) error) context.Context {
	return context.WithValue(ctx, landHookKey{}, hook)
}

// ObservedValue, ObservedValueExpr and SameValue are the two readings of an
// observed value and the comparison that must find them equal.
var (
	ObservedValue     = observedValue
	ObservedValueExpr = observedValueExpr
	SameValue         = sameValue
)
