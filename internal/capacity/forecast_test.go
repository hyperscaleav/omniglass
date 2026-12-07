package capacity

import (
	"math"
	"testing"
	"time"
)

var day0 = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

// series builds one utilization per consecutive day from day0.
func series(us ...float64) []DayUtilization {
	out := make([]DayUtilization, len(us))
	for i, u := range us {
		out[i] = DayUtilization{Day: day0.AddDate(0, 0, i), Utilization: u}
	}
	return out
}

func TestForecastAlarmFiresAtThreshold(t *testing.T) {
	if !ForecastAlarm(0.80, DefaultForecastThreshold, false) {
		t.Error("a forecast at the threshold must alarm")
	}
	if ForecastAlarm(0.79, DefaultForecastThreshold, false) {
		t.Error("a forecast under the threshold must not alarm")
	}
}

func TestForecastAlarmHysteresis(t *testing.T) {
	// Firing holds until the forecast is under threshold minus the margin.
	if !ForecastAlarm(0.78, DefaultForecastThreshold, true) {
		t.Error("a firing alarm must hold just under the threshold")
	}
	if ForecastAlarm(0.80-ForecastClearMargin-0.001, DefaultForecastThreshold, true) {
		t.Error("a firing alarm must clear below threshold minus the margin")
	}
}

func TestTrendSaturatingUnderHorizonAlarms(t *testing.T) {
	// 0.50 rising 0.10 a day: day 4 reads 0.90 fitted, 1.0 one day on.
	tr := FitTrend(series(0.5, 0.6, 0.7, 0.8, 0.9))
	if !tr.Armed || !tr.Saturates {
		t.Fatalf("trend = %+v, want armed and saturating", tr)
	}
	if math.Abs(tr.SaturationDays-1) > 1e-6 {
		t.Errorf("SaturationDays = %v, want 1", tr.SaturationDays)
	}
	if !SaturationAlarm(tr.SaturationDays, tr.Saturates, DefaultSaturationHorizonDays, false) {
		t.Error("saturation in a day must alarm against a 7 day horizon")
	}
}

func TestTrendSlowClimbOutsideHorizonDoesNotAlarm(t *testing.T) {
	// 0.01 a day from 0.20: about 76 days out.
	tr := FitTrend(series(0.20, 0.21, 0.22, 0.23, 0.24))
	if !tr.Saturates || tr.SaturationDays < 70 || tr.SaturationDays > 80 {
		t.Fatalf("trend = %+v, want saturating in about 76 days", tr)
	}
	if SaturationAlarm(tr.SaturationDays, tr.Saturates, DefaultSaturationHorizonDays, false) {
		t.Error("saturation in 76 days must not alarm")
	}
}

func TestFlatTrendDoesNotSaturate(t *testing.T) {
	for _, tr := range []Trend{FitTrend(series(0.4, 0.4, 0.4, 0.4, 0.4)), FitTrend(series(0.6, 0.5, 0.4, 0.3, 0.2))} {
		if !tr.Armed || tr.Saturates {
			t.Errorf("trend = %+v, want armed and not saturating", tr)
		}
		if SaturationAlarm(tr.SaturationDays, tr.Saturates, DefaultSaturationHorizonDays, false) {
			t.Error("a flat or falling trend must not alarm")
		}
	}
}

func TestFewerThanThreeDaysDoesNotArm(t *testing.T) {
	tr := FitTrend(series(0.5, 0.95))
	if tr.Armed || tr.Saturates {
		t.Errorf("two days: trend = %+v, want not armed", tr)
	}
	if FitTrend(nil).Armed {
		t.Error("no days armed a trend")
	}
}

func TestTrendUsesOnlyTheLastFourteenDays(t *testing.T) {
	// 20 flat days then... days older than 14 before the newest are ignored:
	// an old climb followed by a long flat run reads flat.
	us := []float64{0.1, 0.2, 0.3, 0.4, 0.5, 0.6}
	for range 14 {
		us = append(us, 0.3)
	}
	if tr := FitTrend(series(us...)); tr.Saturates {
		t.Errorf("trend = %+v, want the old climb outside the 14 day window ignored", tr)
	}
}

func TestAlreadySaturatedReadsZeroDays(t *testing.T) {
	tr := FitTrend(series(1.0, 1.1, 1.2))
	if !tr.Saturates || tr.SaturationDays != 0 {
		t.Errorf("trend = %+v, want saturating now", tr)
	}
}

func TestSaturationAlarmHysteresis(t *testing.T) {
	if !SaturationAlarm(7.5, true, DefaultSaturationHorizonDays, true) {
		t.Error("a firing saturation alarm must hold within a day past the horizon")
	}
	if SaturationAlarm(8.5, true, DefaultSaturationHorizonDays, true) {
		t.Error("a firing saturation alarm must clear more than a day past the horizon")
	}
	if SaturationAlarm(7.5, true, DefaultSaturationHorizonDays, false) {
		t.Error("an idle saturation alarm must not fire past the horizon")
	}
}

func TestSaturationDaysValue(t *testing.T) {
	if got := SaturationDaysValue(Trend{Armed: true}); got != MaxSaturationDays {
		t.Errorf("no projection reads %v, want the cap %v", got, float64(MaxSaturationDays))
	}
	if got := SaturationDaysValue(Trend{Armed: true, Saturates: true, SaturationDays: 3.5}); got != 3.5 {
		t.Errorf("projection reads %v, want 3.5", got)
	}
	if got := SaturationDaysValue(Trend{Armed: true, Saturates: true, SaturationDays: 900}); got != MaxSaturationDays {
		t.Errorf("a far projection reads %v, want the cap", got)
	}
}

func TestNeverPolledTaskIsNotForecast(t *testing.T) {
	rate, n := ForecastSamplesPerSecond([]PollVolume{
		{Task: "a", SamplesPerPoll: 30, PollsPerSecond: 1.0 / 30, State: PollObserved},
		{Task: "b", PollsPerSecond: 1, State: PollNeverPolled},
	})
	if math.Abs(rate-1) > 1e-9 || n != 1 {
		t.Errorf("rate, not forecast = %v, %d; want 1, 1", rate, n)
	}
}

func TestIngestForecastScalesObservedUtilization(t *testing.T) {
	// Cadence now asks for twice the sample rate being landed: twice the load.
	if got := ForecastUtilization(0.30, 20, 10); math.Abs(got-0.60) > 1e-9 {
		t.Errorf("forecast = %v, want 0.60", got)
	}
	// Never below what is measured.
	if got := ForecastUtilization(0.30, 5, 10); got != 0.30 {
		t.Errorf("forecast = %v, want 0.30", got)
	}
	// Nothing to scale by: the observed reading stands.
	if got := ForecastUtilization(0.30, 20, 0); got != 0.30 {
		t.Errorf("forecast = %v, want 0.30", got)
	}
}

func TestForecastQueuesScalesOnlyIngest(t *testing.T) {
	hist := []QueueHistory{
		{Queue: QueueIngest, Latest: 0.30, Days: series(0.3, 0.3, 0.3)},
		{Queue: QueueOutbox, Latest: 0.30, Days: series(0.3, 0.3, 0.3)},
	}
	polls := []PollVolume{{Task: "a", SamplesPerPoll: 20, PollsPerSecond: 1, State: PollObserved}}
	got := ForecastQueues(hist, polls, 10)
	if math.Abs(got[0].Utilization-0.60) > 1e-9 {
		t.Errorf("ingest forecast = %v, want 0.60", got[0].Utilization)
	}
	if got[1].Utilization != 0.30 {
		t.Errorf("outbox forecast = %v, want its latest 0.30", got[1].Utilization)
	}
	if !got[0].Trend.Armed || got[0].Trend.Saturates {
		t.Errorf("trend = %+v, want armed, flat", got[0].Trend)
	}
}
