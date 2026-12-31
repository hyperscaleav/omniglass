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

// bindingRig is a seeded gateway with two outposts, a small place tree, and a
// bare tcp endpoint on each component (#3514):
//
//	campus-a
//	  bldg-a
//	    room-a1   (comp-a1, and its child comp-a1-sub placed nowhere)
//	  bldg-b
//	    room-b1   (comp-b1)
//	campus-b
//	  room-x    (comp-x)
//	(no place)   (comp-loose)
type bindingRig struct {
	gw   *storage.PG
	conn *pgx.Conn
	ep   map[string]*storage.Endpoint // by component name
}

func newBindingRig(t *testing.T) *bindingRig {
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
	for _, n := range []string{"edge-a", "edge-b"} {
		if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: n}, all, all); err != nil {
			t.Fatal(err)
		}
	}
	for _, l := range []struct{ name, typ, parent string }{
		{"campus-a", "campus", ""}, {"bldg-a", "building", "campus-a"}, {"room-a1", "room", "bldg-a"},
		{"bldg-b", "building", "campus-a"}, {"room-b1", "room", "bldg-b"},
		{"campus-b", "campus", ""}, {"room-x", "room", "campus-b"},
	} {
		spec := storage.LocationSpec{Name: l.name, LocationType: l.typ}
		if l.parent != "" {
			spec.ParentName = strptr(l.parent)
		}
		if _, err := gw.CreateLocation(ctx, "", spec, all, all); err != nil {
			t.Fatalf("create location %s: %v", l.name, err)
		}
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })
	r := &bindingRig{gw: gw, conn: conn, ep: map[string]*storage.Endpoint{}}
	for _, c := range []struct{ name, loc, parent string }{
		{"comp-a1", "room-a1", ""}, {"comp-a1-sub", "", "comp-a1"}, {"comp-b1", "room-b1", ""},
		{"comp-x", "room-x", ""}, {"comp-loose", "", ""},
	} {
		spec := storage.ComponentSpec{Name: c.name}
		if c.loc != "" {
			spec.LocationName = strptr(c.loc)
		}
		if c.parent != "" {
			spec.ParentName = strptr(c.parent)
		}
		if _, err := gw.CreateComponent(ctx, "", spec, all, all, all, all, all); err != nil {
			t.Fatalf("create component %s: %v", c.name, err)
		}
		ep, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{
			Component: strptr(c.name), Transport: "tcp", Params: []byte(`{"target":"203.0.113.9:22"}`),
		}, all)
		if err != nil {
			t.Fatalf("create endpoint on %s: %v", c.name, err)
		}
		r.ep[c.name] = ep
	}
	return r
}

// bind sets a binding as an all-scoped admin and fails the test on an error.
func (r *bindingRig) bind(t *testing.T, kind, owner string, outpost *string) {
	t.Helper()
	all := scope.Set{All: true}
	if _, err := r.gw.SetOutpostBinding(context.Background(), "", kind, owner, outpost, storage.AnyOutpost, all, all, true, allSecrets); err != nil {
		t.Fatalf("bind %s %s: %v", kind, owner, err)
	}
}

func (r *bindingRig) unbind(t *testing.T, kind, owner string) {
	t.Helper()
	all := scope.Set{All: true}
	if err := r.gw.DeleteOutpostBinding(context.Background(), "", kind, owner, all, all, true, allSecrets); err != nil {
		t.Fatalf("unbind %s %s: %v", kind, owner, err)
	}
}

// collectors maps each component's endpoint to the collector whose worklist
// holds it ("edge-a", "edge-b" or the server token), failing when one is on
// none or on two.
func (r *bindingRig) collectors(t *testing.T) map[string]string {
	t.Helper()
	held := map[string][]string{}
	for _, who := range []string{"edge-a", "edge-b", storage.ServerToken} {
		got := workEndpoints(t, r.gw, who)
		for comp, ep := range r.ep {
			if got[ep.ID] {
				held[comp] = append(held[comp], who)
			}
		}
	}
	out := map[string]string{}
	for comp := range r.ep {
		if len(held[comp]) != 1 {
			t.Fatalf("endpoint on %s is on worklists %v, want exactly one", comp, held[comp])
		}
		out[comp] = held[comp][0]
	}
	return out
}

func wantCollectors(t *testing.T, got map[string]string, want map[string]string) {
	t.Helper()
	for comp, w := range want {
		if got[comp] != w {
			t.Fatalf("collectors = %v, want %s on %s", got, w, comp)
		}
	}
}

func (r *bindingRig) placementOf(t *testing.T, comp string) *storage.ResolvedPlacement {
	t.Helper()
	all := scope.Set{All: true}
	c, err := r.gw.GetComponent(context.Background(), comp, all)
	if err != nil {
		t.Fatal(err)
	}
	p, err := r.gw.ResolvePlacement(context.Background(), c.ID, all)
	if err != nil {
		t.Fatalf("resolve placement of %s: %v", comp, err)
	}
	return p
}

// Nothing bound anywhere routes as before: every unpinned endpoint is the
// server's, and its read says so as the default.
func TestNothingBoundRoutesToTheServer(t *testing.T) {
	t.Parallel()
	r := newBindingRig(t)
	for comp, who := range r.collectors(t) {
		if who != storage.ServerToken {
			t.Fatalf("with nothing bound, %s is collected by %s, want the server", comp, who)
		}
	}
	p := r.placementOf(t, "comp-a1")
	if p.Outpost != nil || p.SourceKind != "default" || len(p.Candidates) != 0 {
		t.Fatalf("placement with nothing bound = %+v, want the server by default and no candidates", p)
	}
}

// A place binding moves every unpinned endpoint below it, deep or shallow, and
// the resolve view names the place that won.
func TestAPlaceBindingMovesEveryEndpointBelowIt(t *testing.T) {
	t.Parallel()
	r := newBindingRig(t)
	r.bind(t, "location", "campus-a", strptr("edge-a"))
	wantCollectors(t, r.collectors(t), map[string]string{
		"comp-a1": "edge-a", "comp-b1": "edge-a",
		"comp-x": storage.ServerToken, "comp-loose": storage.ServerToken,
	})
	p := r.placementOf(t, "comp-a1")
	if p.Outpost == nil || *p.Outpost != "edge-a" || p.SourceKind != "location" || p.SourceName != "campus-a" {
		t.Fatalf("placement = %+v, want edge-a set at the location campus-a", p)
	}
	if len(p.Candidates) != 1 || !p.Candidates[0].Winner || p.Candidates[0].Depth != 2 {
		t.Fatalf("candidates = %+v, want the one winner, two places up", p.Candidates)
	}
	// The endpoint's own read carries the same answer.
	ep, err := r.gw.GetEndpoint(context.Background(), r.ep["comp-b1"].ID, scope.Set{All: true})
	if err != nil {
		t.Fatal(err)
	}
	if ep.Placement == nil || ep.Placement.Outpost == nil || *ep.Placement.Outpost != "edge-a" ||
		ep.Placement.SourceKind != "location" || ep.Placement.SourceName != "campus-a" {
		t.Fatalf("endpoint placement = %+v, want edge-a set at campus-a", ep.Placement)
	}
}

// A deeper place beats a shallower one, and a component beats both, and a
// component's own child follows the component above it.
func TestDeeperBindingsWin(t *testing.T) {
	t.Parallel()
	r := newBindingRig(t)
	r.bind(t, "location", "campus-a", strptr("edge-a"))
	r.bind(t, "location", "bldg-a", strptr("edge-b"))
	wantCollectors(t, r.collectors(t), map[string]string{"comp-a1": "edge-b", "comp-b1": "edge-a"})
	p := r.placementOf(t, "comp-a1")
	if p.SourceName != "bldg-a" || len(p.Candidates) != 2 {
		t.Fatalf("placement = %+v, want bldg-a to win over campus-a (both listed)", p)
	}
	var winners, shadowed int
	for _, c := range p.Candidates {
		if c.Winner {
			winners++
			if c.OwnerName != "bldg-a" {
				t.Fatalf("winner = %+v, want bldg-a", c)
			}
		} else {
			shadowed++
		}
	}
	if winners != 1 || shadowed != 1 {
		t.Fatalf("candidates = %+v, want one winner and one shadowed", p.Candidates)
	}

	r.bind(t, "component", "comp-a1", strptr("edge-a"))
	wantCollectors(t, r.collectors(t), map[string]string{"comp-a1": "edge-a", "comp-a1-sub": "edge-a"})
	if p := r.placementOf(t, "comp-a1"); p.SourceKind != "component" || p.SourceName != "comp-a1" || len(p.Candidates) != 3 {
		t.Fatalf("placement = %+v, want the component binding over both places", p)
	}
	// The child has no place of its own, so it follows its parent component's
	// binding, one step up.
	if p := r.placementOf(t, "comp-a1-sub"); p.SourceKind != "component" || p.SourceName != "comp-a1" || p.Candidates[0].Depth != 1 {
		t.Fatalf("child placement = %+v, want comp-a1's binding, one component up", p)
	}
}

// An endpoint's own pin beats every binding, whether it holds an outpost or
// the server.
func TestAnEndpointPinBeatsEveryBinding(t *testing.T) {
	t.Parallel()
	r := newBindingRig(t)
	ctx := context.Background()
	all := scope.Set{All: true}
	r.bind(t, "platform", "", strptr("edge-a"))
	r.bind(t, "location", "campus-a", strptr("edge-a"))
	r.bind(t, "component", "comp-a1", strptr("edge-a"))
	on, b := true, "edge-b"
	if _, err := r.gw.UpdateEndpoint(ctx, "", r.ep["comp-a1"].ID, storage.EndpointPatch{Server: &on}, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.UpdateEndpoint(ctx, "", r.ep["comp-b1"].ID, storage.EndpointPatch{Outpost: &b, Choice: storage.AnyOutpost}, all, all); err != nil {
		t.Fatal(err)
	}
	wantCollectors(t, r.collectors(t), map[string]string{
		"comp-a1": storage.ServerToken, "comp-b1": "edge-b", "comp-x": "edge-a", "comp-loose": "edge-a",
	})
	ep, err := r.gw.GetEndpoint(ctx, r.ep["comp-a1"].ID, all)
	if err != nil {
		t.Fatal(err)
	}
	if ep.Placement == nil || ep.Placement.SourceKind != "pin" || ep.Placement.Outpost != nil {
		t.Fatalf("pinned endpoint placement = %+v, want the server, set by the pin", ep.Placement)
	}
}

// The platform binding is the floor, and an explicit server binding beats a
// binding above it.
func TestPlatformFloorAndAnExplicitServerBinding(t *testing.T) {
	t.Parallel()
	r := newBindingRig(t)
	r.bind(t, "platform", "", strptr("edge-b"))
	wantCollectors(t, r.collectors(t), map[string]string{"comp-a1": "edge-b", "comp-loose": "edge-b", "comp-x": "edge-b"})
	if p := r.placementOf(t, "comp-loose"); p.SourceKind != "platform" || p.Outpost == nil || *p.Outpost != "edge-b" {
		t.Fatalf("placement = %+v, want edge-b from the platform", p)
	}
	// A binding with no outpost says the server collects here, whatever is above.
	r.bind(t, "location", "campus-b", nil)
	wantCollectors(t, r.collectors(t), map[string]string{"comp-x": storage.ServerToken, "comp-a1": "edge-b"})
	if p := r.placementOf(t, "comp-x"); p.SourceKind != "location" || p.Outpost != nil || p.SourceName != "campus-b" {
		t.Fatalf("placement = %+v, want the server, set at campus-b", p)
	}
}

// A system owns no placement: the table refuses the kind, and the gateway
// refuses it before that.
func TestThereIsNoSystemBinding(t *testing.T) {
	t.Parallel()
	r := newBindingRig(t)
	ctx := context.Background()
	all := scope.Set{All: true}
	if _, err := r.gw.SetOutpostBinding(ctx, "", "system", "anything", strptr("edge-a"), storage.AnyOutpost, all, all, true, allSecrets); !errors.Is(err, storage.ErrUnknownOwnerKind) {
		t.Fatalf("a system binding = %v, want ErrUnknownOwnerKind", err)
	}
	if _, err := r.conn.Exec(ctx, `insert into outpost_binding (owner_kind) values ('system')`); err == nil {
		t.Fatal("the table stored a system binding")
	}
}

// A binding is one per owner: setting it again changes it, and removing it
// sends the endpoints back to what resolves above.
func TestChangingAndRemovingABinding(t *testing.T) {
	t.Parallel()
	r := newBindingRig(t)
	ctx := context.Background()
	all := scope.Set{All: true}
	r.bind(t, "location", "campus-a", strptr("edge-a"))
	r.bind(t, "location", "bldg-a", strptr("edge-b"))
	r.bind(t, "location", "bldg-a", strptr("edge-a")) // the same owner again: an update
	var n int
	if err := r.conn.QueryRow(ctx, `select count(*) from outpost_binding`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("bindings = %d, %v, want 2 (one per owner)", n, err)
	}
	wantCollectors(t, r.collectors(t), map[string]string{"comp-a1": "edge-a"})
	r.bind(t, "location", "bldg-a", strptr("edge-b"))
	wantCollectors(t, r.collectors(t), map[string]string{"comp-a1": "edge-b", "comp-b1": "edge-a"})
	r.unbind(t, "location", "bldg-a")
	wantCollectors(t, r.collectors(t), map[string]string{"comp-a1": "edge-a"})
	r.unbind(t, "location", "campus-a")
	for comp, who := range r.collectors(t) {
		if who != storage.ServerToken {
			t.Fatalf("after every binding is removed %s is on %s, want the server", comp, who)
		}
	}
	if err := r.gw.DeleteOutpostBinding(ctx, "", "location", "campus-a", all, all, true, allSecrets); !errors.Is(err, storage.ErrOutpostBindingNotFound) {
		t.Fatalf("removing a binding that is not there = %v, want ErrOutpostBindingNotFound", err)
	}
}

// A binding create, change or removal announces every collector whose
// endpoints moved, so their worklists change at once.
func TestABindingWriteNudgesTheCollectorsItMoved(t *testing.T) {
	t.Parallel()
	r := newBindingRig(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	changes, err := r.gw.WorklistChanges(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// The server held campus-a's endpoints; edge-a takes them.
	r.bind(t, "location", "campus-a", strptr("edge-a"))
	expectChanges(t, changes, "a binding create", storage.ServerToken, "edge-a")
	// edge-a gives bldg-a's to edge-b.
	r.bind(t, "location", "bldg-a", strptr("edge-b"))
	expectChanges(t, changes, "a binding under another", "edge-a", "edge-b")
	// A change from edge-b to the server: both hear.
	r.bind(t, "location", "bldg-a", nil)
	expectChanges(t, changes, "a binding change", "edge-b", storage.ServerToken)
	// Removing it hands them back to edge-a, and the server gives them up.
	r.unbind(t, "location", "bldg-a")
	expectChanges(t, changes, "a binding removal", storage.ServerToken, "edge-a")
	// A component binding, and the platform binding.
	r.bind(t, "component", "comp-loose", strptr("edge-b"))
	expectChanges(t, changes, "a component binding", storage.ServerToken, "edge-b")
	r.bind(t, "platform", "", strptr("edge-b"))
	expectChanges(t, changes, "the platform binding", storage.ServerToken, "edge-b")
}

// Deleting an outpost deletes its bindings: the endpoints fall back to what
// resolves above, never to a dangling name, and the collectors that take them
// are told.
func TestDeletingAnOutpostFallsItsBindingsBack(t *testing.T) {
	t.Parallel()
	r := newBindingRig(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	all := scope.Set{All: true}
	r.bind(t, "platform", "", strptr("edge-b"))
	r.bind(t, "location", "campus-a", strptr("edge-a"))
	r.bind(t, "component", "comp-a1", strptr("edge-a"))
	wantCollectors(t, r.collectors(t), map[string]string{"comp-a1": "edge-a", "comp-b1": "edge-a"})
	changes, err := r.gw.WorklistChanges(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.gw.DeleteOutpost(ctx, "", "edge-a", all, all, allEdits, allSecrets); err != nil {
		t.Fatalf("delete the outpost: %v", err)
	}
	// Everything edge-a held through a binding falls to the platform's edge-b.
	expectChanges(t, changes, "an outpost delete", "edge-b")
	wantCollectors2 := map[string]string{}
	for _, comp := range []string{"comp-a1", "comp-a1-sub", "comp-b1", "comp-x", "comp-loose"} {
		wantCollectors2[comp] = "edge-b"
	}
	got := map[string]string{}
	held := workEndpoints(t, r.gw, "edge-b")
	for comp, ep := range r.ep {
		if held[ep.ID] {
			got[comp] = "edge-b"
		}
	}
	for comp := range wantCollectors2 {
		if got[comp] != "edge-b" {
			t.Fatalf("after the outpost is gone, edge-b holds %v, want every endpoint (the platform's binding)", got)
		}
	}
	var n int
	if err := r.conn.QueryRow(ctx, `select count(*) from outpost_binding where owner_kind <> 'platform'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("bindings left on the deleted outpost = %d, %v, want none", n, err)
	}
	if p := r.placementOf(t, "comp-a1"); p.SourceKind != "platform" {
		t.Fatalf("placement = %+v, want the platform's now", p)
	}
}

// Binding to an outpost that does not exist, or to the server's own token, is
// refused.
func TestABindingNamesARealOutpost(t *testing.T) {
	t.Parallel()
	r := newBindingRig(t)
	ctx := context.Background()
	all := scope.Set{All: true}
	for _, name := range []string{"nope", storage.ServerToken} {
		if _, err := r.gw.SetOutpostBinding(ctx, "", "location", "campus-a", strptr(name), storage.AnyOutpost, all, all, true, allSecrets); !errors.Is(err, storage.ErrOutpostNotFound) {
			t.Fatalf("binding to %q = %v, want ErrOutpostNotFound", name, err)
		}
	}
}

// The read-then-action split on the owner: out of read scope is not found,
// readable but not writable is forbidden, and the platform binding needs the
// platform permission.
func TestBindingWritesAreScoped(t *testing.T) {
	t.Parallel()
	r := newBindingRig(t)
	ctx := context.Background()
	all := scope.Set{All: true}
	loc, err := r.gw.GetLocation(ctx, "campus-a", all)
	if err != nil {
		t.Fatal(err)
	}
	inA := scope.Set{IDs: []string{loc.ID}}
	// Inside the scope: fine, at campus-a and below it.
	if _, err := r.gw.SetOutpostBinding(ctx, "", "location", "bldg-a", strptr("edge-a"), storage.AnyOutpost, inA, inA, false, allSecrets); err != nil {
		t.Fatalf("a binding inside the scope: %v", err)
	}
	// campus-b is out of read scope: not found. Readable but not writable: forbidden.
	if _, err := r.gw.SetOutpostBinding(ctx, "", "location", "campus-b", strptr("edge-a"), storage.AnyOutpost, inA, inA, false, allSecrets); !errors.Is(err, storage.ErrLocationNotFound) {
		t.Fatalf("a binding outside read scope = %v, want ErrLocationNotFound", err)
	}
	if _, err := r.gw.SetOutpostBinding(ctx, "", "location", "campus-b", strptr("edge-a"), storage.AnyOutpost, all, inA, false, allSecrets); !errors.Is(err, storage.ErrLocationForbidden) {
		t.Fatalf("a binding readable but outside the write scope = %v, want ErrLocationForbidden", err)
	}
	if _, err := r.gw.SetOutpostBinding(ctx, "", "component", "comp-x", strptr("edge-a"), storage.AnyOutpost, all, inA, false, allSecrets); !errors.Is(err, storage.ErrComponentForbidden) {
		t.Fatalf("a component binding outside the write scope = %v, want ErrComponentForbidden", err)
	}
	if _, err := r.gw.SetOutpostBinding(ctx, "", "platform", "", strptr("edge-a"), storage.AnyOutpost, all, all, false, allSecrets); !errors.Is(err, storage.ErrOutpostBindingForbidden) {
		t.Fatalf("the platform binding without platform:update = %v, want ErrOutpostBindingForbidden", err)
	}
	if err := r.gw.DeleteOutpostBinding(ctx, "", "location", "bldg-a", inA, inA, false, allSecrets); err != nil {
		t.Fatalf("remove a binding inside the scope: %v", err)
	}
}

// Every write leaves its audit row.
func TestBindingWritesAreAudited(t *testing.T) {
	t.Parallel()
	r := newBindingRig(t)
	ctx := context.Background()
	r.bind(t, "location", "campus-a", strptr("edge-a"))
	r.bind(t, "location", "campus-a", strptr("edge-b"))
	r.unbind(t, "location", "campus-a")
	rows, err := r.conn.Query(ctx, `select verb from audit_log where resource = 'outpost_binding' order by ts, id`)
	if err != nil {
		t.Fatalf("read audit: %v", err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err != nil {
			t.Fatal(err)
		}
		got = append(got, a)
	}
	if len(got) != 3 || got[0] != "create" || got[1] != "update" || got[2] != "delete" {
		t.Fatalf("audit actions = %v, want create, update, delete", got)
	}
}

// A webhook endpoint is hosted by the server and is never placed, whatever is
// bound above it.
func TestAWebhookIsNeverPlacedByABinding(t *testing.T) {
	t.Parallel()
	r := newBindingRig(t)
	ctx := context.Background()
	all := scope.Set{All: true}
	r.bind(t, "platform", "", strptr("edge-a"))
	hook, err := r.gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Transport: "webhook", Component: strptr("comp-x")}, all)
	if err != nil {
		t.Fatal(err)
	}
	for _, who := range []string{"edge-a", "edge-b", storage.ServerToken} {
		if workEndpoints(t, r.gw, who)[hook.ID] {
			t.Fatalf("a webhook endpoint is on %s's worklist", who)
		}
	}
	got, err := r.gw.GetEndpoint(ctx, hook.ID, all)
	if err != nil {
		t.Fatal(err)
	}
	if kind, _ := storage.CollectorOf(got, true); kind != storage.CollectedByServer {
		t.Fatalf("a webhook is collected by %s, want the server receives it", kind)
	}
}

// Moving a component into a bound place, or a place under a bound place, moves
// its endpoints, and both collectors are told.
func TestMovingAComponentOrAPlaceMovesItsEndpoints(t *testing.T) {
	t.Parallel()
	r := newBindingRig(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	all := scope.Set{All: true}
	r.bind(t, "location", "campus-a", strptr("edge-a"))
	changes, err := r.gw.WorklistChanges(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// comp-loose has no place: the server's. In room-a1 it is edge-a's.
	if _, err := r.gw.MoveComponent(ctx, "", "comp-loose", storage.ComponentMove{LocationName: strptr("room-a1")}, all, all, all); err != nil {
		t.Fatalf("move the component: %v", err)
	}
	wantCollectors(t, r.collectors(t), map[string]string{"comp-loose": "edge-a"})
	expectChanges(t, changes, "a component moved into a bound place", storage.ServerToken, "edge-a")
	// campus-b moves under campus-a's building: its component follows.
	if _, err := r.gw.MoveLocation(ctx, "", "room-x", storage.LocationMove{ParentName: strptr("bldg-b")}, all, all); err != nil {
		t.Fatalf("move the place: %v", err)
	}
	wantCollectors(t, r.collectors(t), map[string]string{"comp-x": "edge-a"})
	expectChanges(t, changes, "a place moved under a bound place", storage.ServerToken, "edge-a")
	// Out again: back to the server.
	if _, err := r.gw.MoveLocation(ctx, "", "room-x", storage.LocationMove{ParentName: strptr("campus-b")}, all, all); err != nil {
		t.Fatal(err)
	}
	wantCollectors(t, r.collectors(t), map[string]string{"comp-x": storage.ServerToken})
	expectChanges(t, changes, "a place moved out", "edge-a", storage.ServerToken)
	// A component moved under a bound component takes its binding.
	r.bind(t, "component", "comp-b1", strptr("edge-b"))
	expectChanges(t, changes, "a component binding", "edge-a", "edge-b")
	if _, err := r.gw.MoveComponent(ctx, "", "comp-x", storage.ComponentMove{ParentName: strptr("comp-b1")}, all, all, all); err != nil {
		t.Fatalf("reparent the component: %v", err)
	}
	wantCollectors(t, r.collectors(t), map[string]string{"comp-x": "edge-b"})
	expectChanges(t, changes, "a component reparented under a bound one", storage.ServerToken, "edge-b")
}

// allSecrets is the secret scope of an actor who may bind every secret.
var allSecrets = storage.SecretUse{Read: scope.Set{All: true}, Bind: scope.Set{All: true}, Admin: scope.Set{All: true}}

// allEdits may edit every component and system.
var allEdits = storage.Edits{Components: scope.Set{All: true}, Systems: scope.Set{All: true}}

// A pin can be cleared back to inheriting (#3514): an empty outpost on the
// patch takes the outpost pin off, and pinned_to_server false takes the server
// pin off. The endpoint then follows its bindings, and its read names the
// binding that places it.
func TestClearingAPinReturnsAnEndpointToItsBindings(t *testing.T) {
	t.Parallel()
	r := newBindingRig(t)
	ctx := context.Background()
	all := scope.Set{All: true}
	r.bind(t, "location", "campus-a", strptr("edge-a"))
	b, on, off, none := "edge-b", true, false, ""

	// An outpost pin beats the binding, and clearing it falls back to the binding.
	if _, err := r.gw.UpdateEndpoint(ctx, "", r.ep["comp-a1"].ID, storage.EndpointPatch{Outpost: &b, Choice: storage.AnyOutpost}, all, all); err != nil {
		t.Fatal(err)
	}
	wantCollectors(t, r.collectors(t), map[string]string{"comp-a1": "edge-b"})
	got, err := r.gw.UpdateEndpoint(ctx, "", r.ep["comp-a1"].ID, storage.EndpointPatch{Outpost: &none, Choice: storage.AnyOutpost}, all, all)
	if err != nil {
		t.Fatalf("clear the outpost pin: %v", err)
	}
	if got.Outpost != nil || got.PinnedToServer || got.Placement == nil || got.Placement.SourceKind != "location" || got.Placement.Outpost == nil || *got.Placement.Outpost != "edge-a" {
		t.Fatalf("after clearing: outpost %v, pinned %v, placement %+v; want no pin and edge-a from the location", got.Outpost, got.PinnedToServer, got.Placement)
	}
	wantCollectors(t, r.collectors(t), map[string]string{"comp-a1": "edge-a"})

	// The same for the server pin.
	if _, err := r.gw.UpdateEndpoint(ctx, "", r.ep["comp-b1"].ID, storage.EndpointPatch{Server: &on}, all, all); err != nil {
		t.Fatal(err)
	}
	wantCollectors(t, r.collectors(t), map[string]string{"comp-b1": storage.ServerToken})
	if _, err := r.gw.UpdateEndpoint(ctx, "", r.ep["comp-b1"].ID, storage.EndpointPatch{Server: &off}, all, all); err != nil {
		t.Fatalf("clear the server pin: %v", err)
	}
	wantCollectors(t, r.collectors(t), map[string]string{"comp-b1": "edge-a"})

	// An empty outpost with the server pin in one patch is a contradiction.
	if _, err := r.gw.UpdateEndpoint(ctx, "", r.ep["comp-a1"].ID, storage.EndpointPatch{Outpost: &none, Choice: storage.AnyOutpost, Server: &on}, all, all); !errors.Is(err, storage.ErrEndpointPatchInvalid) {
		t.Fatalf("clear and pin together: err = %v, want ErrEndpointPatchInvalid", err)
	}
	// Clearing an endpoint that has no pin changes nothing and is not an error.
	if _, err := r.gw.UpdateEndpoint(ctx, "", r.ep["comp-x"].ID, storage.EndpointPatch{Outpost: &none, Choice: storage.AnyOutpost}, all, all); err != nil {
		t.Fatalf("clear a pin that is not there: %v", err)
	}
}

func (r *bindingRig) locationPlacement(t *testing.T, loc string) *storage.ResolvedPlacement {
	t.Helper()
	all := scope.Set{All: true}
	l, err := r.gw.GetLocation(context.Background(), loc, all)
	if err != nil {
		t.Fatal(err)
	}
	p, err := r.gw.ResolveLocationPlacement(context.Background(), l.ID, all)
	if err != nil {
		t.Fatalf("resolve placement of location %s: %v", loc, err)
	}
	return p
}

// A location reads its own effective placement from the same resolver routing
// uses (#3514): the nearest binding at or above it, else the platform, else the
// server. A component placed at the location resolves to the same answer until
// a component binding says otherwise.
func TestALocationReadsItsEffectivePlacement(t *testing.T) {
	t.Parallel()
	r := newBindingRig(t)
	want := func(loc, outpost, kind, source string) {
		t.Helper()
		p := r.locationPlacement(t, loc)
		got := "server"
		if p.Outpost != nil {
			got = *p.Outpost
		}
		if got != outpost || p.SourceKind != kind || p.SourceName != source {
			t.Fatalf("placement of %s = %s from %s %q, want %s from %s %q (%+v)", loc, got, p.SourceKind, p.SourceName, outpost, kind, source, p)
		}
	}
	want("room-a1", "server", "default", "")
	r.bind(t, "location", "campus-a", strptr("edge-a"))
	want("room-a1", "edge-a", "location", "campus-a")
	want("campus-a", "edge-a", "location", "campus-a")
	want("room-x", "server", "default", "")
	r.bind(t, "location", "bldg-a", strptr("edge-b"))
	want("room-a1", "edge-b", "location", "bldg-a")
	want("room-b1", "edge-a", "location", "campus-a")
	r.bind(t, "platform", "", strptr("edge-b"))
	want("room-x", "edge-b", "platform", "")
	// An explicit server binding is an answer, not an absence.
	r.bind(t, "location", "room-b1", nil)
	want("room-b1", "server", "location", "room-b1")

	// The candidates name the winner first and the ones it shadows after.
	p := r.locationPlacement(t, "room-a1")
	if len(p.Candidates) != 3 || !p.Candidates[0].Winner || p.Candidates[1].Winner || p.Candidates[0].OwnerName != "bldg-a" {
		t.Fatalf("candidates = %+v, want bldg-a winning over campus-a and the platform", p.Candidates)
	}
	// It agrees with the component placed there, which routes by the same views.
	cp := r.placementOf(t, "comp-a1")
	if cp.SourceKind != "location" || cp.SourceName != "bldg-a" || cp.Outpost == nil || *cp.Outpost != "edge-b" {
		t.Fatalf("component placement = %+v, want what its location reads", cp)
	}
	// A location outside the read scope is the non-disclosing not-found.
	l, err := r.gw.GetLocation(context.Background(), "room-x", scope.Set{All: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.ResolveLocationPlacement(context.Background(), l.ID, scope.Set{}); !errors.Is(err, storage.ErrLocationNotFound) {
		t.Fatalf("out of scope: err = %v, want ErrLocationNotFound", err)
	}
}

// The list is scoped in its own query: an owner outside the read scope never
// comes back, and the platform row rides only with the platform grant (#3514).
func TestTheBindingListIsScopedInSQL(t *testing.T) {
	t.Parallel()
	r := newBindingRig(t)
	ctx := context.Background()
	a := "edge-a"
	r.bind(t, "platform", "", &a)
	r.bind(t, "location", "bldg-a", &a)
	r.bind(t, "location", "room-x", &a)
	r.bind(t, "component", "comp-a1", &a)
	r.bind(t, "component", "comp-x", &a)

	names := func(in []storage.OutpostBinding) []string {
		var out []string
		for _, b := range in {
			out = append(out, b.OwnerKind+":"+b.OwnerName)
		}
		return out
	}
	list := func(loc, comp scope.Set, platform bool) []string {
		t.Helper()
		got, err := r.gw.ListOutpostBindings(ctx, loc, comp, platform)
		if err != nil {
			t.Fatal(err)
		}
		return names(got)
	}
	idOf := func(kind, name string) string {
		var id string
		table := map[string]string{"location": "location", "component": "component"}[kind]
		if err := r.conn.QueryRow(ctx, `select id::text from `+table+` where name = $1`, name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	all := scope.Set{All: true}
	none := scope.Set{}

	if got := list(all, all, true); len(got) != 5 || got[0] != "platform:" {
		t.Fatalf("all scope = %v, want the platform row first and five rows", got)
	}
	if got := list(all, all, false); len(got) != 4 {
		t.Fatalf("no platform grant = %v, want the four owner rows", got)
	}
	if got := list(none, none, false); len(got) != 0 {
		t.Fatalf("empty scope = %v, want nothing", got)
	}
	// A rooted location scope sees its subtree's location bindings only.
	campusA := scope.Set{IDs: []string{idOf("location", "campus-a")}}
	if got := list(campusA, none, false); len(got) != 1 || got[0] != "location:bldg-a" {
		t.Fatalf("campus-a scope = %v, want only bldg-a", got)
	}
	// A component scope placed under a location root (the cross-tier grant a
	// location holder gets over the components there) reads the bindings on those
	// components, and a location scope alone never reads a component's.
	placed := scope.Set{LocationIDs: []string{idOf("location", "room-a1")}}
	if got := list(none, placed, false); len(got) != 1 || got[0] != "component:comp-a1" {
		t.Fatalf("components placed under room-a1 = %v, want only comp-a1", got)
	}
	// The component scope reads components by their own tree, not locations.
	compScope := scope.Set{IDs: []string{idOf("component", "comp-a1")}}
	if got := list(none, compScope, false); len(got) != 1 || got[0] != "component:comp-a1" {
		t.Fatalf("component scope = %v, want only comp-a1", got)
	}
}

// A component's read and the routing queries are one resolver: over a fleet
// with bindings at every level, the outpost a component's read names is the
// collector whose worklist holds its endpoint, for every component, and the one
// candidate the read marks as the winner is the binding that decided it.
func TestAComponentReadAgreesWithRouting(t *testing.T) {
	t.Parallel()
	r := newBindingRig(t)
	steps := []struct{ kind, owner, outpost string }{
		{"platform", "", "edge-b"},
		{"location", "campus-a", "edge-a"},
		{"location", "bldg-b", "edge-b"},
		{"location", "room-a1", "edge-b"},
		{"component", "comp-a1", "edge-a"},
		{"component", "comp-b1", "edge-a"},
	}
	check := func(label string) {
		t.Helper()
		routed := r.collectors(t)
		for comp := range r.ep {
			p := r.placementOf(t, comp)
			read := storage.ServerToken
			if p.Outpost != nil {
				read = *p.Outpost
			}
			if read != routed[comp] {
				t.Fatalf("%s: %s reads %q but routing collects it on %q", label, comp, read, routed[comp])
			}
			var winners []storage.PlacementCandidate
			for _, c := range p.Candidates {
				if c.Winner {
					winners = append(winners, c)
				}
			}
			if p.SourceKind == storage.PlacementDefault {
				if len(winners) != 0 {
					t.Fatalf("%s: %s has no binding, yet a winner is marked: %+v", label, comp, winners)
				}
				continue
			}
			if len(winners) != 1 || winners[0].OwnerKind != p.SourceKind {
				t.Fatalf("%s: %s source %q, winners %+v, want exactly the deciding binding", label, comp, p.SourceKind, winners)
			}
		}
	}
	check("nothing bound")
	for _, s := range steps {
		o := s.outpost
		r.bind(t, s.kind, s.owner, &o)
		check("after " + s.kind + " " + s.owner)
	}
	// An explicit server binding below an outpost's, and a removal, move it too.
	r.bind(t, "location", "bldg-a", nil)
	check("a server binding on bldg-a")
	r.unbind(t, "location", "campus-a")
	check("campus-a unbound")
}
