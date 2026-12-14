package bus

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

func TestPollVolumesLeavesOutATaskWithNoCadenceAndMarksNeverPolled(t *testing.T) {
	t.Parallel()
	got := pollVolumes([]storage.TaskSampling{
		{TaskID: "a", Every: 10 * time.Second, SamplesPerPoll: 20, Observed: true},
		{TaskID: "b", Every: time.Minute},
		{TaskID: "c", SamplesPerPoll: 5, Observed: true},
	})
	if len(got) != 2 {
		t.Fatalf("volumes = %+v, want the task with no cadence left out", got)
	}
	if r, ok := got[0].SamplesPerSecond(); !ok || r != 2 {
		t.Errorf("a = %v, %v; want 2 samples a second", r, ok)
	}
	if _, ok := got[1].SamplesPerSecond(); ok {
		t.Error("a never-polled task was forecast")
	}
}

func TestQueueForecastRowsWriteUnarmedQueuesNoSaturation(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	day := func(n int, u float64) storage.QueueDay {
		return storage.QueueDay{Day: now.Truncate(24*time.Hour).AddDate(0, 0, -n), Utilization: u}
	}
	rows := queueForecastRows("c1", storage.QueueForecastInputs{Queues: []storage.QueueHistory{
		{Queue: "outbox", Latest: 0.1, Days: []storage.QueueDay{day(1, 0.1), day(0, 0.1)}},
		{Queue: "calc_tick", Latest: 0.6, Days: []storage.QueueDay{day(3, 0.3), day(2, 0.4), day(1, 0.5), day(0, 0.6)}},
	}}, now)
	got := map[string]float64{}
	for _, r := range rows {
		got[r.Key+"/"+r.Instance] = r.Value
	}
	if len(rows) != 3 {
		t.Fatalf("rows = %+v, want outbox's forecast, calc_tick's forecast and saturation", rows)
	}
	if _, ok := got[writerclass.QueueSaturationDays+"/outbox"]; ok {
		t.Error("a queue with 2 days of data was given a saturation projection")
	}
	if d := got[writerclass.QueueSaturationDays+"/calc_tick"]; d < 3.9 || d > 4.1 {
		t.Errorf("calc_tick saturates in %v days, want about 4 (0.1 a day from 0.6)", d)
	}
	if u := got[writerclass.QueueForecastUtilization+"/calc_tick"]; u != 0.6 {
		t.Errorf("calc_tick forecast = %v, want its latest 0.6", u)
	}
}

// The evaluation queue's forecast is hidden until proven (#3613): no forecast
// figure is written for it or its kinds, so its forecast alarm cannot open. Its
// saturation days, from measured daily utilization, are still written, and so
// is every other queue's forecast.
func TestQueueForecastRowsLeaveOutTheEvaluationForecast(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	day := func(n int, u float64) storage.QueueDay {
		return storage.QueueDay{Day: now.Truncate(24*time.Hour).AddDate(0, 0, -n), Utilization: u}
	}
	climbing := []storage.QueueDay{day(3, 0.3), day(2, 0.4), day(1, 0.5), day(0, 0.9)}
	rows := queueForecastRows("c1", storage.QueueForecastInputs{Queues: []storage.QueueHistory{
		{Queue: "evaluation", Latest: 0.9, Days: climbing},
		{Queue: "evaluation:threshold", Latest: 0.9, Days: climbing},
		{Queue: "calc_tick", Latest: 0.9, Days: climbing},
		{Queue: "database_pool", Latest: 0.9, Days: climbing},
		{Queue: "server_cpu", Latest: 0.9, Days: climbing},
	}}, now)
	got := map[string]float64{}
	for _, r := range rows {
		got[r.Key+"/"+r.Instance] = r.Value
	}
	for _, inst := range []string{"evaluation", "evaluation:threshold", "database_pool", "server_cpu"} {
		if v, ok := got[writerclass.QueueForecastUtilization+"/"+inst]; ok {
			t.Errorf("%s forecast written (%v), want none while it is hidden", inst, v)
		}
		if _, ok := got[writerclass.QueueSaturationDays+"/"+inst]; !ok {
			t.Errorf("%s saturation days left out, want them kept", inst)
		}
	}
	if got[writerclass.QueueForecastUtilization+"/calc_tick"] != 0.9 {
		t.Errorf("calc_tick forecast = %v, want 0.9 unchanged", got[writerclass.QueueForecastUtilization+"/calc_tick"])
	}
}

// TestCapacityForecastWritesFromTheHistory runs the job's pass against the
// database: a queue's utilization history of three days and the poll tasks'
// cadence become the forecast and the saturation days on the server's
// platform component (#3281).
func TestCapacityForecastWritesFromTheHistory(t *testing.T) {
	f := newTickFixture(t)
	id, err := f.gw.EnsureServerComponent(f.ctx, "forecast-job")
	if err != nil {
		t.Fatal(err)
	}
	f.srv.platformComponentID = id
	now := time.Now().UTC()
	at := func(daysAgo int) time.Time {
		return now.Truncate(24*time.Hour).AddDate(0, 0, -daysAgo-1).Add(time.Hour)
	}
	var hist []storage.PlatformMetric
	for daysAgo, u := range []float64{0.5, 0.4, 0.3} {
		hist = append(hist, storage.PlatformMetric{ComponentID: id, Key: writerclass.QueueUtilization, Instance: "ingest", Value: u, TS: at(daysAgo)})
	}
	if err := f.gw.RecordPlatformMetrics(f.ctx, hist); err != nil {
		t.Fatal(err)
	}
	if err := f.srv.recordQueueForecast(f.ctx, now); err != nil {
		t.Fatalf("record forecast: %v", err)
	}
	in, err := f.gw.QueueForecastInputs(f.ctx, now)
	if err != nil || len(in.Queues) != 1 {
		t.Fatalf("inputs = %+v, %v", in, err)
	}
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(f.ctx)
	read := func(key string) float64 {
		t.Helper()
		var v float64
		if err := conn.QueryRow(f.ctx, `select m.value from `+storagetest.MetricRows+` m
			join metric_type t on t.id = m.metric_type_id
			where m.component_id = $1 and t.name = $2 and m.instance = 'ingest'`, id, key).Scan(&v); err != nil {
			t.Fatalf("read %s: %v", key, err)
		}
		return v
	}
	forecast, days := read(writerclass.QueueForecastUtilization), read(writerclass.QueueSaturationDays)
	if forecast != 0.5 {
		t.Errorf("forecast = %v, want 0.5 (no task cadence to scale by)", forecast)
	}
	if days < 4.9 || days > 5.1 {
		t.Errorf("saturation days = %v, want about 5 (0.1 a day from 0.5)", days)
	}
}

// TestForecastPassClosesAnOpenEvaluationForecastAlarm (#3613): an evaluation
// queue-forecast-high alarm that is open when the forecast is hidden would
// stay open for good, since nothing writes that figure now. The forecast pass
// closes it with a stated reason and leaves another queue's alarm open.
func TestForecastPassClosesAnOpenEvaluationForecastAlarm(t *testing.T) {
	f := newTickFixture(t)
	id, err := f.gw.EnsureServerComponent(f.ctx, "forecast-hidden")
	if err != nil {
		t.Fatal(err)
	}
	f.srv.platformComponentID = id
	now := time.Now().UTC()
	if err := f.gw.RecordPlatformMetrics(f.ctx, []storage.PlatformMetric{
		{ComponentID: id, Key: writerclass.QueueForecastUtilization, Instance: "evaluation", Value: 0.9, TS: now},
		{ComponentID: id, Key: writerclass.QueueForecastUtilization, Instance: "ingest", Value: 0.9, TS: now},
		{ComponentID: id, Key: writerclass.QueueForecastUtilization, Instance: "database_pool", Value: 0.9, TS: now},
		{ComponentID: id, Key: writerclass.QueueForecastUtilization, Instance: "server_cpu", Value: 0.9, TS: now},
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.gw.SweepEventRules(f.ctx, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(f.ctx)
	state := func(instance string) (open bool, reason string) {
		t.Helper()
		var cleared *time.Time
		var why *string
		if err := conn.QueryRow(f.ctx, `select a.cleared_at, a.cleared_reason from alarm a
			where a.component_id = $1 and a.dedup_key like 'rule:%:'||$2
			order by a.raised_at desc limit 1`, id, instance).Scan(&cleared, &why); err != nil {
			t.Fatalf("read the %s alarm: %v", instance, err)
		}
		if why != nil {
			reason = *why
		}
		return cleared == nil, reason
	}
	if open, _ := state("evaluation"); !open {
		t.Fatal("fixture: the evaluation forecast alarm did not open")
	}
	if err := f.srv.recordQueueForecast(f.ctx, now); err != nil {
		t.Fatal(err)
	}
	if open, reason := state("evaluation"); open || reason != capacity.ForecastNotProven {
		t.Errorf("evaluation alarm open=%v reason=%q, want it closed with %q", open, reason, capacity.ForecastNotProven)
	}
	for _, inst := range []string{"database_pool", "server_cpu"} {
		if open, reason := state(inst); open || reason != capacity.ForecastNotProven {
			t.Errorf("%s alarm open=%v reason=%q, want it closed with %q", inst, open, reason, capacity.ForecastNotProven)
		}
	}
	if open, _ := state("ingest"); !open {
		t.Error("the ingest forecast alarm was closed, want it left open")
	}
}
