package labfootprint

import (
	"slices"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/lab"
)

func TestAMeasuredLabTakesNoOwnersPassword(t *testing.T) {
	got := labEnviron([]string{"PATH=/bin", lab.OwnerPasswordEnv + "=quiet-harbor-lantern-42", "HOME=/root"})
	if want := []string{"PATH=/bin", "HOME=/root", lab.TimeZoneEnv + "=UTC"}; !slices.Equal(got, want) {
		t.Fatalf("a measured lab's environment is %v, want %v", got, want)
	}
}

// A measured lab keeps UTC whatever this computer or shell keeps (#4301): the
// baselines were measured with its office hours on that clock.
func TestAMeasuredLabKeepsUTC(t *testing.T) {
	got := labEnviron([]string{lab.TimeZoneEnv + "=America/Denver"})
	if want := []string{lab.TimeZoneEnv + "=UTC"}; !slices.Equal(got, want) {
		t.Fatalf("a measured lab's environment is %v, want %v", got, want)
	}
}
