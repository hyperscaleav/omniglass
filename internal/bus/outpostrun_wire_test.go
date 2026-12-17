package bus

import (
	"testing"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A task carries its component on the wire only beside its connection upstreams
// (#1652): the outpost reads an upstream's component off the edge that names it,
// so the thousands of tasks reached through nothing pay no bytes for it.
func TestOnlyATaskReachedThroughAnUpstreamCarriesItsComponent(t *testing.T) {
	t.Parallel()
	alone := taskSpecOf(storage.WorklistTask{EndpointID: "gw-1", ComponentID: "comp-gw"})
	if alone.ComponentID != "" || alone.ConnectionUpstreams != nil {
		t.Fatalf("a task reached through nothing carried %q and %+v", alone.ComponentID, alone.ConnectionUpstreams)
	}
	behind := taskSpecOf(storage.WorklistTask{EndpointID: "dev-1", ComponentID: "comp-dev",
		ConnectionUpstreams: []storage.ConnectionUpstream{{ComponentID: "comp-gw", ComponentName: "gateway", EndpointIDs: []string{"gw-1"}}}})
	if behind.ComponentID != "comp-dev" || len(behind.ConnectionUpstreams) != 1 || behind.ConnectionUpstreams[0].ComponentID != "comp-gw" ||
		behind.ConnectionUpstreams[0].ComponentName != "gateway" || len(behind.ConnectionUpstreams[0].EndpointIDs) != 1 {
		t.Fatalf("a dependent task = %q, %+v; want comp-dev reached through comp-gw", behind.ComponentID, behind.ConnectionUpstreams)
	}
}
