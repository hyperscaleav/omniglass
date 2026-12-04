package labfootprint

import (
	"slices"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/collection/probekeys"
	"github.com/hyperscaleav/omniglass/internal/delivery"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// The schedule read (#1693) sums each outpost's runs due and runs made per kind
// over the window, from the schedule hop's own instances of the two count
// keys, one `instance|due|made` a line.
func TestScheduleQueryReadsTheScheduleHopInstances(t *testing.T) {
	q := ScheduleQuery(at(0), at(600))
	for _, want := range []string{"'" + writerclass.DeliveryInCount + "'", "'" + writerclass.DeliveryOutCount + "'",
		"like 'schedule/%'", "to_timestamp(" + epoch(at(0)) + ")", "to_timestamp(" + epoch(at(600)) + ")", "from outpost"} {
		if !strings.Contains(q, want) {
			t.Errorf("the schedule query has no %q:\n%s", want, q)
		}
	}
}

// The parse keeps the schedule hop's kinds, in kind order, and drops what is
// no schedule instance; a count that is not a number is an error.
func TestParseSchedule(t *testing.T) {
	got, err := ParseSchedule("schedule/property|3|2\nschedule/metric|4|3\noutpost/metric|9|9\nschedule/bogus|1|1\n\n")
	if err != nil {
		t.Fatal(err)
	}
	want := []ScheduleCount{{Kind: delivery.Metric, Due: 4, Made: 3}, {Kind: delivery.Property, Due: 3, Made: 2}}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("parsed %+v, want %+v", got, want)
	}
	if _, err := ParseSchedule("schedule/metric|four|3\n"); err == nil {
		t.Error("a count that is no number parsed")
	}
}

// A kind's schedule row is its dues in and its runs made out, absent when
// nothing fell due; the rows lead each kind's other hops on the outpost lane,
// and the push lane's rows, which no schedule produced, follow the outpost lane's.
func TestScheduleRowsLeadTheirKind(t *testing.T) {
	sched := ScheduleRowsOf([]ScheduleCount{{Kind: delivery.Property, Due: 5, Made: 5}, {Kind: delivery.Log}})
	if len(sched) != 1 || sched[0].Loss == nil || *sched[0].Loss != 0 || sched[0].Cause() != "" {
		t.Fatalf("rows = %+v, want one property row reading 0, no cause", sched)
	}
	ingest := []DeliveryRow{{Lane: LaneOutpost, Hop: delivery.Ingest, Kind: delivery.Metric}, {Lane: LaneOutpost, Hop: delivery.Ingest, Kind: delivery.Property},
		{Lane: LanePush, Hop: delivery.Ingest, Kind: delivery.Metric}}
	rows := WithSchedule(sched, ingest)
	var order []string
	for _, r := range rows {
		order = append(order, string(r.Lane)+"/"+string(r.Kind)+"/"+string(r.Hop))
	}
	if got := strings.Join(order, " "); got != "outpost/metric/ingest outpost/property/schedule outpost/property/ingest push/metric/ingest" {
		t.Errorf("rows in order %s", got)
	}
}

// The per-outpost read (#3130) sums each outpost's endpoint poll dues and skipped
// dues over the window, one `outpost|due|skipped` a line, so one overloaded outpost stands out
// from the fleet's sum.
func TestScheduleByOutpostQuery(t *testing.T) {
	q := ScheduleByOutpostQuery(at(0), at(600))
	for _, want := range []string{"'" + probekeys.PollDueCount + "'", "'" + probekeys.PollSkippedCount + "'",
		"o.user_id = s.collector_outpost_id", "group by o.name", "to_timestamp(" + epoch(at(0)) + ")"} {
		if !strings.Contains(q, want) {
			t.Errorf("the per-outpost schedule query has no %q:\n%s", want, q)
		}
	}
}

// The parse keeps each outpost's dues and runs made, the skipped dues the
// difference, worst first; a count that is no number is an error.
func TestParseScheduleByOutpost(t *testing.T) {
	got, err := ParseScheduleByOutpost("edge-branch-01|100|0\nedge-hq|1000|340\nedge-regional-01|200|10\n\n")
	if err != nil {
		t.Fatal(err)
	}
	want := []OutpostSkips{{Outpost: "edge-hq", Due: 1000, Made: 660, Skipped: 340},
		{Outpost: "edge-regional-01", Due: 200, Made: 190, Skipped: 10},
		{Outpost: "edge-branch-01", Due: 100, Made: 100}}
	if !slices.Equal(got, want) {
		t.Errorf("parsed %+v, want %+v", got, want)
	}
	if _, err := ParseScheduleByOutpost("edge-hq|many|3\n"); err == nil {
		t.Error("a count that is no number parsed")
	}
	// Skips past the dues (a window's edge) are no negative made.
	if got, _ := ParseScheduleByOutpost("edge-a|5|6\n"); got[0].Made != 0 || got[0].Skipped != 5 {
		t.Errorf("skipped %d for more made than due", got[0].Skipped)
	}
}

// The report names each outpost that skipped, with its share of its dues, so
// the one at fault stands out, and says how many outposts it read.
func TestScheduleSkipsTable(t *testing.T) {
	var b strings.Builder
	ScaleReport{ScheduleOutposts: []string{"edge-branch-01", "edge-hq"},
		ScheduleSkips: []OutpostSkips{{Outpost: "edge-hq", Due: 1000, Made: 660, Skipped: 340},
			{Outpost: "edge-branch-01", Due: 100, Made: 100}}}.skipTable(&b)
	got := b.String()
	if !strings.Contains(got, "edge-hq") || !strings.Contains(got, "340") || !strings.Contains(got, "0.34") {
		t.Errorf("skip table lacks the hq's 340 skips at 0.34:\n%s", got)
	}
	if !strings.Contains(got, "skips read for 2 of 2 outposts") {
		t.Errorf("skip table lacks the read count:\n%s", got)
	}
	if strings.Contains(got, "edge-branch-01") {
		t.Errorf("skip table lists an outpost that skipped nothing:\n%s", got)
	}
	b.Reset()
	ScaleReport{}.skipTable(&b)
	if b.Len() != 0 {
		t.Errorf("a report with no schedule read printed %q", b.String())
	}
}

// "none" reads only when every outpost reported and none skipped; a read that
// missed outposts names each, says their skips are unknown, and never reads none.
func TestScheduleSkipsNoneOnlyOnACompleteRead(t *testing.T) {
	var b strings.Builder
	ScaleReport{ScheduleOutposts: []string{"edge-a", "edge-b"},
		ScheduleSkips: []OutpostSkips{{Outpost: "edge-a", Due: 9, Made: 9}, {Outpost: "edge-b", Due: 9, Made: 9}}}.skipTable(&b)
	if got := b.String(); !strings.Contains(got, "none on any outpost") || !strings.Contains(got, "2 of 2") {
		t.Errorf("a complete clean read reads %q, want none and 2 of 2", got)
	}
	b.Reset()
	ScaleReport{ScheduleOutposts: []string{"edge-a", "edge-b", "edge-hq"},
		ScheduleSkips: []OutpostSkips{{Outpost: "edge-a", Due: 9, Made: 9}}}.skipTable(&b)
	got := b.String()
	if strings.Contains(got, "none") && !strings.Contains(got, "unknown") {
		t.Errorf("an incomplete read reads none:\n%s", got)
	}
	if strings.Contains(got, "none on any outpost") {
		t.Errorf("an incomplete read reads all-clear:\n%s", got)
	}
	for _, want := range []string{"skips read for 1 of 3 outposts", "edge-b", "edge-hq", "no data yet (ingest backlog)", "unknown"} {
		if !strings.Contains(got, want) {
			t.Errorf("an incomplete read lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "edge-a ") && strings.Contains(got, "no data yet (ingest backlog)\nedge-a") {
		t.Errorf("a reporting outpost is named as missing:\n%s", got)
	}
}

// The outposts the lab has are read beside the counts, so a missing one shows.
func TestOutpostNamesQuery(t *testing.T) {
	if q := OutpostNamesQuery(); !strings.Contains(q, "from outpost") || !strings.Contains(q, "order by") {
		t.Errorf("the outpost names query is %q", q)
	}
	if got := ParseOutpostNames("edge-b\n\nedge-a\n"); len(got) != 2 || got[0] != "edge-a" || got[1] != "edge-b" {
		t.Errorf("parsed %v", got)
	}
}
