package component

import (
	"testing"

	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/spec/spectest"
)

// Each shipped profile is held to what the engine and the console rely on of
// every family (spectest.Conform), as each Go family's own test does.
func TestEveryProfileConforms(t *testing.T) {
	all := profiled()
	if len(all) == 0 {
		t.Fatal("no profile ships; the check checked nothing")
	}
	for _, s := range all {
		t.Run(s.Name, func(t *testing.T) { spectest.Conform(t, s) })
	}
}

// profileOf is one shipped profile.
func profileOf(t *testing.T, name string) spec.Spec {
	t.Helper()
	for _, s := range profiled() {
		if s.Name == name {
			return s
		}
	}
	t.Fatalf("no profile %s ships", name)
	return spec.Spec{}
}
