package api_test

import (
	"encoding/json"
	"net/http"
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

type glanceKey struct {
	Key   string `json:"key"`
	Lane  string `json:"lane"`
	Every int    `json:"every_seconds"`
}

type glanceRead struct {
	Keys       []glanceKey `json:"keys"`
	Properties []struct {
		Name string `json:"property_type_name"`
	} `json:"properties"`
	Metrics []struct {
		Name string `json:"metric_type_name"`
	} `json:"metrics"`
	Members []struct {
		Component string      `json:"component"`
		Keys      []glanceKey `json:"keys"`
	} `json:"members"`
}

func (r *originRig) glance(t *testing.T, tok, path string) glanceRead {
	t.Helper()
	var g glanceRead
	if err := json.Unmarshal(r.c.do(tok, http.MethodGet, path, nil, http.StatusOK), &g); err != nil {
		t.Fatal(err)
	}
	return g
}

// starOriginRooms gives the rig's driver stars; the glance reads follow its
// spec on every read, nothing stored beside it.
func (r *originRig) starOriginRooms(t *testing.T, stars ...string) {
	t.Helper()
	var spec map[string]any
	if err := json.Unmarshal(originSpec, &spec); err != nil {
		t.Fatal(err)
	}
	spec["stars"] = stars
	r.c.do(r.owner, http.MethodPatch, "/drivers/local/origin-rooms", map[string]any{"spec": spec}, http.StatusOK)
}

// At a glance is one view read per owner (#3069): the values whose producing
// driver stars their key, worked out from each value's provenance. A
// observing component's star lands on the system it fanned the value out to, a member's
// own driver's on the member, and a reader needs no driver:read to see them.
func TestGlanceViewReadsStarsFromProvenance(t *testing.T) {
	t.Parallel()
	r := newOriginRig(t)
	// The role index is built on the first request, so the role goes in first.
	conn, err := pgx.Connect(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(r.ctx)
	if _, err := conn.Exec(r.ctx, `insert into role (name, official, permissions, inherits) values ('glance-reader', false, $1, '{}')`,
		[]string{"component:read", "system:read"}); err != nil {
		t.Fatal(err)
	}
	reader := userWithGrants(t, r.ctx, r.dsn, "glance-reader", []grant{{role: "glance-reader", scopeKind: "all"}})
	all := scope.Set{All: true}
	if err := r.gw.AddMember(r.ctx, "", r.system, r.roomPC, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	r.starOriginRooms(t, "call-state", "participant-count")
	r.push(t, map[string]any{"owner": map[string]any{"kind": "component", "ref": r.roomPC}, "source": "http",
		"metrics": []map[string]any{{"name": "participant-count", "value": 4}}})
	waitFor(t, "the member's polled sample", func() bool {
		return r.metrics(t, r.owner, "/components/room-pc/metrics")["participant-count"].Origin != nil
	})
	r.fan(t)

	comp := r.glance(t, r.owner, "/views/components/room-pc/glance")
	if want := []glanceKey{{"participant-count", "metric", 30}}; !reflect.DeepEqual(comp.Keys, want) {
		t.Fatalf("component keys = %+v, want %+v", comp.Keys, want)
	}
	if len(comp.Metrics) != 1 || comp.Metrics[0].Name != "participant-count" || len(comp.Properties) != 0 {
		t.Fatalf("component rows = %+v / %+v", comp.Metrics, comp.Properties)
	}

	sys := r.glance(t, r.owner, "/views/systems/boardroom/glance")
	if want := []glanceKey{{"call-state", "property", 30}, {"participant-count", "metric", 30}}; !reflect.DeepEqual(sys.Keys, want) {
		t.Fatalf("system keys = %+v, want the observing component's stars %+v", sys.Keys, want)
	}
	if len(sys.Properties) != 1 || sys.Properties[0].Name != "call-state" {
		t.Fatalf("system rows = %+v", sys.Properties)
	}
	if len(sys.Members) != 1 || sys.Members[0].Component != "room-pc" || len(sys.Members[0].Keys) != 1 {
		t.Fatalf("members = %+v, want room-pc with its one starred key", sys.Members)
	}

	// A role with component:read and system:read and nothing of drivers sees
	// the same glance: the server decides, from what the reader may read.
	if got := r.glance(t, reader, "/views/systems/boardroom/glance"); !reflect.DeepEqual(got.Keys, sys.Keys) || len(got.Members) != 1 {
		t.Fatalf("a reader without driver:read: %+v", got)
	}
	r.c.do(reader, http.MethodGet, "/drivers", nil, http.StatusForbidden)

	// The driver stars nothing: nothing is At a glance, on the member or the room.
	r.starOriginRooms(t)
	if got := r.glance(t, r.owner, "/views/systems/boardroom/glance"); len(got.Keys) != 0 || len(got.Members) != 0 || got.Keys == nil || got.Members == nil {
		t.Fatalf("unstarred: %+v", got)
	}
}

// A system out of the caller's scope is the same 404 as one that does not
// exist, and a member out of it is left out of the members, never an error.
func TestGlanceViewKeepsScope(t *testing.T) {
	t.Parallel()
	r := newOriginRig(t)
	all := scope.Set{All: true}
	if _, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: "other-pc"}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	drv, comp := "origin-rooms", "other-pc"
	if _, err := r.gw.CreateEndpoint(r.ctx, "", storage.EndpointSpec{Driver: &drv, Component: &comp, Inputs: map[string]string{"host": "10.0.0.8"}}, all); err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{r.roomPC, "other-pc"} {
		if err := r.gw.AddMember(r.ctx, "", r.system, m, all, all, all, all); err != nil {
			t.Fatal(err)
		}
	}
	sysID := entityID(t, r.c, r.owner, "/systems", r.system)
	pcID := r.componentID(t, r.roomPC)
	// One reader holds the room itself and room-pc, not other-pc; another
	// holds room-pc alone.
	roomViewer := userWithGrants(t, r.ctx, r.dsn, "glance-room", []grant{
		{role: "viewer", scopeKind: "system", scopeID: sysID, scopeOp: "self"},
		{role: "viewer", scopeKind: "component", scopeID: pcID},
	})
	pcViewer := userWithGrants(t, r.ctx, r.dsn, "glance-pc", []grant{{role: "viewer", scopeKind: "component", scopeID: pcID}})
	r.starOriginRooms(t, "call-state", "participant-count")
	for _, m := range []string{r.roomPC, "other-pc"} {
		r.push(t, map[string]any{"owner": map[string]any{"kind": "component", "ref": m}, "source": "http",
			"metrics": []map[string]any{{"name": "participant-count", "value": 4}}})
	}
	waitFor(t, "both members' samples", func() bool {
		return len(r.glance(t, r.owner, "/views/systems/boardroom/glance").Members) == 2
	})
	r.fan(t)

	r.c.do(roomViewer, http.MethodGet, "/components/other-pc", nil, http.StatusNotFound)
	got := r.glance(t, roomViewer, "/views/systems/boardroom/glance")
	if len(got.Keys) != 2 || len(got.Members) != 1 || got.Members[0].Component != r.roomPC {
		t.Fatalf("a reader of the room and room-pc alone: %+v, want the room's keys and room-pc", got)
	}
	r.c.do(pcViewer, http.MethodGet, "/views/systems/boardroom/glance", nil, http.StatusNotFound)
	if got := r.glance(t, pcViewer, "/views/components/room-pc/glance"); len(got.Keys) != 1 {
		t.Fatalf("a component viewer: %+v", got)
	}
	r.c.do(pcViewer, http.MethodGet, "/views/components/other-pc/glance", nil, http.StatusNotFound)
}
