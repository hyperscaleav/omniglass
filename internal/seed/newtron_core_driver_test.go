package seed

import (
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/driver"
)

// TestNewtronCoreDriverReadsTheSelectedSourcePerOutput (#3208): the
// newtron-core-nvp routes poll asks the processor "GET ROUTES" and lands
// selected-source once per output, the output's name (out1 to out4) as the
// instance and the display input routed to it as the value. The line is the
// one the simulated processor answers (sim/component/newtroncore).
func TestNewtronCoreDriverReadsTheSelectedSourcePerOutput(t *testing.T) {
	sp := shippedSpec(t, "newtron-core-nvp")
	if err := sp.Validate(loadShippedCatalog(t)); err != nil {
		t.Fatalf("validate: %v", err)
	}
	poll := pollNamed(t, "newtron-core-nvp", "routes")
	if poll.Request.Line != "GET ROUTES" || poll.Row != "output" {
		t.Fatalf("routes poll asks %q for rows of %q, want GET ROUTES and output", poll.Request.Line, poll.Row)
	}
	got, faults := bake(poll.Name, poll.Records, poll.RecordKey, poll.Emits).Interpret(
		driver.Payload{Text: "ROUTES out1=hdmi1 out2=hdmi2 out3=dp1 out4=hdmi1"}, time.Now())
	if len(faults) > 0 {
		t.Fatalf("faulted: %v", faults)
	}
	want := map[string]string{"out1": "hdmi1", "out2": "hdmi2", "out3": "dp1", "out4": "hdmi1"}
	if len(got) != len(want) {
		t.Fatalf("emitted %d samples, want %d: %+v", len(got), len(want), got)
	}
	for _, s := range got {
		if s.Name != "selected-source" || want[s.Instance] != s.Text {
			t.Errorf("sample %s[%s] = %q, want selected-source %q", s.Name, s.Instance, s.Text, want[s.Instance])
		}
		delete(want, s.Instance)
	}
	if len(want) != 0 {
		t.Errorf("outputs never emitted: %v", want)
	}
}
