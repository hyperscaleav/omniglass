package storage_test

import (
	"bytes"
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// The collection tier's references survive a rename for the same reason the fleet
// tier's do: every arc stores the owner's primary key, so a rename touches nothing.
//
// This is the tier where getting it wrong is least visible. An orphaned interface
// does not raise an error, it stops being collected: the outpost's worklist quietly
// comes back one task shorter, and the component's reachability panel goes blank
// rather than red. That silence is why the assertions below read the resolved
// worklist and the component's interface list, not just the row count.
func TestCollectionReferencesSurviveARename(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn,
		storage.WithSecretProvider(secret.NewStaticProvider(bytes.Repeat([]byte{0x7}, 32))))
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	t.Cleanup(gw.Close)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	all := scope.Set{All: true}

	if _, err := gw.CreateLocation(ctx, "", storage.LocationSpec{
		Name: "site", LocationType: "campus"}, all, all); err != nil {
		t.Fatalf("campus: %v", err)
	}
	if _, err := gw.CreateLocation(ctx, "", storage.LocationSpec{
		Name: "old-room", LocationType: "room", ParentName: strptr("site")}, all, all); err != nil {
		t.Fatalf("room: %v", err)
	}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{
		Name: "old-codec", LocationName: strptr("old-room")}, all, all, all, all, all); err != nil {
		t.Fatalf("component: %v", err)
	}
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{
		Name: "edge", LocationName: strptr("old-room")}, all, all); err != nil {
		t.Fatalf("outpost: %v", err)
	}
	// One interface carrying both arcs at once: owned by the component, placed on
	// the outpost. Creating it derives the reachability task, so the worklist below is
	// the real resolved thing rather than a hand-built row.
	iface, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{
		Transport: "icmp", Component: strptr("old-codec"), Outpost: strptr("edge"), Choice: storage.AnyOutpost,
		Params: []byte(`{"target":"10.0.0.1"}`)}, all)
	if err != nil {
		t.Fatalf("interface: %v", err)
	}
	if err := insertMetrics(ctx, gw, []storage.MetricSampleWrite{{
		OwnerKind: "component", OwnerID: "old-codec", Key: "tcp-connect-time", Instance: iface.Name, Value: 1, Source: "test"}}); err != nil {
		t.Fatalf("sample: %v", err)
	}

	// The renames an operator can actually perform. An outpost's name is immutable (it
	// is the enrollment identity), so the outpost arc is exercised below instead.
	if _, err := gw.RenameComponent(ctx, "", "old-codec", "new-codec", all, all, false); err != nil {
		t.Fatalf("rename component: %v", err)
	}
	if _, err := gw.RenameLocation(ctx, "", "old-room", "new-room", all, all, false); err != nil {
		t.Fatalf("rename location: %v", err)
	}

	got, err := gw.GetEndpoint(ctx, iface.ID, all)
	if err != nil {
		t.Fatalf("get interface after rename: %v", err)
	}
	if got.Component == nil || *got.Component != "new-codec" {
		t.Errorf("interface component = %v, want new-codec (the arc should follow the rename)", deref(got.Component))
	}
	if got.ComponentID == nil || *got.ComponentID != *iface.ComponentID {
		t.Errorf("interface component id = %v, want unchanged %v", got.ComponentID, iface.ComponentID)
	}
	if got.Outpost == nil || *got.Outpost != "edge" {
		t.Errorf("interface outpost = %v, want edge", deref(got.Outpost))
	}

	// The reachability read addresses the component by its new name; before the
	// conversion this returned nothing, because the arc still held the old one.
	ifaces, err := gw.ListComponentEndpoints(ctx, "new-codec")
	if err != nil {
		t.Fatalf("list component interfaces: %v", err)
	}
	if len(ifaces) != 1 {
		t.Fatalf("interfaces on the renamed component = %d, want 1", len(ifaces))
	}
	if ifaces[0].OutpostName != "edge" {
		t.Errorf("projected outpost = %q, want edge", ifaces[0].OutpostName)
	}

	// The outpost's placement follows its location's rename.
	n, err := gw.GetOutpost(ctx, "edge", all)
	if err != nil {
		t.Fatalf("get outpost: %v", err)
	}
	if n.LocationName == nil || *n.LocationName != "new-room" {
		t.Errorf("outpost location = %v, want new-room", deref(n.LocationName))
	}

	// The sample still resolves under the component's new name.
	dp, err := gw.LatestMetric(ctx, "new-codec", "tcp-connect-time")
	if err != nil {
		t.Fatalf("latest metric: %v", err)
	}
	if dp == nil {
		t.Fatal("no sample under the new name: the owner arc did not follow the rename")
	}

	// The outpost arc, at the level it is actually guaranteed. An outpost's name is not
	// patchable, so this renames it underneath the gateway: the point is that the
	// interface placement is keyed by user_id and therefore has nothing to
	// rewrite. The worklist resolving under the new name is the observable proof.
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, `update outpost set name = 'edge-2' where name = 'edge'`); err != nil {
		t.Fatalf("rename outpost: %v", err)
	}
	wl, err := gw.OutpostWorklist(ctx, "edge-2")
	if err != nil {
		t.Fatalf("worklist: %v", err)
	}
	if len(wl.Tasks) != 1 {
		t.Fatalf("tasks for the renamed outpost = %d, want 1 (its interface lost its placement)", len(wl.Tasks))
	}
	if wl.Tasks[0].EndpointName != iface.Name {
		t.Errorf("worklist interface = %q, want %q", wl.Tasks[0].EndpointName, iface.Name)
	}
}

// deref renders an optional reference for a failure message: the pointer itself
// says nothing about which name came back.
func deref(s *string) string {
	if s == nil {
		return "<nil>"
	}
	return *s
}
