package outpost

import (
	"fmt"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/delivery"
	ogv1 "github.com/hyperscaleav/omniglass/proto/og/v1"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// bigGroup is task t-big's group with n samples on each lane and a complete
// read of n rows.
func bigGroup(n int) *ogv1.TaskGroup {
	g := &ogv1.TaskGroup{TaskId: "t-big", Ts: timestamppb.Now(), TableRead: &ogv1.TableRead{}}
	for i := range n {
		in := fmt.Sprintf("row-%05d", i)
		g.TableRead.Instances = append(g.TableRead.Instances, in)
		g.Metrics = append(g.Metrics, &ogv1.MetricSample{Name: "tcp-connect-time", Value: float64(i), Instance: in})
		g.Properties = append(g.Properties, &ogv1.PropertySample{Name: "state", ValueJson: `"on"`, Instance: in})
		g.Events = append(g.Events, &ogv1.EventSample{Name: "changed", Instance: in, Message: "m"})
		g.TaskLogs = append(g.TaskLogs, &ogv1.LogLine{Message: strings.Repeat("l", 20)})
	}
	return g
}

// TestSplitGroupUnderTheBudgetIsTheGroup: a group that fits is returned as
// is, one part.
func TestSplitGroupUnderTheBudgetIsTheGroup(t *testing.T) {
	t.Parallel()
	g := bigGroup(3)
	parts := splitGroup(g, 1<<20)
	if len(parts) != 1 || parts[0] != g {
		t.Fatalf("parts %d, want the group itself", len(parts))
	}
}

// TestSplitGroupKeepsEverySampleInOrderUnderTheBudget (#3129): a group over
// the budget is cut into parts that each encode as a batch field within it,
// carry the task and its ts, and together hold every sample of every lane
// once, in order; each part carries the whole table read, so the server
// holds each part's rows to the instance cap as it held the group's.
func TestSplitGroupKeepsEverySampleInOrderUnderTheBudget(t *testing.T) {
	t.Parallel()
	const budget = 24 << 10
	g := bigGroup(500)
	read := proto.Size(g.TableRead)
	if read >= budget/2 {
		t.Fatalf("the read is %d bytes: the fixture wants it well under the budget", read)
	}
	want := map[delivery.Kind]int{}
	delivery.GroupItems(want, g)
	parts := splitGroup(proto.Clone(g).(*ogv1.TaskGroup), budget)
	if len(parts) < 2 {
		t.Fatalf("%d parts, want the group cut", len(parts))
	}
	got := map[delivery.Kind]int{}
	var metrics, props, events, logs []string
	for i, p := range parts {
		if n := groupFieldSize(p); n > budget {
			t.Fatalf("part %d is %d bytes, over the %d budget", i, n, budget)
		}
		if p.GetTaskId() != "t-big" || !proto.Equal(p.GetTs(), g.GetTs()) {
			t.Fatalf("part %d is task %q at %v, want the group's task and ts", i, p.GetTaskId(), p.GetTs())
		}
		if !proto.Equal(p.GetTableRead(), g.GetTableRead()) {
			t.Fatalf("part %d does not carry the whole table read", i)
		}
		delivery.GroupItems(got, p)
		for _, m := range p.GetMetrics() {
			metrics = append(metrics, m.GetInstance())
		}
		for _, x := range p.GetProperties() {
			props = append(props, x.GetInstance())
		}
		for _, e := range p.GetEvents() {
			events = append(events, e.GetInstance())
		}
		for _, l := range p.GetTaskLogs() {
			logs = append(logs, l.GetMessage())
		}
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("parts carry %v items, want the group's %v", got, want)
	}
	for _, lane := range [][]string{metrics, props, events} {
		if len(lane) != 500 {
			t.Fatalf("a lane carries %d samples, want 500", len(lane))
		}
		for i, in := range lane {
			if in != fmt.Sprintf("row-%05d", i) {
				t.Fatalf("sample %d is %s: out of order", i, in)
			}
		}
	}
	if len(logs) != 500 {
		t.Fatalf("logs %d, want 500", len(logs))
	}
}

// TestSplitGroupLetsOneOversizedSampleRideAlone: a sample bigger than the
// budget cannot be cut; it rides in a part of its own, the samples around it
// in parts under the budget.
func TestSplitGroupLetsOneOversizedSampleRideAlone(t *testing.T) {
	t.Parallel()
	const budget = 1 << 10
	g := &ogv1.TaskGroup{TaskId: "t", Properties: []*ogv1.PropertySample{
		{Name: "a", ValueJson: `"1"`},
		{Name: "blob", ValueJson: strings.Repeat("x", 4<<10)},
		{Name: "b", ValueJson: `"2"`},
	}}
	parts := splitGroup(g, budget)
	var names []string
	for _, p := range parts {
		var ns []string
		for _, x := range p.GetProperties() {
			ns = append(ns, x.GetName())
		}
		names = append(names, strings.Join(ns, ","))
	}
	if fmt.Sprint(names) != "[a blob b]" {
		t.Fatalf("parts %v, want [a blob b]: the oversized sample alone", names)
	}
}

// TestSpoolSplitsAGroupOverItsBytes (#3129): a group past the flush threshold
// ships as several batches, each within the threshold, carrying every sample
// between them; on the old path it rode alone, over the bus's payload.
func TestSpoolSplitsAGroupOverItsBytes(t *testing.T) {
	t.Parallel()
	pub := &stubPublisher{}
	s, _ := timedSpool(pub)
	s.flushBytes = 24 << 10
	g := bigGroup(500)
	want := map[delivery.Kind]int{}
	delivery.GroupItems(want, g)
	if err := s.add(g); err != nil {
		t.Fatalf("add: %v", err)
	}
	if err := s.drain(t.Context()); err != nil {
		t.Fatal(err)
	}
	pub.mu.Lock()
	shipped := append([]publishAttempt(nil), pub.shipped...)
	pub.mu.Unlock()
	if len(shipped) < 2 {
		t.Fatalf("shipped %d batches, want the group split", len(shipped))
	}
	got := map[delivery.Kind]int{}
	for i, a := range shipped {
		if len(a.data) > s.flushBytes+256 {
			t.Fatalf("batch %d is %d bytes, over the %d threshold and its header", i, len(a.data), s.flushBytes)
		}
		var b ogv1.TelemetryBatch
		if err := proto.Unmarshal(a.data, &b); err != nil {
			t.Fatal(err)
		}
		for _, p := range b.GetGroups() {
			delivery.GroupItems(got, p)
		}
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("shipped %v items, want every one of %v", got, want)
	}
	var all delivery.Counts
	all.Delivered(want)
	if f := s.takeFigures(); fmt.Sprint(f.flow) != fmt.Sprint(all) {
		t.Fatalf("flow %+v, want every item delivered", f.flow)
	}
}

// TestFlushBytesForTheBusPayload (#3129): the threshold is the default on
// the default bus, half the payload on a bus configured smaller, so a batch
// at it stays under what the bus takes.
func TestFlushBytesForTheBusPayload(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		payload int64
		want    int
	}{
		{0, defaultFlushBytes},
		{1 << 20, defaultFlushBytes},
		{8 << 20, defaultFlushBytes},
		{256 << 10, 128 << 10},
	} {
		if got := flushBytesFor(c.payload); got != c.want {
			t.Errorf("flushBytesFor(%d) = %d, want %d", c.payload, got, c.want)
		}
	}
}

// TestSplitGroupBoundsAReadLargerThanHalfTheBudget: a table read that leaves
// under half the budget for samples does not ride once per sample; each part
// still carries half the budget of samples, so the parts are few and each is
// within the budget plus the read.
func TestSplitGroupBoundsAReadLargerThanHalfTheBudget(t *testing.T) {
	t.Parallel()
	const budget = 24 << 10
	g := bigGroup(2000)
	read := proto.Size(g.GetTableRead())
	if read <= budget/2 {
		t.Fatalf("the read is %d bytes: the fixture wants it over half the %d budget", read, budget)
	}
	whole := groupFieldSize(&ogv1.TaskGroup{Metrics: g.Metrics, Properties: g.Properties, Events: g.Events, TaskLogs: g.TaskLogs})
	parts := splitGroup(g, budget)
	if most := 2*whole/budget + 1; len(parts) > most {
		t.Fatalf("%d parts, want at most %d: the read rode with too few samples", len(parts), most)
	}
	for i, p := range parts {
		if n := groupFieldSize(p); n > budget/2+read+64 {
			t.Fatalf("part %d is %d bytes, over half the budget plus the read", i, n)
		}
	}
}
