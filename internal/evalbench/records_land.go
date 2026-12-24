package evalbench

import (
	"slices"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// landRecord puts one sample of a component the service reports as a record
// into b as the ingest lands it: fanned out under the service's writer, its
// source <service>/<endpoint>, naming the record it came from, on the component
// the record is linked to, or with nothing linked on the record itself.
func landRecord(b *storage.IngestBatch, rec BenchRecord, ser Series, level int, now time.Time) {
	if b.Fanned == nil {
		b.Fanned = &storage.FannedRows{Writer: storage.FanoutWriter(rec.Service)}
	}
	ref := &storage.RecordRef{IdentityKey: storage.IdentityKey{Key: recordKey, Value: rec.Value}, ID: rec.ID}
	kind, owner := "component", ser.Owner
	if rec.Relationship == "" {
		kind, owner = "record", rec.ID
		if n := len(b.Unmatched); n == 0 || b.Unmatched[n-1].Value != rec.Value {
			b.Unmatched = append(b.Unmatched, storage.UnmatchedRecordWrite{ManagedByID: rec.Service, Key: recordKey, Value: rec.Value, FirstAt: now, LastAt: now})
		}
		b.Unmatched[len(b.Unmatched)-1].Count++
	} else if !slices.Contains(b.Fanned.Relationships, rec.Relationship) {
		b.Fanned.Relationships = append(b.Fanned.Relationships, rec.Relationship)
	}
	source := rec.ServiceName + "/" + evalbenchSource
	if ser.Lane == rules.LaneMetric {
		b.Fanned.Metrics = append(b.Fanned.Metrics, storage.MetricSampleWrite{OwnerKind: kind, OwnerID: owner, Key: ser.Key,
			Instance: ser.Instance, Value: ser.Num[level], Source: source, TS: now, Record: ref})
		return
	}
	b.Fanned.Properties = append(b.Fanned.Properties, storage.PropertySampleWrite{OwnerKind: kind, OwnerID: owner, Key: ser.Key,
		Instance: ser.Instance, Value: ser.Text[level], Source: source, TS: now, Record: ref})
}
