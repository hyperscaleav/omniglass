package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// QueueForecastWindowDays is how many UTC days of queue-utilization history the
// forecast reads: the capacity model's fit window (capacity.ForecastWindowDays).
const QueueForecastWindowDays = 14

// QueueDay is one queue's mean utilization over one UTC day.
type QueueDay struct {
	Day         time.Time
	Utilization float64
}

// QueueHistory is one queue's recent utilization: its daily means over the
// window and the newest reading.
type QueueHistory struct {
	Queue  string
	Days   []QueueDay
	Latest float64
}

// TaskSampling is one enabled poll task as the forecast reads it: its
// configured cadence (the shortest of its polls' schedules, 0 when none
// parses) and the samples one poll last returned (Observed false when the task
// has never reported one).
type TaskSampling struct {
	TaskID         string
	Every          time.Duration
	SamplesPerPoll float64
	Observed       bool
}

// QueueForecastInputs is everything the forecast job reads (#3281): the
// utilization history of each queue, each poll task's cadence and yield, and
// the sample rate the server lands now.
type QueueForecastInputs struct {
	Queues []QueueHistory
	Tasks  []TaskSampling
	// IngestSamplesPerSecond is the samples a second the server's newest
	// report window landed, summed over servers (0 when none reported).
	IngestSamplesPerSecond float64
}

// QueueForecastInputs reads the forecast's inputs from the platform metric
// history and the task table (#3281). Utilization is read per queue across
// every server's platform component: the daily mean of each server's series,
// the busiest server taken, since a queue saturates where it is busiest.
func (p *PG) QueueForecastInputs(ctx context.Context, now time.Time) (QueueForecastInputs, error) {
	var out QueueForecastInputs
	lane, err := p.metricLane(ctx, p.pool)
	if err != nil {
		return out, err
	}
	collection, err := p.CollectionSettings(ctx)
	if err != nil {
		return out, err
	}
	from := now.UTC().Truncate(24*time.Hour).AddDate(0, 0, -(QueueForecastWindowDays - 1))

	rows, err := p.pool.Query(ctx, `
		with per_series as (
			select s.component_id, s.instance, date_bin('1 day', r.ts, '2000-01-01'::timestamptz) as day, avg(r.value) as mean
			from metric_series s
			join metric_type mt on mt.id = s.metric_type_id
			cross join lateral (`+metricReadSQL("s.id", "$2::timestamptz", "$3::timestamptz", lane)+`) r
			where s.owner_kind = 'component' and mt.namespace = 'builtin' and mt.name = $1
			  and s.provenance in ('observed', 'calculated')
			group by s.component_id, s.instance, day
		)
		select instance, day, max(mean) from per_series group by instance, day order by instance, day`,
		writerclass.QueueUtilization, from, now.UTC().Add(time.Minute))
	if err != nil {
		return out, fmt.Errorf("storage: read queue utilization history: %w", err)
	}
	byQueue := map[string]*QueueHistory{}
	var order []string
	for rows.Next() {
		var inst string
		var d QueueDay
		if err := rows.Scan(&inst, &d.Day, &d.Utilization); err != nil {
			rows.Close()
			return out, fmt.Errorf("storage: read queue utilization history: %w", err)
		}
		h := byQueue[inst]
		if h == nil {
			h = &QueueHistory{Queue: inst}
			byQueue[inst] = h
			order = append(order, inst)
		}
		h.Days = append(h.Days, d)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, fmt.Errorf("storage: read queue utilization history: %w", err)
	}

	latest, err := p.platformNewest(ctx, lane, writerclass.QueueUtilization, now.Add(-2*time.Hour), "max")
	if err != nil {
		return out, err
	}
	for _, name := range order {
		h := byQueue[name]
		h.Latest = latest[name]
		if _, ok := latest[name]; !ok && len(h.Days) > 0 {
			h.Latest = h.Days[len(h.Days)-1].Utilization
		}
		out.Queues = append(out.Queues, *h)
	}

	window := time.Duration(collection.ReportSeconds) * time.Second
	if window <= 0 {
		window = time.Minute
	}
	samples, err := p.platformNewest(ctx, lane, writerclass.IngestSampleCount, now.Add(-2*window), "sum")
	if err != nil {
		return out, err
	}
	out.IngestSamplesPerSecond = samples[""] / window.Seconds()

	yields, err := p.platformNewest(ctx, lane, writerclass.TaskPollSamples, time.Time{}, "max")
	if err != nil {
		return out, err
	}
	trows, err := p.pool.Query(ctx, `select id, spec from task where mode = 'poll' and enabled order by id`)
	if err != nil {
		return out, fmt.Errorf("storage: read poll tasks: %w", err)
	}
	defer trows.Close()
	for trows.Next() {
		var id string
		var spec []byte
		if err := trows.Scan(&id, &spec); err != nil {
			return out, fmt.Errorf("storage: read poll tasks: %w", err)
		}
		t := TaskSampling{TaskID: id, Every: shortestPollEvery(spec)}
		t.SamplesPerPoll, t.Observed = yields[id]
		out.Tasks = append(out.Tasks, t)
	}
	return out, trows.Err()
}

// platformNewest is the newest observed value of a platform key by instance,
// read from series whose newest sample is no older than since (the zero time
// for any age), combined across the servers' components by agg ("max" or
// "sum").
func (p *PG) platformNewest(ctx context.Context, lane, key string, since time.Time, agg string) (map[string]float64, error) {
	rows, err := p.pool.Query(ctx, `
		with latest as (
			select s.component_id, s.instance, n.value, n.ts
			from metric_series s
			join metric_type mt on mt.id = s.metric_type_id
			cross join lateral (`+metricNewestSQL("s.id", lane)+`) n
			where s.owner_kind = 'component' and mt.namespace = 'builtin' and mt.name = $1
			  and s.provenance in ('observed', 'calculated') and n.ts >= $2
		)
		select instance, `+agg+`(value) from latest group by instance`, key, since)
	if err != nil {
		return nil, fmt.Errorf("storage: read newest %s: %w", key, err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) ([2]any, error) {
		var inst string
		var v float64
		err := r.Scan(&inst, &v)
		return [2]any{inst, v}, err
	})
	if err != nil {
		return nil, fmt.Errorf("storage: read newest %s: %w", key, err)
	}
	m := make(map[string]float64, len(out))
	for _, kv := range out {
		m[kv[0].(string)] = kv[1].(float64)
	}
	return m, nil
}

// shortestPollEvery is the shortest schedule.every of a task spec, 0 when
// none parses. A task baked from a driver carries its one poll's schedule at
// the top of its spec; a spec listing polls carries one per poll. A task's
// polls run on their own schedules, so the shortest bounds how often the task
// can yield, which is the conservative (highest) rate to forecast.
func shortestPollEvery(spec []byte) time.Duration {
	type schedule struct {
		Every string `json:"every"`
	}
	var s struct {
		Schedule schedule `json:"schedule"`
		Polls    []struct {
			Schedule schedule `json:"schedule"`
		} `json:"polls"`
	}
	if json.Unmarshal(spec, &s) != nil {
		return 0
	}
	everies := []string{s.Schedule.Every}
	for _, p := range s.Polls {
		everies = append(everies, p.Schedule.Every)
	}
	var best time.Duration
	for _, e := range everies {
		d, err := time.ParseDuration(e)
		if err == nil && d > 0 && (best == 0 || d < best) {
			best = d
		}
	}
	return best
}

// SeedPlatformVariable ensures a platform-tier variable exists with a default
// value, and never touches one that does: an operator's write of the value
// stands across boots (#3281). The boot seed calls it for the variables the
// seeded rules read, so a rule's criteria resolve on a first boot.
func (p *PG) SeedPlatformVariable(ctx context.Context, name, label, valueType string, value json.RawMessage) error {
	if _, err := p.pool.Exec(ctx, `
		insert into variable (name, label, value_type, owner_kind, value)
		values ($1, $2, $3, 'platform', $4)
		on conflict (name) where owner_kind = 'platform' do nothing`, name, label, valueType, []byte(value)); err != nil {
		return fmt.Errorf("storage: seed platform variable %q: %w", name, err)
	}
	return nil
}
