package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// instRoles are the custom roles these tests grant, inserted before the
// server reads its role index (it reads it once, on the first request).
var instRoles = map[string][]string{
	"annex-places":         {"system:create,read,update", "component:create,update,read", "standard:create"},
	"annex-places-placed":  {"location:create,read"},
	"sys-only":             []string{"system:create,read,update", "component:update,read", "location:read", "standard:create"},
	"no-fork":              []string{"system:create,read,update", "component:create,update,read", "location:read"},
	"loc-only":             []string{"location:create,read"},
	"annex-builder":        []string{"component:create,read"},
	"annex-builder-placed": []string{"location:read"},
	"annex-placer":         []string{"component:read", "location:read"},
	"annex-placer-placed":  []string{"component:create"},
	"annex-comp":           []string{"system:create,read,update", "location:read", "standard:create"},
	"annex-comp-placed":    []string{"component:create,update,read"},
	"annex-reader":         []string{"system:create,read,update", "component:create,update,read"},
	"annex-reader-placed":  []string{"location:read"},
}

type instFixture struct {
	t     *testing.T
	ctx   context.Context
	dsn   string
	gw    storage.Gateway
	c     *apiClient
	owner string
	conn  *pgx.Conn
}

func newInstFixture(t *testing.T) *instFixture {
	t.Helper()
	dsn := labSeededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	t.Cleanup(gw.Close)
	owner := bootstrapOwnerTok(t, ctx, gw)
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })
	for name, perms := range instRoles {
		if _, err := conn.Exec(ctx, `insert into role (name, official, permissions, inherits) values ($1, false, $2, '{}')`, name, perms); err != nil {
			t.Fatalf("role %s: %v", name, err)
		}
	}
	// The templates named here are the lab's (ADR-3250), offered on a lab.
	srv := httptest.NewServer(api.NewHandler(gw, api.WithLab(true)))
	t.Cleanup(srv.Close)
	f := &instFixture{t: t, ctx: ctx, dsn: dsn, gw: gw, c: &apiClient{t: t, ctx: ctx, base: srv.URL}, owner: owner, conn: conn}
	all := scope.Set{All: true}
	for _, l := range []storage.LocationSpec{
		{Name: "hq", LocationType: "building"},
		{Name: "annex", LocationType: "building"},
	} {
		if _, err := gw.CreateLocation(ctx, "", l, all, all); err != nil {
			t.Fatalf("create %s: %v", l.Name, err)
		}
	}
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "edge-1"}, all, all); err != nil {
		t.Fatalf("create outpost: %v", err)
	}
	return f
}

func (f *instFixture) count(q string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.conn.QueryRow(f.ctx, q, args...).Scan(&n); err != nil {
		f.t.Fatalf("count: %v", err)
	}
	return n
}

// user makes a user holding the custom role label (instRoles) at
// the grant given, returning its token.
func (f *instFixture) user(label string, g grant) string {
	f.t.Helper()
	g.role = label
	return userWithGrants(f.t, f.ctx, f.dsn, label, []grant{g})
}

// split makes a user holding role label fleet-wide and role
// label-placed only under the location given.
func (f *instFixture) split(label, place string) string {
	f.t.Helper()
	tok := f.user(label, grant{scopeKind: "all"})
	if _, err := f.conn.Exec(f.ctx, `insert into user_grant (user_id, role_id, scope_kind, scope_id, scope_op)
		select user_id, (select id from role where name = $1), 'location', $2, 'subtree' from user_grant
		where role_id = (select id from role where name = $3) limit 1`, label+"-placed", f.locationID(place), label); err != nil {
		f.t.Fatal(err)
	}
	return tok
}

func (f *instFixture) locationID(name string) string {
	f.t.Helper()
	var id string
	if err := f.conn.QueryRow(f.ctx, `select id from location where name = $1 and parent_id is null`, name).Scan(&id); err != nil {
		f.t.Fatalf("location %s: %v", name, err)
	}
	return id
}

func TestCreateComponentFromTemplateAPI(t *testing.T) {
	t.Parallel()
	f := newInstFixture(t)
	type out struct {
		Template  string `json:"template"`
		Component string `json:"component"`
		Product   string `json:"product"`
		Attached  bool   `json:"attached"`
	}
	var got out
	// Without an address it lands unattached, and its audit row names the template.
	if err := json.Unmarshal(f.c.do(f.owner, http.MethodPost, "/components:createFromTemplate",
		map[string]any{"template": "newtron-panel-7", "location": "hq"}, http.StatusCreated), &got); err != nil {
		t.Fatal(err)
	}
	if got.Attached || got.Product != "newtron-panel-7" || got.Component == "" {
		t.Fatalf("unattached instantiate = %+v", got)
	}
	if n := f.count(`select count(*) from audit_log where verb = 'create' and resource = 'component' and new->>'from_template' = 'newtron-panel-7'`); n != 1 {
		t.Fatalf("component create audit rows naming the template = %d, want 1", n)
	}

	// With an address and an outpost it attaches through the driver, its preset under the inputs.
	if err := json.Unmarshal(f.c.do(f.owner, http.MethodPost, "/components:createFromTemplate",
		map[string]any{"template": "newtron-panel-7", "location": "hq", "outpost": "edge-1", "inputs": map[string]string{"host": "10.20.0.7"}}, http.StatusCreated), &got); err != nil {
		t.Fatal(err)
	}
	if !got.Attached {
		t.Fatalf("attached instantiate = %+v", got)
	}
	var inputs []byte
	if err := f.conn.QueryRow(f.ctx, `select e.inputs from endpoint e join component c on c.id = e.component where c.name = $1 and c.location_id = $2`,
		got.Component, f.locationID("hq")).Scan(&inputs); err != nil {
		t.Fatalf("read the attached endpoint: %v", err)
	}
	if !strings.Contains(string(inputs), `"host": "10.20.0.7"`) || !strings.Contains(string(inputs), `"port": "51325"`) {
		t.Fatalf("endpoint inputs = %s, want the address over the preset", inputs)
	}

	// A secret reference the caller cannot use is refused as attach refuses it, and nothing lands.
	before := f.count(`select count(*) from component`)
	detail := string(f.c.do(f.owner, http.MethodPost, "/components:createFromTemplate",
		map[string]any{"template": "boreal-edge-55", "location": "hq", "outpost": "edge-1", "inputs": map[string]string{"host": "10.20.0.8", "community": "nobody-has-this"}}, http.StatusUnprocessableEntity))
	if !strings.Contains(detail, "does not exist or is not yours to use") {
		t.Fatalf("secret refusal = %s", detail)
	}
	// Inputs with no address, and an attach with no outpost, are 422s.
	f.c.do(f.owner, http.MethodPost, "/components:createFromTemplate", map[string]any{"template": "newtron-panel-7", "location": "hq", "inputs": map[string]string{"port": "1"}}, http.StatusUnprocessableEntity)
	f.c.do(f.owner, http.MethodPost, "/components:createFromTemplate", map[string]any{"template": "newtron-panel-7", "location": "hq", "inputs": map[string]string{"host": "10.20.0.9"}}, http.StatusUnprocessableEntity)
	f.c.do(f.owner, http.MethodPost, "/components:createFromTemplate", map[string]any{"template": "mr55-system", "location": "hq"}, http.StatusNotFound)
	if n := f.count(`select count(*) from component`); n != before {
		t.Fatalf("refused instantiates left %d components", n-before)
	}

	// Scope: a caller whose component:create reaches only annex is refused at hq,
	// and a caller who cannot read hq gets a non-disclosing 404.
	annexReader := f.split("annex-builder", "annex")
	f.c.do(annexReader, http.MethodPost, "/components:createFromTemplate", map[string]any{"template": "newtron-panel-7", "location": "hq"}, http.StatusNotFound)
	annexBuilder := f.split("annex-placer", "annex")
	f.c.do(annexBuilder, http.MethodPost, "/components:createFromTemplate", map[string]any{"template": "newtron-panel-7", "location": "hq"}, http.StatusForbidden)
	if n := f.count(`select count(*) from component`); n != before {
		t.Fatalf("scope-refused instantiates left %d components", n-before)
	}
	viewer := userWithGrants(t, f.ctx, f.dsn, "inst-viewer", []grant{{role: "viewer", scopeKind: "all"}})
	f.c.do(viewer, http.MethodPost, "/components:createFromTemplate", map[string]any{"template": "newtron-panel-7", "location": "hq"}, http.StatusForbidden)
}

func TestCreateSystemFromTemplateAPI(t *testing.T) {
	t.Parallel()
	f := newInstFixture(t)
	type comp struct {
		Component string `json:"component"`
		Slot      string `json:"slot"`
		Attached  bool   `json:"attached"`
	}
	type out struct {
		System           string   `json:"system"`
		Standard         string   `json:"standard"`
		StandardsCreated []string `json:"standards_created"`
		Components       []comp   `json:"components"`
		ToAttach         []string `json:"to_attach"`
	}

	// A caller lacking component:create is refused, and no system, standard or component lands.
	noComp := f.user("sys-only", grant{scopeKind: "all"})
	f.c.do(noComp, http.MethodPost, "/systems:createFromTemplate", map[string]any{"template": "mr55-system", "location": "hq"}, http.StatusForbidden)
	// One whose component:create reaches only annex gets past the fork and the
	// system, is refused at the first component, and still nothing lands.
	annexComp := f.split("annex-comp", "annex")
	f.c.do(annexComp, http.MethodPost, "/systems:createFromTemplate", map[string]any{"template": "mr55-system", "location": "hq"}, http.StatusForbidden)
	// A fresh fleet holds the boot seed's platform system and edge-1's platform
	// component (#1625), and nothing else.
	if n := f.count(`select count(*) from system where name <> 'platform'`) + f.count(`select count(*) from standard`) +
		f.count(`select count(*) from component where id not in (select platform_component_id from outpost where platform_component_id is not null)`); n != 0 {
		t.Fatalf("a refused instantiate left %d rows", n)
	}

	// The owner lands the whole system on a fresh fleet: the standard and its
	// parent forked, a component per slot, one attached.
	var got out
	if err := json.Unmarshal(f.c.do(f.owner, http.MethodPost, "/systems:createFromTemplate", map[string]any{
		"template": "mr55-system", "location": "hq", "outpost": "edge-1",
		"attach": map[string][]map[string]string{"touch-control": {{"host": "10.30.0.5"}}},
	}, http.StatusCreated), &got); err != nil {
		t.Fatal(err)
	}
	if got.Standard != "mr55" || strings.Join(got.StandardsCreated, ",") != "meeting-room,mr55" {
		t.Fatalf("standard = %s forked %v, want mr55 forked with its parent", got.Standard, got.StandardsCreated)
	}
	if len(got.Components) != 4 || len(got.ToAttach) != 3 {
		t.Fatalf("components = %+v to_attach %v, want 4 with 3 to attach", got.Components, got.ToAttach)
	}
	var slots struct {
		Slots []struct {
			Name         string `json:"name"`
			Understaffed int    `json:"understaffed"`
		} `json:"slots"`
	}
	if err := json.Unmarshal(f.c.do(f.owner, http.MethodGet, "/systems/"+got.System+"/slots", nil, http.StatusOK), &slots); err != nil {
		t.Fatal(err)
	}
	for _, r := range slots.Slots {
		if r.Understaffed != 0 {
			t.Errorf("slot %s understaffed %d, want the system staffed complete", r.Name, r.Understaffed)
		}
	}
	if n := f.count(`select count(*) from audit_log where new->>'from_template' = 'mr55-system'`); n < 10 {
		t.Fatalf("audit rows naming the template = %d, want every piece", n)
	}

	// A second instantiate builds to the held standard: no fork.
	if err := json.Unmarshal(f.c.do(f.owner, http.MethodPost, "/systems:createFromTemplate", map[string]any{"template": "mr55-system", "location": "annex"}, http.StatusCreated), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.StandardsCreated) != 0 {
		t.Fatalf("second instantiate forked %v, want none", got.StandardsCreated)
	}

	// A caller who cannot fork, on a template whose standard is absent, is refused and nothing lands.
	noFork := f.user("no-fork", grant{scopeKind: "all"})
	before := f.count(`select count(*) from system`)
	f.c.do(noFork, http.MethodPost, "/systems:createFromTemplate", map[string]any{"template": "ds55-system", "location": "hq"}, http.StatusForbidden)
	if n := f.count(`select count(*) from system`); n != before {
		t.Fatal("a refused fork left a system")
	}
	// A location the caller cannot read is a 404; an unknown template or standard a 404.
	hqOnly := f.split("annex-reader", "annex")
	f.c.do(hqOnly, http.MethodPost, "/systems:createFromTemplate", map[string]any{"template": "mr55-system", "location": "hq"}, http.StatusNotFound)
	f.c.do(f.owner, http.MethodPost, "/systems:createFromTemplate", map[string]any{"template": "nope", "location": "hq"}, http.StatusNotFound)
	f.c.do(f.owner, http.MethodPost, "/systems:createFromTemplate", map[string]any{"template": "mr55-system", "location": "hq", "standard": "nope"}, http.StatusNotFound)
	viewer := userWithGrants(t, f.ctx, f.dsn, "sys-viewer", []grant{{role: "viewer", scopeKind: "all"}})
	f.c.do(viewer, http.MethodPost, "/systems:createFromTemplate", map[string]any{"template": "mr55-system", "location": "hq"}, http.StatusForbidden)
}

func TestCreateLocationsFromTemplateAPI(t *testing.T) {
	t.Parallel()
	f := newInstFixture(t)
	type out struct {
		Locations []struct {
			Location string `json:"location"`
			Type     string `json:"type"`
			Parent   string `json:"parent"`
		} `json:"locations"`
		Systems []struct {
			System     string   `json:"system"`
			Location   string   `json:"location"`
			Standard   string   `json:"standard"`
			EmptySlots []string `json:"empty_slots"`
		} `json:"systems"`
		ToAttach []string `json:"to_attach"`
	}
	var got out
	if err := json.Unmarshal(f.c.do(f.owner, http.MethodPost, "/locations:createFromTemplate",
		map[string]any{"template": "meeting-floor", "parent": "hq", "name": "f3", "label": "Third floor"}, http.StatusCreated), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Locations) != 3 || got.Locations[0].Location != "f3" || got.Locations[0].Parent != "hq" || got.Locations[1].Parent != "f3" {
		t.Fatalf("places = %+v, want f3 under hq with two rooms under it", got.Locations)
	}
	// Each system is built to the standard the template names, with a
	// component for each slot pinning one product (#3290): the sign's panel
	// and each room's main display, every one to attach; the rest land empty.
	if len(got.Systems) != 3 || len(got.ToAttach) != 3 {
		t.Fatalf("systems = %+v to_attach %d, want three systems, a pinned component each to attach", got.Systems, len(got.ToAttach))
	}
	if s := got.Systems[0]; s.Standard != "ds55" || strings.Join(s.EmptySlots, ",") != "player" {
		t.Fatalf("lobby sign = %+v, want ds55 with its player slot empty", s)
	}
	if s := got.Systems[1]; s.Standard != "mr55" || len(s.EmptySlots) != 3 {
		t.Fatalf("meeting room = %+v, want mr55 with its three unpinned slots empty", s)
	}

	// The root's type must allow the parent's: a floor under a room is refused, naming the pair.
	room := got.Locations[1].Location
	detail := string(f.c.do(f.owner, http.MethodPost, "/locations:createFromTemplate",
		map[string]any{"template": "meeting-floor", "parent": "hq.f3." + room, "name": "f9"}, http.StatusUnprocessableEntity))
	if !strings.Contains(detail, "floor is not allowed under room") {
		t.Fatalf("placement refusal = %s", detail)
	}
	before := f.count(`select count(*) from location`)
	// An operator who forks floor to allow it under a room is checked against their fork.
	f.c.do(f.owner, http.MethodPatch, "/location-types/builtin/floor", map[string]any{"allowed_parent_types": []string{"building", "campus", "room"}}, http.StatusOK)
	f.c.do(f.owner, http.MethodPost, "/locations:createFromTemplate",
		map[string]any{"template": "meeting-floor", "parent": "hq.f3." + room, "name": "f9"}, http.StatusCreated)
	if n := f.count(`select count(*) from location`); n != before+3 {
		t.Fatalf("after the fork the subtree landed %d places, want 3", n-before)
	}
	// A parent the caller cannot read is a 404 whether it exists or not.
	annexPlacer := f.split("annex-places", "annex")
	f.c.do(annexPlacer, http.MethodPost, "/locations:createFromTemplate", map[string]any{"template": "meeting-floor", "parent": "hq", "name": "f1"}, http.StatusNotFound)
	f.c.do(annexPlacer, http.MethodPost, "/locations:createFromTemplate", map[string]any{"template": "meeting-floor", "parent": "nowhere", "name": "f1"}, http.StatusNotFound)
	// The root needs a name: no shipped type mints one.
	f.c.do(f.owner, http.MethodPost, "/locations:createFromTemplate", map[string]any{"template": "meeting-floor", "parent": "annex"}, http.StatusUnprocessableEntity)
	// A location-only caller cannot land the systems the subtree carries.
	locOnly := f.user("loc-only", grant{scopeKind: "all"})
	f.c.do(locOnly, http.MethodPost, "/locations:createFromTemplate", map[string]any{"template": "meeting-floor", "parent": "annex", "name": "f1"}, http.StatusForbidden)
}

// TestCreateSystemFromStandardAPI (#3289): creating a system built to a standard
// lands a component for every slot pinning exactly one product, assigned, in one
// transaction under the caller's scope; the slots with no pin, or several, land
// empty and understaffed. Gated as a system template create is.
func TestCreateSystemFromStandardAPI(t *testing.T) {
	t.Parallel()
	f := newInstFixture(t)
	type comp struct {
		Component string `json:"component"`
		Slot      string `json:"slot"`
		Product   string `json:"product"`
		Attached  bool   `json:"attached"`
	}
	type out struct {
		System           string   `json:"system"`
		Standard         string   `json:"standard"`
		StandardsCreated []string `json:"standards_created"`
		Components       []comp   `json:"components"`
		ToAttach         []string `json:"to_attach"`
		EmptySlots       []string `json:"empty_slots"`
	}
	rows := func() int {
		return f.count(`select count(*) from system where name <> 'platform'`) + f.count(`select count(*) from standard`) +
			f.count(`select count(*) from component where id not in (select platform_component_id from outpost where platform_component_id is not null)`)
	}

	// A caller lacking component:create is refused before anything is read, and
	// one whose component:create reaches only annex is refused at the pinned
	// component: nothing lands either way.
	noComp := f.user("sys-only", grant{scopeKind: "all"})
	f.c.do(noComp, http.MethodPost, "/systems:createFromStandard", map[string]any{"standard": "mr55", "location": "hq", "system_type": "meeting"}, http.StatusForbidden)
	annexComp := f.split("annex-comp", "annex")
	f.c.do(annexComp, http.MethodPost, "/systems:createFromStandard", map[string]any{"standard": "mr55", "location": "hq", "system_type": "meeting"}, http.StatusForbidden)
	if n := rows(); n != 0 {
		t.Fatalf("a refused create left %d rows", n)
	}

	// The owner lands the system on a fresh fleet: the standard and its parent
	// created from their templates, the pinned main display to attach, the
	// unpinned slots empty.
	var got out
	if err := json.Unmarshal(f.c.do(f.owner, http.MethodPost, "/systems:createFromStandard", map[string]any{
		"standard": "mr55", "location": "hq", "system_type": "meeting",
	}, http.StatusCreated), &got); err != nil {
		t.Fatal(err)
	}
	if got.Standard != "mr55" || strings.Join(got.StandardsCreated, ",") != "meeting-room,mr55" {
		t.Fatalf("standard = %s created %v, want mr55 with its parent", got.Standard, got.StandardsCreated)
	}
	if len(got.Components) != 1 || got.Components[0].Slot != "main-display" || got.Components[0].Product != "boreal-edge-55" || got.Components[0].Attached || len(got.ToAttach) != 1 {
		t.Fatalf("components = %+v to_attach %v, want the pinned main display, to attach", got.Components, got.ToAttach)
	}
	if len(got.EmptySlots) != 3 {
		t.Fatalf("empty_slots = %v, want the three unpinned slots", got.EmptySlots)
	}
	var slots struct {
		Slots []struct {
			Name         string `json:"name"`
			Understaffed int    `json:"understaffed"`
		} `json:"slots"`
	}
	if err := json.Unmarshal(f.c.do(f.owner, http.MethodGet, "/systems/"+got.System+"/slots", nil, http.StatusOK), &slots); err != nil {
		t.Fatal(err)
	}
	for _, r := range slots.Slots {
		if want := map[bool]int{true: 0, false: 1}[r.Name == "main-display"]; r.Understaffed != want {
			t.Errorf("slot %s understaffed %d, want %d", r.Name, r.Understaffed, want)
		}
	}

	// A standard of the operator's own builds as it is held: nothing created
	// from a template, and a component whose slot is given an address attaches
	// on the outpost.
	f.c.do(f.owner, http.MethodPost, "/standards", map[string]any{"name": "huddle", "label": "Huddle"}, http.StatusCreated)
	f.c.do(f.owner, http.MethodPatch, "/standards/local/huddle/slots/touch", map[string]any{
		"label": "Touch", "quorum": 1, "accepted_types": []string{"touch-panel"}, "pinned_products": []string{"newtron-panel-7"},
	}, http.StatusOK)
	if err := json.Unmarshal(f.c.do(f.owner, http.MethodPost, "/systems:createFromStandard", map[string]any{"standard": "huddle", "location": "annex", "system_type": "meeting",
		"outpost": "edge-1", "attach": map[string][]map[string]string{"touch": {{"host": "10.30.0.5"}}}}, http.StatusCreated), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.StandardsCreated) != 0 || len(got.Components) != 1 || !got.Components[0].Attached || len(got.ToAttach) != 0 || len(got.EmptySlots) != 0 {
		t.Fatalf("create to a held standard = %+v, want one attached component and no empty slot", got)
	}

	// An attach on a slot the standard leaves empty is a 422 naming it, and nothing lands.
	before := rows()
	detail := string(f.c.do(f.owner, http.MethodPost, "/systems:createFromStandard", map[string]any{"standard": "mr55", "location": "hq", "system_type": "meeting", "outpost": "edge-1",
		"attach": map[string][]map[string]string{"video-bar": {{"host": "10.30.0.6"}}}}, http.StatusUnprocessableEntity))
	if !strings.Contains(detail, "slot video-bar") {
		t.Fatalf("attach to an empty slot = %s", detail)
	}
	// A caller who cannot create a standard, on one the fleet lacks, is refused.
	noFork := f.user("no-fork", grant{scopeKind: "all"})
	f.c.do(noFork, http.MethodPost, "/systems:createFromStandard", map[string]any{"standard": "ds55", "location": "hq", "system_type": "sign"}, http.StatusForbidden)
	if n := rows(); n != before {
		t.Fatalf("refused creates left %d rows", n-before)
	}
	// A location the caller cannot read is a 404; an unknown standard a 404.
	hqOnly := f.split("annex-reader", "annex")
	f.c.do(hqOnly, http.MethodPost, "/systems:createFromStandard", map[string]any{"standard": "mr55", "location": "hq", "system_type": "meeting"}, http.StatusNotFound)
	f.c.do(f.owner, http.MethodPost, "/systems:createFromStandard", map[string]any{"standard": "nope", "location": "hq", "system_type": "meeting"}, http.StatusNotFound)
	viewer := userWithGrants(t, f.ctx, f.dsn, "std-viewer", []grant{{role: "viewer", scopeKind: "all"}})
	f.c.do(viewer, http.MethodPost, "/systems:createFromStandard", map[string]any{"standard": "mr55", "location": "hq", "system_type": "meeting"}, http.StatusForbidden)
}
