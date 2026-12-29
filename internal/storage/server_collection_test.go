package storage_test

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// serverCollectionRig is a seeded gateway with one component and the three
// kinds of bare tcp endpoint server collection tells apart.
type serverCollectionRig struct {
	gw   *storage.PG
	dsn  string
	conn *pgx.Conn
	// unplaced has no outpost, pinned is pinned to the server, placed is on
	// the outpost edge-a.
	unplaced, pinned, placed *storage.Endpoint
}

func newServerCollectionRig(t *testing.T) *serverCollectionRig {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn, storage.WithSecretProvider(secret.NewStaticProvider(bytes.Repeat([]byte{0x7}, 32))))
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	t.Cleanup(gw.Close)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	all := scope.Set{All: true}
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "edge-a"}, all, all); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })
	r := &serverCollectionRig{gw: gw, dsn: dsn, conn: conn}
	mk := func(comp string, spec storage.EndpointSpec) *storage.Endpoint {
		if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: comp}, all, all, all, all, all); err != nil {
			t.Fatal(err)
		}
		spec.Component = &comp
		spec.Transport = "tcp"
		spec.Params = []byte(`{"target":"203.0.113.9:22"}`)
		ep, err := gw.CreateEndpoint(ctx, "", spec, all)
		if err != nil {
			t.Fatalf("create endpoint on %s: %v", comp, err)
		}
		return ep
	}
	edge := "edge-a"
	r.unplaced = mk("rig-unplaced", storage.EndpointSpec{})
	r.pinned = mk("rig-pinned", storage.EndpointSpec{Server: true})
	r.placed = mk("rig-placed", storage.EndpointSpec{Outpost: &edge, Choice: storage.AnyOutpost})
	return r
}

func workEndpoints(t *testing.T, gw *storage.PG, outpost string) map[string]bool {
	t.Helper()
	wl, err := gw.OutpostWorklist(context.Background(), outpost)
	if err != nil {
		t.Fatalf("worklist %s: %v", outpost, err)
	}
	got := map[string]bool{}
	for _, task := range wl.Tasks {
		got[task.EndpointID] = true
	}
	return got
}

// An endpoint with no outpost and one pinned to the server are on the
// server's worklist; one placed on an outpost is not (#3513).
func TestUnplacedAndPinnedEndpointsAreOnTheServersWorklist(t *testing.T) {
	t.Parallel()
	r := newServerCollectionRig(t)
	got := workEndpoints(t, r.gw, storage.ServerToken)
	if !got[r.unplaced.ID] || !got[r.pinned.ID] || got[r.placed.ID] {
		t.Fatalf("server worklist endpoints = %v, want the unplaced %s and the pinned %s, not the placed %s", got, r.unplaced.ID, r.pinned.ID, r.placed.ID)
	}
	edge := workEndpoints(t, r.gw, "edge-a")
	if !edge[r.placed.ID] || edge[r.unplaced.ID] || edge[r.pinned.ID] {
		t.Fatalf("edge-a worklist endpoints = %v, want only the placed one", edge)
	}
}

// A pin reads as the server, with no outpost name or id; an
// unplaced endpoint reads as neither placed nor pinned.
func TestAPinnedEndpointReadsAsTheServer(t *testing.T) {
	t.Parallel()
	r := newServerCollectionRig(t)
	if !r.pinned.PinnedToServer || r.pinned.Outpost != nil || r.pinned.OutpostID != nil {
		t.Fatalf("pinned endpoint = pinned %v outpost %v id %v, want pinned and no outpost name or id", r.pinned.PinnedToServer, r.pinned.Outpost, r.pinned.OutpostID)
	}
	if r.unplaced.PinnedToServer || r.unplaced.Outpost != nil {
		t.Fatalf("unplaced endpoint = %+v, want not pinned and no outpost", r.unplaced)
	}
	if r.placed.PinnedToServer || r.placed.Outpost == nil || *r.placed.Outpost != "edge-a" {
		t.Fatalf("placed endpoint = %+v, want outpost edge-a", r.placed)
	}
	all := scope.Set{All: true}
	list, err := r.gw.ListEndpoints(context.Background(), all)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range list {
		if e.Outpost != nil && *e.Outpost == storage.ServerToken {
			t.Fatalf("list names the server on %s", e.ID)
		}
	}
	// Moving the pin to an outpost, and back to the server.
	ctx := context.Background()
	edge, off := "edge-a", false
	moved, err := r.gw.UpdateEndpoint(ctx, "", r.pinned.ID, storage.EndpointPatch{Outpost: &edge, Choice: storage.AnyOutpost}, all, all)
	if err != nil || moved.PinnedToServer || moved.Outpost == nil || *moved.Outpost != "edge-a" {
		t.Fatalf("pinned endpoint moved to an outpost = %+v, %v", moved, err)
	}
	on := true
	back, err := r.gw.UpdateEndpoint(ctx, "", r.pinned.ID, storage.EndpointPatch{Server: &on}, all, all)
	if err != nil || !back.PinnedToServer || back.Outpost != nil {
		t.Fatalf("endpoint pinned to the server = %+v, %v", back, err)
	}
	cleared, err := r.gw.UpdateEndpoint(ctx, "", r.pinned.ID, storage.EndpointPatch{Server: &off}, all, all)
	if err != nil || cleared.PinnedToServer || cleared.Outpost != nil {
		t.Fatalf("endpoint with the pin cleared = %+v, %v", cleared, err)
	}
	// An outpost and the server together is a contradiction.
	if _, err := r.gw.UpdateEndpoint(ctx, "", r.pinned.ID, storage.EndpointPatch{Outpost: &edge, Choice: storage.AnyOutpost, Server: &on}, all, all); !errors.Is(err, storage.ErrEndpointPatchInvalid) {
		t.Fatalf("outpost and server together = %v, want ErrEndpointPatchInvalid", err)
	}
	// The server token is no outpost an endpoint can be placed on.
	name := storage.ServerToken
	if _, err := r.gw.UpdateEndpoint(ctx, "", r.pinned.ID, storage.EndpointPatch{Outpost: &name, Choice: storage.AnyOutpost}, all, all); !errors.Is(err, storage.ErrOutpostNotFound) {
		t.Fatalf("placing an endpoint on the server name = %v, want ErrOutpostNotFound", err)
	}
}

// With server collection off, the server's worklist is empty and an
// endpoint on an outpost is untouched.
func TestServerCollectionOffEmptiesTheServersWorklist(t *testing.T) {
	t.Parallel()
	r := newServerCollectionRig(t)
	ctx := context.Background()
	if _, err := r.gw.UpsertSettingBinding(ctx, "", "platform", "collection", map[string]any{"server_enabled": false}, nil); err != nil {
		t.Fatalf("turn server collection off: %v", err)
	}
	if got := workEndpoints(t, r.gw, storage.ServerToken); len(got) != 0 {
		t.Fatalf("server worklist with server collection off = %v, want empty", got)
	}
	if got := workEndpoints(t, r.gw, "edge-a"); !got[r.placed.ID] {
		t.Fatalf("edge-a worklist = %v, want the placed endpoint still", got)
	}
	if on, err := r.gw.ServerCollectionEnabled(ctx); err != nil || on {
		t.Fatalf("ServerCollectionEnabled = %v, %v, want false", on, err)
	}
}

// A webhook endpoint hosted by the server never lands on a worklist.
func TestAWebhookEndpointIsOnNoWorklist(t *testing.T) {
	t.Parallel()
	r := newServerCollectionRig(t)
	ctx := context.Background()
	all := scope.Set{All: true}
	comp := "rig-hook"
	if _, err := r.gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: comp}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	hook, err := r.gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Transport: "webhook", Component: &comp}, all)
	if err != nil {
		t.Fatal(err)
	}
	if got := workEndpoints(t, r.gw, storage.ServerToken); got[hook.ID] {
		t.Fatalf("a webhook endpoint is on the server worklist: %v", got)
	}
}

// The server is no outpost: no row holds it, so no list or read shows it, no
// name rule lets an operator make one called by its token, and nothing
// authenticates as it from the database (#3513).
func TestTheServerIsNoOutpost(t *testing.T) {
	t.Parallel()
	r := newServerCollectionRig(t)
	ctx := context.Background()
	all := scope.Set{All: true}
	list, err := r.gw.ListOutposts(ctx, all)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Name != "edge-a" {
		t.Fatalf("outposts list = %+v, want only edge-a", list)
	}
	if _, err := r.gw.GetOutpost(ctx, storage.ServerToken, all); !errors.Is(err, storage.ErrOutpostNotFound) {
		t.Fatalf("read the server as an outpost = %v, want not found", err)
	}
	// The token is no name an operator can give an outpost: the existing name
	// rule refuses it, since names reject underscores.
	if _, err := r.gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: storage.ServerToken}, all, all); !errors.Is(err, storage.ErrInvalidEntityName) {
		t.Fatalf("create an outpost named by the server token = %v, want ErrInvalidEntityName", err)
	}
	if ok, err := r.gw.AuthenticateOutpost(ctx, storage.ServerToken, hashHex("anything")); err != nil || ok {
		t.Fatalf("the server token authenticated from the database = %v, %v, want refused", ok, err)
	}
	if _, err := r.gw.ClaimOutpost(ctx, storage.ServerToken, hashHex("anything")); !errors.Is(err, storage.ErrEnrollmentInvalid) {
		t.Fatalf("claiming the server token = %v, want ErrEnrollmentInvalid", err)
	}
	var outposts int
	if err := r.conn.QueryRow(ctx, `select count(*) from outpost`).Scan(&outposts); err != nil || outposts != 1 {
		t.Fatalf("outpost rows = %d, %v, want only edge-a's", outposts, err)
	}
	users, err := r.gw.ListUsers(ctx, all, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range users {
		if u.Outpost != nil && u.Outpost.Name == storage.ServerToken {
			t.Fatalf("the user list holds the server as an outpost: %+v", u)
		}
	}
}

// The pin is held in the database: it cannot sit beside an outpost, and a
// webhook, which the server hosts and dials nothing for, cannot take it.
func TestThePinRefusesAnOutpostAndAWebhook(t *testing.T) {
	t.Parallel()
	r := newServerCollectionRig(t)
	ctx := context.Background()
	if _, err := r.conn.Exec(ctx, `update endpoint set pinned_to_server = true, outpost_id = (select user_id from outpost where name = 'edge-a') where id = $1`, r.placed.ID); err == nil {
		t.Fatal("a pin beside an outpost was stored, want the check to refuse it")
	}
	all := scope.Set{All: true}
	comp := "rig-hook2"
	if _, err := r.gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: comp}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Transport: "webhook", Component: &comp, Server: true}, all); !errors.Is(err, storage.ErrEndpointParamsInvalid) {
		t.Fatalf("a webhook pinned to the server = %v, want ErrEndpointParamsInvalid", err)
	}
	hook, err := r.gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Transport: "webhook", Component: &comp}, all)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.conn.Exec(ctx, `update endpoint set pinned_to_server = true where id = $1`, hook.ID); err == nil {
		t.Fatal("a webhook was pinned in the database, want the check to refuse it")
	}
}

// A task's owner resolves for the server when its endpoint has none,
// and for no other outpost.
func TestAnUnplacedTasksOwnerResolvesToTheServer(t *testing.T) {
	t.Parallel()
	r := newServerCollectionRig(t)
	ctx := context.Background()
	wl, err := r.gw.OutpostWorklist(ctx, storage.ServerToken)
	if err != nil || len(wl.Tasks) == 0 {
		t.Fatalf("server worklist = %v, %v", wl, err)
	}
	ids := []string{wl.Tasks[0].ID}
	owners, err := r.gw.ResolveTaskOwners(ctx, storage.ServerToken, ids)
	if err != nil || len(owners) != 1 {
		t.Fatalf("owners for the server = %v, %v, want one", owners, err)
	}
	if owners[ids[0]].OutpostID != "" {
		t.Fatalf("the owner carries an outpost id: %+v, want none, so its samples record a null collector as the server's webhook data does", owners[ids[0]])
	}
	if o, err := r.gw.ResolveTaskOwners(ctx, "edge-a", ids); err != nil || len(o) != 0 {
		t.Fatalf("owners for edge-a = %v, %v, want none (not its task)", o, err)
	}
	if o, ok, err := r.gw.ResolveTaskOwner(ctx, ids[0], storage.ServerToken); err != nil || !ok || o.OutpostID != "" {
		t.Fatalf("ResolveTaskOwner server = %+v, %v, %v", o, ok, err)
	}
}
