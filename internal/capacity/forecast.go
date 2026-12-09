package capacity

import (
	"maps"
	"math"
	"slices"
	"time"
)

// The forecast rulings (epic #3281, 2026-12-07): a queue alarms when its
// forecast utilization passes 80 percent or its linear trend reaches
// saturation within 7 days; the trend is fitted over 14 days and armed after 3
// days of data. The thresholds are defaults of platform variables, so a write
// of the variable moves them (see the seeded queue-forecast-high and
// queue-saturating rules).
const (
	// DefaultForecastThreshold is the forecast utilization that alarms.
	DefaultForecastThreshold = 0.80
	// DefaultSaturationHorizonDays is how near a projected saturation alarms.
	DefaultSaturationHorizonDays = 7
	// ForecastWindowDays is how many days the trend is fitted over.
	ForecastWindowDays = 14
	// ForecastArmDays is how many days of data arm the trend.
	ForecastArmDays = 3
	// ForecastClearMargin is the hysteresis of the forecast alarm: once
	// firing it holds until the forecast is under the threshold by this much.
	ForecastClearMargin = 0.05
	// SaturationClearDays is the hysteresis of the saturation alarm: once
	// firing it holds until the projection is this many days past the horizon.
	SaturationClearDays = 1
	// MaxSaturationDays caps the projected days: a projection past it, or
	// none, reads as this, "a year or more".
	MaxSaturationDays = 365
)

// DayUtilization is a queue's mean utilization over one UTC day.
type DayUtilization struct {
	Day         time.Time
	Utilization float64
}

// Trend is the linear fit of a queue's daily utilization.
type Trend struct {
	// Armed is whether there were enough days of data to trust the fit.
	Armed bool
	// SlopePerDay is the fitted change in utilization a day.
	SlopePerDay float64
	// Saturates is whether the fit reaches 100 percent; SaturationDays is the
	// days from the newest day until it does (0 if already there).
	Saturates      bool
	SaturationDays float64
}

// FitTrend fits a least squares line through the days within ForecastWindowDays
// of the newest, and projects when it reaches 1. It is armed only with at
// least ForecastArmDays distinct days in that window; unarmed it projects
// nothing. A falling or flat line never saturates.
func FitTrend(days []DayUtilization) Trend {
	if len(days) == 0 {
		return Trend{}
	}
	byDay := map[int64]float64{}
	var newest int64 = math.MinInt64
	for _, d := range days {
		k := d.Day.UTC().Unix() / 86400
		byDay[k] = d.Utilization
		newest = max(newest, k)
	}
	var xs, ys []float64
	for _, k := range slices.Sorted(maps.Keys(byDay)) {
		if newest-k >= ForecastWindowDays {
			continue
		}
		xs = append(xs, float64(k-newest))
		ys = append(ys, byDay[k])
	}
	if len(xs) < ForecastArmDays {
		return Trend{}
	}
	var sx, sy, sxx, sxy float64
	for i := range xs {
		sx += xs[i]
		sy += ys[i]
		sxx += xs[i] * xs[i]
		sxy += xs[i] * ys[i]
	}
	n := float64(len(xs))
	slope := (n*sxy - sx*sy) / (n*sxx - sx*sx)
	intercept := (sy - slope*sx) / n
	t := Trend{Armed: true, SlopePerDay: slope}
	atNewest := intercept // x of the newest day is 0
	switch {
	case atNewest >= 1:
		t.Saturates, t.SaturationDays = true, 0
	case slope > 1e-9:
		t.Saturates, t.SaturationDays = true, (1-atNewest)/slope
	}
	return t
}

// SaturationDaysValue is the figure written as queue-saturation-days: the
// projected days, capped at MaxSaturationDays, which is also what no
// projection reads.
func SaturationDaysValue(t Trend) float64 {
	if !t.Saturates {
		return MaxSaturationDays
	}
	return math.Min(t.SaturationDays, MaxSaturationDays)
}

// ForecastAlarm decides the forecast alarm: fire at or over threshold; once
// firing, hold until the forecast is under threshold minus ForecastClearMargin,
// so a forecast sitting at the line does not flap. The seeded queue-forecast-high
// rule states the same two criteria.
func ForecastAlarm(forecast, threshold float64, firing bool) bool {
	if firing {
		return forecast >= threshold-ForecastClearMargin
	}
	return forecast >= threshold
}

// SaturationAlarm decides the saturation alarm: fire when a projection
// reaches 100 percent within horizonDays; once firing, hold until it is more
// than SaturationClearDays past the horizon, or there is no projection. The
// seeded queue-saturating rule states the same two criteria.
func SaturationAlarm(days float64, saturates bool, horizonDays float64, firing bool) bool {
	if !saturates {
		return false
	}
	if firing {
		return days <= horizonDays+SaturationClearDays
	}
	return days <= horizonDays
}

// ForecastSamplesPerSecond is the sample rate the polling tasks ask for at
// their configured cadence: each observed task's last samples per poll times
// its polls a second. A never-polled task has no observed yield, so it is not
// forecast; how many were left out is returned beside the rate.
func ForecastSamplesPerSecond(polls []PollVolume) (rate float64, notForecast int) {
	for _, p := range polls {
		r, ok := p.SamplesPerSecond()
		if !ok {
			notForecast++
			continue
		}
		rate += r
	}
	return rate, notForecast
}

// ForecastUtilization scales a queue's observed utilization by how much more
// (or less) sample load the tasks' configured cadence asks for than is landing
// now: forecastRate over observedRate. Never below the observed reading, so a
// forecast does not hide load already measured; with no observed rate there is
// nothing to scale by and the observed reading stands.
func ForecastUtilization(observed, forecastRate, observedRate float64) float64 {
	if observedRate <= 0 || forecastRate <= 0 || math.IsNaN(observed) {
		return observed
	}
	return math.Max(observed, observed*forecastRate/observedRate)
}

// QueueHistory is one queue's recent utilization: its daily means and its
// newest reading.
type QueueHistory struct {
	Queue  Queue
	Days   []DayUtilization
	Latest float64
}

// QueueForecast is the forecast for one queue: the utilization expected at the
// tasks' configured cadence and the fitted trend of its daily utilization.
type QueueForecast struct {
	Queue       Queue
	Utilization float64
	Trend       Trend
}

// ForecastQueues forecasts every queue in hist. The ingest queue's forecast
// is its latest utilization scaled by the cadence's sample rate (polls, over
// the tasks with an observed yield) against observedSamplesPerSecond, what
// lands now; every other queue has no driver of growth known, so its forecast
// is its latest reading and only the trend looks ahead. Pure.
func ForecastQueues(hist []QueueHistory, polls []PollVolume, observedSamplesPerSecond float64) []QueueForecast {
	rate, _ := ForecastSamplesPerSecond(polls)
	out := make([]QueueForecast, 0, len(hist))
	for _, h := range hist {
		u := h.Latest
		if h.Queue == QueueIngest {
			u = ForecastUtilization(h.Latest, rate, observedSamplesPerSecond)
		}
		out = append(out, QueueForecast{Queue: h.Queue, Utilization: u, Trend: FitTrend(h.Days)})
	}
	return out
}
