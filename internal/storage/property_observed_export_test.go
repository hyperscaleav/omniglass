package storage

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// ExportStampObserved runs the ingest's observed stamp for one component
// series on tx, for a test that inspects how the stamp's write lands.
func ExportStampObserved(ctx context.Context, tx pgx.Tx, component, key, instance, observer string, at time.Time) error {
	return stampObserved(ctx, tx, []observedSeries{{kind: "component", arc: component, key: key, instance: instance, observer: observer, at: at}}, "observed", polledReadings{})
}
