// Package component is the registry of the simulator's components (#2829). One
// is written in either of two ways, and both give a spec.Spec, so nothing past
// this package knows which it was:
//
//   - a Go family, a package under sim/component/<family> that exports
//     `func Spec() spec.Spec`. The list of them is generated (families_gen.go,
//     by `make gen`: cmd/familygen scans this directory) and never hand-kept;
//   - a simulation profile, one YAML file under internal/labcatalog/profiles
//     that names Go blocks for its behavior (sim/profile, ADR-4178). Every file
//     there is loaded; there is no list.
//
// Catalog is what the simulator and its consumers read: every component, a
// product resolving to the one that claims it.
package component

import (
	"fmt"

	"github.com/hyperscaleav/omniglass/internal/labcatalog/profiles"
	"github.com/hyperscaleav/omniglass/sim/profile"
	"github.com/hyperscaleav/omniglass/sim/spec"
)

// Families is every shipped component: the Go families as generated, then the
// profiles by name.
func Families() []spec.Spec { return append(families(), profiled()...) }

// Sources is where each of Families is written, in the same order: a Go
// family's directory under sim/component, or a profile's file name.
func Sources() []string {
	out := familyDirs()
	for _, s := range profiled() {
		out = append(out, s.Name+".yaml")
	}
	return out
}

// profiled is every shipped profile. The files are compiled in and a test loads
// them, so one that does not load is a build that should not have shipped.
func profiled() []spec.Spec {
	out, err := profile.LoadDir(profiles.Files)
	if err != nil {
		panic(fmt.Sprintf("the simulation profiles this build ships do not load:\n%v", err))
	}
	return out
}

// Catalog is the shipped simulator catalog: every component there is.
func Catalog() (*spec.Catalog, error) { return CatalogWith() }

// CatalogWith is the shipped catalog with extra families beside the shipped
// ones: a test's own family, served the way a shipped one is.
func CatalogWith(extra ...spec.Spec) (*spec.Catalog, error) {
	cat, err := spec.NewCatalog(append(Families(), extra...)...)
	if err != nil {
		return nil, fmt.Errorf("register the simulator families: %w", err)
	}
	return cat, nil
}
