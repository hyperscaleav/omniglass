package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// A service that only pushes has no endpoint to probe, so the server says how
// long it has been quiet (#3633). Its driver declares how often something
// must arrive (expect_every), each landed push stamps the component heard,
// and one pass writes heard-age-ratio for every such component: the time
// since it was heard, as a multiple of expect_every. The seeded not-heard
// rule fires above 1.

// componentPushLive is a component's coalesced last-pushed stamp, written in
// the push's own landing.
var componentPushLive = liveStamp{table: "component_push_live", key: "component_id", at: "last_pushed_at", owner: "component"}

// HeardGap is how long the pass may have been away before that time is left
// out, as time no server was listening: two of its intervals, so one late or
// lost pass is not a gap.
const HeardGap = 2 * HeardAgeEvery

// HeardAgeEvery is how often the heard ages are written.
const HeardAgeEvery = 15 * time.Second

// heardAgeRatio is how long since a service was heard, as a multiple of how
// often it must be: 1 is due now, above 1 is late. A stamp ahead of now reads
// zero. Pure.
func heardAgeRatio(now, since time.Time, every time.Duration) float64 {
	return max(now.Sub(since).Seconds(), 0) / every.Seconds()
}

// expectedDrivers is every driver that only receives pushes and declares
// expect_every, by id, with that time in seconds. One read; a spec that does
// not parse expects nothing.
func expectedDrivers(ctx context.Context, q querier) (ids []string, every []float64, err error) {
	rows, err := q.Query(ctx, `select d.id::text, d.spec from driver d where `+pushedOnlyExpectingSQL+` order by d.id`)
	if err != nil {
		return nil, nil, fmt.Errorf("storage: drivers that expect pushes: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, nil, fmt.Errorf("storage: drivers that expect pushes: %w", err)
		}
		sp, err := driver.Parse(raw)
		if err != nil || !sp.PushedOnly() || sp.ExpectEvery() <= 0 {
			continue
		}
		ids, every = append(ids, id), append(every, sp.ExpectEvery().Seconds())
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("storage: drivers that expect pushes: %w", err)
	}
	return ids, every, nil
}

// pushedOnlyExpectingSQL is whether driver row d only receives pushes and
// declares expect_every. A spec is validated at write, so one that names no
// transport declares no poll, listener or command either.
const pushedOnlyExpectingSQL = `(d.spec is not null and coalesce(d.spec->>'transport', '') = ''
	and exists (select 1 from jsonb_array_elements(coalesce(d.spec->'provides', '[]'::jsonb)) e where coalesce(e->>'expect_every', '') <> ''))`

// RecordHeardAges writes heard-age-ratio for every component whose driver only
// receives pushes and declares expect_every, and returns how many it wrote.
// Every read and write is over the whole set, none per component.
//
// Silence counts from the later of the component's last push and the time the
// server started waiting for it, which is when the pass first met it. So a
// service just made gets one whole expect_every to push for the first time,
// and raises its alarm after that if it never does.
//
// Each row keeps when a pass last wrote it. A gap longer than HeardGap is time
// when no server was listening, which says nothing about the services, so the
// wait moves forward by that much: each is as late after the gap as it was
// before it, and one that pushed during it is heard now. The time is kept in
// the pass's own transaction, so a pass that failed, on this server or
// another, leaves the last one that worked.
//
// Every time here is the database's, which is the clock that stamps a push.
func (p *PG) RecordHeardAges(ctx context.Context) (int, error) {
	drivers, every, err := expectedDrivers(ctx, p.pool)
	if err != nil {
		return 0, err
	}
	var writes []MetricSampleWrite
	write := func() error {
		return p.sampleWrite(ctx, "record heard ages", func(ctx context.Context, tx pgx.Tx) error {
			writes = writes[:0]
			now, err := dbNow(ctx, tx)
			if err != nil {
				return err
			}
			add := func(component string, ratio float64) {
				writes = append(writes, MetricSampleWrite{OwnerKind: "component", OwnerID: component, Key: writerclass.HeardAgeRatio, Value: ratio, TS: now})
			}
			// Each component's row is held against its delete first, as a
			// delete takes it first too, so none of the set's samples can name
			// one that is gone.
			ids, secs := []string{}, []float64{} // never nil: a null array would match no row
			rows, err := tx.Query(ctx, `select c.id::text, w.every from unnest($1::uuid[], $2::float8[]) w(driver_id, every)
				join product p on p.driver_id = w.driver_id join component c on c.product_id = p.id
				order by c.id for key share of c`, drivers, every)
			if err != nil {
				return fmt.Errorf("storage: components that must push: %w", err)
			}
			var id string
			var sec float64
			if _, err := pgx.ForEachRow(rows, []any{&id, &sec}, func() error {
				ids, secs = append(ids, id), append(secs, sec)
				return nil
			}); err != nil {
				return fmt.Errorf("storage: components that must push: %w", err)
			}
			// A component no longer expected to push reads 0 once, so an alarm
			// it left open clears.
			ended, err := tx.Query(ctx, `delete from pushed_component_watch where not component_id = any($1::uuid[])
				returning component_id::text`, ids)
			if err != nil {
				return fmt.Errorf("storage: end heard-age watches: %w", err)
			}
			gone, err := pgx.CollectRows(ended, pgx.RowTo[string])
			if err != nil {
				return fmt.Errorf("storage: end heard-age watches: %w", err)
			}
			for _, id := range gone {
				add(id, 0)
			}
			rows, err = tx.Query(ctx, `
				with expected as (select * from unnest($1::uuid[], $2::float8[]) e(id, every)), kept as (
					select w.component_id, greatest(w.waiting_since, l.last_pushed_at) as since, w.checked_at
					from pushed_component_watch w left join component_push_live l on l.component_id = w.component_id
				), watched as (
					insert into pushed_component_watch as w (component_id, waiting_since, checked_at)
					select e.id, case when k.component_id is null then $3::timestamptz
						when $3::timestamptz - k.checked_at > $4::interval then $3::timestamptz - greatest(k.checked_at - k.since, interval '0')
						else k.since end, $3::timestamptz
					from expected e left join kept k on k.component_id = e.id order by e.id
					on conflict (component_id) do update set waiting_since = excluded.waiting_since, checked_at = excluded.checked_at
					returning w.component_id, w.waiting_since
				)
				select e.id::text, e.every, w.waiting_since from watched w join expected e on e.id = w.component_id`,
				ids, secs, now, HeardGap)
			if err != nil {
				return fmt.Errorf("storage: heard ages: %w", err)
			}
			var since time.Time
			if _, err := pgx.ForEachRow(rows, []any{&id, &sec, &since}, func() error {
				add(id, heardAgeRatio(now, since, time.Duration(sec*float64(time.Second))))
				return nil
			}); err != nil {
				return fmt.Errorf("storage: heard ages: %w", err)
			}
			if len(writes) == 0 {
				return nil
			}
			return p.writeMetricSamples(ctx, tx, gatewayWriter(writerclass.Process), writes)
		})
	}
	err = write()
	if isPartitionRoutingMiss(err) {
		if err = p.landMetricDays(ctx, writes); err == nil {
			err = write()
		}
	}
	if err != nil {
		return 0, err
	}
	return len(writes), nil
}

// ComponentIsService reports whether the component's product is a service: one
// account at a vendor that speaks for many systems. Only a service may push
// records. A component with no product, or that is gone, is not one.
func (p *PG) ComponentIsService(ctx context.Context, componentID string) (bool, error) {
	var ok bool
	if err := p.pool.QueryRow(ctx, `select exists (select 1 from component c join product pr on pr.id = c.product_id
		where c.id = $1::uuid and pr.kind = $2)`, componentID, ProductService).Scan(&ok); err != nil {
		return false, fmt.Errorf("storage: whether a component is a service: %w", err)
	}
	return ok, nil
}

// stampPushed stamps the component a landing push came from as heard. The
// push names it by id or by name, as its samples do, and one gone since the
// push was accepted has nothing to stamp.
func (p *PG) stampPushed(ctx context.Context, bt *batchTx, ref string) error {
	id, err := p.ownerArcValue(ctx, bt, "component", ref)
	if errors.Is(err, ErrComponentNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("storage: component heard: %w", err)
	}
	if err := componentPushLive.stamp(ctx, bt, []string{id}, liveStampEvery); err != nil {
		return fmt.Errorf("storage: stamp component heard: %w", err)
	}
	return nil
}
