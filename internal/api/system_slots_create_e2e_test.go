package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// instRoles are the custom roles these tests grant, inserted before the
// server reads its role index (it reads it once, on the first request).
var instRoles = map[string][]string{
	// Changes the platform's values and reads no outpost.
	"platform-setter":      {"platform:update"},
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
	"no-bind":              []string{"system:create,read,update", "component:create,update,read", "location:read", "endpoint:create", "secret:read"},
	"no-update":            []string{"system:create,read", "component:create,update,read", "location:read", "standard:create"},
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
	// A secret provider, so a test can hold a secret an attach names.
	gw, err := storage.NewPG(ctx, dsn, storage.WithSecretProvider(secret.NewStaticProvider(bytes.Repeat([]byte{0x7}, 32))))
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

// standardsHeld creates mr55 (and its parent) and ds55 (and its parent) from
// their templates: a system is built only to a standard the fleet holds.
func (f *instFixture) standardsHeld() {
	f.t.Helper()
	for _, tm := range []string{"meeting-room", "mr55", "digital-sign", "ds55"} {
		f.c.do(f.owner, http.MethodPost, "/standards:createFromTemplate", map[string]any{"template": tm}, http.StatusCreated)
	}
}

type slotsCreatedComponent struct {
	Component   string `json:"component"`
	ComponentID string `json:"component_id"`
	Slot        string `json:"slot"`
	Product     string `json:"product"`
	Attached    bool   `json:"attached"`
}

type slotsCreatedSystem struct {
	ID         string                  `json:"id"`
	Name       string                  `json:"name"`
	Standard   string                  `json:"standard"`
	Components []slotsCreatedComponent `json:"components"`
	EmptySlots []string                `json:"empty_slots"`
}

// TestCreateSystemWithSlotsAPI (#3289, ruled 2026-12-05): POST /systems takes
// an optional product per slot; given one, the create lands the system and a
// component of each chosen product, assigned, in one transaction under the
// caller's scope, and a slot left out lands empty. The component permissions
// are asked only when slots are given. The standard must already be held.
func TestCreateSystemWithSlotsAPI(t *testing.T) {
	t.Parallel()
	f := newInstFixture(t)
	f.standardsHeld()
	rows := func() int {
		return f.count(`select count(*) from system where name <> 'platform'`) +
			f.count(`select count(*) from component where id not in (select platform_component_id from outpost where platform_component_id is not null)`)
	}
	display := map[string]any{"main-display": map[string]any{"product": "boreal-edge-55"}}

	// A caller with system:create but not component:create creates a bare
	// system, and is refused (403) only when it gives slots; one whose
	// component:create reaches only annex is refused at the component.
	noComp := f.user("sys-only", grant{scopeKind: "all"})
	f.c.do(noComp, http.MethodPost, "/systems", map[string]any{"standard_id": "mr55", "location": "hq", "system_type_id": "meeting"}, http.StatusCreated)
	before := rows()
	f.c.do(noComp, http.MethodPost, "/systems", map[string]any{"standard_id": "mr55", "location": "hq", "system_type_id": "meeting", "slots": display}, http.StatusForbidden)
	annexComp := f.split("annex-comp", "annex")
	f.c.do(annexComp, http.MethodPost, "/systems", map[string]any{"standard_id": "mr55", "location": "hq", "system_type_id": "meeting", "slots": display}, http.StatusForbidden)
	if n := rows(); n != before {
		t.Fatalf("refused creates left %d rows", n-before)
	}

	// The owner lands the system with a component of each chosen product; the
	// other slots land empty and read understaffed.
	var got slotsCreatedSystem
	if err := json.Unmarshal(f.c.do(f.owner, http.MethodPost, "/systems", map[string]any{
		"standard_id": "mr55", "location": "hq", "system_type_id": "meeting",
		"slots": map[string]any{"main-display": map[string]any{"product": "boreal-edge-55"}, "video-bar": map[string]any{"product": "kestrel-vroom"}},
	}, http.StatusCreated), &got); err != nil {
		t.Fatal(err)
	}
	if got.Standard != "mr55" || len(got.Components) != 2 || strings.Join(sortedStrings(got.EmptySlots), ",") != "meeting-service,scheduling-panel,touch-control" {
		t.Fatalf("create with slots = %+v, want two components, and the two slots not given and the service's empty", got)
	}
	var slots struct {
		Slots []struct {
			Name         string `json:"name"`
			Understaffed int    `json:"understaffed"`
		} `json:"slots"`
	}
	if err := json.Unmarshal(f.c.do(f.owner, http.MethodGet, "/systems/"+got.ID+"/slots", nil, http.StatusOK), &slots); err != nil {
		t.Fatal(err)
	}
	for _, r := range slots.Slots {
		chosen := r.Name == "main-display" || r.Name == "video-bar"
		if want := map[bool]int{true: 0, false: 1}[chosen]; r.Understaffed != want {
			t.Errorf("slot %s understaffed %d, want %d", r.Name, r.Understaffed, want)
		}
	}

	// An address on a chosen slot attaches its component on the outpost.
	f.c.do(f.owner, http.MethodPost, "/standards", map[string]any{"name": "huddle", "label": "Huddle"}, http.StatusCreated)
	f.c.do(f.owner, http.MethodPatch, "/standards/local/huddle/slots/touch", map[string]any{
		"label": "Touch", "quorum": 1, "accepted_types": []string{"touch-panel"}, "pinned_products": []string{"newtron-panel-7"},
	}, http.StatusOK)
	if err := json.Unmarshal(f.c.do(f.owner, http.MethodPost, "/systems", map[string]any{"standard_id": "huddle", "location": "annex", "system_type_id": "meeting",
		"outpost": "edge-1", "slots": map[string]any{"touch": map[string]any{"product": "newtron-panel-7", "attach": []map[string]string{{"host": "10.30.0.5"}}}}}, http.StatusCreated), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Components) != 1 || !got.Components[0].Attached {
		t.Fatalf("attached create = %+v, want one attached component", got)
	}

	// A caller who may read a secret but not bind it, naming it in an attach
	// input, is refused (403) and nothing lands: the attach binds its secret
	// under the caller's secret:bind scope, as an endpoint create does. The
	// owner, who holds secret:bind, attaches with it.
	if _, err := f.gw.CreateSecret(f.ctx, "", storage.SecretSpec{Name: "std-comm", SecretType: "snmp-community", OwnerKind: "platform",
		Fields: map[string]string{"community": "public"}}, scope.Set{All: true}, scope.Set{All: true}); err != nil {
		t.Fatalf("create secret: %v", err)
	}
	withSecret := map[string]any{"standard_id": "mr55", "location": "hq", "system_type_id": "meeting", "outpost": "edge-1",
		"slots": map[string]any{"main-display": map[string]any{"product": "boreal-edge-55", "attach": []map[string]string{{"host": "10.30.0.6", "community": "std-comm"}}}}}
	before = rows()
	noBind := f.user("no-bind", grant{scopeKind: "all"})
	f.c.do(noBind, http.MethodPost, "/systems", withSecret, http.StatusForbidden)
	if n := rows(); n != before {
		t.Fatalf("a refused secret attach left %d rows", n-before)
	}
	if err := json.Unmarshal(f.c.do(f.owner, http.MethodPost, "/systems", withSecret, http.StatusCreated), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Components) != 1 || !got.Components[0].Attached {
		t.Fatalf("the owner's attach with a secret = %+v, want it attached", got)
	}

	// Refusals, nothing landing: a product the slot does not take (422 naming
	// the slot), slots on a standard the fleet does not hold (the create's own
	// 422), slots with no standard (422).
	before = rows()
	for _, bad := range []map[string]any{
		{"standard_id": "mr55", "location": "hq", "system_type_id": "meeting", "slots": map[string]any{"main-display": map[string]any{"product": "boreal-edge-65"}}},
		{"standard_id": "mr55", "location": "hq", "system_type_id": "meeting", "slots": map[string]any{"video-bar": map[string]any{"product": "boreal-cast-m1"}}},
		{"standard_id": "mr65", "location": "hq", "system_type_id": "meeting", "slots": display},
		{"location": "hq", "system_type_id": "meeting", "slots": display},
	} {
		f.c.do(f.owner, http.MethodPost, "/systems", bad, http.StatusUnprocessableEntity)
	}
	if n := rows(); n != before {
		t.Fatalf("refused creates left %d rows", n-before)
	}
	// A location the caller cannot read is the create's own refusal, before anything lands.
	hqOnly := f.split("annex-reader", "annex")
	f.c.do(hqOnly, http.MethodPost, "/systems", map[string]any{"standard_id": "mr55", "location": "hq", "system_type_id": "meeting", "slots": display}, http.StatusUnprocessableEntity)
	if n := rows(); n != before {
		t.Fatalf("a create outside location scope left %d rows", n-before)
	}
}

// TestBatchCreateSystemsWithSlotsAPI: each batch request may carry slots;
// the batch stays one transaction, so a refused request lands nothing, named
// by its position.
func TestBatchCreateSystemsWithSlotsAPI(t *testing.T) {
	t.Parallel()
	f := newInstFixture(t)
	f.standardsHeld()
	var out struct {
		Systems []slotsCreatedSystem `json:"systems"`
	}
	if err := json.Unmarshal(f.c.do(f.owner, http.MethodPost, "/systems:batchCreate", map[string]any{"requests": []map[string]any{
		{"name": "room-a", "standard_id": "mr55", "location": "hq", "slots": map[string]any{"main-display": map[string]any{"product": "boreal-edge-55"}}},
		{"name": "sign-a", "standard_id": "ds55", "location": "hq"},
	}}, http.StatusCreated), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Systems) != 2 || len(out.Systems[0].Components) != 1 || len(out.Systems[1].Components) != 0 {
		t.Fatalf("batch = %+v, want room-a with one component and sign-a bare", out.Systems)
	}
	before := f.count(`select count(*) from system`)
	detail := string(f.c.do(f.owner, http.MethodPost, "/systems:batchCreate", map[string]any{"requests": []map[string]any{
		{"name": "room-b", "standard_id": "mr55", "location": "hq", "slots": map[string]any{"main-display": map[string]any{"product": "boreal-edge-55"}}},
		{"name": "room-c", "standard_id": "mr55", "location": "hq", "slots": map[string]any{"main-display": map[string]any{"product": "boreal-edge-65"}}},
	}}, http.StatusUnprocessableEntity))
	if !strings.Contains(detail, "requests[1]") || f.count(`select count(*) from system`) != before {
		t.Fatalf("a refused batch item = %s, want requests[1] named and nothing landed", detail)
	}
	// The batch refuses at its first refusing row: an earlier plain row the
	// transaction refuses is named before a later row's slot refusal.
	detail = string(f.c.do(f.owner, http.MethodPost, "/systems:batchCreate", map[string]any{"requests": []map[string]any{
		{"name": "ord-a", "standard_id": "mr55", "member_of": "no-such-parent"},
		{"name": "ord-b", "standard_id": "mr55", "location": "hq", "slots": map[string]any{"main-display": map[string]any{"product": "boreal-edge-65"}}},
	}}, http.StatusNotFound))
	if !strings.Contains(detail, "requests[0]") {
		t.Fatalf("an earlier refusing row = %s, want requests[0] named", detail)
	}
	// The component permissions are asked of a batch only when an item gives slots.
	noComp := f.user("sys-only", grant{scopeKind: "all"})
	f.c.do(noComp, http.MethodPost, "/systems:batchCreate", map[string]any{"requests": []map[string]any{{"name": "bare-1", "standard_id": "mr55", "location": "hq"}}}, http.StatusCreated)
	f.c.do(noComp, http.MethodPost, "/systems:batchCreate", map[string]any{"requests": []map[string]any{{"name": "full-1", "standard_id": "mr55", "location": "hq", "slots": map[string]any{"main-display": map[string]any{"product": "boreal-edge-55"}}}}}, http.StatusForbidden)
}

// TestTheRetiredTemplateRoutesAreGone: system, component and location
// templates retired with a hard cut (ADR-3287): their create routes are not
// served, their kinds are refused, and the catalog holds standard templates
// alone.
func TestTheRetiredTemplateRoutesAreGone(t *testing.T) {
	t.Parallel()
	f := newInstFixture(t)
	f.c.do(f.owner, http.MethodPost, "/systems:createFromTemplate", map[string]any{"template": "mr55-system", "location": "hq"}, http.StatusNotFound)
	f.c.do(f.owner, http.MethodPost, "/components:createFromTemplate", map[string]any{"template": "boreal-edge-55", "location": "hq"}, http.StatusNotFound)
	f.c.do(f.owner, http.MethodPost, "/systems:createFromStandard", map[string]any{"standard": "mr55", "location": "hq"}, http.StatusNotFound)
	f.c.do(f.owner, http.MethodPost, "/locations:createFromTemplate", map[string]any{"template": "meeting-floor", "parent": "hq", "name": "f9"}, http.StatusNotFound)
	f.c.do(f.owner, http.MethodGet, "/templates?kind=location_template", nil, http.StatusUnprocessableEntity)
	f.c.do(f.owner, http.MethodGet, "/templates?kind=system_template", nil, http.StatusUnprocessableEntity)
	// The catalog holds standard templates alone (#3307).
	var all struct {
		Templates []struct {
			Kind string `json:"kind"`
			Name string `json:"name"`
		} `json:"templates"`
	}
	if err := json.Unmarshal(f.c.do(f.owner, http.MethodGet, "/templates", nil, http.StatusOK), &all); err != nil {
		t.Fatal(err)
	}
	for _, tm := range all.Templates {
		if tm.Kind != "standard_template" {
			t.Errorf("template %s is a %s, want only standard templates", tm.Name, tm.Kind)
		}
	}
	f.c.do(f.owner, http.MethodGet, "/templates?kind=component_template", nil, http.StatusUnprocessableEntity)
}

func sortedStrings(xs []string) []string {
	out := append([]string(nil), xs...)
	sort.Strings(out)
	return out
}

// TestCreateSystemAimsOnlyAtASimulationInReach: a system create attaches its
// components under the caller's own simulation:update, as POST /endpoints does
// (ADR-4076), so an address a component outside their reach uses is refused with
// nothing landing, and a free one lands.
func TestCreateSystemAimsOnlyAtASimulationInReach(t *testing.T) {
	t.Parallel()
	f := newInstFixture(t)
	all := scope.Set{All: true}
	hq, outpost := "hq", "edge-1"
	other, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: "other-panel", LocationName: &hq}, all, all, all, all, all)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.CreateEndpoint(f.ctx, "", storage.EndpointSpec{Transport: "tcp", Component: &other.ID, Outpost: &outpost, Choice: storage.AnyOutpost,
		Params: []byte(`{"target":"127.60.0.2:51325"}`)}, all); err != nil {
		t.Fatal(err)
	}
	f.c.do(f.owner, http.MethodPost, "/standards", map[string]any{"name": "huddle", "label": "Huddle"}, http.StatusCreated)
	f.c.do(f.owner, http.MethodPatch, "/standards/local/huddle/slots/touch", map[string]any{
		"label": "Touch", "quorum": 1, "accepted_types": []string{"touch-panel"}, "pinned_products": []string{"newtron-panel-7"},
	}, http.StatusOK)
	system := func(host string) map[string]any {
		return map[string]any{"standard_id": "huddle", "location": "annex", "system_type_id": "meeting", "outpost": outpost,
			"slots": map[string]any{"touch": map[string]any{"product": "newtron-panel-7", "attach": []map[string]string{{"host": host}}}}}
	}
	// Creates systems and endpoints everywhere, and changes simulations in the annex.
	who := userWithGrants(t, f.ctx, f.dsn, "aims", []grant{{role: "no-bind", scopeKind: "all"},
		{role: "operator", scopeKind: "location", scopeID: entityID(t, f.c, f.owner, "/locations", "annex")}})
	const landed = `select (select count(*) from system) + (select count(*) from component) + (select count(*) from endpoint)`
	before := f.count(landed)
	body := string(f.c.do(who, http.MethodPost, "/systems", system("127.60.0.2"), http.StatusForbidden))
	if !strings.Contains(body, "simulated address 127.60.0.2") || strings.Contains(body, "other-panel") || strings.Contains(body, other.ID) {
		t.Errorf("the refusal must name the address and no component: %s", body)
	}
	if n := f.count(landed); n != before {
		t.Errorf("a refused system left %d rows", n-before)
	}
	f.c.do(who, http.MethodPost, "/systems", system("127.60.0.3"), http.StatusCreated)
}

// TestCreateSystemWithSlotsInsideASystem (#4588): a create given slots may also
// name the system it is made inside, and asks system:update on that system, as
// a create with no slots does. Both the single and the batch route.
func TestCreateSystemWithSlotsInsideASystem(t *testing.T) {
	t.Parallel()
	f := newInstFixture(t)
	f.standardsHeld()
	f.c.do(f.owner, http.MethodPost, "/systems", map[string]any{"name": "outer", "location": "hq", "system_type_id": "meeting"}, http.StatusCreated)
	display := map[string]any{"main-display": map[string]any{"product": "boreal-edge-55"}}
	inside := func(name string) map[string]any {
		return map[string]any{"name": name, "standard_id": "mr55", "member_of": "outer", "slots": display}
	}
	members := func() int {
		return f.count(`select count(*) from membership_relationship m join system o on o.id = m.downstream_system_id
			join system i on i.id = m.upstream_system_id where o.name = 'outer' and i.location_id = o.location_id`)
	}

	f.c.do(f.owner, http.MethodPost, "/systems", inside("one"), http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/systems:batchCreate", map[string]any{"requests": []map[string]any{inside("two")}}, http.StatusCreated)
	// An earlier row of the same batch is a system to be made inside, too.
	f.c.do(f.owner, http.MethodPost, "/systems:batchCreate", map[string]any{"requests": []map[string]any{
		{"name": "three", "standard_id": "mr55", "location": "hq"},
		{"name": "four", "standard_id": "mr55", "member_of": "three", "slots": display},
	}}, http.StatusCreated)
	if n := members(); n != 2 {
		t.Fatalf("outer holds %d inner systems at its location, want one and two", n)
	}

	before := f.count(`select count(*) from system`)
	noUpdate := f.user("no-update", grant{scopeKind: "all"})
	f.c.do(noUpdate, http.MethodPost, "/systems", inside("five"), http.StatusForbidden)
	// The same for a system an earlier row of the batch makes: nothing lands.
	f.c.do(noUpdate, http.MethodPost, "/systems:batchCreate", map[string]any{"requests": []map[string]any{
		{"name": "six", "standard_id": "mr55", "location": "hq"},
		{"name": "seven", "standard_id": "mr55", "member_of": "six", "slots": display},
	}}, http.StatusForbidden)
	if n := f.count(`select count(*) from system`); n != before {
		t.Fatalf("a refused create left %d systems", n-before)
	}
}
