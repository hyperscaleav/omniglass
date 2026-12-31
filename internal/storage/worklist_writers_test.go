package storage_test

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/jackc/pgx/v5"
)

// Every write that changes what OutpostWorklist serves, beyond the endpoint
// writes, announces the outposts it touched (#1997): a secret an endpoint's
// inputs resolve, a network link, the platform report window, and a move or a
// rename that changes which secret or which upstream name a task carries.
// Skipped under -short.

// writersFixture is a small placed fleet: two campuses, a building and a room
// under each of the first campus's two buildings, and four components. amp-a
// sits in r1, amp-b in r2, amp-c is unplaced, and amp-a-card is amp-a's child.
// Each component has one snmp endpoint on its own outpost, and every endpoint's
// community input names a platform secret: shared-comm for amp-a, amp-b and
// the card, other-comm for amp-c.
type writersFixture struct {
	ctx     context.Context
	dsn     string
	gw      *storage.PG
	changes <-chan string
}

func newWritersFixture(t *testing.T) *writersFixture {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn, storage.WithSecretProvider(secret.NewStaticProvider(bytes.Repeat([]byte{0x7}, 32))))
	if err != nil {
		t.Fatal(err)
	}
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	all := scope.Set{All: true}
	for _, l := range []storage.LocationSpec{
		{Name: "hq", LocationType: "campus"},
		{Name: "hq2", LocationType: "campus"},
		{Name: "hq-b1", LocationType: "building", ParentName: strptr("hq")},
		{Name: "hq-b2", LocationType: "building", ParentName: strptr("hq")},
		{Name: "r1", LocationType: "room", ParentName: strptr("hq-b1")},
		{Name: "r2", LocationType: "room", ParentName: strptr("hq-b2")},
	} {
		if _, err := gw.CreateLocation(ctx, "", l, all, all); err != nil {
			t.Fatalf("create location %s: %v", l.Name, err)
		}
	}
	for _, c := range []storage.ComponentSpec{
		{Name: "amp-a", LocationName: strptr("r1")},
		{Name: "amp-b", LocationName: strptr("r2")},
		{Name: "amp-c"},
		{Name: "amp-a-card", ParentName: strptr("amp-a")},
	} {
		if _, err := gw.CreateComponent(ctx, "", c, all, all, all, all, all); err != nil {
			t.Fatalf("create component %s: %v", c.Name, err)
		}
	}
	for _, s := range []string{"shared-comm", "other-comm"} {
		if _, err := gw.CreateSecret(ctx, "", storage.SecretSpec{
			Name: s, SecretType: "snmp-community", OwnerKind: "platform",
			Fields: map[string]string{"community": "public"},
		}, all, scope.Set{All: true}); err != nil {
			t.Fatalf("create secret %s: %v", s, err)
		}
	}
	if _, err := gw.CreateDriver(ctx, "", storage.Driver{Name: "snmp-scalar", Label: "SNMP Scalar", Version: "1.0.0", Spec: []byte(snmpSpec)}); err != nil {
		t.Fatal(err)
	}
	drv := "snmp-scalar"
	for i, e := range []struct{ comp, outpost, secret string }{
		{"amp-a", "edge-a", "shared-comm"},
		{"amp-b", "edge-b", "shared-comm"},
		{"amp-c", "edge-c", "other-comm"},
		{"amp-a-card", "edge-d", "shared-comm"},
	} {
		if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: e.outpost}, all, all); err != nil {
			t.Fatal(err)
		}
		comp, outpost := e.comp, e.outpost
		if _, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{
			Driver: &drv, Component: &comp, Outpost: &outpost, Choice: storage.AnyOutpost,
			Inputs:     map[string]string{"host": "10.20.4." + string(rune('1'+i)), "community": e.secret},
			SecretRead: all, SecretBind: all, SecretAdmin: scope.Set{All: true},
		}, all); err != nil {
			t.Fatalf("attach %s: %v", e.comp, err)
		}
	}
	changes, err := gw.WorklistChanges(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		for range changes {
		}
		gw.Close()
	})
	return &writersFixture{ctx: ctx, dsn: dsn, gw: gw, changes: changes}
}

// quiet fails on any announcement within the settle window: a write that
// changed no outpost's worklist, or one that was refused, announces nothing.
func (f *writersFixture) quiet(t *testing.T, what string) {
	t.Helper()
	select {
	case n := <-f.changes:
		t.Fatalf("%s: announced %q, want nothing", what, n)
	case <-time.After(150 * time.Millisecond):
	}
}

func TestWorklistWritersSecrets(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newWritersFixture(t)
	ctx, gw, all := f.ctx, f.gw, scope.Set{All: true}
	fields := map[string]string{"community": "private"}

	// A platform secret reaches every endpoint that holds it.
	if _, err := gw.UpdateSecret(ctx, "", "shared-comm", storage.SecretPatch{Fields: fields}, all, all, scope.Set{All: true}, true); err != nil {
		t.Fatal(err)
	}
	expectChanges(t, f.changes, "a platform secret rotation", "edge-a", "edge-b", "edge-d")

	// Only the endpoints holding the rotated secret hear it.
	if _, err := gw.UpdateSecret(ctx, "", "other-comm", storage.SecretPatch{Fields: fields}, all, all, scope.Set{All: true}, true); err != nil {
		t.Fatal(err)
	}
	expectChanges(t, f.changes, "another platform secret", "edge-c")

	// Another secret of the name, nearer to an endpoint, changes nothing for it:
	// it keeps the one it holds (#820).
	near := func(kind, owner string) *storage.Secret {
		t.Helper()
		s, err := gw.CreateSecret(ctx, "", storage.SecretSpec{
			Name: "shared-comm", SecretType: "snmp-community", OwnerKind: kind, OwnerName: &owner,
			Fields: map[string]string{"community": "near"},
		}, all, scope.Set{All: true})
		if err != nil {
			t.Fatal(err)
		}
		f.quiet(t, "a "+kind+" secret create")
		return s
	}
	loc, comp := near("location", "hq-b1"), near("component", "amp-b")
	if _, err := gw.UpdateSecret(ctx, "", comp.ID, storage.SecretPatch{Fields: fields}, all, all, scope.Set{All: true}, true); err != nil {
		t.Fatal(err)
	}
	f.quiet(t, "a rotation of a secret no endpoint holds")

	// An endpoint moved to one of them hears its rotation and its delete.
	use := storage.EndpointPatch{SecretRead: all, SecretBind: all, SecretAdmin: scope.Set{All: true}}
	for _, m := range []struct{ endpoint, outpost, secret string }{{"amp-a/snmp", "edge-a", loc.ID}, {"amp-b/snmp", "edge-b", comp.ID}} {
		use.Inputs = map[string]string{"community": m.secret}
		if _, err := gw.UpdateEndpoint(ctx, "", m.endpoint, use, all, all); err != nil {
			t.Fatal(err)
		}
		expectChanges(t, f.changes, "an endpoint given another secret", m.outpost)
	}
	if _, err := gw.UpdateSecret(ctx, "", comp.ID, storage.SecretPatch{Fields: fields}, all, all, scope.Set{All: true}, true); err != nil {
		t.Fatal(err)
	}
	expectChanges(t, f.changes, "a component secret rotation", "edge-b")
	if err := gw.DeleteSecret(ctx, "", loc.ID, all, all, scope.Set{All: true}, true); err != nil {
		t.Fatal(err)
	}
	expectChanges(t, f.changes, "a location secret delete", "edge-a")

	// A secret no endpoint holds changes no worklist.
	unused, err := gw.CreateSecret(ctx, "", storage.SecretSpec{
		Name: "spare-comm", SecretType: "snmp-community", OwnerKind: "platform",
		Fields: map[string]string{"community": "spare"},
	}, all, scope.Set{All: true})
	if err != nil {
		t.Fatal(err)
	}
	f.quiet(t, "an unused secret create")
	if err := gw.DeleteSecret(ctx, "", unused.ID, all, all, scope.Set{All: true}, true); err != nil {
		t.Fatal(err)
	}
	f.quiet(t, "an unused secret delete")

	// A refused write announces nothing.
	if _, err := gw.CreateSecret(ctx, "", storage.SecretSpec{
		Name: "shared-comm", SecretType: "snmp-community", OwnerKind: "platform",
		Fields: map[string]string{"community": "dup"},
	}, all, scope.Set{All: true}); err == nil {
		t.Fatal("a duplicate platform secret was accepted")
	}
	f.quiet(t, "a refused secret create")
	if _, err := gw.UpdateSecret(ctx, "", "shared-comm", storage.SecretPatch{Fields: map[string]string{"nope": "x"}}, all, all, scope.Set{All: true}, true); err == nil {
		t.Fatal("an undeclared secret field was accepted")
	}
	f.quiet(t, "a refused secret update")
}

func TestWorklistWritersPathEdges(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newWritersFixture(t)
	ctx, gw, all := f.ctx, f.gw, scope.Set{All: true}

	// A task carries a path upstream only when the upstream also has an
	// in-band endpoint on the task's outpost, so amp-b gains one on edge-a.
	comp, outpost := "amp-b", "edge-a"
	if _, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{
		Transport: "tcp", Component: &comp, Outpost: &outpost, Choice: storage.AnyOutpost, Params: []byte(`{"target":"10.20.4.9:23"}`),
	}, all); err != nil {
		t.Fatal(err)
	}
	expectChanges(t, f.changes, "a second amp-b endpoint", "edge-a")

	// A network link rides the dependent's tasks on the outposts the upstream shares.
	if _, err := storagetest.Connect(ctx, gw, "", "amp-a", storagetest.Link{Upstream: "amp-b", Kind: connection.KindNetworkLink}, all); err != nil {
		t.Fatal(err)
	}
	expectChanges(t, f.changes, "a network link add", "edge-a")

	// amp-c's outpost holds no amp-b endpoint, so its worklist is unchanged.
	if _, err := storagetest.Connect(ctx, gw, "", "amp-c", storagetest.Link{Upstream: "amp-b", Kind: connection.KindNetworkLink}, all); err != nil {
		t.Fatal(err)
	}
	f.quiet(t, "a network link with no shared outpost")

	// The upstream's name rides the dependent's worklist too.
	if _, err := gw.RenameComponent(ctx, "", "amp-b", "amp-b2", all, all, false); err != nil {
		t.Fatal(err)
	}
	expectChanges(t, f.changes, "a path upstream rename", "edge-a")

	if err := storagetest.Disconnect(ctx, gw, "", "amp-a", connection.KindNetworkLink, "amp-b2", all); err != nil {
		t.Fatal(err)
	}
	expectChanges(t, f.changes, "a network link delete", "edge-a")

	// A host edge, and a rename with no path dependents, change no worklist.
	if _, err := storagetest.Connect(ctx, gw, "", "amp-a", storagetest.Link{Upstream: "amp-c", Kind: storage.DependencyHost}, all); err != nil {
		t.Fatal(err)
	}
	f.quiet(t, "a host edge add")
	if _, err := gw.RenameComponent(ctx, "", "amp-c", "amp-c2", all, all, false); err != nil {
		t.Fatal(err)
	}
	f.quiet(t, "a rename with no path dependents")

	// A refused edge announces nothing.
	if _, err := storagetest.Connect(ctx, gw, "", "amp-a", storagetest.Link{Upstream: "amp-a", Kind: connection.KindNetworkLink}, all); err == nil {
		t.Fatal("a self edge was accepted")
	}
	f.quiet(t, "a refused network link")
}

func TestWorklistWritersReportWindow(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newWritersFixture(t)
	ctx, gw := f.ctx, f.gw
	// A report-window change reaches every outpost, the server's own collection included (#3513).
	every := []string{"edge-a", "edge-b", "edge-c", "edge-d", storage.ServerToken}

	if _, err := gw.UpsertSettingBinding(ctx, "", "platform", "collection", map[string]any{"report_seconds": 30}, nil); err != nil {
		t.Fatal(err)
	}
	expectChanges(t, f.changes, "a report window upsert", every...)

	if _, err := gw.MergePatchSettingBinding(ctx, "", "platform", "collection", map[string]any{"report_seconds": 45}); err != nil {
		t.Fatal(err)
	}
	expectChanges(t, f.changes, "a report window merge-patch", every...)

	// The same value again, or another namespace, moves no worklist.
	if _, err := gw.MergePatchSettingBinding(ctx, "", "platform", "collection", map[string]any{"report_seconds": 45}); err != nil {
		t.Fatal(err)
	}
	f.quiet(t, "an unchanged report window")
	if _, err := gw.MergePatchSettingBinding(ctx, "", "platform", "branding", map[string]any{"product_name": "Glass"}); err != nil {
		t.Fatal(err)
	}
	f.quiet(t, "another namespace")

	if err := gw.DeleteSettingBinding(ctx, "", "platform", "collection"); err != nil {
		t.Fatal(err)
	}
	expectChanges(t, f.changes, "a report window restore", every...)

	if err := gw.DeleteAllSettingBindings(ctx, "", "platform"); err != nil {
		t.Fatal(err)
	}
	f.quiet(t, "a reset with the window at its default")
	if _, err := gw.UpsertSettingBinding(ctx, "", "platform", "collection", map[string]any{"report_seconds": 20}, nil); err != nil {
		t.Fatal(err)
	}
	expectChanges(t, f.changes, "a report window upsert", every...)
	if err := gw.DeleteAllSettingBindings(ctx, "", "platform"); err != nil {
		t.Fatal(err)
	}
	expectChanges(t, f.changes, "a factory reset", every...)

	// Settings that no longer resolve still take the write that repairs them,
	// and the repair moves every worklist back onto a window.
	if _, err := gw.UpsertSettingBinding(ctx, "", "platform", "collection", map[string]any{"report_seconds": 30}, nil); err != nil {
		t.Fatal(err)
	}
	expectChanges(t, f.changes, "a report window upsert", every...)
	conn, err := pgx.Connect(ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, `update setting_binding set doc = '{"report_seconds": "soon"}' where namespace = 'collection'`); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.MergePatchSettingBinding(ctx, "", "platform", "branding", map[string]any{"product_name": "Glass"}); err != nil {
		t.Fatalf("a write beside settings that do not resolve: %v", err)
	}
	f.quiet(t, "another namespace beside settings that do not resolve")
	if err := gw.DeleteSettingBinding(ctx, "", "platform", "collection"); err != nil {
		t.Fatalf("the restore that repairs the settings: %v", err)
	}
	expectChanges(t, f.changes, "the restore that repairs the settings", every...)
}

func TestWorklistWritersMoves(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newWritersFixture(t)
	ctx, gw, all := f.ctx, f.gw, scope.Set{All: true}

	// A move changes which location secrets cascade onto what moved, so the
	// outposts of everything in the moved subtree hear it.
	if _, err := gw.MoveLocation(ctx, "", "hq-b1", storage.LocationMove{ParentName: strptr("hq2")}, all, all); err != nil {
		t.Fatal(err)
	}
	expectChanges(t, f.changes, "a location move", "edge-a")

	if _, err := gw.MoveComponent(ctx, "", "amp-b", storage.ComponentMove{LocationName: strptr("r1")}, all, all, all); err != nil {
		t.Fatal(err)
	}
	expectChanges(t, f.changes, "a component move", "edge-b")

	if _, err := gw.MoveComponent(ctx, "", "amp-a", storage.ComponentMove{LocationName: strptr("r2")}, all, all, all); err != nil {
		t.Fatal(err)
	}
	expectChanges(t, f.changes, "a component move with a child", "edge-a")

	// A child resolves its location secrets from its own placement, never its
	// parent's, but its component secrets along its parents: a reparent moves
	// the whole subtree's chain.
	if _, err := gw.MoveComponent(ctx, "", "amp-a", storage.ComponentMove{ParentName: strptr("amp-c")}, all, all, all); err != nil {
		t.Fatal(err)
	}
	expectChanges(t, f.changes, "a reparent with a child", "edge-a", "edge-d")

	// A refused move announces nothing.
	if _, err := gw.MoveComponent(ctx, "", "amp-a", storage.ComponentMove{LocationName: strptr("nowhere")}, all, all, all); err == nil {
		t.Fatal("a move to an unknown location was accepted")
	}
	f.quiet(t, "a refused component move")
}

// A driver's session block and ladder ride every task it derives, read off the
// live spec, but no task id hashes them: an edit to either alone changes the
// worklist of every outpost running the driver without re-deriving a task.
func TestWorklistWritersDriverSpec(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newWritersFixture(t)
	ctx, gw := f.ctx, f.gw
	laddered := []byte(strings.Replace(snmpSpec, `"transport": "snmp",`, `"transport": "snmp", "ladder": {"ping": {"enabled": false}},`, 1))

	if _, err := gw.UpdateDriver(ctx, "", "snmp-scalar", storage.DriverPatch{Spec: laddered}); err != nil {
		t.Fatal(err)
	}
	expectChanges(t, f.changes, "a ladder-only driver edit", "edge-a", "edge-b", "edge-c", "edge-d")

	label := "SNMP Scalar, relabelled"
	if _, err := gw.UpdateDriver(ctx, "", "snmp-scalar", storage.DriverPatch{Label: &label}); err != nil {
		t.Fatal(err)
	}
	f.quiet(t, "a label-only driver edit")

	if _, err := gw.UpdateDriver(ctx, "", "snmp-scalar", storage.DriverPatch{Spec: laddered}); err != nil {
		t.Fatal(err)
	}
	f.quiet(t, "a driver edit that rewrites the same spec")

	// The boot seed's upsert path hears the same edit.
	if err := gw.UpsertDriver(ctx, storage.Driver{Name: "snmp-scalar", Label: label, Version: "1.0.0", Spec: []byte(snmpSpec)}); err != nil {
		t.Fatal(err)
	}
	expectChanges(t, f.changes, "a ladder-only driver upsert", "edge-a", "edge-b", "edge-c", "edge-d")

	if _, err := gw.UpdateDriver(ctx, "", "snmp-scalar", storage.DriverPatch{Spec: []byte(`{"version": 99}`)}); err == nil {
		t.Fatal("an unknown spec version was accepted")
	}
	f.quiet(t, "a refused driver edit")
}
