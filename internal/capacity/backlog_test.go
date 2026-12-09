package capacity

import "testing"

func TestABacklogThatGrewIsOverItsLimit(t *testing.T) {
	b := Backlog{Queue: QueueEvaluation, Then: 100, Now: 500, Seconds: 300}
	if !b.Growing() || !approx(b.PerSecond(), 400.0/300) {
		t.Errorf("%+v: growing %v at %.2f a second, want growing", b, b.Growing(), b.PerSecond())
	}
	for _, s := range []Backlog{
		{Then: 100, Now: 100, Seconds: 300}, // flat
		{Then: 500, Now: 100, Seconds: 300}, // draining
		{Then: 0, Now: 3, Seconds: 300},     // a few items in flight
		{Then: 100, Now: 500, Seconds: 0},   // one reading only
	} {
		if s.Growing() {
			t.Errorf("%+v reads as growing", s)
		}
	}
}

// A queue whose backlog grew is over 100 percent now, whatever the
// forecast: the view marks it and says so, and it is the bottleneck.
func TestTheViewTakesAGrowingBacklogAsTheTruth(t *testing.T) {
	c := unitCosts()
	v := BuildViewWith(nil, benchVolume(3000), c, planDep(), []Backlog{{Queue: QueueEvaluation, Then: 100, Now: 5000, Seconds: 300}})
	for _, q := range v.Queues {
		if q.Queue == QueueEvaluation && (!q.BacklogGrowing || !q.Bottleneck) {
			t.Fatalf("pipeline %+v, want its growing backlog marked and it the bottleneck", q)
		}
		if q.Queue == QueueIngest && q.BacklogGrowing {
			t.Errorf("ingest marked growing with no backlog reading")
		}
	}
	if v.Bottleneck != QueueEvaluation || v.FallingBehind == nil || v.FallingBehind[0] != QueueEvaluation {
		t.Errorf("view bottleneck %q, falling behind %v; want the pipeline", v.Bottleneck, v.FallingBehind)
	}
}
