package labfootprint

import (
	"slices"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/lab"
)

func TestAMeasuredLabTakesNoOwnersPassword(t *testing.T) {
	got := labEnviron([]string{"PATH=/bin", lab.OwnerPasswordEnv + "=quiet-harbor-lantern-42", "HOME=/root"})
	if want := []string{"PATH=/bin", "HOME=/root"}; !slices.Equal(got, want) {
		t.Fatalf("a measured lab's environment is %v, want %v", got, want)
	}
}
