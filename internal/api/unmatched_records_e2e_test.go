package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/jackc/pgx/v5"
)

// TestUnmatchedRecordsAPI drives the read of a service's unmatched records
// (#1282, #3633): an owner reads what the service reported that no
// relationship names (key, value, count, last heard, the keys carried). Only
// someone who could match a record sees the list (component:update on the
// service, ADR-3624 decision 9): a viewer, even of everything, is refused; an
// editor of another service gets the non-disclosing 404, and that service's
// own empty list; one who also reads this service is told it needs update.
// Making a relationship for the record takes it off the list, and ending the
// relationship does not put back what was let go.
func TestUnmatchedRecordsAPI(t *testing.T) {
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
	ownerTok, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatalf("mint owner: %v", err)
	}
	if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{Username: "root", SecretHash: hash, Prefix: prefix}); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	all := scope.Set{All: true}
	for _, name := range []string{"meetings-cloud", "other-1"} {
		if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: name}, all, all, all, all, all); err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
	}
	if _, err := gw.CreatePropertyType(ctx, "", storage.PropertyTypeSpec{Name: "test-room-id", DataType: "string"}); err != nil {
		t.Fatalf("create the record's key: %v", err)
	}
	managedBy, err := gw.GetComponent(ctx, "meetings-cloud", all)
	if err != nil {
		t.Fatal(err)
	}
	heard := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	if _, err := gw.LandBatch(ctx, storage.IngestBatch{BatchID: "t1", Writer: storage.PushWriter(), Unmatched: []storage.UnmatchedRecordWrite{
		{ManagedByID: managedBy.ID, Key: "test-room-id", Value: "r-404", Count: 3, FirstAt: heard, LastAt: heard, Keys: []string{"call-state", "call-started"}},
	}}); err != nil {
		t.Fatalf("land: %v", err)
	}

	roles, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := roles.Exec(ctx, `insert into role (name, official, permissions, inherits) values ('service-editor', false, '{"component:read,update"}', '{}')`); err != nil {
		t.Fatal(err)
	}
	roles.Close(ctx)

	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}
	var r struct {
		Component string `json:"component"`
		Records   []struct {
			Key         string    `json:"key"`
			Value       string    `json:"value"`
			Type        string    `json:"relationship_type"`
			Count       int64     `json:"count"`
			FirstHeard  time.Time `json:"first_heard_at"`
			LastHeard   time.Time `json:"last_heard_at"`
			KeysCarried []string  `json:"keys_carried"`
		} `json:"records"`
	}
	if err := json.Unmarshal(c.do(ownerTok, http.MethodGet, "/components/meetings-cloud/unmatched", nil, http.StatusOK), &r); err != nil {
		t.Fatal(err)
	}
	if r.Component != "meetings-cloud" || len(r.Records) != 1 {
		t.Fatalf("unmatched = %+v, want meetings-cloud with one record", r)
	}
	if u := r.Records[0]; u.Key != "test-room-id" || u.Value != "r-404" || u.Type != "manages" || u.Count != 3 || !u.LastHeard.Equal(heard) || len(u.KeysCarried) != 2 {
		t.Errorf("record = %+v", u)
	}

	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	var otherID string
	if err := conn.QueryRow(ctx, `select id from component where name = 'other-1'`).Scan(&otherID); err != nil {
		t.Fatal(err)
	}
	viewerTok := userWithGrants(t, ctx, dsn, "viewer-all", []grant{{role: "viewer", scopeKind: "all"}})
	if st, raw := c.send(viewerTok, http.MethodGet, "/components/meetings-cloud/unmatched", nil); st != http.StatusForbidden {
		t.Errorf("a viewer of everything = %d %s, want 403", st, raw)
	}
	otherTok := userWithGrants(t, ctx, dsn, "editor-other", []grant{{role: "service-editor", scopeKind: "component", scopeID: otherID}})
	c.do(otherTok, http.MethodGet, "/components/meetings-cloud/unmatched", nil, http.StatusNotFound)
	c.do(otherTok, http.MethodGet, "/components/other-1/unmatched", nil, http.StatusOK)
	readerTok := userWithGrants(t, ctx, dsn, "editor-other-reads-all", []grant{{role: "service-editor", scopeKind: "component", scopeID: otherID},
		{role: "viewer", scopeKind: "all"}})
	if st, raw := c.send(readerTok, http.MethodGet, "/components/meetings-cloud/unmatched", nil); st != http.StatusForbidden || !strings.Contains(string(raw), "component:update") {
		t.Errorf("a reader of the service who cannot update it = %d %s, want 403 naming component:update", st, raw)
	}

	if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "room-404"}, all, all, all); err != nil {
		t.Fatal(err)
	}
	var made struct {
		ID string `json:"id"`
	}
	mustJSON(t, c.do(ownerTok, http.MethodPost, "/relationships", map[string]any{"type": "manages", "upstream": "meetings-cloud",
		"downstream_kind": "system", "downstream": "room-404", "key": "test-room-id", "value": "r-404"}, http.StatusCreated), &made)
	left := func(when string) {
		t.Helper()
		r.Records = nil
		mustJSON(t, c.do(ownerTok, http.MethodGet, "/components/meetings-cloud/unmatched", nil, http.StatusOK), &r)
		if len(r.Records) != 0 {
			t.Errorf("unmatched %s = %+v, want none", when, r.Records)
		}
	}
	left("once the record has a relationship")
	c.do(ownerTok, http.MethodDelete, "/relationships/"+made.ID, nil, http.StatusNoContent)
	left("after the relationship ended, before the service reports again")
}
