package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// PlatformMetric is one observation Omniglass makes of one of its own parts
// (#1094, first written by #1625): a platform key's value on a platform
// component, at a time. The instance discriminates where the key does, and
// is empty otherwise. Source is empty for the process's own measure; the dev
// seed names itself when it lays down history for a capture (#1790), so a
// seeded series stays apart from the measured one.
type PlatformMetric struct {
	ComponentID string
	Key         string
	Instance    string
	Value       float64
	TS          time.Time
	Source      string
}

// RecordPlatformMetrics lands the process's own observations as the platform
// components' metric series, observed, written by the process (the platform
// writer class), so the gateway refuses a key the process does not write. It
// is the one write every server-side platform measure goes through: an outpost's
// check-in age today, the server's own figures and an outpost's command queue in
// the slices after (#1626, #1627).
//
// Each component's rows land in a transaction of their own, as
// RecordWebhookCounts does, so a refusal costs only its own rows: a component
// gone since its rows were read (an outpost deleted between the read and the
// write) is dropped, and every other component's rows still land. A row
// dated into a day with no partition makes the day and is retried, as the
// ingest's write is (a capture's seeded hour reaching back past midnight
// before the server's boot rolls yesterday in, #1790). Any other failure is
// returned, after the rest have been tried.
func (p *PG) RecordPlatformMetrics(ctx context.Context, rows []PlatformMetric) error {
	byComponent := map[string][]MetricSampleWrite{}
	var order []string
	for _, r := range rows {
		if _, seen := byComponent[r.ComponentID]; !seen {
			order = append(order, r.ComponentID)
		}
		byComponent[r.ComponentID] = append(byComponent[r.ComponentID], MetricSampleWrite{OwnerKind: "component",
			OwnerID: r.ComponentID, Key: r.Key, Instance: r.Instance, Value: r.Value, Source: r.Source, TS: r.TS})
	}
	var errs []error
	for _, id := range order {
		writes := byComponent[id]
		write := func() error {
			return p.sampleWrite(ctx, "record platform metrics", func(ctx context.Context, tx pgx.Tx) error {
				return p.writeMetricSamples(ctx, tx, gatewayWriter(writerclass.Process), writes)
			})
		}
		err := write()
		if isPartitionRoutingMiss(err) {
			if err = p.landMetricDays(ctx, writes); err == nil {
				err = write()
			}
		}
		if err != nil && !errors.Is(err, ErrComponentNotFound) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// PlatformMetricInstancesAt reads the instances of key on a platform component
// whose newest observed sample reads value, in name order. The retention loop
// seeds its behind set from it at start (#1673), so a restart does not lose
// the lanes the last pass flagged. A component with none reads nil.
func (p *PG) PlatformMetricInstancesAt(ctx context.Context, componentID, key string, value float64) ([]string, error) {
	lane, err := p.metricLane(ctx, p.pool)
	if err != nil {
		return nil, err
	}
	rows, err := p.pool.Query(ctx, `
		select x.instance from (
			select distinct on (s.instance) s.instance, n.value
			from metric_series s
			join metric_type_in_effect() mt on mt.id = s.metric_type_id
			cross join lateral (`+metricNewestSQL("s.id", lane)+`) n
			where s.owner_id = $1::uuid and s.owner_kind = 'component' and mt.name = $2
			  and s.provenance = 'observed'
			order by s.instance, n.ts desc, n.id desc) x
		where x.value = $3
		order by x.instance`, componentID, key, value)
	if err != nil {
		return nil, fmt.Errorf("storage: read %s instances: %w", key, err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("storage: read %s instances: %w", key, err)
	}
	return out, nil
}

// OutpostCheckin is one claimed outpost's last word (#1625): its platform
// component and the time it last spoke, its last heartbeat or, before its
// first, its claim. The check-in age is the time since.
type OutpostCheckin struct {
	Outpost     string
	ComponentID string
	Since       time.Time
	// Release is the release the outpost's last heartbeat named, empty when it
	// named none; Heard is whether it has sent a heartbeat at all (#3421).
	Release string
	Heard   bool
	// Now is the database's clock when the row was read. Since is stamped by the
	// database, so the age is Now minus Since, both from one clock, whatever the
	// server's own clock says (#3738).
	Now time.Time
}

// OutpostCheckins reads every claimed outpost that has a platform component, in
// name order: the check-in age timer's input. An outpost never claimed has not
// begun to speak, so its silence has not begun either, and is absent; an outpost
// with no platform component (registered before the boot seed made the
// platform) has nowhere to land its age until the next boot adopts it. Each row
// carries the database's now(), the clock that stamped Since (#3738).
func (p *PG) OutpostCheckins(ctx context.Context) ([]OutpostCheckin, error) {
	rows, err := p.pool.Query(ctx, `
		select name, platform_component_id::text, coalesce(last_heartbeat_at, enrolled_at),
			coalesce(release_version, ''), last_heartbeat_at is not null, now()
		from outpost
		where enrolled_at is not null and platform_component_id is not null
		order by name`)
	if err != nil {
		return nil, fmt.Errorf("storage: read outpost checkins: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (OutpostCheckin, error) {
		var c OutpostCheckin
		err := r.Scan(&c.Outpost, &c.ComponentID, &c.Since, &c.Release, &c.Heard, &c.Now)
		return c, err
	})
	if err != nil {
		return nil, fmt.Errorf("storage: read outpost checkins: %w", err)
	}
	return out, nil
}

// RecordServerIdentity writes the server's identity on its platform
// component (#1644): the build it runs (server-version) and the instant this
// boot started it (server-started-at, RFC 3339 in UTC, a string because the
// property lane has no timestamp type). Observed, written by the process (the
// platform writer class), so no outpost, push or operator can write either.
// Transition-only: a restart moves the start time forward, and the version
// lands again only when the build changes. A component gone since the boot
// ensured it is ErrComponentNotFound, which the boot logs and does not fail
// on, the rule RecordPlatformMetrics keeps.
func (p *PG) RecordServerIdentity(ctx context.Context, componentID, version string, startedAt time.Time) error {
	at := startedAt.UTC()
	writes := []PropertySampleWrite{
		{OwnerKind: "component", OwnerID: componentID, Key: writerclass.ServerVersion, Value: version, TS: at},
		{OwnerKind: "component", OwnerID: componentID, Key: writerclass.ServerStartedAt, Value: at.Format(time.RFC3339Nano), TS: at},
	}
	return p.sampleWrite(ctx, "record server identity", func(ctx context.Context, tx pgx.Tx) error {
		return p.writePropertySamples(ctx, tx, gatewayWriter(writerclass.Process), writes, true)
	})
}
