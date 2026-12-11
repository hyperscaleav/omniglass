package api_test

import (
	"context"
	"encoding/json"
	"github.com/jackc/pgx/v5"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

type placementResp struct {
	Outpost    *string `json:"outpost"`
	Source     string  `json:"source"`
	SourceID   *string `json:"source_id"`
	SourceName string  `json:"source_name"`
	// SourceLabel is the owner's label, falling back to its name.
	SourceLabel string `json:"source_label"`
}

type endpointPlacementResp struct {
	ID          string         `json:"id"`
	CollectedBy string         `json:"collected_by"`
	Placement   *placementResp `json:"placement"`
}

// TestPlacementBindingsOverHTTP drives the placement surface (#3514) through
// the live stack: a place binding moves the endpoints under it and the read
// names the place; a deeper place and a component win in order; the resolve
// view lists the winner and what it shadows; a pin beats them; the owner's own
// update permission and scope gate each write, the platform needs
// platform:update, and a source the caller cannot read stays unnamed.
func TestPlacementBindingsOverHTTP(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := seededDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}

	ownerTok := userWithGrants(t, ctx, dsn, "pb-owner", []grant{{role: "owner", scopeKind: "all"}})
	c.do(ownerTok, http.MethodPost, "/outposts", map[string]any{"name": "edge-a"}, http.StatusCreated)
	c.do(ownerTok, http.MethodPost, "/outposts", map[string]any{"name": "edge-b"}, http.StatusCreated)
	c.do(ownerTok, http.MethodPost, "/locations", map[string]any{"name": "hq", "location_type": "campus"}, http.StatusCreated)
	c.do(ownerTok, http.MethodPost, "/locations", map[string]any{"name": "wing-a", "location_type": "building", "parent": "hq"}, http.StatusCreated)
	c.do(ownerTok, http.MethodPost, "/locations", map[string]any{"name": "wing-b", "location_type": "building", "parent": "hq"}, http.StatusCreated)
	all := scope.Set{All: true}
	params := map[string]any{"target": "203.0.113.5:22"}
	endpoints := map[string]string{}
	for comp, loc := range map[string]string{"codec-a": "wing-a", "codec-b": "wing-b"} {
		loc := loc
		if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: comp, LocationName: &loc}, all, all, all, all, all); err != nil {
			t.Fatalf("create %s: %v", comp, err)
		}
		var ep endpointPlacementResp
		decodeBinding(t, c.do(ownerTok, http.MethodPost, "/endpoints", map[string]any{"transport": "tcp", "component": comp, "params": params}, http.StatusCreated), &ep)
		endpoints[comp] = ep.ID
	}
	read := func(tok, comp string) endpointPlacementResp {
		t.Helper()
		var ep endpointPlacementResp
		decodeBinding(t, c.do(tok, http.MethodGet, "/endpoints/"+endpoints[comp], nil, http.StatusOK), &ep)
		return ep
	}
	want := func(ep endpointPlacementResp, by, outpost, source, sourceName string) {
		t.Helper()
		if ep.CollectedBy != by || ep.Placement == nil || ep.Placement.Source != source || ep.Placement.SourceName != sourceName ||
			(outpost == "") != (ep.Placement.Outpost == nil) || (outpost != "" && *ep.Placement.Outpost != outpost) {
			t.Fatalf("endpoint read = %+v (placement %+v), want collected by %s, outpost %q, source %s %q", ep, ep.Placement, by, outpost, source, sourceName)
		}
	}

	// Nothing bound: the server, by default.
	want(read(ownerTok, "codec-a"), "server", "", "default", "")

	// A place binding moves everything under it, and the read names the place.
	var b struct {
		OwnerKind string  `json:"owner_kind"`
		OwnerName string  `json:"owner_name"`
		Outpost   *string `json:"outpost"`
	}
	decodeBinding(t, c.do(ownerTok, http.MethodPut, "/locations/hq/outpost-binding", map[string]any{"outpost": "edge-a"}, http.StatusOK), &b)
	if b.OwnerKind != "location" || b.OwnerName != "hq" || b.Outpost == nil || *b.Outpost != "edge-a" {
		t.Fatalf("binding = %+v, want edge-a at the location hq", b)
	}
	want(read(ownerTok, "codec-a"), "outpost", "edge-a", "location", "hq")
	want(read(ownerTok, "codec-b"), "outpost", "edge-a", "location", "hq")

	// A deeper place wins, then a component wins over both.
	c.do(ownerTok, http.MethodPut, "/locations/wing-a/outpost-binding", map[string]any{"outpost": "edge-b"}, http.StatusOK)
	want(read(ownerTok, "codec-a"), "outpost", "edge-b", "location", "wing-a")
	want(read(ownerTok, "codec-b"), "outpost", "edge-a", "location", "hq")
	c.do(ownerTok, http.MethodPut, "/components/codec-a/outpost-binding", map[string]any{"outpost": "edge-a"}, http.StatusOK)
	want(read(ownerTok, "codec-a"), "outpost", "edge-a", "component", "codec-a")

	// A location reads its own effective placement, from the same resolver.
	type locPlacement struct {
		Placement *struct {
			Outpost    string `json:"outpost"`
			Source     string `json:"source"`
			SourceName string `json:"source_name"`
		} `json:"placement"`
		Candidates []struct {
			OwnerName string `json:"owner_name"`
			Winner    bool   `json:"winner"`
		} `json:"candidates"`
	}
	var lp locPlacement
	decodeBinding(t, c.do(ownerTok, http.MethodGet, "/locations/wing-b", nil, http.StatusOK), &lp)
	if lp.Placement == nil || lp.Placement.Outpost != "edge-a" || lp.Placement.Source != "location" || lp.Placement.SourceName != "hq" {
		t.Fatalf("GET /locations/wing-b placement = %+v, want edge-a from the location hq", lp.Placement)
	}
	decodeBinding(t, c.do(ownerTok, http.MethodGet, "/locations/wing-a/effective-placement", nil, http.StatusOK), &lp)
	if lp.Placement == nil || lp.Placement.Outpost != "edge-b" || lp.Placement.SourceName != "wing-a" ||
		len(lp.Candidates) != 2 || !lp.Candidates[0].Winner || lp.Candidates[0].OwnerName != "wing-a" || lp.Candidates[1].OwnerName != "hq" {
		t.Fatalf("GET /locations/wing-a/effective-placement = %+v %+v, want wing-a winning over hq", lp.Placement, lp.Candidates)
	}

	// The resolve view: the winner and the two it shadows, and the component
	// read carries the same winner.
	var eff struct {
		Placement  placementResp `json:"placement"`
		Candidates []struct {
			OwnerKind string `json:"owner_kind"`
			OwnerName string `json:"owner_name"`
			Band      int    `json:"band"`
			Winner    bool   `json:"winner"`
		} `json:"candidates"`
	}
	decodeBinding(t, c.do(ownerTok, http.MethodGet, "/components/codec-a/effective-placement", nil, http.StatusOK), &eff)
	if eff.Placement.Source != "component" || len(eff.Candidates) != 3 || !eff.Candidates[0].Winner ||
		eff.Candidates[0].OwnerName != "codec-a" || eff.Candidates[0].Band != 3 || eff.Candidates[1].Winner || eff.Candidates[2].Winner {
		t.Fatalf("effective placement = %+v, want the component's binding winning over wing-a and hq", eff)
	}
	var comp struct {
		Placement *placementResp `json:"placement"`
	}
	decodeBinding(t, c.do(ownerTok, http.MethodGet, "/components/codec-a", nil, http.StatusOK), &comp)
	if comp.Placement == nil || comp.Placement.Source != "component" || comp.Placement.Outpost == nil || *comp.Placement.Outpost != "edge-a" {
		t.Fatalf("component read placement = %+v, want edge-a from the component", comp.Placement)
	}

	// An endpoint's own pin beats every binding.
	c.do(ownerTok, http.MethodPatch, "/endpoints/"+endpoints["codec-a"], map[string]any{"pinned_to_server": true}, http.StatusOK)
	want(read(ownerTok, "codec-a"), "server", "", "pin", "")

	// The list is whole for the owner.
	var list struct {
		Bindings []struct {
			OwnerKind string `json:"owner_kind"`
			OwnerName string `json:"owner_name"`
		} `json:"bindings"`
	}
	decodeBinding(t, c.do(ownerTok, http.MethodGet, "/outpost-bindings", nil, http.StatusOK), &list)
	if len(list.Bindings) != 3 {
		t.Fatalf("bindings = %+v, want 3", list.Bindings)
	}

	// A binding that names an outpost that is not there is a 422; the server's
	// token is no outpost.
	c.do(ownerTok, http.MethodPut, "/locations/hq/outpost-binding", map[string]any{"outpost": "nope"}, http.StatusUnprocessableEntity)
	c.do(ownerTok, http.MethodPut, "/locations/hq/outpost-binding", map[string]any{"outpost": "_server"}, http.StatusUnprocessableEntity)
	// server_collects is the server, and an explicit answer. Exactly one of
	// outpost and server_collects is required: none, both, a null outpost and
	// a false server_collects are each a 422.
	c.do(ownerTok, http.MethodPut, "/locations/wing-b/outpost-binding", map[string]any{"server_collects": true}, http.StatusOK)
	for _, bad := range []map[string]any{
		{},
		{"outpost": "edge-a", "server_collects": true},
		{"outpost": nil},
		{"server_collects": false},
	} {
		c.do(ownerTok, http.MethodPut, "/locations/wing-a/outpost-binding", bad, http.StatusUnprocessableEntity)
	}
	// An outpost with server_collects false is just an outpost.
	c.do(ownerTok, http.MethodPut, "/locations/wing-a/outpost-binding", map[string]any{"outpost": "edge-a", "server_collects": false}, http.StatusOK)
	c.do(ownerTok, http.MethodPut, "/locations/wing-a/outpost-binding", map[string]any{"outpost": "edge-b"}, http.StatusOK)
	want(read(ownerTok, "codec-b"), "server", "", "location", "wing-b")

	// Authorization. A viewer cannot bind; a deploy grant scoped to wing-a binds
	// there and nowhere else; the platform binding needs platform:update.
	viewerTok := userWithGrants(t, ctx, dsn, "pb-viewer", []grant{{role: "viewer", scopeKind: "all"}})
	c.do(viewerTok, http.MethodPut, "/locations/wing-a/outpost-binding", map[string]any{"outpost": "edge-a"}, http.StatusForbidden)
	c.do(viewerTok, http.MethodPut, "/components/codec-a/outpost-binding", map[string]any{"outpost": "edge-a"}, http.StatusForbidden)
	c.do(viewerTok, http.MethodDelete, "/locations/wing-a/outpost-binding", nil, http.StatusForbidden)
	c.do(viewerTok, http.MethodPut, "/platform/outpost-binding", map[string]any{"outpost": "edge-a"}, http.StatusForbidden)

	wingA := entityID(t, c, ownerTok, "/locations", "wing-a")
	opTok := userWithGrants(t, ctx, dsn, "pb-wing-deploy", []grant{{role: "deploy", scopeKind: "location", scopeID: wingA}})
	c.do(opTok, http.MethodPut, "/locations/wing-a/outpost-binding", map[string]any{"outpost": "edge-a"}, http.StatusOK)
	// wing-b is outside its read scope: not found, never a 403 that confirms it.
	c.do(opTok, http.MethodPut, "/locations/wing-b/outpost-binding", map[string]any{"outpost": "edge-a"}, http.StatusNotFound)
	c.do(opTok, http.MethodDelete, "/locations/wing-b/outpost-binding", nil, http.StatusNotFound)
	// The location reads are scope-filtered too: wing-b is not theirs, and hq (the
	// source of wing-a's shadowed binding) is outside their read scope, so its
	// name is left out of the candidates while the placement still applies.
	c.do(opTok, http.MethodGet, "/locations/wing-b/effective-placement", nil, http.StatusNotFound)
	var own struct {
		Candidates []struct {
			OwnerName string `json:"owner_name"`
			OwnerID   string `json:"owner_id"`
			Winner    bool   `json:"winner"`
		} `json:"candidates"`
	}
	decodeBinding(t, c.do(opTok, http.MethodGet, "/locations/wing-a/effective-placement", nil, http.StatusOK), &own)
	for _, cand := range own.Candidates {
		if cand.OwnerName == "hq" || cand.OwnerID != "" && !cand.Winner && cand.OwnerName == "" {
			t.Fatalf("an unreadable owner is named in the candidates: %+v", own.Candidates)
		}
	}
	c.do(opTok, http.MethodPut, "/components/codec-b/outpost-binding", map[string]any{"outpost": "edge-a"}, http.StatusNotFound)
	// A location grant reads the components placed there but does not update
	// them, so a component binding is a 403 even in its own wing.
	c.do(opTok, http.MethodPut, "/components/codec-a/outpost-binding", map[string]any{"outpost": "edge-a"}, http.StatusForbidden)
	// Deploy holds no platform:update.
	c.do(opTok, http.MethodPut, "/platform/outpost-binding", map[string]any{"outpost": "edge-a"}, http.StatusForbidden)
	c.do(opTok, http.MethodDelete, "/platform/outpost-binding", nil, http.StatusForbidden)

	// What the grant reads: the bindings on its own wing and the component
	// placed there, not hq's, wing-b's or codec-b's.
	decodeBinding(t, c.do(opTok, http.MethodGet, "/outpost-bindings", nil, http.StatusOK), &list)
	names := map[string]bool{}
	for _, b := range list.Bindings {
		names[b.OwnerName] = true
	}
	if len(list.Bindings) != 2 || !names["wing-a"] || !names["codec-a"] {
		t.Fatalf("the wing-a deploy grant's bindings = %+v, want wing-a's and codec-a's only", list.Bindings)
	}
	c.do(ownerTok, http.MethodDelete, "/locations/wing-a/outpost-binding", nil, http.StatusNoContent)
	c.do(ownerTok, http.MethodDelete, "/components/codec-a/outpost-binding", nil, http.StatusNoContent)
	got := read(opTok, "codec-a")
	if got.Placement == nil || got.Placement.Source != "pin" {
		t.Fatalf("pinned endpoint = %+v", got)
	}
	c.do(ownerTok, http.MethodPatch, "/endpoints/"+endpoints["codec-a"], map[string]any{"pinned_to_server": false}, http.StatusOK)
	got = read(opTok, "codec-a")
	if got.Placement == nil || got.Placement.Source != "location" || got.Placement.Outpost == nil || *got.Placement.Outpost != "edge-a" ||
		got.Placement.SourceID != nil || got.Placement.SourceName != "" || got.Placement.SourceLabel != "" {
		t.Fatalf("the wing-a grant's read of an endpoint bound at hq = %+v, want edge-a with the source left unnamed", got.Placement)
	}

	// The platform binding, with platform:update. An admin holds it.
	adminTok := userWithGrants(t, ctx, dsn, "pb-admin", []grant{{role: "admin", scopeKind: "all"}})
	c.do(adminTok, http.MethodPut, "/platform/outpost-binding", map[string]any{"outpost": "edge-b"}, http.StatusOK)
	c.do(ownerTok, http.MethodDelete, "/locations/hq/outpost-binding", nil, http.StatusNoContent)
	c.do(ownerTok, http.MethodDelete, "/locations/wing-b/outpost-binding", nil, http.StatusNoContent)
	want(read(ownerTok, "codec-a"), "outpost", "edge-b", "platform", "")
	c.do(adminTok, http.MethodDelete, "/platform/outpost-binding", nil, http.StatusNoContent)
	c.do(adminTok, http.MethodDelete, "/platform/outpost-binding", nil, http.StatusNotFound)
	want(read(ownerTok, "codec-a"), "server", "", "default", "")
}

func decodeBinding(t *testing.T, raw []byte, into any) {
	t.Helper()
	if err := json.Unmarshal(raw, into); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
}

// TestPlacementNamesItsOwnerByLabel: a placement carries the label of the
// location or component its binding sits on, beside the name, so a console can
// say "set at Headquarters" without a second read. An owner with no label is
// named by its name, and one the caller may not read has neither.
func TestPlacementNamesItsOwnerByLabel(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := seededDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}

	ownerTok := userWithGrants(t, ctx, dsn, "pl-owner", []grant{{role: "owner", scopeKind: "all"}})
	c.do(ownerTok, http.MethodPost, "/outposts", map[string]any{"name": "edge-a"}, http.StatusCreated)
	c.do(ownerTok, http.MethodPost, "/locations", map[string]any{"name": "hq", "label": "Headquarters", "location_type": "campus"}, http.StatusCreated)
	c.do(ownerTok, http.MethodPost, "/locations", map[string]any{"name": "wing-a", "location_type": "building", "parent": "hq"}, http.StatusCreated)
	all := scope.Set{All: true}
	loc := "wing-a"
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "codec-a", LocationName: &loc}, all, all, all, all, all); err != nil {
		t.Fatalf("create codec-a: %v", err)
	}
	c.do(ownerTok, http.MethodPatch, "/components/codec-a", map[string]any{"label": "Main Codec"}, http.StatusOK)
	var ep endpointPlacementResp
	decodeBinding(t, c.do(ownerTok, http.MethodPost, "/endpoints", map[string]any{"transport": "tcp", "component": "codec-a", "params": map[string]any{"target": "203.0.113.5:22"}}, http.StatusCreated), &ep)

	type placed struct {
		Placement  *placementResp `json:"placement"`
		Candidates []struct {
			OwnerName  string `json:"owner_name"`
			OwnerLabel string `json:"owner_label"`
		} `json:"candidates"`
	}
	label := func(p *placementResp) string {
		t.Helper()
		if p == nil {
			t.Fatal("no placement")
		}
		return p.SourceLabel
	}

	// A binding on a labelled location: the label, on all four reads.
	c.do(ownerTok, http.MethodPut, "/locations/hq/outpost-binding", map[string]any{"outpost": "edge-a"}, http.StatusOK)
	var got endpointPlacementResp
	decodeBinding(t, c.do(ownerTok, http.MethodGet, "/endpoints/"+ep.ID, nil, http.StatusOK), &got)
	if g := label(got.Placement); g != "Headquarters" {
		t.Fatalf("endpoint source_label = %q, want Headquarters", g)
	}
	var comp, locRead, eff, locEff placed
	decodeBinding(t, c.do(ownerTok, http.MethodGet, "/components/codec-a", nil, http.StatusOK), &comp)
	decodeBinding(t, c.do(ownerTok, http.MethodGet, "/locations/wing-a", nil, http.StatusOK), &locRead)
	decodeBinding(t, c.do(ownerTok, http.MethodGet, "/components/codec-a/effective-placement", nil, http.StatusOK), &eff)
	decodeBinding(t, c.do(ownerTok, http.MethodGet, "/locations/wing-a/effective-placement", nil, http.StatusOK), &locEff)
	for what, p := range map[string]placed{"component read": comp, "location read": locRead, "component effective-placement": eff, "location effective-placement": locEff} {
		if g := label(p.Placement); g != "Headquarters" || p.Placement.SourceName != "hq" {
			t.Fatalf("%s placement = %+v, want hq labelled Headquarters", what, p.Placement)
		}
	}
	// The reachability read names the same owner on each endpoint row, so the
	// console can say where the outpost was set without a second read.
	var reach struct {
		Endpoints []struct {
			Outpost   string         `json:"outpost"`
			Placement *placementResp `json:"placement"`
		} `json:"endpoints"`
	}
	decodeBinding(t, c.do(ownerTok, http.MethodGet, "/components/codec-a/reachability", nil, http.StatusOK), &reach)
	if len(reach.Endpoints) != 1 || reach.Endpoints[0].Outpost != "edge-a" || reach.Endpoints[0].Placement == nil ||
		reach.Endpoints[0].Placement.Source != "location" || reach.Endpoints[0].Placement.SourceLabel != "Headquarters" {
		t.Fatalf("reachability endpoints = %+v, want edge-a placed by location Headquarters", reach.Endpoints)
	}
	for what, p := range map[string]placed{"component": eff, "location": locEff} {
		if len(p.Candidates) != 1 || p.Candidates[0].OwnerLabel != "Headquarters" || p.Candidates[0].OwnerName != "hq" {
			t.Fatalf("%s candidates = %+v, want hq labelled Headquarters", what, p.Candidates)
		}
	}

	// No label: the name stands in. A component's own label is used too.
	// The platform labelled wing-a; clear it in storage, so only the name is left.
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, `update location set label = null where name = 'wing-a'`); err != nil {
		t.Fatalf("clear label: %v", err)
	}
	c.do(ownerTok, http.MethodPut, "/locations/wing-a/outpost-binding", map[string]any{"outpost": "edge-a"}, http.StatusOK)
	decodeBinding(t, c.do(ownerTok, http.MethodGet, "/endpoints/"+ep.ID, nil, http.StatusOK), &got)
	if g := label(got.Placement); g != "wing-a" {
		t.Fatalf("an unlabelled location's source_label = %q, want its name wing-a", g)
	}
	c.do(ownerTok, http.MethodPut, "/components/codec-a/outpost-binding", map[string]any{"outpost": "edge-a"}, http.StatusOK)
	decodeBinding(t, c.do(ownerTok, http.MethodGet, "/endpoints/"+ep.ID, nil, http.StatusOK), &got)
	if g := label(got.Placement); g != "Main Codec" {
		t.Fatalf("a labelled component's source_label = %q, want Main Codec", g)
	}

	// A caller who cannot read the owner gets neither name nor label.
	c.do(ownerTok, http.MethodDelete, "/components/codec-a/outpost-binding", nil, http.StatusNoContent)
	c.do(ownerTok, http.MethodDelete, "/locations/wing-a/outpost-binding", nil, http.StatusNoContent)
	wingA := entityID(t, c, ownerTok, "/locations", "wing-a")
	opTok := userWithGrants(t, ctx, dsn, "pl-wing", []grant{{role: "deploy", scopeKind: "location", scopeID: wingA}})
	var seen placed
	decodeBinding(t, c.do(opTok, http.MethodGet, "/components/codec-a/effective-placement", nil, http.StatusOK), &seen)
	if seen.Placement.SourceName != "" || seen.Placement.SourceLabel != "" {
		t.Fatalf("an unreadable owner is named: %+v", seen.Placement)
	}
	for _, cand := range seen.Candidates {
		if cand.OwnerName != "" || cand.OwnerLabel != "" {
			t.Fatalf("an unreadable owner is named in the candidates: %+v", seen.Candidates)
		}
	}
}
