package bus_test

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/hyperscaleav/omniglass/internal/outpost/identity/identitytest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go"

	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/busca"
	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// TestSimlistCarriesAWebhookSubscriptionToTheSimulatorAlone proves the fence
// of ADR-1370. The simulator plays the external SaaS that posts to a webhook
// endpoint, so it holds what that SaaS would: the endpoint's path (its token)
// and the key it signs with. Any outpost credential may pull its simlist, so the
// fence is server-held facts the outpost cannot assert: the database carries the
// lab mark (only the lab's trusted seed sets it), and the component sits in
// the simulated block (127.60.0.0/16, which only the seed allocates). A
// database with no lab mark hands out nothing; a real device's webhook, or
// one on another loopback address, never; and the outpost's own worklist
// carries neither the token nor the key. The ids of the rooms a platform account manages
// (#1747) ride its subscription, so the simulator can add each room.
func TestSimlistCarriesAWebhookSubscriptionToTheSimulatorAlone(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test needs Postgres + nats-server")
	}
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, storagetest.NewDSN(t),
		storage.WithSecretProvider(secret.NewStaticProvider(bytes.Repeat([]byte{0x7}, 32))))
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	storagetest.SeedLabCatalog(t, gw)
	all := scope.Set{All: true}
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "outpost-a"}, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.SetEnrollmentToken(ctx, "", "outpost-a", hashHex("secret-a"), all); err != nil {
		t.Fatal(err)
	}
	const key = "ucc-signing-key-1370"
	outpost := "outpost-a"
	// ucc-sim is simulated (its probe reaches the simulated block); ucc-real
	// is a real service on the network, webhook and all; ucc-local is a
	// service on the outpost's own host, a loopback address outside the block.
	for name, target := range map[string]string{"ucc-sim": "127.60.0.7:443", "ucc-real": "10.20.30.40:443", "ucc-local": "127.0.0.1:8443"} {
		if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: name}, all, all, all, all, all); err != nil {
			t.Fatal(err)
		}
		comp := name
		if _, err := gw.CreateSecret(ctx, "", storage.SecretSpec{Name: "signing-" + name, SecretType: "hmac-key", OwnerKind: "component",
			OwnerName: &comp, Fields: map[string]string{"key": key}}, all, scope.Set{All: true}); err != nil {
			t.Fatal(err)
		}
		drv := "ucc-webhook"
		if _, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Driver: &drv, Component: &comp,
			Inputs: map[string]string{"signing-key": "signing-" + name}, SecretRead: all, SecretBind: all, SecretAdmin: scope.Set{All: true}}, all); err != nil {
			t.Fatal(err)
		}
		if _, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Transport: "tcp", Component: &comp, Outpost: &outpost, Choice: storage.AnyOutpost,
			Params: []byte(`{"target":"` + target + `"}`)}, all); err != nil {
			t.Fatal(err)
		}
	}
	// The simulated service is a platform account speaking for two rooms
	// (#1747): the room ids it manages them by ride its subscription, in order, so
	// the simulator adds each to the account.
	for room, sys := range map[string]string{"room-2": "sys-b", "room-1": "sys-a"} {
		if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: sys}, all, all, all); err != nil {
			t.Fatal(err)
		}
		if _, err := gw.CreateRelationship(ctx, "", storage.RelationshipSpec{Type: "manages", Upstream: "ucc-sim",
			DownstreamKind: "system", Downstream: sys, Key: "ucc-room-id", Value: room, By: "seed"}, storage.RelationshipScopes{ComponentRead: all, ComponentUpdate: all, SystemRead: all, SystemUpdate: all, ComponentCommand: all}); err != nil {
			t.Fatal(err)
		}
	}
	token := func(comp string) string {
		f, err := gw.RevealSecret(ctx, "", comp+"/"+storage.WebhookTokenSecret, all, all, scope.Set{All: true})
		if err != nil {
			t.Fatal(err)
		}
		return f["token"]
	}
	simTok, realTok := token("ucc-sim"), token("ucc-real")

	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, gw)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Shutdown()
	nc, err := nats.Connect(srv.ClientURL(), busca.Trust(srv.CACert()), identitytest.Login(t, srv.ClientURL(), srv.CACert(), "outpost-a", "secret-a"),
		nats.CustomInboxPrefix(collection.InboxPrefix("outpost-a")))
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()

	pull := func() ([]byte, map[string]*collection.SimWebhook) {
		t.Helper()
		msg, err := nc.Request(collection.SimlistSubject("outpost-a"), []byte(`{}`), 3*time.Second)
		if err != nil {
			t.Fatalf("simlist request: %v", err)
		}
		var reply collection.SimlistReply
		if err := json.Unmarshal(msg.Data, &reply); err != nil {
			t.Fatal(err)
		}
		got := map[string]*collection.SimWebhook{}
		for _, d := range reply.Components {
			got[d.Name] = d.Webhook
		}
		return msg.Data, got
	}

	// No lab mark: an outpost's simlist hands out no subscription at all.
	if data, got := pull(); got["ucc-sim"] != nil || strings.Contains(string(data), simTok) || strings.Contains(string(data), key) {
		t.Fatalf("with no lab mark the simlist carries a subscription: %s", data)
	}

	if err := gw.MarkLab(ctx); err != nil {
		t.Fatal(err)
	}
	data, got := pull()
	want := collection.SimWebhook{Path: "/api/v1/webhooks/" + simTok, Scheme: "hmac", Secret: key, Identities: []string{"room-1", "room-2"}}
	if w := got["ucc-sim"]; w == nil || !reflect.DeepEqual(*w, want) {
		t.Fatalf("the simulated service's subscription = %+v, want %+v", w, want)
	}
	for _, other := range []string{"ucc-real", "ucc-local"} {
		if w, listed := got[other]; !listed || w != nil {
			t.Fatalf("%s: listed %v, subscription %+v; want it listed with no subscription", other, listed, w)
		}
	}
	if strings.Contains(string(data), realTok) || strings.Contains(string(data), token("ucc-local")) {
		t.Fatal("the simlist carries a webhook token of a component outside the simulated block")
	}

	// The worklist, which an outpost pulls whether or not it simulates, carries
	// neither secret.
	wl, err := nc.Request(collection.WorklistSubject("outpost-a"), nil, 3*time.Second)
	if err != nil {
		t.Fatalf("worklist request: %v", err)
	}
	for what, s := range map[string]string{"the simulated service's token": simTok, "the real service's token": realTok, "the signing key": key} {
		if strings.Contains(string(wl.Data), s) {
			t.Errorf("the worklist carries %s", what)
		}
	}
}
