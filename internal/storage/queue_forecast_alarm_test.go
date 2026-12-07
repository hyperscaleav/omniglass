package storage_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// TestQueueForecastRulesOpenAndOverride proves the seeded queue-forecast-high
// and queue-saturating rules (#3281) on the server's platform component: a
// forecast at the platform variable's default opens an alarm for that queue, a
// write of the variable at the component moves the line (a forecast now under
// it, and past the hysteresis margin, clears), and a projection inside the
// horizon opens the saturation alarm.
func TestQueueForecastRulesOpenAndOverride(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("a second boot must keep the seeded variables: %v", err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })
	id, err := gw.EnsureServerComponent(ctx, "forecast-test")
	if err != nil {
		t.Fatal(err)
	}
	var name string
	if err := conn.QueryRow(ctx, `select name from component where id = $1`, id).Scan(&name); err != nil {
		t.Fatal(err)
	}

	record := func(key, queue string, v float64) {
		t.Helper()
		if err := gw.RecordPlatformMetrics(ctx, []storage.PlatformMetric{{ComponentID: id, Key: key, Instance: queue, Value: v, TS: time.Now().UTC()}}); err != nil {
			t.Fatalf("record %s %v: %v", key, v, err)
		}
	}
	open := func(rule string) []string {
		t.Helper()
		if err := gw.SweepEventRules(ctx, time.Now().Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
		alarms, err := gw.ListAlarms(ctx, name, storage.AlarmFilter{})
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, a := range alarms {
			if a.RaisedByRule != nil && *a.RaisedByRule == rule {
				out = append(out, a.DedupKey)
			}
		}
		return out
	}

	record(writerclass.QueueForecastUtilization, "ingest", 0.79)
	if n := open("queue-forecast-high"); len(n) != 0 {
		t.Fatalf("a forecast of 0.79 opened %v, want nothing under the 0.80 default", n)
	}
	record(writerclass.QueueForecastUtilization, "ingest", 0.85)
	record(writerclass.QueueForecastUtilization, "outbox", 0.2)
	if n := open("queue-forecast-high"); len(n) != 1 {
		t.Fatalf("a forecast of 0.85 left %d alarms open, want 1 (only the ingest queue)", len(n))
	}

	// Override the line at the component: 0.95 puts 0.85 under it by more than
	// the 0.05 margin, so the alarm clears.
	owner := name
	if _, err := gw.CreateVariable(ctx, "", storage.VariableSpec{Name: "capacity-forecast-threshold", ValueType: "float",
		OwnerKind: "component", OwnerName: &owner, Value: json.RawMessage(`0.95`), OwnerRead: scope.Set{All: true}}, scope.Set{All: true}); err != nil {
		t.Fatalf("override the threshold: %v", err)
	}
	if n := open("queue-forecast-high"); len(n) != 0 {
		t.Fatalf("with the threshold overridden to 0.95 the 0.85 forecast left %v open, want it cleared", n)
	}
	record(writerclass.QueueForecastUtilization, "ingest", 0.96)
	if n := open("queue-forecast-high"); len(n) != 1 {
		t.Fatalf("a forecast of 0.96 over the overridden 0.95 left %d alarms, want 1", len(n))
	}

	// Saturation: 9 days out is outside the 7 day horizon, 3 is inside, and 8
	// days (within a day of the horizon) holds an open alarm.
	record(writerclass.QueueSaturationDays, "evaluation:component_event", 9)
	if n := open("queue-saturating"); len(n) != 0 {
		t.Fatalf("saturation in 9 days opened %v, want nothing", n)
	}
	record(writerclass.QueueSaturationDays, "evaluation:component_event", 3)
	if n := open("queue-saturating"); len(n) != 1 {
		t.Fatalf("saturation in 3 days left %d alarms open, want 1", len(n))
	}
	record(writerclass.QueueSaturationDays, "evaluation:component_event", 7.5)
	if n := open("queue-saturating"); len(n) != 1 {
		t.Fatalf("saturation in 7.5 days (inside the hysteresis) left %d alarms, want it held open", len(n))
	}
	record(writerclass.QueueSaturationDays, "evaluation:component_event", 365)
	if n := open("queue-saturating"); len(n) != 0 {
		t.Fatalf("no projection left %v open, want it cleared", n)
	}
}

// TestQueueForecastInputsReadsHistoryAndTasks proves the gateway's read of the
// forecast job's inputs (#3281): the daily mean of a queue's utilization per
// UTC day, its newest reading, a poll task's cadence (the shortest of its
// polls) and last yield, and a never-polled task read as unobserved.
func TestQueueForecastInputsReadsHistoryAndTasks(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })
	id, err := gw.EnsureServerComponent(ctx, "inputs-test")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	noon := func(daysAgo int) time.Time {
		return now.Truncate(24*time.Hour).AddDate(0, 0, -daysAgo).Add(12 * time.Hour)
	}
	var rows []storage.PlatformMetric
	for i, base := range []float64{0.5, 0.4, 0.3, 0.2} {
		// Two samples a day, the last four days: the day's mean is their mean.
		rows = append(rows,
			storage.PlatformMetric{ComponentID: id, Key: writerclass.QueueUtilization, Instance: "ingest", Value: base - 0.05, TS: noon(i + 1).Add(-time.Hour)},
			storage.PlatformMetric{ComponentID: id, Key: writerclass.QueueUtilization, Instance: "ingest", Value: base + 0.05, TS: noon(i + 1)})
	}
	rows = append(rows,
		storage.PlatformMetric{ComponentID: id, Key: writerclass.TaskPollSamples, Instance: "t-seen", Value: 12, TS: now.Add(-time.Minute)},
		storage.PlatformMetric{ComponentID: id, Key: writerclass.IngestSampleCount, Value: 600, TS: now.Add(-time.Second)})
	if err := gw.RecordPlatformMetrics(ctx, rows); err != nil {
		t.Fatal(err)
	}
	all := scope.Set{All: true}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "fc-dev"}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `
		insert into endpoint (name, transport, component, params)
			select 'fc-dev-tcp', 'tcp', id, '{"target":"127.0.0.1:1"}'::jsonb from component where name = 'fc-dev';
		insert into task (id, mode, endpoint_id, enabled, spec)
			select 't-seen', 'poll', e.id, true, '{"polls":[{"schedule":{"every":"30s"}},{"schedule":{"every":"10s"}}]}'::jsonb from endpoint e where e.name = 'fc-dev-tcp';
		insert into task (id, mode, endpoint_id, enabled, spec)
			select 't-new', 'poll', e.id, true, '{"polls":[{"schedule":{"every":"1m"}}]}'::jsonb from endpoint e where e.name = 'fc-dev-tcp'`); err != nil {
		t.Fatalf("tasks: %v", err)
	}

	in, err := gw.QueueForecastInputs(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(in.Queues) != 1 || in.Queues[0].Queue != "ingest" || len(in.Queues[0].Days) != 4 {
		t.Fatalf("queues = %+v, want ingest with 4 daily means", in.Queues)
	}
	want := []float64{0.2, 0.3, 0.4, 0.5} // oldest first
	for i, d := range in.Queues[0].Days {
		if diff := d.Utilization - want[i]; diff > 1e-9 || diff < -1e-9 {
			t.Errorf("day %d mean = %v, want %v", i, d.Utilization, want[i])
		}
	}
	if in.Queues[0].Latest != 0.5 {
		t.Errorf("latest = %v, want 0.5 (nothing in the last two hours, so the newest day's mean)", in.Queues[0].Latest)
	}
	if in.IngestSamplesPerSecond != 10 {
		t.Errorf("ingest samples a second = %v, want 10 (600 over the 60 s window)", in.IngestSamplesPerSecond)
	}
	byID := map[string]storage.TaskSampling{}
	for _, tk := range in.Tasks {
		byID[tk.TaskID] = tk
	}
	if s := byID["t-seen"]; !s.Observed || s.SamplesPerPoll != 12 || s.Every != 10*time.Second {
		t.Errorf("t-seen = %+v, want observed 12 samples every 10s (the shortest poll)", s)
	}
	if s := byID["t-new"]; s.Observed || s.Every != time.Minute {
		t.Errorf("t-new = %+v, want unobserved every 1m", s)
	}
}
