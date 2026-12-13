package storage

import (
	"context"
	"fmt"
	"time"

	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/freshness"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// ValueAge is one polled, starred value's last sample and how often it is due
// (#3564): the facts freshness.Missing judges.
type ValueAge struct {
	ComponentID string
	Key         string
	Instance    string
	Last        time.Time
	Every       time.Duration
}

// PolledValueAges reads, for every component an endpoint's driver polls, each
// starred value that driver polls: the newest observed sample of each of its
// instances and the poll interval it is due by. A value no poll emits (a
// listener's, pushed to us) has no due time and is not read. A value that was
// never seen has no series and is not read either: it has no due time to be
// overdue against.
func (p *PG) PolledValueAges(ctx context.Context) ([]ValueAge, error) {
	rows, err := p.pool.Query(ctx, `
		select distinct e.component::text, d.spec
		from endpoint e join driver d on d.id = e.driver_id
		where e.component is not null and d.spec is not null`)
	if err != nil {
		return nil, fmt.Errorf("storage: read polled drivers: %w", err)
	}
	type attach struct {
		component string
		spec      []byte
	}
	var attached []attach
	for rows.Next() {
		var a attach
		if err := rows.Scan(&a.component, &a.spec); err != nil {
			rows.Close()
			return nil, fmt.Errorf("storage: scan polled driver: %w", err)
		}
		attached = append(attached, a)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	cat, err := loadDriverCatalog(ctx, p.pool)
	if err != nil {
		return nil, err
	}
	var out []ValueAge
	for _, a := range attached {
		sp, err := driver.Parse(a.spec)
		if err != nil {
			continue
		}
		for key, every := range sp.PolledStarIntervals() {
			lane, ns, ok := cat.ResolveKey(key)
			if !ok {
				continue
			}
			ages, err := p.valueLastSeen(ctx, a.component, key, ns, lane)
			if err != nil {
				return nil, err
			}
			for _, v := range ages {
				v.Every = every
				out = append(out, v)
			}
		}
	}
	return out, nil
}

// valueLastSeen is the newest observed sample of each instance of a key on a
// component, across its sources, in the namespace the search path resolved
// the key to. A key on neither lane reads nothing.
func (p *PG) valueLastSeen(ctx context.Context, componentID, key, namespace, lane string) ([]ValueAge, error) {
	var sql string
	switch lane {
	case "metric":
		sql = `select s.instance, max(n.ts)
			from metric_series s join metric_type k on k.id = s.metric_type_id
			cross join lateral (` + metricNewestRawSQL("s.id") + `) n
			where s.component_id = $1 and s.provenance = 'observed' and k.name = $2 and k.namespace = $3
			group by s.instance`
	case "property":
		sql = `select x.instance, max(x.ts)
			from property x join property_type k on k.id = x.property_type_id
			where x.component_id = $1 and x.provenance = 'observed' and k.name = $2 and k.namespace = $3
			group by x.instance`
	default:
		return nil, nil
	}
	rows, err := p.pool.Query(ctx, sql, componentID, key, namespace)
	if err != nil {
		return nil, fmt.Errorf("storage: read last seen of %q: %w", key, err)
	}
	defer rows.Close()
	var out []ValueAge
	for rows.Next() {
		v := ValueAge{ComponentID: componentID, Key: key}
		if err := rows.Scan(&v.Instance, &v.Last); err != nil {
			return nil, fmt.Errorf("storage: scan last seen: %w", err)
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// MissingReadings is each value's value-missing reading at now: 1 when more
// than count intervals have passed since its last sample, else 0. The value's
// own key is the instance, followed by its instance in brackets when it has
// one. Pure.
func MissingReadings(ages []ValueAge, now time.Time, count int) []PlatformMetric {
	out := make([]PlatformMetric, 0, len(ages))
	for _, a := range ages {
		v := 0.0
		if freshness.Missing(now, a.Last, a.Every, count) {
			v = 1
		}
		out = append(out, PlatformMetric{ComponentID: a.ComponentID, Key: writerclass.ValueMissing,
			Instance: missingInstance(a.Key, a.Instance), Value: v, TS: now})
	}
	return out
}

// missingInstance names the value a reading is about: its key, then its own
// instance in brackets when it has one (uptime, fan-speed[2]).
func missingInstance(key, instance string) string {
	if instance == "" {
		return key
	}
	return key + "[" + instance + "]"
}

// The platform variables the missing-data feature reads (#3564), seeded at
// boot: how many poll intervals a value may be quiet before it reads missing,
// and whether a value that reads missing raises an alarm (0 off, 1 on, set at
// the level that should alarm).
const (
	MissingIntervalsVariable = "missing-value-intervals"
	missingAlarmVariable     = "alarm-on-missing-value"
)

// missingIntervals is the platform's missing-data count: the value of the
// missing-value-intervals variable, the default when it is gone or not a
// whole number of at least one.
func (p *PG) missingIntervals(ctx context.Context) int {
	var v float64
	err := p.pool.QueryRow(ctx, `select (value #>> '{}')::float8 from variable
		where name = $1 and owner_kind = 'platform'`, MissingIntervalsVariable).Scan(&v)
	if err != nil || v < 1 || v != float64(int(v)) {
		return freshness.DefaultMissingIntervals
	}
	return int(v)
}

// RecordMissingValues writes the value-missing reading of every starred value
// a driver polls, at now (#3564): the server's one idea of missing data,
// which a rule then tests. A push-only value is never written.
func (p *PG) RecordMissingValues(ctx context.Context, now time.Time) error {
	ages, err := p.PolledValueAges(ctx)
	if err != nil || len(ages) == 0 {
		return err
	}
	return p.RecordPlatformMetrics(ctx, MissingReadings(ages, now, p.missingIntervals(ctx)))
}
