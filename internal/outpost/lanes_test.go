package outpost

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/driver"
)

// A driver emit lands on any lane (#1145), outpost side: an event rides the
// batch's event lane and a component's log line its task_logs lane (never
// the self-log lane), an unclaimed message lands as a log line under the
// endpoint's listen task when the spec says unmatched: log, and a plain
// poll's events and log lines fire only when they change.

func TestGroupForCarriesEventsAndTaskLogs(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 10, 25, 12, 0, 0, 0, time.UTC)
	dps := []collection.Sample{
		{Name: "video-input", Text: "hdmi2", IsText: true, TS: at},
		{Name: "input-changed", Lane: driver.LaneEvent, Text: "Input changed", IsText: true, Attributes: json.RawMessage(`{"input":"hdmi2"}`), TS: at},
		{Lane: driver.LaneLog, Text: "backlight driver reset", IsText: true, Severity: "warning", Facility: "panel", Source: "nvp", Attributes: json.RawMessage(`{"zone":"front"}`), TS: at},
	}
	ev := groupFor("t1", dps)
	if len(ev.GetProperties()) != 1 || len(ev.GetEvents()) != 1 || len(ev.GetTaskLogs()) != 1 {
		t.Fatalf("lanes = %d properties / %d events / %d task logs, want 1/1/1", len(ev.GetProperties()), len(ev.GetEvents()), len(ev.GetTaskLogs()))
	}
	// A task group has no self-log lane (#1582), so a component's line
	// cannot ride it: the check the batch needed is the type's now.
	e := ev.GetEvents()[0]
	if e.GetName() != "input-changed" || e.GetMessage() != "Input changed" || string(e.GetPayload()) != `{"input":"hdmi2"}` || !e.GetTs().AsTime().Equal(at) {
		t.Fatalf("event = %+v", e)
	}
	l := ev.GetTaskLogs()[0]
	if l.GetMessage() != "backlight driver reset" || l.GetSeverity() != "warning" || l.GetFacility() != "panel" || l.GetSource() != "nvp" ||
		string(l.GetAttributes()) != `{"zone":"front"}` || !l.GetTs().AsTime().Equal(at) {
		t.Fatalf("task log = %+v", l)
	}
}

func TestSampleFromEmittedKeepsEveryLane(t *testing.T) {
	t.Parallel()
	at := time.Now().UTC()
	for _, e := range []driver.Emitted{
		{Name: "uptime", Lane: driver.LaneMetric, Value: 7, TS: at},
		{Name: "video-input", Lane: driver.LaneProperty, Text: "hdmi1", IsText: true, TS: at},
		{Name: "input-changed", Lane: driver.LaneEvent, Text: "m", IsText: true, Attributes: json.RawMessage(`{}`), TS: at},
		{Lane: driver.LaneLog, Text: "m", IsText: true, Severity: "info", TS: at},
	} {
		s := collection.FromEmitted(e)
		wantLane := ""
		if e.Lane == driver.LaneEvent || e.Lane == driver.LaneLog {
			wantLane = e.Lane
		}
		if s.Lane != wantLane || s.Name != e.Name || s.Value != e.Value || s.Text != e.Text || s.IsText != e.IsText || s.Severity != e.Severity || !s.TS.Equal(at) {
			t.Fatalf("FromEmitted(%+v) = %+v", e, s)
		}
	}
}

func unmatchedLogTask(id string) collection.TaskSpec {
	task := listenTask(id, "ep-1", "10.0.0.5:51325")
	task.Spec = json.RawMessage(`{"driver":"newtron-panel-nvp","function":"events","arm":["SUBSCRIBE INPUT"],
		"match":{"prefix":"EVT INPUT "}, "unmatched":"log",
		"emits":[{"name":"video-input","lane":"property","extract":{"regex":"^EVT INPUT (\\S+)$"}}]}`)
	return task
}

// TestUnmatchedLogLandsEachUnclaimedMessage: under unmatched: log, every
// message no listener claims lands at once as a log line (the whole message,
// raw arrival) under the endpoint's first listen task, and is still counted
// for the tick's self-log.
func TestUnmatchedLogLandsEachUnclaimedMessage(t *testing.T) {
	t.Parallel()
	c := newCapture()
	want, _ := desiredSessions([]collection.TaskSpec{unmatchedLogTask("l1")}, map[string]collection.SessionDialer{"tcp": &heldFakeDialer{}})
	w := want["ep-1"]
	if w.policy != driver.UnmatchedLog {
		t.Fatalf("policy = %q, want log", w.policy)
	}
	r := newListenerRouter(c.hooks(&transitionLog{}))
	r.set(w.listeners, w.policy)

	r.Unclaimed(driver.LineMessage("EVT SCENE presentation"))
	r.Unclaimed(driver.Message{Data: `{"a":1}`, Event: "status"})
	got := c.samplesOf("l1")
	if len(got) != 2 {
		t.Fatalf("landed %d log lines, want 2: %+v", len(got), got)
	}
	if got[0].Lane != driver.LaneLog || got[0].Text != "EVT SCENE presentation" || got[0].Name != "" {
		t.Fatalf("first log line = %+v", got[0])
	}
	if got[1].Text != `{"a":1}` || !strings.Contains(string(got[1].Attributes), `"event":"status"`) {
		t.Fatalf("an event's log line = %+v %s, want its data with the event name as an attribute", got[1], got[1].Attributes)
	}
	if n, _, policy := r.drain(); n != 2 || policy != driver.UnmatchedLog {
		t.Fatalf("drain = %d %q, want both still counted", n, policy)
	}
}

// TestUnmatchedDiscardLandsNothing: the default stays discard.
func TestUnmatchedDiscardLandsNothing(t *testing.T) {
	t.Parallel()
	c := newCapture()
	want, _ := desiredSessions([]collection.TaskSpec{listenTask("l1", "ep-1", "10.0.0.5:51325")}, map[string]collection.SessionDialer{"tcp": &heldFakeDialer{}})
	r := newListenerRouter(c.hooks(&transitionLog{}))
	r.set(want["ep-1"].listeners, want["ep-1"].policy)
	r.Unclaimed(driver.LineMessage("NOISE"))
	if got := c.samplesOf("l1"); len(got) != 0 {
		t.Fatalf("discard landed %+v", got)
	}
}

// TestAPlainPollFiresOccurrencesOnChange: a poll's event and log line land
// when their content differs from what that task last landed, not on the
// ticks between; metrics and properties pass through untouched (the
// property lane has its own transition guard); a task that leaves the
// worklist is forgotten.
func TestAPlainPollFiresOccurrencesOnChange(t *testing.T) {
	t.Parallel()
	s := newPollSchedule()
	t0 := time.Now().UTC()
	tick := func(msg string, at time.Time) []collection.Sample {
		return []collection.Sample{
			{Name: "uptime", Value: 1, TS: at},
			{Lane: driver.LaneLog, Text: msg, IsText: true, Severity: "error", TS: at},
			{Name: "fault-raised", Lane: driver.LaneEvent, Text: msg, IsText: true, TS: at},
		}
	}
	first := s.changed("p1", tick("lamp failed", t0))
	if len(first) != 3 {
		t.Fatalf("first run landed %d, want all 3", len(first))
	}
	s.commitChanged("p1", first)
	again := s.changed("p1", tick("lamp failed", t0.Add(time.Minute)))
	if len(again) != 1 || again[0].Name != "uptime" {
		t.Fatalf("an unchanged run landed %+v, want the metric alone", again)
	}
	s.commitChanged("p1", again)
	changed := s.changed("p1", tick("fan stalled", t0.Add(2*time.Minute)))
	if len(changed) != 3 {
		t.Fatalf("a changed run landed %d, want all 3", len(changed))
	}
	s.commitChanged("p1", changed)
	s.retain(map[string]bool{})
	if back := s.changed("p1", tick("fan stalled", t0.Add(3*time.Minute))); len(back) != 3 {
		t.Fatalf("a task the worklist dropped and returned landed %d, want all 3", len(back))
	}
}

// TestTwoNamelessOccurrencesKeepTheirOwnMemory (adversarial review, finding
// 3): two log lines from one poll share a name ("") and two events may share
// a type; each is remembered by its emit, so neither repeats on an unchanged
// run.
func TestTwoNamelessOccurrencesKeepTheirOwnMemory(t *testing.T) {
	t.Parallel()
	s := newPollSchedule()
	tick := func() []collection.Sample {
		return []collection.Sample{
			{Lane: driver.LaneLog, Text: "last error: lamp", IsText: true, Emit: 0},
			{Lane: driver.LaneLog, Text: "last warning: fan", IsText: true, Emit: 1},
		}
	}
	first := s.changed("p1", tick())
	s.commitChanged("p1", first)
	for run := 2; run <= 4; run++ {
		if again := s.changed("p1", tick()); len(again) != 0 {
			t.Fatalf("run %d of an unchanged poll landed %+v, want nothing", run, again)
		}
	}
}

// A driver emit's authored instance (#1252) rides the wire on every lane
// that names one: an emit with none rides none, the consumer landing it at
// the empty instance.
func TestGroupForCarriesAnEmitsInstance(t *testing.T) {
	t.Parallel()
	dps := []collection.Sample{
		collection.FromEmitted(driver.Emitted{Name: "fan-speed", Instance: "intake", Lane: driver.LaneMetric, Value: 1200}),
		collection.FromEmitted(driver.Emitted{Name: "temperature", Lane: driver.LaneMetric, Value: 41}),
		collection.FromEmitted(driver.Emitted{Name: "outlet-state", Instance: "3", Lane: driver.LaneProperty, Text: "on", IsText: true}),
		collection.FromEmitted(driver.Emitted{Name: "input-changed", Instance: "rx-2", Lane: driver.LaneEvent, Text: "m", IsText: true}),
	}
	ev := groupFor("t1", dps)
	if len(ev.GetMetrics()) != 2 || ev.GetMetrics()[0].GetInstance() != "intake" || ev.GetMetrics()[1].GetInstance() != "" {
		t.Fatalf("metrics = %v, want fan-speed at intake and temperature at none", ev.GetMetrics())
	}
	if len(ev.GetProperties()) != 1 || ev.GetProperties()[0].GetInstance() != "3" {
		t.Fatalf("properties = %v, want outlet-state at 3", ev.GetProperties())
	}
	if len(ev.GetEvents()) != 1 || ev.GetEvents()[0].GetInstance() != "rx-2" {
		t.Fatalf("events = %v, want input-changed at rx-2", ev.GetEvents())
	}
}

// A complete table read (#2886) rides its task's group as the rows it saw,
// beside the rows' samples at their instances; a read of no rows still
// rides, since it says the table is empty. It is never a sample.
func TestGroupForCarriesATableRead(t *testing.T) {
	t.Parallel()
	dps := []collection.Sample{
		collection.FromEmitted(driver.Emitted{Name: "link-speed", Instance: "ge-0/0/1", Lane: driver.LaneMetric, Value: 1000}),
		collection.FromEmitted(driver.Emitted{Lane: driver.LaneTable, Rows: []string{"ge-0/0/1", "ge-0/0/2"}}),
	}
	ev := groupFor("t1", dps)
	if len(ev.GetMetrics()) != 1 || len(ev.GetProperties()) != 0 || len(ev.GetEvents()) != 0 || len(ev.GetTaskLogs()) != 0 {
		t.Fatalf("lanes = %v, want the one metric and the table read as no sample", ev)
	}
	if tr := ev.GetTableRead(); tr == nil || strings.Join(tr.GetInstances(), ",") != "ge-0/0/1,ge-0/0/2" {
		t.Fatalf("table read = %v, want both rows", tr)
	}
	empty := groupFor("t1", []collection.Sample{collection.FromEmitted(driver.Emitted{Lane: driver.LaneTable})})
	if tr := empty.GetTableRead(); tr == nil || len(tr.GetInstances()) != 0 {
		t.Fatalf("an empty table's read = %v, want a read of no rows", tr)
	}
	if none := groupFor("t1", dps[:1]); none.GetTableRead() != nil {
		t.Fatalf("a group with no table read carries %v", none.GetTableRead())
	}
}

// A run now shows what the read landed (#1163); a table read is the
// group's account of its rows, not a sample, so it is not among them.
func TestARunShowsNoTableReadAsASample(t *testing.T) {
	t.Parallel()
	got := runSamples([]collection.Sample{
		collection.FromEmitted(driver.Emitted{Name: "link-speed", Instance: "ge-0/0/1", Lane: driver.LaneMetric, Value: 1000}),
		collection.FromEmitted(driver.Emitted{Lane: driver.LaneTable, Rows: []string{"ge-0/0/1"}}),
	})
	if len(got) != 1 || got[0].Name != "link-speed" {
		t.Fatalf("run samples %+v, want link-speed alone", got)
	}
}
