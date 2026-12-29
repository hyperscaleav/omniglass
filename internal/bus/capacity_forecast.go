package bus

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/hyperscaleav/omniglass/docs/src/generated"
	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/clock"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// capacityForecastEvery is how often the forecast is recomputed (#3281): the
// inputs are daily means and cadences, so minutes are fresh enough, and the
// history read is the costly part. capacityForecastTimeout bounds one pass.
const (
	capacityForecastEvery   = 5 * time.Minute
	capacityForecastTimeout = 30 * time.Second
)

// pollVolumes turns the tasks' cadence and last yield into the model's
// PollVolume: a task with no cadence is left out (nothing to forecast it
// at), one with no observed yield is a never-polled task, not forecast.
func pollVolumes(tasks []storage.TaskSampling) []capacity.PollVolume {
	out := make([]capacity.PollVolume, 0, len(tasks))
	for _, t := range tasks {
		if t.Every <= 0 {
			continue
		}
		pv := capacity.PollVolume{Task: t.TaskID, PollsPerSecond: 1 / t.Every.Seconds(), State: capacity.PollNeverPolled}
		if t.Observed {
			pv.State, pv.SamplesPerPoll = capacity.PollObserved, t.SamplesPerPoll
		}
		out = append(out, pv)
	}
	return out
}

// queueForecastRows is the platform metrics a forecast is written as, on the
// server's component at now: each queue's forecast utilization, and, for a
// queue whose trend is armed, the days until it saturates (capped, so a flat
// trend reads as "a year or more"). A queue with no armed trend writes no
// saturation figure: it has no projection to state. Pure.
func queueForecastRows(componentID string, in storage.QueueForecastInputs, now time.Time) []storage.PlatformMetric {
	hist := make([]capacity.QueueHistory, 0, len(in.Queues))
	for _, q := range in.Queues {
		h := capacity.QueueHistory{Queue: capacity.Queue(q.Queue), Latest: q.Latest}
		for _, d := range q.Days {
			h.Days = append(h.Days, capacity.DayUtilization{Day: d.Day, Utilization: d.Utilization})
		}
		hist = append(hist, h)
	}
	var rows []storage.PlatformMetric
	for _, f := range capacity.ForecastQueues(hist, pollVolumes(in.Tasks), in.IngestSamplesPerSecond) {
		// The evaluation queue's forecast is hidden until it is proven
		// (#3613), so the forecast alarm has nothing to fire on; its
		// saturation days come from measured daily utilization and stay.
		if !capacity.ForecastWithheld(f.Queue) {
			rows = append(rows, storage.PlatformMetric{ComponentID: componentID, Key: writerclass.QueueForecastUtilization,
				Instance: string(f.Queue), Value: f.Utilization, TS: now})
		}
		if f.Trend.Armed {
			rows = append(rows, storage.PlatformMetric{ComponentID: componentID, Key: writerclass.QueueSaturationDays,
				Instance: string(f.Queue), Value: capacity.SaturationDaysValue(f.Trend), TS: now})
		}
	}
	return rows
}

// queueForecastReader is the gateway's read of the forecast's inputs. It is
// asked of the store rather than required of every Store, since only the
// production gateway holds the metric history.
type queueForecastReader interface {
	QueueForecastInputs(ctx context.Context, now time.Time) (storage.QueueForecastInputs, error)
}

// forecastAlarmEnder closes the forecast alarms of queues whose forecast is no
// longer written (#3613). Asked of the store, as the reader above is.
type forecastAlarmEnder interface {
	EndQueueForecastAlarms(ctx context.Context, rule string, ends func(component, instance string) bool, reason, message string) error
}

// queueForecastRule is the seeded rule that alarms on a queue's forecast.
const queueForecastRule = "queue-forecast-high"

// queueSaturatingRule is the seeded rule that alarms on a queue's saturation
// date, read from the same forecast.
const queueSaturatingRule = "queue-saturating"

// forecastMovedReason is why a forecast alarm on another server is closed: the
// forecast job now runs on this one (#3435).
const forecastMovedReason = "the forecast job moved to another server"

// shippedPhaseModel is the phase model of the cost table embedded in the
// binary, the one the capacity view reads; nil when it has none or does not
// parse, which the gate reads as "not priced".
var shippedPhaseModel = sync.OnceValue(func() *capacity.PhaseModel {
	f, err := capacity.ParseUnitCosts(generated.UnitCostsJSON)
	if err != nil {
		return nil
	}
	return capacity.SizingFromFile(f).PhaseModel
})

// evaluationAlarmReason is why the evaluation queue's forecast alarm is
// closed: the capacity view's gate on the phase model, read by a binary
// stamped with the evaluator hash build (#3620, #3621). This job prices no
// catalog yet, so while the page hides the forecast the alarm closes with the
// page's reason, but once the page shows the range (a current, proven model)
// the alarm still closes as "not priced", until #4222. Pure.
func evaluationAlarmReason(m *capacity.PhaseModel, build string) string {
	return capacity.EvaluationGate(m, false, build)
}

// evaluationAlarmMessages is the message an evaluation forecast alarm is
// closed with, by reason.
var evaluationAlarmMessages = map[string]string{
	capacity.ForecastNotPriced: "the queue's forecast is hidden until the cost model can price it",
	capacity.ForecastStale:     "the queue's forecast is hidden until it is measured on the current evaluation code",
	capacity.ForecastNotProven: "the queue's forecast is hidden until it is proven",
}

// recordQueueForecast computes the forecast from the platform metric history
// and writes it on the server's platform component.
func (s *Server) recordQueueForecast(ctx context.Context, now time.Time) error {
	if s.platformComponentID == "" {
		return nil
	}
	// An evaluation forecast alarm opened before the forecast was hidden
	// would never clear, since its figure is no longer written: close it,
	// saying why. The alarm stays as history. The evaluation queue's reason
	// is the view's gate; its per-kind rows, the database pool and the server
	// CPU lean on the old unit costs and stay "not proven", as on the page.
	if e, ok := s.store.(forecastAlarmEnder); ok {
		pm := shippedPhaseModel
		if s.phaseModel != nil {
			pm = s.phaseModel
		}
		why := evaluationAlarmReason(pm(), capacity.BuildEvaluatorHash())
		if err := e.EndQueueForecastAlarms(ctx, queueForecastRule, func(_, i string) bool { return capacity.Queue(i) == capacity.QueueEvaluation },
			why, evaluationAlarmMessages[why]); err != nil {
			return err
		}
		if err := e.EndQueueForecastAlarms(ctx, queueForecastRule, func(_, i string) bool {
			return capacity.ForecastWithheld(capacity.Queue(i)) && capacity.Queue(i) != capacity.QueueEvaluation
		}, capacity.ForecastNotProven, "the queue's forecast is hidden until it is proven"); err != nil {
			return err
		}
	}
	// One server writes the forecast, and an alarm is cleared only by a newer
	// forecast on its own component. When the job moves here, what the last
	// holder left open would never clear (#3435): close it, saying why. If the
	// load is still high, this server's own alarm opens in its place.
	if e, ok := s.store.(forecastAlarmEnder); ok {
		others := func(component, _ string) bool { return component != s.platformComponentID }
		for _, rule := range []string{queueForecastRule, queueSaturatingRule} {
			if err := e.EndQueueForecastAlarms(ctx, rule, others, forecastMovedReason, "the forecast moved to another server"); err != nil {
				return err
			}
		}
	}
	reader, ok := s.store.(queueForecastReader)
	if !ok {
		return nil
	}
	in, err := reader.QueueForecastInputs(ctx, now)
	if err != nil {
		return err
	}
	rows := queueForecastRows(s.platformComponentID, in, now)
	if len(rows) == 0 {
		return nil
	}
	return s.store.RecordPlatformMetrics(ctx, rows)
}

// capacityForecastJob is the clock's name for the forecast write.
const capacityForecastJob = "capacity-forecast"

// startCapacityForecast puts the forecast on the clock (ADR-0419), on whichever
// server holds the job's lease, so one forecast is written however many
// servers run. A failed pass is logged and the next one writes afresh.
func (s *Server) startCapacityForecast() error {
	return s.clock.Register(clock.Job{Name: capacityForecastJob, Every: capacityForecastEvery, Run: func(ctx context.Context, _ clock.Fire) time.Duration {
		pass, done := context.WithTimeout(ctx, capacityForecastTimeout)
		err := s.recordQueueForecast(pass, time.Now())
		done()
		if err != nil && ctx.Err() == nil {
			slog.Warn("capacity forecast write failed", "facility", "capacity", "error", err.Error())
		}
		return 0
	}})
}
