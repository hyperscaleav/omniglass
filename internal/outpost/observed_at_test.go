//go:build linux

package outpost_test

import "github.com/hyperscaleav/omniglass/internal/collection/probekeys"

// observedAt is the instance an endpoint's reading of key lands at
// (ADR-2877): a probe key's instance is its endpoint, and a driver's plain
// value is the component's own, at the empty instance, the endpoint its
// source (#2885). The stacks here hold one endpoint per component, so the
// empty instance's newest reading is that endpoint's.
func observedAt(key, endpoint string) string {
	if probekeys.IsOutpostOnly(key) {
		return endpoint
	}
	return ""
}
