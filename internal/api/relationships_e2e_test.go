package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/sim"
	"github.com/hyperscaleav/omniglass/sim/simtest"
	"github.com/hyperscaleav/omniglass/sim/simtest/shipped"
	"github.com/jackc/pgx/v5"
)

// Relationships over HTTP (#3632, Epic #3624): an operator makes a manages
// relationship (a service manages a system on one record),
// lists it on the system and the fleet, ends it and purges it, each write
// audited under resource relationship.

type relationshipWire struct {
	ID               string   `json:"id"`
	Type             string   `json:"type"`
	UpstreamVerb     string   `json:"upstream_verb"`
	DownstreamVerb   string   `json:"downstream_verb"`
	ComesThrough     []string `json:"comes_through"`
	Upstream         string   `json:"upstream"`
	UpstreamKind     string   `json:"upstream_kind"`
	UpstreamID       string   `json:"upstream_id"`
	UpstreamInstance string   `json:"upstream_instance"`
	Downstream       string   `json:"downstream"`
	DownstreamKind   string   `json:"downstream_kind"`
	DownstreamID     string   `json:"downstream_id"`
	Key              string   `json:"key"`
	Value            string   `json:"value"`
	By               string   `json:"by"`
	EndedAt          *string  `json:"ended_at"`
}

type relationshipListWire struct {
	Relationships []relationshipWire `json:"relationships"`
}

func manageSystemBody(service, value, system string) map[string]any {
	return map[string]any{"type": "manages", "upstream": service, "downstream_kind": "system", "downstream": system,
		"key": "ucc-room-id", "value": value}
}

// manageComponentBody is manageSystemBody for a record about a component.
func manageComponentBody(service, value, component string) map[string]any {
	b := manageSystemBody(service, value, component)
	b["downstream_kind"] = "component"
	return b
}

func (f *relationshipE2E) relationships(tok, path string) relationshipListWire {
	f.t.Helper()
	var w relationshipListWire
	if err := json.Unmarshal(f.c.do(tok, http.MethodGet, path, nil, http.StatusOK), &w); err != nil {
		f.t.Fatalf("decode relationships: %v", err)
	}
	return w
}

// relationshipAudits reads the audit rows of one relationship as
// verb:actor:type, oldest first.
func (f *relationshipE2E) relationshipAudits(id string) []string {
	f.t.Helper()
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		f.t.Fatal(err)
	}
	defer conn.Close(f.ctx)
	rows, err := conn.Query(f.ctx, `select verb || ':' || coalesce(actor_username, '') || ':' || coalesce(coalesce(new, old)->>'relationship_type', '')
		from audit_log where resource = 'relationship' and resource_id = $1 order by id`, id)
	if err != nil {
		f.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			f.t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

func (f *relationshipE2E) historyRows(id string) int {
	f.t.Helper()
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		f.t.Fatal(err)
	}
	defer conn.Close(f.ctx)
	var n int
	if err := conn.QueryRow(f.ctx, `select count(*) from relationship_history where relationship_id = $1`, id).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

// A manages relationship made by hand names both ends, lists on its
// system and the fleet, and is audited; ending it keeps its history and a
// second end is a 409; purging a live one is a 409, and purging the ended one
// leaves no history but an audit row naming who purged it.
func TestRelationshipRoundTripsOverHTTP(t *testing.T) {
	t.Parallel()
	f := newRelationshipE2E(t)
	var r relationshipWire
	mustJSON(t, f.c.do(f.owner, http.MethodPost, "/relationships", manageSystemBody("ucc-cloud", "R-100", "room-a"), http.StatusCreated), &r)
	if r.Type != "manages" || r.Upstream != "ucc-cloud" || r.UpstreamKind != "component" || r.UpstreamID != f.ids["ucc-cloud"] ||
		r.UpstreamInstance != "R-100" || r.Downstream != "room-a" || r.DownstreamKind != "system" || r.DownstreamID != f.ids["room-a"] ||
		r.Key != "ucc-room-id" || r.Value != "R-100" || r.By != "hand" || r.EndedAt != nil {
		t.Fatalf("create = %+v, want both ends named and made by hand", r)
	}
	// Every row carries its type's verbs, so a reader needs no read of the type list.
	if r.UpstreamVerb != "manages" || r.DownstreamVerb != "managed by" {
		t.Fatalf("create verbs = %q / %q, want manages / managed by", r.UpstreamVerb, r.DownstreamVerb)
	}
	// And what comes through it, so the card needs no read of the type list
	// (relationship_type:read is fleet-wide, a scoped reader has none) (#3739).
	if !slices.Equal(r.ComesThrough, []string{"values", "commands"}) {
		t.Fatalf("comes_through = %v, want [values commands]", r.ComesThrough)
	}
	if l := f.relationships(f.owner, "/systems/room-a/relationships"); len(l.Relationships) != 1 || l.Relationships[0].ID != r.ID ||
		l.Relationships[0].UpstreamVerb != "manages" || l.Relationships[0].DownstreamVerb != "managed by" {
		t.Fatalf("room-a's relationships = %+v", l)
	}
	if l := f.relationships(f.owner, "/relationships?type=manages&downstream_kind=system&downstream=room-a"); len(l.Relationships) != 1 || l.Relationships[0].DownstreamVerb != "managed by" {
		t.Fatalf("the fleet list filtered to room-a = %+v", l)
	}
	if l := f.relationships(f.owner, "/relationships?downstream_kind=system&downstream=room-b"); len(l.Relationships) != 0 {
		t.Fatalf("the fleet list filtered to room-b = %+v, want none", l)
	}
	if got := f.relationshipAudits(r.ID); len(got) != 1 || !strings.HasPrefix(got[0], "create:") || !strings.HasSuffix(got[0], ":manages") || got[0] == "create::manages" {
		t.Fatalf("audit after the create = %v, want one create naming the person and the type", got)
	}

	f.c.do(f.owner, http.MethodPost, "/relationships/"+r.ID+":purge", nil, http.StatusConflict)
	f.c.do(f.owner, http.MethodDelete, "/relationships/"+r.ID, nil, http.StatusNoContent)
	f.c.do(f.owner, http.MethodDelete, "/relationships/"+r.ID, nil, http.StatusConflict)
	if l := f.relationships(f.owner, "/systems/room-a/relationships"); len(l.Relationships) != 0 {
		t.Fatalf("an ended relationship still lists: %+v", l)
	}
	if n := f.historyRows(r.ID); n != 2 {
		t.Fatalf("history after the end = %d rows, want created and ended", n)
	}
	f.c.do(f.owner, http.MethodPost, "/relationships/"+r.ID+":purge", nil, http.StatusNoContent)
	if n := f.historyRows(r.ID); n != 0 {
		t.Fatalf("history after the purge = %d rows, want none", n)
	}
	got := f.relationshipAudits(r.ID)
	verbs := make([]string, len(got))
	for i, a := range got {
		verbs[i] = strings.SplitN(a, ":", 2)[0]
		if strings.Contains(a, "::") {
			t.Errorf("audit row %q names no person", a)
		}
	}
	if !slices.Equal(verbs, []string{"create", "end", "purge"}) {
		t.Fatalf("audit verbs = %v, want create, end, purge", got)
	}
	f.c.do(f.owner, http.MethodDelete, "/relationships/"+r.ID, nil, http.StatusNotFound)

	var types struct {
		RelationshipTypes []struct {
			Name           string `json:"name"`
			UpstreamVerb   string `json:"upstream_verb"`
			DownstreamVerb string `json:"downstream_verb"`
		} `json:"relationship_types"`
	}
	mustJSON(t, f.c.do(f.owner, http.MethodGet, "/relationship-types", nil, http.StatusOK), &types)
	var typeVerbs []string
	for _, ty := range types.RelationshipTypes {
		typeVerbs = append(typeVerbs, ty.Name+"/"+ty.UpstreamVerb+"/"+ty.DownstreamVerb)
	}
	if !slices.Equal(typeVerbs, []string{"connection/connected to/connected to", "manages/manages/managed by", "membership/member of/has member", "schedules/schedules/scheduled by"}) {
		t.Fatalf("relationship types = %v", typeVerbs)
	}
}

// Each refusal gives its plain reason: a service does not manage itself, a
// place is no end, a relationship is on a record, a record's key is a
// registered property type, and a record has one subject.
func TestRelationshipRefusalsOverHTTP(t *testing.T) {
	t.Parallel()
	f := newRelationshipE2E(t)
	if st, raw := f.c.send(f.owner, http.MethodPost, "/relationships", manageComponentBody("ucc-cloud", "D-1", "ucc-cloud")); st != http.StatusUnprocessableEntity || !strings.Contains(string(raw), "does not manage itself") {
		t.Errorf("a service managing itself = %d %s, want 422 saying it does not", st, raw)
	}
	for _, kind := range []string{"location", "outpost"} {
		body := manageSystemBody("ucc-cloud", "R-1", "anything")
		body["downstream_kind"] = kind
		if st, raw := f.c.send(f.owner, http.MethodPost, "/relationships", body); st != http.StatusUnprocessableEntity {
			t.Errorf("managing a %s = %d %s, want 422", kind, st, raw)
		}
	}
	noRecord := manageSystemBody("ucc-cloud", "R-1", "room-a")
	delete(noRecord, "key")
	delete(noRecord, "value")
	if st, raw := f.c.send(f.owner, http.MethodPost, "/relationships", noRecord); st != http.StatusUnprocessableEntity || !strings.Contains(string(raw), "key") {
		t.Errorf("a relationship on no record = %d %s, want 422 naming the key", st, raw)
	}
	unknown := manageSystemBody("ucc-cloud", "R-1", "room-a")
	unknown["key"] = "no-such-key"
	if st, raw := f.c.send(f.owner, http.MethodPost, "/relationships", unknown); st != http.StatusUnprocessableEntity || !strings.Contains(string(raw), "property type") {
		t.Errorf("an unregistered key = %d %s, want 422 naming the property type", st, raw)
	}
	f.c.do(f.owner, http.MethodPost, "/relationships", manageSystemBody("ucc-cloud", "R-2", "room-b"), http.StatusCreated)
	if st, raw := f.c.send(f.owner, http.MethodPost, "/relationships", manageSystemBody("ucc-cloud", "R-2", "room-a")); st != http.StatusConflict {
		t.Errorf("a second subject for one record = %d %s, want 409", st, raw)
	}
}

// The fleet list refuses type=membership with no end named (#3755): every
// component is a member of some system, so it would be one unpaged answer
// with a row per component. Naming a system or a component lists its own.
func TestTheFleetListRefusesMembershipsWithNoEndNamed(t *testing.T) {
	t.Parallel()
	f := newRelationshipE2E(t)
	st, raw := f.c.send(f.owner, http.MethodGet, "/relationships?type=membership", nil)
	if st != http.StatusUnprocessableEntity || !strings.Contains(string(raw), "name a system or a component") {
		t.Fatalf("memberships with no end named = %d %s, want 422 saying to name a system or a component", st, raw)
	}
	f.relationships(f.owner, "/relationships?type=membership&downstream_kind=system&downstream=room-a")
	f.relationships(f.owner, "/relationships?type=membership&upstream_kind=component&upstream=ucc-cloud")
	f.relationships(f.owner, "/relationships?type=manages")
}

// Reads name what the caller cannot read and say no more of it (ADR-4472): a
// viewer of room-a who cannot read the service sees it by name, and
// making one takes rights on the service too: an editor of the room and of another
// component is a non-disclosing 404 on a service it cannot read, and a 403 on
// one it can.
func TestRelationshipsNameAnEndTheCallerCannotRead(t *testing.T) {
	t.Parallel()
	f := newRelationshipE2E(t)
	f.c.do(f.owner, http.MethodPost, "/relationships", manageSystemBody("ucc-cloud", "R-1", "room-a"), http.StatusCreated)
	panel := grant{role: "component-editor", scopeKind: "component", scopeID: f.ids["panel-1"]}
	roomA := f.user("room-a-editor", grant{role: "room-editor", scopeKind: "system", scopeID: f.ids["room-a"]}, panel)
	for _, path := range []string{"/systems/room-a/relationships", "/relationships"} {
		raw := f.c.do(roomA, http.MethodGet, path, nil, http.StatusOK)
		var l relationshipListWire
		mustJSON(t, raw, &l)
		if len(l.Relationships) != 1 || l.Relationships[0].Upstream != "ucc-cloud" || l.Relationships[0].UpstreamID != "" ||
			strings.Contains(string(raw), f.ids["ucc-cloud"]) || strings.Contains(string(raw), "R-1") {
			t.Fatalf("%s to a reader of room-a only = %s, want the service by name alone, with no id or record", path, raw)
		}
	}
	if st, raw := f.c.send(roomA, http.MethodGet, "/systems/room-b/relationships", nil); st != http.StatusNotFound {
		t.Errorf("room-b's list to a reader of room-a only = %d %s, want 404", st, raw)
	}
	if st, raw := f.c.send(roomA, http.MethodPost, "/relationships", manageSystemBody("ucc-cloud", "R-9", "room-a")); st != http.StatusNotFound || !strings.Contains(string(raw), "upstream") {
		t.Errorf("managing from a service outside read = %d %s, want a 404 on the upstream", st, raw)
	}
	reader := f.user("room-a-service-reader", grant{role: "room-editor", scopeKind: "system", scopeID: f.ids["room-a"]}, panel, grant{role: "viewer", scopeKind: "all"})
	if st, raw := f.c.send(reader, http.MethodPost, "/relationships", manageSystemBody("ucc-cloud", "R-9", "room-a")); st != http.StatusForbidden || !strings.Contains(string(raw), "component:update") {
		t.Errorf("managing from a readable, unwritable service = %d %s, want 403 naming component:update", st, raw)
	}
	viewer := f.user("plain-viewer", grant{role: "viewer", scopeKind: "all"})
	if st, raw := f.c.send(viewer, http.MethodPost, "/relationships", manageSystemBody("ucc-cloud", "R-9", "room-a")); st != http.StatusForbidden {
		t.Errorf("a viewer making a relationship = %d %s, want 403", st, raw)
	}
}

// TestARecordLandsOnItsSystemThroughAManagesRelationship drives the
// whole path over the real wire (#3632): the simulated UCC platform posts its
// signed room report to the webhook route, the bus carries the batch, and the
// room whose record a manages relationship names lands its call state on
// that system, readable on the system's page, with the relationship's last
// reported time set. A room with no relationship lands nowhere until one is
// made, which takes its record off the service's unmatched records.
func TestARecordLandsOnItsSystemThroughAManagesRelationship(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres + nats-server")
	}
	ctx := context.Background()
	dsn := labSeededDSN(t)
	gw, err := storage.NewPG(ctx, dsn, storage.WithSecretProvider(secret.NewStaticProvider(bytes.Repeat([]byte{0x7}, 32))))
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	owner, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{Username: "root", SecretHash: hash, Prefix: prefix}); err != nil {
		t.Fatal(err)
	}
	all := scope.Set{All: true}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "meetings-cloud"}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"room-415a", "annex"} {
		if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: s}, all, all, all); err != nil {
			t.Fatal(err)
		}
	}
	busSrv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, gw)
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	defer busSrv.Shutdown()
	srv := httptest.NewServer(api.NewHandler(gw, api.WithTelemetryPublisher(busSrv)))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}

	const key = "ucc-relationship-signing-key"
	c.do(owner, http.MethodPost, "/secrets", map[string]any{
		"name": "ucc-signing", "secret_type": "hmac-key", "owner_kind": "component", "owner": "meetings-cloud",
		"fields": map[string]string{"key": key},
	}, http.StatusCreated)
	var ep webhookEndpoint
	mustJSON(t, c.do(owner, http.MethodPost, "/endpoints", map[string]any{
		"component": "meetings-cloud", "driver": "ucc-webhook", "inputs": map[string]string{"signing-key": "ucc-signing"},
	}, http.StatusCreated), &ep)
	var sec struct {
		Fields map[string]string `json:"fields"`
	}
	mustJSON(t, c.do(owner, http.MethodPost, "/secrets/"+strings.ReplaceAll(ep.Webhook.Secret, "/", "%2F")+":reveal", nil, http.StatusOK), &sec)
	hookURL := srv.URL + "/api/v1/webhooks/" + sec.Fields["token"]

	var rel relationshipWire
	mustJSON(t, c.do(owner, http.MethodPost, "/relationships", manageSystemBody("meetings-cloud", "zr-boardroom-a", "room-415a"), http.StatusCreated), &rel)

	platProfile := ""
	for _, def := range shipped.Catalog(t).Definitions() {
		if def.Identity().Model == "UCC Platform (account)" {
			platProfile = def.ID()
		}
	}
	engine := shipped.Engine(t)
	engine.SetPortMap(sim.EphemeralPorts)
	t.Cleanup(engine.StopAll)
	if err := engine.Sync([]sim.ComponentSnapshot{{ComponentID: "ucc-plat", Hostname: "ucc-plat", LoopbackIP: simtest.ClaimLoopback(t), ProfileName: platProfile, Version: 1}}); err != nil {
		t.Fatalf("serve the ucc platform: %v", err)
	}
	plat := engine.Components()[0]
	operate := func(path string, body any) {
		t.Helper()
		b, _ := json.Marshal(body)
		if res := plat.Operate(sim.Operation{Kind: "http", Method: "POST", Path: path, Body: string(b)}); res.Status != 200 {
			t.Fatalf("POST %s on the ucc platform = %+v", path, res)
		}
	}
	operate("/api/webhooks", map[string]string{"url": hookURL, "scheme": "hmac", "secret": key})

	callState := func(system string) string {
		var out struct {
			Properties []struct {
				Name           string `json:"property_type_name"`
				Source         string `json:"source"`
				Reconciliation *struct {
					Is json.RawMessage `json:"is"`
				} `json:"reconciliation"`
			} `json:"properties"`
		}
		_ = json.Unmarshal(c.do(owner, http.MethodGet, "/systems/"+system+"/properties", nil, http.StatusOK), &out)
		for _, p := range out.Properties {
			if p.Name == "call-state" && p.Reconciliation != nil {
				var s string
				_ = json.Unmarshal(p.Reconciliation.Is, &s)
				return s
			}
		}
		return ""
	}

	operate("/api/rooms/meetings/start", map[string]any{"room": "zr-boardroom-a", "id": "m-7"})
	waitFor(t, "room-415a in a call through its manages relationship", func() bool { return callState("room-415a") == "active" })
	operate("/api/rooms/report", map[string]any{})
	var l relationshipListWire
	waitFor(t, "the record stamped as last reported", func() bool {
		var raw struct {
			Relationships []struct {
				LastReportedAt *string `json:"last_reported_at"`
			} `json:"relationships"`
		}
		mustJSON(t, c.do(owner, http.MethodGet, "/systems/room-415a/relationships", nil, http.StatusOK), &raw)
		return len(raw.Relationships) == 1 && raw.Relationships[0].LastReportedAt != nil
	})
	if callState("annex") != "" {
		t.Fatal("a room with no relationship landed on a system")
	}
	unmatched := func(value string) bool {
		var unmatched struct {
			Records []struct {
				Value string `json:"value"`
			} `json:"records"`
		}
		mustJSON(t, c.do(owner, http.MethodGet, "/components/meetings-cloud/unmatched", nil, http.StatusOK), &unmatched)
		for _, u := range unmatched.Records {
			if u.Value == value {
				return true
			}
		}
		return false
	}
	waitFor(t, "the annex room unmatched", func() bool { return unmatched("zr-boardroom-b") })
	if unmatched("zr-boardroom-a") {
		t.Fatal("a record its manages relationship names is unmatched")
	}
	c.do(owner, http.MethodPost, "/relationships", manageSystemBody("meetings-cloud", "zr-boardroom-b", "annex"), http.StatusCreated)
	if unmatched("zr-boardroom-b") {
		t.Fatal("a new relationship left its record unmatched")
	}
	operate("/api/rooms/report", map[string]any{})
	waitFor(t, "annex from the next report", func() bool { return callState("annex") == "active" })
	mustJSON(t, c.do(owner, http.MethodGet, "/relationships", nil, http.StatusOK), &l)
	if len(l.Relationships) != 2 {
		t.Fatalf("the fleet's relationships = %+v, want both rooms' relationships", l)
	}
}

// A record's value is the service's own id, whatever characters it has: it
// rides the request body, and comes back in the list as it was sent.
func TestARecordsValueRoundTripsWhateverItsCharacters(t *testing.T) {
	t.Parallel()
	f := newRelationshipE2E(t)
	for _, v := range []string{"room/1", "a b", "x?y#z%", "R:1", "sala-ñ"} {
		var made relationshipWire
		mustJSON(t, f.c.do(f.owner, http.MethodPost, "/relationships", manageSystemBody("ucc-cloud", v, "room-a"), http.StatusCreated), &made)
		if l := f.relationships(f.owner, "/components/ucc-cloud/relationships"); len(l.Relationships) != 1 || l.Relationships[0].Value != v {
			t.Errorf("the list after making %q = %+v, want exactly that value", v, l.Relationships)
		}
		f.c.do(f.owner, http.MethodDelete, "/relationships/"+made.ID, nil, http.StatusNoContent)
	}
}

// Deleting a property type relationships use as their record's key is a 409
// counting them, while they are live and once they have ended, until they are
// purged.
func TestARecordKeysDeleteIsAConflictWhileInUse(t *testing.T) {
	t.Parallel()
	f := newRelationshipE2E(t)
	f.c.do(f.owner, http.MethodPost, "/property-types", map[string]any{"name": "amp-channel", "data_type": "string", "label": "Amp channel"}, http.StatusCreated)
	body := manageSystemBody("ucc-cloud", "1", "room-a")
	body["key"] = "amp-channel"
	var made relationshipWire
	mustJSON(t, f.c.do(f.owner, http.MethodPost, "/relationships", body, http.StatusCreated), &made)
	refused := func(when string) {
		t.Helper()
		if st, raw := f.c.send(f.owner, http.MethodDelete, "/property-types/local/amp-channel", nil); st != http.StatusConflict || !strings.Contains(string(raw), "1 relationship(s)") {
			t.Fatalf("delete the key of %s relationship = %d %s, want 409 counting it", when, st, raw)
		}
	}
	refused("a live")
	f.c.do(f.owner, http.MethodDelete, "/relationships/"+made.ID, nil, http.StatusNoContent)
	refused("an ended")
	f.c.do(f.owner, http.MethodPost, "/relationships/"+made.ID+":purge", nil, http.StatusNoContent)
	f.c.do(f.owner, http.MethodDelete, "/property-types/local/amp-channel", nil, http.StatusNoContent)
}

// The identity-binding and unbound-identity routes are gone (#3633), not left
// to answer beside the relationships that replace them.
func TestTheIdentityBindingRoutesAreGone(t *testing.T) {
	t.Parallel()
	f := newRelationshipE2E(t)
	for _, r := range [][2]string{
		{http.MethodGet, "/components/ucc-cloud/identity-bindings"},
		{http.MethodPut, "/components/ucc-cloud/identity-bindings/ucc-room-id/R-1"},
		{http.MethodDelete, "/components/ucc-cloud/identity-bindings/ucc-room-id/R-1"},
		{http.MethodGet, "/components/ucc-cloud/unbound-identities"},
	} {
		if st, raw := f.c.send(f.owner, r[0], r[1], nil); st != http.StatusNotFound {
			t.Errorf("%s %s = %d %s, want 404", r[0], r[1], st, raw)
		}
	}
}

func manageBody(upstream, value, component string) map[string]any {
	return map[string]any{"type": "manages", "upstream": upstream, "downstream_kind": "component", "downstream": component,
		"key": "ucc-room-id", "value": value}
}

// A manages relationship to a component over HTTP (#3633): made on a record,
// listed for its component, refused on no record, for a record already
// placed and in a loop with a plain reason, ended
// and purged, each a person's write with one audit row. The managing
// component's side makes it (#3889): one outside the caller's read is a 404
// that names only the end, and one it reads but cannot write a 403. Either
// side ends it, whether or not it can read the other.
func TestManagesAComponentOverHTTP(t *testing.T) {
	t.Parallel()
	f := newRelationshipE2E(t)
	var r relationshipWire
	mustJSON(t, f.c.do(f.owner, http.MethodPost, "/relationships", manageBody("ucc-cloud", "D-1", "panel-1"), http.StatusCreated), &r)
	if r.Type != "manages" || r.UpstreamVerb != "manages" || r.DownstreamVerb != "managed by" || r.Upstream != "ucc-cloud" ||
		r.UpstreamInstance != "D-1" || r.Downstream != "panel-1" || r.DownstreamKind != "component" || r.By != "hand" {
		t.Fatalf("create = %+v", r)
	}
	if l := f.relationships(f.owner, "/relationships?downstream_kind=component&downstream=panel-1"); len(l.Relationships) != 1 || l.Relationships[0].ID != r.ID {
		t.Fatalf("panel-1's managers = %+v", l)
	}
	for name, c := range map[string]struct {
		body   map[string]any
		status int
		says   string
	}{
		"a second subject": {manageBody("ucc-cloud", "D-1", "panel-1"), http.StatusConflict, "already places this record"},
		"a loop":           {manageBody("panel-1", "D-1", "ucc-cloud"), http.StatusConflict, "close a loop"},
		"on nothing":       {map[string]any{"type": "manages", "upstream": "ucc-cloud", "downstream_kind": "component", "downstream": "panel-1"}, http.StatusUnprocessableEntity, "key"},
	} {
		if st, raw := f.c.send(f.owner, http.MethodPost, "/relationships", c.body); st != c.status || !strings.Contains(string(raw), c.says) {
			t.Errorf("%s = %d %s, want %d saying %q", name, st, raw, c.status, c.says)
		}
	}

	downOnly := f.user("panel-editor", grant{role: "component-editor", scopeKind: "component", scopeID: f.ids["panel-1"]})
	if st, raw := f.c.send(downOnly, http.MethodPost, "/relationships", manageBody("ucc-cloud", "D-9", "panel-1")); st != http.StatusNotFound || !strings.Contains(string(raw), "upstream") {
		t.Errorf("managed by a component outside read = %d %s, want a 404 on the upstream", st, raw)
	}
	upOnly := f.user("service-editor", grant{role: "component-editor", scopeKind: "component", scopeID: f.ids["ucc-cloud"]})
	if st, raw := f.c.send(upOnly, http.MethodPost, "/relationships", manageBody("ucc-cloud", "D-9", "panel-1")); st != http.StatusNotFound || !strings.Contains(string(raw), "downstream") {
		t.Errorf("managing a component outside read = %d %s, want a 404 on the downstream", st, raw)
	}
	reader := f.user("panel-editor-reads-all", grant{role: "component-editor", scopeKind: "component", scopeID: f.ids["panel-1"]}, grant{role: "viewer", scopeKind: "all"})
	if st, raw := f.c.send(reader, http.MethodPost, "/relationships", manageBody("ucc-cloud", "D-9", "panel-1")); st != http.StatusForbidden || !strings.Contains(string(raw), "you need component:update and command:issue on ucc-cloud, and command:issue on panel-1. ") {
		t.Errorf("managed by a readable, unwritable component = %d %s, want a 403 naming what is missing on each", st, raw)
	}
	for _, who := range []string{downOnly, upOnly} {
		var other relationshipWire
		mustJSON(t, f.c.do(f.owner, http.MethodPost, "/relationships", manageBody("ucc-cloud", "D-7", "panel-1"), http.StatusCreated), &other)
		f.c.do(who, http.MethodDelete, "/relationships/"+other.ID, nil, http.StatusNoContent)
		if st, raw := f.c.send(who, http.MethodPost, "/relationships/"+other.ID+":purge", nil); st != http.StatusNotFound {
			t.Errorf("purging it with one end in read = %d %s, want 404", st, raw)
		}
	}
	f.c.do(f.owner, http.MethodDelete, "/relationships/"+r.ID, nil, http.StatusNoContent)
	f.c.do(f.owner, http.MethodPost, "/relationships/"+r.ID+":purge", nil, http.StatusNoContent)
	var verbs []string
	for _, a := range f.relationshipAudits(r.ID) {
		verbs = append(verbs, strings.SplitN(a, ":", 2)[0])
		if !strings.HasSuffix(a, ":manages") || strings.Contains(a, "::") {
			t.Errorf("audit row %q, want one naming the person and the type", a)
		}
	}
	if !slices.Equal(verbs, []string{"create", "end", "purge"}) {
		t.Errorf("audit verbs = %v", verbs)
	}
}
