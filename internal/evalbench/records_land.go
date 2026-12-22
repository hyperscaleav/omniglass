package evalbench

import (
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// landRecord puts one sample of a component the service reports as a record
// into b as the ingest lands a service's report (#3820): on the service,
// under the record's key and value (storage.RecordInstance), naming the relationship that links the record to
// the component. The component reads it, and its rules evaluate it, through
// that relationship.
func landRecord(b *storage.IngestBatch, rec BenchRecord, ser Series, level int, now time.Time) {
	kept := &storage.KeptRecord{Relationship: rec.Relationship}
	if ser.Lane == rules.LaneMetric {
		b.Metrics = append(b.Metrics, storage.MetricSampleWrite{OwnerKind: "component", OwnerID: rec.Service, Key: ser.Key,
			Instance: storage.RecordInstance(rec.KeyID, rec.Value, ""), Value: ser.Num[level], Source: evalbenchSource, TS: now, Record: kept})
		return
	}
	b.Properties = append(b.Properties, storage.PropertySampleWrite{OwnerKind: "component", OwnerID: rec.Service, Key: ser.Key,
		Instance: storage.RecordInstance(rec.KeyID, rec.Value, ""), Value: ser.Text[level], Source: evalbenchSource, TS: now, Record: kept})
}
