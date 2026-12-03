package outpost

import (
	"errors"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/collection"
)

// A poll's run reaches the stream marked a complete read only when it met no
// fault (#3091): the server stamps the task's last complete read from the
// mark, so a run that faulted, whatever it did read, never advances it, and
// a group published any other way (a session's samples) carries no mark.
func TestAPollRunIsMarkedCompleteOnlyWithoutAFault(t *testing.T) {
	t.Parallel()
	dps := []collection.Sample{{Name: "power-state", Text: "on", IsText: true}}
	pub := &capturePublisher{}
	s := newTelemetrySpool("og.v1.outpost.telemetry", "edge", pub.publish)
	if err := publishRun(s, "whole", dps, nil); err != nil {
		t.Fatal(err)
	}
	if err := publishRun(s, "partial", dps, []error{errors.New("outpost: the second request timed out")}); err != nil {
		t.Fatal(err)
	}
	if err := publishBatch(s, "edge", "session", dps); err != nil {
		t.Fatal(err)
	}
	s.flush()
	waitIdle(t, s)

	if len(pub.sent) != 1 {
		t.Fatalf("%d batches shipped, want 1", len(pub.sent))
	}
	got := map[string]bool{}
	for _, g := range pub.sent[0].GetGroups() {
		got[g.GetTaskId()] = g.GetReadComplete()
	}
	want := map[string]bool{"whole": true, "partial": false, "session": false}
	for task, complete := range want {
		if c, ok := got[task]; !ok || c != complete {
			t.Errorf("group %s read_complete = %v (present %v), want %v", task, c, ok, complete)
		}
	}
}
