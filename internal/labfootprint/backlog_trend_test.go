package labfootprint

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// gauges is a backlog read once a minute from t0, each value the stream's
// last sequence less its ack floor at that report.
func gauges(t0 time.Time, held ...float64) Backlog {
	var b Backlog
	for i, h := range held {
		b = append(b, BacklogSample{At: t0.Add(time.Duration(i) * time.Minute), Head: 1e6 + float64(i)*1000, Floor: 1e6 + float64(i)*1000 - h, SeenHead: true, SeenFloor: true})
	}
	return b
}

// The 3,000 soak's saturated lane (#1896): the backlog rose at every report
// and ended thousands of batches above where it began, so the trend reads
// growing by the difference.
func TestBacklogTrendRisingAtEveryReadIsGrowing(t *testing.T) {
	t0 := time.Date(2026, 11, 13, 19, 52, 0, 0, time.UTC)
	b := gauges(t0, 6500, 7300, 8100, 9000, 9800, 10600)
	got := BacklogTrendOf(b, t0, t0.Add(5*time.Minute), 30)
	if !got.Measured || got.Reads != 6 || got.First != 6500 || got.Last != 10600 || got.Max != 10600 {
		t.Fatalf("trend = %+v, want measured over 6 reads from 6500 to 10600", got)
	}
	if got.Growth != 4100 {
		t.Fatalf("growth = %v, want 4100: the backlog rose at every read", got.Growth)
	}
}

// The healthy soak after #1935 held 0 to 8 in flight and once 174: a backlog
// that rises and falls, or rises by less than its slack, is in
// flight, not growing.
func TestBacklogTrendInFlightIsNotGrowing(t *testing.T) {
	t0 := time.Date(2026, 11, 21, 14, 0, 0, 0, time.UTC)
	for name, held := range map[string][]float64{
		"steady":               {3, 5, 2, 8, 0, 4},
		"one spike":            {2, 4, 174, 6, 3, 1},
		"rising within slack":  {1, 4, 9, 15, 22, 29},
		"rising then draining": {100, 400, 900, 1500, 1200, 1800},
	} {
		got := BacklogTrendOf(gauges(t0, held...), t0, t0.Add(5*time.Minute), 30)
		if !got.Measured || got.Growth != 0 {
			t.Errorf("%s: trend = %+v, want measured and not growing", name, got)
		}
	}
}

// Only the reports inside the window count, and a report missing either gauge
// is no read of the backlog.
func TestBacklogTrendReadsOnlyTheWindowsWholeReports(t *testing.T) {
	t0 := time.Date(2026, 11, 13, 19, 52, 0, 0, time.UTC)
	b := gauges(t0.Add(-2*time.Minute), 0, 0, 100, 200, 300, 400, 500, 0, 0)
	b[4].SeenFloor = false
	got := BacklogTrendOf(b, t0, t0.Add(4*time.Minute), 30)
	if got.Reads != 4 || got.First != 100 || got.Last != 500 || got.Growth != 400 {
		t.Fatalf("trend = %+v, want the 4 whole reports inside the window, 100 to 500", got)
	}
}

// Fewer than three reads cannot say whether the backlog rose across
// consecutive reports, so the trend is not measured, with why.
func TestBacklogTrendNeedsThreeReads(t *testing.T) {
	t0 := time.Date(2026, 11, 13, 19, 52, 0, 0, time.UTC)
	got := BacklogTrendOf(gauges(t0, 100, 9000), t0, t0.Add(5*time.Minute), 30)
	if got.Measured || !strings.Contains(got.Reason, "2 reports") {
		t.Fatalf("trend = %+v, want not measured naming the 2 reports read", got)
	}
}

// The measure's table and JSON carry the trend: a growing backlog says so in
// its row, and one not measured says why under the table.
func TestScaleReportReadsTheIngestBacklog(t *testing.T) {
	t0 := time.Date(2026, 11, 13, 19, 52, 0, 0, time.UTC)
	growing := SummarizeScale(ScaleRun{Backlog: BacklogTrendOf(gauges(t0, 6500, 7300, 8100, 9000), t0, t0.Add(5*time.Minute), 30)})
	if got := growing.Table(); !strings.Contains(got, "ingest backlog") || !strings.Contains(got, "6,500 to 9,000 batches over 4 reports, at most 9,000 (growing)") {
		t.Errorf("a growing backlog's row:\n%s", got)
	}
	b, err := json.Marshal(growing)
	if err != nil {
		t.Fatal(err)
	}
	if want := `"ingest_backlog":{"measured":true,"reads":4,"first":6500,"last":9000,"max":9000,"growth":2500,"slack":30}`; !strings.Contains(string(b), want) {
		t.Errorf("JSON %s, want %s", b, want)
	}
	unread := SummarizeScale(ScaleRun{Backlog: BacklogTrendOf(nil, t0, t0.Add(5*time.Minute), 30)}).Table()
	if !strings.Contains(unread, "ingest backlog not measured: the server gauged the stream in 0 reports") {
		t.Errorf("an unmeasured backlog does not say why:\n%s", unread)
	}
}

// A backlog in flight is what arrives while a lane holds one batch: the 3,000
// lab's 36 batches a second read up to 71 in flight with every lane keeping
// up. The slack is ten seconds of the fleet's batches, and never under one
// batch an outpost, so a small lab's wobble is not read as growth.
func TestBacklogSlackIsTenSecondsOfBatches(t *testing.T) {
	for _, tc := range []struct {
		outposts int
		rate     float64
		want     float64
	}{
		{30, 36.2, 362},
		{1, 0.4, 4},
		{18, 0, 18},
		{3, 1.25, 13},
	} {
		if got := BacklogSlack(tc.outposts, tc.rate); got != tc.want {
			t.Errorf("BacklogSlack(%d, %v) = %v, want %v", tc.outposts, tc.rate, got, tc.want)
		}
	}
	// The 3,000 lab's widest in-flight swing reads in flight at that slack.
	t0 := time.Date(2026, 12, 3, 0, 32, 0, 0, time.UTC)
	if got := BacklogTrendOf(gauges(t0, 2, 9, 30, 71), t0, t0.Add(5*time.Minute), BacklogSlack(30, 36.2)); got.Growth != 0 {
		t.Errorf("a 2 to 71 swing at 36 batches a second read growing: %+v", got)
	}
}
