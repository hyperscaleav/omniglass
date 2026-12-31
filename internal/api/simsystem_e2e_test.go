package api_test

import (
	"context"
	"encoding/json"
	simcomponent "github.com/hyperscaleav/omniglass/sim/component"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/hyperscaleav/omniglass/sim/simhub"
)

type systemPlanBody struct {
	Standard string `json:"standard"`
	Slots    []struct {
		Slot    string `json:"slot"`
		Product string `json:"product"`
		Count   int    `json:"count"`
		Missing int    `json:"missing"`
		Reason  string `json:"reason"`
	} `json:"slots"`
	Components int `json:"components"`
}

// TestSimulatedSystemAPI drives adding a whole simulated system to a
// standard: the plan previews each slot staffed with a simulated product
// (or left short, saying why), and adding it creates the system and its
// components, each at its own free address on the outpost, as one write.
// Adding needs simulation:update and the creates it makes.
func TestSimulatedSystemAPI(t *testing.T) {
	t.Parallel()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	storagetest.CreateShippedStandards(t, gw)
	ownerTok, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{Username: "root", SecretHash: hash, Prefix: prefix}); err != nil {
		t.Fatal(err)
	}
	all := scope.Set{All: true}
	for _, n := range []string{"site-a", "site-b"} {
		if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: n}, all, all); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := gw.CreateLocation(ctx, "", storage.LocationSpec{Name: "loc-s", LocationType: "campus"}, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateLocation(ctx, "", storage.LocationSpec{Name: "loc-t", LocationType: "campus"}, all, all); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	// A builder who may create components and endpoints but not systems.
	if _, err := conn.Exec(ctx, `insert into role (name, permissions) values ('sim-builder', '{"simulation:update","simulation:read","component:create","endpoint:create","system:update"}')`); err != nil {
		t.Fatal(err)
	}
	builderTok, bhash, bprefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatal(err)
	}
	var pid string
	if err := conn.QueryRow(ctx, `insert into users (kind) values ('machine') returning id`).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`insert into machine (user_id, name) values ($1, 'sim-builder')`, []any{pid}},
		{`insert into credential (user_id, kind, secret_hash, prefix) values ($1, 'bearer', $2, $3)`, []any{pid, bhash, bprefix}},
		{`insert into user_grant (user_id, role_id, scope_kind, scope_id) values ($1, (select id from role where name = 'sim-builder'), 'all', null)`, []any{pid}},
	} {
		if _, err := conn.Exec(ctx, q.sql, q.args...); err != nil {
			t.Fatalf("%s: %v", q.sql, err)
		}
	}

	// A builder whose component and endpoint creates reach only loc-s: the
	// system's components are created without a parent, which needs an
	// all-scope component:create, so the add is refused as a 403 naming
	// the component tier, not a 500.
	if _, err := conn.Exec(ctx, `insert into role (name, permissions) values
		('sim-sys-all', '{"system:create","system:update","system:read","location:read","outpost:read","simulation:read"}'),
		('sim-sys-loc', '{"component:create","component:update","endpoint:create","simulation:update"}'),
		('sim-sys-noread', '{"simulation:update","system:create","system:update","component:create","component:update","endpoint:create","outpost:read"}')`); err != nil {
		t.Fatal(err)
	}
	locTok, lhash, lprefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatal(err)
	}
	var lpid string
	if err := conn.QueryRow(ctx, `insert into users (kind) values ('machine') returning id`).Scan(&lpid); err != nil {
		t.Fatal(err)
	}
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`insert into machine (user_id, name) values ($1, 'sim-sys-loc')`, []any{lpid}},
		{`insert into credential (user_id, kind, secret_hash, prefix) values ($1, 'bearer', $2, $3)`, []any{lpid, lhash, lprefix}},
		{`insert into user_grant (user_id, role_id, scope_kind, scope_id) values ($1, (select id from role where name = 'sim-sys-all'), 'all', null)`, []any{lpid}},
		{`insert into user_grant (user_id, role_id, scope_kind, scope_id) values ($1, (select id from role where name = 'sim-sys-loc'), 'location', (select id::text from location where name = 'loc-s'))`, []any{lpid}},
	} {
		if _, err := conn.Exec(ctx, q.sql, q.args...); err != nil {
			t.Fatalf("%s: %v", q.sql, err)
		}
	}

	noReadTok, nhash, nprefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatal(err)
	}
	var npid string
	if err := conn.QueryRow(ctx, `insert into users (kind) values ('machine') returning id`).Scan(&npid); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`insert into machine (user_id, name) values ($1, 'sim-sys-noread')`,
		`insert into credential (user_id, kind, secret_hash, prefix) values ($1, 'bearer', $2, $3)`,
		`insert into user_grant (user_id, role_id, scope_kind, scope_id) values ($1, (select id from role where name = 'sim-sys-noread'), 'all', null)`,
	} {
		args := []any{npid}
		if strings.Contains(q, "credential") {
			args = append(args, nhash, nprefix)
		}
		if _, err := conn.Exec(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}

	hub := &fakeHub{Registry: simhub.New()}
	hub.Pulled("site-a", collection.SimCapabilities{PortOffset: 10000}, nil)
	srv := httptest.NewServer(api.NewHandler(gw, api.WithSimHub(hub)))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}
	viewer := setupAllViewer(t, ctx, dsn, "simsystem-viewer")
	cat, err := simcomponent.Catalog()
	if err != nil {
		t.Fatal(err)
	}

	// The plan: every slot of the standard, staffed with a product the
	// simulator serves, or short with a reason.
	var plan systemPlanBody
	if err := json.Unmarshal(c.do(viewer, http.MethodGet, "/simulation/standards/meeting-room:plan", nil, http.StatusOK), &plan); err != nil {
		t.Fatal(err)
	}
	slots, err := gw.ListSystemSlots(ctx, "standard", "meeting-room")
	if err != nil {
		t.Fatal(err)
	}
	if plan.Standard != "meeting-room" || len(plan.Slots) != len(slots) {
		t.Fatalf("plan = %+v, want every one of the standard's %d slots", plan, len(slots))
	}
	staffed, sum := 0, 0
	for _, r := range plan.Slots {
		sum += r.Count
		if r.Count > 0 {
			staffed++
			if _, ok := cat.ForProduct(r.Product); !ok {
				t.Errorf("slot %s staffed with %s, which nothing simulates", r.Slot, r.Product)
			}
		} else if r.Reason == "" || r.Missing == 0 {
			t.Errorf("slot %s unstaffed with no reason: %+v", r.Slot, r)
		}
	}
	if staffed < 3 || plan.Components != sum {
		t.Fatalf("plan staffs %d slots and %d components (says %d), want at least the bar, display and panel", staffed, sum, plan.Components)
	}
	c.do(viewer, http.MethodGet, "/simulation/standards/no-such-standard:plan", nil, http.StatusNotFound)

	body := map[string]any{"standard": "meeting-room", "system_type": "meeting", "location": "loc-s"}

	// Refusals come before anything is created.
	componentsBefore := func() int {
		var n int
		if err := conn.QueryRow(ctx, `select count(*) from component`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := componentsBefore()
	c.do(viewer, http.MethodPost, "/outposts/site-a/simulation/systems", body, http.StatusForbidden)
	out := c.do(builderTok, http.MethodPost, "/outposts/site-a/simulation/systems", body, http.StatusForbidden)
	if !strings.Contains(string(out), "system:create") {
		t.Fatalf("a builder without system:create was refused with %s, want it to say so", out)
	}
	c.do(ownerTok, http.MethodPost, "/outposts/site-b/simulation/systems", body, http.StatusConflict)
	elsewhere := map[string]any{"standard": "meeting-room", "system_type": "meeting", "location": "loc-t"}
	c.do(locTok, http.MethodPost, "/outposts/site-a/simulation/systems", elsewhere, http.StatusForbidden)
	// The add reads too: naming a location needs location:read. A builder
	// missing it is refused up front, saying so, not told the location does
	// not exist.
	if out := c.do(noReadTok, http.MethodPost, "/outposts/site-a/simulation/systems", body, http.StatusForbidden); !strings.Contains(string(out), "location:read") {
		t.Fatalf("a builder without location:read was refused with %s, want it to say so", out)
	}
	if n := componentsBefore(); n != before {
		t.Fatalf("refused adds left %d components", n-before)
	}

	var added struct {
		System     string `json:"system"`
		SystemID   string `json:"system_id"`
		Components []struct {
			Component string `json:"component"`
			Slot      string `json:"slot"`
			Product   string `json:"product"`
			Address   string `json:"address"`
		} `json:"components"`
		Unstaffed []struct {
			Slot   string `json:"slot"`
			Reason string `json:"reason"`
		} `json:"unstaffed"`
	}
	if err := json.Unmarshal(c.do(ownerTok, http.MethodPost, "/outposts/site-a/simulation/systems", body, http.StatusCreated), &added); err != nil {
		t.Fatal(err)
	}
	if added.System == "" || added.SystemID == "" || len(added.Components) != plan.Components {
		t.Fatalf("added = %+v, want a system and the plan's %d components", added, plan.Components)
	}
	seen := map[string]bool{}
	for _, comp := range added.Components {
		if !strings.HasPrefix(comp.Address, "127.60.") || seen[comp.Address] || comp.Component == "" {
			t.Fatalf("component %+v: want a named component at its own simulated address", comp)
		}
		seen[comp.Address] = true
	}
	if len(added.Unstaffed) != len(plan.Slots)-staffed {
		t.Fatalf("unstaffed = %+v, want the plan's short slots", added.Unstaffed)
	}
	var assigned int
	if err := conn.QueryRow(ctx, `select count(*) from slot_fill where system_id = (select id from system where name = $1)`, added.System).Scan(&assigned); err != nil {
		t.Fatal(err)
	}
	if assigned != plan.Components {
		t.Fatalf("%d slot assignments, want %d", assigned, plan.Components)
	}
	var view simulationBody
	if err := json.Unmarshal(c.do(ownerTok, http.MethodGet, "/outposts/site-a/simulation", nil, http.StatusOK), &view); err != nil {
		t.Fatal(err)
	}
	if len(view.Devices) != plan.Components {
		t.Fatalf("site-a lists %d simulated components, want %d", len(view.Devices), plan.Components)
	}
}
