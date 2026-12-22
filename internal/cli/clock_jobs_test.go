package cli

import (
	"slices"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/egress"
	"github.com/hyperscaleav/omniglass/internal/notifier"
)

// The loops outside the bus that must run once per deployment ride its clock
// (#3268): the heartbeat and the single sign-on re-check are registered as
// clock jobs, not started as goroutines of each server.
func TestTheServerHandsItsSingletonLoopsToTheClock(t *testing.T) {
	jobs := clockJobs(nil, nil, "omniglass-a", "v1", "", notifier.New(nil, egress.Options{}))(nil)
	var names []string
	for _, j := range jobs {
		names = append(names, j.Name)
	}
	slices.Sort(names)
	if want := []string{"abandoned-add-sweep", "heartbeat", "server-collection", "sso-recheck"}; !slices.Equal(names, want) {
		t.Errorf("clock jobs = %v, want %v", names, want)
	}
}
