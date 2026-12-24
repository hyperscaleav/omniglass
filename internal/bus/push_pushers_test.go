package bus_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/delivery"
	"github.com/hyperscaleav/omniglass/internal/devseed"
	"github.com/hyperscaleav/omniglass/internal/lab/scenario"
	"github.com/hyperscaleav/omniglass/internal/labfootprint"
	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/sim"
	"github.com/hyperscaleav/omniglass/sim/simtest/shipped"
)

// TestAMeasuredCorporateLabReadsItsPushLane is the scale lab's push lane end
// to end (#1743): the corporate plan seeded as the lab seeds it, each pusher
// it declares holding a token minted for its user, and each one a simulated
// service of its profile pushing one batch of records through the real push
// route (#3633). The lab's delivery read over the window carries push-lane
// rows, the boot settled by a push after it, every item stored, loss 0.
//
// Each site's meeting platform (#1747) is the push lane's other outside
// actor: subscribed, as the simulator subscribes it, to the webhook endpoint
// its seed minted, with every system of its site added as a room, its signed
// report lands through the real webhook route. The read over the reports'
// own window is push-lane rows at loss 0, the bound rooms stored.
func TestAMeasuredCorporateLabReadsItsPushLane(t *testing.T) {
	f := newDeliveryFixture(t)
	m, err := scenario.Shipped("corporate")
	if err != nil {
		t.Fatal(err)
	}
	cat, err := scenario.ShippedCatalog()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := scenario.Resolve(m, cat, 20)
	if err != nil {
		t.Fatal(err)
	}
	// The plan's simulator secrets need a key; the seed opens the database
	// with one, as the lab seed does.
	seedGW, err := storage.NewPG(f.ctx, f.dsn, storage.WithSecretProvider(secret.NewStaticProvider(bytes.Repeat([]byte{0x7}, 32))))
	if err != nil {
		t.Fatalf("open the seed's gateway: %v", err)
	}
	defer seedGW.Close()
	// The platforms are simulated on an outpost, as a lab's are, and only a
	// marked lab hands a simulator its webhooks (ADR-1370).
	all := scope.Set{All: true}
	const outpost = "edge-1"
	if _, err := seedGW.CreateOutpost(f.ctx, "", storage.OutpostSpec{Name: outpost}, all, all); err != nil {
		t.Fatal(err)
	}
	if err := seedGW.MarkLab(f.ctx); err != nil {
		t.Fatal(err)
	}
	res, err := devseed.SeedPlan(f.ctx, seedGW, "", plan, devseed.PlanOptions{Endpoints: true, OutpostFor: func(string) string { return outpost }})
	if err != nil {
		t.Fatalf("seed the plan: %v", err)
	}
	// Each cloud platform is one account-wide component for the whole fleet
	// (#2757), so the senders are the plan's webhook platforms, not one a site.
	wantSenders := 0
	for _, site := range plan.Sites {
		for _, p := range site.Pushers {
			if p.Webhook {
				wantSenders++
			}
		}
	}
	if res.Pushers == 0 || wantSenders == 0 || res.Senders != wantSenders {
		t.Fatalf("the corporate plan seeded %d pushers and %d webhook senders, want pushers and its %d platforms", res.Pushers, res.Senders, wantSenders)
	}

	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, f.gw)
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	defer srv.Shutdown()
	// The webhook route checks each post against its sealed signing key, so
	// the API reads through the gateway that holds the key.
	apiSrv := httptest.NewServer(api.NewHandler(seedGW, api.WithTelemetryPublisher(srv)))
	defer apiSrv.Close()

	worlds, err := scenario.SiteWorlds(m, cat, plan)
	if err != nil {
		t.Fatal(err)
	}
	// Each site's simulator runs its own pushers on its own world, as its
	// outpost's does.
	var pushers []*sim.Component
	metrics, properties := 0, 0
	for _, site := range plan.Sites {
		engine := shipped.Engine(t)
		engine.SetWorld(worlds[scenario.SiteOutpost(site.Name)])
		var snaps []sim.ComponentSnapshot
		tokens := map[string]string{}
		systems := map[string][]string{}
		for _, p := range site.Pushers {
			if !p.Pushes {
				continue // a webhook sender signs its posts, a polled service is collected: below
			}
			tok, hash, prefix, err := auth.NewBearerToken()
			if err != nil {
				t.Fatal(err)
			}
			if ok, err := f.gw.SetMachineToken(f.ctx, "", p.Name, hash, prefix); err != nil || !ok {
				t.Fatalf("set %s's token: %v %v", p.Name, ok, err)
			}
			tokens[p.Name] = tok
			systems[p.Name] = p.Systems
			snaps = append(snaps, sim.ComponentSnapshot{ComponentID: p.Name, Hostname: p.Name, LoopbackIP: "127.0.0.1", ProfileName: p.Profile, Version: 1})
		}
		if err := engine.LoadComponents(snaps); err != nil {
			t.Fatalf("load %s's pushers: %v", site.Name, err)
		}
		for _, d := range engine.Components() {
			d.SetPushCredential(apiSrv.URL, tokens[d.ComponentID])
			pushers = append(pushers, d)
			for _, system := range systems[d.ComponentID] {
				raw, err := d.RenderRecord(system)
				if err != nil {
					t.Fatalf("%s's record for %s: %v", d.ComponentID, system, err)
				}
				var rec struct{ Metrics, Properties []json.RawMessage }
				if err := json.Unmarshal(raw, &rec); err != nil {
					t.Fatal(err)
				}
				metrics += len(rec.Metrics)
				properties += len(rec.Properties)
			}
		}
	}
	if len(pushers) != res.Pushers || metrics == 0 || properties == 0 {
		t.Fatalf("the simulators run %d pushers holding %d metrics and %d properties; the seed granted %d pushers",
			len(pushers), metrics, properties, res.Pushers)
	}
	// Every service speaks for few enough systems here to send one batch.
	pushes := len(pushers)

	from := time.Now().UTC().Add(-time.Millisecond)
	for _, d := range pushers {
		if err := d.PushOnce(f.ctx); err != nil {
			t.Fatalf("%s pushed: %v", d.ComponentID, err)
		}
	}
	f.waitPushReceipts(t, srv, pushes)
	to := time.Now().UTC()
	time.Sleep(5 * time.Millisecond)

	// The seed links the platform's rooms but the one it leaves for a learner to
	// approve and the rooms that hold only a sign (#3889). A person's hand links
	// the rest, a room a sign shares once (#2934).
	planRooms := map[string]bool{}
	for _, site := range plan.Sites {
		for _, ps := range site.Pushers {
			if !ps.Webhook {
				continue
			}
			for _, of := range plan.Sites {
				for _, sys := range of.Systems {
					if planRooms[sys.Room] {
						continue
					}
					planRooms[sys.Room] = true
					if _, err := seedGW.CreateRelationship(f.ctx, "", storage.RelationshipSpec{
						Type: relationship.TypeManages, UpstreamKind: relationship.KindComponent, Upstream: ps.Name,
						DownstreamKind: relationship.KindSystem, Downstream: sys.Name, Key: "ucc-room-id", Value: sys.Name, By: relationship.ByHand,
					}, storage.RelationshipScopes{ComponentRead: all, ComponentUpdate: all, SystemRead: all, SystemUpdate: all, ComponentCommand: all}); err != nil && !errors.Is(err, storage.ErrRelationshipRecordTaken) {
						t.Fatalf("link the platform's room %s: %v", sys.Name, err)
					}
				}
			}
		}
	}

	// The platforms' window: each subscribed and given its site's rooms as
	// the simulator does from its device list, then its report posted.
	hooks, err := seedGW.OutpostSimWebhooks(f.ctx, outpost)
	if err != nil {
		t.Fatal(err)
	}
	if len(hooks) != res.Senders {
		t.Fatalf("the outpost holds %d webhooks to post, want the %d platforms", len(hooks), res.Senders)
	}
	// Each platform runs the profile its plan declared, read from the plan
	// rather than named here.
	platformProfile := ""
	for _, ps := range plan.Sites[0].Pushers {
		if ps.Webhook {
			platformProfile = ps.Profile
		}
	}
	var platforms []sim.ComponentSnapshot
	for comp := range hooks {
		platforms = append(platforms, sim.ComponentSnapshot{ComponentID: comp, Hostname: comp, LoopbackIP: "127.0.0.1", ProfileName: platformProfile, Version: 1})
	}
	senders := shipped.Engine(t)
	if err := senders.LoadComponents(platforms); err != nil {
		t.Fatalf("load the platforms: %v", err)
	}
	hookFrom := time.Now().UTC()
	rooms := 0
	for _, d := range senders.Components() {
		h := hooks[d.ComponentID]
		sub, _ := json.Marshal(map[string]string{"url": apiSrv.URL + h.Path, "scheme": h.Scheme, "secret": h.Secret})
		operate(t, d, "/api/webhooks", string(sub))
		for _, id := range h.Identities {
			body, _ := json.Marshal(map[string]string{"id": id})
			operate(t, d, "/api/rooms", string(body))
		}
		rooms += len(h.Identities)
		operate(t, d, "/api/rooms/report", "{}")
	}
	if rooms < len(planRooms) {
		t.Fatalf("the platforms speak for %d rooms, want every one of the plan's %d rooms", rooms, len(planRooms))
	}
	f.waitPushReceipts(t, srv, pushes+len(hooks))
	hookTo := time.Now().UTC()
	time.Sleep(5 * time.Millisecond)

	// One push after the windows settles the server's boot, as the lab's
	// next cadence does. The booking service sends every record each time.
	settled := false
	for _, d := range pushers {
		if strings.Contains(d.ComponentID, "-booking-") && !settled {
			if err := d.PushOnce(f.ctx); err != nil {
				t.Fatalf("the settling push: %v", err)
			}
			settled = true
		}
	}
	f.waitPushReceipts(t, srv, pushes+len(hooks)+1)

	rows := pushRows(t, f, delivery.Window{From: from, To: to})
	if len(rows) == 0 {
		t.Fatal("the delivery read carries no push-lane row")
	}
	for _, r := range rows {
		if r.Lane != labfootprint.LanePush {
			t.Fatalf("row %+v is not the push lane's", r)
		}
	}
	wantRow(t, rows, delivery.Metric, uint64(metrics), uint64(metrics), 0, map[delivery.Outcome]uint64{delivery.Stored: uint64(metrics)})
	wantRow(t, rows, delivery.Property, uint64(properties), uint64(properties), 0, map[delivery.Outcome]uint64{delivery.Stored: uint64(properties)})

	// The reports carry a state for every room on the account: each bound
	// room stored, the platform's own demo rooms as unmatched records, and
	// nothing lost.
	hookRows := pushRows(t, f, delivery.Window{From: hookFrom, To: hookTo})
	stored := uint64(0)
	for _, r := range hookRows {
		if r.In == 0 {
			continue // a kind the reports do not carry reads no ratio
		}
		if r.Loss == nil || *r.Loss != 0 {
			t.Errorf("webhook row %+v, want loss 0", r)
		}
		stored += r.Outcomes[delivery.Stored]
	}
	if len(hookRows) == 0 || stored < uint64(plan.Totals.Systems) {
		t.Fatalf("the reports' window reads %+v, want push-lane rows storing at least one state for each of %d systems", hookRows, plan.Totals.Systems)
	}
}

// operate calls one of a simulated service's routes, as its admin would.
func operate(t *testing.T, d *sim.Component, path, body string) {
	t.Helper()
	res := d.Operate(sim.Operation{Kind: "http", Method: http.MethodPost, Path: path, Body: body})
	if res.Error != "" || res.Status >= 300 {
		t.Fatalf("%s %s: status %d %s", d.Hostname, path, res.Status, res.Error)
	}
}
