package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A service's log lines about a record nothing is linked to show on its logs
// only to someone who may update it, as its unmatched records do (#3820). A
// reader sees what the service said of itself, and its sources leave out the
// ones only those lines came on.
func TestAnUnmatchedRecordsLogLinesShowOnlyToWhoMayUpdateTheServiceOverHTTP(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := seededDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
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
	product := "generic-service"
	svc, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "cloud", ProductName: &product}, all, all, all, all, all)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Add(-time.Minute)
	key := storage.IdentityKey{Key: "ucc-device-id", Value: "d1"}
	res, err := gw.ResolveRecordOwners(ctx, map[string][]storage.IdentityKey{svc.ID: {key}})
	if err != nil {
		t.Fatal(err)
	}
	ref := res[svc.ID].Records[key]
	if ref == nil {
		ref = &storage.RecordRef{IdentityKey: key}
	}
	f := storage.FannedRows{Writer: storage.FanoutWriter(svc.ID), LogLines: []storage.LogLineWrite{
		{OwnerKind: "record", OwnerID: ref.ID, UpstreamID: svc.ID, Message: "about d1", Source: "push", TS: at, Record: ref},
	}}
	if _, err := gw.LandBatch(ctx, storage.IngestBatch{BatchID: "unmatched-logs-1", Writer: storage.PushWriter(), Fanned: &f,
		Unmatched: []storage.UnmatchedRecordWrite{{ManagedByID: svc.ID, Key: key.Key, Value: key.Value, Count: 1, FirstAt: at, LastAt: at}}}); err != nil {
		t.Fatal(err)
	}
	if err := gw.InsertLogLines(ctx, []storage.LogLineWrite{{OwnerKind: "component", OwnerID: "cloud", Source: "syslog", Message: "its own", TS: at}}); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}
	read := func(tok string) (messages, sources []string) {
		var page struct {
			Logs []struct {
				Message string `json:"message"`
			} `json:"logs"`
			Sources []string `json:"sources"`
		}
		if err := json.Unmarshal(c.do(tok, http.MethodGet, "/components/cloud/logs", nil, http.StatusOK), &page); err != nil {
			t.Fatal(err)
		}
		for _, l := range page.Logs {
			messages = append(messages, l.Message)
		}
		return messages, page.Sources
	}
	if got, sources := read(owner); len(got) != 2 || len(sources) != 2 {
		t.Errorf("the owner reads %v from %v, want its own line and the one about d1, from both sources", got, sources)
	}
	if got, sources := read(setupAllViewer(t, ctx, dsn, "viewer-unmatched")); len(got) != 1 || got[0] != "its own" || len(sources) != 1 || sources[0] != "syslog" {
		t.Errorf("a reader reads %v from %v, want only the service's own line, from syslog", got, sources)
	}
}
