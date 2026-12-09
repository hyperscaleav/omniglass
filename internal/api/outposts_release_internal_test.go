package api

import (
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The body of an outpost that needs an update says which release to update it to, and where
// to get it when that is a tagged release (#3403).
func TestOutpostBodyNamesTheReleaseToUpgradeTo(t *testing.T) {
	t.Parallel()
	now := time.Now()
	old := "v0.1.0"
	n := &storage.Outpost{Name: "edge-old", LastHeartbeatAt: &now, ReleaseVersion: &old}

	b := toOutpostBody(n, "v0.2.0")
	if b.ReleaseRefusal == "" || b.ServerRelease != "v0.2.0" {
		t.Fatalf("refusal %q, server release %q; want a refusal naming v0.2.0", b.ReleaseRefusal, b.ServerRelease)
	}
	if b.ServerReleaseURL != "https://github.com/hyperscaleav/omniglass/releases/tag/v0.2.0" {
		t.Errorf("server release url %q", b.ServerReleaseURL)
	}

	// A development server has no release page.
	if b := toOutpostBody(n, "5e65a1ca8"); b.ServerRelease != "5e65a1ca8" || b.ServerReleaseURL != "" {
		t.Errorf("dev server: release %q, url %q", b.ServerRelease, b.ServerReleaseURL)
	}

	// An outpost on the server's release is told nothing to update to.
	same := "v0.2.0"
	n.ReleaseVersion = &same
	if b := toOutpostBody(n, "v0.2.0"); b.ReleaseRefusal != "" || b.ServerRelease != "" || b.ServerReleaseURL != "" {
		t.Errorf("same release: %+v", b)
	}

	// A patch behind still works: no refusal, but a mismatch naming the server's version.
	patch := "v0.2.0"
	n.ReleaseVersion = &patch
	b = toOutpostBody(n, "v0.2.1")
	if b.ReleaseRefusal != "" || !b.ReleaseMismatch || b.ServerRelease != "v0.2.1" {
		t.Errorf("patch behind: refusal %q, mismatch %v, server release %q", b.ReleaseRefusal, b.ReleaseMismatch, b.ServerRelease)
	}
	if b := toOutpostBody(n, "v0.3.0"); b.ReleaseMismatch {
		t.Errorf("a minor difference is a refusal, not a mismatch")
	}
}
