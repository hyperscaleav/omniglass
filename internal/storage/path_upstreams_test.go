package storage_test

import (
	"context"
	"slices"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// TestOutpostWorklistCarriesConnectionUpstreams pins #1652's worklist end: an in-band
// endpoint of a component reached through another carries the upstream, by
// id and name, with the upstream's in-band endpoints on the same outpost. An
// out-of-band endpoint carries none, an upstream with no in-band endpoint on
// the outpost is left out, power and host edges are not connection upstreams, and
// deleting the edge drops it.
func TestOutpostWorklistCarriesConnectionUpstreams(t *testing.T) {
	t.Parallel()
	f := newDepFixture(t)
	ctx := context.Background()
	all := scope.Set{All: true}
	for _, c := range []string{"gw-p", "dev-p", "far-p", "pdu-p", "host-p"} {
		f.component(t, c)
	}
	if _, err := f.gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "edge-far"}, all, all); err != nil {
		t.Fatalf("create far outpost: %v", err)
	}
	gwIn := f.endpoint(t, "gw-p", "icmp", false)
	f.endpoint(t, "gw-p", "http", true)
	devIn := f.endpoint(t, "dev-p", "icmp", false)
	devOOB := f.endpoint(t, "dev-p", "http", true)
	far, comp := "edge-far", "far-p"
	if _, err := f.gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Transport: "icmp", Component: &comp, Outpost: &far, Params: []byte(`{"target":"127.0.0.1"}`)}, all); err != nil {
		t.Fatalf("place far endpoint: %v", err)
	}
	f.endpoint(t, "pdu-p", "icmp", false)
	f.endpoint(t, "host-p", "icmp", false)
	f.depend(t, "dev-p", "gw-p", "connection", "")
	f.depend(t, "dev-p", "far-p", "connection", "")
	f.depend(t, "dev-p", "pdu-p", "power", "3")
	f.depend(t, "dev-p", "host-p", "host", "")

	byEndpoint := func() map[string]storage.WorklistTask {
		t.Helper()
		wl, err := f.gw.OutpostWorklist(ctx, f.outpost)
		if err != nil {
			t.Fatalf("worklist: %v", err)
		}
		out := map[string]storage.WorklistTask{}
		for _, task := range wl.Tasks {
			out[task.EndpointID] = task
		}
		return out
	}
	tasks := byEndpoint()
	gwTask, devTask, oobTask := tasks[gwIn], tasks[devIn], tasks[devOOB]
	if gwTask.ComponentID == "" || devTask.ComponentID == "" || devTask.ComponentID == gwTask.ComponentID {
		t.Fatalf("component ids gw %q dev %q; want each its own", gwTask.ComponentID, devTask.ComponentID)
	}
	want := []storage.ConnectionUpstream{{ComponentID: gwTask.ComponentID, ComponentName: "gw-p", EndpointIDs: []string{gwIn}}}
	if !slices.EqualFunc(devTask.ConnectionUpstreams, want, sameConnectionUpstream) {
		t.Fatalf("dev connection upstreams = %+v; want only the gateway's in-band endpoint on this outpost %+v", devTask.ConnectionUpstreams, want)
	}
	if len(oobTask.ConnectionUpstreams) != 0 {
		t.Fatalf("out-of-band endpoint carries %+v; want none", oobTask.ConnectionUpstreams)
	}
	if len(gwTask.ConnectionUpstreams) != 0 {
		t.Fatalf("the upstream carries %+v; want none", gwTask.ConnectionUpstreams)
	}

	unrelate(t, f.gw, "connection", "dev-p", "gw-p")
	if got := byEndpoint()[devIn].ConnectionUpstreams; len(got) != 0 {
		t.Fatalf("dev connection upstreams after the edge was deleted = %+v; want none", got)
	}
}

func sameConnectionUpstream(a, b storage.ConnectionUpstream) bool {
	return a.ComponentID == b.ComponentID && a.ComponentName == b.ComponentName && slices.Equal(a.EndpointIDs, b.EndpointIDs)
}
